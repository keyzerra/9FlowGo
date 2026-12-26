package gateway

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"sync"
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
)

// accountModels returns, by provider, the models its account reports.
func (s *ModelsService) accountModels(ctx context.Context, providers []catalog.Provider, conns []*connection.Connection) map[string][]string {
	if s.AccountModels == nil {
		return nil
	}
	account := map[string]string{} // provider → connection id
	for _, healthy := range []bool{true, false} {
		for _, c := range conns {
			if account[c.Provider] == "" && c.Active && s.LiveCatalogs[c.Provider] && (!healthy || c.Status == connection.StatusActive) {
				account[c.Provider] = c.ID
			}
		}
	}
	var first sync.WaitGroup
	for _, p := range providers {
		id := account[p.ID]
		if id == "" {
			continue
		}
		s.liveMu.Lock()
		last, known := s.live[id]
		ttl := accountModelsTTL
		if len(last.ids) == 0 {
			ttl = accountModelsRetry
		}
		busy := s.asking[id]
		due := !busy && (!known || time.Since(last.at) > ttl)
		if due {
			if s.asking == nil {
				s.asking = map[string]bool{}
			}
			s.asking[id] = true
		}
		s.liveMu.Unlock()
		if !due {
			continue
		}
		if !known {
			first.Add(1)
		}
		go func() {
			if !known {
				defer first.Done()
			}
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), accountModelsLimit)
			defer cancel()
			ids, err := s.AccountModels(ctx, id)
			s.liveMu.Lock()
			defer s.liveMu.Unlock()
			delete(s.asking, id)
			if s.live == nil {
				s.live = map[string]liveModels{}
			}
			if err != nil {
				ids = s.live[id].ids // keep the previous list
			}
			s.live[id] = liveModels{ids, time.Now()}
		}()
	}
	answered := make(chan struct{})
	go func() { first.Wait(); close(answered) }()
	select {
	case <-answered:
	case <-time.After(accountModelsWait):
	case <-ctx.Done():
	}
	out := map[string][]string{}
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	for provider, id := range account {
		out[provider] = s.live[id].ids
	}
	return out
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
		id = strings.TrimPrefix(strings.TrimPrefix(id, p.Alias+"/"), p.ID+"/")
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
