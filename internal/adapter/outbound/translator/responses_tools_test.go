package translator

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// What Codex sends: a freeform tool, an MCP namespace and an earlier turn.
const codexBody = `{"tools":[{"type":"custom","name":"apply_patch","description":"Edit files","format":{"type":"grammar","syntax":"lark","definition":"start: x"}},
 {"type":"function","name":"shell","parameters":{"type":"object","properties":{}}},{"type":"web_search"},
 {"type":"namespace","name":"mcp__docs","description":"Docs","tools":[{"type":"function","name":"search","parameters":{"type":"object","properties":{}}}]}],
 "input":[{"type":"message","role":"user","content":"go"},{"type":"reasoning","summary":[{"type":"summary_text","text":"first look"}]},
 {"type":"custom_tool_call","call_id":"c1","name":"apply_patch","input":"*** Begin"},{"type":"custom_tool_call_output","call_id":"c1","output":"done"},
 {"type":"function_call","call_id":"c2","namespace":"mcp__docs","name":"search","arguments":"{}"},{"type":"function_call_output","call_id":"c2","output":"hit"}]}`

func codex(t *testing.T) map[string]any {
	var v map[string]any
	if err := json.Unmarshal([]byte(codexBody), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestCodexToolsReachOtherProviders(t *testing.T) {
	for _, to := range []shared.Format{shared.FormatOpenAI, shared.FormatClaude, shared.FormatGemini} {
		out, err := New().TranslateRequest(shared.FormatOpenAIResponses, to, "m", codex(t), true)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(out)
		for _, want := range []string{"apply_patch", "ns_search_", "Raw freeform input", "*** Begin", "hit"} {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s: no %q in %s", to, want, b)
			}
		}
		if to == shared.FormatOpenAI {
			msgs := asSlice(out["messages"])
			if len(asSlice(out["tools"])) != 3 || len(msgs) != 5 || asMap(msgs[1])["reasoning_content"] != "first look" {
				t.Errorf("%s", b)
			}
		}
	}
}

func TestCodexToolsComeBack(t *testing.T) {
	tr := New().ForRequest(shared.FormatOpenAIResponses, codex(t))
	alias := responsesTools(codex(t)).alias("mcp__docs", "search")
	answer := `{"id":"x","choices":[{"message":{"role":"assistant","reasoning_content":"hmm","tool_calls":[
	 {"id":"a","function":{"name":"apply_patch","arguments":"{\"input\":\"*** P\"}"}},{"id":"b","function":{"name":"` + alias + `","arguments":"{\"q\":1}"}}]},"finish_reason":"tool_calls"}],
	 "usage":{"prompt_tokens":10,"completion_tokens":5,"completion_tokens_details":{"reasoning_tokens":3}}}`
	out, _, err := tr.TranslateResponse(shared.FormatOpenAI, shared.FormatOpenAIResponses, "m", []byte(answer))
	if err != nil {
		t.Fatal(err)
	}
	has := func(what, text string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(text, w) {
				t.Errorf("%s: no %s in\n%s", what, w, text)
			}
		}
		if strings.Contains(text, "ns_search_") {
			t.Errorf("%s: the alias leaks:\n%s", what, text)
		}
	}
	calls := []string{`"input":"*** P"`, `"type":"custom_tool_call"`, `"namespace":"mcp__docs"`, `"name":"search"`, `"type":"reasoning"`, `"reasoning_tokens":3`}
	has("answer", string(out), calls...)

	s := tr.NewStreamTranslator(shared.FormatOpenAI, shared.FormatOpenAIResponses, "m")
	var text strings.Builder
	for _, d := range []string{`{"choices":[{"delta":{"reasoning_content":"hmm"}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"apply_patch","arguments":"{\"input\":"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"*** P\"}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"b","function":{"name":"` + alias + `","arguments":"{}"}}]}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"completion_tokens_details":{"reasoning_tokens":3}}}`, "[DONE]"} {
		b, err := s.Event(port.SSEEvent{Data: d})
		if err != nil {
			t.Fatal(err)
		}
		text.Write(b)
	}
	text.Write(s.Finish())
	has("stream", text.String(), append(calls, `"delta":"*** P"`, "response.custom_tool_call_input.done", "response.reasoning_summary_text.delta", "response.completed")...)
	if strings.Contains(text.String(), `{\"input\":`) {
		t.Errorf("the wrapper leaks:\n%s", text.String())
	}
}
