package tokensaver

import (
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func TestInjectKeepsClaudeIdentityFirst(t *testing.T) {
	body := map[string]any{"system": []any{map[string]any{"type": "text", "text": claudeCodeIdentity, "cache_control": map[string]any{"type": "ephemeral"}}}}
	InjectSystemPrompt(body, shared.FormatClaude, "be terse")
	sys := body["system"].([]any)
	if len(sys) != 2 || sys[0].(map[string]any)["text"] != claudeCodeIdentity || sys[1].(map[string]any)["text"] != "be terse" {
		t.Fatalf("system = %v", sys)
	}
}
