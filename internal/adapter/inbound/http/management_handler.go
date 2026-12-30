package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/management"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/access"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/settings"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

func (s *Server) registerManagement(mux *http.ServeMux) {
	// Catalog
	// The provider catalog. /api/providers itself lists
	// connections in the 9router shape (providers_compat.go).
	mux.HandleFunc("GET /api/catalog/providers", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.Catalog.ListJSON())
	})
	if s.Connections != nil {
		s.registerProvidersCompat(mux)
	}

	// Connections
	mux.HandleFunc("GET /api/connections", func(w http.ResponseWriter, r *http.Request) {
		cs, err := s.Connections.List(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		out := make([]connectionDTO, 0, len(cs))
		for _, c := range cs {
			out = append(out, toConnectionDTO(c))
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("POST /api/connections", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Provider string            `json:"provider"`
			Name     string            `json:"name"`
			APIKey   string            `json:"apiKey"`
			Priority int               `json:"priority"`
			Options  map[string]string `json:"options"`
		}
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		c, err := s.Connections.Create(r.Context(), management.CreateConnectionInput{
			Provider: in.Provider, Name: in.Name, APIKey: in.APIKey, Priority: in.Priority, Options: in.Options,
		})
		respond(w, http.StatusCreated, c, err, toConnectionDTO)
	})
	mux.HandleFunc("PATCH /api/connections/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name     *string           `json:"name"`
			APIKey   *string           `json:"apiKey"`
			Priority *int              `json:"priority"`
			Active   *bool             `json:"isActive"`
			Options  map[string]string `json:"options"`
		}
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		c, err := s.Connections.Update(r.Context(), r.PathValue("id"), management.UpdateConnectionInput(in))
		respond(w, http.StatusOK, c, err, toConnectionDTO)
	})
	mux.HandleFunc("POST /api/connections/{id}/reset", func(w http.ResponseWriter, r *http.Request) {
		c, err := s.Connections.ResetLocks(r.Context(), r.PathValue("id"))
		respond(w, http.StatusOK, c, err, toConnectionDTO)
	})
	mux.HandleFunc("DELETE /api/connections/{id}", func(w http.ResponseWriter, r *http.Request) {
		deleted(w, s.Connections.Delete(r.Context(), r.PathValue("id")))
	})

	// Combos
	// Combos and GET/PUT/DELETE /api/models/alias in the 9router shape
	// (combos_compat.go); PUT/DELETE /api/models/alias/{alias} stay for API clients.
	s.registerCombosCompat(mux)
	mux.HandleFunc("PUT /api/models/alias/{alias}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Target string `json:"target"`
		}
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		if err := s.Aliases.Set(r.Context(), r.PathValue("alias"), in.Target); err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"alias": r.PathValue("alias"), "target": in.Target})
	})
	mux.HandleFunc("DELETE /api/models/alias/{alias}", func(w http.ResponseWriter, r *http.Request) {
		deleted(w, s.Aliases.Delete(r.Context(), r.PathValue("alias")))
	})

	// Provider nodes in the 9router shape (nodes_compat.go).
	s.registerNodesCompat(mux)

	// API keys: GET/POST /api/keys and /api/keys/{id} in the 9router shape
	// (keys_compat.go); PATCH /api/keys/{id} stays for API clients.
	s.registerKeysCompat(mux)
	mux.HandleFunc("PATCH /api/keys/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name       *string   `json:"name"`
			Active     *bool     `json:"isActive"`
			Restricted *bool     `json:"restricted"`
			Allow      *[]string `json:"allow"`
		}
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		k, err := s.Keys.Update(r.Context(), r.PathValue("id"),
			management.KeyUpdate{Name: in.Name, Active: in.Active, Restricted: in.Restricted, Allow: in.Allow})
		respond(w, http.StatusOK, k, err, func(k *access.APIKey) keyDTO { return toKeyDTO(k, false) })
	})
	// Settings
	mux.HandleFunc("GET /api/settings", func(w http.ResponseWriter, r *http.Request) {
		st, err := s.Settings.Get(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		s.writeSettings(w, r, st) // 9router shape, see settings_compat.go
	})
	mux.HandleFunc("PUT /api/settings", func(w http.ResponseWriter, r *http.Request) {
		var body json.RawMessage
		if err := decode(r, &body); err != nil {
			writeDomainError(w, err)
			return
		}
		s.settingsMu.Lock()
		defer s.settingsMu.Unlock()
		st, err := s.Settings.Get(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		protected := st.MITMSudoEncrypted
		// Decode over the current value: omitted fields keep their setting.
		if err := json.Unmarshal(body, &st); err != nil {
			writeDomainError(w, errors.Join(shared.ErrInvalid, err))
			return
		}
		st.MITMSudoEncrypted = protected // never set from a request
		st, err = s.Settings.Replace(r.Context(), st)
		respondValue(w, http.StatusOK, st, err, settings.Settings.Public)
	})

	// Usage & pricing
	s.registerUsageDetail(mux)
	mux.HandleFunc("GET /api/usage/history", func(w http.ResponseWriter, r *http.Request) {
		// Like 9router, a plain call returns the all-time stats; any filter
		// asks for the records themselves.
		q := r.URL.Query()
		if len(q) == 0 {
			s.usageStats(w, r, "all", "")
			return
		}
		f := port.UsageFilter{Provider: q.Get("provider"), Model: q.Get("model"), APIKeyID: q.Get("apiKeyId")}
		if d, err := time.ParseDuration(q.Get("since")); err == nil {
			f.Since = time.Now().Add(-d)
		}
		recs, err := s.Usage.History(r.Context(), f)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		out := make([]usageDTO, 0, len(recs))
		for _, u := range recs {
			out = append(out, toUsageDTO(u))
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("GET /api/usage/stats", func(w http.ResponseWriter, r *http.Request) {
		// The dashboard asks by ?period=; ?since= keeps the per-model summary
		// list for API clients.
		q := r.URL.Query()
		if !q.Has("since") {
			if period, keyID, ok := usageQuery(w, r); ok {
				s.usageStats(w, r, period, keyID)
			}
			return
		}
		since := 24 * time.Hour
		if d, err := time.ParseDuration(q.Get("since")); err == nil {
			since = d
		}
		st, err := s.Usage.Stats(r.Context(), time.Now().Add(-since))
		respondValue(w, http.StatusOK, st, err, func(v []management.Summary) []management.Summary { return v })
	})
	s.registerPricingCompat(mux)
	mux.HandleFunc("PUT /api/pricing", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Provider   string  `json:"provider"`
			Model      string  `json:"model"`
			Input      float64 `json:"input"`
			Output     float64 `json:"output"`
			CacheRead  float64 `json:"cacheRead"`
			CacheWrite float64 `json:"cacheWrite"`
		}
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		err := s.Usage.SetPricing(r.Context(), in.Provider, in.Model,
			usage.Pricing{Input: in.Input, Output: in.Output, CacheRead: in.CacheRead, CacheWrite: in.CacheWrite})
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, in)
	})
}

func respond[T any, D any](w http.ResponseWriter, status int, v *T, err error, conv func(*T) D) {
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, status, conv(v))
}

func respondValue[T any, D any](w http.ResponseWriter, status int, v T, err error, conv func(T) D) {
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, status, conv(v))
}

func deleted(w http.ResponseWriter, err error) {
	if err != nil {
		writeDomainError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- DTOs (JSON shape of the management API) ----

type connectionDTO struct {
	ID           string               `json:"id"`
	Provider     string               `json:"provider"`
	Name         string               `json:"name"`
	AuthType     string               `json:"authType"`
	Priority     int                  `json:"priority"`
	Active       bool                 `json:"isActive"`
	Secret       string               `json:"secret"` // masked
	Status       string               `json:"status"`
	LastError    string               `json:"lastError,omitempty"`
	BackoffLevel int                  `json:"backoffLevel"`
	Locks        map[string]time.Time `json:"locks"`
	Options      map[string]string    `json:"options,omitempty"`
	ExpiresAt    *time.Time           `json:"expiresAt,omitempty"`
	CreatedAt    time.Time            `json:"createdAt"`
	UpdatedAt    time.Time            `json:"updatedAt"`
}

func toConnectionDTO(c *connection.Connection) connectionDTO {
	locks := map[string]time.Time{}
	now := time.Now()
	for m, u := range c.Locks {
		if u.After(now) {
			locks[m] = u
		}
	}
	return connectionDTO{
		ID: c.ID, Provider: c.Provider, Name: c.Name, AuthType: string(c.AuthType), Priority: c.Priority,
		Active: c.Active, Secret: c.MaskedSecret(), Status: string(c.Status), LastError: c.LastError,
		BackoffLevel: c.BackoffLevel, Locks: locks, Options: maskOptions(c.Options), ExpiresAt: c.ExpiresAt,
		CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	}
}

type keyDTO struct {
	ID         string     `json:"id"`
	Key        string     `json:"key"`
	Name       string     `json:"name"`
	Active     bool       `json:"isActive"`
	Restricted bool       `json:"restricted"`
	Allow      []string   `json:"allow"`
	ExpiresAt  *time.Time `json:"expiresAt,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
}

func toKeyDTO(k *access.APIKey, full bool) keyDTO {
	key := connection.Mask(k.Key)
	if full {
		key = k.Key
	}
	allow := k.Allow
	if allow == nil {
		allow = []string{}
	}
	return keyDTO{ID: k.ID, Key: key, Name: k.Name, Active: k.Active, Restricted: k.Restricted,
		Allow: allow, ExpiresAt: k.ExpiresAt, CreatedAt: k.CreatedAt}
}

type usageDTO struct {
	Timestamp        time.Time `json:"timestamp"`
	Provider         string    `json:"provider"`
	Model            string    `json:"model"`
	ConnectionID     string    `json:"connectionId"`
	APIKeyID         string    `json:"apiKeyId"`
	Endpoint         string    `json:"endpoint"`
	Status           int       `json:"status"`
	PromptTokens     int64     `json:"promptTokens"`
	CompletionTokens int64     `json:"completionTokens"`
	CacheReadTokens  int64     `json:"cacheReadTokens"`
	CacheWriteTokens int64     `json:"cacheWriteTokens"`
	Cost             float64   `json:"cost"`
	LatencyMs        int64     `json:"latencyMs"`
	Stream           bool      `json:"stream"`
}

func toUsageDTO(u usage.Record) usageDTO {
	return usageDTO{
		Timestamp: u.Timestamp, Provider: u.Provider, Model: u.Model, ConnectionID: u.ConnectionID, APIKeyID: u.APIKeyID,
		Endpoint: u.Endpoint, Status: u.Status, PromptTokens: u.Tokens.Prompt, CompletionTokens: u.Tokens.Completion,
		CacheReadTokens: u.Tokens.CacheRead, CacheWriteTokens: u.Tokens.CacheWrite, Cost: u.Cost,
		LatencyMs: u.LatencyMs, Stream: u.Stream,
	}
}

// maskOptions hides option values that are credentials (e.g. sessionToken).
func maskOptions(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		lk := strings.ToLower(k)
		if strings.Contains(lk, "token") || strings.Contains(lk, "secret") || strings.Contains(lk, "key") {
			v = connection.Mask(v)
		}
		out[k] = v
	}
	return out
}
