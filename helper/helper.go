// portal-helper runs on your VPS (the same one running FreeRADIUS).
//
// Vercel cannot reach router LAN IPs, so this service is the bridge: it
// receives authenticated requests from the Vercel backend and forwards
// them to the right site's MikroTik over WireGuard.
//
// Run it behind Caddy (or nginx) for TLS — Caddyfile:
//
//	helper.yourdomain.com
//	reverse_proxy 127.0.0.1:9443
//
// Env vars:
//
//	HELPER_SECRET  shared secret (Vercel sends it as X-Helper-Secret)
//	ROUTER_MAP     comma-separated: LOCAL_IP=BASE_URL|USER|PASS
//	               e.g. "192.168.88.1=http://10.99.0.2/rest|portalreader|PASS"
//	               (LOCAL_IP is the router_ip the portal sends = site key)
package main

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

type routerTarget struct {
	base string
	user string
	pass string
}

func parseRouterMap(s string) map[string]routerTarget {
	m := map[string]routerTarget{}
	for _, entry := range strings.Split(s, ",") {
		kv := strings.SplitN(strings.TrimSpace(entry), "=", 2)
		if len(kv) != 2 {
			continue
		}
		v := strings.SplitN(strings.TrimSpace(kv[1]), "|", 3)
		if len(v) != 3 {
			continue
		}
		m[strings.TrimSpace(kv[0])] = routerTarget{base: v[0], user: v[1], pass: v[2]}
	}
	return m
}

func main() {
	secret := os.Getenv("HELPER_SECRET")
	if secret == "" {
		log.Fatal("HELPER_SECRET is required")
	}
	targets := parseRouterMap(os.Getenv("ROUTER_MAP"))
	if len(targets) == 0 {
		log.Fatal("ROUTER_MAP is empty or invalid")
	}
	log.Printf("helper: %d router(s) configured", len(targets))

	client := &http.Client{Timeout: 6 * time.Second}

	// POST /disconnect?router=<site key>&mac=<AA:BB:...> — drop live hotspot
	// sessions for the MAC (used by the admin dashboard "kick").
	http.HandleFunc("/disconnect", func(w http.ResponseWriter, r *http.Request) {
		if !constantTimeEqual(r.Header.Get("X-Helper-Secret"), secret) {
			http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
			return
		}
		router := r.URL.Query().Get("router")
		mac := r.URL.Query().Get("mac")
		t, ok := targets[router]
		if !ok || mac == "" {
			http.Error(w, `{"error":"unknown router or missing mac"}`, http.StatusNotFound)
			return
		}

		listReq, err := http.NewRequest("GET", strings.TrimRight(t.base, "/")+"/ip/hotspot/active", nil)
		if err != nil {
			http.Error(w, `{"error":"bad target"}`, http.StatusInternalServerError)
			return
		}
		listReq.SetBasicAuth(t.user, t.pass)
		listResp, err := client.Do(listReq)
		if err != nil {
			log.Printf("disconnect: router %s unreachable: %v", router, err)
			http.Error(w, `{"error":"router unreachable"}`, http.StatusBadGateway)
			return
		}

		var actives []map[string]interface{}
		decErr := json.NewDecoder(listResp.Body).Decode(&actives)
		listResp.Body.Close()
		if decErr != nil {
			http.Error(w, `{"error":"decode failed"}`, http.StatusBadGateway)
			return
		}

		removed := 0
		for _, a := range actives {
			user, _ := a["user"].(string)
			id, _ := a[".id"].(string)
			if !strings.EqualFold(user, mac) || id == "" {
				continue
			}
			body := bytes.NewBufferString(fmt.Sprintf(`{"id":%q}`, id))
			rmReq, err := http.NewRequest("POST", strings.TrimRight(t.base, "/")+"/ip/hotspot/active/remove", body)
			if err != nil {
				continue
			}
			rmReq.SetBasicAuth(t.user, t.pass)
			rmReq.Header.Set("Content-Type", "application/json")
			rmResp, err := client.Do(rmReq)
			if err == nil {
				rmResp.Body.Close()
				removed++
			}
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"removed":%d}`, removed)
	})

	http.HandleFunc("/devices", func(w http.ResponseWriter, r *http.Request) {
		if !constantTimeEqual(r.Header.Get("X-Helper-Secret"), secret) {
			http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
			return
		}
		router := r.URL.Query().Get("router")
		t, ok := targets[router]
		if !ok {
			http.Error(w, `{"error":"unknown router"}`, http.StatusNotFound)
			return
		}

		req, err := http.NewRequest("GET", strings.TrimRight(t.base, "/")+"/ip/hotspot/host", nil)
		if err != nil {
			http.Error(w, `{"error":"bad target"}`, http.StatusInternalServerError)
			return
		}
		req.SetBasicAuth(t.user, t.pass)

		resp, err := client.Do(req)
		if err != nil {
			log.Printf("devices: router %s unreachable: %v", router, err)
			http.Error(w, `{"error":"router unreachable"}`, http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()

		w.Header().Set("Content-Type", "application/json")
		io.Copy(w, resp.Body)
	})

	// Localhost only — Caddy fronts it with TLS.
	log.Fatal(http.ListenAndServe("127.0.0.1:9443", nil))
}

func constantTimeEqual(a, b string) bool {
	if a == "" || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}