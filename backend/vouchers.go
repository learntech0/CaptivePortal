package backend

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"
)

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
			max_uses INT NOT NULL DEFAULT 1,
			used_count INT NOT NULL DEFAULT 0,
			valid_until TIMESTAMP NULL DEFAULT NULL,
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
// Voucher / promo redemption (public — called from the hotspot page)
//
// One-time code : max_uses = 1, valid_until = NULL
// Promo code    : max_uses > 1 and/or valid_until set (e.g. "FREE10",
//                 500 uses, expires Sunday night)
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
	var maxUses, usedCount int
	var faceValue float64
	var validUntil sql.NullTime
	err := radiusDB.QueryRow(
		"SELECT plan, status, max_uses, used_count, valid_until, amount FROM vouchers WHERE code = ?", code,
	).Scan(&plan, &status, &maxUses, &usedCount, &validUntil, &faceValue)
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
	if status == "revoked" {
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]string{"status": "error", "message": "This code has been revoked."})
		return
	}
	if status == "used" || usedCount >= maxUses {
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]string{"status": "error", "message": "Voucher has already been fully used."})
		return
	}
	if validUntil.Valid && !validUntil.Time.After(time.Now()) {
		w.WriteHeader(http.StatusGone)
		json.NewEncoder(w).Encode(map[string]string{"status": "error", "message": "This promo code has expired."})
		return
	}

	// Atomically claim one use: only ONE concurrent request can win the
	// UPDATE (used_count < max_uses re-checks inside the statement).
	res, err := radiusDB.Exec(`
		UPDATE vouchers
		SET used_count = used_count + 1,
		    used_at = NOW(),
		    used_by = ?,
		    status = IF(used_count + 1 >= max_uses, 'used', 'unused')
		WHERE code = ?
		  AND status = 'unused'
		  AND used_count < max_uses
		  AND (valid_until IS NULL OR valid_until > NOW())`,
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
		json.NewEncoder(w).Encode(map[string]string{"status": "error", "message": "Voucher has already been fully used."})
		return
	}

	// Phone is optional. If provided (and not the "000" sentinel), store it
	// in User-Phone so Reconnect can match against it and so the admin can
	// contact the customer later. "000" is never stored.
	phone := ""
	if p := strings.TrimSpace(req.Phone); p != "" && p != "000" {
		phone = formatKenyanPhone(p)
	}

	if err := GrantAccess(mac, phone, 0, plan); err != nil {
		// Roll the claim back so a transient failure doesn't burn the code.
		radiusDB.Exec("UPDATE vouchers SET used_count = used_count - 1, status='unused' WHERE code=?", code)
		logf("voucher: GrantAccess failed code=%s mac=%s err=%v", code, mac, err)
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"status": "error", "message": "Failed to activate. Try again."})
		return
	}

	receiptPhone := ""
	if p := strings.TrimSpace(req.Phone); p != "" && p != "000" {
		receiptPhone = formatKenyanPhone(p)
	}
	recordPayment("", receiptPhone, mac, faceValue, plan, "voucher")
	if receiptPhone != "" {
		SendPaymentReceipt(receiptPhone, faceValue, plan)
	}

	logf("voucher: redeemed code=%s plan=%q mac=%s", code, plan, mac)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"status": "success",
		"plan":   plan,
	})
}

// ---------------------------------------------------------------------------
// Voucher / promo generation (admin — protect with ADMIN_SECRET)
// ---------------------------------------------------------------------------

type GenerateVouchersRequest struct {
	Plan      string  `json:"plan"`                 // must exist in voucherPlans
	Count     int     `json:"count"`                // 1..500 per batch
	Amount    float64 `json:"amount,omitempty"`     // face value, record only
	Prefix    string  `json:"prefix,omitempty"`     // e.g. "WIFI" -> WIFI-XXXX-XXXX
	MaxUses   int     `json:"max_uses,omitempty"`   // >1 makes a shared promo code
	ValidDays int     `json:"valid_days,omitempty"` // >0 makes the code time-limited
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
	if secret == "" || !constantTimeEqual(r.Header.Get("X-Admin-Secret"), secret) {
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
	if req.MaxUses < 1 {
		req.MaxUses = 1
	}

	prefix := strings.ToUpper(strings.TrimSpace(req.Prefix))

	tx, err := radiusDB.Begin()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	defer tx.Rollback()

	var stmt *sql.Stmt
	if req.ValidDays > 0 {
		stmt, err = tx.Prepare("INSERT INTO vouchers (code, plan, amount, max_uses, valid_until) VALUES (?, ?, ?, ?, DATE_ADD(NOW(), INTERVAL ? DAY))")
	} else {
		stmt, err = tx.Prepare("INSERT INTO vouchers (code, plan, amount, max_uses) VALUES (?, ?, ?, ?)")
	}
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	defer stmt.Close()

	codes := make([]string, 0, req.Count)
	for i := 0; i < req.Count; i++ {
		var code string
		inserted := false
		for attempt := 0; attempt < 5 && !inserted; attempt++ {
			code = generateVoucherCode(prefix)
			if req.ValidDays > 0 {
				_, err = stmt.Exec(code, req.Plan, req.Amount, req.MaxUses, req.ValidDays)
			} else {
				_, err = stmt.Exec(code, req.Plan, req.Amount, req.MaxUses)
			}
			if err == nil {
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

	logf("vouchers: generated %d codes plan=%q amount=%v max_uses=%d valid_days=%d",
		req.Count, req.Plan, req.Amount, req.MaxUses, req.ValidDays)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"codes":      codes,
		"max_uses":   req.MaxUses,
		"valid_days": req.ValidDays,
	})
}
