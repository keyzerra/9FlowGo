package catalog

import (
	"encoding/json"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// Port of 9router open-sse/services/minimaxModels.js — MiniMax publishes two
// model lists (OpenAI at /v1/models, Anthropic at /anthropic/v1/models). The
// two are merged over the statically declared service models, which stay in the
// catalog so an offline instance still has a list.

// MiniMaxRaw is one entry of either list.
type MiniMaxRaw struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
}

// MiniMaxLiveModels mirrors the filter in fetchModels: an entry whose id is not
// a non-blank string is dropped (a number or null among them included), and an
// empty result counts as no result at all.
func MiniMaxLiveModels(list []json.RawMessage) []MiniMaxRaw {
	out := make([]MiniMaxRaw, 0, len(list))
	for _, raw := range list {
		var m MiniMaxRaw
		if json.Unmarshal(raw, &m) != nil || trimSpaceBlank(m.ID) {
			continue
		}
		out = append(out, m)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func trimSpaceBlank(s string) bool {
	for _, r := range s {
		switch r {
		case ' ', '\t', '\n', '\r', '\v', '\f':
		default:
			return false
		}
	}
	return true
}

// MergeMiniMaxModels mirrors resolveMiniMaxModels' merge step: names from the
// live lists win, the Anthropic list is applied after the OpenAI one, and a
// live id that only repeats itself keeps the static display name. With no live
// id at all the result is nil, as in the original.
func MergeMiniMaxModels(static []catalog.Model, openai, anthropic []MiniMaxRaw) []catalog.Model {
	names := map[string]string{}
	var order []string
	for _, m := range append(append([]MiniMaxRaw{}, openai...), anthropic...) {
		if _, seen := names[m.ID]; !seen {
			order = append(order, m.ID)
		}
		name := m.DisplayName
		if name == "" {
			if prev, ok := names[m.ID]; ok {
				name = prev
			} else {
				name = m.ID
			}
		}
		names[m.ID] = name
	}
	if len(names) == 0 {
		return nil
	}
	byID := map[string]int{}
	out := make([]catalog.Model, 0, len(static)+len(order))
	for _, m := range static {
		byID[m.ID] = len(out)
		out = append(out, m)
	}
	for _, id := range order {
		name := names[id]
		if i, ok := byID[id]; ok {
			if name == id && out[i].Name != "" {
				name = out[i].Name
			}
			out[i].ID, out[i].Name = id, name
			continue
		}
		byID[id] = len(out)
		out = append(out, catalog.Model{ID: id, Name: name})
	}
	return out
}
