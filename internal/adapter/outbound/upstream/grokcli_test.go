package upstream

import (
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

func TestGrokCLITransform(t *testing.T) {
	p := catalog.Provider{ID: "grok-cli", Models: []catalog.Model{{ID: "grok-4.5-low", Upstream: "grok-4.5"}}}
	body := map[string]any{
		"model": "grok-4.5-low", "input": []any{
			map[string]any{"type": "message", "role": "user", "content": "hi"},
			map[string]any{"type": "function_call_output", "call_id": "orphan", "output": "x"},
			map[string]any{"type": "item_reference", "id": "rs_1"},
		},
		"tools":      []any{map[string]any{"type": "function", "function": map[string]any{"name": "f", "parameters": map[string]any{"type": "object"}}}, map[string]any{"type": "web_search"}},
		"max_tokens": 10, "previous_response_id": "resp_1",
	}
	sid, turn := TransformGrokCLIRequest(p, "grok-4.5-low", body, port.UpstreamCall{ConnectionID: "c-grok-test"})
	if sid == "" || turn != 1 {
		t.Fatalf("sid=%q turn=%d", sid, turn)
	}
	if body["model"] != "grok-4.5" || body["store"] != false || body["stream"] != true {
		t.Fatalf("bad body: %v", body)
	}
	if r := body["reasoning"].(map[string]any); r["effort"] != "low" || r["summary"] != "concise" {
		t.Fatalf("bad reasoning: %v", r)
	}
	if len(body["input"].([]any)) != 1 {
		t.Fatalf("orphan output / item_reference kept: %v", body["input"])
	}
	tools := body["tools"].([]any)
	if len(tools) != 2 || tools[0].(map[string]any)["name"] != "f" {
		t.Fatalf("bad tools: %v", tools)
	}
	for _, k := range []string{"max_tokens", "previous_response_id"} {
		if _, ok := body[k]; ok {
			t.Fatalf("%s kept", k)
		}
	}
	// Same session: turn never goes backwards and advances per request.
	_, turn2 := TransformGrokCLIRequest(p, "grok-4.5-low", map[string]any{"input": []any{map[string]any{"role": "user", "content": "x"}}},
		port.UpstreamCall{ConnectionID: "c-grok-test"})
	if turn2 != 2 {
		t.Fatalf("turn2=%d", turn2)
	}
}

func TestToNumericSessionID(t *testing.T) {
	if ToNumericSessionID("-123") != "-123" {
		t.Fatal("numeric id changed")
	}
	if v := ToNumericSessionID("abc"); len(v) < 2 || v[0] != '-' {
		t.Fatalf("bad numeric id %q", v)
	}
	if DeriveSessionID("conn-x") != DeriveSessionID("conn-x") {
		t.Fatal("derived id not stable")
	}
}
