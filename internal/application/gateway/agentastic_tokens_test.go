package gateway

import "testing"

// Agentastic spends the whole answer on thinking: a request that leaves it
// fewer than 16 tokens is refused rather than truncated.
func TestLiftTinyOutputLimit(t *testing.T) {
	for _, key := range []string{"max_tokens", "max_output_tokens", "max_completion_tokens"} {
		body := map[string]any{key: float64(1)}
		liftTinyOutputLimit(body)
		if got := body[key].(float64); got != minAgentasticTokens {
			t.Errorf("%s: %v, want %v", key, got, minAgentasticTokens)
		}
	}
	// A limit the provider accepts is left alone, and an absent one is not added.
	kept := map[string]any{"max_tokens": float64(512)}
	liftTinyOutputLimit(kept)
	if kept["max_tokens"].(float64) != 512 {
		t.Errorf("512 was changed: %v", kept["max_tokens"])
	}
	absent := map[string]any{}
	liftTinyOutputLimit(absent)
	if len(absent) != 0 {
		t.Errorf("a limit was added: %v", absent)
	}
}
