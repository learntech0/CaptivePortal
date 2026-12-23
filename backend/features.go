package backend

import (
	"database/sql"
	"encoding/json"
	"net/http"
    "strconv"
	"strings"
)

// HandleStatus reports whether the device currently has an authenticated
// session, and how much credit (time or data) is left.
//
// Single round-trip query per poll: the portal calls this every 3 seconds,
// so 7 queries per call adds up quickly at scale.
func HandleStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	mac := r.URL.Query().Get("mac")
	if mac == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	InitRadiusDB()
	username := strings.ToUpper(mac)

	var (
		hasTimeout   bool
		timeoutStr   string
		hasData      bool
		hasUptime    bool
		liveSessions int
		usedSeconds  int64
	)

	// One query returns everything we need about the user.
	err := radiusDB.QueryRow(`
		SELECT
			EXISTS(SELECT 1 FROM radreply WHERE username = ? AND attribute = 'Session-Timeout'),
			IFNULL((SELECT value FROM radreply WHERE username = ? AND attribute = 'Session-Timeout' LIMIT 1), ''),
			EXISTS(SELECT 1 FROM radreply WHERE username = ? AND attribute = 'Mikrotik-Total-Limit'),
			EXISTS(SELECT 1 FROM radreply WHERE username = ? AND attribute = 'Mikrotik-Total-Limit-Uptime'),
			(SELECT COUNT(*) FROM radacct WHERE username = ? AND acctstoptime IS NULL),
			IFNULL((SELECT SUM(acctsessiontime) FROM radacct WHERE username = ?), 0)
	`,
		username, username, username, username, username, username,
	).Scan(&hasTimeout, &timeoutStr, &hasData, &hasUptime, &liveSessions, &usedSeconds)

	if err != nil {
		if err == sql.ErrNoRows {
			json.NewEncoder(w).Encode(map[string]interface{}{"status": "inactive"})
			return
		}
		logf("status: query failed mac=%s err=%v", mac, err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	// No package at all.
	if !hasTimeout && !hasData && !hasUptime {
		json.NewEncoder(w).Encode(map[string]interface{}{"status": "inactive"})
		return
	}

	resp := map[string]interface{}{}

	if liveSessions > 0 {
		resp["status"] = "active"
		if hasTimeout && timeoutStr != "" {
			total, _ := strconv.Atoi(timeoutStr)
			remaining := total - int(usedSeconds)
			if remaining < 0 {
				remaining = 0
			}
			resp["minutes_left"] = remaining / 60

			// Mirror the old behavior: if time is exhausted, drop the rows
			// so MikroTik can't re-authenticate.
			if remaining <= 0 {
				radiusDB.Exec("DELETE FROM radcheck WHERE username = ?", username)
				radiusDB.Exec("DELETE FROM radreply WHERE username = ?", username)
				resp["status"] = "inactive"
			}
		}
	} else {
		resp["status"] = "paid_offline"
		if hasTimeout && timeoutStr != "" {
			total, _ := strconv.Atoi(timeoutStr)
			remaining := total - int(usedSeconds)
			if remaining < 0 {
				remaining = 0
			}
			resp["minutes_left"] = remaining / 60
		}
		if hasData {
			resp["data_package"] = true
		}
		if hasUptime {
			resp["active_time_package"] = true
		}
	}

	json.NewEncoder(w).Encode(resp)
}

// For paid_offline: use the most recent session's used time, or return the full
// timeout if no session yet (user paid but never connected).
func computeRemainingWithoutLiveSession(mac string) int {
    InitRadiusDB()
    username := strings.ToUpper(mac)

    var totalStr string
    if err := radiusDB.QueryRow(
        "SELECT value FROM radreply WHERE username = ? AND attribute = 'Session-Timeout'",
        username,
    ).Scan(&totalStr); err != nil {
        return 0
    }
    total, _ := strconv.Atoi(totalStr)

    // Sum all time used across all sessions for this user
    var used int
    radiusDB.QueryRow(
        "SELECT IFNULL(SUM(acctsessiontime), 0) FROM radacct WHERE username = ?",
        username,
    ).Scan(&used)

    remaining := total - used
    if remaining < 0 {
        remaining = 0
    }
    return remaining
}

// HandleReconnect allows users to regain access using their phone number
func HandleReconnect(w http.ResponseWriter, r *http.Request) {
    w.Header().Set("Content-Type", "application/json")
    var req ReconnectRequest
    if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
        w.WriteHeader(http.StatusBadRequest)
        return
    }

    if !isValidPhone(req.Phone) || !isValidMAC(req.Mac) {
        w.WriteHeader(http.StatusBadRequest)
        json.NewEncoder(w).Encode(map[string]string{"message": "Invalid phone or MAC."})
        return
    }

    username := strings.ToUpper(req.Mac)
    InitRadiusDB()

    // 1. Confirm there is at least one radreply row (any package type)
    var count int
    if err := radiusDB.QueryRow("SELECT COUNT(*) FROM radreply WHERE username = ?", username).Scan(&count); err != nil || count == 0 {
        w.WriteHeader(http.StatusUnauthorized)
        json.NewEncoder(w).Encode(map[string]string{"message": "No active package found."})
        return
    }

    // 2. If we stored a phone number, it must match
    var savedPhone string
    radiusDB.QueryRow("SELECT value FROM radcheck WHERE username = ? AND attribute = 'User-Phone'", username).Scan(&savedPhone)

    if savedPhone != "" && savedPhone != formatKenyanPhone(req.Phone) {
        w.WriteHeader(http.StatusUnauthorized)
        json.NewEncoder(w).Encode(map[string]string{"message": "Phone number does not match the one used to pay."})
        return
    }

    // 3. Success
    json.NewEncoder(w).Encode(map[string]interface{}{"status": "success"})
}