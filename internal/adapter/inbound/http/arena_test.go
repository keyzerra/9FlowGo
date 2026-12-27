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

func TestArenaBenchmarks(t *testing.T) {
	h := newHarness(t)
	const path = "/api/arena/benchmarks"
	if r, _ := h.do("GET", path, "", nil); r.StatusCode != 401 {
		t.Errorf("without a session: %d", r.StatusCode)
	}
	if v := h.mustAdmin("GET", path, nil, 200); len(v["benchmarks"].([]any)) != 0 {
		t.Errorf("at first: %v", v)
	}
	run := func(model string, passed bool) map[string]any {
		return map[string]any{"model": model, "suite": "1", "tasks": []any{
			map[string]any{"id": "m1", "passed": passed, "ms": 900, "ttftMs": 300, "tokens": 12},
			map[string]any{"id": "m2", "passed": true, "ms": 700, "ttftMs": 200, "tokens": 9},
		}}
	}
	h.mustAdmin("POST", path, run("cc/claude-opus-5-6", false), 200)
	h.mustAdmin("POST", path, run("deepseek/deepseek-v4", true), 200)
	// The same model under its other name: the new run replaces the old one.
	v := h.mustAdmin("POST", path, run("claude/claude-opus-5-6", true), 200)
	list := v["benchmarks"].([]any)
	if len(list) != 2 {
		t.Fatalf("benchmarks: %v", list)
	}
	for _, x := range list {
		b := x.(map[string]any)
		task := b["tasks"].([]any)[0].(map[string]any)
		if task["passed"] != true || task["ms"] != 900.0 || task["ttftMs"] != 300.0 || task["tokens"] != 12.0 || b["at"] == "" {
			t.Errorf("stored: %v", b)
		}
	}
	twice := run("a/b", true)
	twice["tasks"] = append(twice["tasks"].([]any), map[string]any{"id": "m1"})
	negative := run("a/b", true)
	negative["tasks"].([]any)[0].(map[string]any)["ms"] = -1
	for _, bad := range []map[string]any{run("", true), twice, negative,
		{"model": "a/b", "suite": "1"}, {"model": "a/b", "tasks": run("a/b", true)["tasks"]}} {
		h.mustAdmin("POST", path, bad, 400)
	}
	if v := h.mustAdmin("DELETE", path, nil, 200); len(v["benchmarks"].([]any)) != 0 {
		t.Errorf("after clearing: %v", v)
	}
}
