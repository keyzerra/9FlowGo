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
		Pattern string `json:"pattern"`
		Pricing Price  `json:"pricing"`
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
	for _, r := range builtinPrices.Patterns {
		if globMatch(r.Pattern, base) || globMatch(r.Pattern, model) {
			return r.Pricing, true
		}
	}
	return Price{}, false
}

// globMatch matches a "*" pattern without regard to case.
func globMatch(pattern, s string) bool {
	parts := strings.Split(strings.ToLower(pattern), "*")
	s = strings.ToLower(s)
	if len(parts) == 1 {
		return s == parts[0]
	}
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	for _, p := range parts[1 : len(parts)-1] {
		i := strings.Index(s, p)
		if i < 0 {
			return false
		}
		s = s[i+len(p):]
	}
	return strings.HasSuffix(s, parts[len(parts)-1])
}
