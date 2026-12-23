package backend

import (
	"encoding/json"
	"io"
	"net/http"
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

	if stk.ResultCode == 0 {
		InitRedis()
		stkKey := "stk:" + stk.CheckoutRequestID
		rawSession, err := rdb.Get(ctx, stkKey).Result()
		
		if err != nil || rawSession == "" {
			logf("callback: missing session in redis for checkout=%s", stk.CheckoutRequestID)
		} else {
			var sess PendingStkSession
			if err := json.Unmarshal([]byte(rawSession), &sess); err == nil {
				// Prevent double processing
				key := "processed:" + stk.CheckoutRequestID
				wasSet, _ := rdb.SetNX(ctx, key, "1", 24*time.Hour).Result()
				
				if wasSet {
					// CALL THE NEW GRANTACCESS
					err := GrantAccess(sess.Mac, sess.Phone, sess.Amount, sess.Description)
					if err != nil {
						logf("callback: GrantAccess failed mac=%s err=%v", sess.Mac, err)
					} else {
						logf("callback: granted mac=%s desc=%s", sess.Mac, sess.Description)
					recordPayment(stk.CheckoutRequestID, sess.Phone, sess.Mac, sess.Amount, sess.Description, "mpesa")
					SendPaymentReceipt(sess.Phone, sess.Amount, sess.Description)
						_ = rdb.Del(ctx, stkKey).Err()
					}
				}
			}
		}
	} else {
		logf("callback: non-zero ResultCode=%d ResultDesc=%q", stk.ResultCode, stk.ResultDesc)
	}

	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"Result":"Success"}`))
}