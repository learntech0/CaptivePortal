package backend

import (
	"encoding/json"
	qrcode "github.com/skip2/go-qrcode"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// Admin API. Every handler is guarded by the shared ADMIN_SECRET header.
// These endpoints power admin.html (hosted on Vercel, never on the routers).
// ---------------------------------------------------------------------------

func adminAuth(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Content-Type", "application/json")
	secret := os.Getenv("ADMIN_SECRET")
	if secret == "" || !constantTimeEqual(r.Header.Get("X-Admin-Secret"), secret) {
		w.WriteHeader(http.StatusForbidden)
		json.NewEncoder(w).Encode(map[string]string{"error": "forbidden"})
		return false
	}
	return true
}

// GET admin/stats — overview cards for the dashboard
func HandleAdminStats(w http.ResponseWriter, r *http.Request) {
	if !adminAuth(w, r) {
		return
	}
	InitRadiusDB()
	ensurePaymentsTable()

	stats := map[string]interface{}{}

	var revenue float64
	var pays int
	radiusDB.QueryRow("SELECT IFNULL(SUM(amount),0), COUNT(*) FROM payments WHERE created_at >= CURDATE() AND status='completed'").
		Scan(&revenue, &pays)
	stats["revenue_today"] = revenue
	stats["payments_today"] = pays

	var online int
	radiusDB.QueryRow("SELECT COUNT(DISTINCT username) FROM radacct WHERE acctstoptime IS NULL").Scan(&online)
	stats["online_now"] = online

	active := GetActiveUserCount()
	stats["active_packages"] = active

	isWeekend := time.Now().Weekday() == time.Saturday || time.Now().Weekday() == time.Sunday
	maxDev := 0
	if isWeekend {
		maxDev, _ = strconv.Atoi(os.Getenv("MAX_DEVICES_WEEKEND"))
	} else {
		maxDev, _ = strconv.Atoi(os.Getenv("MAX_DEVICES_WEEKDAY"))
	}
	stats["capacity_max"] = maxDev
	stats["capacity_used"] = active
	stats["weekend"] = isWeekend

	var vu, vd int
	radiusDB.QueryRow("SELECT COUNT(*) FROM vouchers WHERE status='unused'").Scan(&vu)
	radiusDB.QueryRow("SELECT COUNT(*) FROM vouchers WHERE status='used'").Scan(&vd)
	stats["vouchers_unused"] = vu
	stats["vouchers_used"] = vd

	byPlan := []map[string]interface{}{}
	rows, err := radiusDB.Query(`SELECT plan, COUNT(*), IFNULL(SUM(amount),0)
		FROM payments WHERE created_at >= CURDATE() AND status='completed'
		GROUP BY plan ORDER BY 3 DESC`)
	if err == nil {
		for rows.Next() {
			var p string
			var n int
			var a float64
			if rows.Scan(&p, &n, &a) == nil {
				byPlan = append(byPlan, map[string]interface{}{"plan": p, "count": n, "amount": a})
			}
		}
		if err := rows.Err(); err != nil {
			logf("admin/stats: byPlan iterate err=%v", err)
		}
		rows.Close()
	}
	stats["today_by_plan"] = byPlan

	json.NewEncoder(w).Encode(stats)
}

// GET admin/payments?days=7&limit=200
func HandleAdminPayments(w http.ResponseWriter, r *http.Request) {
	if !adminAuth(w, r) {
		return
	}
	InitRadiusDB()
	ensurePaymentsTable()

	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days <= 0 || days > 90 {
		days = 7
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 200
	}

	rows, err := radiusDB.Query(`SELECT id, IFNULL(checkout_id,''), phone, mac, amount, plan, method, status, UNIX_TIMESTAMP(created_at)
		FROM payments WHERE created_at >= DATE_SUB(CURDATE(), INTERVAL ? DAY)
		ORDER BY id DESC LIMIT ?`, days, limit)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	out := []map[string]interface{}{}
	for rows.Next() {
		var id int
		var ck, phone, mac, plan, method, status string
		var amount float64
		var ts int64
		if rows.Scan(&id, &ck, &phone, &mac, &amount, &plan, &method, &status, &ts) == nil {
			out = append(out, map[string]interface{}{
				"id": id, "checkout_id": ck, "phone": phone, "mac": mac,
				"amount": amount, "plan": plan, "method": method, "status": status,
				"time": ts,
			})
		}
	}
	if err := rows.Err(); err != nil {
		logf("admin/payments: iterate err=%v", err)
	}
	json.NewEncoder(w).Encode(out)
}

// GET admin/sessions — who is online right now
func HandleAdminSessions(w http.ResponseWriter, r *http.Request) {
	if !adminAuth(w, r) {
		return
	}
	InitRadiusDB()

	rows, err := radiusDB.Query(`SELECT username, framedipaddress, acctstarttime,
			IFNULL(acctsessiontime,0), IFNULL(acctinputoctets,0), IFNULL(acctoutputoctets,0)
		FROM radacct WHERE acctstoptime IS NULL ORDER BY acctstarttime DESC`)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	out := []map[string]interface{}{}
	for rows.Next() {
		var user, ip string
		var start, sessTime int64
		var inB, outB int64
		if rows.Scan(&user, &ip, &start, &sessTime, &inB, &outB) == nil {
			out = append(out, map[string]interface{}{
				"mac": user, "ip": ip, "since": start,
				"seconds": sessTime, "in_bytes": inB, "out_bytes": outB,
			})
		}
	}
	if err := rows.Err(); err != nil {
		logf("admin/sessions: iterate err=%v", err)
	}
	json.NewEncoder(w).Encode(out)
}

// GET admin/users?q=<mac or phone> — full picture of one customer
func HandleAdminUsers(w http.ResponseWriter, r *http.Request) {
	if !adminAuth(w, r) {
		return
	}
	InitRadiusDB()
	ensurePaymentsTable()

	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	byMac := normalizeMAC(q)
	likePhone := "%" + q + "%"

	// Find candidate usernames: exact MAC match, or a User-Phone match.
	usernames := []string{}
	seen := map[string]bool{}
	rows, err := radiusDB.Query(`SELECT DISTINCT username FROM radcheck
		WHERE username = ? OR (attribute = 'User-Phone' AND value LIKE ?)`, strings.ToUpper(byMac), likePhone)
	if err == nil {
		for rows.Next() {
			var u string
			if rows.Scan(&u) == nil && !seen[u] {
				seen[u] = true
				usernames = append(usernames, u)
			}
		}
		if err := rows.Err(); err != nil {
			logf("admin/users: username scan err=%v", err)
		}
		rows.Close()
	}

	out := []map[string]interface{}{}
	for _, u := range usernames {
		detail := map[string]interface{}{"mac": u}

		var phone string
		radiusDB.QueryRow("SELECT value FROM radcheck WHERE username = ? AND attribute = 'User-Phone'", u).Scan(&phone)
		detail["phone"] = phone

		var purchased int64
		var hasPurchase bool
		if radiusDB.QueryRow("SELECT value FROM radcheck WHERE username = ? AND attribute = 'Purchase-Time'", u).Scan(&purchased) == nil {
			hasPurchase = true
		}
		detail["purchased_at"] = purchased
		detail["has_purchase_record"] = hasPurchase

		// Current package limits
		replies := map[string]string{}
		rrows, rerr := radiusDB.Query("SELECT attribute, value FROM radreply WHERE username = ?", u)
		if rerr == nil {
			for rrows.Next() {
				var a, v string
				if rrows.Scan(&a, &v) == nil {
					replies[a] = v
				}
			}
			if err := rrows.Err(); err != nil {
				logf("admin/users: radreply scan err=%v", err)
			}
			rrows.Close()
		}
		detail["rate_limit"] = replies["Mikrotik-Rate-Limit"]
		detail["uptime_limit"] = replies["Mikrotik-Total-Limit-Uptime"]

		// Remaining time (sum across ALL sessions)
		remaining := 0
		if t, ok := replies["Session-Timeout"]; ok {
			total, _ := strconv.Atoi(t)
			var used int
			radiusDB.QueryRow("SELECT IFNULL(SUM(acctsessiontime),0) FROM radacct WHERE username = ?", u).Scan(&used)
			remaining = total - used
			if remaining < 0 {
				remaining = 0
			}
		}
		detail["seconds_remaining"] = remaining

		// Remaining data
		remainingData := int64(-1)
		if b, ok := replies["Mikrotik-Total-Limit"]; ok {
			totalB, _ := strconv.ParseInt(b, 10, 64)
			var usedB int64
			radiusDB.QueryRow("SELECT IFNULL(SUM(acctinputoctets + acctoutputoctets),0) FROM radacct WHERE username = ?", u).Scan(&usedB)
			remainingData = totalB - usedB
			if remainingData < 0 {
				remainingData = 0
			}
		}
		detail["bytes_remaining"] = remainingData

		// Last 5 sessions.
		// NOTE: acctstarttime and acctstoptime are INT(11) Unix seconds in
		// this schema (we altered them earlier), so do NOT wrap in
		// UNIX_TIMESTAMP() — that expects DATETIME and returns NULL.
		sessions := []map[string]interface{}{}
		srows, serr := radiusDB.Query(`SELECT acctstarttime, IFNULL(acctstoptime,0),
			IFNULL(acctsessiontime,0), IFNULL(acctterminatecause,'')
		FROM radacct WHERE username = ? ORDER BY radacctid DESC LIMIT 5`, u)
		if serr == nil {
			for srows.Next() {
				var st, sp, dur int64
				var cause string
				if srows.Scan(&st, &sp, &dur, &cause) == nil {
					sessions = append(sessions, map[string]interface{}{
						"start": st, "stop": sp, "seconds": dur, "cause": cause,
					})
				}
			}
			if err := srows.Err(); err != nil {
				logf("admin/users: sessions scan err=%v", err)
			}
			srows.Close()
		}
		detail["sessions"] = sessions

		// Last 5 payments
		payments := []map[string]interface{}{}
		prows, perr := radiusDB.Query(`SELECT amount, plan, method, status, UNIX_TIMESTAMP(created_at)
			FROM payments WHERE mac = ? OR phone = ? ORDER BY id DESC LIMIT 5`, u, phone)
		if perr == nil {
			for prows.Next() {
				var amount float64
				var plan, method, status string
				var ts int64
				if prows.Scan(&amount, &plan, &method, &status, &ts) == nil {
					payments = append(payments, map[string]interface{}{
						"amount": amount, "plan": plan, "method": method, "status": status, "time": ts,
					})
				}
			}
			if err := prows.Err(); err != nil {
				logf("admin/users: payments scan err=%v", err)
			}
			prows.Close()
		}
		detail["payments"] = payments

		out = append(out, detail)
	}
	json.NewEncoder(w).Encode(out)
}

// POST admin/grant {mac, plan} — grant/replace a package (admin comp)
func HandleAdminGrant(w http.ResponseWriter, r *http.Request) {
	if !adminAuth(w, r) {
		return
	}
	var req struct {
		Mac  string `json:"mac"`
		Plan string `json:"plan"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	mac := normalizeMAC(req.Mac)
	req.Plan = strings.TrimSpace(req.Plan)
	if !isValidMAC(mac) || !voucherPlans[req.Plan] {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "Invalid MAC or unknown plan."})
		return
	}

	if err := GrantAccess(mac, "", 0, req.Plan); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	recordPayment("", "", mac, 0, req.Plan, "admin")
	logf("admin: granted mac=%s plan=%q", mac, req.Plan)
	json.NewEncoder(w).Encode(map[string]string{"status": "granted"})
}

// POST admin/addtime {mac, minutes} — top up remaining Session-Timeout
func HandleAdminAddTime(w http.ResponseWriter, r *http.Request) {
	if !adminAuth(w, r) {
		return
	}
	var req struct {
		Mac     string `json:"mac"`
		Minutes int    `json:"minutes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	mac := normalizeMAC(req.Mac)
	if !isValidMAC(mac) || req.Minutes <= 0 || req.Minutes > 43200 {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "Invalid MAC or minutes (1..43200)."})
		return
	}
	InitRadiusDB()
	res, err := radiusDB.Exec(
		"UPDATE radreply SET value = CAST(value AS UNSIGNED) + ? WHERE username = ? AND attribute = 'Session-Timeout'",
		req.Minutes*60, strings.ToUpper(mac),
	)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(map[string]string{"error": "User has no time-based package to extend."})
		return
	}
	logf("admin: added %d min to mac=%s", req.Minutes, mac)
	json.NewEncoder(w).Encode(map[string]string{"status": "added"})
}

// POST admin/kick {mac} — purge access rows AND drop the live session
func HandleAdminKick(w http.ResponseWriter, r *http.Request) {
	if !adminAuth(w, r) {
		return
	}
	var req struct {
		Mac    string `json:"mac"`
		Router string `json:"router,omitempty"` // site key, defaults to 192.168.88.1
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	mac := normalizeMAC(req.Mac)
	if !isValidMAC(mac) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if req.Router == "" {
		req.Router = "192.168.88.1"
	}
	InitRadiusDB()
	username := strings.ToUpper(mac)
	radiusDB.Exec("DELETE FROM radcheck WHERE username = ?", username)
	radiusDB.Exec("DELETE FROM radreply WHERE username = ?", username)

	// Best-effort live disconnect via the helper -> MikroTik REST
	helper := strings.TrimSuffix(os.Getenv("DEVICE_HELPER_URL"), "/devices")
	if helper != "" && os.Getenv("DEVICE_HELPER_SECRET") != "" {
		if discReq, err := http.NewRequest("POST",
			helper+"/disconnect?router="+url.QueryEscape(req.Router)+"&mac="+url.QueryEscape(username), nil); err == nil {
			discReq.Header.Set("X-Helper-Secret", os.Getenv("DEVICE_HELPER_SECRET"))
			client := &http.Client{Timeout: 6 * time.Second}
			if resp, err := client.Do(discReq); err == nil {
				resp.Body.Close()
			} else {
				logf("admin: helper disconnect failed mac=%s err=%v", mac, err)
			}
		}
	}

	logf("admin: kicked mac=%s", mac)
	json.NewEncoder(w).Encode(map[string]string{"status": "kicked"})
}

// GET admin/vouchers?status=unused|used|revoked|all
func HandleAdminVoucherList(w http.ResponseWriter, r *http.Request) {
	if !adminAuth(w, r) {
		return
	}
	InitRadiusDB()
	ensureVoucherTable()

	status := r.URL.Query().Get("status")
	where := ""
	arg := []interface{}{}
	if status == "unused" || status == "used" || status == "revoked" {
		where = "WHERE status = ?"
		arg = append(arg, status)
	}

	rows, err := radiusDB.Query(`SELECT code, plan, amount, max_uses, used_count, status,
			UNIX_TIMESTAMP(created_at), IFNULL(UNIX_TIMESTAMP(used_at),0), IFNULL(used_by,''),
		IFNULL(UNIX_TIMESTAMP(valid_until),0)
	FROM vouchers `+where+` ORDER BY id DESC LIMIT 200`, arg...)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	out := []map[string]interface{}{}
	for rows.Next() {
		var code, plan, status, usedBy string
		var amount float64
		var maxUses, usedCount int
		var created, used, validUntil int64
		if rows.Scan(&code, &plan, &amount, &maxUses, &usedCount, &status, &created, &used, &usedBy, &validUntil) == nil {
			out = append(out, map[string]interface{}{
				"code": code, "plan": plan, "amount": amount, "max_uses": maxUses,
				"used_count": usedCount, "status": status,
				"created_at": created, "used_at": used, "used_by": usedBy,
				"valid_until": validUntil,
			})
		}
	}
	if err := rows.Err(); err != nil {
		logf("admin/vouchers: iterate err=%v", err)
	}
	json.NewEncoder(w).Encode(out)
}

// POST admin/vouchers/revoke {code}
func HandleAdminVoucherRevoke(w http.ResponseWriter, r *http.Request) {
	if !adminAuth(w, r) {
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	InitRadiusDB()
	ensureVoucherTable()
	code := strings.ToUpper(strings.TrimSpace(req.Code))
	res, err := radiusDB.Exec("UPDATE vouchers SET status='revoked' WHERE code = ? AND status = 'unused'", code)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]string{"error": "Code not found or already used."})
		return
	}
	logf("admin: revoked voucher code=%s", code)
	json.NewEncoder(w).Encode(map[string]string{"status": "revoked"})
}

// GET /api/qr?voucher=CODE — returns a PNG QR code
func HandleQR(w http.ResponseWriter, r *http.Request) {
    code := strings.TrimSpace(r.URL.Query().Get("voucher"))
    if code == "" {
        w.WriteHeader(http.StatusBadRequest)
        return
    }

    target := "http://hotspot.wifi/login?dst=" + url.QueryEscape(
		"http://hotspot.wifi/?voucher="+url.QueryEscape(code)+"&activate=true",
	)

    png, err := qrcode.Encode(target, qrcode.Medium, 256)
    if err != nil {
        w.WriteHeader(http.StatusInternalServerError)
        return
    }

    w.Header().Set("Content-Type", "image/png")
    w.Header().Set("Cache-Control", "public, max-age=86400")
    w.Write(png)
}

// POST admin/refund {id} — mark a payment refunded (actual M-Pesa reversal
// is done manually on your Till; this keeps the ledger honest)
func HandleAdminRefund(w http.ResponseWriter, r *http.Request) {
	if !adminAuth(w, r) {
		return
	}
	var req struct {
		ID int `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ID <= 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	InitRadiusDB()
	ensurePaymentsTable()
	res, err := radiusDB.Exec("UPDATE payments SET status='refunded' WHERE id = ? AND status = 'completed'", req.ID)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]string{"error": "Payment not found or already refunded."})
		return
	}
	logf("admin: refunded payment id=%d", req.ID)
	json.NewEncoder(w).Encode(map[string]string{"status": "refunded"})
}

// POST admin/sms {phone, message} — manual message to a customer
func HandleAdminSMS(w http.ResponseWriter, r *http.Request) {
	if !adminAuth(w, r) {
		return
	}
	var req struct {
		Phone   string `json:"phone"`
		Message string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if !isValidPhone(req.Phone) || strings.TrimSpace(req.Message) == "" {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "Invalid phone or empty message."})
		return
	}
	if err := sendSMS(req.Phone, req.Message); err != nil {
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	logf("admin: sms sent to=%s", formatKenyanPhone(req.Phone))
	json.NewEncoder(w).Encode(map[string]string{"status": "sent"})
}

// GET admin/plans — the authoritative plan list for the admin UI.
// admin.js fetches this on login instead of hardcoding PLANS.
func HandleAdminPlans(w http.ResponseWriter, r *http.Request) {
	if !adminAuth(w, r) {
		return
	}
	json.NewEncoder(w).Encode(AllPlans)
}
