package management

import (
	"context"
	"regexp"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// Combo presets (from 9router src/lib/comboPresets.js and
// src/app/api/combos/presets): one single-model combo per chat model of a
// provider, named after the model id, so a client that sends bare model
// ids (Cursor, Claude Code) is routed to that provider.

var presetName = regexp.MustCompile(`^[a-zA-Z0-9_.\-]+$`)

// presetSources maps the sources to provider ids/aliases.
var presetSources = map[string][]string{"cursor": {"cu", "cursor"}, "claude": {"cc", "claude", "claude-code"}}

// claudeAliases are the bare names Claude Code sends besides model ids
// (cliTools.js defaultModels and CLAUDE_EXTRA_ALIAS_TARGETS).
var claudeAliases = [][2]string{
	{"fable", "cc/claude-fable-5"}, {"opus", "cc/claude-opus-5"}, {"sonnet", "cc/claude-sonnet-5"},
	{"haiku", "cc/claude-haiku-4-5-20251001"}, {"default", "cc/claude-sonnet-5"}, {"opusplan", "cc/claude-opus-5"},
}

// PresetItem is one combo a preset would create.
type PresetItem struct {
	Name   string   `json:"name"`
	Models []string `json:"models"`
	Exists bool     `json:"exists"`
}

// PresetProvider finds a provider by id or alias.
type PresetProvider interface {
	Provider(ctx context.Context, token string) (catalog.Provider, bool, error)
}

// PresetItems lists the preset for source ("cursor" or "claude").
func (s *ComboService) PresetItems(ctx context.Context, providers PresetProvider, source string) ([]PresetItem, error) {
	cands := presetSources[source]
	if cands == nil {
		return nil, invalid("source must be 'cursor' or 'claude'")
	}
	var p catalog.Provider
	found := false
	for _, c := range cands {
		pp, ok, err := providers.Provider(ctx, c)
		if err != nil {
			return nil, err
		}
		if ok {
			p, found = pp, true
			break
		}
	}
	if !found {
		return nil, invalid("provider for preset %q is not available", source)
	}
	existing := map[string]bool{}
	combos, err := s.Repo.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range combos {
		existing[c.Name] = true
	}
	alias := p.Alias
	if alias == "" {
		alias = p.ID
	}
	seen := map[string]bool{}
	out := []PresetItem{}
	// Cursor prefers the account's live catalog over the static registry.
	if source == "cursor" && s.Connections != nil && s.CursorCatalog != nil {
		if conns, err := s.Connections.ListByProvider(ctx, "cursor"); err == nil {
			for _, conn := range conns {
				if !conn.Active {
					continue
				}
				if live := s.CursorCatalog.Models(ctx, conn, false); len(live) > 0 {
					for _, m := range live {
						if !presetName.MatchString(m.ID) || seen[m.ID] {
							continue
						}
						seen[m.ID] = true
						out = append(out, PresetItem{Name: m.ID, Models: []string{alias + "/" + m.ID}, Exists: existing[m.ID]})
					}
					return out, nil
				}
				break
			}
		}
	}
	for _, m := range p.Models {
		if m.Kind != "" || !presetName.MatchString(m.ID) || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		out = append(out, PresetItem{Name: m.ID, Models: []string{alias + "/" + m.ID}, Exists: existing[m.ID]})
	}
	if source == "claude" {
		for _, a := range claudeAliases {
			if !seen[a[0]] {
				out = append(out, PresetItem{Name: a[0], Models: []string{a[1]}, Exists: existing[a[0]]})
			}
		}
	}
	return out, nil
}

// ApplyPreset creates the preset combos that do not exist yet.
func (s *ComboService) ApplyPreset(ctx context.Context, providers PresetProvider, source string) (created []any, skipped []string, err error) {
	items, err := s.PresetItems(ctx, providers, source)
	if err != nil {
		return nil, nil, err
	}
	created, skipped = []any{}, []string{}
	for _, it := range items {
		if it.Exists {
			skipped = append(skipped, it.Name)
			continue
		}
		c, err := s.Create(ctx, ComboInput{Name: it.Name, Models: it.Models})
		if err != nil {
			skipped = append(skipped, it.Name)
			continue
		}
		created = append(created, c)
	}
	return created, skipped, nil
}
