package backend

import (
	"crypto/subtle"
	"net"
	"regexp"
	"strconv"
	"strings"
)

var phoneRe = regexp.MustCompile(`^(?:0[17]\d{8}|254[17]\d{8}|[17]\d{8})$`)
var macRe   = regexp.MustCompile(`^([0-9A-Fa-f]{2}:){5}[0-9A-Fa-f]{2}$`)

func isValidPhone(s string) bool {
	return phoneRe.MatchString(s)
}

func isValidMAC(s string) bool {
	return macRe.MatchString(s) && s != "00:00:00:00:00:00"
}

func isValidRouterIP(s string) bool {
	ip := net.ParseIP(s)
	if ip == nil || ip.To4() == nil {
		return false
	}
	return ip.IsPrivate()
}

func normalizeMAC(s string) string {
    clean := regexp.MustCompile(`[^0-9A-Fa-f]`).ReplaceAllString(s, "")
    if len(clean) != 12 {
        return ""
    }
    clean = strings.ToUpper(clean)
    return clean[0:2] + ":" + clean[2:4] + ":" + clean[4:6] + ":" + clean[6:8] + ":" + clean[8:10] + ":" + clean[10:12]
}

func constantTimeEqual(a, b string) bool {
	if a == "" || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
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

	if usedBytes >= limitBytes {
		radiusDB.Exec("DELETE FROM radcheck WHERE username = ?", username)
		radiusDB.Exec("DELETE FROM radreply WHERE username = ?", username)
		return false
	}
	return true
}