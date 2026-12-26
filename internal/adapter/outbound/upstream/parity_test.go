package upstream

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// The two OpenCode lanes build their own requests: they once left without the
// account's key.
func TestOpenCodeLanesSendTheKey(t *testing.T) {
	for _, id := range []string{"opencode-go", "opencode-zen"} {
		rt := &recorder{}
		e := newTestExecutor(rt)
		p := catalog.Provider{ID: id, Format: shared.FormatOpenAI, Auth: catalog.AuthBearer,
			BaseURL: "https://opencode.ai/zen/v1/chat/completions"}
		_, _ = e.Execute(context.Background(), port.UpstreamCall{Provider: p, Model: "glm-5", Secret: "tok", Bearer: true,
			Stream: true, Body: []byte(`{"model":"glm-5","messages":[{"role":"user","content":"hi"}]}`)})
		if len(rt.reqs) == 0 || rt.reqs[0].Header.Get("Authorization") != "Bearer tok" {
			t.Fatalf("%s: request left without its key: %v", id, rt.reqs)
		}
	}
}

func TestAzurePoolUsesTheRequestedModel(t *testing.T) {
	p := catalog.Provider{ID: "azure", Format: shared.FormatOpenAI, Executor: catalog.ExecutorAzure}
	for mode, want := range map[string]string{"pool": "/deployments/gpt-5/", "": "/deployments/dep/"} {
		rt := &recorder{}
		_, _ = newTestExecutor(rt).Execute(context.Background(), port.UpstreamCall{Provider: p, Model: "gpt-5", Secret: "az",
			Options: map[string]string{"endpoint": "https://r.openai.azure.com", "deployment": "dep", "deploymentMode": mode, "organization": "org"},
			Body:    []byte(`{}`)})
		if len(rt.reqs) != 1 || !strings.Contains(rt.reqs[0].URL.Path, want) || rt.reqs[0].Header.Get("OpenAI-Organization") != "org" {
			t.Fatalf("mode %q: %v", mode, rt.reqs)
		}
	}
}

func TestForceNonEmptyContentKeepsOtherArguments(t *testing.T) {
	var got map[string]any
	_ = json.Unmarshal(forceNonEmptyContent([]byte(`{"chat_template_kwargs":{"a":1}}`)), &got)
	kw, _ := got["chat_template_kwargs"].(map[string]any)
	if kw["a"] != 1.0 || kw["force_nonempty_content"] != true {
		t.Fatalf("%v", got)
	}
}
