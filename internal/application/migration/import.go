// Package migration imports state from the legacy 9router installation.
package migration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/access"
	"github.com/keyzerra/9FlowGo/internal/domain/auth"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/combo"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/proxypool"
	"github.com/keyzerra/9FlowGo/internal/domain/settings"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

// LegacySnapshot is everything read from the old system, already mapped to the
// new domain model by the source adapter.
type LegacySnapshot struct {
	Settings    *settings.Settings
	Auth        *auth.Config // dashboard login
	Nodes       []catalog.ProviderNode
	Pools       []*proxypool.Pool
	Connections []*connection.Connection
	Combos      []*combo.Combo
	Aliases     map[string]string
	MITMAliases map[string]json.RawMessage // tool → model map
	Keys        []*access.APIKey
	Pricing     map[catalog.ModelRef]usage.Pricing
	Custom      []catalog.CustomModel
	Disabled    map[string][]string // provider → model ids
	Usage       []usage.Imported
	Warnings    []string
}

// LegacySource is the driven port implemented by the 9router reader adapter.
type LegacySource interface {
	Read(ctx context.Context) (*LegacySnapshot, error)
}

// Report summarizes an import.
type Report struct {
	Settings    bool     `json:"settings"`
	Login       bool     `json:"login"`
	Nodes       int      `json:"nodes"`
	ProxyPools  int      `json:"proxyPools"`
	Connections int      `json:"connections"`
	Combos      int      `json:"combos"`
	Aliases     int      `json:"aliases"`
	MITMAliases int      `json:"mitmAliases,omitempty"`
	Keys        int      `json:"keys"`
	Pricing     int      `json:"pricing"`
	Custom      int      `json:"customModels"`
	Disabled    int      `json:"disabledModels"`
	Usage       int      `json:"usage"` // records added by this run
	Skipped     []string `json:"skipped,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
}

// Importer writes a LegacySnapshot into the new repositories. It is idempotent:
// records keep their original IDs and are upserted.
type Importer struct {
	Source      LegacySource
	Settings    port.SettingsRepository
	Auth        port.AuthConfigRepository // optional
	ReplaceAuth bool                      // also when a password or SSO is set here
	Nodes       port.NodeRepository
	ProxyPools  port.ProxyPoolRepository // optional
	Connections port.ConnectionRepository
	Combos      port.ComboRepository
	Aliases     port.AliasRepository
	MITMAliases interface { // optional
		SetMITMAliases(ctx context.Context, tool string, mappings json.RawMessage) error
	}
	Keys    port.APIKeyRepository
	Pricing port.PricingRepository
	Models  port.ModelPrefsRepository // optional: custom and disabled models
	Usage   interface {               // optional: usage history
		Import(ctx context.Context, recs []usage.Imported) (int, error)
	}
	Logger *slog.Logger
}

func (im *Importer) Run(ctx context.Context) (*Report, error) {
	snap, err := im.Source.Read(ctx)
	if err != nil {
		return nil, err
	}
	rep := &Report{Warnings: snap.Warnings}
	skip := func(format string, a ...any) { rep.Skipped = append(rep.Skipped, fmt.Sprintf(format, a...)) }

	if snap.Settings != nil {
		if err := snap.Settings.Validate(); err != nil {
			skip("settings: %v", err)
		} else if err := im.Settings.Save(ctx, *snap.Settings); err != nil {
			return rep, err
		} else {
			rep.Settings = true
		}
	}
	if im.Auth != nil && snap.Auth != nil {
		have, err := im.Auth.Get(ctx)
		if err != nil {
			return rep, err
		}
		switch untouched := have.PasswordHash == "" && have.Mode == auth.ModePassword && !have.LoginOff; {
		case !im.ReplaceAuth && !untouched:
			skip("dashboard login: already set up here")
		default:
			if err := im.Auth.Save(ctx, *snap.Auth); err != nil {
				return rep, err
			}
			rep.Login = true
		}
	}
	for _, n := range snap.Nodes {
		if err := im.Nodes.Save(ctx, n); err != nil {
			if errors.Is(err, shared.ErrConflict) {
				skip("node %s: prefix already used", n.Prefix)
				continue
			}
			return rep, err
		}
		rep.Nodes++
	}
	if im.ProxyPools != nil {
		for _, p := range snap.Pools {
			// 9router has no relay secrets: keep one that was added here.
			if old, err := im.ProxyPools.Get(ctx, p.ID); err == nil && p.IsRelay() && old.Type == p.Type && old.ProxyURL == p.ProxyURL {
				p.RelaySecret = old.RelaySecret
			}
			if err := im.ProxyPools.Save(ctx, p); err != nil {
				return rep, err
			}
			rep.ProxyPools++
		}
	}
	for _, c := range snap.Connections {
		if err := im.Connections.Save(ctx, c); err != nil {
			return rep, err
		}
		rep.Connections++
	}
	for _, c := range snap.Combos {
		if existing, err := im.Combos.GetByName(ctx, c.Name); err == nil && existing.ID != c.ID {
			skip("combo %s: name already used", c.Name)
			continue
		}
		if err := im.Combos.Save(ctx, c); err != nil {
			return rep, err
		}
		rep.Combos++
	}
	for a, t := range snap.Aliases {
		if err := im.Aliases.Set(ctx, a, t); err != nil {
			return rep, err
		}
		rep.Aliases++
	}
	if im.MITMAliases != nil {
		for tool, m := range snap.MITMAliases {
			if err := im.MITMAliases.SetMITMAliases(ctx, tool, m); err != nil {
				return rep, err
			}
			rep.MITMAliases++
		}
	}
	for _, k := range snap.Keys {
		if have, err := im.Keys.Get(ctx, k.ID); err == nil {
			k.Dashboard = have.Dashboard // unknown to 9router
		}
		if err := im.Keys.Save(ctx, k); err != nil {
			if errors.Is(err, shared.ErrConflict) {
				skip("api key %s: already exists", k.Name)
				continue
			}
			return rep, err
		}
		rep.Keys++
	}
	for ref, p := range snap.Pricing {
		if err := im.Pricing.Set(ctx, ref.Provider, ref.Model, p); err != nil {
			return rep, err
		}
		rep.Pricing++
	}
	if im.Models != nil {
		for _, m := range snap.Custom {
			if _, err := im.Models.AddCustom(ctx, m); err != nil {
				return rep, err
			}
			rep.Custom++
		}
		for provider, ids := range snap.Disabled {
			if err := im.Models.Disable(ctx, provider, ids); err != nil {
				return rep, err
			}
			rep.Disabled += len(ids)
		}
	}
	if im.Usage != nil {
		ids := map[string]string{}
		for i := range snap.Usage {
			u := &snap.Usage[i]
			if u.APIKeyID, err = im.keyID(ctx, ids, u.APIKey); err != nil {
				return rep, err
			}
		}
		if rep.Usage, err = im.Usage.Import(ctx, snap.Usage); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

// keyID finds the id of a client key, which may differ from the old one when
// the key was already here. A key that is gone gets an id made from its hash:
// its usage stays apart from requests without a key, and the key is not stored.
func (im *Importer) keyID(ctx context.Context, known map[string]string, key string) (string, error) {
	if key == "" {
		return "", nil
	}
	if id, ok := known[key]; ok {
		return id, nil
	}
	k, err := im.Keys.GetByKey(ctx, key)
	switch {
	case err == nil:
		known[key] = k.ID
	case errors.Is(err, shared.ErrNotFound):
		sum := sha256.Sum256([]byte(key))
		known[key] = hex.EncodeToString(sum[:8])
	default:
		return "", err
	}
	return known[key], nil
}
