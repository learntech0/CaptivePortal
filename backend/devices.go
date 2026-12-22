package backend

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"
)

// HotspotHost mirrors one entry of MikroTik's /ip/hotspot/host print.
// Requires RouterOS v7.1+ (REST API). On older versions or if unreachable,
// HandleDevices degrades to an empty list so the portal keeps working.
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

// HandleDevices fetches the hotspot host list from the MikroTik REST API.
func HandleDevices(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	base := os.Getenv("MIKROTIK_API_URL")
	user := os.Getenv("MIKROTIK_API_USER")
	pass := os.Getenv("MIKROTIK_API_PASSWORD")

	if base == "" || user == "" {
		// Not configured: return empty list rather than breaking the page.
		json.NewEncoder(w).Encode([]DeviceInfo{})
		return
	}

	tr := &http.Transport{
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: os.Getenv("MIKROTIK_API_INSECURE") == "true", //nolint:gosec
		},
	}
	client := &http.Client{Timeout: 5 * time.Second, Transport: tr}

	req, err := http.NewRequest("GET", strings.TrimRight(base, "/")+"/ip/hotspot/host", nil)
	if err != nil {
		json.NewEncoder(w).Encode([]DeviceInfo{})
		return
	}
	req.SetBasicAuth(user, pass)

	resp, err := client.Do(req)
	if err != nil {
		logf("devices: mikrotik api unreachable err=%v", err)
		json.NewEncoder(w).Encode([]DeviceInfo{})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		logf("devices: mikrotik api returned status=%d", resp.StatusCode)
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
			Mac:        strings.ToUpper(h.MacAddress),
			IP:         h.Address,
			Uptime:     h.Uptime,
			Authorized: h.Status == "authorized",
		})
	}
	json.NewEncoder(w).Encode(out)
}