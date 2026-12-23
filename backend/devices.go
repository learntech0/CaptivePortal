package backend

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"time"
)

// Vercel cannot reach router LAN IPs (192.168.88.x), so this handler is a
// thin authenticated proxy to portal-helper running on your VPS, which CAN
// reach each router (over WireGuard). The "router" query param is the site
// key — the LAN IP of the router the client is connected to, sent by the
// portal JS. The helper maps that key to the site's MikroTik API endpoint.
//
// Env vars:
//
//	DEVICE_HELPER_URL      e.g. "https://helper.yourdomain.com/devices"
//	DEVICE_HELPER_SECRET   must match HELPER_SECRET on the VPS
//
// If either is unset, returns an empty list so the portal never breaks.

type HotspotHost struct {
	ID         string `json:".id"`
	Address    string `json:"address"`
	MacAddress string `json:"mac-address"`
	Uptime     string `json:"uptime"`
	Status     string `json:"status"` // "authorized" when logged in; missing/empty otherwise
}

type DeviceInfo struct {
	Mac        string `json:"mac"`
	IP         string `json:"ip"`
	Uptime     string `json:"uptime"`
	Authorized bool   `json:"authorized"`
}

func HandleDevices(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	helper := os.Getenv("DEVICE_HELPER_URL")
	secret := os.Getenv("DEVICE_HELPER_SECRET")
	if helper == "" || secret == "" {
		json.NewEncoder(w).Encode([]DeviceInfo{})
		return
	}

	router := r.URL.Query().Get("router") // site key, e.g. 192.168.88.1

	req, err := http.NewRequest("GET", helper+"?router="+url.QueryEscape(router), nil)
	if err != nil {
		json.NewEncoder(w).Encode([]DeviceInfo{})
		return
	}
	req.Header.Set("X-Helper-Secret", secret)

	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		logf("devices: helper unreachable err=%v", err)
		json.NewEncoder(w).Encode([]DeviceInfo{})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		logf("devices: helper status=%d", resp.StatusCode)
		json.NewEncoder(w).Encode([]DeviceInfo{})
		return
	}

	var hosts []HotspotHost
	if err := json.NewDecoder(resp.Body).Decode(&hosts); err != nil {
		logf("devices: decode failed err=%v", err)
		json.NewEncoder(w).Encode([]DeviceInfo{})
		return
	}

	out := make([]DeviceInfo, 0, len(hosts))
	for _, h := range hosts {
		if h.MacAddress == "" {
			continue
		}
		out = append(out, DeviceInfo{
			Mac:        upper(h.MacAddress),
			IP:         h.Address,
			Uptime:     h.Uptime,
			Authorized: h.Status == "authorized",
		})
	}
	json.NewEncoder(w).Encode(out)
}

func upper(s string) string {
	b := []byte(s)
	for i := range b {
		if b[i] >= 'a' && b[i] <= 'z' {
			b[i] -= 32
		}
	}
	return string(b)
}