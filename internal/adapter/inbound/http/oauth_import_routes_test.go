package http_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	httpadapter "github.com/keyzerra/9FlowGo/internal/adapter/inbound/http"
)

// testImports points credential imports at a fake upstream (set per test).
var testImports httpadapter.ImportEndpoints

func TestCredentialImports(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/gitlab/user":
			if r.Header.Get("Private-Token") != "glpat-good" {
				w.WriteHeader(401)
				io.WriteString(w, `{"message":"401 Unauthorized"}`)
				return
			}
			io.WriteString(w, `{"username":"dev","name":"Dev One","email":"dev@example.com"}`)
		case "/mimo/models":
			if r.Header.Get("Authorization") != "Bearer sk-mimo-valid-123" {
				w.WriteHeader(401)
				return
			}
			io.WriteString(w, `{"data":[{"id":"mimo-v2.5"},{"id":"mimo-v2-flash"}]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer up.Close()
	dir := t.TempDir()
	authFile := filepath.Join(dir, "auth.json")
	testImports = httpadapter.ImportEndpoints{GitLabUser: up.URL + "/gitlab/user", MimoModels: up.URL + "/mimo/models",
		MimoAuthFiles: []string{authFile}, Client: up.Client()}
	defer func() { testImports = httpadapter.ImportEndpoints{} }()
	h := newHarness(t)

	// GitLab PAT.
	h.mustAdmin("POST", "/api/oauth/gitlab/pat", map[string]any{"token": ""}, 400)
	h.mustAdmin("POST", "/api/oauth/gitlab/pat", map[string]any{"token": "glpat-good", "baseUrl": "http://10.0.0.5"}, 400)
	h.mustAdmin("POST", "/api/oauth/gitlab/pat", map[string]any{"token": "glpat-bad"}, 401)
	g := h.mustAdmin("POST", "/api/oauth/gitlab/pat", map[string]any{"token": "glpat-good"}, 200)
	if c, _ := g["connection"].(map[string]any); c["name"] != "Dev One" || c["provider"] != "gitlab" {
		t.Fatalf("gitlab = %v", g)
	}

	// MiMo API key.
	h.mustAdmin("POST", "/api/oauth/xiaomi-mimo/api-key", map[string]any{"apiKey": "nope"}, 400)
	// Session-only passToken import is supported now (matches the original route).
	h.mustAdmin("POST", "/api/oauth/xiaomi-mimo/api-key", map[string]any{"mimoPassToken": "pt-session", "mimoUserId": "u1", "region": "sgp"}, 200)
	m := h.mustAdmin("POST", "/api/oauth/xiaomi-mimo/api-key", map[string]any{"apiKey": "sk-mimo-valid-123", "uid": "42"}, 200)
	if m["validated"] != true || m["modelCount"] != float64(2) {
		t.Fatalf("mimo = %v", m)
	}
	m = h.mustAdmin("POST", "/api/oauth/xiaomi-mimo/api-key", map[string]any{"apiKey": "sk-mimo-valid-123", "uid": "42"}, 200)
	if m["updated"] != true {
		t.Fatalf("mimo dedup = %v", m)
	}

	// Auto-import from the local auth.json (httptest peers are loopback).
	if v := h.mustAdmin("GET", "/api/oauth/xiaomi-mimo/auto-import", nil, 200); v["found"] != false {
		t.Fatalf("missing file = %v", v)
	}
	os.WriteFile(authFile, []byte(`{"xiaomi":{"type":"api","key":"sk-mimo-other-999","metadata":{"uid":"7"}}}`), 0o600)
	resp, b := h.do("GET", "/api/oauth/xiaomi-mimo/auto-import", admin, nil)
	if resp.StatusCode != 200 || strings.Contains(string(b), "sk-mimo-other-999") || !strings.Contains(string(b), `"found":true`) {
		t.Fatalf("auto-import leaked or failed: %d %s", resp.StatusCode, b)
	}
	a := h.mustAdmin("POST", "/api/oauth/xiaomi-mimo/auto-import", nil, 200)
	if a["validated"] != false || a["success"] != true {
		t.Fatalf("auto-import = %v", a)
	}
	// Secrets are never listed back.
	_, list := h.do("GET", "/api/connections", admin, nil)
	for _, secret := range []string{"glpat-good", "sk-mimo-valid-123", "sk-mimo-other-999"} {
		if strings.Contains(string(list), secret) {
			t.Fatalf("connection list leaks %s", secret)
		}
	}
}
