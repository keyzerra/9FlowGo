package routing

import (
	"reflect"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

func TestQuotaCooldown(t *testing.T) {
	cases := map[int]time.Duration{0: 2 * time.Second, 1: 2 * time.Second, 2: 4 * time.Second, 3: 8 * time.Second, 15: BackoffMax}
	for lvl, want := range cases {
		if got := QuotaCooldown(lvl); got != want {
			t.Errorf("QuotaCooldown(%d) = %v, want %v", lvl, got, want)
		}
	}
}

func TestClassify(t *testing.T) {
	c := NewErrorClassifier()
	tests := []struct {
		name     string
		status   int
		text     string
		level    int
		provider string
		want     FallbackDecision
	}{
		{"429 backs off", 429, "", 0, "openai", FallbackDecision{ShouldFallback: true, Cooldown: 2 * time.Second, NewBackoffLevel: 1}},
		{"429 level grows", 429, "", 2, "openai", FallbackDecision{ShouldFallback: true, Cooldown: 8 * time.Second, NewBackoffLevel: 3}},
		{"text beats status", 400, "Rate limit reached for model", 0, "", FallbackDecision{ShouldFallback: true, Cooldown: 2 * time.Second, NewBackoffLevel: 1}},
		{"groq 413 TPM", 413, `{"error":{"code":"rate_limit_exceeded"}}`, 0, "groq", FallbackDecision{ShouldFallback: true, Cooldown: 2 * time.Second, NewBackoffLevel: 1}},
		{"401 long cooldown", 401, "invalid key", 3, "", FallbackDecision{ShouldFallback: true, Cooldown: 2 * time.Minute, NewBackoffLevel: 3}},
		{"400 request scoped", 400, "context length exceeded", 0, "", FallbackDecision{RequestScoped: true}},
		{"5xx transient", 500, "boom", 0, "", FallbackDecision{ShouldFallback: true, Cooldown: TransientCooldown}},
		{"provider rule applies", 400, "model degraded", 0, "nvidia", FallbackDecision{ShouldFallback: true, Cooldown: 15 * time.Minute, ModelScoped: true}},
		{"provider rule skipped elsewhere", 400, "model degraded", 0, "openai", FallbackDecision{RequestScoped: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := c.Classify(tt.status, tt.text, tt.level, tt.provider); got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestFormatRetryAfter(t *testing.T) {
	now := time.Unix(0, 0)
	if got := FormatRetryAfter(now.Add(3723*time.Second), now); got != "reset after 1h 2m 3s" {
		t.Errorf("got %q", got)
	}
	if got := FormatRetryAfter(now, now); got != "reset after 0s" {
		t.Errorf("got %q", got)
	}
}

func conn(id string, prio int) *connection.Connection {
	return &connection.Connection{ID: id, Priority: prio, Active: true, Locks: map[string]time.Time{}}
}

func TestSelectorFillFirstSkipsLockedAndExcluded(t *testing.T) {
	now := time.Now()
	a, b, c := conn("a", 1), conn("b", 2), conn("c", 3)
	a.Locks["gpt"] = now.Add(time.Minute)
	sel := AccountSelector{}.Pick([]*connection.Connection{c, b, a}, "gpt", map[string]bool{"b": true}, FillFirst, 0, now)
	if sel.Connection == nil || sel.Connection.ID != "c" {
		t.Fatalf("want c, got %+v", sel)
	}
	// A lock for another model does not block.
	sel = AccountSelector{}.Pick([]*connection.Connection{a}, "other", nil, FillFirst, 0, now)
	if sel.Connection == nil || sel.Connection.ID != "a" {
		t.Fatalf("lock on gpt must not block other: %+v", sel)
	}
}

func TestSelectorAllLockedReportsEarliest(t *testing.T) {
	now := time.Now()
	a, b := conn("a", 1), conn("b", 2)
	a.Locks["m"] = now.Add(2 * time.Minute)
	a.LastError = "late"
	b.Locks[connection.AllModels] = now.Add(time.Minute)
	b.LastError = "early"
	sel := AccountSelector{}.Pick([]*connection.Connection{a, b}, "m", nil, FillFirst, 0, now)
	if sel.Connection != nil || !sel.AllLocked || !sel.RetryAfter.Equal(now.Add(time.Minute)) || sel.LastError != "early" {
		t.Fatalf("unexpected %+v", sel)
	}
}

func TestSelectorRoundRobinSticky(t *testing.T) {
	now := time.Now()
	a, b := conn("a", 1), conn("b", 2)
	conns := []*connection.Connection{a, b}
	var got []string
	for i := 0; i < 5; i++ {
		sel := AccountSelector{}.Pick(conns, "m", nil, RoundRobin, 2, now)
		sel.Connection.RecordUse(now, sel.Sticky)
		now = now.Add(time.Second)
		got = append(got, sel.Connection.ID)
	}
	want := []string{"a", "a", "b", "b", "a"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestPlannerRoundRobin(t *testing.T) {
	p := NewComboPlanner()
	m := []string{"x", "y", "z"}
	if got := p.Order("c", m, ComboFallback, 1); !reflect.DeepEqual(got, m) {
		t.Fatalf("fallback must keep order: %v", got)
	}
	var firsts []string
	for i := 0; i < 4; i++ {
		firsts = append(firsts, p.Order("c", m, ComboRoundRobin, 1)[0])
	}
	if !reflect.DeepEqual(firsts, []string{"x", "y", "z", "x"}) {
		t.Fatalf("got %v", firsts)
	}
	p.Reset("c")
	firsts = nil
	for i := 0; i < 4; i++ {
		firsts = append(firsts, p.Order("c", m, ComboRoundRobin, 2)[0])
	}
	if !reflect.DeepEqual(firsts, []string{"x", "x", "y", "y"}) {
		t.Fatalf("sticky 2: got %v", firsts)
	}
}
