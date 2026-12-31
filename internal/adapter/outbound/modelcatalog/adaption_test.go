package modelcatalog

import (
	"slices"
	"testing"
)

// Adaption answers 400 to a thinking level the model does not know, so the
// levels it accepts are listed for each one.
func TestAdaptionThinkingLevels(t *testing.T) {
	s := &Store{}
	for model, want := range map[string][]string{
		"qwen4-35b-a3b":            {"none", "low", "high", "xhigh"},
		"deepseek-v4.1-flash-1017": {"none", "low", "high", "max"},
		"glm-5.3-flash":            {"low", "medium", "high", "xhigh", "max"},
	} {
		caps := s.Caps("adaption", model)
		if got := ThinkingLevels("adaption", model, caps); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", model, got, want)
		}
		if caps["contextWindow"] != 1048576.0 || caps["thinkingFormat"] != "openai" {
			t.Errorf("%s: %v", model, caps)
		}
	}
}
