package translator

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func translated(t *testing.T, from, to shared.Format, body string) string {
	t.Helper()
	var in map[string]any
	if err := json.Unmarshal([]byte(body), &in); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(in)
	out, err := Translator{}.TranslateRequest(from, to, "m", in, true)
	if err != nil {
		t.Fatal(err)
	}
	if after, _ := json.Marshal(in["messages"]); !strings.Contains(string(before), string(after)) {
		t.Errorf("the client's messages were changed: %s", after)
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func TestUnansweredToolCalls(t *testing.T) {
	openai := `{"messages":[{"role":"user","content":"a"},{"role":"assistant","content":null,"tool_calls":[{"id":"call.9|x","function":{"name":"f","arguments":{"a":1}}}]},{"role":"user","content":"b"}]}`
	claude := `{"messages":[{"role":"user","content":"a"},{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"f","input":{}}]},{"role":"user","content":"b"}]}`
	for _, c := range []struct {
		from, to shared.Format
		body     string
		want     []string
	}{
		{shared.FormatOpenAI, shared.FormatOpenAI, openai, []string{`{"content":"","role":"tool","tool_call_id":"call9x"}`, `"arguments":"{\"a\":1}"`, `"type":"function"`}},
		{shared.FormatClaude, shared.FormatClaude, claude, []string{`"content":[{"content":"[No response received]","tool_use_id":"t1","type":"tool_result"},{"text":"b","type":"text"}]`}},
		{shared.FormatClaude, shared.FormatOpenAI, claude, []string{`"content":"[No response received]"`, `"tool_call_id":"t1"`}},
	} {
		got := translated(t, c.from, c.to, c.body)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s→%s: missing %s in %s", c.from, c.to, w, got)
			}
		}
	}
	// Answered calls stay as they are.
	ok := `{"messages":[{"role":"user","content":"a"},{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c1","content":"r"}]}`
	if got := translated(t, shared.FormatOpenAI, shared.FormatOpenAI, ok); strings.Count(got, `"role":"tool"`) != 1 {
		t.Errorf("answered call got a second answer: %s", got)
	}
}

func TestGeminiToolHistory(t *testing.T) {
	got := translated(t, shared.FormatOpenAI, shared.FormatGemini, `{"messages":[{"role":"user","content":"a"},
		{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"mcp/f 1","arguments":"{}"}},{"id":"c2","type":"function","function":{"name":"g","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"c1","content":"one"},{"role":"user","content":"b"},
		{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"g","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"c1","content":"{\"x\":2}"},{"role":"assistant","content":"bye"}],
		"tools":[{"type":"function","function":{"name":"mcp/f 1","parameters":{"type":"object"}}}]}`)
	for _, w := range []string{
		`"functionCall":{"args":{},"id":"c1","name":"mcp_f_1"}`,
		`"functionResponse":{"id":"c1","name":"mcp_f_1","response":{"result":{"result":"one"}}}`,
		`"functionResponse":{"id":"c2","name":"g","response":{"result":""}}`, // never answered
		`"functionCall":{"args":{},"id":"c1-2","name":"g"}`,                  // the id came back in a later turn
		`"functionResponse":{"id":"c1-2","name":"g","response":{"result":{"x":2}}}`,
		`{"parts":[{"text":"Continue."}],"role":"user"}]`, // must end with the user
		`"functionDeclarations":[{"name":"mcp_f_1"`,
	} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %s in %s", w, got)
		}
	}
}
