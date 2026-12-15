package backend

import (
	"encoding/json"
	"net/http"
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

	// Does the user exist at all?
	var count int
	if err := radiusDB.QueryRow("SELECT COUNT(*) FROM radreply WHERE username = ?", username).Scan(&count); err != nil || count == 0 {
		json.NewEncoder(w).Encode(map[string]interface{}{"status": "inactive"})
		return
	}

	// Unlimited (Session-Timeout) -> report minutes left
	var timeoutStr string
	if err := radiusDB.QueryRow("SELECT value FROM radreply WHERE username = ? AND attribute = 'Session-Timeout'", username).Scan(&timeoutStr); err == nil && timeoutStr != "" {
		remaining := GetRemainingTime(mac)
		if remaining > 0 {
			json.NewEncoder(w).Encode(map[string]interface{}{"status": "active", "minutes_left": remaining / 60})
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{"status": "inactive"})
		return
	}

	// Data / Data+ / Unlimited+ -> active (no minutes count available)
	json.NewEncoder(w).Encode(map[string]interface{}{"status": "active"})
}

// HandleReconnect allows users to regain access using their phone number
func HandleReconnect(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var req ReconnectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	username := strings.ToUpper(req.Mac)
	InitRadiusDB()

	// 1. Check if MAC exists
	var totalTimeoutStr string
	err := radiusDB.QueryRow("SELECT value FROM radreply WHERE username = ?", username).Scan(&totalTimeoutStr)
	if err != nil {
		w.WriteHeader(http.StatusUnauthorized)
		json.NewEncoder(w).Encode(map[string]string{"message": "No active package found."})
		return
	}

	// 2. Check Phone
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
		GrantAccess(req.Mac, "0000000000", 0, "1 Hour") // Give 1 hour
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
