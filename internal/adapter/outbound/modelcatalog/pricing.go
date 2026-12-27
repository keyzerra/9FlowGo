package modelcatalog

import (
	_ "embed"
	"encoding/json"
	"path"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

// Built-in prices, exported from 9router open-sse/providers/pricing.js.
//
//go:embed pricing_defaults.json
var pricingJSON []byte

// Price is one row in 9router's shape, USD per million tokens.
type Price struct {
	Input         float64    `json:"input"`
	Output        float64    `json:"output"`
	Cached        float64    `json:"cached"`
	Reasoning     float64    `json:"reasoning"`
	CacheCreation float64    `json:"cache_creation"`
	LongContext   *longPrice `json:"long_context,omitempty"`
}

type longPrice struct {
	Threshold int64 `json:"threshold"`
	Price
}

func (p Price) pricing() usage.Pricing {
	out := usage.Pricing{Input: p.Input, Output: p.Output, CacheRead: p.Cached, CacheWrite: p.CacheCreation}
	if p.LongContext != nil {
		out.Long = &usage.LongContext{Threshold: p.LongContext.Threshold, Pricing: p.LongContext.Price.pricing()}
	}
	return out
}

var builtinPrices = func() (t struct {
	FreeNamespaces []string                    `json:"freeNamespaces"`
	Providers      map[string]map[string]Price `json:"providers"`
	Models         map[string]Price            `json:"models"`
	Patterns       []struct {
		Pattern glob  `json:"pattern"`
		Pricing Price `json:"pricing"`
	} `json:"patterns"`
}) {
	if err := json.Unmarshal(pricingJSON, &t); err != nil {
		panic("pricing_defaults.json: " + err.Error())
	}
	return t
}()

// DefaultPrices is the per-provider price table of the dashboard's price editor.
func DefaultPrices() map[string]map[string]Price { return builtinPrices.Providers }

func freeModel(model string) bool {
	for _, ns := range builtinPrices.FreeNamespaces {
		if strings.HasPrefix(strings.ToLower(model), ns) {
			return true
		}
	}
	return false
}

// defaultPrice looks a model up by name, then by pattern, with and without its
// vendor prefix.
func defaultPrice(model string) (Price, bool) {
	base := path.Base(model)
	for _, m := range []string{base, model} {
		if p, ok := builtinPrices.Models[m]; ok {
			return p, true
		}
	}
	base, model = strings.ToLower(base), strings.ToLower(model)
	for _, r := range builtinPrices.Patterns {
		if r.Pattern.match(base) || r.Pattern.match(model) {
			return r.Pricing, true
		}
	}
	return Price{}, false
}

// glob is a "*" pattern without regard to case, split once.
type glob []string

// UnmarshalText reads the pattern from the built-in tables.
func (g *glob) UnmarshalText(b []byte) error {
	*g = strings.Split(strings.ToLower(string(b)), "*")
	return nil
}

// match expects s in lower case.
func (g glob) match(s string) bool {
	if len(g) == 1 {
		return s == g[0]
	}
	if !strings.HasPrefix(s, g[0]) {
		return false
	}
	s = s[len(g[0]):]
	for _, p := range g[1 : len(g)-1] {
		i := strings.Index(s, p)
		if i < 0 {
			return false
		}
		s = s[i+len(p):]
	}
	return strings.HasSuffix(s, g[len(g)-1])
}
