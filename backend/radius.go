package backend

import (
	"database/sql"
	"fmt"
	"os"
	"time"
	"strconv"
	"strings"

	_ "github.com/go-sql-driver/mysql"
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

func GrantAccess(mac string, phone string, amount float64, description string) error {
	InitRadiusDB()
	username := strings.ToUpper(mac)
	password := strings.ToUpper(mac)

	tx, err := radiusDB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Clean up old entries
	for _, table := range []string{"radcheck", "radreply"} {
		tx.Exec(fmt.Sprintf("DELETE FROM %s WHERE username = ?", table), username)
	}

	// 1. Authentication (MAC as password)
	tx.Exec("INSERT INTO radcheck (username, attribute, op, value) VALUES (?, 'Cleartext-Password', ':=', ?)", username, password)

	// 2. Save Phone Number (for Reconnect feature)
	tx.Exec("INSERT INTO radcheck (username, attribute, op, value) VALUES (?, 'User-Phone', ':=', ?)", username, phone)

	// 3. Determine Logic Based on Description
	// We match the string sent from the frontend to the User Profiles in MikroTik
	var groupName string
	var speed string

	switch description {
	// --- DATA PLANS (100Mbps) ---
	case "200MB 1 Hr":
		groupName = "Data_200MB"
		speed = "100M/100M"
	case "500MB 3 Hrs":
		groupName = "Data_500MB"
		speed = "100M/100M"
	case "1Gb 8 Hrs":
		groupName = "Data_1GB"
		speed = "100M/100M"
	case "2Gb 1 Day":
		groupName = "Data_2GB"
		speed = "100M/100M"
	case "5Gb 3 Days":
		groupName = "Data_5GB"
		speed = "100M/100M"

	// --- DATA+ PLANS (No Expiry, 100Mbps) ---
	case "200MB No Expiry":
		groupName = "DataPlus_200MB"
		speed = "100M/100M"
	case "450MB No Expiry":
		groupName = "DataPlus_450MB"
		speed = "100M/100M"
	case "1Gb No Expiry":
		groupName = "DataPlus_1GB"
		speed = "100M/100M"
	case "2Gb No Expiry":
		groupName = "DataPlus_2GB"
		speed = "100M/100M"
	case "3Gb No Expiry":
		groupName = "DataPlus_3GB"
		speed = "100M/100M"

	// --- UNLIMITED+ PLANS (Active Time only, 10Mbps) ---
	case "8 Active Mins":
		groupName = "Active_8m"
		speed = "10M/10M"
	case "1 Active Hour":
		groupName = "Active_1h"
		speed = "10M/10M"
	case "3 Active Hours":
		groupName = "Active_3h"
		speed = "10M/10M"
	case "12 Active Hours":
		groupName = "Active_12h"
		speed = "10M/10M"
	case "24 Active Hours":
		groupName = "Active_24h"
		speed = "10M/10M"

	// --- UNLIMITED PLANS (Standard Time, 10Mbps) ---
	default:
		// If it doesn't match a data/active plan, we apply a Session-Timeout
		groupName = "" // No group needed, we use Session-Timeout
		speed = "10M/10M"

		var timeout int
		if strings.Contains(description, "8 Mins") {
			timeout = 8 * 60
		}
		if strings.Contains(description, "1 Hour") {
			timeout = 60 * 60
		}
		if strings.Contains(description, "3 Hours") {
			timeout = 180 * 60
		}
		if strings.Contains(description, "12 Hours") {
			timeout = 720 * 60
		}
		if strings.Contains(description, "24 Hours") {
			timeout = 1440 * 60
		}

		// Insert standard time limit
		tx.Exec("INSERT INTO radreply (username, attribute, op, value) VALUES (?, 'Session-Timeout', ':=', ?)", username, fmt.Sprintf("%d", timeout))
	}

	// 4. Apply MikroTik Group (Data/Active Limits)
	if groupName != "" {
		tx.Exec("INSERT INTO radreply (username, attribute, op, value) VALUES (?, 'Mikrotik-Group', ':=', ?)", username, groupName)
		// DO NOT insert Rate-Limit here, let the MikroTik User Profile handle it
	} else {
		// Standard plans use the default group, so we apply Speed via RADIUS
		tx.Exec("INSERT INTO radreply (username, attribute, op, value) VALUES (?, 'Mikrotik-Rate-Limit', ':=', ?)", username, "10M/10M")
	}

	// 5. Apply Speed Limit
	tx.Exec("INSERT INTO radreply (username, attribute, op, value) VALUES (?, 'Mikrotik-Rate-Limit', ':=', ?)", username, speed)

	return tx.Commit()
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