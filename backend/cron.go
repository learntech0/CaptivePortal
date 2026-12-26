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

func HandleCron(w http.ResponseWriter, r *http.Request) {
	// Security check: Only allow the VPS to trigger this
	secret := os.Getenv("CRON_SECRET")
	if secret == "" || !constantTimeEqual(r.Header.Get("X-Cron-Secret"), secret) {
		w.WriteHeader(http.StatusForbidden)
		return
	}

	InitRadiusDB()

	// ---------------------------------------------------------------------
	// STEP 0: close stale open sessions.
	//
	// MikroTik stops sending Interim-Updates when a device disconnects or
	// the router reboots without a Stop packet. Those rows stay with
	// acctstoptime IS NULL forever and cause liveSessions > 0 for every
	// subsequent /api/status call. Any session whose last update is more
	// than 10 minutes old is presumed dead.
	// ---------------------------------------------------------------------
	if _, err := radiusDB.Exec(`
		UPDATE radacct
		SET acctstoptime = UNIX_TIMESTAMP(),
		    acctterminatecause = 'Stale-Session'
		WHERE acctstoptime IS NULL
		  AND acctupdatetime < (UNIX_TIMESTAMP() - 300)
	`); err != nil {
		logf("cron: stale session sweep failed err=%v", err)
	}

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
	// Split into SELECT (victims) then DELETE (by username). Doing it in one
	// DELETE ... JOIN with a self-referencing subquery against radcheck
	// triggers MySQL Error 1093. Splitting avoids that restriction and lets
	// us log each purged username for auditing.
	//
	// Rule 1 and Rule 2 sum only sessions at/after Purchase-Time so old
	// sessions from previous purchases don't count against a fresh purchase.
	// Rule 1b (the old "latest session start + timeout < now - 300" check)
	// was redundant and has been removed.
	// ---------------------------------------------------------------------
	purgeQuery := `
		SELECT DISTINCT rc.username
		FROM radcheck rc
		JOIN radreply rr ON rc.username = rr.username
		WHERE (
			-- Rule 1: time budget truly exhausted (sum of sessions since
			-- Purchase-Time reaches Session-Timeout).
			(
				rr.attribute = 'Session-Timeout'
				AND EXISTS (
					SELECT 1 FROM radacct ra
					WHERE ra.username = rc.username
					  AND ra.acctstarttime >= COALESCE(
							(SELECT CAST(value AS UNSIGNED) FROM radcheck rcp
							 WHERE rcp.username = rc.username AND rcp.attribute = 'Purchase-Time'),
							0
						  )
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

			-- Rule 2: DATA budget truly exhausted (octets since purchase
			-- reach Mikrotik-Total-Limit + Gigawords * 2^32)
			(
				rr.attribute = 'Mikrotik-Total-Limit'
				AND EXISTS (
					SELECT 1 FROM radacct ra
					WHERE ra.username = rc.username
					AND ra.acctstarttime >= COALESCE(
							(SELECT CAST(value AS UNSIGNED) FROM radcheck rcp
							WHERE rcp.username = rc.username AND rcp.attribute = 'Purchase-Time'),
							0
						)
					HAVING IFNULL(SUM(ra.acctinputoctets + ra.acctoutputoctets), 0) >= (
						CAST(rr.value AS UNSIGNED)
						+ 4294967296 * COALESCE(
							(SELECT CAST(value AS UNSIGNED) FROM radreply rrg
							WHERE rrg.username = rc.username AND rrg.attribute = 'Mikrotik-Total-Limit-Gigawords'),
							0
						)
					)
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

			-- Rule 3: Unlimited+ (active time only) - ended by limit kick OR
			-- offline after cumulative session time reaches the uptime cap.
			(
				rr.attribute = 'Mikrotik-Total-Limit-Uptime'
				AND NOT EXISTS (
					SELECT 1 FROM radacct ra
					WHERE ra.username = rc.username AND ra.acctstoptime IS NULL
				)
				AND (
					EXISTS (
						SELECT 1 FROM radacct ra
						WHERE ra.username = rc.username
						  AND ra.acctstoptime IS NOT NULL
						  AND ra.acctterminatecause IN ('Session-Timeout', 'Idle-Timeout')
						  AND ra.acctstoptime < (UNIX_TIMESTAMP() - 300)
					)
					OR EXISTS (
						SELECT 1 FROM radacct ra
						WHERE ra.username = rc.username
						  AND ra.acctstarttime >= COALESCE(
								(SELECT CAST(value AS UNSIGNED) FROM radcheck rcp
								 WHERE rcp.username = rc.username AND rcp.attribute = 'Purchase-Time'),
								0
							  )
						HAVING IFNULL(SUM(ra.acctsessiontime), 0) >= CAST(rr.value AS UNSIGNED)
					)
				)
			)
		)
	`
	rows2, err := radiusDB.Query(purgeQuery)
	if err != nil {
		logf("cron: purge scan failed err=%v", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	purgeUsers := []string{}
	for rows2.Next() {
		var u string
		if err := rows2.Scan(&u); err == nil {
			purgeUsers = append(purgeUsers, u)
		}
	}
	if err := rows2.Err(); err != nil {
		rows2.Close()
		logf("cron: purge iteration failed err=%v", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	rows2.Close()

	var purgedRows int64
	for _, u := range purgeUsers {
		r1, e1 := radiusDB.Exec("DELETE FROM radcheck WHERE username = ?", u)
		r2, e2 := radiusDB.Exec("DELETE FROM radreply WHERE username = ?", u)
		if e1 != nil || e2 != nil {
			logf("cron: purge failed user=%s err1=%v err2=%v", u, e1, e2)
			continue
		}
		a1, _ := r1.RowsAffected()
		a2, _ := r2.RowsAffected()
		purgedRows += a1 + a2
		logf("cron: purged user=%s radcheck=%d radreply=%d", u, a1, a2)
	}

	logf("cron: cleaned %d expired rows, %d stale purchase rows (%d users)",
		purgedRows, staleRemoved, len(stale))
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"status":               "cleaned",
		"expired_rows":         purgedRows,
		"stale_purchase_users": len(stale),
	})
}