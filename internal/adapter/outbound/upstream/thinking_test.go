package upstream

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

func thinkingTestScope() *ThinkingScope {
	return &ThinkingScope{
		Provider: "claude", Model: "claude-sonnet-4-20250514", ConnectionID: "conn", SessionKey: "sess",
		Owner: "owner", Prefix: "seed",
		Policy:  ThinkingPolicy{Enabled: true, Adapter: "chat", Scope: "connection"},
		Capture: true, Replay: true, AllowHistory: true, Restored: map[int]RestoredTurn{},
	}
}

func TestDigestAndSignatures(t *testing.T) {
	if digest("abc") != digest("abc") || digest("abc") == digest("abd") {
		t.Fatal("digest unstable")
	}
	if isSignature("  ", 10) || isSignature(defaultThinkingClaudeSignature) {
		t.Fatal("placeholder/blank accepted")
	}
	if !isSignature("sig", 10) || isSignature("toolong", 3) {
		t.Fatal("length check wrong")
	}
}

func TestPrepareSignedChatRoundTrip(t *testing.T) {
	resetThinkingStore()
	scope := thinkingTestScope()
	// The capture id is the history prefix advanced through the turn; prepare
	// the preceding user message first, as the real handler does.
	PrepareSignedTurns(map[string]any{"messages": []any{
		map[string]any{"role": "user", "content": "q"},
	}}, scope)
	stream := "data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_signature\":\"sig1\",\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\n"
	resp := CaptureSignedTurns(&port.UpstreamResponse{Status: 200, ContentType: "text/event-stream", Body: io.NopCloser(strings.NewReader(stream))}, scope)
	out, _ := io.ReadAll(resp.Body)
	if string(out) != stream {
		t.Fatalf("stream mutated: %q", out)
	}
	next := map[string]any{"messages": []any{
		map[string]any{"role": "user", "content": "q"},
		map[string]any{"role": "assistant", "content": "hi", "reasoning_content": "thinking"},
	}}
	PrepareSignedTurns(next, scope)
	msg := tsMap(tsSlice(next["messages"])[1])
	if msg["reasoning_signature"] != "sig1" {
		t.Fatalf("signature not restored: %#v", msg)
	}
}

func TestIsolateThinkingBlocks(t *testing.T) {
	scope := thinkingTestScope()
	body := map[string]any{"messages": []any{map[string]any{"role": "assistant", "content": []any{
		map[string]any{"type": "thinking", "thinking": "x", "signature": "unknown"},
		map[string]any{"type": "text", "text": "ok"},
	}}}}
	out := IsolateThinkingBlocks(body, scope)
	msg := tsMap(tsSlice(out["messages"])[0])
	parts := tsSlice(msg["content"])
	if len(parts) != 1 || tsString(tsMap(parts[0])["type"]) != "text" {
		t.Fatalf("thinking not isolated: %#v", parts)
	}
}

func TestClaudeThinkingRoundTripAndRecovery(t *testing.T) {
	resetThinkingStore()
	scope := thinkingTestScope()
	PrepareClaudeTurns(map[string]any{"messages": []any{
		map[string]any{"role": "user", "content": "q"},
	}}, scope)
	content := []any{
		map[string]any{"type": "text", "text": "x"},
		map[string]any{"type": "thinking", "thinking": "t", "signature": "sig"},
		map[string]any{"type": "tool_use", "id": "tool1", "name": "f", "input": map[string]any{}},
	}
	if !StoreClaudeThinking(scope, content, true) {
		t.Fatal("store failed")
	}
	body := map[string]any{"messages": []any{
		map[string]any{"role": "user", "content": "q"},
		map[string]any{"role": "assistant", "content": []any{
			map[string]any{"type": "text", "text": "x"},
			map[string]any{"type": "tool_use", "id": "tool1", "name": "f", "input": map[string]any{}},
		}},
	}}
	PrepareClaudeTurns(body, scope)
	parts := tsSlice(tsMap(tsSlice(body["messages"])[1])["content"])
	if len(parts) != 3 || tsString(tsMap(parts[1])["type"]) != "thinking" {
		t.Fatalf("thinking not restored: %#v", parts)
	}
	errBody := `{"error":{"message":"messages.1.content: invalid signature in thinking block"}}`
	resp := &port.UpstreamResponse{Status: 400, ContentType: "application/json", Body: io.NopCloser(bytes.NewBufferString(errBody))}
	recovered := BuildThinkingRecoveryBody(resp, body, scope)
	if recovered == nil {
		t.Fatal("recovery body nil")
	}
	recoveredParts := tsSlice(tsMap(tsSlice(recovered["messages"])[1])["content"])
	if len(recoveredParts) != 2 {
		t.Fatalf("thinking not removed: %#v", recoveredParts)
	}
	restored, _ := io.ReadAll(resp.Body)
	if string(restored) != errBody {
		t.Fatal("response body not preserved")
	}
}

func resetThinkingStore() {
	thinkingStore = &memThinkingStore{m: map[string]thinkingEntry{}}
}
