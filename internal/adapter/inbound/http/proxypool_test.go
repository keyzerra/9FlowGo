package http_test

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// forwardProxy is a minimal HTTP forward proxy (absolute-URI requests).
func forwardProxy(t *testing.T, hits *atomic.Int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method == http.MethodHead && r.URL.Host == "" {
			w.WriteHeader(400)
			return
		}
		if got := r.Header.Get("Proxy-Authorization"); got != "" && got != "Basic dXNlcjpzM2NyZXQ=" {
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		out, _ := http.NewRequestWithContext(r.Context(), r.Method, r.URL.String(), r.Body)
		out.Header = r.Header.Clone()
		out.Header.Del("Proxy-Authorization")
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

// deadAddr returns a loopback address nobody listens on.
func deadAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	return addr
}

func TestProxyPoolRouting(t *testing.T) {
	var upCalls, proxyHits atomic.Int32
	up := fakeOpenAI(t, &upCalls)
	defer up.Close()
	proxy := forwardProxy(t, &proxyHits)
	defer proxy.Close()
	h := newHarness(t)
	key := h.simpleSetup(up.URL)
	conns := h.mustAdmin("GET", "/api/connections", nil, 200)
	_ = conns

	// Only the name and URL are required; relays of 9router have no secret.
	h.mustAdmin("POST", "/api/proxy-pools", map[string]any{"name": "s4"}, 400)
	h.mustAdmin("POST", "/api/proxy-pools", map[string]any{"proxyUrl": "http://h:1"}, 400)
	h.mustAdmin("POST", "/api/proxy-pools", map[string]any{"name": "relay", "proxyUrl": "https://x.workers.dev", "type": "cloudflare"}, 201)

	proxyURL := strings.Replace(proxy.URL, "http://", "http://user:s3cret@", 1)
	pool := h.mustAdmin("POST", "/api/proxy-pools", map[string]any{"name": "main", "proxyUrl": proxyURL}, 201)
	if pool["proxyUrl"] != proxyURL { // the page edits it and compares it on import
		t.Fatalf("proxy URL must come back as saved, got %q", pool["proxyUrl"])
	}
	poolID := pool["id"].(string)

	// Unknown pool id is rejected on the connection.
	_, b := h.do("GET", "/api/connections", admin, nil)
	connID := firstID(t, b)
	h.mustAdmin("PATCH", "/api/connections/"+connID, map[string]any{"options": map[string]string{"proxyPoolId": "nope"}}, 400)
	h.mustAdmin("PATCH", "/api/connections/"+connID, map[string]any{"options": map[string]string{"proxyPoolId": poolID}}, 200)

	if resp, b := h.chat(key, "up/m1", "hi", nil); resp.StatusCode != 200 {
		t.Fatalf("chat via proxy: %d %s", resp.StatusCode, b)
	}
	if proxyHits.Load() != 1 || upCalls.Load() != 1 {
		t.Fatalf("expected the call through the proxy: proxy=%d upstream=%d", proxyHits.Load(), upCalls.Load())
	}

	// Round-tripping the redacted URL keeps the stored credentials.
	h.mustAdmin("PUT", "/api/proxy-pools/"+poolID, map[string]any{"proxyUrl": strings.Replace(proxyURL, "s3cret", "****", 1), "noProxy": "127.0.0.1"}, 200)
	if resp, _ := h.chat(key, "up/m1", "hi", nil); resp.StatusCode != 200 || proxyHits.Load() != 1 {
		t.Fatalf("noProxy host must bypass the proxy (hits=%d)", proxyHits.Load())
	}
	h.mustAdmin("PUT", "/api/proxy-pools/"+poolID, map[string]any{"noProxy": ""}, 200)
	if resp, b := h.chat(key, "up/m1", "hi", nil); resp.StatusCode != 200 || proxyHits.Load() != 2 {
		t.Fatalf("credentials lost after redacted round-trip: %d %s hits=%d", resp.StatusCode, b, proxyHits.Load())
	}

	// Test endpoint goes through the proxy.
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer target.Close()
	res := h.mustAdmin("POST", "/api/proxy-pools/"+poolID+"/test", map[string]any{"testUrl": target.URL}, 200)
	if res["ok"] != true {
		t.Fatalf("proxy test should pass: %v", res)
	}
	if res := h.mustAdmin("POST", "/api/proxy-pools/"+poolID+"/test", map[string]any{"testUrl": "file:///etc/passwd"}, 200); res["ok"] != false {
		t.Fatalf("non-http test URL must be refused: %v", res)
	}

	// Referenced pool cannot be deleted.
	h.mustAdmin("DELETE", "/api/proxy-pools/"+poolID, nil, 409)

	// Non-strict dead proxy: falls back to a direct connection.
	h.mustAdmin("PUT", "/api/proxy-pools/"+poolID, map[string]any{"proxyUrl": "http://" + deadAddr(t)}, 200)
	before := upCalls.Load()
	if resp, b := h.chat(key, "up/m1", "hi", nil); resp.StatusCode != 200 || upCalls.Load() != before+1 {
		t.Fatalf("non-strict pool must fall back direct: %d %s", resp.StatusCode, b)
	}

	// Strict dead proxy: no direct fallback.
	h.mustAdmin("PUT", "/api/proxy-pools/"+poolID, map[string]any{"strictProxy": true}, 200)
	before = upCalls.Load()
	if resp, _ := h.chat(key, "up/m1", "hi", nil); resp.StatusCode == 200 || upCalls.Load() != before {
		t.Fatalf("strict pool must not leak a direct call (status %d)", resp.StatusCode)
	}

	// A strict pool does not go direct for its noProxy hosts either.
	h.mustAdmin("POST", "/api/connections/"+connID+"/reset", nil, 200)
	h.mustAdmin("PUT", "/api/proxy-pools/"+poolID, map[string]any{"noProxy": "127.0.0.1"}, 200)
	if resp, _ := h.chat(key, "up/m1", "hi", nil); resp.StatusCode == 200 || upCalls.Load() != before {
		t.Fatalf("strict pool with noProxy must not leak a direct call (status %d)", resp.StatusCode)
	}
	h.mustAdmin("PUT", "/api/proxy-pools/"+poolID, map[string]any{"noProxy": ""}, 200)

	// Strict but inactive pool: still no direct call.
	h.mustAdmin("POST", "/api/connections/"+connID+"/reset", nil, 200)
	h.mustAdmin("PUT", "/api/proxy-pools/"+poolID, map[string]any{"proxyUrl": proxy.URL, "isActive": false}, 200)
	if resp, _ := h.chat(key, "up/m1", "hi", nil); resp.StatusCode == 200 || upCalls.Load() != before {
		t.Fatalf("inactive strict pool must not leak a direct call (status %d)", resp.StatusCode)
	}

	// Explicit opt-out and deletion.
	h.mustAdmin("POST", "/api/connections/"+connID+"/reset", nil, 200)
	h.mustAdmin("PATCH", "/api/connections/"+connID, map[string]any{"options": map[string]string{"proxyPoolId": "__none__"}}, 200)
	if resp, b := h.chat(key, "up/m1", "hi", nil); resp.StatusCode != 200 {
		t.Fatalf("__none__ must go direct: %d %s", resp.StatusCode, b)
	}
	h.mustAdmin("DELETE", "/api/proxy-pools/"+poolID, nil, 200)

	// A proxy saved on the connection itself (older 9router versions).
	h.mustAdmin("PUT", "/api/providers/"+connID, map[string]any{"connectionProxyEnabled": true}, 400)
	h.mustAdmin("PUT", "/api/providers/"+connID, map[string]any{"connectionProxyEnabled": true, "connectionProxyUrl": proxyURL}, 200)
	hits := proxyHits.Load()
	if resp, b := h.chat(key, "up/m1", "hi", nil); resp.StatusCode != 200 || proxyHits.Load() != hits+1 {
		t.Fatalf("own proxy not used: %d %s", resp.StatusCode, b)
	}
}

func firstID(t *testing.T, b []byte) string {
	t.Helper()
	i := strings.Index(string(b), `"id":"`)
	if i < 0 {
		t.Fatalf("no id in %s", b)
	}
	rest := string(b)[i+6:]
	return rest[:strings.Index(rest, `"`)]
}

func TestCLIToolsRemoteAccess(t *testing.T) {
	h := newHarness(t)
	h.mustAdmin("GET", "/api/cli-tools", nil, 200)
	st := h.mustAdmin("POST", "/api/cli-tools/claude", map[string]any{"baseUrl": h.srv.URL, "apiKey": "sk-test-1234567"}, 200)
	if st["has9Router"] != true {
		t.Fatalf("apply: %v", st)
	}
	// A remote admin may use the page, except for Cowork; signing in is
	// required either way.
	remote := func(path, token string) int {
		req, _ := http.NewRequest("GET", h.srv.URL+path, nil)
		req.Header.Set("X-Forwarded-For", "203.0.113.7")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for _, c := range []struct {
		path, token string
		want        int
	}{{"/api/cli-tools", admin, 200}, {"/api/cli-tools", "", 401}, {"/api/cli-tools/claude-settings", "wrong", 401},
		{"/api/cli-tools/cowork", admin, 403}, {"/api/cli-tools/cowork-settings", admin, 403}} {
		if got := remote(c.path, c.token); got != c.want {
			t.Errorf("remote %s (token %q): %d, want %d", c.path, c.token, got, c.want)
		}
	}
	// Claude Code style base URL ending in /v1 reaches the gateway via /v1/v1.
	resp2, _ := h.do("GET", "/v1/v1/models", "", nil)
	if resp2.StatusCode == http.StatusNotFound {
		t.Fatal("/v1/v1 alias must be routed")
	}
}
