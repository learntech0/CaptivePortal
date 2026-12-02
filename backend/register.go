package backend

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type TokenResponse struct {
	AccessToken string `json:"access_token"`
}

type StkPushResponse struct {
	MerchantRequestID   string `json:"MerchantRequestID"`
	CheckoutRequestID   string `json:"CheckoutRequestID"`
	ResponseCode        string `json:"ResponseCode"`
	ResponseDescription string `json:"ResponseDescription"`
	CustomerMessage     string `json:"CustomerMessage"`
}

type PendingStkSession struct {
	Mac      string `json:"mac"`
	Duration int    `json:"duration"`
}

func getEnvOrFail(key string) string {
	v := os.Getenv(key)
	if v == "" {
		panic("missing required env var: " + key)
	}
	return v
}

func formatKenyanPhone(raw string) string {
	digits := strings.TrimSpace(raw)
	if strings.HasPrefix(digits, "+") {
		digits = digits[1:]
	}
	if strings.HasPrefix(digits, "0") && len(digits) == 10 {
		return "254" + digits[1:]
	}
	if len(digits) == 9 && (strings.HasPrefix(digits, "1") || strings.HasPrefix(digits, "7")) {
		return "254" + digits
	}
	return digits
}

func HandleRegister(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	var req PayRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "Invalid payload"})
		return
	}

	if !isValidPhone(req.Phone) || !isValidMAC(req.Mac) || !isValidRouterIP(req.RouterIp) {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "Invalid data provided"})
		return
	}

	if IsCapacityReached() {
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]string{
			"error": "We have reached the maximum number of active users for today. Please try again later when a slot frees up.",
		})
		return
	}

	formattedPhone := formatKenyanPhone(req.Phone)
	normalizedMac := strings.ToUpper(req.Mac)

	InitRedis()
	dedupKey := fmt.Sprintf("register:%s:%v:%d", normalizedMac, req.Amount, time.Now().Unix()/60)
	wasSet, _ := rdb.SetNX(ctx, dedupKey, "1", 60*time.Second).Result()
	if !wasSet {
		w.WriteHeader(http.StatusTooManyRequests)
		json.NewEncoder(w).Encode(map[string]string{"error": "A payment request is already in progress. Please wait."})
		return
	}

	var durationMinutes int
	switch req.Amount {
	case 2:
		durationMinutes = 8
	case 10:
		durationMinutes = 60
	case 20:
		durationMinutes = 180 // 3 Hours
	case 40:
		durationMinutes = 720 // 12 Hours
	case 60:
		durationMinutes = 1440 // 24 Hours
	default:
		rdb.Del(ctx, dedupKey)
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "Unsupported subscription package tier selected."})
		return
	}

	// Fail loud if env missing
	consumerKey := getEnvOrFail("MPESA_CONSUMER_KEY")
	consumerSecret := getEnvOrFail("MPESA_CONSUMER_SECRET")
	authURL := getEnvOrFail("MPESA_AUTH_URL")
	stkPushURL := getEnvOrFail("MPESA_STK_PUSH_URL")
	callbackURL := getEnvOrFail("MPESA_CALLBACK_URL")
	storeCode := getEnvOrFail("MPESA_BUSINESS_STORE_NUMBER")
	tillNumber := getEnvOrFail("MPESA_BUSINESS_TILL_NUMBER")
	passkey := getEnvOrFail("MPESA_PASSKEY")

	// Request budget: 18s total, well under Vercel limits
	ctxReq, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()

	client := &http.Client{Timeout: 8 * time.Second}

	// --- 1. Access token ---
	authCredentials := base64.StdEncoding.EncodeToString([]byte(consumerKey + ":" + consumerSecret))
	tokenReq, _ := http.NewRequestWithContext(ctxReq, "GET", authURL, nil)
	tokenReq.Header.Set("Authorization", "Basic "+authCredentials)

	tokenRes, err := client.Do(tokenReq)
	if err != nil {
		logf("register: token request failed: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": "Failed to connect to authentication gateway"})
		return
	}
	defer tokenRes.Body.Close()

	var tokenData TokenResponse
	if err := json.NewDecoder(tokenRes.Body).Decode(&tokenData); err != nil || tokenData.AccessToken == "" {
		logf("register: token decode failed: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": "Authentication structure parse failure"})
		return
	}

	// --- 2. STK push ---
	// Password must be generated using the Store/Head Office ShortCode
	timestamp := time.Now().Format("20060102150405")
	password := base64.StdEncoding.EncodeToString([]byte(storeCode + passkey + timestamp))

	// Short opaque ref kept for compatibility/logging (Buy Goods callbacks may return it empty)
	accountRef := fmt.Sprintf("%s|%d", strings.ReplaceAll(normalizedMac, ":", ""), durationMinutes)

	stkPayload := map[string]interface{}{
		"BusinessShortCode": storeCode, // Store Number
		"Password":          password,
		"Timestamp":         timestamp,
		"TransactionType":   "CustomerBuyGoodsOnline", // Buy Goods Till type
		"Amount":            req.Amount,
		"PartyA":            formattedPhone, // Customer phone (2547...)
		"PartyB":            tillNumber,     // Till Number
		"PhoneNumber":       formattedPhone,
		"CallBackURL":       callbackURL,
		"AccountReference":  accountRef,
		"TransactionDesc":   "WiFi Premium High Speed Access Token",
	}

	jsonBytes, _ := json.Marshal(stkPayload)
	stkReq, _ := http.NewRequestWithContext(ctxReq, "POST", stkPushURL, bytes.NewBuffer(jsonBytes))
	stkReq.Header.Set("Content-Type", "application/json")
	stkReq.Header.Set("Authorization", "Bearer "+tokenData.AccessToken)

	stkRes, err := client.Do(stkReq)
	if err != nil {
		logf("register: stk push failed mac=%s amount=%v: %v", normalizedMac, req.Amount, err)
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": "Failed to invoke target transaction execution"})
		return
	}
	defer stkRes.Body.Close()

	rawStkBody, readErr := io.ReadAll(stkRes.Body)
	if readErr != nil {
		logf("register: stk response read failed status=%d err=%v", stkRes.StatusCode, readErr)
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]string{"error": "Failed to read payment gateway response"})
		return
	}

	logf(
		"register: stk pushed mac=%s amount=%v duration=%d status=%d response=%s",
		normalizedMac,
		req.Amount,
		durationMinutes,
		stkRes.StatusCode,
		string(rawStkBody),
	)

	var stkResp StkPushResponse
	if err := json.Unmarshal(rawStkBody, &stkResp); err != nil {
		logf("register: stk response parse failed err=%v raw=%s", err, string(rawStkBody))
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]string{"error": "Invalid payment gateway response"})
		return
	}

	if stkRes.StatusCode < 200 || stkRes.StatusCode >= 300 || stkResp.ResponseCode != "0" || stkResp.CheckoutRequestID == "" {
		rdb.Del(ctx, dedupKey)
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]string{
			"error": "M-Pesa could not initiate the payment prompt. Please try again.",
		})
		return
	}

	// Store pending session by CheckoutRequestID since Buy Goods callbacks often omit AccountReference
	session := PendingStkSession{
		Mac:      normalizedMac,
		Duration: durationMinutes,
	}
	sessionBytes, _ := json.Marshal(session)
	stkKey := "stk:" + stkResp.CheckoutRequestID
	if err := rdb.Set(ctx, stkKey, sessionBytes, 15*time.Minute).Err(); err != nil {
		logf("register: failed to store redis session key=%s err=%v", stkKey, err)
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": "Failed to record payment session"})
		return
	}

	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"status": "success", "message": "STK push triggered successfully!"})
}
