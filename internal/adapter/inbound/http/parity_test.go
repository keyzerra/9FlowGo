package http_test

import (
	"strings"
	"sync/atomic"
	"testing"
)

// Behaviour checked against the original 9router side by side.

func TestKeyLimitBlocksWhenSpent(t *testing.T) {
	up := fakeOpenAI(t, new(atomic.Int32))
	defer up.Close()
	h := newHarness(t)
	key := h.simpleSetup(up.URL)
	id := h.mustAdmin("GET", "/api/keys", nil, 200)["keys"].([]any)[0].(map[string]any)["id"].(string)
	limit := func(l any, want int) map[string]any {
		return h.mustAdmin("PUT", "/api/keys/"+id, map[string]any{"limit": l}, want)
	}
	limit(map[string]any{"type": "tokens", "value": 1.5, "reset": "daily"}, 400)
	limit(map[string]any{"type": "usd", "value": 5, "reset": "hourly"}, 400)

	if resp, b := h.chat(key, "up/m1", "hi", nil); resp.StatusCode != 200 {
		t.Fatalf("no limit: %d %s", resp.StatusCode, b)
	}
	limit(map[string]any{"type": "tokens", "value": 6, "reset": "daily"}, 200) // 5 + 1 are spent
	resp, b := h.chat(key, "up/m1", "hi", nil)
	if resp.StatusCode != 429 || resp.Header.Get("Retry-After") == "" || !strings.Contains(string(b), "daily limit") {
		t.Fatalf("spent key: %d %s", resp.StatusCode, b)
	}
	st := h.mustAdmin("GET", "/api/keys", nil, 200)["keys"].([]any)[0].(map[string]any)["limitStatus"].(map[string]any)
	if st["blocked"] != true || st["used"] != float64(6) || st["resetsAt"] == nil {
		t.Fatalf("limitStatus = %v", st)
	}
	limit(nil, 200)
	if resp, _ := h.chat(key, "up/m1", "hi", nil); resp.StatusCode != 200 {
		t.Fatalf("limit removed: %d", resp.StatusCode)
	}
}

func TestPricingEditor(t *testing.T) {
	h := newHarness(t)
	h.mustAdmin("PATCH", "/api/pricing", map[string]any{"openai": map[string]any{"m": map[string]any{"input": -1}}}, 400)
	h.mustAdmin("PATCH", "/api/pricing", map[string]any{"openai": map[string]any{"m": map[string]any{"bogus": 1}}}, 400)
	h.mustAdmin("PATCH", "/api/pricing", map[string]any{"openai": map[string]any{
		"m":  map[string]any{"input": 1, "output": 2, "cached": 3, "reasoning": 4, "cache_creation": 5},
		"m2": map[string]any{"input": 9}}}, 200)
	get := func() map[string]any {
		p, _ := h.mustAdmin("GET", "/api/pricing", nil, 200)["openai"].(map[string]any)
		return p
	}
	if m := get()["m"].(map[string]any); m["reasoning"] != float64(4) || m["cached"] != float64(3) {
		t.Fatalf("price = %v", m)
	}
	h.mustAdmin("DELETE", "/api/pricing?provider=openai&model=m", nil, 200)
	if p := get(); p["m"] != nil || p["m2"] == nil {
		t.Fatalf("after one reset: %v", p)
	}
	h.mustAdmin("DELETE", "/api/pricing", nil, 200)
	if p := get(); p["m2"] != nil {
		t.Fatalf("after full reset: %v", p)
	}
}

func TestSettingsKeepDashboardKeys(t *testing.T) {
	h := newHarness(t)
	node := h.mustAdmin("POST", "/api/provider-nodes", map[string]any{"type": "openai-compatible", "apiType": "chat",
		"name": "L", "prefix": "loc", "baseUrl": "http://127.0.0.1:9/v1"}, 201)["node"].(map[string]any)["id"].(string)
	h.mustAdmin("PATCH", "/api/settings", map[string]any{
		"quotaVisibility":    map[string]any{"claude": map[string]any{"hidden": []string{"x"}}},
		"providerThinking":   map[string]any{node: map[string]any{"mode": "high"}},
		"providerStrategies": map[string]any{node: map[string]any{"fallbackStrategy": "round-robin"}},
		"hasPassword":        true,
	}, 200)
	st := h.mustAdmin("GET", "/api/settings", nil, 200)
	if st["quotaVisibility"].(map[string]any)["claude"] == nil || st["providerThinking"].(map[string]any)[node] == nil ||
		st["providerStrategies"].(map[string]any)[node] == nil || st["uiExtra"] != nil {
		t.Fatalf("settings = %v", st)
	}
	// A map is replaced as a whole, so entries can be removed.
	st = h.mustAdmin("PATCH", "/api/settings", map[string]any{"providerThinking": map[string]any{}}, 200)
	if len(st["providerThinking"].(map[string]any)) != 0 {
		t.Fatalf("providerThinking = %v", st["providerThinking"])
	}
}

func TestConnectionPoolCanBeUnset(t *testing.T) {
	h := newHarness(t)
	pool := h.mustAdmin("POST", "/api/proxy-pools", map[string]any{"name": "p", "proxyUrl": "http://127.0.0.1:1"}, 201)["proxyPool"].(map[string]any)["id"].(string)
	id := h.mustAdmin("POST", "/api/providers", map[string]any{"provider": "openai", "apiKey": "sk", "name": "a"}, 201)["connection"].(map[string]any)["id"].(string)
	h.mustAdmin("PUT", "/api/providers/"+id, map[string]any{"proxyPoolId": pool}, 200)
	if v := h.mustAdmin("DELETE", "/api/proxy-pools/"+pool, nil, 409); v["boundConnectionCount"] != float64(1) {
		t.Fatalf("in use: %v", v)
	}
	h.mustAdmin("PUT", "/api/providers/"+id, map[string]any{"proxyPoolId": nil}, 200)
	h.mustAdmin("DELETE", "/api/proxy-pools/"+pool, nil, 200)
}
