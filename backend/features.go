package backend

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

func purgeUserRadius(username string) {
	radiusDB.Exec("DELETE FROM radcheck WHERE username = ?", username)
	radiusDB.Exec("DELETE FROM radreply WHERE username = ?", username)
}

func HandleStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	mac := normalizeMAC(r.URL.Query().Get("mac"))
	if !isValidMAC(mac) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	InitRadiusDB()
	username := strings.ToUpper(mac)

	var (
		hasTimeout   bool
		timeoutStr   string
		hasData      bool
		dataLimitStr string
		hasUptime    bool
		liveSessions int
		usedSeconds  int64
		usedBytes    int64
	)

	err := radiusDB.QueryRow(`
		SELECT
			EXISTS(SELECT 1 FROM radreply WHERE username = ? AND attribute = 'Session-Timeout'),
			IFNULL((SELECT value FROM radreply WHERE username = ? AND attribute = 'Session-Timeout' LIMIT 1), ''),
			EXISTS(SELECT 1 FROM radreply WHERE username = ? AND attribute = 'Mikrotik-Total-Limit'),
			IFNULL((SELECT value FROM radreply WHERE username = ? AND attribute = 'Mikrotik-Total-Limit' LIMIT 1), ''),
			EXISTS(SELECT 1 FROM radreply WHERE username = ? AND attribute = 'Mikrotik-Total-Limit-Uptime'),
			(SELECT COUNT(*) FROM radacct WHERE username = ? AND acctstoptime IS NULL),
			IFNULL((
				SELECT SUM(ra.acctsessiontime)
				FROM radacct ra
				WHERE ra.username = ?
				  AND ra.acctstarttime >= COALESCE(
						(SELECT CAST(value AS UNSIGNED) FROM radcheck
						 WHERE username = ? AND attribute = 'Purchase-Time'),
						0
					  )
			), 0),
			IFNULL((
				SELECT SUM(ra.acctinputoctets + ra.acctoutputoctets)
				FROM radacct ra
				WHERE ra.username = ?
				  AND ra.acctstarttime >= COALESCE(
						(SELECT CAST(value AS UNSIGNED) FROM radcheck
						 WHERE username = ? AND attribute = 'Purchase-Time'),
						0
					  )
			), 0)
	`,
		username, username, username, username, username, username, username, username, username, username,
	).Scan(&hasTimeout, &timeoutStr, &hasData, &dataLimitStr, &hasUptime, &liveSessions, &usedSeconds, &usedBytes)

	if err != nil {
		if err == sql.ErrNoRows {
			json.NewEncoder(w).Encode(map[string]interface{}{"status": "inactive", "can_login": false})
			return
		}
		logf("status: query failed mac=%s err=%v", mac, err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	if !hasTimeout && !hasData && !hasUptime {
		json.NewEncoder(w).Encode(map[string]interface{}{"status": "inactive", "can_login": false})
		return
	}

	timeExhausted := false
	remainingSec := 0
	if hasTimeout && timeoutStr != "" {
		total, _ := strconv.Atoi(timeoutStr)
		remainingSec = total - int(usedSeconds)
		if remainingSec <= 0 {
			remainingSec = 0
			timeExhausted = true
		}
	}

	dataExhausted := false
	remainingBytes := int64(0)
	if hasData && dataLimitStr != "" {
		totalB, _ := strconv.ParseInt(dataLimitStr, 10, 64)

		// Mikrotik-Total-Limit is a 32-bit unsigned integer; for plans
		// larger than 4GB the high word is stored in
		// Mikrotik-Total-Limit-Gigawords. Reconstruct the full limit.
		var gigawords int64
		radiusDB.QueryRow(
			"SELECT IFNULL(CAST(value AS UNSIGNED), 0) FROM radreply WHERE username = ? AND attribute = 'Mikrotik-Total-Limit-Gigawords'",
			username,
		).Scan(&gigawords)

		fullLimit := totalB + gigawords*4294967296

		remainingBytes = fullLimit - usedBytes
		if remainingBytes <= 0 {
			remainingBytes = 0
			dataExhausted = true
		}
	}

	// Hard purge if either time or data limit is genuinely exhausted
	if timeExhausted || dataExhausted {
		purgeUserRadius(username)
		json.NewEncoder(w).Encode(map[string]interface{}{"status": "inactive", "can_login": false})
		return
	}

	resp := map[string]interface{}{}
	if liveSessions > 0 {
		resp["status"] = "active"
		resp["can_login"] = true
	} else {
		resp["status"] = "paid_offline"
		resp["can_login"] = true
	}

	if hasTimeout && timeoutStr != "" {
		resp["minutes_left"] = remainingSec / 60
	}
	if hasData {
		resp["data_package"] = true
		resp["mb_left"] = remainingBytes / 1000000
	}
	if hasUptime {
		resp["active_time_package"] = true
	}

	json.NewEncoder(w).Encode(resp)
}

func HandleReconnect(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var req ReconnectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	req.Mac = normalizeMAC(req.Mac)
	if !isValidMAC(req.Mac) {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"message": "Invalid MAC."})
		return
	}

	// 000 is the sentinel for "voucher user who never added a phone".
	// It is accepted as-is and never stored, matched, or used for SMS.
	isSentinel := strings.TrimSpace(req.Phone) == "000"
	if !isSentinel && !isValidPhone(req.Phone) {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"message": "Invalid phone."})
		return
	}

	username := strings.ToUpper(req.Mac)
	InitRadiusDB()

	var count int
	if err := radiusDB.QueryRow("SELECT COUNT(*) FROM radreply WHERE username = ?", username).Scan(&count); err != nil || count == 0 {
		w.WriteHeader(http.StatusUnauthorized)
		json.NewEncoder(w).Encode(map[string]string{"message": "No active package found."})
		return
	}

	var savedPhone string
	radiusDB.QueryRow("SELECT value FROM radcheck WHERE username = ? AND attribute = 'User-Phone'", username).Scan(&savedPhone)

	if savedPhone != "" {
		// A phone was stored at purchase time.
		if isSentinel {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"message": "This package has a phone number on file. Enter it to reconnect."})
			return
		}
		if savedPhone != formatKenyanPhone(req.Phone) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"message": "Phone number does not match the one used to pay."})
			return
		}
	} else {
		// No phone on file (voucher without phone, or legacy purchase).
		// Accept either 000 (the sentinel) or any valid phone number.
		if !isSentinel && !isValidPhone(req.Phone) {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"message": "Invalid phone."})
			return
		}
		// Either case is allowed to proceed.
	}

	// Refuse reconnect if time or data quota is already exhausted
	if GetRemainingTime(username) <= 0 && !HasRemainingData(username) {
		var hasUptime bool
		radiusDB.QueryRow("SELECT EXISTS(SELECT 1 FROM radreply WHERE username = ? AND attribute = 'Mikrotik-Total-Limit-Uptime')", username).Scan(&hasUptime)
		if !hasUptime {
			purgeUserRadius(username)
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"message": "Your package has expired. Please buy a new one."})
			return
		}
	}

	json.NewEncoder(w).Encode(map[string]interface{}{"status": "success"})
}
