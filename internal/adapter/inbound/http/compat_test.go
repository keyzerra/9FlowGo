package http_test

import (
	"strings"
	"testing"
)

// The management API in the 9router shape, as the original dashboard
// (web-ui/) calls it.

func TestCompatKeys(t *testing.T) {
	h := newHarness(t)
	created := h.mustAdmin("POST", "/api/keys", map[string]any{"name": "laptop",
		"access": map[string]any{"restricted": true, "allow": []string{"openai/gpt-5", "openai/gpt-5", " "}}}, 201)
	full, id := created["key"].(string), created["id"].(string)
	if full == "" || id == "" || created["machineId"] == "" {
		t.Fatalf("create = %v", created)
	}

	list := h.mustAdmin("GET", "/api/keys", nil, 200)["keys"].([]any)
	if len(list) != 1 {
		t.Fatalf("keys = %v", list)
	}
	k := list[0].(map[string]any)
	acc := k["access"].(map[string]any)
	if k["key"] != full || k["isActive"] != true || acc["restricted"] != true || len(acc["allow"].([]any)) != 1 {
		t.Fatalf("listed key = %v", k)
	}

	up := h.mustAdmin("PUT", "/api/keys/"+id, map[string]any{"isActive": false, "expiresAt": "2030-01-02T03:04:05Z",
		"access": map[string]any{"restricted": false, "allow": []string{"x/y"}}}, 200)["key"].(map[string]any)
	if up["isActive"] != false || !strings.HasPrefix(up["expiresAt"].(string), "2030-01-02") ||
		len(up["access"].(map[string]any)["allow"].([]any)) != 0 {
		t.Fatalf("updated = %v", up)
	}
	// Only the list carries the usage state, as in 9router.
	listed := h.mustAdmin("GET", "/api/keys", nil, 200)["keys"].([]any)[0].(map[string]any)
	if _, has := up["limitStatus"]; has || listed["limitStatus"].(map[string]any)["expired"] != false {
		t.Fatalf("limitStatus = %v, listed %v", up["limitStatus"], listed["limitStatus"])
	}
	cleared := h.mustAdmin("PUT", "/api/keys/"+id, map[string]any{"expiresAt": nil}, 200)["key"].(map[string]any)
	if cleared["expiresAt"] != nil || cleared["limitStatus"] != nil {
		t.Fatalf("expiry not cleared: %v", cleared)
	}

	if k := h.mustAdmin("PUT", "/api/keys/"+id, map[string]any{"note": " home "}, 200)["key"].(map[string]any); k["note"] != "home" {
		t.Fatalf("note = %v", k)
	}
	h.mustAdmin("PUT", "/api/keys/"+id, map[string]any{"note": strings.Repeat("n", 501)}, 400)
	h.mustAdmin("PUT", "/api/keys/"+id, map[string]any{"limit": map[string]any{"requests": 5}}, 400)
	h.mustAdmin("PUT", "/api/keys/"+id, map[string]any{"name": strings.Repeat("n", 101)}, 400)
	h.mustAdmin("POST", "/api/keys", map[string]any{}, 400)

	if h.mustAdmin("GET", "/api/keys/"+id, nil, 200)["key"].(map[string]any)["id"] != id {
		t.Fatal("get by id")
	}
	if h.mustAdmin("DELETE", "/api/keys/"+id, nil, 200)["message"] == nil {
		t.Fatal("delete message")
	}
	h.mustAdmin("DELETE", "/api/keys/"+id, nil, 404)
	h.mustAdmin("GET", "/api/keys/"+id, nil, 404)
}

func TestCompatCombosAndStrategies(t *testing.T) {
	h := newHarness(t)
	c := h.mustAdmin("POST", "/api/combos", map[string]any{"name": "main", "models": []string{"openai/gpt-5"}}, 201)
	id := c["id"].(string)
	if c["name"] != "main" || c["createdAt"] == nil || c["kind"] != nil {
		t.Fatalf("create = %v", c)
	}
	h.mustAdmin("POST", "/api/combos", map[string]any{"name": "main", "models": []string{}}, 400)
	h.mustAdmin("POST", "/api/combos", map[string]any{"name": "bad name", "models": []string{}}, 400)

	// PUT merges: models kept when only the name changes.
	up := h.mustAdmin("PUT", "/api/combos/"+id, map[string]any{"name": "primary"}, 200)
	if up["name"] != "primary" || len(up["models"].([]any)) != 1 {
		t.Fatalf("update = %v", up)
	}
	if got := h.mustAdmin("GET", "/api/combos", nil, 200)["combos"].([]any); len(got) != 1 {
		t.Fatalf("combos = %v", got)
	}

	// Per-combo strategies go through settings.comboStrategies.
	h.mustAdmin("PATCH", "/api/settings", map[string]any{"comboStrategies": map[string]any{
		"primary": map[string]any{"fallbackStrategy": "round-robin"}}}, 200)
	st := h.mustAdmin("GET", "/api/settings", nil, 200)["comboStrategies"].(map[string]any)
	if st["primary"].(map[string]any)["fallbackStrategy"] != "round-robin" {
		t.Fatalf("comboStrategies = %v", st)
	}
	h.mustAdmin("PATCH", "/api/settings", map[string]any{"comboStrategies": map[string]any{}}, 200)
	if st := h.mustAdmin("GET", "/api/settings", nil, 200)["comboStrategies"].(map[string]any); len(st) != 0 {
		t.Fatalf("strategy not cleared: %v", st)
	}

	if h.mustAdmin("DELETE", "/api/combos/"+id, nil, 200)["success"] != true {
		t.Fatal("delete")
	}
	h.mustAdmin("GET", "/api/combos/"+id, nil, 404)
}

func TestCompatAliases(t *testing.T) {
	h := newHarness(t)
	r := h.mustAdmin("PUT", "/api/models/alias", map[string]any{"model": "openai/gpt-5", "alias": "fast"}, 200)
	if r["success"] != true || r["alias"] != "fast" {
		t.Fatalf("set = %v", r)
	}
	if a := h.mustAdmin("GET", "/api/models/alias", nil, 200)["aliases"].(map[string]any); a["fast"] != "openai/gpt-5" {
		t.Fatalf("aliases = %v", a)
	}
	h.mustAdmin("PUT", "/api/models/alias", map[string]any{"model": "openai/gpt-5"}, 400)
	h.mustAdmin("DELETE", "/api/models/alias?alias=fast", nil, 200)
	if a := h.mustAdmin("GET", "/api/models/alias", nil, 200)["aliases"].(map[string]any); len(a) != 0 {
		t.Fatalf("alias not deleted: %v", a)
	}
}

func TestCompatNodesAndConnections(t *testing.T) {
	h := newHarness(t)
	n := h.mustAdmin("POST", "/api/provider-nodes", map[string]any{"type": "openai-compatible", "apiType": "chat",
		"name": "Local", "prefix": "loc", "baseUrl": "http://127.0.0.1:9/v1/"}, 201)["node"].(map[string]any)
	nodeID := n["id"].(string)
	if !strings.HasPrefix(nodeID, "openai-compatible-chat-") || n["baseUrl"] != "http://127.0.0.1:9/v1" || n["apiType"] != "chat" {
		t.Fatalf("node = %v", n)
	}
	h.mustAdmin("POST", "/api/provider-nodes", map[string]any{"type": "custom-embedding", "name": "E", "prefix": "emb"}, 201)
	nodes := h.mustAdmin("GET", "/api/provider-nodes", nil, 200)["nodes"].([]any)
	if len(nodes) != 2 {
		t.Fatalf("nodes = %v", nodes)
	}

	// A connection names the node by its 9router id.
	conn := h.mustAdmin("POST", "/api/providers", map[string]any{"provider": nodeID, "apiKey": "sk-1", "name": "k1"}, 201)
	c := conn["connection"].(map[string]any)
	if c["provider"] != nodeID || c["isActive"] != true {
		t.Fatalf("connection = %v", conn)
	}
	list := h.mustAdmin("GET", "/api/providers", nil, 200)["connections"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["provider"] != nodeID {
		t.Fatalf("connections = %v", list)
	}

	// Renaming the prefix keeps the connection on the node.
	h.mustAdmin("PUT", "/api/provider-nodes/"+nodeID, map[string]any{"name": "Local", "prefix": "loc2",
		"apiType": "chat", "baseUrl": "http://127.0.0.1:9/v1"}, 200)
	list = h.mustAdmin("GET", "/api/providers", nil, 200)["connections"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["provider"] != nodeID {
		t.Fatalf("connection lost its node: %v", list)
	}

	// Deleting the node deletes its connections.
	h.mustAdmin("DELETE", "/api/provider-nodes/"+nodeID, nil, 200)
	if list := h.mustAdmin("GET", "/api/providers", nil, 200)["connections"].([]any); len(list) != 0 {
		t.Fatalf("connections left: %v", list)
	}
	h.mustAdmin("DELETE", "/api/provider-nodes/"+nodeID, nil, 404)
}

// The Token Saver page spreads customPromptConfig and calls presets.find: an
// unset config must still come back as { active, presets: [] }.
func TestCompatSettingsPromptConfigNeverNull(t *testing.T) {
	h := newHarness(t)
	cpc, ok := h.mustAdmin("GET", "/api/settings", nil, 200)["customPromptConfig"].(map[string]any)
	if !ok {
		t.Fatal("customPromptConfig missing or null")
	}
	if p, ok := cpc["presets"].([]any); !ok || len(p) != 0 {
		t.Fatalf("presets = %v", cpc["presets"])
	}
}
