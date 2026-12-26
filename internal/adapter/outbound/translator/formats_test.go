package translator

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestResponsesRequestRoundTrip(t *testing.T) {
	body := decodeJSON(t, `{"model":"x","instructions":"be nice","max_output_tokens":99,"reasoning":{"effort":"high"},
	  "input":[
	    {"role":"user","content":[{"type":"input_text","text":"hi"},{"type":"input_image","image_url":"https://x/a.png"}]},
	    {"type":"function_call","call_id":"c1","name":"f","arguments":"{}"},
	    {"type":"function_call_output","call_id":"c1","output":"done"},
	    {"type":"reasoning","summary":[]}
	  ],
	  "tools":[{"type":"function","name":"f","parameters":{"type":"object"}},{"type":"web_search"}],
	  "tool_choice":{"type":"function","name":"f"}}`)
	oa, err := New().TranslateRequest(shared.FormatOpenAIResponses, shared.FormatOpenAI, "gpt", body, true)
	if err != nil {
		t.Fatal(err)
	}
	msgs := oa["messages"].([]any)
	if len(msgs) != 4 || oa["max_tokens"] != float64(99) || oa["reasoning_effort"] != "high" {
		t.Fatalf("openai body: %s", mustJSON(t, oa))
	}
	if asMap(msgs[2])["tool_calls"] == nil || asMap(msgs[3])["role"] != "tool" {
		t.Fatalf("tool turn: %s", mustJSON(t, msgs))
	}
	if len(oa["tools"].([]any)) != 1 {
		t.Fatal("non-function tools must be dropped")
	}

	// And back to Responses (as a provider request).
	back, _ := New().TranslateRequest(shared.FormatOpenAI, shared.FormatOpenAIResponses, "gpt", oa, true)
	s := mustJSON(t, back)
	for _, want := range []string{`"instructions":"be nice"`, `"type":"function_call"`, `"type":"function_call_output"`,
		`"max_output_tokens":99`, `"store":false`, `"type":"input_image"`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in %s", want, s)
		}
	}
}

func TestResponsesResponseConversions(t *testing.T) {
	up := `{"id":"resp_1","status":"completed","output":[
	  {"type":"reasoning","summary":[{"type":"summary_text","text":"think"}]},
	  {"type":"message","content":[{"type":"output_text","text":"hello"}]},
	  {"type":"function_call","call_id":"c9","name":"f","arguments":"{\"a\":1}"}],
	  "usage":{"input_tokens":10,"output_tokens":3,"input_tokens_details":{"cached_tokens":4}}}`
	out, u, err := New().TranslateResponse(shared.FormatOpenAIResponses, shared.FormatClaude, "m", []byte(up))
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{`"type":"thinking"`, `"text":"hello"`, `"type":"tool_use"`, `"stop_reason":"tool_use"`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in %s", want, s)
		}
	}
	if u.Prompt != 6 || u.CacheRead != 4 || u.Completion != 3 {
		t.Fatalf("usage %+v", u)
	}

	oa := `{"id":"chatcmpl-7","choices":[{"message":{"content":"yo","tool_calls":[{"id":"t","function":{"name":"g","arguments":"{}"}}]},"finish_reason":"length"}],
	  "usage":{"prompt_tokens":5,"completion_tokens":2}}`
	out, _, _ = New().TranslateResponse(shared.FormatOpenAI, shared.FormatOpenAIResponses, "m", []byte(oa))
	v := decodeJSON(t, string(out))
	if v["object"] != "response" || v["status"] != "incomplete" || len(v["output"].([]any)) != 2 {
		t.Fatalf("responses body: %s", out)
	}
}

func TestStreamOpenAIToResponses(t *testing.T) {
	st := New().NewStreamTranslator(shared.FormatOpenAI, shared.FormatOpenAIResponses, "m")
	out := runStream(t, st, []port.SSEEvent{
		{Data: `{"choices":[{"delta":{"content":"He"}}]}`},
		{Data: `{"choices":[{"delta":{"content":"y"}}]}`},
		{Data: `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"f","arguments":"{}"}}]}}]}`},
		{Data: `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`},
		{Data: `{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2}}`},
		{Data: `[DONE]`},
	})
	order := []string{"event: response.created", "event: response.output_item.added", `"delta":"He"`,
		"event: response.output_text.done", `"text":"Hey"`, `"type":"function_call"`, "event: response.function_call_arguments.done",
		"event: response.completed", `"input_tokens":3`}
	pos := 0
	for _, want := range order {
		i := strings.Index(out[pos:], want)
		if i < 0 {
			t.Fatalf("missing %q after %d in:\n%s", want, pos, out)
		}
		pos += i
	}
	if strings.Count(out, "event: response.completed") != 1 {
		t.Fatal("exactly one response.completed")
	}
}

func TestStreamResponsesToOpenAI(t *testing.T) {
	st := New().NewStreamTranslator(shared.FormatOpenAIResponses, shared.FormatOpenAI, "m")
	out := runStream(t, st, []port.SSEEvent{
		{Event: "response.created", Data: `{"type":"response.created","response":{"id":"resp_5"}}`},
		{Event: "response.output_text.delta", Data: `{"type":"response.output_text.delta","delta":"ok"}`},
		{Event: "response.output_item.added", Data: `{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","call_id":"c","name":"f"}}`},
		{Event: "response.function_call_arguments.delta", Data: `{"type":"response.function_call_arguments.delta","output_index":1,"delta":"{}"}`},
		{Event: "response.completed", Data: `{"type":"response.completed","response":{"usage":{"input_tokens":8,"output_tokens":1}}}`},
	})
	for _, want := range []string{`"content":"ok"`, `"name":"f"`, `"arguments":"{}"`, `"finish_reason":"tool_calls"`, `"prompt_tokens":8`, "[DONE]"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in %s", want, out)
		}
	}
}

func TestGeminiRequestConversions(t *testing.T) {
	body := decodeJSON(t, `{"systemInstruction":{"parts":[{"text":"sys"}]},
	  "contents":[
	    {"role":"user","parts":[{"text":"weather?"},{"inlineData":{"mimeType":"image/png","data":"AAA"}}]},
	    {"role":"model","parts":[{"functionCall":{"name":"wx","args":{"city":"Bandung"}}}]},
	    {"role":"user","parts":[{"functionResponse":{"name":"wx","response":{"temp":24}}}]}
	  ],
	  "tools":[{"functionDeclarations":[{"name":"wx","parameters":{"type":"OBJECT","properties":{"city":{"type":"STRING"}}}}]}],
	  "toolConfig":{"functionCallingConfig":{"mode":"ANY"}},
	  "generationConfig":{"maxOutputTokens":64,"temperature":0.2},"model":"gemini-x","stream":true}`)
	oa, _ := New().TranslateRequest(shared.FormatGemini, shared.FormatOpenAI, "gpt", body, true)
	msgs := oa["messages"].([]any)
	if len(msgs) != 4 || oa["tool_choice"] != "required" || oa["max_tokens"] != float64(64) {
		t.Fatalf("openai: %s", mustJSON(t, oa))
	}
	callID := asString(asMap(asSlice(asMap(msgs[2])["tool_calls"])[0])["id"])
	if asMap(msgs[3])["tool_call_id"] != callID {
		t.Fatalf("functionResponse must match the generated call id: %s", mustJSON(t, msgs))
	}
	if !strings.Contains(mustJSON(t, oa["tools"]), `"type":"object"`) {
		t.Fatal("gemini upper-case types must be lowered")
	}

	// OpenAI → Gemini (provider), with a schema Gemini would reject.
	oa["tools"] = []any{map[string]any{"type": "function", "function": map[string]any{"name": "wx", "parameters": map[string]any{
		"$schema": "x", "type": "object", "additionalProperties": false,
		"properties": map[string]any{"city": map[string]any{"type": []any{"string", "null"}}}}}}}
	g, _ := New().TranslateRequest(shared.FormatOpenAI, shared.FormatGemini, "gemini-2.5-flash", oa, true)
	s := mustJSON(t, g)
	if strings.Contains(s, "$schema") || strings.Contains(s, "additionalProperties") || !strings.Contains(s, `"nullable":true`) {
		t.Fatalf("schema not cleaned: %s", s)
	}
	if g["model"] != nil || g["stream"] != nil {
		t.Fatal("gemini body must not carry model/stream")
	}
	for _, want := range []string{`"systemInstruction"`, `"functionResponse":{"id":"call_0","name":"wx"`, `"inlineData"`, `"maxOutputTokens":64`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in %s", want, s)
		}
	}
}

func TestGeminiPassthroughStripsInternalFields(t *testing.T) {
	body := map[string]any{"contents": []any{}, "model": "x", "stream": true}
	out, _ := New().TranslateRequest(shared.FormatGemini, shared.FormatGemini, "m", body, true)
	if out["model"] != nil || out["stream"] != nil {
		t.Fatalf("got %v", out)
	}
}

// Claude client → Gemini provider exercises the from→openai→to chain.
func TestStreamChainGeminiToClaude(t *testing.T) {
	st := New().NewStreamTranslator(shared.FormatGemini, shared.FormatClaude, "m")
	out := runStream(t, st, []port.SSEEvent{
		{Data: `{"candidates":[{"content":{"role":"model","parts":[{"text":"Hal"}]}}]}`},
		{Data: `{"candidates":[{"content":{"role":"model","parts":[{"text":"o"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":2}}`},
	})
	for _, want := range []string{"event: message_start", `"text":"Hal"`, `"text":"o"`, `"stop_reason":"end_turn"`, `"input_tokens":12`, "event: message_stop"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
	if strings.Count(out, "event: message_stop") != 1 {
		t.Fatal("exactly one message_stop")
	}
	if u := st.Usage(); u.Prompt != 12 || u.Completion != 2 {
		t.Fatalf("usage %+v", u)
	}
}

func TestStreamOpenAIToGeminiBuffersFunctionCalls(t *testing.T) {
	st := New().NewStreamTranslator(shared.FormatOpenAI, shared.FormatGemini, "m")
	out := runStream(t, st, []port.SSEEvent{
		{Data: `{"choices":[{"delta":{"content":"x"}}]}`},
		{Data: `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"f","arguments":"{\"a\""}}]}}]}`},
		{Data: `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":":2}"}}]},"finish_reason":"tool_calls"}]}`},
		{Data: `[DONE]`},
	})
	if !strings.Contains(out, `"functionCall":{"args":{"a":2},"name":"f"}`) || !strings.Contains(out, `"finishReason":"STOP"`) {
		t.Fatalf("gemini stream:\n%s", out)
	}
	if strings.Contains(out, "[DONE]") {
		t.Fatal("gemini streams have no [DONE]")
	}
}
