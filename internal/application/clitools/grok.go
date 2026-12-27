package clitools

import "fmt"

// Grok Build's per-type subagent models (9router src/lib/grokBuildConfig.js):
// each gets its own model table, and the previous choice is kept in a comment
// so a reset restores it.

var grokSubagents = []string{"general-purpose", "explore", "plan"}

const (
	grokSubTable = "subagents.models"
	grokPrevSub  = ProviderKey + "-prev-subagent-"
	grokUnset    = "__" + ProviderKey + "_unset__"
)

// ModelChoice is a model with its context window (0 = unknown).
type ModelChoice struct {
	Model         string
	ContextWindow int
}

func grokModelTable(b []byte, slot, name, model string, window int, p Params) []byte {
	pairs := [][2]string{{"model", model}, {"base_url", withV1(p.BaseURL)}, {"name", name},
		{"description", "Routed via " + DisplayName + " gateway"}, {"api_backend", "chat_completions"}}
	if p.APIKey != "" {
		pairs = append(pairs, [2]string{"api_key", p.APIKey})
	}
	var extra []string
	if window > 0 {
		extra = append(extra, fmt.Sprintf("context_window = %d", window))
	}
	return tomlPutTable(b, "model."+slot, pairs, extra...)
}

func grokSetSubagents(b []byte, p Params) []byte {
	for _, typ := range grokSubagents {
		sel, slot := p.Subagents[typ], grokSlot+"-"+typ
		if sel.Model == "" {
			b = grokDropSubagent(b, typ)
			continue
		}
		if _, ok := tomlComment(b, grokPrevSub+typ); !ok {
			prev := grokUnset
			if kv, _ := tomlTable(b, grokSubTable); kv[typ] != "" {
				prev = kv[typ]
			}
			b = tomlAddComment(b, grokPrevSub+typ, prev)
		}
		b = grokModelTable(b, slot, DisplayName+" "+typ, sel.Model, sel.ContextWindow, p)
		b = tomlSetKey(b, grokSubTable, typ, slot)
	}
	return b
}

func grokDropSubagent(b []byte, typ string) []byte {
	slot := grokSlot + "-" + typ
	prev, ok := tomlComment(b, grokPrevSub+typ)
	b = tomlDropComment(b, grokPrevSub+typ)
	if kv, _ := tomlTable(b, grokSubTable); kv[typ] == slot {
		if ok && prev != grokUnset {
			b = tomlSetKey(b, grokSubTable, typ, prev)
		} else {
			b = tomlDelKey(b, grokSubTable, typ)
		}
	}
	return tomlDropTable(b, "model."+slot, false)
}

// grokSettings is what the dashboard shows of config.toml. The API key is
// masked: the file may hold one of another gateway.
func grokSettings(b []byte) map[string]any {
	table := func(slot string) any {
		kv, ok := tomlTable(b, "model."+slot)
		if !ok {
			return nil
		}
		var window any
		if n := 0; kv["context_window"] != "" {
			if _, err := fmt.Sscan(kv["context_window"], &n); err == nil && n > 0 {
				window = n
			}
		}
		return map[string]any{"model": orNull(kv["model"]), "base_url": orNull(kv["base_url"]), "name": orNull(kv["name"]),
			"api_key": orNull(mask(kv["api_key"])), "api_backend": orNull(kv["api_backend"]), "context_window": window}
	}
	def, _ := tomlTable(b, "models")
	maps, _ := tomlTable(b, grokSubTable)
	models, mappings := map[string]any{}, map[string]any{}
	for _, typ := range grokSubagents {
		mappings[typ], models[typ] = orNull(maps[typ]), nil
		if maps[typ] == grokSlot+"-"+typ {
			models[typ] = table(maps[typ])
		}
	}
	return map[string]any{"model": table(grokSlot), "default": orNull(def["default"]), "subagentModels": models, "subagentMappings": mappings}
}
