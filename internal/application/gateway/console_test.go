package gateway

import (
	"strings"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

// The dots are the ones 9router's tagForSession gives.
func TestSessionTag(t *testing.T) {
	for seed, want := range map[string]string{
		"sess-1":             "🟣",
		"0f2b686e-53e7-4e58": "🟡",
		"héllo🟢":             "🟡",
	} {
		if got := sessionTag(seed); got != want {
			t.Errorf("sessionTag(%q) = %s, want %s", seed, got, want)
		}
	}
}

func TestDoneLine(t *testing.T) {
	rec := usage.Record{LatencyMs: 812}
	rec.Tokens.Prompt, rec.Tokens.CacheRead, rec.Tokens.CacheWrite, rec.Tokens.Completion = 60, 40, 5, 20
	if got := doneLine(rec, 300*time.Millisecond); got != "DONE 812ms · TTFT 300ms · IN 105 (CACHE ↻40 +5) · OUT 20" {
		t.Fatal(got)
	}
	if got := doneLine(usage.Record{LatencyMs: 4}, 0); got != "DONE 4ms · IN 0 · OUT 0" {
		t.Fatal(got)
	}
}

func TestLoggedErrorHidesTheKey(t *testing.T) {
	got := loggedError("bad key sk-secret "+strings.Repeat("x", 2*maxLoggedError), "sk-secret")
	if strings.Contains(got, "sk-secret") || len(got) > maxLoggedError+10 {
		t.Fatal(got)
	}
}

func TestThinkingLabel(t *testing.T) {
	for want, body := range map[string]map[string]any{
		"":     {},
		"high": {"reasoning_effort": "high"},
		"10k":  {"thinking": map[string]any{"type": "enabled", "budget_tokens": 10000.0}},
		"off":  {"thinking": map[string]any{"type": "disabled"}},
	} {
		if got := translator.ThinkingLabel(body); got != want {
			t.Errorf("%v = %q, want %q", body, got, want)
		}
	}
}
