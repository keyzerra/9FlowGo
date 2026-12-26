package catalog

import (
	"encoding/json"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// Port of 9router open-sse/services/grokCliModels.js — cli-chat-proxy's
// /v1/models, which answers in several shapes (array, {data}, {models},
// {results} or an id-keyed object).

// GrokCLIModelsPath is appended to the Grok CLI base URL.
const GrokCLIModelsPath = "/models"

// GrokCLIModel is one parsed entry.
type GrokCLIModel struct {
	ID              string
	Name            string
	ContextLength   int64
	MaxOutputTokens int64
}

// grokCLIDefaultModel gets the fallback limits the original fills in.
const grokCLIDefaultModel = "grok-build"

// ParseGrokCLIModels mirrors parseGrokCliModels: ids are deduplicated in order,
// a bare string counts as an id, and the default model gets its fallback limits.
func ParseGrokCLIModels(raw []byte) []GrokCLIModel {
	var any1 any
	if json.Unmarshal(raw, &any1) != nil {
		return nil
	}
	entries := grokCLIModelEntries(any1)
	seen := map[string]bool{}
	var out []GrokCLIModel
	for _, e := range entries {
		item := e.item
		if s, ok := e.item.(string); ok {
			item = map[string]any{"id": s}
		}
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id := strings.TrimSpace(grokCLIFirstString(m, "id", "model_id", "modelId", "model", "slug"))
		if id == "" {
			id = strings.TrimSpace(e.key)
		}
		if id == "" {
			id = strings.TrimSpace(grokCLIFirstString(m, "name"))
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		name := grokCLIFirstString(m, "display_name", "displayName", "name")
		if name == "" {
			name = id
		}
		model := GrokCLIModel{ID: id, Name: name}
		if v := grokCLIFirstNumber(m, "context_length", "contextLength", "context_window", "contextWindow"); v > 0 {
			model.ContextLength = v
		}
		if v := grokCLIFirstNumber(m, "max_output_tokens", "maxOutputTokens"); v > 0 {
			model.MaxOutputTokens = v
		}
		if id == grokCLIDefaultModel {
			if model.ContextLength == 0 {
				model.ContextLength = 500000
			}
			if model.MaxOutputTokens == 0 {
				model.MaxOutputTokens = 64000
			}
		}
		out = append(out, model)
	}
	return out
}

type grokCLIEntry struct {
	key  string
	item any
}

// grokCLIModelEntries mirrors modelEntries.
func grokCLIModelEntries(data any) []grokCLIEntry {
	value := data
	if m, ok := data.(map[string]any); ok {
		value = nil
		for _, k := range []string{"data", "models", "results"} {
			if v, ok := m[k]; ok && v != nil {
				value = v
				break
			}
		}
		if value == nil {
			value = []any{}
		}
	}
	switch v := value.(type) {
	case []any:
		out := make([]grokCLIEntry, 0, len(v))
		for _, item := range v {
			out = append(out, grokCLIEntry{item: item})
		}
		return out
	case map[string]any:
		// JavaScript's Object.entries order: insertion order, which JSON
		// decoding does not keep, so the keys are sorted for a stable list.
		keys := sortedKeys(v)
		out := make([]grokCLIEntry, 0, len(keys))
		for _, k := range keys {
			out = append(out, grokCLIEntry{key: k, item: v[k]})
		}
		return out
	}
	return nil
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}

func grokCLIFirstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if v != "" {
				return v
			}
		case float64:
			return jsNumberString(v)
		}
	}
	return ""
}

func grokCLIFirstNumber(m map[string]any, keys ...string) int64 {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return int64(v)
		case string:
			var f float64
			if json.Unmarshal([]byte(v), &f) == nil {
				return int64(f)
			}
		}
	}
	return 0
}

// jsNumberString renders a JSON number the way String(n) does for integers.
func jsNumberString(f float64) string {
	b, _ := json.Marshal(f)
	return string(b)
}

// GrokCLICatalogModels converts parsed entries to catalog models.
func GrokCLICatalogModels(list []GrokCLIModel) []catalog.Model {
	out := make([]catalog.Model, 0, len(list))
	for _, m := range list {
		out = append(out, catalog.Model{ID: m.ID, Name: m.Name})
	}
	return out
}
