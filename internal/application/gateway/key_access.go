package gateway

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
	"github.com/keyzerra/9FlowGo/internal/domain/access"
	"github.com/keyzerra/9FlowGo/internal/domain/combo"
)

// Per-key access control on resolved names (9router src/sse/services/keyAccess.js):
// "cx/gpt-5", "codex/gpt-5" and an alias pointing there are one target, a
// combo grants its members only through itself, and a provider name grants its
// web search and fetch.

// permits reports whether key may call t.
func (s *ChatService) permits(ctx context.Context, key *access.APIKey, t access.Target) bool {
	if key == nil || !key.Restricted || key.Allows(t) {
		return true
	}
	if t.Combo != "" {
		return false // combos are allowed by name alone, compared above
	}
	combos, err := s.d.Resolver.Combos.List(ctx)
	if err != nil {
		return false
	}
	for _, entry := range key.Allow {
		entry = strings.TrimSpace(entry)
		// An entry naming a combo in any case is that combo, never a model.
		if slices.ContainsFunc(combos, func(c *combo.Combo) bool { return strings.EqualFold(c.Name, entry) }) {
			continue
		}
		// Nor does a model with instructions stand for the model it builds on.
		if inj, err := s.d.Resolver.Injected(ctx, entry); err != nil || inj != nil {
			continue
		}
		if !strings.Contains(entry, "/") && slices.Contains([]string{"search", "fetch", "voices"}, t.Model.Model) {
			if p, ok, err := s.d.Resolver.Provider(ctx, entry); err == nil && ok && p.ID == t.Model.Provider {
				return true
			}
		}
		ref, _, err := s.d.Resolver.ModelRef(ctx, entry)
		if err != nil {
			continue
		}
		ref.Model, _, _ = translator.SplitThinkingSuffix(ref.Model)
		if strings.EqualFold(ref.String(), t.Model.String()) {
			return true
		}
	}
	return false
}

func keyDenied(requested string) *Error {
	return newError(http.StatusForbidden, "This API key is not allowed to use model \"%s\"", requested)
}

// ModelFilter returns which entries of a model list the presented key may
// see. Listing needs no key on this machine; a restricted key sees only what
// it may call.
func (s *ChatService) ModelFilter(ctx context.Context, raw string) func(ModelInfo) bool {
	all := func(ModelInfo) bool { return true }
	if raw == "" {
		return all
	}
	key, err := s.d.Keys.GetByKey(ctx, raw)
	if err != nil || !key.Restricted {
		return all
	}
	return func(m ModelInfo) bool {
		if m.OwnedBy == "combo" {
			return s.permits(ctx, key, access.Target{Combo: m.ID})
		}
		ref, _, err := s.d.Resolver.ModelRef(ctx, m.ID)
		return err == nil && (s.permits(ctx, key, access.Target{Model: ref}) ||
			m.OwnedBy == "injection" && s.permits(ctx, key, access.Target{Combo: m.ID}))
	}
}

// ValidKey reports whether raw is an active, unexpired key.
func (s *ChatService) ValidKey(ctx context.Context, raw string) bool {
	if raw == "" {
		return false
	}
	k, err := s.d.Keys.GetByKey(ctx, raw)
	return err == nil && k.Usable(s.d.Clock.Now()) == nil
}

func jsTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }
