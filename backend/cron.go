package backend

import (
	"net/http"
	"os"
)

func HandleCron(w http.ResponseWriter, r *http.Request) {
	// Security check: Only allow the VPS to trigger this
	// We will set CRON_SECRET in Vercel environment variables
	secret := os.Getenv("CRON_SECRET")
	if secret == "" || r.Header.Get("X-Cron-Secret") != secret {
		w.WriteHeader(http.StatusForbidden)
		return
	}

	InitRadiusDB()

	// This query finds all users who have a Session-Timeout
	// and whose most recent session ended (acctstoptime IS NOT NULL)
	// OR whose total time + start time has passed.
	// It deletes them from both radcheck and radreply.
	query := `
		DELETE rc, rr
		FROM radcheck rc
		JOIN radreply rr ON rc.username = rr.username
		LEFT JOIN radacct ra ON rc.username = ra.username
		WHERE (
			-- Rule 1: Unlimited (time only) - expired by Session-Timeout
			(rr.attribute = 'Session-Timeout' AND (
				ra.acctstoptime IS NOT NULL
				OR (ra.acctstarttime IS NOT NULL AND (ra.acctstarttime + CAST(rr.value AS UNSIGNED)) < UNIX_TIMESTAMP())
			))

			OR
			
			-- Rule 2: Data (time+data) and Data+ (data only)
			(rr.attribute = 'Mikrotik-Total-Limit'
			AND ra.acctstoptime IS NOT NULL
			AND ra.acctterminatecause = 'Session-Timeout'
			AND ra.acctstoptime < (UNIX_TIMESTAMP() - 300))

			OR

			-- Rule 3: Unlimited+ (active time only)
			(rr.attribute = 'Mikrotik-Total-Limit-Uptime'
			AND ra.acctstoptime IS NOT NULL
			AND ra.acctterminatecause = 'Session-Timeout'
			AND ra.acctstoptime < (UNIX_TIMESTAMP() - 300))
		);
	`

	res, err := radiusDB.Exec(query)
	if err != nil {
		logf("cron: cleanup failed err=%v", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	affected, _ := res.RowsAffected()
	logf("cron: cleaned %d expired users", affected)
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"status":"cleaned"}`))
}
