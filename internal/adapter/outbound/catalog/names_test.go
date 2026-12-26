package catalog

import (
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// The dashboard stores custom and disabled models under these short names.
func TestDashboardShortNames(t *testing.T) {
	s, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for id, alias := range map[string]string{"opencode-go": "ocg", "deepseek": "ds", "cloudflare-ai": "cf", "vertex": "vx", "perplexity": "pplx", "xiaomi-mimo": "mimo"} {
		p, ok := s.Lookup(alias)
		if !ok || p.ID != id || p.Alias != alias {
			t.Errorf("%s → %s (alias %s), want %s", alias, p.ID, p.Alias, id)
		}
		if q, ok := s.Lookup(id); !ok || q.ID != id {
			t.Errorf("%s is no longer found by its id", id)
		}
		if m, ok := p.WithCustom([]catalog.CustomModel{{Provider: alias, ID: "mine", Type: "llm"}}).Model("mine"); !ok || m.ID != "mine" {
			t.Errorf("%s: a custom model saved under %s is ignored", id, alias)
		}
	}
	// Models added by the overlay keep their endpoint.
	p, _ := s.Lookup("ocg")
	if got := p.ForSource(shared.FormatOpenAI, "qwen4-max").Format; got != shared.FormatClaude {
		t.Errorf("qwen4-max is sent as %s", got)
	}
}
