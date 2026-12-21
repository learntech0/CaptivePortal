package backend

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

// HandleStatus is used by the frontend to poll if a user is logged in
func HandleStatus(w http.ResponseWriter, r *http.Request) {
    w.Header().Set("Content-Type", "application/json")
    mac := r.URL.Query().Get("mac")
    if mac == "" {
        w.WriteHeader(http.StatusBadRequest)
        return
    }

    InitRadiusDB()
    username := strings.ToUpper(mac)

    // 1. Does the user have a package in radreply?
    var count int
    if err := radiusDB.QueryRow(
        "SELECT COUNT(*) FROM radreply WHERE username = ?", username,
    ).Scan(&count); err != nil || count == 0 {
        json.NewEncoder(w).Encode(map[string]interface{}{"status": "inactive"})
        return
    }

    // 2. Determine how much credit is left (time or data)
    var timeoutStr string
    hasTimeout := radiusDB.QueryRow(
        "SELECT value FROM radreply WHERE username = ? AND attribute = 'Session-Timeout'",
        username,
    ).Scan(&timeoutStr) == nil && timeoutStr != ""

    var limitBytesStr string
    hasData := radiusDB.QueryRow(
        "SELECT value FROM radreply WHERE username = ? AND attribute = 'Mikrotik-Total-Limit'",
        username,
    ).Scan(&limitBytesStr) == nil && limitBytesStr != ""

    var limitUptimeStr string
    hasUptime := radiusDB.QueryRow(
        "SELECT value FROM radreply WHERE username = ? AND attribute = 'Mikrotik-Total-Limit-Uptime'",
        username,
    ).Scan(&limitUptimeStr) == nil && limitUptimeStr != ""

    // 3. Is there a live authenticated session on MikroTik?
    var liveSessions int
    radiusDB.QueryRow(
        "SELECT COUNT(*) FROM radacct WHERE username = ? AND acctstoptime IS NULL",
        username,
    ).Scan(&liveSessions)

    // 4. Build the response
    resp := map[string]interface{}{}

    if liveSessions > 0 {
        resp["status"] = "active"
        if hasTimeout {
            remaining := GetRemainingTime(mac)
            resp["minutes_left"] = remaining / 60
        }
    } else {
        // Has credit, but not currently authenticated on MikroTik
        resp["status"] = "paid_offline"
        if hasTimeout {
            // remaining time available to resume
            resp["minutes_left"] = computeRemainingWithoutLiveSession(mac) / 60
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

// HandleVoucher simulates voucher redemption (You would need a MySQL table for real vouchers)
func HandleVoucher(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var req VoucherRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	// Example logic: If code starts with "WIFI-", it's valid (for testing)
	if len(req.Code) > 5 && req.Code[:5] == "WIFI-" {
		err := GrantAccess(req.Mac, "", 0, "1 Hour")
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]string{"status": "error", "message": "Failed to activate voucher."})
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{"status": "success"})
	} else {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{"status": "error", "message": "Invalid voucher code."})
	}
}

// HandleDevices fetches unauthenticated devices for the "Pay for TV" modal
func HandleDevices(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	// Normally, you would use the MikroTik API here to fetch `/ip/hotspot/host`
	// Since we don't have a direct API connection, we return a mock list.
	mockDevices := []map[string]string{
		{"mac": "XX:XX:XX:XX:XX:XX", "name": "Unknown"},
	}
	json.NewEncoder(w).Encode(mockDevices)
}
