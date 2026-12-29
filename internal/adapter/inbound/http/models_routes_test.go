package http_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	catalogadapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func modelsHarness(t *testing.T) (*harness, *seenHeaders) {
	t.Helper()
	sh := &seenHeaders{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sh.add(r)
		w.Header().Set("Content-Type", "application/json")
		auth := r.Header.Get("Authorization")
		switch {
		case r.URL.Path == "/v1/models":
			io.WriteString(w, `{"data":[{"id":"m-live-1"},{"id":"m-live-2","owned_by":"x"}]}`)
		case r.URL.Path == "/v1/chat/completions":
			if auth == "Bearer bad-key" {
				w.WriteHeader(401)
				io.WriteString(w, `{"error":{"message":"invalid key bad-key"}}`)
				return
			}
			io.WriteString(w, `{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"h"},"finish_reason":"length"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(up.Close)
	cat := catalogadapter.NewStatic([]catalog.Provider{
		{ID: "acme", Alias: "ac", Name: "Acme", Format: shared.FormatOpenAI, Auth: catalog.AuthBearer, BaseURL: up.URL + "/v1/chat/completions",
			Models: []catalog.Model{{ID: "a-1", Name: "A one"}, {ID: "a-2", Name: "A two"}}},
	})
	return newHarnessWith(t, cat), sh
}

type seenHeaders struct{ seen }

func TestModelsDisabledAndCustom(t *testing.T) {
	h, _ := modelsHarness(t)
	list := func() []string {
		v := h.mustAdmin("GET", "/api/models", nil, 200)
		var ids []string
		for _, m := range v["models"].([]any) {
			ids = append(ids, m.(map[string]any)["model"].(string))
		}
		return ids
	}
	if got := strings.Join(list(), ","); got != "a-1,a-2" {
		t.Fatalf("models = %s", got)
	}
	h.mustAdmin("POST", "/api/models/disabled", map[string]any{"providerAlias": "acme", "ids": []string{"a-2"}}, 200)
	h.mustAdmin("POST", "/api/models/custom", map[string]any{"providerAlias": "acme", "id": "my-model", "caps": map[string]any{"vision": true, "bogus": true}}, 200)
	if got := strings.Join(list(), ","); got != "a-1,my-model" {
		t.Fatalf("after disable/custom = %s", got)
	}
	d := h.mustAdmin("GET", "/api/models/disabled?providerAlias=acme", nil, 200)
	if ids := d["ids"].([]any); len(ids) != 1 || ids[0] != "a-2" {
		t.Fatalf("disabled = %v", d)
	}
	c := h.mustAdmin("GET", "/api/models/custom", nil, 200)
	cm := c["models"].([]any)[0].(map[string]any)
	if caps := cm["caps"].(map[string]any); caps["bogus"] != nil || caps["vision"] != true {
		t.Fatalf("caps not filtered: %v", cm)
	}
	// Bad ids are refused.
	h.mustAdmin("POST", "/api/models/custom", map[string]any{"providerAlias": "acme", "id": "x\r\ny"}, 400)
	h.mustAdmin("POST", "/api/models/custom", map[string]any{"providerAlias": "nope", "id": "x"}, 400)

	// The custom model routes.
	key := h.mustAdmin("POST", "/api/keys", map[string]any{"name": "cli"}, 201)["key"].(string)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "acme", "apiKey": "good-key"}, 201)
	resp, b := h.do("POST", "/v1/chat/completions", key, map[string]any{"model": "ac/my-model", "messages": []any{map[string]any{"role": "user", "content": "x"}}})
	if resp.StatusCode != 200 {
		t.Fatalf("custom model chat: %d %s", resp.StatusCode, b)
	}

	h.mustAdmin("DELETE", "/api/models/disabled?providerAlias=acme&id=a-2", nil, 200)
	h.mustAdmin("DELETE", "/api/models/custom?providerAlias=acme&id=my-model", nil, 200)
	if got := strings.Join(list(), ","); got != "a-1,a-2" {
		t.Fatalf("after re-enable = %s", got)
	}
}

func TestProviderConnectionTest(t *testing.T) {
	h, _ := modelsHarness(t)
	good := h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "acme", "apiKey": "good-key"}, 201)["id"].(string)
	bad := h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "acme", "apiKey": "bad-key"}, 201)["id"].(string)

	r := h.mustAdmin("POST", "/api/providers/"+good+"/test", nil, 200)
	if r["valid"] != true {
		t.Fatalf("good: %v", r)
	}
	r = h.mustAdmin("POST", "/api/providers/"+bad+"/test", nil, 200)
	if r["valid"] != false || !strings.Contains(r["error"].(string), "Invalid API key") {
		t.Fatalf("bad: %v", r)
	}
	if strings.Contains(r["error"].(string), "bad-key") {
		t.Fatalf("secret leaked in error: %v", r)
	}
	batch := h.mustAdmin("POST", "/api/providers/test-batch", map[string]any{"mode": "provider", "providerId": "acme"}, 200)
	sum := batch["summary"].(map[string]any)
	if sum["total"] != float64(2) || sum["passed"] != float64(1) {
		t.Fatalf("batch summary = %v", sum)
	}
	h.mustAdmin("POST", "/api/providers/test-batch", map[string]any{"mode": "weird"}, 400)

	v := h.mustAdmin("POST", "/api/providers/validate", map[string]any{"provider": "acme", "apiKey": "bad-key"}, 200)
	if v["valid"] != false {
		t.Fatalf("validate bad: %v", v)
	}
	v = h.mustAdmin("POST", "/api/providers/validate", map[string]any{"provider": "acme", "apiKey": "good-key"}, 200)
	if v["valid"] != true {
		t.Fatalf("validate good: %v", v)
	}

	m := h.mustAdmin("GET", "/api/providers/"+good+"/models", nil, 200)
	if m["source"] != "live" || len(m["models"].([]any)) != 2 {
		t.Fatalf("live models: %v", m)
	}

	p := h.mustAdmin("POST", "/api/models/test", map[string]any{"model": "acme/a-1"}, 200)
	if p["ok"] != true {
		t.Fatalf("ping: %v", p)
	}
	p = h.mustAdmin("POST", "/api/models/test", map[string]any{"model": "acme/a-1", "kind": "image"}, 200)
	if p["ok"] != false {
		t.Fatalf("image ping should be unsupported: %v", p)
	}
}

func TestProviderOverrides(t *testing.T) {
	h, sh := modelsHarness(t)
	h.mustAdmin("PUT", "/api/providers/ac/overrides", map[string]any{"headers": map[string]string{"Authorization": "x"}}, 400)
	h.mustAdmin("PUT", "/api/providers/ac/overrides", map[string]any{"headers": map[string]string{"X-Forwarded-For": "1.2.3.4"}}, 400)
	h.mustAdmin("PUT", "/api/providers/ac/overrides", map[string]any{"headers": map[string]string{"X-Bad": "a\r\nb"}}, 400)
	h.mustAdmin("PUT", "/api/providers/ac/overrides", map[string]any{"headers": map[string]string{"X-Team": "blue"}}, 200)
	g := h.mustAdmin("GET", "/api/providers/acme/overrides", nil, 200)
	if g["headers"].(map[string]any)["X-Team"] != "blue" {
		t.Fatalf("overrides = %v", g)
	}
	id := h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "acme", "apiKey": "good-key"}, 201)["id"].(string)
	h.mustAdmin("POST", "/api/providers/"+id+"/test", nil, 200)
	found := false
	for _, x := range sh.hdrs() {
		if x == "blue" {
			found = true
		}
	}
	if !found {
		t.Fatal("override header not sent upstream")
	}
}

func TestModelAvailabilityClearCooldown(t *testing.T) {
	h, _ := modelsHarness(t)
	a := h.mustAdmin("GET", "/api/models/availability", nil, 200)
	if a["unavailableCount"] != float64(0) {
		t.Fatalf("availability = %v", a)
	}
	h.mustAdmin("POST", "/api/models/availability", map[string]any{"action": "clearCooldown", "provider": "acme", "model": "a-1"}, 200)
	h.mustAdmin("POST", "/api/models/availability", map[string]any{"action": "nope"}, 400)
	resp, b := h.do("GET", "/api/models/catalog-sync", admin, nil)
	var st map[string]any
	_ = json.Unmarshal(b, &st)
	if resp.StatusCode != 200 || st["running"] != false {
		t.Fatalf("catalog-sync state: %d %s", resp.StatusCode, b)
	}
}

func TestSuggestedModelsRejectsArbitraryURL(t *testing.T) {
	h, _ := modelsHarness(t)
	h.mustAdmin("GET", "/api/providers/suggested-models?type=openrouter-free&url=http://169.254.169.254/latest", nil, 400)
	h.mustAdmin("GET", "/api/providers/suggested-models?type=unknown", nil, 400)
}

func (s *seenHeaders) add(r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, r.Header.Get("X-Team"))
}

func (s *seenHeaders) hdrs() []string { return s.list() }

// Gemini clients list models too, and one model comes with its limits.
func TestModelListsForClients(t *testing.T) {
	h, _ := modelsHarness(t)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "acme", "name": "c", "apiKey": "good"}, 201)
	resp, b := h.do("GET", "/v1beta/models", "", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"name":"models/ac/a-1"`) || !strings.Contains(string(b), "generateContent") {
		t.Errorf("%d %s", resp.StatusCode, b)
	}
	if resp, b = h.do("GET", "/v1/models/ac/a-1", "", nil); resp.StatusCode != 200 || !strings.Contains(string(b), `"id":"ac/a-1"`) {
		t.Errorf("%d %s", resp.StatusCode, b)
	}
}

// The price list has long-prompt tiers, which the editor sends back unchanged.
func TestPricingAcceptsItsOwnList(t *testing.T) {
	h, _ := modelsHarness(t)
	long := map[string]any{"threshold": 1, "input": 9}
	h.mustAdmin("PATCH", "/api/pricing", map[string]any{"acme": map[string]any{"a-1": map[string]any{"input": 2, "long_context": long}}}, 200)
	if v := h.mustAdmin("GET", "/api/pricing", nil, 200); v["acme"] == nil {
		t.Errorf("%v", v)
	}
	h.mustAdmin("PATCH", "/api/pricing", map[string]any{"acme": map[string]any{"a-1": map[string]any{"foo": 2}}}, 400)
}
