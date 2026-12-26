package http_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestDatabaseBackupRoundTrip(t *testing.T) {
	h := newHarness(t)
	h.mustAdmin("PUT", "/api/models/alias/fast", map[string]any{"target": "openai/gpt-5-mini"}, 200)
	// Without admin token or session: refused.
	if r, _ := h.do("GET", "/api/settings/database", "", nil); r.StatusCode != 401 {
		t.Fatalf("unauthenticated export: %d", r.StatusCode)
	}
	resp, b := h.do("GET", "/api/settings/database", admin, nil)
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Disposition"), "9flowgo-backup-") {
		t.Fatalf("export: %d %s", resp.StatusCode, b)
	}
	var snap map[string]any
	_ = json.Unmarshal(b, &snap)
	// The shape of a 9router backup, with 9FlowGo's own tables beside it.
	own, _ := snap["9flow-go"].(map[string]any)
	if own["format"] != "9flow-go-backup" || snap["format"] != nil {
		t.Fatalf("own part = %v", own["format"])
	}
	for _, k := range []string{"settings", "providerConnections", "providerNodes", "proxyPools", "apiKeys", "combos", "modelAliases", "customModels", "mitmAlias", "pricing"} {
		if snap[k] == nil {
			t.Errorf("9router needs %s", k)
		}
	}
	if a, _ := snap["modelAliases"].(map[string]any); a["fast"] != "openai/gpt-5-mini" {
		t.Errorf("aliases = %v", a)
	}
	for _, k := range []string{"hasPassword", "databasePath", "tunnelUrl", "mitmSudoEncrypted"} {
		if _, ok := snap["settings"].(map[string]any)[k]; ok {
			t.Errorf("settings carry %s", k)
		}
	}
	if r, _ := h.do("DELETE", "/api/models/alias/fast", admin, nil); r.StatusCode >= 300 {
		t.Fatalf("delete alias: %d", r.StatusCode)
	}
	r := h.mustAdmin("POST", "/api/settings/database", snap, 200)
	if r["success"] != true {
		t.Fatalf("import = %v", r)
	}
	al := h.mustAdmin("GET", "/api/models/alias", nil, 200)
	if al["aliases"].(map[string]any)["fast"] != "openai/gpt-5-mini" {
		t.Fatalf("alias not restored: %v", al)
	}
	h.mustAdmin("POST", "/api/settings/database", own, 200) // a file of an older 9FlowGo
	h.mustAdmin("POST", "/api/settings/database", map[string]any{"providerConnections": []any{}}, 400)
}

func TestSettingsExtras(t *testing.T) {
	h := newHarness(t)
	h.mustAdmin("PATCH", "/api/settings", map[string]any{"rtkEnabled": true}, 200)
	if st := h.mustAdmin("GET", "/api/settings", nil, 200); st["rtkEnabled"] != true {
		t.Fatalf("patch not applied: %v", st)
	}
	// Public routes.
	for _, p := range []string{"/api/health", "/api/tags", "/api/settings/require-login", "/api/init"} {
		if r, _ := h.do("GET", p, "", nil); r.StatusCode != 200 {
			t.Fatalf("%s: %d", p, r.StatusCode)
		}
	}
	resp, _ := h.do("POST", "/api/locale", "", map[string]any{"locale": "id"})
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Set-Cookie"), "NEXT_LOCALE=id") {
		t.Fatalf("locale: %d %v", resp.StatusCode, resp.Header)
	}
	if r, _ := h.do("POST", "/api/locale", "", map[string]any{"locale": "xx"}); r.StatusCode != 400 {
		t.Fatalf("bad locale: %d", r.StatusCode)
	}
	h.mustAdmin("POST", "/api/settings/proxy-test", map[string]any{}, 400)
	h.mustAdmin("POST", "/api/settings/proxy-test", map[string]any{"proxyUrl": "http://127.0.0.1:1", "testUrl": "file:///etc/passwd"}, 500)
	r, _ := h.do("POST", "/api/settings/proxy-test", admin, map[string]any{"proxyUrl": "http://127.0.0.1:1", "timeoutMs": 500})
	if r.StatusCode == http.StatusOK {
		t.Fatal("dead proxy reported ok")
	}
	// pxpipe monitor.
	st := h.mustAdmin("GET", "/api/pxpipe/status", nil, 200)
	if st["installed"] != true || st["mode"] != "native" {
		t.Fatalf("pxpipe status = %v", st)
	}
	if hl := h.mustAdmin("POST", "/api/pxpipe/health", nil, 200); hl["healthy"] != true {
		t.Fatalf("pxpipe health = %v", hl)
	}
	if s := h.mustAdmin("POST", "/api/pxpipe/stop", nil, 200); s["running"] != false || s["stopped"] != true {
		t.Fatalf("pxpipe stop = %v", s)
	}
	h.mustAdmin("POST", "/api/pxpipe/start", nil, 200)
	h.mustAdmin("GET", "/api/pxpipe/stats", nil, 200)
	h.mustAdmin("GET", "/api/pxpipe/logs?limit=5", nil, 200)
}

func TestComboPresets(t *testing.T) {
	h := newHarness(t)
	h.mustAdmin("GET", "/api/combos/presets?source=acme", nil, 400) // only cursor and claude
	h.mustAdmin("POST", "/api/combos", map[string]any{"name": "opus", "models": []string{"cc/mine"}}, 201)
	v := h.mustAdmin("GET", "/api/combos/presets?source=claude", nil, 200)
	names := map[string]string{}
	for _, it := range v["items"].([]any) {
		it := it.(map[string]any)
		names[it["name"].(string)] = it["models"].([]any)[0].(string)
	}
	if names["opusplan"] == "" || names["default"] == "" || !strings.HasPrefix(names["claude-opus-5"], "cc/") || v["toSkip"] != float64(1) {
		t.Fatalf("preview = %v", v)
	}
	c := h.mustAdmin("POST", "/api/combos/presets", map[string]any{"source": "claude"}, 200)
	if c["createdCount"] != v["toCreate"] || c["skippedCount"] != float64(1) {
		t.Fatalf("apply = %v", c)
	}
	c = h.mustAdmin("POST", "/api/combos/presets", map[string]any{"source": "claude"}, 200)
	if c["createdCount"] != float64(0) {
		t.Fatalf("re-apply = %v", c)
	}
}

func TestDashboardChat(t *testing.T) {
	h, _ := modelsHarness(t)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "acme", "name": "k", "apiKey": "good-key"}, 201)
	// No session, no admin token: refused even though no API key is involved.
	if r, _ := h.do("POST", "/api/dashboard/chat/completions", "", map[string]any{"model": "acme/a-1", "messages": []any{map[string]any{"role": "user", "content": "hi"}}}); r.StatusCode != 401 {
		t.Fatalf("unauthenticated dashboard chat: %d", r.StatusCode)
	}
	v := h.mustAdmin("POST", "/api/dashboard/chat/completions", map[string]any{"model": "acme/a-1", "messages": []any{map[string]any{"role": "user", "content": "hi"}}}, 200)
	if ch, _ := v["choices"].([]any); len(ch) != 1 {
		t.Fatalf("dashboard chat = %v", v)
	}
}

// A file saved before the program had its name is restored like a new one.
func TestRestoreBackupWithOldNames(t *testing.T) {
	h := newHarness(t)
	h.mustAdmin("PUT", "/api/models/alias/fast", map[string]any{"target": "openai/gpt-5-mini"}, 200)
	file := h.mustAdmin("GET", "/api/settings/database", nil, 200)
	own, _ := file["9flow-go"].(map[string]any)
	if own == nil || own["format"] != "9flow-go-backup" {
		t.Fatalf("own part = %v", own)
	}
	own["format"] = "router-go-backup"
	delete(file, "9flow-go")
	file["routerGo"] = own
	h.mustAdmin("DELETE", "/api/models/alias/fast", nil, 204)
	h.mustAdmin("POST", "/api/settings/database", file, 200)
	if got := fmt.Sprint(h.mustAdmin("GET", "/api/models/alias", nil, 200)); !strings.Contains(got, "gpt-5-mini") {
		t.Errorf("alias not restored: %s", got)
	}
}
