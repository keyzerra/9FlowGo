package gateway

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

type fixedCaps map[string]any

func (c fixedCaps) Caps(string, string) map[string]any { return c }

func parsed(t *testing.T, s string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestDropUnsupportedMediaLeavesClientBody(t *testing.T) {
	body := parsed(t, `{"messages":[{"role":"user","content":[{"type":"image_url"}]},{"role":"user","content":[{"type":"text","text":"a"},{"type":"image_url"}]}]}`)
	before, _ := json.Marshal(body)
	out := dropUnsupportedMedia(shared.FormatOpenAI, body, map[string]any{"vision": false})
	if after, _ := json.Marshal(body); string(after) != string(before) {
		t.Fatalf("client body changed: %s", after)
	}
	want := parsed(t, `{"messages":[{"role":"user","content":[{"type":"text","text":"[Previous image omitted from context.]"}]},
		{"role":"user","content":[{"type":"text","text":"a"},{"type":"text","text":"[image omitted: model has no vision support]"}]}]}`)
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("got %v", out)
	}
	if got := dropUnsupportedMedia(shared.FormatOpenAI, body, map[string]any{"vision": true}); !reflect.DeepEqual(got, body) {
		t.Fatalf("a vision model keeps images: %v", got)
	}
}

func TestSetMaxTokens(t *testing.T) {
	caps := map[string]any{"maxOutput": float64(100000)}
	for _, c := range []struct {
		name         string
		client, body string
		want         int64
	}{
		{"none asked", `{}`, `{}`, 64000},
		{"asked", `{"max_tokens":50}`, `{}`, 50},
		{"tools need room", `{"max_tokens":50}`, `{"tools":[{}]}`, 32000},
		{"above the model", `{"max_tokens":999999}`, `{}`, 100000},
		{"thinking leaves an answer", `{"max_tokens":50}`, `{"thinking":{"type":"enabled","budget_tokens":8000}}`, 9024},
	} {
		body := parsed(t, c.body)
		setMaxTokens(shared.FormatOpenAI, shared.FormatClaude, parsed(t, c.client), body, caps)
		if number(body["max_tokens"]) != c.want {
			t.Errorf("%s: %v, want %d", c.name, body["max_tokens"], c.want)
		}
	}
}

func TestSetMaxTokensLeavesAMissingLimitOut(t *testing.T) {
	for _, dst := range []shared.Format{shared.FormatOpenAI, shared.FormatOpenAIResponses} {
		body := map[string]any{}
		setMaxTokens(shared.FormatClaude, dst, map[string]any{"tools": []any{map[string]any{}}}, body, nil)
		if len(body) != 0 {
			t.Errorf("%s: %v", dst, body)
		}
	}
}

func TestShapeThinkingAndCache(t *testing.T) {
	s := &ChatService{}
	reason := func(format string) map[string]any {
		return map[string]any{"reasoning": true, "thinkingFormat": format, "maxOutput": float64(64000)}
	}
	p := catalog.Provider{ID: "n", Custom: true}
	shape := func(dst shared.Format, level, client string, caps map[string]any) map[string]any {
		c := parsed(t, client)
		return s.shapeForModel(p, shared.FormatOpenAI, dst, "m", level, c, parsed(t, client), caps)
	}
	if b := shape(shared.FormatOpenAI, "", `{"reasoning_effort":"high"}`, map[string]any{"reasoning": false}); b["reasoning_effort"] != nil {
		t.Errorf("a model that cannot reason gets no effort: %v", b)
	}
	if b := shape(shared.FormatOpenAI, "none", `{"reasoning_effort":"high"}`, reason("qwen")); b["enable_thinking"] != false || b["reasoning_effort"] != nil {
		t.Errorf("suffix wins, in Qwen's own field: %v", b)
	}
	if b := shape(shared.FormatOpenAI, "", `{"reasoning_effort":"max"}`, reason("deepseek")); b["reasoning_effort"] != "max" || asMap(b["thinking"])["type"] != "enabled" {
		t.Errorf("deepseek: %v", b)
	}
	b := shape(shared.FormatClaude, "low", `{"system":[{"type":"text","text":"s"}],"tools":[{"name":"a"},{"name":"b"}],"messages":[
		{"role":"assistant","content":[{"type":"text","text":"x"}]},{"role":"user","content":[{"type":"text","text":"y"}]}]}`, reason("claude-adaptive"))
	raw, _ := json.Marshal(b)
	tools := b["tools"].([]any)
	msgs := b["messages"].([]any)
	if asMap(b["output_config"])["effort"] != "low" || asMap(tools[0])["cache_control"] != nil || asMap(tools[1])["cache_control"] == nil ||
		asMap(b["system"].([]any)[0])["cache_control"] == nil || asMap(asMap(msgs[0])["content"].([]any)[0])["cache_control"] == nil {
		t.Errorf("claude body: %s", raw)
	}
}

func TestInferProvider(t *testing.T) {
	r := &Resolver{}
	for in, want := range map[string]string{"gpt-5.6-terra": "codex/gpt-5.6-terra", "gpt-4o": "openai/gpt-4o", "claude-opus-5": "anthropic/claude-opus-5",
		"gemini-3-pro": "gemini/gemini-3-pro", "us.anthropic.claude-x": "bedrock/us.anthropic.claude-x", "whatever": "openai/whatever"} {
		if got := r.inferProvider(context.Background(), in); got != want {
			t.Errorf("%s → %s, want %s", in, got, want)
		}
	}
}
