package backend

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type MpesaCallback struct {
	Body struct {
		StkCallback struct {
			ResultCode        int    `json:"ResultCode"`
			ResultDesc        string `json:"ResultDesc"`
			CheckoutRequestID string `json:"CheckoutRequestID"`
			AccountReference  string `json:"AccountReference"`
		} `json:"stkCallback"`
	} `json:"Body"`
}

func resolveSessionFromCallback(checkoutID, refData string) (mac string, durationMinutes int, ok bool) {
	InitRedis()

	if checkoutID != "" {
		rawSession, err := rdb.Get(ctx, "stk:"+checkoutID).Result()
		if err == nil && rawSession != "" {
			var sess PendingStkSession
			if err := json.Unmarshal([]byte(rawSession), &sess); err == nil && isValidMAC(sess.Mac) && sess.Duration > 0 {
				return strings.ToUpper(sess.Mac), sess.Duration, true
			}
			logf("callback: corrupt redis session checkout=%s raw=%s", checkoutID, rawSession)
		}
	}

	// Fallback to AccountReference ("<hexmac>|<duration>") if present
	parts := strings.Split(refData, "|")
	if len(parts) != 2 {
		return "", 0, false
	}

	parsedMac := macFromHex(parts[0])
	if parsedMac == "" {
		return "", 0, false
	}

	parsedDuration, err := strconv.Atoi(parts[1])
	if err != nil || parsedDuration <= 0 {
		return "", 0, false
	}

	return parsedMac, parsedDuration, true
}

func HandleCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	var cb MpesaCallback
	if err := json.Unmarshal(rawBody, &cb); err != nil {
		logf("callback: json unmarshal failed err=%v raw=%s", err, string(rawBody))
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	stk := cb.Body.StkCallback

	// Do the work FIRST, respond LAST (Vercel may freeze after WriteHeader)
	if stk.ResultCode == 0 {
		mac, durationInt, ok := resolveSessionFromCallback(stk.CheckoutRequestID, stk.AccountReference)
		if !ok {
			logf(
				"callback: missing session & bad AccountReference=%q checkout=%s raw=%s",
				stk.AccountReference,
				stk.CheckoutRequestID,
				string(rawBody),
			)
		} else {
			InitRedis()
			key := "processed:" + stk.CheckoutRequestID
			wasSet, _ := rdb.SetNX(ctx, key, "1", 24*time.Hour).Result()
			if wasSet {
				err := GrantAccess(mac, durationInt)
				if err != nil {
					logf("callback: GrantAccess failed mac=%s err=%v", mac, err)
				} else {
					_ = rdb.Del(ctx, "stk:"+stk.CheckoutRequestID).Err()
					logf("callback: granted mac=%s duration=%d min ResultDesc=%q", mac, durationInt, stk.ResultDesc)
				}
			} else {
				logf("callback: duplicate checkout=%s", stk.CheckoutRequestID)
			}
		}
	} else {
		if stk.CheckoutRequestID != "" {
			InitRedis()
			_ = rdb.Del(ctx, "stk:"+stk.CheckoutRequestID).Err()
		}
		logf(
			"callback: non-zero ResultCode=%d ResultDesc=%q checkout=%s raw=%s",
			stk.ResultCode,
			stk.ResultDesc,
			stk.CheckoutRequestID,
			string(rawBody),
		)
	}

	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"Result":"Success"}`))
}

// "AABBCCDDEEFF" -> "AA:BB:CC:DD:EE:FF"
func macFromHex(s string) string {
	if len(s) != 12 {
		return ""
	}
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'F') || (c >= 'a' && c <= 'f')) {
			return ""
		}
	}
	s = strings.ToUpper(s)
	return s[0:2] + ":" + s[2:4] + ":" + s[4:6] + ":" + s[6:8] + ":" + s[8:10] + ":" + s[10:12]
}