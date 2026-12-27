package gateway

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/combo"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/injection"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Resolver turns model strings into providers, model references and combos.
type Resolver struct {
	Connections port.ConnectionRepository // optional: which accounts exist
	Catalog     port.ProviderCatalog
	Nodes       port.NodeRepository
	Aliases     port.AliasRepository
	Combos      port.ComboRepository
	// Prefs (optional) adds custom models to providers.
	Prefs port.ModelPrefsRepository
	// Injections (optional) are the models with instructions of their own.
	Injections port.InjectionRepository
}

// Provider finds a provider by id/alias, built-in first, then user nodes.
func (r *Resolver) Provider(ctx context.Context, token string) (catalog.Provider, bool, error) {
	p, ok, err := r.provider(ctx, token)
	if !ok || err != nil || r.Prefs == nil {
		return p, ok, err
	}
	cms, err := r.Prefs.CustomModels(ctx)
	if err != nil {
		return p, ok, err
	}
	return p.WithCustom(cms), true, nil
}

func (r *Resolver) provider(ctx context.Context, token string) (catalog.Provider, bool, error) {
	if p, ok := r.Catalog.Lookup(token); ok {
		return p, true, nil
	}
	if r.Nodes == nil {
		return catalog.Provider{}, false, nil
	}
	nodes, err := r.Nodes.List(ctx)
	if err != nil {
		return catalog.Provider{}, false, err
	}
	for _, n := range nodes {
		if n.Named(token) {
			return n.ToProvider(), true, nil
		}
	}
	return catalog.Provider{}, false, nil
}

// Combo returns the combo named name, or nil when there is none.
// Names containing '/' are never combos.
func (r *Resolver) Combo(ctx context.Context, name string) (*combo.Combo, error) {
	if _, bare := catalog.ParseModelString(name); !bare {
		return nil, nil
	}
	c, err := r.Combos.GetByName(ctx, name)
	if errors.Is(err, shared.ErrNotFound) {
		return nil, nil
	}
	return c, err
}

// ModelRef resolves a non-combo model string to a canonical ModelRef
// (provider alias replaced by the provider id). Order: "provider/model",
// then user model aliases.
// bareModels maps a model name sent without a provider to one, first match
// wins (9router open-sse/services/model.js): CLIs send their vendor's names.
var bareModels = []struct {
	name     *regexp.Regexp
	provider string
}{
	{regexp.MustCompile(`^codex-auto-review$`), "codex"},
	{regexp.MustCompile(`^gpt-[56]\.`), "codex"}, // served to Codex accounts, not by the OpenAI API
	{regexp.MustCompile(`^gpt-(6-|daybreak-|reserve)`), "codex"},
	{regexp.MustCompile(`^claude-`), "anthropic"},
	{regexp.MustCompile(`^(us|eu|ap|global)\.(anthropic|meta|amazon|mistral|xai)\.`), "bedrock"},
	{regexp.MustCompile(`^gemini-`), "gemini"},
	{regexp.MustCompile(`^deepseek-`), "openrouter"},
}

func (r *Resolver) inferProvider(ctx context.Context, model string) string {
	if model == "grok-build" {
		return "grok-cli/grok-build"
	}
	provider := "openai"
	for _, b := range bareModels {
		if b.name.MatchString(strings.ToLower(model)) {
			provider = b.provider
			break
		}
	}
	// Without an Anthropic API key, a Claude account serves claude-*.
	if provider == "anthropic" && r.Connections != nil && !r.connected(ctx, "anthropic") && r.connected(ctx, "claude") {
		provider = "claude"
	}
	return provider + "/" + model
}

func (r *Resolver) connected(ctx context.Context, provider string) bool {
	conns, err := r.Connections.ListByProvider(ctx, provider)
	return err == nil && slices.ContainsFunc(conns, func(c *connection.Connection) bool { return c.Active })
}

// CanonicalName is a combo's name or a model's "providerId/model".
func (r *Resolver) CanonicalName(ctx context.Context, model string) (string, error) {
	cb, err := r.Combo(ctx, model)
	if err != nil {
		return "", err
	}
	if cb != nil {
		return cb.Name, nil
	}
	if inj, err := r.Injected(ctx, model); err != nil {
		return "", err
	} else if inj != nil {
		return inj.Name, nil
	}
	ref, _, err := r.ModelRef(ctx, model)
	return ref.String(), err
}

func (r *Resolver) ModelRef(ctx context.Context, s string) (catalog.ModelRef, catalog.Provider, error) {
	ref, bare := catalog.ParseModelString(s)
	if bare {
		target, err := r.Aliases.Get(ctx, ref.Model)
		if errors.Is(err, shared.ErrNotFound) {
			var inj *injection.Injection
			if inj, err = r.Injected(ctx, ref.Model); err == nil && inj != nil {
				target = inj.Model
			} else if err == nil {
				err = shared.ErrNotFound
			}
		}
		if errors.Is(err, shared.ErrNotFound) {
			target, err = r.inferProvider(ctx, ref.Model), nil
		}
		if err != nil {
			return catalog.ModelRef{}, catalog.Provider{}, err
		}
		ref, bare = catalog.ParseModelString(target)
		if bare {
			return catalog.ModelRef{}, catalog.Provider{}, fmt.Errorf("%w: alias %q points to invalid target %q", shared.ErrInvalid, s, target)
		}
	}
	p, ok, err := r.Provider(ctx, ref.Provider)
	if err != nil {
		return catalog.ModelRef{}, catalog.Provider{}, err
	}
	if !ok {
		return catalog.ModelRef{}, catalog.Provider{}, fmt.Errorf("%w: No active credentials for provider: %s", shared.ErrNotFound, ref.Provider)
	}
	ref.Provider = p.ID
	return ref, p, nil
}
