package backend

import (
	"encoding/json"
	"net/http"
)

// HandleStatus is used by the frontend to poll if a user is logged in
func HandleStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	mac := r.URL.Query().Get("mac")
	if mac == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	remaining := GetRemainingTime(mac)
	if remaining > 0 {
		json.NewEncoder(w).Encode(map[string]interface{}{"status": "active", "minutes_left": remaining / 60})
	} else {
		json.NewEncoder(w).Encode(map[string]interface{}{"status": "inactive"})
	}
}

// HandleReconnect allows users to regain access using their phone number
func HandleReconnect(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var req ReconnectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	
	// In a real scenario, you would query MySQL to check if this phone number 
	// purchased time recently. For simplicity, we check if the MAC has time left.
	remaining := GetRemainingTime(req.Mac)
	if remaining > 0 {
		json.NewEncoder(w).Encode(map[string]interface{}{"status": "success", "message": "Reconnected!"})
	} else {
		w.WriteHeader(http.StatusUnauthorized)
		json.NewEncoder(w).Encode(map[string]interface{}{"status": "error", "message": "No active package found. Please purchase one."})
	}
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
		GrantAccess(req.Mac, 60) // Give 1 hour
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
		{"mac": "0A:E9:E5:8F:A8:17", "name": "TECNO-POP-8"},
		{"mac": "0E:37:F2:79:32:07", "name": "GABRIEL-BOXING"},
		{"mac": "26:DC:1D:08:A1:B5", "name": "Galaxy-A05s"},
	}
	json.NewEncoder(w).Encode(mockDevices)
}