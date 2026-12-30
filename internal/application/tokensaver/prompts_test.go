package tokensaver

import (
	"context"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/settings"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func TestOutputPrompts(t *testing.T) {
	all := map[string]string{"answer first": AnswerFirstPrompt()}
	for _, l := range settings.CavemanLevels {
		all["caveman "+l] = CavemanPrompt(l)
	}
	for _, l := range settings.PonytailLevels {
		all["ponytail "+l] = PonytailPrompt(l)
	}
	for name, p := range all {
		if p == "" || strings.Contains(p, sep) {
			t.Errorf("%s: empty, or holds a blank line, which would add it twice", name)
		}
	}
	for _, l := range []string{"lite", "full", "ultra"} {
		if !strings.Contains(CavemanPrompt(l), "Never drop not/never/no/only/except") {
			t.Errorf("caveman %s does not protect negations", l)
		}
	}
}

func TestAnswerFirst(t *testing.T) {
	s := &Saver{}
	run := func(on bool, st settings.Settings) (string, string) {
		body := map[string]any{"messages": []any{map[string]any{"role": "user", "content": "hi"}}}
		out := s.Apply(context.Background(), Input{Body: body, Format: shared.FormatOpenAI, Settings: st, Enabled: on})
		out = s.Apply(context.Background(), Input{Body: out.Body, Format: shared.FormatOpenAI, Settings: st, Enabled: on}) // a retry
		first := out.Body["messages"].([]any)[0].(map[string]any)
		return first["role"].(string) + ":" + first["content"].(string), strings.Join(out.Flags, " ")
	}
	st := settings.Settings{AnswerFirstEnabled: true, CavemanLevel: "full", PonytailLevel: "full"}
	if got, flags := run(true, st); got != "system:"+AnswerFirstPrompt() || flags != "ANSWERFIRST" {
		t.Fatalf("%s %q", flags, got)
	}
	if got, _ := run(false, st); got != "user:hi" {
		t.Fatalf("the client opted out: %q", got)
	}
	st.CavemanEnabled = true
	if got, flags := run(true, st); got != "system:"+CavemanPrompt("full") || flags != "CAVEMAN:full" {
		t.Fatalf("caveman wins: %s %q", flags, got)
	}
}
