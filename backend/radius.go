package backend

import (
	"database/sql"
	"fmt"
	_ "github.com/go-sql-driver/mysql"
	"os"
	"strconv"
	"strings"
)

var radiusDB *sql.DB

func InitRadiusDB() {
	if radiusDB != nil {
		return
	}
	dsn := os.Getenv("RADIUS_DB_DSN")
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		panic("radius db: " + err.Error())
	}
	radiusDB = db
}

func GetRemainingTime(mac string) int {
	InitRadiusDB()
	username := strings.ToUpper(mac) // Match the case in your DB

	// 1. Get the total purchased time
	var totalTimeoutStr string
	err := radiusDB.QueryRow("SELECT value FROM radreply WHERE username = ? AND attribute = 'Session-Timeout'", username).Scan(&totalTimeoutStr)
	if err != nil {
		return 0 // User not found
	}
	totalTimeout, _ := strconv.Atoi(totalTimeoutStr)

	// 2. Check the active session in radacct to see how much time they've used
	var sessionTimeoutStr string
	var acctStartTime string
	// We check the most recent session that hasn't been stopped
	err = radiusDB.QueryRow(`
		SELECT IFNULL(acctsessiontime, 0), acctstarttime 
		FROM radacct 
		WHERE username = ? AND acctstoptime IS NULL 
		ORDER BY radacctid DESC LIMIT 1`, username).Scan(&sessionTimeoutStr, &acctStartTime)

	if err == nil {
		// User is currently logged in. Calculate time based on when they started.
		// Note: for a robust production app, you would parse acctStartTime and calculate time.Now().Sub(startTime).
		// For simplicity, FreeRADIUS usually updates acctsessiontime via Interim-Updates.
		usedSeconds, _ := strconv.Atoi(sessionTimeoutStr)
		remaining := totalTimeout - usedSeconds
		if remaining > 0 {
			return remaining
		}
		return 0
	}

	// If no active session found in radacct, we need to check if they used it recently.
	// For now, we assume if there is no active session, the time is expired or they haven't started.
	// A simpler approach: If there's no active session, we delete the user so they have to pay again.
	// radiusDB.Exec("DELETE FROM radcheck WHERE username = ?", username)
	// radiusDB.Exec("DELETE FROM radreply WHERE username = ?", username)

	return totalTimeout // Return full time if they haven't started (or if they haven't connected yet)
}

func GrantAccess(mac string, durationMinutes int) error {
	InitRadiusDB()
	username := strings.ToUpper(mac)
	password := strings.ToUpper(mac)
	newTimeoutSeconds := durationMinutes * 60

	tx, err := radiusDB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var existingTimeoutStr string
	err = tx.QueryRow("SELECT value FROM radreply WHERE username = ? AND attribute = 'Session-Timeout'", username).Scan(&existingTimeoutStr)

	totalTimeout := newTimeoutSeconds
	if err == nil && existingTimeoutStr != "" {
		oldTimeout, _ := strconv.Atoi(existingTimeoutStr)
		totalTimeout += oldTimeout // Stack the time!
	}

	for _, table := range []string{"radcheck", "radreply"} {
		tx.Exec(fmt.Sprintf("DELETE FROM %s WHERE username = ?", table), username)
	}

	if _, err := tx.Exec("INSERT INTO radcheck (username, attribute, op, value) VALUES (?, 'Cleartext-Password', ':=', ?)", username, password); err != nil {
		return err
	}

	if _, err := tx.Exec("INSERT INTO radreply (username, attribute, op, value) VALUES (?, 'Session-Timeout', ':=', ?)", username, fmt.Sprintf("%d", totalTimeout)); err != nil {
		return err
	}

	// CAPACITY PLANNING LOGIC (15 users per 100Mbps)
	// You can read this from a config, but we hardcode 10Mbps per user for now.
	// This tells MikroTik to rate limit the user to 10Mbps.
	if _, err := tx.Exec("INSERT INTO radreply (username, attribute, op, value) VALUES (?, 'Mikrotik-Rate-Limit', ':=', ?)", username, "10M/10M"); err != nil {
		return err
	}

	return tx.Commit()
}
