package gateway

import (
	"context"
	"maps"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// ModelInfo is one entry of /v1/models.
type ModelInfo struct {
	ID      string
	OwnedBy string
	Kind    string // only for /v1/models/{kind} (e.g. "webSearch")
	// Caps are the model's capabilities and Thinking its reasoning levels, when known.
	Caps     map[string]any
	Thinking []string
}

// ModelKinds maps /v1/models/{kind} slugs to catalog model kinds.
var ModelKinds = map[string][]string{
	"image": {"image"}, "tts": {"tts"}, "stt": {"stt"}, "embedding": {"embedding"}, "video": {"video"},
	"image-to-text": {"imageToText"}, "web": {"webSearch", "webFetch"},
}

// kindCaps are the capabilities of a media model (9router
// SERVICE_KIND_CAPABILITIES in open-sse/providers/capabilities.js).
var kindCaps = map[string]map[string]any{
	"imageToText": {"vision": true}, "image": {"imageOutput": true}, "stt": {"audioInput": true},
	"tts": {"audioOutput": true}, "embedding": {"tools": false},
}

// ModelsService lists the models a client can call: combos, aliases and the
// models of every provider that has at least one active connection (or needs none).
type ModelsService struct {
	Resolver    *Resolver
	Connections port.ConnectionRepository
	// Caps and Levels describe models (optional).
	Caps   CapsLookup
	Levels func(provider, model string, caps map[string]any) []string
	// Live lists the models of a custom node by asking it, through one of its
	// connections (optional).
	Live func(ctx context.Context, connID string) ([]string, error)

	// LiveCatalogs are the built-in providers whose accounts are asked for
	// their models too, with AccountModels (optional).
	LiveCatalogs  map[string]bool
	AccountModels func(ctx context.Context, connID string) ([]map[string]any, error)

	// Public lists the models a provider serves without an account, for those in
	// PublicCatalogs (optional).
	Public         func(ctx context.Context, provider string) ([]map[string]any, error)
	PublicCatalogs map[string]bool

	// Installed reports whether a provider that is a program is there (optional).
	Installed func(provider string) bool

	liveMu sync.Mutex
	live   map[string]liveModels    // by connection id
	asking map[string]chan struct{} // closed with the answer
	// paidHidden remembers a provider whose plan-bound models were already
	// switched off, so the answer is not written again on every listing.
	paidMu     sync.Mutex
	paidHidden map[string]bool
}

type liveModels struct {
	ids  []string         // of a custom node
	rows []map[string]any // of an account
	at   time.Time
}

const (
	liveModelsTTL     = time.Minute
	liveModelsTimeout = 5 * time.Second
)

// localServers need no key, but a server of the user's own: nobody has one
// unless they added it.
var localServers = map[string]bool{"ollama-local": true, "comfyui": true, "sdwebui": true, "coqui": true, "tortoise": true, "searxng": true}

// needsNothing: p answers without an account or anything to set up, so its
// models are listed for everyone.
func (s *ModelsService) needsNothing(p catalog.Provider) bool {
	if p.Executor == catalog.ExecutorDevinCLI {
		return s.Installed != nil && s.Installed(p.ID)
	}
	// A hidden one no longer works: MiMo ended its free service.
	return p.NoAuth && !p.Hidden && !localServers[p.ID]
}

// liveIDs returns the models of a node, from the last minute's answer if any.
// A node that does not answer lists nothing (or its previous models).
func (s *ModelsService) liveIDs(ctx context.Context, connID string) []string {
	if s.Live == nil {
		return nil
	}
	s.liveMu.Lock()
	last, ok := s.live[connID]
	s.liveMu.Unlock()
	if ok && time.Since(last.at) < liveModelsTTL {
		return last.ids
	}
	ctx, cancel := context.WithTimeout(ctx, liveModelsTimeout)
	defer cancel()
	ids, err := s.Live(ctx, connID)
	if err != nil {
		return last.ids
	}
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	if s.live == nil {
		s.live = map[string]liveModels{}
	}
	s.live[connID] = liveModels{ids: ids, at: time.Now()}
	return ids
}

// info describes one chat model of p.
func (s *ModelsService) info(p catalog.Provider, model string) ModelInfo {
	prefix := firstNonEmpty(p.Alias, p.ID)
	mi := ModelInfo{ID: prefix + "/" + model, OwnedBy: prefix}
	if s.Caps != nil {
		mi.Caps = s.Caps.Caps(p.ID, model)
		if s.Levels != nil {
			id := p.ID
			if p.Custom && p.Format != shared.FormatClaude {
				id = "openai-compatible-" + p.ID
			}
			mi.Thinking = s.Levels(id, model, mi.Caps)
		}
	}
	return mi
}

// comboCaps merges the members' capabilities: any member's input kinds, tools
// only when all have them, the first member's reasoning, the smallest context
// and the largest output.
func (s *ModelsService) comboCaps(ctx context.Context, members []string, depth int) map[string]any {
	if s.Caps == nil || depth > 6 {
		return nil
	}
	var out map[string]any
	for _, m := range members {
		var caps map[string]any
		if cb, err := s.Resolver.Combo(ctx, m); err == nil && cb != nil {
			caps = s.comboCaps(ctx, cb.Models, depth+1)
		} else if ref, p, err := s.Resolver.ModelRef(ctx, m); err == nil {
			caps = s.Caps.Caps(p.ID, ref.Model)
		}
		if caps == nil {
			continue
		}
		if out == nil {
			out = maps.Clone(caps)
			continue
		}
		for _, k := range []string{"vision", "pdf", "audioInput", "videoInput", "imageOutput", "audioOutput", "search"} {
			if caps[k] == true {
				out[k] = true
			}
		}
		if caps["tools"] != true {
			out["tools"] = false
		}
		if a, b := capNumber(caps["contextWindow"]), capNumber(out["contextWindow"]); a > 0 && (b == 0 || a < b) {
			out["contextWindow"] = a
		}
		if a := capNumber(caps["maxOutput"]); a > capNumber(out["maxOutput"]) {
			out["maxOutput"] = a
		}
	}
	return out
}

// capNumber reads a token limit: tables hold float64, live catalogs integers.
func capNumber(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	}
	return 0
}

// isDisabled reports whether id, or every model ("*"), of p is switched off.
func isDisabled(disabled map[string]bool, p catalog.Provider, id string) bool {
	for _, name := range p.Lookups() {
		if disabled[name+"/"+id] || disabled[name+"/*"] {
			return true
		}
	}
	return false
}

// ListKind lists models of the given kinds (see ModelKinds) on providers
// with an active connection (or none needed). Web entries are the
// provider-only ids "{provider}/search" and "{provider}/fetch".
func (s *ModelsService) ListKind(ctx context.Context, kinds []string) ([]ModelInfo, error) {
	want := map[string]bool{}
	for _, k := range kinds {
		want[k] = true
	}
	conns, err := s.Connections.List(ctx)
	if err != nil {
		return nil, err
	}
	connected := map[string]bool{}
	for _, c := range conns {
		if c.Active {
			connected[c.Provider] = true
		}
	}
	var custom []catalog.CustomModel
	disabled := map[string]bool{}
	if s.Resolver.Prefs != nil {
		if custom, err = s.Resolver.Prefs.CustomModels(ctx); err != nil {
			return nil, err
		}
		d, err := s.Resolver.Prefs.Disabled(ctx)
		if err != nil {
			return nil, err
		}
		for prov, ids := range d {
			for _, id := range ids {
				disabled[prov+"/"+id] = true
			}
		}
	}
	out := []ModelInfo{}
	// Combos first, filtered by kind; web combos expose their kind.
	combos, err := s.Resolver.Combos.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range combos {
		if c.LLM() || !want[c.Kind] {
			continue
		}
		mi := ModelInfo{ID: c.Name, OwnedBy: "combo"}
		if c.Kind == "webSearch" || c.Kind == "webFetch" {
			mi.Kind = c.Kind
		}
		out = append(out, mi)
	}
	for _, p := range s.Resolver.Catalog.List() {
		if !connected[p.ID] && !s.needsNothing(p) {
			continue
		}
		prefix := firstNonEmpty(p.Alias, p.ID)
		if want["webSearch"] {
			if _, ok := p.Media[catalog.MediaSearch]; ok {
				out = append(out, ModelInfo{ID: prefix + "/search", OwnedBy: prefix, Kind: "webSearch"})
			}
		}
		if want["webFetch"] {
			if _, ok := p.Media[catalog.MediaFetch]; ok {
				out = append(out, ModelInfo{ID: prefix + "/fetch", OwnedBy: prefix, Kind: "webFetch"})
			}
		}
		for _, m := range p.WithCustom(custom).Models {
			if m.Kind == "" || !want[m.Kind] || isDisabled(disabled, p, m.ID) {
				continue
			}
			out = append(out, ModelInfo{ID: prefix + "/" + m.ID, OwnedBy: prefix, Kind: m.Kind, Caps: kindCaps[m.Kind]})
		}
	}
	return out, nil
}

func (s *ModelsService) List(ctx context.Context) ([]ModelInfo, error) {
	var out []ModelInfo
	combos, err := s.Resolver.Combos.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range combos {
		if !c.LLM() {
			continue // media combos are listed under /v1/models/{kind}
		}
		out = append(out, ModelInfo{ID: c.Name, OwnedBy: "combo", Caps: s.comboCaps(ctx, c.Models, 0)})
	}
	if s.Resolver.Injections != nil {
		injections, err := s.Resolver.Injections.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, i := range injections {
			if !i.Global() && i.Enabled {
				out = append(out, ModelInfo{ID: i.Name, OwnedBy: "injection", Caps: s.comboCaps(ctx, []string{i.Model}, 0)})
			}
		}
	}
	aliases, err := s.Resolver.Aliases.List(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(aliases))
	for a := range aliases {
		names = append(names, a)
	}
	sort.Strings(names)
	for _, a := range names {
		out = append(out, ModelInfo{ID: a, OwnedBy: "alias"})
	}

	conns, err := s.Connections.List(ctx)
	if err != nil {
		return nil, err
	}
	connected := map[string]bool{}
	for _, c := range conns {
		if c.Active {
			connected[c.Provider] = true
		}
	}
	disabled := map[string]bool{}
	var custom []catalog.CustomModel
	if s.Resolver.Prefs != nil {
		d, err := s.Resolver.Prefs.Disabled(ctx)
		if err != nil {
			return nil, err
		}
		for prov, ids := range d {
			for _, id := range ids {
				disabled[prov+"/"+id] = true
			}
		}
		if custom, err = s.Resolver.Prefs.CustomModels(ctx); err != nil {
			return nil, err
		}
	}
	providers := s.Resolver.Catalog.List()
	fromAccount := s.accountModels(ctx, providers, conns)
	for _, p := range providers {
		if !connected[p.ID] && !s.needsNothing(p) {
			continue
		}
		if rows := fromAccount[p.ID]; len(rows) > 0 {
			p.Models = mergeLive(p, rowIDs(rows))
		}
		for _, m := range p.WithCustom(custom).Models {
			if m.Kind != "" || isDisabled(disabled, p, m.ID) {
				continue
			}
			out = append(out, s.info(p, m.ID))
		}
	}
	nodes, err := s.Resolver.Nodes.List(ctx)
	if err != nil {
		return nil, err
	}
	perNode := make([][]ModelInfo, len(nodes))
	var wg sync.WaitGroup
	for i, n := range nodes {
		p := n.ToProvider()
		if !connected[p.ID] || n.Embedding() || disabled[p.ID+"/*"] {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			var ids []string
			for _, c := range conns {
				if c.Active && c.Provider == p.ID {
					ids = s.liveIDs(ctx, c.ID)
					break
				}
			}
			for _, m := range p.WithCustom(custom).Models {
				if m.Kind == "" {
					ids = append(slices.Clip(ids), m.ID)
				}
			}
			seen := map[string]bool{}
			for _, id := range ids {
				if id == "" || seen[id] || disabled[p.ID+"/"+id] {
					continue
				}
				seen[id] = true
				perNode[i] = append(perNode[i], s.info(p, id))
			}
		}()
	}
	wg.Wait()
	for _, ms := range perNode {
		out = append(out, ms...)
	}
	return out, nil
}
