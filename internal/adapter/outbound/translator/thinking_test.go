package translator

import (
	"strings"
	"testing"
)

func TestApplyClaudeThinking(t *testing.T) {
	out := map[string]any{"max_tokens": 1000, "temperature": 0.5}
	applyClaudeThinking("claude-sonnet-4-5", out, "high")
	th := asMap(out["thinking"])
	if th["type"] != "enabled" || asInt(th["budget_tokens"]) < 1024 {
		t.Fatalf("budget model: %v", out)
	}
	if int(asInt(out["max_tokens"])) <= int(asInt(th["budget_tokens"])) {
		t.Fatal("max_tokens must exceed the budget")
	}
	if _, ok := out["temperature"]; ok {
		t.Fatal("temperature is removed while thinking")
	}

	out = map[string]any{}
	applyClaudeThinking("claude-opus-5-6", out, "xhigh")
	if asMap(out["thinking"])["type"] != "adaptive" || asMap(out["output_config"])["effort"] != "max" {
		t.Fatalf("adaptive model: %v", out)
	}
	if !claudeThinkingOn(out) {
		t.Fatal("adaptive counts as on")
	}

	out = map[string]any{}
	applyClaudeThinking("claude-opus-5-6", out, "none")
	if asMap(out["thinking"])["type"] != "disabled" || claudeThinkingOn(out) {
		t.Fatalf("none disables: %v", out)
	}
}

func TestClaudeThinkingRoundTrip(t *testing.T) {
	body := map[string]any{"thinking": map[string]any{"type": "enabled", "budget_tokens": 32000}}
	if e := claudeThinkingToEffort(body); e == "" {
		t.Fatal("budget maps to an effort level")
	}
}

func TestApplyGeminiThinking(t *testing.T) {
	gc := map[string]any{}
	applyGeminiThinking("gemini-3-pro", gc, "none")
	if asMap(gc["thinkingConfig"])["thinkingLevel"] != "minimal" {
		t.Fatalf("gemini 3 cannot disable thinking: %v", gc)
	}
	gc = map[string]any{}
	applyGeminiThinking("gemini-2.5-flash", gc, "none")
	if v, ok := asMap(gc["thinkingConfig"])["thinkingBudget"]; !ok || asInt(v) != 0 {
		t.Fatalf("gemini 2.5 none = budget 0: %v", gc)
	}
	gc = map[string]any{}
	applyGeminiThinking("gemini-2.5-pro", gc, "xhigh")
	if b := asInt(asMap(gc["thinkingConfig"])["thinkingBudget"]); b <= 0 || b > 32768 {
		t.Fatalf("budget capped at 32768, got %d", b)
	}
	if e := geminiThinkingToEffort(map[string]any{"thinkingConfig": map[string]any{"thinkingBudget": 0}}); e != "none" {
		t.Fatalf("budget 0 = none, got %q", e)
	}
}

func TestClaudeSignatureReplay(t *testing.T) {
	var c claudeThinkingCollector
	c.streamStart(map[string]any{"type": "thinking"})
	c.streamDelta(map[string]any{"type": "thinking_delta", "thinking": "plan"})
	c.streamDelta(map[string]any{"type": "signature_delta", "signature": "sig123"})
	c.streamStop()
	c.streamStart(map[string]any{"type": "tool_use", "id": "toolu_replay_1"})
	c.save()

	msgs := []map[string]any{{"role": "assistant", "content": []any{
		map[string]any{"type": "tool_use", "id": "toolu_replay_1", "name": "f", "input": map[string]any{}},
	}}}
	restoreClaudeThinking(msgs)
	blocks := msgs[0]["content"].([]any)
	if len(blocks) != 2 || asMap(blocks[0])["signature"] != "sig123" || asMap(blocks[0])["thinking"] != "plan" {
		t.Fatalf("signed thinking replayed before the tool call: %v", blocks)
	}
}

func TestGeminiCallSignature(t *testing.T) {
	id := newCallID()
	if !strings.HasPrefix(id, "call_") || id == newCallID() {
		t.Fatalf("call ids are random: %q", id)
	}
	rememberGeminiCall(id, map[string]any{"thoughtSignature": "gsig"})
	if s := geminiCallSignature(id, "gemini-3-pro", true); s != "gsig" {
		t.Fatalf("remembered signature, got %q", s)
	}
	if s := geminiCallSignature("call_unknown", "gemini-3-pro", true); s == "" {
		t.Fatal("first unknown gemini-3 call gets the fallback signature")
	}
	if s := geminiCallSignature("call_unknown", "gemini-2.5-pro", true); s != "" {
		t.Fatalf("gemini 2.5 needs none, got %q", s)
	}
}
