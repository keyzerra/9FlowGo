package gateway

import (
	"context"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/upstream"
	"github.com/keyzerra/9FlowGo/internal/domain/combo"
	"github.com/keyzerra/9FlowGo/internal/domain/routing"
)

// fastestOrder puts the member that answers fastest first. The returned func
// notes that a member failed.
func (s *ChatService) fastestOrder(ctx context.Context, req *request, r comboRun) ([]string, func(string)) {
	now := s.d.Clock.Now()
	keys := make([]string, len(r.models))
	for i, m := range r.models {
		keys[i] = s.speedKey(ctx, m, map[string]bool{r.name: true})
	}
	session := upstream.ResolveSessionID(req.cmd.SessionHeaders, req.cmd.Body, "", "", "")
	// When the request needs a capability, that decides: nothing to try out,
	// and the conversation keeps its model for the turns after it.
	free := r.rank == nil
	order := s.speeds.Order(r.models, keys, s.sticky.Get(r.name, session, r.models, now), free, now)
	if free {
		s.sticky.Set(r.name, session, order[0], now)
	}
	s.info("COMBO", "fastest: [%s]", strings.Join(order, ", "))
	return order, func(model string) {
		for i, m := range r.models {
			if m == model {
				s.speeds.Failed(keys[i], s.d.Clock.Now())
			}
		}
		if s.sticky.Get(r.name, session, r.models, now) == model {
			s.sticky.Forget(r.name, session)
		}
	}
}

// speedKey names the model whose speed stands for a combo member. A nested
// combo counts as its first model; fusion waits for many, so it has no speed.
func (s *ChatService) speedKey(ctx context.Context, member string, seen map[string]bool) string {
	unknown := "combo:" + member
	if seen[member] {
		return unknown
	}
	seen[member] = true
	if cb, err := s.d.Resolver.Combo(ctx, member); err != nil {
		return unknown
	} else if cb != nil {
		if len(cb.Models) == 0 || cb.Strategy == routing.ComboFusion {
			return unknown
		}
		return s.speedKey(ctx, cb.Models[0], seen)
	}
	if inj, err := s.d.Resolver.Injected(ctx, member); err == nil && inj != nil {
		member = inj.Model
	}
	ref, _, err := s.d.Resolver.ModelRef(ctx, member)
	if err != nil {
		return unknown
	}
	return ref.String()
}

// MemberSpeed is how long a combo member takes for an ordinary answer.
type MemberSpeed struct {
	Model string `json:"model"`
	Ms    int64  `json:"ms"` // 0 = not measured yet
}

// ComboSpeeds lists the measured speeds of a combo's members.
func (s *ChatService) ComboSpeeds(ctx context.Context, cb *combo.Combo) []MemberSpeed {
	out := make([]MemberSpeed, 0, len(cb.Models))
	for _, m := range cb.Models {
		t, _ := s.speeds.Time(s.speedKey(ctx, m, map[string]bool{cb.Name: true}))
		out = append(out, MemberSpeed{Model: m, Ms: t.Milliseconds()})
	}
	return out
}
