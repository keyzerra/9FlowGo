package catalog

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// What the 9router registry declares beyond the provider tables here: more
// aliases, headers, models and upstream model ids.
//
//go:embed registry_overlay.json
var overlayJSON []byte

type overlayEntry struct {
	// Alias is the short name the dashboard writes in model strings and in the
	// lists of custom and disabled models.
	Alias       string            `json:"alias"`
	Names       map[string]string `json:"names"`
	Aliases     []string          `json:"aliases"`
	Headers     map[string]string `json:"headers"`
	Hidden      bool              `json:"hidden"`
	ForceStream bool              `json:"forceStream"`
	BaseURL     string            `json:"baseUrl"`
	Format      string            `json:"format"`
	Upstream    map[string]string `json:"upstream"`
	Models      []struct {
		ID           string   `json:"id"`
		Name         string   `json:"name"`
		Kind         string   `json:"kind"`
		Upstream     string   `json:"upstream"`
		TargetFormat string   `json:"targetFormat"`
		Strip        []string `json:"strip"`
		Params       []string `json:"params"`
	} `json:"models"`
}

func applyOverlay(ps []catalog.Provider) ([]catalog.Provider, error) {
	var all map[string]overlayEntry
	if err := json.Unmarshal(overlayJSON, &all); err != nil {
		return nil, fmt.Errorf("parse registry_overlay.json: %w", err)
	}
	taken := map[string]bool{}
	for _, p := range ps {
		for _, t := range p.Lookups() {
			taken[t] = true
		}
	}
	for i := range ps {
		p := &ps[i]
		e, ok := all[p.ID]
		if !ok {
			continue
		}
		if e.Alias != "" && e.Alias != p.Alias {
			if p.Alias != "" && p.Alias != p.ID {
				p.Aliases = append(slices.Clip(p.Aliases), p.Alias)
			}
			p.Alias, taken[e.Alias] = e.Alias, true
			p.Aliases = slices.DeleteFunc(slices.Clone(p.Aliases), func(a string) bool { return a == e.Alias })
		}
		for _, a := range e.Aliases {
			if !taken[a] {
				p.Aliases, taken[a] = append(slices.Clip(p.Aliases), a), true
			}
		}
		if len(e.Headers) > 0 {
			h := map[string]string{}
			for k, v := range e.Headers {
				h[k] = v
			}
			for k, v := range p.Headers {
				h[k] = v
			}
			p.Headers = h
		}
		p.Hidden = p.Hidden || e.Hidden
		p.ForceStream = p.ForceStream || e.ForceStream
		if p.BaseURL == "" && e.BaseURL != "" {
			p.BaseURL, p.Format = e.BaseURL, shared.Format(e.Format)
		}
		models := slices.Clone(p.Models)
		for j := range models {
			if u := e.Upstream[models[j].ID]; u != "" {
				models[j].Upstream = u
			}
			if n := e.Names[models[j].ID]; n != "" {
				models[j].Name = n
			}
		}
		for _, m := range e.Models {
			models = append(models, catalog.Model{ID: m.ID, Name: m.Name, Kind: m.Kind, Upstream: m.Upstream,
				TargetFormat: shared.Format(m.TargetFormat), Strip: m.Strip, Params: m.Params})
		}
		p.Models = models
	}
	return ps, nil
}
