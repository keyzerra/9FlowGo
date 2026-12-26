package http_test

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestProvidersClient(t *testing.T) {
	h := newHarness(t)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "glm", "name": "g-" + strings.Repeat("a", 40), "apiKey": "sk-secret-glm", "priority": 2}, 201)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "deepseek", "name": "d", "apiKey": "sk-secret-ds", "priority": 1}, 201)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "openai", "name": "o", "apiKey": "sk-o", "priority": 0}, 201)

	_, b := h.do("GET", "/api/providers/client?pageSize=1", admin, nil)
	if strings.Contains(string(b), "sk-secret") {
		t.Fatalf("secret leaked: %s", b)
	}
	var d struct {
		Connections     []map[string]any
		ProviderOptions []string
		Pagination      map[string]float64
		Totals          map[string]float64
	}
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err, string(b))
	}
	if len(d.Connections) != 1 || d.Connections[0]["provider"] != "deepseek" || d.Pagination["totalPages"] != 2 ||
		d.Totals["eligibleConnections"] != 2 || strings.Join(d.ProviderOptions, ",") != "deepseek,glm" {
		t.Fatalf("page 1: %s", b)
	}
	_, b = h.do("GET", "/api/providers/client?provider=glm&page=9", admin, nil)
	_ = json.Unmarshal(b, &d)
	if len(d.Connections) != 1 || d.Connections[0]["name"] != "g-aaaaaa***" || d.Pagination["page"] != 1 || d.Totals["providerFilteredConnections"] != 1 {
		t.Fatalf("glm: %s", b)
	}
}

func TestSSOStartAliases(t *testing.T) {
	h := newHarness(t)
	for _, p := range []string{"/api/auth/oidc/start", "/api/auth/saml/start"} {
		r, _ := h.do("GET", p, "", nil)
		if r.StatusCode == 404 || r.StatusCode == 405 {
			t.Fatalf("%s: %d", p, r.StatusCode)
		}
	}
}
