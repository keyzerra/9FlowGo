package http_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

type fakeMITM struct {
	port.MITM
	calls   []string
	cached  string
	needs   bool
	busy    bool
	dns     map[string]bool
	aliases map[string]json.RawMessage
}

func (f *fakeMITM) Status(context.Context) port.MITMStatus {
	return port.MITMStatus{Running: true, PID: 9, CertExists: true, DNSStatus: f.dns}
}
func (f *fakeMITM) Start(_ context.Context, key, pw string, force bool) (int, error) {
	if f.busy && !force {
		return 0, &port.MITMPortBusyError{Owner: port.MITMPortOwner{PID: 5, Name: "nginx"}}
	}
	f.calls = append(f.calls, "start "+key+" "+pw)
	return 9, nil
}
func (f *fakeMITM) Stop(_ context.Context, pw string) error {
	f.calls = append(f.calls, "stop "+pw)
	return nil
}
func (f *fakeMITM) SetDNS(_ context.Context, tool string, on bool, _ string) error {
	f.dns[tool] = on
	return nil
}
func (f *fakeMITM) TrustCert(context.Context, string) error {
	f.calls = append(f.calls, "trust")
	return nil
}
func (f *fakeMITM) CachedPassword() string               { return f.cached }
func (f *fakeMITM) SetCachedPassword(p string)           { f.cached = p }
func (f *fakeMITM) SavedPassword(context.Context) string { return "" }
func (f *fakeMITM) NeedsSudoPassword() bool              { return f.needs }
func (f *fakeMITM) IsAdmin() bool                        { return false }
func (f *fakeMITM) IsWindows() bool                      { return false }
func (f *fakeMITM) Aliases(_ context.Context, t string) (json.RawMessage, error) {
	return f.aliases[t], nil
}
func (f *fakeMITM) AllAliases(context.Context) (map[string]json.RawMessage, error) {
	return f.aliases, nil
}
func (f *fakeMITM) SetAliases(_ context.Context, t string, m json.RawMessage) (json.RawMessage, error) {
	f.aliases[t] = m
	return m, nil
}

func TestMITMRoutes(t *testing.T) {
	h := newHarness(t)
	f := &fakeMITM{needs: true, dns: map[string]bool{}, aliases: map[string]json.RawMessage{}}
	h.app.MITM = f
	h.srv.Config.Handler = h.app.Handler()
	const p = "/api/cli-tools/antigravity-mitm"
	expect := func(method, path string, body any, status int, want string) {
		t.Helper()
		resp, b := h.do(method, path, admin, body)
		if resp.StatusCode != status || !strings.Contains(string(b), want) {
			t.Errorf("%s %s %v = %d %s, want %d %s", method, path, body, resp.StatusCode, b, status, want)
		}
	}
	m := func(kv ...any) map[string]any {
		o := map[string]any{}
		for i := 0; i < len(kv); i += 2 {
			o[kv[i].(string)] = kv[i+1]
		}
		return o
	}
	if resp, _ := h.do("GET", p, "", nil); resp.StatusCode != 401 {
		t.Errorf("no session: %d", resp.StatusCode)
	}
	expect("GET", p, nil, 200, `"needsSudoPassword":true`)
	expect("GET", p, nil, 200, `"mitmRouterBaseUrl":"http://localhost:20128"`)
	expect("POST", p, m("sudoPassword", "x"), 400, "Missing apiKey")
	expect("POST", p, m("apiKey", "k"), 400, "Missing sudoPassword")
	expect("POST", p, m("apiKey", "k", "sudoPassword", "pw", "mitmRouterBaseUrl", "ftp://x"), 400, "must use http or https")
	expect("POST", p, m("apiKey", "k", "sudoPassword", "pw", "mitmRouterBaseUrl", "nope"), 400, "Invalid MITM router URL")
	f.busy = true
	expect("POST", p, m("apiKey", "k", "sudoPassword", "pw"), 409, `"portOwner":{"pid":5,"name":"nginx"}`)
	key := h.mustAdmin("POST", "/api/keys", map[string]any{"name": "ide"}, 201)
	expect("POST", p, m("apiKeyId", key["id"], "mitmRouterBaseUrl", "http://r:1/", "forceKillPort443", true), 200, `"pid":9`)
	if f.calls[0] != "start "+key["key"].(string)+" pw" {
		t.Errorf("start call %q", f.calls[0])
	}
	expect("GET", p, nil, 200, `"mitmRouterBaseUrl":"http://r:1"`)

	expect("PUT", p+"/alias", m("tool", "kiro", "mappings", m("auto", "p/m")), 403, "DNS must be enabled for kiro")
	expect("PATCH", p, m("action", "enable"), 400, "tool and action required")
	expect("PATCH", p, m("tool", "kiro", "action", "x"), 400, "action must be")
	expect("PATCH", p, m("tool", "kiro", "action", "enable"), 200, `"dnsStatus":{"kiro":true}`)
	expect("PATCH", p, m("action", "trust-cert"), 200, `"certTrusted":false`)
	expect("PUT", p+"/alias", m("tool", "kiro"), 400, "tool and mappings required")
	expect("PUT", p+"/alias", m("tool", "kiro", "mappings", m("auto", "p/m")), 200, `"aliases":{"auto":"p/m"}`)
	expect("GET", p+"/alias?tool=kiro", nil, 200, `{"aliases":{"auto":"p/m"}}`)
	expect("GET", p+"/alias", nil, 200, `{"aliases":{"kiro":{"auto":"p/m"}}}`)
	expect("DELETE", p, nil, 200, `"running":false`)

	// The encrypted sudo password is neither writable nor readable.
	for _, method := range []string{"PUT", "PATCH"} {
		_, b := h.do(method, "/api/settings", admin, m("mitmSudoEncrypted", "evil"))
		if st, _ := h.app.Settings.Get(context.Background()); st.MITMSudoEncrypted != "" || strings.Contains(string(b), "evil") {
			t.Errorf("%s set mitmSudoEncrypted", method)
		}
	}
}
