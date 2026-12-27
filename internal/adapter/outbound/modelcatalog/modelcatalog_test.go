package modelcatalog

import (
	"slices"
	"strings"
	"testing"
)

func TestBuiltinTables(t *testing.T) {
	s := &Store{}
	c := s.Caps("claude", "claude-opus-4-6")
	if c["reasoning"] != true || c["vision"] != true || c["contextWindow"] == nil {
		t.Fatalf("caps = %v", c)
	}
	if l := ThinkingLevels("claude", "claude-opus-4-6", c); !slices.Equal(l, []string{"none", "low", "medium", "high", "max"}) {
		t.Fatalf("levels = %v", l)
	}
	u := s.Caps("node", "some-unknown-model")
	if u["vision"] != false || ThinkingLevels("node", "some-unknown-model", u) != nil {
		t.Fatalf("an unknown model is text only: %v", u)
	}
	if _, ok := defaultPrice("anthropic/claude-opus-4-6"); !ok || !freeModel("cline-free/x") {
		t.Fatal("prices")
	}
	for _, m := range []struct {
		pattern, s string
		want       bool
	}{{"*codex*", "GPT-5-Codex", true}, {"a*b", "ab", true}, {"a*b", "a", false}, {"x", "xy", false}, {"a*b*c", "a-b-c", true}, {"ab*b", "ab", false}} {
		var g glob
		if _ = g.UnmarshalText([]byte(m.pattern)); g.match(strings.ToLower(m.s)) != m.want {
			t.Errorf("%q ~ %q", m.pattern, m.s)
		}
	}
}
