package translator

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func decodeJSON(t *testing.T, s string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestOpenAIToClaudeRequest(t *testing.T) {
	body := decodeJSON(t, `{
	  "model":"x","messages":[
	    {"role":"system","content":"be brief"},
	    {"role":"user","content":[{"type":"text","text":"look"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AAA"}}]},
	    {"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"get","arguments":"{\"q\":1}"}}]},
	    {"role":"tool","tool_call_id":"call_1","content":"result"},
	    {"role":"user","content":"thanks"}
	  ],
	  "tools":[{"type":"function","function":{"name":"get","parameters":{"type":"object"}}}],
	  "tool_choice":"required","stop":"END"}`)
	out, err := New().TranslateRequest(shared.FormatOpenAI, shared.FormatClaude, "claude-x", body, false)
	if err != nil {
		t.Fatal(err)
	}
	sys := out["system"].([]any)
	if len(sys) != 2 || sys[0].(map[string]any)["text"] != claudeCodeIdentity || sys[1].(map[string]any)["text"] != "be brief" || out["max_tokens"] != int64(DefaultMaxTokens) {
		t.Fatalf("system/max_tokens: %v %v", out["system"], out["max_tokens"])
	}
	msgs := out["messages"].([]map[string]any)
	// user, assistant(tool_use), user(tool_result + "thanks" merged)
	if len(msgs) != 3 {
		b, _ := json.MarshalIndent(msgs, "", " ")
		t.Fatalf("want 3 messages, got %d: %s", len(msgs), b)
	}
	img := msgs[0]["content"].([]any)[1].(map[string]any)
	if img["source"].(map[string]any)["media_type"] != "image/png" {
		t.Fatalf("image: %v", img)
	}
	tu := msgs[1]["content"].([]any)[0].(map[string]any)
	if tu["type"] != "tool_use" || tu["input"].(map[string]any)["q"] != float64(1) {
		t.Fatalf("tool_use: %v", tu)
	}
	last := msgs[2]["content"].([]any)
	if last[0].(map[string]any)["type"] != "tool_result" || last[1].(map[string]any)["text"] != "thanks" {
		t.Fatalf("tool_result merge: %v", last)
	}
	if out["tool_choice"].(map[string]any)["type"] != "any" {
		t.Fatalf("tool_choice: %v", out["tool_choice"])
	}
	if out["stop_sequences"].([]any)[0] != "END" {
		t.Fatalf("stop: %v", out["stop_sequences"])
	}
}

func TestClaudeToOpenAIRequest(t *testing.T) {
	body := decodeJSON(t, `{
	  "model":"x","max_tokens":100,"system":[{"type":"text","text":"sys"}],
	  "messages":[
	    {"role":"user","content":"hi"},
	    {"role":"assistant","content":[{"type":"thinking","thinking":"hmm"},{"type":"text","text":"calling"},{"type":"tool_use","id":"tu1","name":"f","input":{"a":1}}]},
	    {"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":[{"type":"text","text":"ok"}]}]}
	  ],
	  "tools":[{"name":"f","input_schema":{"type":"object"}},{"type":"web_search_20250305","name":"web_search"}],
	  "tool_choice":{"type":"tool","name":"f"}}`)
	out, err := New().TranslateRequest(shared.FormatClaude, shared.FormatOpenAI, "gpt", body, true)
	if err != nil {
		t.Fatal(err)
	}
	msgs := out["messages"].([]any)
	if len(msgs) != 4 {
		b, _ := json.MarshalIndent(msgs, "", " ")
		t.Fatalf("want 4 messages, got %d: %s", len(msgs), b)
	}
	if msgs[0].(map[string]any)["content"] != "sys" {
		t.Fatal("system")
	}
	asst := msgs[2].(map[string]any)
	if asst["content"] != "calling" || len(asst["tool_calls"].([]any)) != 1 {
		t.Fatalf("assistant: %v", asst)
	}
	tool := msgs[3].(map[string]any)
	if tool["role"] != "tool" || tool["tool_call_id"] != "tu1" || tool["content"] != "ok" {
		t.Fatalf("tool: %v", tool)
	}
	if len(out["tools"].([]any)) != 1 {
		t.Fatal("server tools must be dropped")
	}
	if out["tool_choice"].(map[string]any)["function"].(map[string]any)["name"] != "f" {
		t.Fatal("tool_choice")
	}
}

func TestClaudeToOpenAIResponse(t *testing.T) {
	in := `{"id":"msg_1","content":[{"type":"text","text":"hello"},{"type":"tool_use","id":"t","name":"f","input":{"x":2}}],
	        "stop_reason":"tool_use","usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":4}}`
	out, u, err := New().TranslateResponse(shared.FormatClaude, shared.FormatOpenAI, "m", []byte(in))
	if err != nil {
		t.Fatal(err)
	}
	v := decodeJSON(t, string(out))
	ch := v["choices"].([]any)[0].(map[string]any)
	if ch["finish_reason"] != "tool_calls" || ch["message"].(map[string]any)["content"] != "hello" {
		t.Fatalf("choice: %v", ch)
	}
	if v["usage"].(map[string]any)["prompt_tokens"] != float64(14) {
		t.Fatalf("usage: %v", v["usage"])
	}
	if u.Prompt != 10 || u.Completion != 5 || u.CacheRead != 4 {
		t.Fatalf("token usage: %+v", u)
	}
}

func runStream(t *testing.T, st port.StreamTranslator, events []port.SSEEvent) string {
	t.Helper()
	var b strings.Builder
	for _, ev := range events {
		out, err := st.Event(ev)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(out)
	}
	b.Write(st.Finish())
	return b.String()
}

func TestStreamClaudeToOpenAI(t *testing.T) {
	st := New().NewStreamTranslator(shared.FormatClaude, shared.FormatOpenAI, "m")
	out := runStream(t, st, []port.SSEEvent{
		{Event: "message_start", Data: `{"type":"message_start","message":{"id":"msg_9","usage":{"input_tokens":7}}}`},
		{Event: "content_block_start", Data: `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
		{Event: "content_block_delta", Data: `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hel"}}`},
		{Event: "content_block_delta", Data: `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"lo"}}`},
		{Event: "content_block_start", Data: `{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tu","name":"f"}}`},
		{Event: "content_block_delta", Data: `{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"a\":1}"}}`},
		{Event: "message_delta", Data: `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":3}}`},
		{Event: "message_stop", Data: `{"type":"message_stop"}`},
	})
	for _, want := range []string{`"content":"Hel"`, `"content":"lo"`, `"name":"f"`, `"arguments":"{\"a\":1}"`,
		`"finish_reason":"tool_calls"`, `"prompt_tokens":7`, "data: [DONE]"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
	if u := st.Usage(); u.Prompt != 7 || u.Completion != 3 {
		t.Fatalf("usage %+v", u)
	}
	if strings.Count(out, "[DONE]") != 1 {
		t.Fatal("exactly one [DONE]")
	}
}

func TestStreamOpenAIToClaude(t *testing.T) {
	st := New().NewStreamTranslator(shared.FormatOpenAI, shared.FormatClaude, "m")
	out := runStream(t, st, []port.SSEEvent{
		{Data: `{"choices":[{"index":0,"delta":{"role":"assistant","content":"Hi"}}]}`},
		{Data: `{"choices":[{"index":0,"delta":{"content":" there"}}]}`},
		{Data: `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"f","arguments":"{\"a\""}}]}}]}`},
		{Data: `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":":1}"}}]}}]}`},
		{Data: `{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`},
		{Data: `{"choices":[],"usage":{"prompt_tokens":11,"completion_tokens":4}}`},
		{Data: `[DONE]`},
	})
	order := []string{"event: message_start", `"text":"Hi","type":"text_delta"`, "content_block_stop",
		`"type":"tool_use"`, `"partial_json":":1}"`, `"stop_reason":"tool_use"`, `"input_tokens":11`, "event: message_stop"}
	pos := 0
	for _, want := range order {
		i := strings.Index(out[pos:], want)
		if i < 0 {
			t.Fatalf("missing %q after pos %d in:\n%s", want, pos, out)
		}
		pos += i
	}
	if strings.Count(out, "event: message_stop") != 1 {
		t.Fatal("exactly one message_stop (Finish after [DONE] must not duplicate)")
	}
}

func TestPassthroughKeepsBytesAndReadsUsage(t *testing.T) {
	st := New().NewStreamTranslator(shared.FormatOpenAI, shared.FormatOpenAI, "m")
	out := runStream(t, st, []port.SSEEvent{
		{Data: `{"choices":[{"delta":{"content":"x"}}]}`},
		{Data: `{"choices":[],"usage":{"prompt_tokens":2,"completion_tokens":1}}`},
		{Data: `[DONE]`},
	})
	if !strings.HasSuffix(out, "data: [DONE]\n\n") || st.Usage().Prompt != 2 {
		t.Fatalf("out=%q usage=%+v", out, st.Usage())
	}
}
