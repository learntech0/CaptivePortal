package backend

// Payments ledger: every M-Pesa callback, voucher redemption and admin
// grant lands here. This powers the admin dashboard's revenue views and
// is your audit trail when a customer complains.

var paymentsTableEnsured bool

func ensurePaymentsTable() {
	if paymentsTableEnsured {
		return
	}
	InitRadiusDB()
	_, err := radiusDB.Exec(`
		CREATE TABLE IF NOT EXISTS payments (
			id INT AUTO_INCREMENT PRIMARY KEY,
			checkout_id VARCHAR(64) NULL,
			phone VARCHAR(16) NOT NULL DEFAULT '',
			mac VARCHAR(32) NOT NULL,
			amount DECIMAL(10,2) NOT NULL DEFAULT 0,
			plan VARCHAR(64) NOT NULL,
			method ENUM('mpesa','voucher','admin') NOT NULL,
			status ENUM('completed','refunded') NOT NULL DEFAULT 'completed',
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			INDEX idx_created (created_at),
			INDEX idx_phone (phone),
			INDEX idx_mac (mac)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
	`)
	if err != nil {
		logf("payments: table ensure failed err=%v", err)
	} else {
		paymentsTableEnsured = true
	}
}

// recordPayment writes a completed payment row. Never fails the caller:
// the ledger is important, but a slow/failed insert must not break a
// customer's activation.
func recordPayment(checkoutID, phone, mac string, amount float64, plan, method string) {
	ensurePaymentsTable()
	_, err := radiusDB.Exec(
		"INSERT INTO payments (checkout_id, phone, mac, amount, plan, method) VALUES (?,?,?,?,?,?)",
		checkoutID, phone, mac, amount, plan, method,
	)
	if err != nil {
		logf("payments: insert failed mac=%s err=%v", mac, err)
	}
}