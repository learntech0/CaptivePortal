package backend

import (
	"database/sql"
	"fmt"
	_ "github.com/go-sql-driver/mysql"
	"os"
	"strconv"
	"strings"
	"time"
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
		return 0 // User not found
	}
	totalTimeout, _ := strconv.Atoi(totalTimeoutStr)

	// Check if there is an active session
	var usedSeconds int
	var acctStartTime int64
	err = radiusDB.QueryRow("SELECT IFNULL(acctsessiontime, 0), IFNULL(acctstarttime, 0) FROM radacct WHERE username = ? AND acctstoptime IS NULL ORDER BY radacctid DESC LIMIT 1", username).Scan(&usedSeconds, &acctStartTime)

	// If there is no active session, return the full time (they haven't started yet)
	if err != nil || acctStartTime == 0 {
		return totalTimeout
	}

	// If there is an active session, we use the database's used seconds.
	remaining := totalTimeout - usedSeconds

	if remaining <= 0 {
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

	// Check existing time for stacking
	var existingTimeoutStr string
	err = tx.QueryRow("SELECT value FROM radreply WHERE username = ? AND attribute = 'Session-Timeout'", username).Scan(&existingTimeoutStr)

	totalTimeout := newTimeoutSeconds
	if err == nil && existingTimeoutStr != "" {
		oldTimeout, _ := strconv.Atoi(existingTimeoutStr)
		totalTimeout += oldTimeout
	}

	for _, table := range []string{"radcheck", "radreply"} {
		tx.Exec(fmt.Sprintf("DELETE FROM %s WHERE username = ?", table), username)
	}

	// 1. Auth
	if _, err := tx.Exec("INSERT INTO radcheck (username, attribute, op, value) VALUES (?, 'Cleartext-Password', ':=', ?)", username, password); err != nil {
		return err
	}

	// 2. Time Limit
	if _, err := tx.Exec("INSERT INTO radreply (username, attribute, op, value) VALUES (?, 'Session-Timeout', ':=', ?)", username, fmt.Sprintf("%d", totalTimeout)); err != nil {
		return err
	}

	// 3. SPEED LIMIT (10Mbps Up and Down)
	// MikroTik expects the format "Rx-Rate/Tx-Rate" e.g., "10M/10M"
	if _, err := tx.Exec("INSERT INTO radreply (username, attribute, op, value) VALUES (?, 'Mikrotik-Rate-Limit', ':=', ?)", username, "10M/10M"); err != nil {
		return err
	}

	return tx.Commit()
}

// GetActiveUserCount counts how many users currently have time left in the system.
func GetActiveUserCount() int {
	InitRadiusDB()
	// We count rows in radreply because every active user has a Session-Timeout
	var count int
	err := radiusDB.QueryRow("SELECT COUNT(*) FROM radreply WHERE attribute = 'Session-Timeout'").Scan(&count)
	if err != nil {
		return 0
	}
	return count
}

// IsCapacityReached checks the manual limit based on the day of the week
func IsCapacityReached() bool {
	// Weekends: Saturday (6) and Sunday (0)
	isWeekend := time.Now().Weekday() == time.Saturday || time.Now().Weekday() == time.Sunday

	maxDevices := 0
	if isWeekend {
		// Read weekend limit from environment variable
		val := os.Getenv("MAX_DEVICES_WEEKEND")
		if val != "" {
			maxDevices, _ = strconv.Atoi(val)
		}
	} else {
		// Read weekday limit from environment variable
		val := os.Getenv("MAX_DEVICES_WEEKDAY")
		if val != "" {
			maxDevices, _ = strconv.Atoi(val)
		}
	}

	// If the env vars aren't set, we default to unlimited to prevent breaking the site
	if maxDevices == 0 {
		return false
	}

	activeUsers := GetActiveUserCount()

	if activeUsers >= maxDevices {
		logf("capacity: Reached limit. Active=%d, Max=%d, Weekend=%v", activeUsers, maxDevices, isWeekend)
		return true
	}
	return false
}
