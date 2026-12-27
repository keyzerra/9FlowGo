package modelcatalog

import (
	_ "embed"
	"encoding/json"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Built-in capability and thinking-level tables, exported from 9router
// open-sse/providers/{capabilities,thinkingLevels}.js.
//
//go:embed capabilities_defaults.json
var capabilitiesJSON []byte

type capSet = map[string]any

var capTables = func() (t struct {
	Defaults  capSet                       `json:"defaults"`
	Providers map[string]map[string]capSet `json:"providers"`
	Models    map[string]capSet            `json:"models"`
	Patterns  []struct {
		Pattern glob   `json:"pattern"`
		Caps    capSet `json:"caps"`
	} `json:"patterns"`
	CommandCodeTextOnly []string `json:"commandcodeTextOnly"`
	Thinking            struct {
		Formats  map[string][]string `json:"formats"`
		Patterns []struct {
			Provider string   `json:"provider"`
			Pattern  glob     `json:"pattern"`
			Levels   []string `json:"levels"`
		} `json:"patterns"`
		GPT56 []string            `json:"gpt56"`
		Base  []string            `json:"base"`
		Codex map[string][]string `json:"codex"`
		// Thinking formats providers declare, for all requests or per wire format.
		Providers  map[string]string            `json:"providers"`
		Transports map[string]map[string]string `json:"transports"`
	} `json:"thinking"`
}) {
	if err := json.Unmarshal(capabilitiesJSON, &t); err != nil {
		panic("capabilities_defaults.json: " + err.Error())
	}
	return t
}()

var (
	glmDashed  = regexp.MustCompile(`(?i)^glm-(\d+)-(\d+)(-|$)`)
	nameSpaces = regexp.MustCompile(`[\s_]+`)
)

// tableCaps resolves a model in the built-in tables. final entries are not
// refined by the synced catalog; found is false when nothing matched.
func tableCaps(provider, model string) (caps capSet, final, found bool) {
	base := path.Base(model)
	if provider == "commandcode" || provider == "cmc" {
		for _, m := range []string{model, base} {
			if c, ok := capTables.Providers["commandcode"][m]; ok {
				return c, true, true
			}
		}
		low := strings.ToLower(model)
		textOnly := slices.ContainsFunc(capTables.CommandCodeTextOnly, func(id string) bool {
			b := path.Base(id)
			return low == id || low == b || strings.HasSuffix(low, "/"+b)
		})
		// The Command Code gateway rejects max_tokens above 200000.
		return capSet{"reasoning": true, "thinkingFormat": "commandcode", "thinkingEffortSupported": true,
			"vision": !textOnly, "contextWindow": 1000000, "maxOutput": 200000}, true, true
	}
	for _, m := range []string{model, base} {
		if c, ok := capTables.Providers[provider][m]; ok {
			return c, true, true
		}
	}
	norm := glmDashed.ReplaceAllString(base, "glm-$1.$2$3")
	for _, m := range []string{base, model, norm} {
		if c, ok := capTables.Models[m]; ok {
			return c, false, true
		}
	}
	spaced := nameSpaces.ReplaceAllString(norm, "-")
	norm, spaced, model = strings.ToLower(norm), strings.ToLower(spaced), strings.ToLower(model)
	for _, p := range capTables.Patterns {
		if p.Pattern.match(norm) || p.Pattern.match(model) || p.Pattern.match(spaced) {
			return p.Caps, false, true
		}
	}
	return nil, false, false
}

// Caps implements management.CapsSource: the built-in tables, raised by the
// synced catalog. A model neither knows gets the defaults: text only.
func (s *Store) Caps(provider, model string) map[string]any {
	out := maps.Clone(capTables.Defaults)
	table, final, found := tableCaps(provider, model)
	maps.Copy(out, table)
	if final {
		return out
	}
	e, synced := s.lookup(provider, model)
	if synced {
		if e.Vision {
			out["vision"] = true
		}
		if e.Reasoning && !found {
			out["reasoning"] = true
		}
		if e.Context > 0 {
			out["contextWindow"] = e.Context
		}
		if e.Output > 0 {
			out["maxOutput"] = e.Output
		}
	}
	return out
}

var (
	gpt56Name   = regexp.MustCompile(`(?i)(?:^|/)gpt-(?:5\.6|6)(?:[.-]|$)`)
	levelSuffix = regexp.MustCompile(`\([^()]+\)\s*$`)
	kiroGPT     = regexp.MustCompile(`(?:^|[/.])gpt[/.]5[/.]6(?:[/.]|$)`)
	kiroOld     = regexp.MustCompile(`(?:^|\D)(?:[1-3](?:\.\d+)?|4(?:\.(?:[0-5]|\d{4,}))?)(?:\D|$)`)
)

// kiroEffort reports whether Kiro accepts a reasoning effort for the model:
// GPT-5.6 and Claude after 4.5.
func kiroEffort(model string) bool {
	n := strings.ReplaceAll(strings.ToLower(model), "-", ".")
	if kiroGPT.MatchString(n) {
		return true
	}
	return strings.Contains(n, "claude") && strings.ContainsAny(n, "0123456789") && !kiroOld.MatchString(n)
}

// ThinkingFormat is the thinking format a provider declares, "" when the
// model decides.
func ThinkingFormat(provider string, f shared.Format) string {
	wire := string(f)
	if v := capTables.Thinking.Transports[provider][wire]; v != "" {
		return v
	}
	return capTables.Thinking.Providers[provider]
}

// ThinkingLevels lists the reasoning levels a model accepts, nil when it does
// not reason. caps are the model's (Caps) capabilities.
func ThinkingLevels(provider, model string, caps map[string]any) []string {
	if caps["reasoning"] != true || (provider == "kiro" && !kiroEffort(model)) {
		return nil
	}
	t := capTables.Thinking
	base := strings.TrimSpace(levelSuffix.ReplaceAllString(model, ""))
	levels := func() []string {
		if l := t.Codex[base]; provider == "codex" && l != nil {
			return l
		}
		if l, ok := caps["thinkingLevels"].([]string); ok {
			return l
		}
		if l, ok := caps["thinkingLevels"].([]any); ok {
			var out []string
			for _, v := range l {
				if s, ok := v.(string); ok {
					out = append(out, s)
				}
			}
			return out
		}
		codeBuddy := strings.HasPrefix(provider, "codebuddy-")
		low := strings.ToLower(model)
		for _, p := range t.Patterns {
			if (p.Provider == "" || p.Provider == provider || (codeBuddy && strings.HasPrefix(p.Provider, "codebuddy-"))) &&
				p.Pattern.match(low) {
				return p.Levels
			}
		}
		// Built-in ids never hold a node: those are matched by the caller's id.
		if strings.HasPrefix(provider, "openai-compatible-") && gpt56Name.MatchString(base) {
			return t.GPT56
		}
		format, _ := caps["thinkingFormat"].(string)
		if l := t.Formats[format]; l != nil {
			return l
		}
		return t.Base
	}()
	if caps["thinkingCanDisable"] == false {
		levels = slices.DeleteFunc(slices.Clone(levels), func(l string) bool { return l == "none" })
	}
	return levels
}
