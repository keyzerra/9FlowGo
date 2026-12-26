package gateway

import (
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

func TestLockReleased(t *testing.T) {
	win := func(used int) map[string]any { return map[string]any{"used": used, "total": 100} }
	claude := func(q map[string]any) map[string]any { return map[string]any{"plan": "Claude Code", "quotas": q} }
	opus := claude(map[string]any{"session (5h)": win(5), "weekly opus (7d)": win(100)})
	for _, c := range []struct {
		name, provider, model string
		usage                 map[string]any
		want                  bool
	}{
		{"claude free", "claude", "claude-opus-5", claude(map[string]any{"session (5h)": win(5)}), true},
		{"claude session spent", "claude", "claude-opus-5", claude(map[string]any{"session (5h)": win(100)}), false},
		{"claude other model spent", "claude", "claude-sonnet-5", opus, true},
		{"claude this model spent", "claude", "claude-opus-5", opus, false},
		{"claude account lock", "claude", connection.AllModels, opus, false},
		{"claude no numbers", "claude", "m", claude(map[string]any{}), false},
		{"codex free", "codex", "m", map[string]any{"limitReached": false}, true},
		{"codex silent", "codex", "m", map[string]any{"message": "down"}, false},
		{"other free", "glm", "m", map[string]any{"quotas": map[string]any{"a": win(40), "b": map[string]any{"unlimited": true}}}, true},
		{"other spent", "glm", "m", map[string]any{"quotas": map[string]any{"a": win(40), "b": win(100)}}, false},
		{"other unlimited only", "glm", "m", map[string]any{"quotas": map[string]any{"b": map[string]any{"unlimited": true}}}, false},
	} {
		if got := lockReleased(c.provider, c.usage, c.model); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestQuotaProbeIsThrottled(t *testing.T) {
	var p quotaProbes
	now := time.Now()
	if !p.claim("a", now, time.Minute) || p.claim("a", now.Add(time.Second), time.Minute) || !p.claim("b", now, time.Minute) ||
		!p.claim("a", now.Add(2*time.Minute), time.Minute) {
		t.Fatal("one probe per account and interval")
	}
}
