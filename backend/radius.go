package backend

import (
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

var radiusDB *sql.DB

func InitRadiusDB() {
	if radiusDB != nil {
		return
	}
	dsn := os.Getenv("RADIUS_DB_DSN")
	// Ensure parseTime=true so TIMESTAMP/DATETIME columns scan into time.Time.
	if !strings.Contains(dsn, "parseTime=") {
		if strings.Contains(dsn, "?") {
			dsn += "&parseTime=true"
		} else {
			dsn += "?parseTime=true"
		}
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		panic("radius db: " + err.Error())
	}
	radiusDB = db
}

// splitLimitBytes splits a total byte limit into a 32-bit low word
// (Mikrotik-Total-Limit) and a high word (Mikrotik-Total-Limit-Gigawords).
// RouterOS treats Mikrotik-Total-Limit as a 32-bit unsigned int; any value
// above 4294967295 must be split across the two attributes or it is truncated.
func splitLimitBytes(total int64) (low uint32, gigawords uint32) {
	const two32 = int64(1) << 32 // 4294967296
	if total <= 0 {
		return 0, 0
	}
	gigawords = uint32(total / two32)
	low = uint32(total % two32)
	return low, gigawords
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

	// 1. Clean up old entries
	for _, table := range []string{"radcheck", "radreply"} {
		if _, err := tx.Exec(fmt.Sprintf("DELETE FROM %s WHERE username = ?", table), username); err != nil {
			return err
		}
	}

	// 2. Authentication (MAC as password)
	if _, err := tx.Exec("INSERT INTO radcheck (username, attribute, op, value) VALUES (?, 'Cleartext-Password', ':=', ?)", username, password); err != nil {
		return err
	}

	// 3. Save Phone Number (for Reconnect feature)
	if _, err := tx.Exec("INSERT INTO radcheck (username, attribute, op, value) VALUES (?, 'User-Phone', ':=', ?)", username, phone); err != nil {
		return err
	}

	// 3b. Record purchase time (unix seconds). Cron Rule 0 uses this to
	// expire pay-but-never-connect users so they don't hold capacity
	// slots forever.
	purchaseTS := strconv.FormatInt(time.Now().Unix(), 10)
	if _, err := tx.Exec("INSERT INTO radcheck (username, attribute, op, value) VALUES (?, 'Purchase-Time', ':=', ?)", username, purchaseTS); err != nil {
		return err
	}

	// 4. Determine Logic Based on Description
	var speed string
	var limitUptime string
	var limitBytes string
	var sessionTimeout string

	switch description {
	// --- DATA PLANS (30Mbps) ---
	case "200MB 1 Hr":
		speed = "10M/30M"
		limitBytes = "200000000"
		sessionTimeout = "3600"
	case "500MB 3 Hrs":
		speed = "10M/30M"
		limitBytes = "500000000"
		sessionTimeout = "10800"
	case "1Gb 8 Hrs":
		speed = "10M/30M"
		limitBytes = "1000000000"
		sessionTimeout = "28800"
	case "2Gb 1 Day":
		speed = "10M/30M"
		limitBytes = "2000000000"
		sessionTimeout = "86400"
	case "5Gb 3 Days":
		speed = "10M/30M"
		limitBytes = "5000000000"
		sessionTimeout = "259200"

	// --- DATA+ PLANS (30Mbps, Data + Long Time) ---
	case "200MB 1 Day":
		speed = "10M/30M"
		limitBytes = "200000000"
		sessionTimeout = "86400"
	case "450MB 3 Days":
		speed = "10M/30M"
		limitBytes = "450000000"
		sessionTimeout = "259200"
	case "1Gb 1 Week":
		speed = "10M/30M"
		limitBytes = "1000000000"
		sessionTimeout = "604800"
	case "2Gb 2 Weeks":
		speed = "10M/30M"
		limitBytes = "2000000000"
		sessionTimeout = "1209600"
	case "3Gb 1 Month":
		speed = "10M/30M"
		limitBytes = "3000000000"
		sessionTimeout = "2592000"

	// --- UNLIMITED+ PLANS (Active Time only, 10Mbps) ---
	case "10 Active Mins":
		speed = "5M/10M"
		limitUptime = "600"
	case "25 Active Mins":
		speed = "5M/10M"
		limitUptime = "1500"
	case "1 Active Hour":
		speed = "5M/10M"
		limitUptime = "3600"
	case "3 Active Hours":
		speed = "5M/10M"
		limitUptime = "10800"
	case "6 Active Hours":
		speed = "5M/10M"
		limitUptime = "21600"
	case "12 Active Hours":
		speed = "5M/10M"
		limitUptime = "43200"
	case "18 Active Hours":
		speed = "5M/10M"
		limitUptime = "64800"
	case "24 Active Hours":
		speed = "5M/10M"
		limitUptime = "86400"

	// --- UNLIMITED PLANS (Standard Time, 10Mbps) ---
	default:
		speed = "5M/10M"
		if strings.Contains(description, "10 Mins") {
			sessionTimeout = "600"
		}
		if strings.Contains(description, "25 Mins") {
			sessionTimeout = "1500"
		}
		if strings.Contains(description, "1 Hour") {
			sessionTimeout = "3600"
		}
		if strings.Contains(description, "3 Hours") {
			sessionTimeout = "10800"
		}
		if strings.Contains(description, "6 Hours") {
			sessionTimeout = "21600"
		}
		if strings.Contains(description, "12 Hours") {
			sessionTimeout = "43200"
		}
		if strings.Contains(description, "18 Hours") {
			sessionTimeout = "64800"
		}
		if strings.Contains(description, "24 Hours") {
			sessionTimeout = "86400"
		}
	}

	// 5. Apply Speed
	if speed != "" {
		if _, err := tx.Exec("INSERT INTO radreply (username, attribute, op, value) VALUES (?, 'Mikrotik-Rate-Limit', ':=', ?)", username, speed); err != nil {
			return err
		}
	}

	// 6. Apply Time Limits
	if sessionTimeout != "" {
		if _, err := tx.Exec("INSERT INTO radreply (username, attribute, op, value) VALUES (?, 'Session-Timeout', ':=', ?)", username, sessionTimeout); err != nil {
			return err
		}
	}
	if limitUptime != "" {
		if _, err := tx.Exec("INSERT INTO radreply (username, attribute, op, value) VALUES (?, 'Mikrotik-Total-Limit-Uptime', ':=', ?)", username, limitUptime); err != nil {
			return err
		}
	}

	// 7. Apply Data Limits
	//
	// Mikrotik-Total-Limit is a 32-bit unsigned integer in RouterOS (max
	// 4294967295). Plans larger than 4GB must be split across
	// Mikrotik-Total-Limit (low word) and Mikrotik-Total-Limit-Gigawords
	// (high word). MikroTik computes the effective limit as
	//     gigawords * 2^32 + low
	if limitBytes != "" {
		total, err := strconv.ParseInt(limitBytes, 10, 64)
		if err != nil || total <= 0 {
			return fmt.Errorf("invalid limitBytes value: %q", limitBytes)
		}

		low, gigawords := splitLimitBytes(total)

		if _, err := tx.Exec(
			"INSERT INTO radreply (username, attribute, op, value) VALUES (?, 'Mikrotik-Total-Limit', ':=', ?)",
			username, strconv.FormatUint(uint64(low), 10),
		); err != nil {
			return err
		}

		if gigawords > 0 {
			if _, err := tx.Exec(
				"INSERT INTO radreply (username, attribute, op, value) VALUES (?, 'Mikrotik-Total-Limit-Gigawords', ':=', ?)",
				username, strconv.FormatUint(uint64(gigawords), 10),
			); err != nil {
				return err
			}
		}
	}

	return tx.Commit()
}

func GetRemainingTime(mac string) int {
	InitRadiusDB()
	username := strings.ToUpper(mac)

	var totalTimeoutStr string
	err := radiusDB.QueryRow(
		"SELECT value FROM radreply WHERE username = ? AND attribute = 'Session-Timeout'",
		username,
	).Scan(&totalTimeoutStr)
	if err != nil {
		return 0 // User not found (already deleted)
	}
	totalTimeout, _ := strconv.Atoi(totalTimeoutStr)

	// Sum time used only from sessions that started at/after Purchase-Time.
	// Fallback: if no Purchase-Time row exists (legacy purchase), sum all.
	var usedSeconds int
	err = radiusDB.QueryRow(`
		SELECT IFNULL(SUM(ra.acctsessiontime), 0)
		FROM radacct ra
		WHERE ra.username = ?
		  AND ra.acctstarttime >= COALESCE(
				(SELECT CAST(value AS UNSIGNED) FROM radcheck
				 WHERE username = ? AND attribute = 'Purchase-Time'),
				0
			  )
	`, username, username).Scan(&usedSeconds)
	if err != nil {
		usedSeconds = 0
	}

	remaining := totalTimeout - usedSeconds

	if remaining <= 0 {
		radiusDB.Exec("DELETE FROM radcheck WHERE username = ?", username)
		radiusDB.Exec("DELETE FROM radreply WHERE username = ?", username)
		return 0
	}

	return remaining
}

// HasRemainingData returns true if the user has a Mikrotik-Total-Limit row
// and their cumulative usage since Purchase-Time is still below it.
func HasRemainingData(mac string) bool {
	InitRadiusDB()
	username := strings.ToUpper(mac)

	var limitStr string
	err := radiusDB.QueryRow(
		"SELECT value FROM radreply WHERE username = ? AND attribute = 'Mikrotik-Total-Limit'",
		username,
	).Scan(&limitStr)
	if err != nil {
		return false
	}
	limitBytes, err := strconv.ParseInt(limitStr, 10, 64)
	if err != nil || limitBytes <= 0 {
		return false
	}

	// Gigawords holds the upper 32 bits for plans larger than 4GB.
	var gigawords int64
	radiusDB.QueryRow(
		"SELECT IFNULL(CAST(value AS UNSIGNED), 0) FROM radreply WHERE username = ? AND attribute = 'Mikrotik-Total-Limit-Gigawords'",
		username,
	).Scan(&gigawords)
	fullLimit := limitBytes + gigawords*4294967296

	var usedBytes int64
	radiusDB.QueryRow(`
		SELECT IFNULL(SUM(ra.acctinputoctets + ra.acctoutputoctets), 0)
		FROM radacct ra
		WHERE ra.username = ?
		  AND ra.acctstarttime >= COALESCE(
				(SELECT CAST(value AS UNSIGNED) FROM radcheck
				 WHERE username = ? AND attribute = 'Purchase-Time'),
				0
			  )
	`, username, username).Scan(&usedBytes)

	if usedBytes >= fullLimit {
		radiusDB.Exec("DELETE FROM radcheck WHERE username = ?", username)
		radiusDB.Exec("DELETE FROM radreply WHERE username = ?", username)
		return false
	}
	return true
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
	var count int
	err := radiusDB.QueryRow(`
        SELECT COUNT(DISTINCT username) FROM radreply
        WHERE attribute IN ('Session-Timeout', 'Mikrotik-Total-Limit', 'Mikrotik-Total-Limit-Uptime')
    `).Scan(&count)
	if err != nil {
		return 0
	}
	return count
}

// knownPlanKeys mirrors the switch cases in GrantAccess. Keep it in sync
// when you add a case. The init() below panics if AllPlans and this set
// ever disagree, so you find out at startup instead of when a customer pays.
var knownPlanKeys = map[string]bool{
	"10 Mins": true, "25 Mins": true, "1 Hour": true, "3 Hours": true,
	"6 Hours": true, "12 Hours": true, "18 Hours": true, "24 Hours": true,
	"10 Active Mins": true, "25 Active Mins": true,
	"1 Active Hour": true, "3 Active Hours": true, "6 Active Hours": true,
	"12 Active Hours": true, "18 Active Hours": true, "24 Active Hours": true,
	"200MB 1 Hr": true, "500MB 3 Hrs": true, "1Gb 8 Hrs": true,
	"2Gb 1 Day": true, "5Gb 3 Days": true,
	"200MB 1 Day": true, "450MB 3 Days": true, "1Gb 1 Week": true,
	"2Gb 2 Weeks": true, "3Gb 1 Month": true,
}

func init() {
	for _, p := range AllPlans {
		if !knownPlanKeys[p.Key] {
			panic("plans.go: key " + p.Key + " has no case in GrantAccess")
		}
	}
	for k := range knownPlanKeys {
		if !voucherPlans[k] {
			panic("radius.go: case " + k + " is not in AllPlans")
		}
	}
}
