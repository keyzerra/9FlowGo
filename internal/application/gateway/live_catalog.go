package gateway

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// An account's own model list is kept for a day; one that could not be read is
// asked again after a while. The first listing waits a moment for the answers,
// later ones are served from memory while a stale list is renewed behind them.
const (
	accountModelsTTL   = 24 * time.Hour
	accountModelsRetry = 30 * time.Minute
	accountModelsWait  = 4 * time.Second
	accountModelsLimit = 20 * time.Second
	publicList         = "public:" // in place of a connection id
)

// accountModels returns, by provider, the models its account reports.
func (s *ModelsService) accountModels(ctx context.Context, providers []catalog.Provider, conns []*connection.Connection) map[string][]map[string]any {
	if s.AccountModels == nil && s.Public == nil {
		return nil
	}
	account := map[string]string{} // provider → connection id
	for _, healthy := range []bool{true, false} {
		for _, c := range conns {
			if account[c.Provider] == "" && c.Active && s.AccountModels != nil && s.LiveCatalogs[c.Provider] && (!healthy || c.Status == connection.StatusActive) {
				account[c.Provider] = c.ID
			}
		}
	}
	if s.Public != nil {
		for _, p := range providers {
			if account[p.ID] == "" && s.PublicCatalogs[p.ID] {
				account[p.ID] = publicList + p.ID
			}
		}
	}
	var first []chan struct{} // closed when an account has answered for the first time
	for _, p := range providers {
		id := account[p.ID]
		if id == "" {
			continue
		}
		s.liveMu.Lock()
		last, known := s.live[id]
		ttl := accountModelsTTL
		if len(last.rows) == 0 {
			ttl = accountModelsRetry
		}
		asked := s.asking[id]
		due := asked == nil && (!known || time.Since(last.at) > ttl)
		if due {
			if s.asking == nil {
				s.asking = map[string]chan struct{}{}
			}
			asked = make(chan struct{})
			s.asking[id] = asked
		}
		s.liveMu.Unlock()
		if !known {
			first = append(first, asked)
		}
		if !due {
			continue
		}
		go func() {
			defer close(asked)
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), accountModelsLimit)
			defer cancel()
			var rows []map[string]any
			var err error
			if provider, ok := strings.CutPrefix(id, publicList); ok {
				rows, err = s.Public(ctx, provider)
			} else {
				rows, err = s.AccountModels(ctx, id)
			}
			s.liveMu.Lock()
			defer s.liveMu.Unlock()
			delete(s.asking, id)
			if s.live == nil {
				s.live = map[string]liveModels{}
			}
			if err != nil {
				rows = s.live[id].rows // keep the previous list
			}
			s.live[id] = liveModels{rows: rows, at: time.Now()}
		}()
	}
	late := time.After(accountModelsWait)
wait:
	for _, answered := range first {
		select {
		case <-answered:
		case <-late:
			break wait
		case <-ctx.Done():
			break wait
		}
	}
	out := map[string][]map[string]any{}
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	for provider, id := range account {
		out[provider] = s.live[id].rows
	}
	return out
}

// Remember keeps a list an account has just reported, so that the pickers show
// what the provider's page shows.
func (s *ModelsService) Remember(connID, provider string, models any) {
	list, _ := models.([]any)
	if !s.LiveCatalogs[provider] || len(list) == 0 {
		return
	}
	rows := make([]map[string]any, 0, len(list))
	for _, it := range list {
		if m := asMap(it); rowID(m) != "" {
			rows = append(rows, maps.Clone(m)) // the caller goes on with its own
		}
	}
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	if s.live == nil {
		s.live = map[string]liveModels{}
	}
	s.live[connID] = liveModels{rows: rows, at: time.Now()}
	s.disablePaidRows(connID, provider, rows)
}

// disablePaidRows switches off the models a list marks as belonging to a paid
// plan, once per connection: the plan is a property of the account, so a user
// who turns one back on keeps it on until the plan changes. A provider that
// does not say which tier a model is on is left alone.
func (s *ModelsService) disablePaidRows(connID, provider string, rows []map[string]any) {
	// Agentastic only: its list answers with models the account's plan does not
	// cover, and nothing else reports a tier this way.
	if provider != "agentastic" || s.Resolver == nil || s.Resolver.Prefs == nil {
		return
	}
	var paid []string
	for _, m := range rows {
		tier, _ := m["access_tier"].(string)
		off, okOff := m["accessible"].(bool)
		if (tier != "" && tier != "free") || (okOff && !off) {
			if id, _ := m["id"].(string); id != "" {
				paid = append(paid, id)
			}
		}
	}
	if len(paid) == 0 {
		return
	}
	// Claim the provider first: two listings at once must not write twice.
	s.paidMu.Lock()
	if s.paidHidden == nil {
		s.paidHidden = map[string]bool{}
	}
	if s.paidHidden[provider] {
		s.paidMu.Unlock()
		return
	}
	s.paidHidden[provider] = true
	s.paidMu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = s.Resolver.Prefs.Disable(ctx, provider, paid)
	}()
}

// AccountCatalogs returns, by provider, the models its account reports in the
// form the dashboard's model pickers read. A provider that did not answer is
// left out: the pickers then show the built-in list (9router
// catalogModelsByProvider in src/shared/utils/selectableModels.js).
func (s *ModelsService) AccountCatalogs(ctx context.Context) (map[string][]any, error) {
	conns, err := s.Connections.List(ctx)
	if err != nil {
		return nil, err
	}
	providers := s.Resolver.Catalog.List()
	reported := s.accountModels(ctx, providers, conns)
	out := map[string][]any{}
	for _, p := range providers {
		rows := reported[p.ID]
		if len(rows) == 0 {
			continue
		}
		byID := map[string]map[string]any{}
		for _, r := range rows {
			byID[bareID(p, rowID(r))] = r
		}
		for _, m := range mergeLive(p, rowIDs(rows)) {
			row := byID[m.ID]
			name, _ := row["name"].(string)
			kind, _ := row["kind"].(string)
			it := map[string]any{"id": m.ID, "name": firstNonEmpty(name, m.Name, m.ID)}
			if kind = firstNonEmpty(m.Kind, kind); kind != "" {
				it["kind"] = kind
			}
			if n, ok := row["context_length"].(float64); ok && n > 0 {
				it["contextLength"] = n
			}
			// Nothing else: providers use names such as "type" in their own way.
			for _, k := range []string{"freeTier", "contextLength", "maxTokens", "isVL", "isReasoning", "thinking_levels"} {
				if v, ok := row[k]; ok {
					it[k] = v
				}
			}
			out[p.ID] = append(out[p.ID], it)
		}
	}
	return out, nil
}

func rowID(row map[string]any) string { id, _ := row["id"].(string); return id }

func rowIDs(rows []map[string]any) []string {
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, rowID(r))
	}
	return ids
}

// bareID is a reported id without the provider in front.
func bareID(p catalog.Provider, id string) string {
	return strings.TrimPrefix(strings.TrimPrefix(id, p.Alias+"/"), p.ID+"/")
}

var (
	embedID = regexp.MustCompile(`(?i)embed`)
	voiceID = regexp.MustCompile(`(?i)tts|speech|audio|voice`)
	imageID = regexp.MustCompile(`(?i)image|imagen|dall-?e|flux|sdxl|sd-|stable-diffusion`)
)

// kindOfID guesses what a model the catalog does not know is for.
func kindOfID(id string) string {
	switch {
	case embedID.MatchString(id):
		return "embedding"
	case voiceID.MatchString(id):
		return "tts"
	case imageID.MatchString(id):
		return "image"
	}
	return ""
}

// mergeLive puts an account's models in place of the built-in chat models. Kept
// from the catalog: media models, and variants of a model the account has.
func mergeLive(p catalog.Provider, reported []string) []catalog.Model {
	builtin, ids := p.Models, make([]string, 0, len(reported))
	for _, id := range reported {
		id = bareID(p, id)
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	known := map[string]catalog.Model{}
	for _, m := range builtin {
		known[m.ID] = m
	}
	var out []catalog.Model
	for _, id := range ids {
		m, ok := known[id]
		if !ok {
			m = catalog.Model{ID: id, Kind: kindOfID(id)}
		}
		out = append(out, m)
	}
	for _, m := range builtin {
		if slices.Contains(ids, m.ID) {
			continue
		}
		base := m.Upstream
		if base == "" {
			base = strings.TrimSuffix(m.ID, "[1m]")
		}
		if m.Kind != "" || (base != m.ID && slices.Contains(ids, base)) {
			out = append(out, m)
		}
	}
	return out
}
