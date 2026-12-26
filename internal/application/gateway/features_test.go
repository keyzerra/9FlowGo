package gateway

import (
	"io"
	"strings"
	"testing"
	"time"
)

func TestStripContextMarker(t *testing.T) {
	for in, want := range map[string]string{
		"claude-opus-5-6[1m]": "claude-opus-5-6",
		"cc/sonnet[1M]":       "cc/sonnet",
		"gpt-5":               "gpt-5",
		"x[1m]y":              "x[1m]y",
	} {
		if got := stripContextMarker(in); got != want {
			t.Errorf("stripContextMarker(%q) = %q, want %q", in, got, want)
		}
	}
}

func peek(t *testing.T, sse string) (peekOutcome, string, string) {
	t.Helper()
	out, fr, rc := peekStream(io.NopCloser(strings.NewReader(sse)), time.Second)
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return out, fr, string(b)
}

func TestPeekStreamEmptyAndContent(t *testing.T) {
	empty := "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
	if out, _, replay := peek(t, empty); out != peekEmpty || replay != empty {
		t.Fatalf("empty stream: outcome %v, replay %q", out, replay)
	}
	full := "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: [DONE]\n\n"
	if out, _, replay := peek(t, full); out != peekContent || replay != full {
		t.Fatalf("content stream: outcome %v, replay %q", out, replay)
	}
	tool := "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"name\":\"f\"}}]}}]}\n\n"
	if out, _, _ := peek(t, tool); out != peekContent {
		t.Fatal("tool call counts as content")
	}
	claude := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"x\"}}\n\n"
	if out, _, _ := peek(t, claude); out != peekContent {
		t.Fatal("claude text delta counts as content")
	}
	filtered := "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"content_filter\"}]}\n\n"
	if _, fr, _ := peek(t, filtered); !isNoRetryFinish(fr) {
		t.Fatalf("content_filter must not be retried (finish %q)", fr)
	}
}

func TestInjectReasoningContent(t *testing.T) {
	msgs := func() []any {
		return []any{
			map[string]any{"role": "user", "content": "q"},
			map[string]any{"role": "assistant", "content": "a"},
			map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": "1"}}},
		}
	}
	body := map[string]any{"messages": msgs()}
	injectReasoningContent("deepseek", "deepseek-chat", body)
	got := body["messages"].([]any)
	if _, ok := got[1].(map[string]any)["reasoning_content"]; !ok {
		t.Fatal("deepseek: every assistant turn gets reasoning_content")
	}
	body = map[string]any{"messages": msgs()}
	injectReasoningContent("openrouter", "kimi-k3", body)
	got = body["messages"].([]any)
	if _, ok := got[1].(map[string]any)["reasoning_content"]; ok {
		t.Fatal("kimi: plain assistant turns are left alone")
	}
	if _, ok := got[2].(map[string]any)["reasoning_content"]; !ok {
		t.Fatal("kimi: tool-call turns get reasoning_content")
	}
	body = map[string]any{"messages": msgs()}
	injectReasoningContent("openai", "gpt-5", body)
	if _, ok := body["messages"].([]any)[1].(map[string]any)["reasoning_content"]; ok {
		t.Fatal("other models are not touched")
	}
}

func TestDedupeTools(t *testing.T) {
	fn := func(name string) any {
		return map[string]any{"type": "function", "function": map[string]any{"name": name}}
	}
	body := map[string]any{"tools": []any{fn("WebSearch"), fn("mcp__exa__web_search_exa"), fn("Read")}}
	removed := dedupeTools(body, "claude", "claude-sonnet-5-6")
	if len(removed) != 1 || removed[0] != "WebSearch" || len(body["tools"].([]any)) != 2 {
		t.Fatalf("claude MCP rule: removed %v, tools %v", removed, body["tools"])
	}
	body = map[string]any{"tools": []any{fn("WebSearch"), fn("mcp__exa__web_search_exa")}}
	if r := dedupeTools(body, "codex", "gpt-5"); len(r) != 0 {
		t.Fatalf("MCP rules only apply to Claude clients, removed %v", r)
	}
	body = map[string]any{"tools": []any{fn("Read"), fn("Read"), fn("Write")}}
	dedupeTools(body, "", "deepseek-v4-pro")
	if n := len(body["tools"].([]any)); n != 2 {
		t.Fatalf("deepseek: duplicate names removed, got %d tools", n)
	}
}

func TestDetectClientTool(t *testing.T) {
	cases := []struct {
		h    ClientHeaders
		want string
	}{
		{ClientHeaders{UserAgent: "claude-cli/2.1.0 (external, cli)"}, "claude"},
		{ClientHeaders{Originator: "codex_cli_rs"}, "codex"},
		{ClientHeaders{UserAgent: "curl/8"}, ""},
	}
	for _, c := range cases {
		if got := DetectClientTool(c.h, nil); got != c.want {
			t.Errorf("DetectClientTool(%+v) = %q, want %q", c.h, got, c.want)
		}
	}
}

func TestRequiredCapabilities(t *testing.T) {
	body := map[string]any{"messages": []any{
		map[string]any{"role": "user", "content": []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,AA"}}}},
		map[string]any{"role": "assistant", "content": "ok"},
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "summarise"},
			map[string]any{"type": "file", "file": map[string]any{"file_data": "data:application/pdf;base64,AA"}},
		}},
	}}
	req := requiredCapabilities(body)
	if !req["pdf"] || req["vision"] {
		t.Fatalf("only the trailing user turn counts: %v", req)
	}
	if !hasHard(req) {
		t.Fatal("pdf is a hard requirement")
	}
	if hasHard(requiredCapabilities(map[string]any{"messages": []any{map[string]any{"role": "user", "content": "hi"}}})) {
		t.Fatal("text needs nothing")
	}
}

func TestLooksLikeVisionModel(t *testing.T) {
	for id, want := range map[string]bool{
		"qwen2.5-vl-72b": true, "llava-13b": true, "glm-4.5v": true,
		"gpt-image-1": false, "flux-pro": false, "llama-3-70b": false,
	} {
		if got := looksLikeVisionModel(id); got != want {
			t.Errorf("looksLikeVisionModel(%q) = %v, want %v", id, got, want)
		}
	}
}
