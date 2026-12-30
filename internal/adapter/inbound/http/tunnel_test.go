package http_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/tunnel"
)

type fakeTunnel struct {
	name string
	up   bool
	res  tunnel.StartResult
}

func (f *fakeTunnel) Name() string {
	if f.name != "" {
		return f.name
	}
	return "fake"
}
func (f *fakeTunnel) Available() bool            { return true }
func (f *fakeTunnel) Running() bool              { return f.up }
func (f *fakeTunnel) Stop(context.Context) error { f.up = false; return nil }
func (f *fakeTunnel) Start(context.Context, tunnel.StartOptions) (tunnel.StartResult, error) {
	if f.res != (tunnel.StartResult{}) {
		return f.res, nil
	}
	f.up = true
	return tunnel.StartResult{URL: "https://" + strings.Replace(f.Name(), "fake", "tun", 1) + ".example.com"}, nil
}

func (h *harness) doHost(method, path, host string, hdr map[string]string) int {
	h.t.Helper()
	req, _ := http.NewRequest(method, h.srv.URL+path, nil)
	req.Host = host
	req.Header.Set("Authorization", "Bearer "+admin)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestTunnelGuards(t *testing.T) {
	h := newHarness(t)
	// Callers from outside need a key even when local ones do not.
	h.mustAdmin("PUT", "/api/settings", map[string]any{"requireApiKey": false}, 200)

	if code := h.doHost("POST", "/api/tunnel/fake/enable", "localhost", map[string]string{"Cf-Connecting-Ip": "198.51.100.1"}); code != 403 {
		t.Fatalf("enable through a tunnel must be refused, got %d", code)
	}
	st := h.mustAdmin("POST", "/api/tunnel/fake/enable", nil, 200)
	if st["url"] != "https://tun.example.com" {
		t.Fatalf("enable: %v", st)
	}

	// Tunnel traffic arrives from loopback but is not local.
	// As in 9router's dashboardGuard.js: a signed-in admin may set up the CLI
	// tools from anywhere, except Cowork (and MITM, which has its own tests).
	for path, want := range map[string]int{"/api/cli-tools/all-statuses": 200, "/api/cli-tools/claude-settings": 200, "/api/cli-tools/codex-profiles": 200,
		"/api/cli-tools/cowork-settings": 403, "/api/cli-tools/cowork": 403, "/api/cli-tools/opencode-mcp": 403} {
		if code := h.doHost("GET", path, "tun.example.com", nil); code != want {
			t.Errorf("%s through a tunnel: %d, want %d", path, code, want)
		}
	}
	for path, want := range map[string]int{"/api/headroom/start": 403, "/api/headroom/stop": 403} {
		if code := h.doHost("POST", path, "tun.example.com", nil); code != want {
			t.Errorf("%s through a tunnel: %d, want %d", path, code, want)
		}
	}
	if code := h.doHost("GET", "/api/connections", "tun.example.com", nil); code != 200 {
		t.Fatalf("dashboard via tunnel allowed by default, got %d", code)
	}
	h.mustAdmin("PUT", "/api/settings", map[string]any{"tunnelDashboardAccess": false}, 200)
	// The dashboard pings /api/health through the tunnel; pages lead to the login.
	for p, want := range map[string]int{"/api/connections": 403, "/": 307, "/dashboard/": 307, "/login/": 200, "/api/health": 200} {
		if code := h.doHost("GET", p, "tun.example.com:443", nil); code != want {
			t.Fatalf("%s via tunnel with dashboard access off: %d, want %d", p, code, want)
		}
	}
	if code := h.doHost("GET", "/v1/models", "tun.example.com", nil); code != 401 {
		t.Fatalf("no key through the tunnel: %d", code)
	}
	key := h.mustAdmin("POST", "/api/keys", map[string]any{"name": "remote"}, 201)["key"].(string)
	if code := h.doHost("GET", "/v1/models", "tun.example.com", map[string]string{"Authorization": "Bearer " + key}); code != 200 {
		t.Fatalf("a valid key through the tunnel: %d", code)
	}
	if code := h.doHost("GET", "/api/connections", "localhost", nil); code != 200 {
		t.Fatalf("local dashboard must keep working, got %d", code)
	}
	h.mustAdmin("POST", "/api/tunnel/fake/disable", nil, 200)
	if code := h.doHost("GET", "/api/connections", "tun.example.com", nil); code != 200 {
		t.Fatalf("after disable the hostname is no longer a tunnel, got %d", code)
	}
}

func TestTunnelInstallIsLocalOnly(t *testing.T) {
	h := newHarness(t)
	if code := h.doHost("POST", "/api/tunnel/fake/install", "", map[string]string{"Cf-Connecting-Ip": "203.0.113.1"}); code != 403 {
		t.Fatalf("remote install must be refused, got %d", code)
	}
	// Locally the request is accepted; the fake provider has no installer.
	resp, body := h.do("POST", "/api/tunnel/fake/install", admin, map[string]any{"sudoPassword": "pw"})
	if resp.StatusCode != 200 || !strings.Contains(string(body), "event: error") || strings.Contains(string(body), "pw\"") {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
}

func TestSelfUpdateEndpointIsLocalOnly(t *testing.T) {
	h := newHarness(t)
	if code := h.doHost("POST", "/api/version/update", "", map[string]string{"Cf-Ray": "x"}); code != 403 {
		t.Fatalf("remote update must be refused, got %d", code)
	}
	resp, body := h.do("POST", "/api/version/update", admin, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(body), "not configured") {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
}

// Each button of the Endpoint page drives its own tunnel and gets the fields
// the page reads.
func TestDashboardTunnelRoutes(t *testing.T) {
	h := newHarness(t)
	st := h.mustAdmin("POST", "/api/tunnel/enable", nil, 200)
	if st["success"] != true || st["tunnelUrl"] != "https://cloudflare.example.com" {
		t.Fatalf("cloudflare: %v", st)
	}
	if st = h.mustAdmin("POST", "/api/tunnel/tailscale-enable", nil, 200); st["success"] != false || st["needsLogin"] != true || st["authUrl"] != "https://login.tailscale.com/a/1" {
		t.Fatalf("tailscale: %v", st)
	}
	status := h.mustAdmin("GET", "/api/tunnel/status", nil, 200)
	cf, ts := status["tunnel"].(map[string]any), status["tailscale"].(map[string]any)
	if cf["settingsEnabled"] != true || cf["tunnelUrl"] != "https://cloudflare.example.com" || ts["settingsEnabled"] != false {
		t.Fatalf("status: %v", status)
	}
	if set := h.mustAdmin("GET", "/api/settings", nil, 200); set["tunnelEnabled"] != true || set["tunnelUrl"] != "https://cloudflare.example.com" {
		t.Fatalf("settings: %v %v", set["tunnelEnabled"], set["tunnelUrl"])
	}
	if h.mustAdmin("POST", "/api/tunnel/disable", nil, 200)["success"] != true {
		t.Fatal("disable")
	}
	if cf = h.mustAdmin("GET", "/api/tunnel/status", nil, 200)["tunnel"].(map[string]any); cf["settingsEnabled"] != false || cf["tunnelUrl"] != "" {
		t.Fatalf("after disable: %v", cf)
	}
}

// What the page saves for a restricted key are short names; they must allow
// the same model under every spelling and hide the rest.
func TestRestrictedKeyResolvesNames(t *testing.T) {
	h := newHarness(t)
	c := h.mustAdmin("POST", "/api/keys", map[string]any{"name": "r"}, 201)
	key, id := c["key"].(string), c["id"].(string)
	ask := func(model string) int {
		resp, _ := h.do("POST", "/v1/chat/completions", key, map[string]any{"model": model, "messages": []any{map[string]any{"role": "user", "content": "x"}}})
		return resp.StatusCode
	}
	h.mustAdmin("PUT", "/api/keys/"+id, map[string]any{"access": map[string]any{"restricted": true, "allow": []string{"cx/gpt-5.6-terra"}}}, 200)
	for model, denied := range map[string]bool{"cx/gpt-5.6-terra": false, "codex/gpt-5.6-terra": false, "codex/GPT-5.6-terra": false, "cx/other": true, "openai/gpt-5.6-terra": true} {
		if got := ask(model); (got == 403) != denied {
			t.Errorf("%s: %d, denied should be %v", model, got, denied)
		}
	}
	// "main" names the combo Main here, so it must not open a model called MAIN.
	h.mustAdmin("POST", "/api/combos", map[string]any{"name": "Main", "models": []string{"cx/gpt-5.6-terra"}}, 201)
	h.mustAdmin("PUT", "/api/keys/"+id, map[string]any{"access": map[string]any{"restricted": true, "allow": []string{"main"}}}, 200)
	for model, denied := range map[string]bool{"Main": false, "MAIN": true, "cx/gpt-5.6-terra": true} {
		if got := ask(model); (got == 403) != denied {
			t.Errorf("combo entry, %s: %d, denied should be %v", model, got, denied)
		}
	}
	h.mustAdmin("PUT", "/api/keys/"+id, map[string]any{"access": map[string]any{"restricted": true, "allow": []string{}}}, 200)
	if _, b := h.do("GET", "/v1/models", key, nil); strings.Contains(string(b), `"id"`) {
		t.Errorf("a key without models sees %.200s", b)
	}
	for body, want := range map[string]string{
		`{"access":{"restricted":true,"x":1}}`:                    "access: unexpected field(s) x",
		`{"access":{"allow":[]}}`:                                 "access.restricted must be a boolean",
		`{"access":{"restricted":true,"allow":[1]}}`:              "access.allow must be an array of strings",
		`{"access":null}`:                                         "access must be an object { restricted, allow }",
		`{"name":3}`:                                              "Name is required",
		`{"note":4}`:                                              "Note must be a string",
		`{"limit":{"type":"eur","value":1}}`:                      "limit.type must be one of: usd, tokens",
		`{"limit":{"type":"tokens","value":1.5,"reset":"daily"}}`: "Token limit must be a whole number",
	} {
		var v any
		_ = json.Unmarshal([]byte(body), &v)
		resp, b := h.do("PUT", "/api/keys/"+id, admin, v)
		if resp.StatusCode != 400 || !strings.Contains(string(b), want) {
			t.Errorf("%s: %d %s", body, resp.StatusCode, b)
		}
	}
	h.mustAdmin("PUT", "/api/keys/"+id, map[string]any{"expiresAt": "2020-01-02"}, 200)
	resp, b := h.do("POST", "/v1/chat/completions", key, map[string]any{"model": "cx/x", "messages": []any{}})
	if resp.StatusCode != 401 || resp.Header.Get("X-Should-Retry") != "false" || !strings.Contains(string(b), "key_expired") {
		t.Errorf("expired: %d %s", resp.StatusCode, b)
	}
}

// The Change Log window reads this from the browser. Donate needs no server.
func TestDashboardMayReadChangelog(t *testing.T) {
	h := newHarness(t)
	resp, _ := h.do("GET", "/login/", "", nil)
	_, connect, ok := strings.Cut(resp.Header.Get("Content-Security-Policy"), "connect-src ")
	if !ok {
		t.Skip("the dashboard is not built in")
	}
	connect, _, _ = strings.Cut(connect, ";")
	if u := "https://raw.githubusercontent.com/keyzerra/9FlowGo/refs/heads/main/CHANGELOG.md"; !slices.Contains(strings.Fields(connect), u) {
		t.Errorf("connect-src lacks %s: %s", u, connect)
	}
	if strings.Contains(connect, "9router.com") {
		t.Errorf("connect-src still allows 9router.com: %s", connect)
	}
}

func TestDashboardMayPingTunnels(t *testing.T) {
	h := newHarness(t)
	resp, _ := h.do("GET", "/login/", "", nil)
	csp := resp.Header.Get("Content-Security-Policy")
	for _, o := range []string{"https://*.trycloudflare.com", "https://*.ts.net"} {
		if csp != "" && !strings.Contains(csp, o) {
			t.Errorf("CSP lacks %s: %s", o, csp)
		}
	}
}
