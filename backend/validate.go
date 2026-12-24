package backend

import (
	"crypto/subtle"
	"net"
	"regexp"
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
