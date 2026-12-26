package upstream

import (
	"testing"
	"time"
)

func TestCopilotTransform(t *testing.T) {
	b := map[string]any{"max_tokens": float64(10), "reasoning_effort": "none", "temperature": 0.5}
	copilotTransform("gpt-5.4", b)
	if _, ok := b["max_tokens"]; ok || b["max_completion_tokens"] != float64(10) {
		t.Fatalf("max_tokens not renamed: %v", b)
	}
	if _, ok := b["reasoning_effort"]; ok {
		t.Fatal("reasoning_effort none kept")
	}
	if _, ok := b["temperature"]; ok {
		t.Fatal("gpt-5.4 temperature kept")
	}
	c := map[string]any{"thinking": map[string]any{}, "reasoning_effort": "high"}
	StripUnsupportedParams("github", "claude-sonnet-4.6", c)
	if _, ok := c["thinking"]; !ok {
		t.Fatal("sonnet 4.6 thinking dropped")
	}
	StripUnsupportedParams("github", "claude-opus-5", c)
	if _, ok := c["thinking"]; ok {
		t.Fatal("opus 5 thinking kept")
	}
}

func TestSanitizeCopilotMessages(t *testing.T) {
	b := map[string]any{"messages": []any{
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "hi"},
			map[string]any{"type": "tool_result", "content": "out"},
			map[string]any{"type": "text", "text": ""},
		}},
		map[string]any{"role": "assistant", "content": nil},
	}}
	sanitizeCopilotMessages(b)
	parts := b["messages"].([]any)[0].(map[string]any)["content"].([]any)
	if len(parts) != 2 || parts[1].(map[string]any)["text"] != "out" {
		t.Fatalf("bad sanitize: %v", parts)
	}
}

func TestCopilotNeedsRefresh(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	if !copilotNeedsRefresh(copilotToken{}, now) {
		t.Fatal("empty token must refresh")
	}
	tok := copilotToken{token: "x", expiresAt: parseCopilotExpiry(float64(now.Unix() + 60))}
	if !copilotNeedsRefresh(tok, now) {
		t.Fatal("token expiring in 1 minute must refresh")
	}
	tok.expiresAt = parseCopilotExpiry(float64(now.Unix() + 3600))
	if copilotNeedsRefresh(tok, now) {
		t.Fatal("fresh token refreshed")
	}
}
