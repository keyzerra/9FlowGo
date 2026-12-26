package gateway

import (
	"strings"
	"testing"
)

func TestStripHistoryKeepsToolPairs(t *testing.T) {
	big := strings.Repeat("x", 5000)
	msg := func(role, text string) any { return map[string]any{"role": role, "content": text} }
	call := map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": "t1", "function": map[string]any{"name": "f", "arguments": "{}"}}}}
	result := map[string]any{"role": "tool", "tool_call_id": "t1", "content": "ok"}
	body := map[string]any{"messages": []any{msg("system", "S"), msg("user", "first"), msg("assistant", "a"), msg("user", big), msg("assistant", big), msg("user", "go"), call, result}}

	if out := stripHistory(body, 1_000_000); len(out["messages"].([]any)) != 8 {
		t.Fatal("a conversation that fits must not change")
	}
	got := stripHistory(body, 1000)["messages"].([]any)
	var roles []string
	for _, m := range got {
		roles = append(roles, asMap(m)["role"].(string))
	}
	if s := strings.Join(roles, " "); s != "system user assistant assistant tool" {
		t.Fatalf("kept %s", s)
	}
	if asString(asMap(got[1])["content"]) != "first" || len(body["messages"].([]any)) != 8 {
		t.Fatal("opening message lost or client body changed")
	}
}
