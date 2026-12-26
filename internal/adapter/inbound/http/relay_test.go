package http_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const relaySecret = "relay-secret-0123456789abcdef0123456789"

// fakeRelay implements the relay protocol (like the JS worker), forwarding
// to any target over plain HTTP so it can reach httptest servers.
func fakeRelay(t *testing.T, hits *atomic.Int32, sawSecretUpstream *atomic.Bool) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("X-Relay-Auth") != relaySecret {
			w.Header().Set("X-Relay-Error", "auth")
			w.WriteHeader(403)
			return
		}
		target := r.Header.Get("X-Relay-Target") + r.Header.Get("X-Relay-Path")
		out, _ := http.NewRequestWithContext(r.Context(), r.Method, target, r.Body)
		out.Header = r.Header.Clone()
		for _, k := range []string{"X-Relay-Target", "X-Relay-Path", "X-Relay-Auth"} {
			out.Header.Del(k)
		}
		resp, err := http.DefaultTransport.RoundTrip(out)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer resp.Body.Close()
		for k, v := range resp.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	}))
}

func TestRelayPoolRouting(t *testing.T) {
	var upCalls, relayHits atomic.Int32
	var leaked atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upCalls.Add(1)
		if r.Header.Get("X-Relay-Auth") != "" {
			leaked.Store(true)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer up.Close()
	relay := fakeRelay(t, &relayHits, &leaked)
	defer relay.Close()
	h := newHarness(t)
	key := h.simpleSetup(up.URL)

	h.mustAdmin("POST", "/api/proxy-pools", map[string]any{"name": "r", "type": "relay", "proxyUrl": relay.URL, "relaySecret": "short"}, 400)
	pool := h.mustAdmin("POST", "/api/proxy-pools", map[string]any{"name": "r", "type": "relay", "proxyUrl": relay.URL,
		"relaySecret": relaySecret, "strictProxy": true}, 201)
	list := h.mustAdmin("GET", "/api/proxy-pools", nil, 200)
	if b := mustJSON(list); strings.Contains(b, relaySecret) || pool["hasRelaySecret"] != true || pool["type"] != "relay" {
		t.Fatalf("relay secret leaked or flags missing: %s", b)
	}
	_, b := h.do("GET", "/api/connections", admin, nil)
	connID := firstID(t, b)
	h.mustAdmin("PATCH", "/api/connections/"+connID, map[string]any{"options": map[string]string{"proxyPoolId": pool["id"].(string)}}, 200)

	if resp, body := h.chat(key, "up/m", "hi", nil); resp.StatusCode != 200 {
		t.Fatalf("chat via relay: %d %s", resp.StatusCode, body)
	}
	if relayHits.Load() != 1 || upCalls.Load() != 1 || leaked.Load() {
		t.Fatalf("relay=%d up=%d leaked=%v", relayHits.Load(), upCalls.Load(), leaked.Load())
	}
	// Updating without a secret keeps the stored one.
	h.mustAdmin("PUT", "/api/proxy-pools/"+pool["id"].(string), map[string]any{"name": "renamed"}, 200)
	if resp, _ := h.chat(key, "up/m", "hi", nil); resp.StatusCode != 200 {
		t.Fatal("secret must survive an update")
	}
	// Connectivity test reports a refused secret.
	h.mustAdmin("PUT", "/api/proxy-pools/"+pool["id"].(string), map[string]any{"relaySecret": strings.Repeat("z", 40)}, 200)
	res := h.mustAdmin("POST", "/api/proxy-pools/"+pool["id"].(string)+"/test", map[string]any{"testUrl": "https://example.com/"}, 200)
	if res["ok"] == true || !strings.Contains(res["error"].(string), "auth") {
		t.Fatalf("test result: %v", res)
	}
	// Strict relay that is down: no direct fallback.
	before := upCalls.Load()
	relay.Close()
	if resp, _ := h.chat(key, "up/m", "hi", nil); resp.StatusCode < 400 || upCalls.Load() != before {
		t.Fatalf("strict relay down must not go direct (status %d)", resp.StatusCode)
	}
	// Template endpoint returns code with a fresh secret, no-store.
	tpl := h.mustAdmin("GET", "/api/proxy-pools/relay-template?platform=cloudflare", nil, 200)
	if s, _ := tpl["relaySecret"].(string); len(s) != 64 || !strings.Contains(tpl["code"].(string), s) {
		t.Fatalf("template: %v", tpl["relaySecret"])
	}
	h.mustAdmin("POST", "/api/proxy-pools/vercel-deploy", map[string]any{"name": "Bad Name!", "token": " "}, 400)
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
