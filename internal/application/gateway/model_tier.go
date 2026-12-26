package gateway

import (
	"regexp"
	"slices"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

var modelLevel = regexp.MustCompile(`\([^()]+\)\s*$`)

// tierFallbacks are the model variants tried for a level, best match first.
// The last one exists in every family with tiers.
var tierFallbacks = map[string][]string{"xhigh": {"xhigh", "high"}, "max": {"max", "xhigh", "high"}, "minimal": {"low"}}

// upstreamModel is the id sent to the provider (providerModels.js
// getModelUpstreamId). A thinking level asked by the client picks the model's
// variant for it, such as gemini-3.8-flash-high, and wins over the level built
// into a listed id. A "(level)" suffix stays, for whoever reads it next.
func upstreamModel(p catalog.Provider, model string, body map[string]any) string {
	suffix := modelLevel.FindString(model)
	base := strings.TrimSpace(strings.TrimSuffix(model, suffix))
	level := strings.ToLower(strings.Trim(strings.TrimSpace(suffix), "() "))
	if level == "" {
		level = askedLevel(body)
	}
	find := func(id string) (catalog.Model, bool) {
		m, ok := p.Model(id)
		return m, ok && m.Kind == ""
	}
	var found catalog.Model
	ok, tier := false, ""
	if level != "" {
		tiers := tierFallbacks[level]
		if tiers == nil {
			tiers = []string{level}
		}
		for i, t := range tiers {
			m, hit := find(base + "-" + t)
			// Unlisted steps up count only for ids made for that level.
			if hit && (i == len(tiers)-1 || strings.HasSuffix(m.Upstream, "("+t+")")) {
				found, ok, tier = m, true, t
				break
			}
		}
	}
	if !ok {
		if found, ok = find(base); !ok {
			return model
		}
	}
	id := found.Upstream
	if id == "" {
		id = found.ID
	}
	preset := modelLevel.FindString(id)
	id = strings.TrimSpace(strings.TrimSuffix(id, preset))
	if suffix != "" {
		return id + suffix
	}
	if preset != "" && level != "" {
		own := strings.ToLower(strings.Trim(strings.TrimSpace(preset), "() "))
		fallbacks := tierFallbacks[level]
		switch {
		case tier != "":
		case slices.Contains(fallbacks, own):
			tier = own
		case len(fallbacks) > 0:
			tier = fallbacks[len(fallbacks)-1]
		default:
			tier = level
		}
		return id + "(" + tier + ")"
	}
	return id + preset
}

// askedLevel reads the thinking level a request asks for.
func askedLevel(body map[string]any) string {
	for _, v := range []any{body["reasoning_effort"], asMap(body["output_config"])["effort"], asMap(body["reasoning"])["effort"]} {
		if s, _ := v.(string); s != "" {
			return strings.ToLower(strings.TrimSpace(s))
		}
	}
	switch b := number(asMap(body["thinking"])["budget_tokens"]); {
	case b > 16384:
		return "high"
	case b > 4096:
		return "medium"
	case b > 0:
		return "low"
	}
	return ""
}
