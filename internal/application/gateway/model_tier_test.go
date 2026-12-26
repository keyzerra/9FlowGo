package gateway

import (
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

func TestUpstreamModel(t *testing.T) {
	p := catalog.Provider{ID: "ag", Models: []catalog.Model{
		{ID: "flash", Upstream: "flash-low(low)"}, {ID: "flash-high", Upstream: "flash-high(high)"}, {ID: "flash-xhigh", Upstream: "flash-xhigh(xhigh)"},
		{ID: "gpt"}, {ID: "gpt-xhigh"}, {ID: "alias", Upstream: "real"}}}
	effort := func(l string) map[string]any { return map[string]any{"reasoning_effort": l} }
	for _, c := range []struct {
		model string
		body  map[string]any
		want  string
	}{
		{"flash", nil, "flash-low(low)"},
		{"flash", effort("high"), "flash-high(high)"},
		{"flash", effort("max"), "flash-xhigh(xhigh)"},
		{"flash", map[string]any{"thinking": map[string]any{"budget_tokens": 20000.0}}, "flash-high(high)"},
		{"flash-xhigh", nil, "flash-xhigh(xhigh)"},
		{"flash-xhigh", effort("high"), "flash-xhigh(high)"}, // the client's level wins
		{"flash(high)", nil, "flash-high(high)"},
		{"gpt", effort("xhigh"), "gpt"}, // gpt-xhigh is a model of its own
		{"alias", effort("low"), "real"},
		{"alias(low)", nil, "real(low)"},
		{"unknown", effort("low"), "unknown"},
	} {
		if got := upstreamModel(p, c.model, c.body); got != c.want {
			t.Errorf("%s %v: %s, want %s", c.model, c.body, got, c.want)
		}
	}
}
