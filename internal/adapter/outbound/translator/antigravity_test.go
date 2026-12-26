package translator

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func TestAntigravityClientRoundTrip(t *testing.T) {
	var body map[string]any
	_ = json.Unmarshal([]byte(`{"userAgent":"antigravity","request":{"systemInstruction":{"parts":[{"text":"S"}]},
		"contents":[{"role":"user","parts":[{"text":"q"},{"inlineData":{"mimeType":"text/plain","data":"aGk="}}]},
		{"role":"model","parts":[{"functionCall":{"name":"f","args":{"x":1}}}]},
		{"role":"user","parts":[{"functionResponse":{"name":"f","response":{"result":{"ok":1}}}}]}]}}`), &body)
	out, err := Translator{}.TranslateRequest(shared.FormatAntigravity, shared.FormatOpenAI, "m", body, true)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out["messages"])
	want := `[{"content":"S","role":"system"},{"content":[{"text":"q","type":"text"},{"text":"hi","type":"text"}],"role":"user"},` +
		`{"role":"assistant","tool_calls":[{"function":{"arguments":"{\"x\":1}","name":"f"},"id":"call_f","type":"function"}]},` +
		`{"content":"{\"ok\":1}","role":"tool","tool_call_id":"call_f"}]`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}

	s := Translator{}.NewStreamTranslator(shared.FormatOpenAI, shared.FormatAntigravity, "m")
	var sse strings.Builder
	for _, d := range []string{`{"id":"r","choices":[{"delta":{"content":"hey"}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"f","arguments":"{\"a\":"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]},"finish_reason":"tool_calls"}]}`,
		`{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`, `[DONE]`} {
		o, _ := s.Event(port.SSEEvent{Data: d})
		sse.Write(o)
	}
	sse.Write(s.Finish())
	for _, w := range []string{`"text":"hey"`, `"functionCall":{"args":{"a":1},"name":"f"}`, `"totalTokenCount":5`} {
		if !strings.Contains(sse.String(), w) {
			t.Errorf("missing %s in %s", w, sse.String())
		}
	}
	if strings.Contains(sse.String(), "[DONE]") {
		t.Error("[DONE] sent to a Gemini-family client")
	}

	back := Translator{}.NewStreamTranslator(shared.FormatAntigravity, shared.FormatOpenAI, "m")
	o, _ := back.Event(port.SSEEvent{Data: `{"response":{"candidates":[{"content":{"parts":[{"text":"yo"}]},"finishReason":"STOP"}]}}`})
	if !strings.Contains(string(o), `"content":"yo"`) {
		t.Fatalf("%s", o)
	}
}

func TestAntigravityPassthroughUsage(t *testing.T) {
	s := New().NewStreamTranslator(shared.FormatAntigravity, shared.FormatAntigravity, "m")
	if _, err := s.Event(port.SSEEvent{Data: `{"response":{"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2}}}`}); err != nil {
		t.Fatal(err)
	}
	if u := s.Usage(); u.Prompt != 3 || u.Completion != 2 {
		t.Fatalf("usage %+v", u)
	}
}
