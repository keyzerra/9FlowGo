package http_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestHeadroomRoutes(t *testing.T) {
	var mu sync.Mutex
	var gotAuth, gotCookie, gotPath string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth, gotCookie, gotPath = r.Header.Get("Authorization"), r.Header.Get("Cookie"), r.URL.Path
		mu.Unlock()
		switch r.URL.Path {
		case "/health":
			io.WriteString(w, "ok")
		case "/dashboard":
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Set-Cookie", "hr=1")
			io.WriteString(w, `<script>fetch('/stats').then(()=>fetch('/health'))</script>`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer fake.Close()
	h := newHarness(t)
	h.mustAdmin("PUT", "/api/settings", map[string]any{"headroomUrl": fake.URL}, 200)

	st := h.mustAdmin("GET", "/api/headroom/status", nil, 200)
	if st["running"] != true || st["localUrl"] != true || st["url"] != fake.URL {
		t.Fatalf("status = %v", st)
	}
	resp, b := h.do("GET", "/api/headroom/proxy/dashboard", admin, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "fetch('/api/headroom/proxy/stats')") || resp.Header.Get("Set-Cookie") != "" {
		t.Fatalf("dashboard: %d %s %v", resp.StatusCode, b, resp.Header)
	}
	mu.Lock()
	if gotAuth != "" || gotCookie != "" || gotPath != "/dashboard" {
		t.Fatalf("forwarded auth=%q cookie=%q path=%q", gotAuth, gotCookie, gotPath)
	}
	mu.Unlock()
	// Start: the CLI is not installed in the test environment (or the URL is local).
	resp, b = h.do("POST", "/api/headroom/start", admin, nil)
	if resp.StatusCode != 400 && resp.StatusCode != 200 {
		t.Fatalf("start: %d %s", resp.StatusCode, b)
	}
	stop := h.mustAdmin("POST", "/api/headroom/stop", nil, 409)
	if stop["reason"] != "not_running" {
		t.Fatalf("stop = %v", stop)
	}
	h.mustAdmin("PUT", "/api/settings", map[string]any{"headroomUrl": "https://headroom.example.com"}, 200)
	if v := h.mustAdmin("POST", "/api/headroom/start", nil, 400); v["code"] != "EXTERNAL_PROXY" {
		t.Fatalf("external start = %v", v)
	}
	h.mustAdmin("DELETE", "/api/headroom/extras", map[string]any{"extras": []string{"bogus"}}, 400)
}

func TestTTSAdminVoices(t *testing.T) {
	h := newHarness(t)
	h.mustAdmin("GET", "/api/media-providers/tts/voices?provider=google-tts", nil, 400)
	resp, b := h.do("GET", "/api/media-providers/tts/elevenlabs/voices", admin, nil)
	if resp.StatusCode < 400 {
		t.Fatalf("voices without connection: %d %s", resp.StatusCode, b)
	}
	v := h.mustAdmin("GET", "/api/media-providers/tts/elevenlabs/models", nil, 200)
	if v["source"] != "static" {
		t.Fatalf("models = %v", v)
	}
}
