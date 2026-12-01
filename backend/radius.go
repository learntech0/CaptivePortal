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
	username := strings.ToUpper(mac)

	var totalTimeoutStr string
	err := radiusDB.QueryRow("SELECT value FROM radreply WHERE username = ? AND attribute = 'Session-Timeout'", username).Scan(&totalTimeoutStr)
	if err != nil {
		return 0 // User not found (already deleted)
	}
	totalTimeout, _ := strconv.Atoi(totalTimeoutStr)

	// Check if there is an active session in radacct to subtract used time
	var usedSeconds int
	err = radiusDB.QueryRow("SELECT IFNULL(acctsessiontime, 0) FROM radacct WHERE username = ? AND acctstoptime IS NULL ORDER BY radacctid DESC LIMIT 1", username).Scan(&usedSeconds)

	remaining := totalTimeout - usedSeconds

	if remaining <= 0 {
		// TIME IS UP! Delete the user so MikroTik cannot re-authenticate them.
		radiusDB.Exec("DELETE FROM radcheck WHERE username = ?", username)
		radiusDB.Exec("DELETE FROM radreply WHERE username = ?", username)
		return 0
	}

	return remaining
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
