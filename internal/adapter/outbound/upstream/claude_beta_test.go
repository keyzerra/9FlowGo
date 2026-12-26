package upstream

import (
	"slices"
	"testing"
)

func TestSelectClaudeBetaFollowsTheBody(t *testing.T) {
	cached := map[string]any{"system": []any{map[string]any{"type": "text", "text": "s", "cache_control": map[string]any{"type": "ephemeral", "ttl": "1h"}}}}
	midSystem := map[string]any{"messages": []any{map[string]any{"role": "user", "content": "a"}, map[string]any{"role": "system", "content": "b"}}}
	schema := map[string]any{"output_config": map[string]any{"format": map[string]any{"type": "json_schema"}}}
	for _, c := range []struct {
		name, model, flag string
		body              map[string]any
		client            string
		want              bool
	}{
		{"1h cache", "claude-haiku-4-5", anthropicBetaExtCache, cached, "", true},
		{"no 1h cache", "claude-haiku-4-5", anthropicBetaExtCache, map[string]any{}, "", false},
		{"late system turn", "claude-haiku-4-5", "mid-conversation-system-2026-04-07", midSystem, "", true},
		{"json schema", "claude-haiku-4-5", "structured-outputs-2025-12-15", schema, "", true},
		{"per-turn model", "claude-opus-5-5", "per-turn-control-2026-07-01", nil, "", true},
		{"client flag", "claude-haiku-4-5", "future-flag-2027-01-01", nil, "future-flag-2027-01-01", true},
	} {
		got := splitBetaFlags(SelectClaudeBeta(c.model, c.body, false, false, c.client))
		if slices.Contains(got, c.flag) != c.want {
			t.Errorf("%s: %v contains %s = %v", c.name, got, c.flag, !c.want)
		}
	}
}
