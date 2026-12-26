package gateway

import (
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

func TestDropRefusedParamsLeavesClientMessages(t *testing.T) {
	body := parsed(t, `{"max_tokens":9,"messages":[{"role":"assistant","content":"a","reasoning_content":"r"}]}`)
	shared := body["messages"].([]any)[0].(map[string]any)
	dropRefusedParams(catalog.Provider{ID: "openai"}, "gpt-5", body, nil)
	if body["max_tokens"] != nil || body["max_completion_tokens"] != 9.0 {
		t.Errorf("openai wants max_completion_tokens: %v", body)
	}
	body["client_metadata"] = map[string]any{}
	dropRefusedParams(catalog.Provider{ID: "cerebras"}, "m", body, nil)
	sent := body["messages"].([]any)[0].(map[string]any)
	if sent["reasoning_content"] != nil || body["client_metadata"] != nil {
		t.Errorf("cerebras refuses these: %v", body)
	}
	if shared["reasoning_content"] != "r" {
		t.Error("the client's own message was changed")
	}
}
