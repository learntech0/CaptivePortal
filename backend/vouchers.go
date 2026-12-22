package backend

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"strings"
)

// Plans a voucher may grant. Must match the descriptions in GrantAccess
// (radius.go) EXACTLY — a typo would silently grant the wrong package
// (GrantAccess falls back to a default for unknown descriptions).
var voucherPlans = map[string]bool{
	// Unlimited
	"10 Mins": true, "25 Mins": true, "1 Hour": true,
	"3 Hours": true, "12 Hours": true, "24 Hours": true,
	// Unlimited+ (active time)
	"10 Active Mins": true, "25 Active Mins": true, "1 Active Hour": true,
	"3 Active Hours": true, "12 Active Hours": true, "24 Active Hours": true,
	// Data
	"200MB 1 Hr": true, "500MB 3 Hrs": true, "1Gb 8 Hrs": true,
	"2Gb 1 Day": true, "5Gb 3 Days": true,
	// Data+
	"200MB 1 Day": true, "450MB 3 Days": true, "1Gb 1 Week": true,
	"2Gb 2 Weeks": true, "3Gb 1 Month": true,
}

var voucherTableEnsured bool

func ensureVoucherTable() {
	if voucherTableEnsured {
		return
	}
	InitRadiusDB()
	_, err := radiusDB.Exec(`
		CREATE TABLE IF NOT EXISTS vouchers (
			id INT AUTO_INCREMENT PRIMARY KEY,
			code VARCHAR(32) NOT NULL UNIQUE,
			plan VARCHAR(64) NOT NULL,
			amount DECIMAL(10,2) NOT NULL DEFAULT 0,
			status ENUM('unused','used','revoked') NOT NULL DEFAULT 'unused',
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			used_at TIMESTAMP NULL DEFAULT NULL,
			used_by VARCHAR(64) NULL,
			INDEX idx_status (status)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
	`)
	if err != nil {
		logf("vouchers: table ensure failed err=%v", err)
	} else {
		voucherTableEnsured = true
	}
}

// ---------------------------------------------------------------------------
// Voucher redemption (public — called from the hotspot page)
// ---------------------------------------------------------------------------

func HandleVoucher(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ensureVoucherTable()

	var req VoucherRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	mac := normalizeMAC(req.Mac)
	if !isValidMAC(mac) {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"status": "error", "message": "Invalid device MAC."})
		return
	}
	code := strings.ToUpper(strings.TrimSpace(req.Code))

	var plan, status string
	err := radiusDB.QueryRow("SELECT plan, status FROM vouchers WHERE code = ?", code).Scan(&plan, &status)
	if err == sql.ErrNoRows {
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(map[string]string{"status": "error", "message": "Voucher code not found."})
		return
	}
	if err != nil {
		logf("voucher: lookup failed code=%s err=%v", code, err)
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"status": "error", "message": "Lookup failed."})
		return
	}
	if status != "unused" {
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]string{"status": "error", "message": "Voucher has already been used."})
		return
	}

	// Atomically claim the voucher: only ONE concurrent request can win the
	// UPDATE, so a code can never be redeemed twice at the same instant.
	res, err := radiusDB.Exec(
		"UPDATE vouchers SET status='used', used_at=NOW(), used_by=? WHERE code=? AND status='unused'",
		strings.ToUpper(mac), code,
	)
	if err != nil {
		logf("voucher: claim failed code=%s err=%v", code, err)
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"status": "error", "message": "Redemption failed."})
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]string{"status": "error", "message": "Voucher has already been used."})
		return
	}

	if err := GrantAccess(mac, "", 0, plan); err != nil {
		// Roll the claim back so a transient failure doesn't burn the voucher.
		radiusDB.Exec("UPDATE vouchers SET status='unused', used_at=NULL, used_by=NULL WHERE code=?", code)
		logf("voucher: GrantAccess failed code=%s mac=%s err=%v", code, mac, err)
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"status": "error", "message": "Failed to activate voucher. Try again."})
		return
	}

	logf("voucher: redeemed code=%s plan=%q mac=%s", code, plan, mac)
	json.NewEncoder(w).Encode(map[string]interface{}{"status": "success", "plan": plan})
}

// ---------------------------------------------------------------------------
// Voucher generation (admin — protect with ADMIN_SECRET)
// ---------------------------------------------------------------------------

type GenerateVouchersRequest struct {
	Plan   string  `json:"plan"`             // must exist in voucherPlans
	Count  int     `json:"count"`            // 1..500 per batch
	Amount float64 `json:"amount,omitempty"` // face value, record-keeping only
	Prefix string  `json:"prefix,omitempty"` // e.g. "WIFI" -> WIFI-XXXX-XXXX
}

// No 0/O, 1/I/L — safe to read aloud or print on scratch cards.
const voucherAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

func generateVoucherCode(prefix string) string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		panic("vouchers: crypto/rand unavailable: " + err.Error())
	}
	var b strings.Builder
	if prefix != "" {
		b.WriteString(prefix)
		b.WriteByte('-')
	}
	for i := 0; i < 8; i++ {
		if i == 4 {
			b.WriteByte('-')
		}
		b.WriteByte(voucherAlphabet[int(buf[i])%len(voucherAlphabet)])
	}
	return b.String()
}

func HandleGenerateVouchers(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	secret := os.Getenv("ADMIN_SECRET")
	if secret == "" || r.Header.Get("X-Admin-Secret") != secret {
		w.WriteHeader(http.StatusForbidden)
		return
	}

	ensureVoucherTable()

	var req GenerateVouchersRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	req.Plan = strings.TrimSpace(req.Plan)
	if !voucherPlans[req.Plan] {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "Unknown plan. Use the exact package description, e.g. \"1 Hour\"."})
		return
	}
	if req.Count < 1 || req.Count > 500 {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "Count must be between 1 and 500."})
		return
	}

	prefix := strings.ToUpper(strings.TrimSpace(req.Prefix))

	tx, err := radiusDB.Begin()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare("INSERT INTO vouchers (code, plan, amount) VALUES (?, ?, ?)")
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	defer stmt.Close()

	codes := make([]string, 0, req.Count)
	for i := 0; i < req.Count; i++ {
		// A random collision with an existing code is astronomically unlikely,
		// but UNIQUE enforces it — retry a few times instead of failing.
		var code string
		inserted := false
		for attempt := 0; attempt < 5 && !inserted; attempt++ {
			code = generateVoucherCode(prefix)
			if _, err := stmt.Exec(code, req.Plan, req.Amount); err == nil {
				inserted = true
			} else if !strings.Contains(err.Error(), "Duplicate entry") {
				logf("vouchers: insert failed err=%v", err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		}
		if !inserted {
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]string{"error": "Could not generate unique codes, try again."})
			return
		}
		codes = append(codes, code)
	}

	if err := tx.Commit(); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	logf("vouchers: generated %d codes plan=%q amount=%v", req.Count, req.Plan, req.Amount)
	json.NewEncoder(w).Encode(map[string]interface{}{"codes": codes})
}