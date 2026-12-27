package gateway

import (
	"context"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/tokensaver"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/injection"
)

// Prompt injection (9FlowGo only): the user's own instructions, added to the
// system prompt of every request, or of the requests to one model that is then
// called by the name of the injection.

// InjectionDraft tries instructions that need not be saved: they take the
// place of the injection with this ID, and an empty Prompt leaves it out.
type InjectionDraft struct{ ID, Prompt string }

// Injected returns the injection clients call as the model name, or nil.
// Combos win over it, as they do over aliases.
func (r *Resolver) Injected(ctx context.Context, name string) (*injection.Injection, error) {
	if r.Injections == nil {
		return nil, nil
	}
	if _, bare := catalog.ParseModelString(name); !bare {
		return nil, nil
	}
	all, err := r.Injections.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, i := range all {
		if !i.Global() && strings.EqualFold(i.Name, name) {
			return &i, nil
		}
	}
	return nil, nil
}

// addGlobal adds the instructions meant for every request, and the draft.
func (s *ChatService) addGlobal(ctx context.Context, req *request) error {
	if req.internal || s.d.Resolver.Injections == nil {
		return nil
	}
	all, err := s.d.Resolver.Injections.List(ctx)
	if err != nil {
		return err
	}
	draft := req.cmd.Draft
	var prompts, names []string
	for _, i := range all {
		if i.Global() && i.Enabled && (draft == nil || i.ID != draft.ID) {
			prompts, names = append(prompts, i.Prompt), append(names, i.Name)
		}
	}
	if draft != nil && draft.Prompt != "" {
		prompts, names = append(prompts, draft.Prompt), append(names, "draft")
	}
	s.inject(req, prompts, names)
	return nil
}

// addOwn adds the instructions of the model with instructions a request named.
// Switched off, the name still answers, as the plain model.
func (s *ChatService) addOwn(req *request, i *injection.Injection) {
	if i.Enabled && !req.internal {
		s.inject(req, []string{i.Prompt}, []string{i.Name})
	}
}

func (s *ChatService) inject(req *request, prompts, names []string) {
	if len(prompts) == 0 {
		return
	}
	req.cmd.Body = tokensaver.InjectPrompts(req.cmd.Body, req.cmd.SourceFormat, prompts)
	s.info("INJECT", "Added instructions: %s", strings.Join(names, ", "))
}
