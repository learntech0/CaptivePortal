package handler

import (
	"net/http"
	"captive-portal/backend"
)

func Handler(w http.ResponseWriter, r *http.Request) {
	if enableCORS(w, r) {
		return
	}
	route := r.URL.Query().Get("route")
	switch route {
	case "register":
		backend.HandleRegister(w, r)
	case "callback":
		backend.HandleCallback(w, r)
	case "status":
		backend.HandleStatus(w, r)
	case "reconnect":
		backend.HandleReconnect(w, r)
	case "voucher":
		backend.HandleVoucher(w, r)
	case "devices":
		backend.HandleDevices(w, r) // For the TV MAC picker
	case "admin/plans":
    	backend.HandleAdminPlans(w, r)
	case "admin/vouchers":
		backend.HandleGenerateVouchers(w, r)
	case "admin/stats":
		backend.HandleAdminStats(w, r)
	case "admin/payments":
		backend.HandleAdminPayments(w, r)
	case "admin/sessions":
		backend.HandleAdminSessions(w, r)
	case "admin/users":
		backend.HandleAdminUsers(w, r)
	case "admin/grant":
		backend.HandleAdminGrant(w, r)
	case "admin/addtime":
		backend.HandleAdminAddTime(w, r)
	case "admin/kick":
		backend.HandleAdminKick(w, r)
	case "admin/vouchers/list":
		backend.HandleAdminVoucherList(w, r)
	case "admin/vouchers/revoke":
		backend.HandleAdminVoucherRevoke(w, r)
	case "admin/refund":
		backend.HandleAdminRefund(w, r)
	case "admin/sms":
		backend.HandleAdminSMS(w, r)
	case "cron":
    	backend.HandleCron(w, r)
	default:
		http.NotFound(w, r)
	}
}

func enableCORS(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Access-Control-Allow-Origin", "*") // Keep as * for local MikroTik testing, secure later
	w.Header().Set("Access-Control-Allow-Methods", "POST, GET, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	return false
}