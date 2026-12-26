package upstream

import (
	"math"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Port of 9router open-sse/shared/qoder/contextTier.js: pick the context tier
// (200K/400K/1M) the IDE would let the user choose in its model picker.
// QODER_CONTEXT_TIER = auto (default) | max | default | <tier name>.

const qoderTierHeadroom = 0.15

var qoderTierCount = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*([KM])?$`)

type qoderTier struct {
	name      string
	tokens    int
	isDefault bool
}

// notNil is the ?? chain.
func notNil(vs ...any) any {
	for _, v := range vs {
		if v != nil {
			return v
		}
	}
	return nil
}

func qoderTokens(v any) int {
	switch x := v.(type) {
	case float64:
		return max(0, int(x))
	case string:
		m := qoderTierCount.FindStringSubmatch(strings.ToUpper(strings.TrimSpace(x)))
		if m == nil {
			return 0
		}
		n, _ := strconv.ParseFloat(m[1], 64)
		return int(n * map[string]float64{"": 1, "K": 1e3, "M": 1e6}[m[2]])
	}
	return 0
}

func qoderTiers(config map[string]any) []qoderTier {
	list, _ := notNil(config["context_config"], config["contextConfig"]).([]any)
	var out []qoderTier
	for _, raw := range list {
		m := asMapAny(raw)
		n := qoderTokens(notNil(m["tokenCount"], m["token_count"], m["max_input_tokens"], m["maxInputTokens"], m["contextLength"], m["context_length"]))
		if n == 0 {
			continue
		}
		name, _ := notNil(m["name"], m["label"], m["display_name"], m["displayName"], m["key"], m["id"]).(string)
		if name = strings.TrimSpace(name); name == "" {
			switch {
			case n%1_000_000 == 0:
				name = strconv.Itoa(n/1_000_000) + "M"
			case n%1000 == 0:
				name = strconv.Itoa(n/1000) + "K"
			default:
				name = strconv.Itoa(n)
			}
		}
		t := qoderTier{name, n, m["isDefault"] == true || m["is_default"] == true || m["default"] == true}
		if i := slices.IndexFunc(out, func(o qoderTier) bool { return o.tokens == n }); i >= 0 {
			t.isDefault = t.isDefault || out[i].isDefault
			out[i] = t
		} else {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b qoderTier) int { return a.tokens - b.tokens })
	return out
}

// qoderPromptTokens estimates the prompt size: one token per CJK character,
// a quarter for everything else.
func qoderPromptTokens(system string, messages, tools []any) int {
	cjk, total := 0, 0
	for _, r := range string(marshalRaw(map[string]any{"system": system, "messages": messages, "tools": tools})) {
		total += utf16.RuneLen(r)
		if r >= 0x1100 && r <= 0x11ff || r >= 0x2e80 && r <= 0x9fff || r >= 0xac00 && r <= 0xd7af || r >= 0xf900 && r <= 0xfaff || r >= 0xff00 && r <= 0xffef {
			cjk++
		}
	}
	return int(math.Ceil(float64(cjk) + float64(total-cjk)/4))
}

// qoderContextTier returns the tier to request, or 0 to leave the payload as is.
func qoderContextTier(config map[string]any, system string, messages, tools []any) int {
	tiers := qoderTiers(config)
	if len(tiers) == 0 {
		return 0
	}
	largest, def := tiers[len(tiers)-1], tiers[0]
	if i := slices.IndexFunc(tiers, func(t qoderTier) bool { return t.isDefault }); i >= 0 {
		def = tiers[i]
	}
	switch mode := strings.TrimSpace(os.Getenv("QODER_CONTEXT_TIER")); strings.ToLower(mode) {
	case "", "auto":
	case "max":
		return largest.tokens
	case "default":
		return def.tokens
	default:
		squash := func(s string) string { return strings.ToUpper(strings.Join(strings.Fields(s), "")) }
		for _, t := range tiers {
			if squash(t.name) == squash(mode) || t.tokens == qoderTokens(squash(mode)) {
				return t.tokens
			}
		}
	}
	limit := qoderTokens(notNil(config["max_input_tokens"], config["maxInputTokens"]))
	if limit == 0 {
		limit = def.tokens
	}
	need := int(math.Ceil(float64(qoderPromptTokens(system, messages, tools)) * (1 + qoderTierHeadroom)))
	if need <= limit {
		return 0
	}
	for _, t := range tiers {
		if t.tokens >= need && t.tokens > limit {
			return t.tokens
		}
	}
	if largest.tokens > limit {
		return largest.tokens
	}
	return 0
}
