package management

import (
	"context"
	"regexp"
	"sort"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/settings"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// ModelService backs the dashboard model pages (from 9router
// src/app/api/models/{route,availability,disabled,custom}.js and
// providers/[id]/overrides).
type ModelService struct {
	Catalog     port.ProviderCatalog
	Nodes       port.NodeRepository
	Prefs       port.ModelPrefsRepository
	Aliases     port.AliasRepository
	Connections port.ConnectionRepository
	Settings    port.SettingsRepository
	Caps        CapsSource // optional synced capabilities
	// Levels lists the reasoning levels of a model, given its capabilities.
	Levels func(provider, model string, caps map[string]any) []string
	Clock  port.Clock
}

// CapsSource returns model capabilities ("vision", "reasoning",
// "contextWindow", "maxOutput") from a synced catalog, if any.
type CapsSource interface {
	Caps(provider, model string) map[string]any
}

// canonical resolves a provider id or alias (built-in or node prefix).
func (s *ModelService) canonical(ctx context.Context, id string) (catalog.Provider, bool) {
	if p, ok := s.Catalog.Lookup(id); ok {
		return p, true
	}
	if s.Nodes != nil {
		if ns, err := s.Nodes.List(ctx); err == nil {
			for _, n := range ns {
				if n.Named(id) {
					return n.ToProvider(), true
				}
			}
		}
	}
	return catalog.Provider{}, false
}

// ModelEntry is one chat model of /api/models.
type ModelEntry struct {
	Provider    string         `json:"provider"`
	Model       string         `json:"model"`
	Name        string         `json:"name"`
	FullModel   string         `json:"fullModel"`
	RoutedModel string         `json:"routedModel"`
	Alias       string         `json:"alias"`
	Custom      bool           `json:"custom,omitempty"`
	Caps        map[string]any `json:"caps"`
	Thinking    []string       `json:"thinking_levels,omitempty"`
}

// List returns the catalog chat models (minus disabled ones) plus custom
// chat models, with their alias.
func (s *ModelService) List(ctx context.Context) ([]ModelEntry, error) {
	disabled, err := s.Prefs.Disabled(ctx)
	if err != nil {
		return nil, err
	}
	custom, err := s.Prefs.CustomModels(ctx)
	if err != nil {
		return nil, err
	}
	aliasOf := map[string]string{}
	if s.Aliases != nil {
		if as, err := s.Aliases.List(ctx); err == nil {
			for a, target := range as {
				aliasOf[target] = a
			}
		}
	}
	isDisabled := func(p catalog.Provider, id string) bool {
		for _, k := range p.Lookups() {
			for _, d := range disabled[k] {
				if k != "" && d == id {
					return true
				}
			}
		}
		return false
	}
	out := []ModelEntry{}
	seen := map[string]bool{}
	providers := s.Catalog.List()
	if s.Nodes != nil {
		if ns, err := s.Nodes.List(ctx); err == nil {
			for _, n := range ns {
				providers = append(providers, n.ToProvider())
			}
		}
	}
	for _, p := range providers {
		customIDs := map[string]bool{}
		for _, c := range custom {
			if p.Named(c.Provider) && c.Kind() == "" {
				customIDs[c.ID] = true
			}
		}
		for _, m := range p.WithCustom(custom).Models {
			if m.Kind != "" || isDisabled(p, m.ID) || seen[p.ID+"/"+m.ID] {
				continue
			}
			seen[p.ID+"/"+m.ID] = true
			alias := firstNonEmptyStr(p.Alias, p.ID)
			full := p.ID + "/" + m.ID
			e := ModelEntry{Provider: p.ID, Model: m.ID, Name: firstNonEmptyStr(m.Name, m.ID), FullModel: full,
				RoutedModel: alias + "/" + m.ID, Alias: firstNonEmptyStr(aliasOf[full], m.ID), Custom: customIDs[m.ID], Caps: map[string]any{}}
			if s.Caps != nil {
				all := s.Caps.Caps(p.ID, m.ID)
				for _, k := range []string{"vision", "search", "reasoning", "contextWindow", "maxOutput"} {
					if v, ok := all[k]; ok {
						e.Caps[k] = v
					}
				}
				if s.Levels != nil {
					id := p.ID
					if p.Custom && p.Format != shared.FormatClaude {
						id = "openai-compatible-" + p.ID
					}
					e.Thinking = s.Levels(id, m.ID, all)
				}
			}
			for _, c := range custom {
				if c.ID == m.ID && p.Named(c.Provider) {
					for k, v := range c.Caps {
						e.Caps[k] = v
					}
				}
			}
			out = append(out, e)
		}
	}
	return out, nil
}

// Availability lists models in cooldown and unavailable accounts.
func (s *ModelService) Availability(ctx context.Context) ([]map[string]any, error) {
	conns, err := s.Connections.List(ctx)
	if err != nil {
		return nil, err
	}
	now := s.Clock.Now()
	out := []map[string]any{}
	for _, c := range conns {
		var keys []string
		for k, until := range c.Locks {
			if until.After(now) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			out = append(out, map[string]any{"provider": c.Provider, "model": k, "status": "cooldown", "until": c.Locks[k],
				"connectionId": c.ID, "connectionName": c.DisplayName(), "lastError": nilIfEmptyStr(c.LastError)})
		}
		if len(keys) == 0 && c.Status == connection.StatusUnavailable {
			out = append(out, map[string]any{"provider": c.Provider, "model": connection.AllModels, "status": "unavailable",
				"connectionId": c.ID, "connectionName": c.DisplayName(), "lastError": nilIfEmptyStr(c.LastError)})
		}
	}
	return out, nil
}

// ClearCooldown removes the lock of one model on every account of a provider.
func (s *ModelService) ClearCooldown(ctx context.Context, provider, model string) error {
	if provider == "" || model == "" {
		return invalid("Invalid request")
	}
	if p, ok := s.canonical(ctx, provider); ok {
		provider = p.ID
	}
	conns, err := s.Connections.ListByProvider(ctx, provider)
	if err != nil {
		return err
	}
	now := s.Clock.Now()
	for _, c := range conns {
		if _, ok := c.Locks[model]; !ok {
			continue
		}
		delete(c.Locks, model)
		c.MarkSuccess(model, now)
		if err := s.Connections.Save(ctx, c); err != nil {
			return err
		}
	}
	return nil
}

func (s *ModelService) Disabled(ctx context.Context) (map[string][]string, error) {
	return s.Prefs.Disabled(ctx)
}

func (s *ModelService) Disable(ctx context.Context, provider string, ids []string) error {
	if strings.TrimSpace(provider) == "" || ids == nil {
		return invalid("providerAlias and ids[] required")
	}
	return s.Prefs.Disable(ctx, provider, cleanIDs(ids))
}

func (s *ModelService) Enable(ctx context.Context, provider, id string) error {
	if strings.TrimSpace(provider) == "" {
		return invalid("providerAlias required")
	}
	var ids []string
	if id != "" {
		ids = []string{id}
	}
	return s.Prefs.Enable(ctx, provider, ids)
}

func cleanIDs(ids []string) []string {
	out := ids[:0]
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" && len(id) <= 256 {
			out = append(out, id)
		}
	}
	return out
}

func (s *ModelService) CustomModels(ctx context.Context) ([]catalog.CustomModel, error) {
	return s.Prefs.CustomModels(ctx)
}

var (
	capKeys = map[string]bool{"vision": true, "search": true, "reasoning": true, "tools": true, "pdf": true,
		"audioInput": true, "videoInput": true, "imageOutput": true}
	customTypes   = map[string]bool{"systemone": true, "imageToText": true, "webSearch": true, "webFetch": true, "music": true, "llm": true, "embedding": true, "image": true, "tts": true, "stt": true, "video": true}
	sttTransports = map[string]bool{"gemini-live": true, "openai": true, "deepgram": true, "assemblyai": true, "nvidia-asr": true, "huggingface-asr": true,
		"gemini-stt": true, "elevenlabs-stt": true, "xai-stt": true}
	badModelID = regexp.MustCompile("[\r\n\x00]")
)

// AddCustom validates and stores a custom model.
func (s *ModelService) AddCustom(ctx context.Context, m catalog.CustomModel) (bool, error) {
	m.Provider, m.ID, m.Name = strings.TrimSpace(m.Provider), strings.TrimSpace(m.ID), strings.TrimSpace(m.Name)
	if m.Provider == "" || m.ID == "" {
		return false, invalid("providerAlias and id required")
	}
	if len(m.ID) > 256 || badModelID.MatchString(m.ID) || len(m.Name) > 256 {
		return false, invalid("invalid model id or name")
	}
	if m.Type == "" {
		m.Type = "llm"
	}
	if !customTypes[m.Type] {
		return false, invalid("unknown model type %q", m.Type)
	}
	if _, ok := s.canonical(ctx, m.Provider); !ok {
		return false, invalid("unknown provider %q", m.Provider)
	}
	for k := range m.Caps {
		if !capKeys[k] {
			delete(m.Caps, k)
		}
	}
	if len(m.Caps) == 0 {
		m.Caps = nil
	}
	if m.Type != "stt" || !sttTransports[strings.TrimSpace(m.Transport)] {
		m.Transport = ""
	}
	m.Upstream = strings.TrimSpace(m.Upstream)
	if len(m.Upstream) > 256 || badModelID.MatchString(m.Upstream) {
		m.Upstream = ""
	}
	return s.Prefs.AddCustom(ctx, m)
}

func (s *ModelService) DeleteCustom(ctx context.Context, provider, id, typ string) error {
	if provider == "" || id == "" {
		return invalid("providerAlias and id required")
	}
	if typ == "" {
		typ = "llm"
	}
	return s.Prefs.DeleteCustom(ctx, provider, id, typ)
}

// Overrides returns a provider's override headers and its built-in headers.
func (s *ModelService) Overrides(ctx context.Context, provider string) (map[string]string, map[string]string, error) {
	p, ok := s.canonical(ctx, provider)
	if !ok {
		return nil, nil, invalid("unknown provider %q", provider)
	}
	st, err := s.Settings.Get(ctx)
	if err != nil {
		return nil, nil, err
	}
	h := st.ProviderOverrides[p.ID].Headers
	if h == nil {
		h = map[string]string{}
	}
	builtin := p.Headers
	if builtin == nil {
		builtin = map[string]string{}
	}
	return h, builtin, nil
}

// SetOverrides replaces a provider's override headers (empty removes them).
func (s *ModelService) SetOverrides(ctx context.Context, provider string, headers map[string]string) (map[string]string, error) {
	p, ok := s.canonical(ctx, provider)
	if !ok {
		return nil, invalid("unknown provider %q", provider)
	}
	clean := map[string]string{}
	for k, v := range headers {
		if v != "" {
			clean[k] = v
		}
	}
	o := settings.ProviderOverride{Headers: clean}
	if err := settings.ValidateOverride(o); err != nil {
		return nil, err
	}
	st, err := s.Settings.Get(ctx)
	if err != nil {
		return nil, err
	}
	next := map[string]settings.ProviderOverride{}
	for k, v := range st.ProviderOverrides {
		next[k] = v
	}
	if len(clean) == 0 {
		delete(next, p.ID)
	} else {
		next[p.ID] = o
	}
	st.ProviderOverrides = next
	if err := s.Settings.Save(ctx, st); err != nil {
		return nil, err
	}
	return clean, nil
}

func firstNonEmptyStr(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func nilIfEmptyStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}
