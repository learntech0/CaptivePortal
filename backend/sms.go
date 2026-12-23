package backend

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// SMS receipts via Africa's Talking (Kenya).
//
// Env vars:
//
//	SMS_ENABLED=true
//	AT_USERNAME        Africa's Talking username (usually your account name)
//	AT_API_KEY         from africastalking.com > Settings > API Key
//	AT_FROM            optional sender ID (requires AT approval); defaults to AT shortcode
func smsConfigured() bool {
	return os.Getenv("SMS_ENABLED") == "true" &&
		os.Getenv("AT_USERNAME") != "" && os.Getenv("AT_API_KEY") != ""
}

// sendSMS delivers one message. Returns nil if SMS is disabled (so callers
// don't need to branch), error only when sending was attempted and failed.
func sendSMS(phone, message string) error {
	if !smsConfigured() {
		return nil
	}

	formatted := formatKenyanPhone(phone)
	form := url.Values{}
	form.Set("username", os.Getenv("AT_USERNAME"))
	form.Set("to", formatted)
	form.Set("message", message)
	if from := os.Getenv("AT_FROM"); from != "" {
		form.Set("from", from)
	}

	req, err := http.NewRequest("POST",
		"https://api.africastalking.com/version1/messaging",
		strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("apiKey", os.Getenv("AT_API_KEY"))

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("AT returned status %d", resp.StatusCode)
	}

	// Verify the carrier accepted at least one recipient.
	var at struct {
		SMSMessageData struct {
			Recipients []struct {
				Status string `json:"status"`
			} `json:"Recipients"`
		} `json:"SMSMessageData"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&at); err == nil {
		for _, rc := range at.SMSMessageData.Recipients {
			if !strings.Contains(strings.ToLower(rc.Status), "success") {
				return fmt.Errorf("AT recipient status: %s", rc.Status)
			}
		}
	}
	return nil
}

// SendPaymentReceipt texts the customer their receipt after a successful
// payment or voucher redemption. Runs synchronously so the SMS actually
// completes on serverless; a failure is logged but never blocks activation.
func SendPaymentReceipt(phone string, amount float64, plan string) {
	if phone == "" {
		return
	}
	msg := fmt.Sprintf("OpenNet WiFi: Ksh %.0f received. %s activated on your device. Support: 0703250472", amount, plan)
	if err := sendSMS(phone, msg); err != nil {
		logf("sms: receipt failed phone=%s err=%v", phone, err)
	}
}