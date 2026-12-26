// Package modelcatalog syncs model capabilities and list prices from
// models.dev (from 9router src/lib/modelCatalog/sync.js). The sync runs only
// when the operator asks for it; the slimmed result is kept in the data dir.
package modelcatalog

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

// URL is the models.dev catalog.
const URL = "https://models.dev/api.json"

// providerAliases maps local provider ids to models.dev ids.
var providerAliases = map[string]string{
	"glm": "zai", "glm-cn": "zhipuai", "anthropic": "anthropic", "gemini": "google", "kimi": "moonshotai",
	"cloudflare-ai": "cloudflare-workers-ai", "volcengine-ark": "volcengine", "tencent": "tencent",
}

type entry struct {
	Vision    bool           `json:"v,omitempty"`
	Reasoning bool           `json:"r,omitempty"`
	Context   int64          `json:"c,omitempty"`
	Output    int64          `json:"o,omitempty"`
	Price     *usage.Pricing `json:"p,omitempty"`
}

type file struct {
	SyncedAt time.Time                   `json:"syncedAt"`
	Models   map[string]map[string]entry `json:"models"` // models.dev provider → model base id → entry
}

// Store holds the synced catalog.
type Store struct {
	Path   string
	Client *http.Client
	URL    string // default URL

	mu      sync.RWMutex
	data    *file
	running bool
	lastErr string
	last    time.Time
}

// Load reads a previous sync from disk (missing file is fine).
func (s *Store) Load() {
	b, err := os.ReadFile(s.Path)
	if err != nil {
		return
	}
	var f file
	if json.Unmarshal(b, &f) == nil {
		s.mu.Lock()
		s.data, s.last = &f, f.SyncedAt
		s.mu.Unlock()
	}
}

// State reports the sync state for the dashboard.
func (s *Store) State() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := map[string]any{"running": s.running, "lastSync": nil, "lastError": nil, "url": s.url(), "file": s.Path, "catalog": nil,
		"lastResult": nil, "intervalMs": syncEvery.Milliseconds()}
	if !s.last.IsZero() {
		out["lastSync"] = s.last
	}
	if s.lastErr != "" {
		out["lastError"] = s.lastErr
	}
	if s.data != nil {
		n := 0
		for _, ms := range s.data.Models {
			n += len(ms)
		}
		out["catalog"] = map[string]any{"syncedAt": s.data.SyncedAt, "models": n, "providers": len(s.data.Models)}
	}
	return out
}

func (s *Store) url() string {
	if s.URL != "" {
		return s.URL
	}
	return URL
}

func baseID(id string) string {
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	id = strings.ToLower(id)
	if i := strings.Index(id, ":"); i >= 0 {
		id = id[:i]
	}
	return id
}

// syncEvery is how often Run refreshes the catalog.
const syncEvery = 24 * time.Hour

// Run keeps the catalog at most a day old until ctx ends. A failed download is
// retried after an hour.
func (s *Store) Run(ctx context.Context) {
	for {
		s.mu.RLock()
		wait := time.Duration(0)
		if s.data != nil {
			wait = syncEvery - time.Since(s.data.SyncedAt)
		}
		s.mu.RUnlock()
		if wait <= 0 {
			if _, err := s.Sync(ctx); err != nil {
				wait = time.Hour
			} else {
				wait = syncEvery
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// Sync downloads and stores the catalog.
func (s *Store) Sync(ctx context.Context) (map[string]any, error) {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return nil, fmt.Errorf("sync in progress")
	}
	s.running = true
	s.mu.Unlock()
	f, err := s.fetch(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running = false
	if err != nil {
		s.lastErr = err.Error()
		return nil, err
	}
	b, _ := json.Marshal(f)
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err == nil {
		tmp := s.Path + ".tmp"
		if err := os.WriteFile(tmp, b, 0o600); err == nil {
			err = os.Rename(tmp, s.Path)
		}
	}
	s.data, s.last, s.lastErr = f, f.SyncedAt, ""
	n := 0
	for _, ms := range f.Models {
		n += len(ms)
	}
	return map[string]any{"providers": len(f.Models), "models": n, "syncedAt": f.SyncedAt}, nil
}

func (s *Store) fetch(ctx context.Context) (*file, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	c := s.Client
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("models.dev returned HTTP %d", resp.StatusCode)
	}
	var raw map[string]struct {
		Models map[string]struct {
			Reasoning  bool `json:"reasoning"`
			Modalities struct {
				Input []string `json:"input"`
			} `json:"modalities"`
			Limit struct {
				Context float64 `json:"context"`
				Output  float64 `json:"output"`
			} `json:"limit"`
			Cost *struct {
				Input      *float64 `json:"input"`
				Output     *float64 `json:"output"`
				CacheRead  *float64 `json:"cache_read"`
				CacheWrite *float64 `json:"cache_write"`
			} `json:"cost"`
		} `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&raw); err != nil {
		return nil, fmt.Errorf("invalid catalog: %v", err)
	}
	f := &file{SyncedAt: time.Now().UTC(), Models: map[string]map[string]entry{}}
	for pid, p := range raw {
		ms := map[string]entry{}
		for mid, m := range p.Models {
			e := entry{Reasoning: m.Reasoning, Context: int64(m.Limit.Context), Output: int64(m.Limit.Output)}
			for _, in := range m.Modalities.Input {
				if in == "image" {
					e.Vision = true
				}
			}
			if c := m.Cost; c != nil && c.Input != nil && c.Output != nil {
				pr := usage.Pricing{Input: *c.Input, Output: *c.Output}
				if c.CacheRead != nil {
					pr.CacheRead = *c.CacheRead
				}
				if c.CacheWrite != nil {
					pr.CacheWrite = *c.CacheWrite
				}
				e.Price = &pr
			}
			if _, dup := ms[baseID(mid)]; !dup {
				ms[baseID(mid)] = e
			}
		}
		f.Models[pid] = ms
	}
	return f, nil
}

func (s *Store) lookup(provider, model string) (entry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.data == nil {
		return entry{}, false
	}
	for _, pid := range []string{provider, providerAliases[provider]} {
		if pid == "" {
			continue
		}
		if e, ok := s.data.Models[pid][baseID(model)]; ok {
			return e, true
		}
	}
	return entry{}, false
}

// Pricing wraps a pricing repository: operator prices first, then the
// synced list price.
type Pricing struct {
	port.PricingRepository
	Store *Store
}

func (p Pricing) Get(ctx context.Context, provider, model string) (usage.Pricing, bool, error) {
	pr, ok, err := p.PricingRepository.Get(ctx, provider, model)
	if ok || err != nil {
		return pr, ok, err
	}
	// A hand-written gateway price beats the synced list price; the static
	// tables are the last resort.
	if d, found := builtinPrices.Providers[provider][model]; found {
		return d.pricing(), true, nil
	}
	if freeModel(model) {
		return usage.Pricing{}, true, nil
	}
	if e, found := p.Store.lookup(provider, model); found && e.Price != nil {
		return *e.Price, true, nil
	}
	if d, found := defaultPrice(model); found {
		return d.pricing(), true, nil
	}
	return pr, false, nil
}
