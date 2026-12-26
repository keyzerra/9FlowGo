package gateway

import "testing"

func TestParseSSEToOpenAIResponse(t *testing.T) {
	raw := "data: {\"id\":\"c1\",\"model\":\"m\",\"choices\":[{\"delta\":{\"content\":\"He\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"llo\",\"tool_calls\":[{\"index\":0,\"id\":\"t1\",\"function\":{\"name\":\"f\",\"arguments\":\"{\\\"a\\\"\"}}]}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\":1}\"}}]},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":3}}\n\n" +
		"data: [DONE]\n\n"
	out := ParseSSEToOpenAIResponse([]byte(raw), "fb")
	ch := out["choices"].([]any)[0].(map[string]any)
	msg := ch["message"].(map[string]any)
	if msg["content"] != "Hello" || ch["finish_reason"] != "tool_calls" || out["id"] != "c1" || out["usage"] == nil {
		t.Fatalf("bad aggregate: %v", out)
	}
	tc := msg["tool_calls"].([]any)[0].(map[string]any)["function"].(map[string]any)
	if tc["arguments"] != "{\"a\":1}" {
		t.Fatalf("bad tool args: %v", tc)
	}
	if e := ParseSSEToOpenAIResponse([]byte("data: {\"error\":{\"message\":\"x\"}}\n"), ""); e["error"] == nil {
		t.Fatal("error chunk not surfaced")
	}
}
