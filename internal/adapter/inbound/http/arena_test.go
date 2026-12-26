package http_test

import "testing"

func TestArena(t *testing.T) {
	h := newHarness(t)
	if r, _ := h.do("GET", "/api/arena", "", nil); r.StatusCode != 401 {
		t.Errorf("without a session: %d", r.StatusCode)
	}
	if v := h.mustAdmin("GET", "/api/arena", nil, 200); v["total"] != 0.0 || len(v["standings"].([]any)) != 0 || v["battles"] == nil {
		t.Errorf("empty board: %v", v)
	}
	vote := func(a, b, outcome string) map[string]any {
		return map[string]any{"modelA": a, "modelB": b, "outcome": outcome, "blind": true, "a": map[string]any{"ms": 900}, "b": map[string]any{"ms": 1100}}
	}
	// "cc" is the alias of "claude": both votes are about the same model.
	h.mustAdmin("POST", "/api/arena", vote("cc/claude-opus-5-6", "deepseek/deepseek-v4", "a"), 200)
	v := h.mustAdmin("POST", "/api/arena", vote("deepseek/deepseek-v4", "claude/claude-opus-5-6", "b"), 200)
	top := v["standings"].([]any)[0].(map[string]any)
	if v["total"] != 2.0 || top["model"] != "claude/claude-opus-5-6" || top["wins"] != 2.0 || top["avgMs"] != 1000.0 {
		t.Errorf("board after two votes: %v", v)
	}
	h.mustAdmin("POST", "/api/arena", vote("cc/claude-opus-5-6", "claude/claude-opus-5-6", "a"), 400)
	h.mustAdmin("POST", "/api/arena", vote("cc/claude-opus-5-6", "deepseek/deepseek-v4", "x"), 400)

	id := v["battle"].(map[string]any)["id"].(string)
	if v = h.mustAdmin("DELETE", "/api/arena/"+id, nil, 200); v["total"] != 1.0 {
		t.Errorf("after deleting one: %v", v["total"])
	}
	h.mustAdmin("DELETE", "/api/arena/"+id, nil, 404)
	if v = h.mustAdmin("DELETE", "/api/arena", nil, 200); v["total"] != 0.0 {
		t.Errorf("after clearing: %v", v["total"])
	}
	if v = h.mustAdmin("GET", "/api/arena/models", nil, 200); v["models"] == nil {
		t.Errorf("models: %v", v)
	}
}
