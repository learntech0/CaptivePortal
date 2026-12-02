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
		WHERE rr.attribute = 'Session-Timeout'
		AND (
			-- Only delete if the session actually ended and used up time
			(ra.acctstoptime IS NOT NULL AND ra.acctsessiontime > 10) 
			OR 
			-- OR if the start time + total timeout has passed (for active sessions)
			(ra.acctstarttime IS NOT NULL AND (ra.acctstarttime + CAST(rr.value AS UNSIGNED)) < UNIX_TIMESTAMP())
		);
	`

	_, err := radiusDB.Exec(query)
	if err != nil {
		logf("cron: cleanup failed err=%v", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	logf("cron: expired users cleaned up successfully")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"status":"cleaned"}`))
}
