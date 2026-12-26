package mcpbridge

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSmartFilterCollapsesAndCaps(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("- generic\n")
	for i := 0; i < 60; i++ {
		sb.WriteString("  - link \"item\" [ref=e1]\n    - text: \"" + strings.Repeat("x", 20) + "\"\n")
	}
	out := SmartFilter(sb.String())
	if !strings.Contains(out, `45 similar "link" items omitted`) {
		t.Fatalf("not collapsed:\n%s", out)
	}
	if strings.Contains(out, "- generic") {
		t.Fatal("generic line kept")
	}
	big := strings.Repeat("abcdefghij\n", 6000)
	if got := SmartFilter(big); len(got) > maxTextChars+400 || !strings.Contains(got, "truncated") {
		t.Fatalf("not capped: %d", len(got))
	}
	if SmartFilter("short") != "short" {
		t.Fatal("short text changed")
	}
}

func TestFilterFrame(t *testing.T) {
	long := strings.Repeat("y", 60000)
	frame, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 3, "result": map[string]any{"content": []any{map[string]any{"type": "text", "text": long}}}})
	out := FilterFrame(string(frame))
	if len(out) >= len(frame) {
		t.Fatal("frame not filtered")
	}
	if FilterFrame("not json") != "not json" {
		t.Fatal("non-JSON changed")
	}
}
