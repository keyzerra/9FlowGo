package catalog

import (
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func TestOpenCodeEndpointByModel(t *testing.T) {
	p := Provider{ID: "opencode-go", Format: shared.FormatOpenAI, BaseURL: "chat",
		Models:     []Model{{ID: "grok-listed", SupportedFormats: []shared.Format{shared.FormatOpenAIResponses}, TargetFormat: shared.FormatOpenAIResponses}, {ID: "glm-5", SupportedFormats: []shared.Format{shared.FormatOpenAI}}},
		Transports: []Transport{{Format: shared.FormatOpenAI, BaseURL: "chat"}, {Format: shared.FormatClaude, BaseURL: "messages"}, {Format: shared.FormatOpenAIResponses, BaseURL: "responses"}}}
	for _, c := range []struct {
		src         shared.Format
		model, want string
	}{
		{shared.FormatOpenAI, "grok-listed", "responses"},
		{shared.FormatClaude, "glm-5", "chat"},
		{shared.FormatOpenAI, "grok-9-new", "responses"}, // in no list yet
		{shared.FormatOpenAI, "claude-new", "messages"},
		{shared.FormatClaude, "qwen9", "messages"},
		{shared.FormatOpenAI, "qwen9", "chat"},
		{shared.FormatClaude, "something-new", "chat"},
		{shared.FormatOpenAI, "muse-spark-1.3-contributor-free", "responses"},
	} {
		if got := p.ForSource(c.src, c.model).BaseURL; got != c.want {
			t.Errorf("%s from %s goes to %s, want %s", c.model, c.src, got, c.want)
		}
	}
}
