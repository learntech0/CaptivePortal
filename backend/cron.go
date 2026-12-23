package backend

import (
	"encoding/json"
	"net/http"
	"os"
)

// Extra time (beyond the plan's own window) a user who has PAID but NEVER
// connected gets to make their first connection. Covers "paid on the couch,
// walked to the shop / TV booted slowly" scenarios.
const purchaseGraceSeconds = 3600 // 1 hour

// First-connect window for plans that have no Session-Timeout row
// (Unlimited+ active-time plans), in seconds.
const defaultFirstConnectWindow = 86400 // 24 hours

// Extra time after a session ends before the user is purged. Lets brief
// disconnects (laptop sleep, roaming) reconnect without losing the package.
const disconnectGraceSeconds = 300 // 5 minutes

func HandleCron(w http.ResponseWriter, r *http.Request) {
	// Security check: Only allow the VPS to trigger this
	secret := os.Getenv("CRON_SECRET")
	if secret == "" || r.Header.Get("X-Cron-Secret") != secret {
		w.WriteHeader(http.StatusForbidden)
		return
	}

	InitRadiusDB()

	// ---------------------------------------------------------------------
	// STEP 1: expire "paid but NEVER connected" purchases.
	//
	// A purchase dies only when the user has no radacct rows at all AND the
	// first-connect window has passed:
	//     window = Session-Timeout (plan duration) or 24h for uptime plans
	//     deadline = purchase time + window + purchaseGraceSeconds
	//
	// This stops pay-but-never-connect users from holding capacity slots
	// forever, while never cutting someone who still had time to connect.
	// Every expired username is logged so it can be refunded manually.
	// ---------------------------------------------------------------------
	staleQuery := `
		SELECT DISTINCT rc.username
		FROM radcheck rc
		LEFT JOIN radreply rr_t
			ON rr_t.username = rc.username AND rr_t.attribute = 'Session-Timeout'
		WHERE rc.attribute = 'Purchase-Time'
			AND (CAST(rc.value AS UNSIGNED)
				 + CAST(COALESCE(rr_t.value, ?) AS UNSIGNED)) < (UNIX_TIMESTAMP() - ?)
			AND NOT EXISTS (SELECT 1 FROM radacct ra WHERE ra.username = rc.username)
	`
	rows, err := radiusDB.Query(staleQuery, defaultFirstConnectWindow, purchaseGraceSeconds)
	if err != nil {
		logf("cron: stale-purchase scan failed err=%v", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

		stale := []string{}
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err == nil {
			stale = append(stale, u)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		logf("cron: stale-purchase iteration failed err=%v", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	rows.Close()

	var staleRemoved int64
	for _, u := range stale {
		// Refund trail: log every expired purchase with its username.
		logf("cron: expired never-connected purchase username=%s (refund candidate)", u)
		r1, err1 := radiusDB.Exec("DELETE FROM radcheck WHERE username = ?", u)
		r2, err2 := radiusDB.Exec("DELETE FROM radreply WHERE username = ?", u)
		if err1 != nil || err2 != nil {
			logf("cron: failed removing stale user=%s err1=%v err2=%v", u, err1, err2)
			continue
		}
		a1, _ := r1.RowsAffected()
		a2, _ := r2.RowsAffected()
		staleRemoved += a1 + a2
	}

	// ---------------------------------------------------------------------
	// STEP 2: purge users whose purchased resource is genuinely exhausted.
	//
	// All rules share two guards:
	//   - NEVER touch a user with an open session (acctstoptime IS NULL)
	//   - wait disconnectGraceSeconds after the last session stopped, so a
	//     brief disconnect followed by reconnect is not purged.
	// ---------------------------------------------------------------------
	query := `
		DELETE rc, rr
		FROM radcheck rc
		JOIN radreply rr ON rc.username = rr.username
		WHERE (
			-- Rule 1: time budget truly exhausted (SUM of ALL session times
			-- reaches Session-Timeout). Disconnecting no longer deletes.
			(
				rr.attribute = 'Session-Timeout'
				AND EXISTS (
					SELECT 1 FROM radacct ra
					WHERE ra.username = rc.username
					HAVING IFNULL(SUM(ra.acctsessiontime), 0) >= CAST(rr.value AS UNSIGNED)
				)
				AND NOT EXISTS (
					SELECT 1 FROM radacct ra
					WHERE ra.username = rc.username AND ra.acctstoptime IS NULL
				)
				AND EXISTS (
					SELECT 1 FROM radacct ra
					WHERE ra.username = rc.username
					HAVING MAX(ra.acctstoptime) IS NOT NULL
						AND MAX(ra.acctstoptime) < (UNIX_TIMESTAMP() - 300)
				)
			)

			OR

			-- Rule 1b: purchase window passed (user connected at least once,
			-- but latest session start + plan duration is long past).
			(
				rr.attribute = 'Session-Timeout'
				AND EXISTS (
					SELECT 1 FROM radacct ra
					WHERE ra.username = rc.username
					HAVING MAX(ra.acctstarttime) IS NOT NULL
						AND (MAX(ra.acctstarttime) + CAST(rr.value AS UNSIGNED)) < (UNIX_TIMESTAMP() - 300)
				)
				AND NOT EXISTS (
					SELECT 1 FROM radacct ra
					WHERE ra.username = rc.username AND ra.acctstoptime IS NULL
				)
			)

			OR

			-- Rule 2: DATA budget truly exhausted (sum of all octets across
			-- all sessions reaches Mikrotik-Total-Limit), regardless of the
			-- termination cause MikroTik reported. Leftover data after a
			-- time-cap cutoff is preserved until the window rule removes it.
			(
				rr.attribute = 'Mikrotik-Total-Limit'
				AND EXISTS (
					SELECT 1 FROM radacct ra
					WHERE ra.username = rc.username
					HAVING IFNULL(SUM(ra.acctinputoctets + ra.acctoutputoctets), 0) >= CAST(rr.value AS UNSIGNED)
				)
				AND NOT EXISTS (
					SELECT 1 FROM radacct ra
					WHERE ra.username = rc.username AND ra.acctstoptime IS NULL
				)
				AND EXISTS (
					SELECT 1 FROM radacct ra
					WHERE ra.username = rc.username
					HAVING MAX(ra.acctstoptime) IS NOT NULL
						AND MAX(ra.acctstoptime) < (UNIX_TIMESTAMP() - 300)
				)
			)

			OR

			-- Rule 3: Unlimited+ (active time only) - ended by limit kick.
			(
				rr.attribute = 'Mikrotik-Total-Limit-Uptime'
				AND EXISTS (
					SELECT 1 FROM radacct ra
					WHERE ra.username = rc.username
					AND ra.acctstoptime IS NOT NULL
					AND ra.acctterminatecause = 'Session-Timeout'
					AND ra.acctstoptime < (UNIX_TIMESTAMP() - 300)
				)
				AND NOT EXISTS (
					SELECT 1 FROM radacct ra
					WHERE ra.username = rc.username AND ra.acctstoptime IS NULL
				)
			)
		);
	`

	res, err := radiusDB.Exec(query)
	if err != nil {
		logf("cron: cleanup failed err=%v", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	affected, _ := res.RowsAffected()
	logf("cron: cleaned %d expired rows, %d stale purchase rows (%d users)", affected, staleRemoved, len(stale))
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"status":               "cleaned",
		"expired_rows":         affected,
		"stale_purchase_users": len(stale),
	})
}