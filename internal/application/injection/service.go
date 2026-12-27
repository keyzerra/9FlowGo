// Package injection manages the instructions added to chat requests.
package injection

import (
	"context"
	"fmt"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/injection"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Service is the prompt injection use case.
type Service struct {
	Repo    port.InjectionRepository
	Combos  port.ComboRepository
	Aliases port.AliasRepository
	// ModelRef checks that a base model's provider exists.
	ModelRef func(ctx context.Context, model string) (catalog.ModelRef, catalog.Provider, error)
	Clock    port.Clock
	NewID    func() string
}

// List returns every injection, oldest first: the order they are added in.
func (s *Service) List(ctx context.Context) ([]injection.Injection, error) { return s.Repo.List(ctx) }

// Save creates an injection (empty ID) or replaces an existing one.
func (s *Service) Save(ctx context.Context, in injection.Injection) (injection.Injection, error) {
	if err := in.Normalize(); err != nil {
		return in, err
	}
	all, err := s.Repo.List(ctx)
	if err != nil {
		return in, err
	}
	now := s.Clock.Now()
	found := in.ID == ""
	in.CreatedAt, in.UpdatedAt = now, now
	for _, other := range all {
		if other.ID == in.ID {
			found, in.CreatedAt = true, other.CreatedAt
		} else if other.Global() == in.Global() && strings.EqualFold(other.Name, in.Name) {
			return in, taken(in.Name)
		}
	}
	if !found {
		return in, fmt.Errorf("%w: injection %q", shared.ErrNotFound, in.ID)
	}
	if !in.Global() {
		if err := s.checkModel(ctx, in); err != nil {
			return in, err
		}
	}
	if in.ID == "" {
		in.ID = s.NewID()
	}
	return in, s.Repo.Save(ctx, in)
}

// checkModel refuses a name that already stands for something else, and a base
// model without a provider.
func (s *Service) checkModel(ctx context.Context, in injection.Injection) error {
	combos, err := s.Combos.List(ctx)
	if err != nil {
		return err
	}
	for _, c := range combos {
		if strings.EqualFold(c.Name, in.Name) {
			return taken(in.Name)
		}
	}
	aliases, err := s.Aliases.List(ctx)
	if err != nil {
		return err
	}
	for name := range aliases {
		if strings.EqualFold(name, in.Name) {
			return taken(in.Name)
		}
	}
	_, _, err = s.ModelRef(ctx, in.Model)
	return err
}

func taken(name string) error {
	return fmt.Errorf("%w: the name %q is already in use", shared.ErrConflict, name)
}

// NameTaken reports whether a model with instructions has this name.
func (s *Service) NameTaken(ctx context.Context, name string) (bool, error) {
	all, err := s.Repo.List(ctx)
	for _, i := range all {
		if !i.Global() && strings.EqualFold(i.Name, strings.TrimSpace(name)) {
			return true, err
		}
	}
	return false, err
}

// Delete removes one.
func (s *Service) Delete(ctx context.Context, id string) error { return s.Repo.Delete(ctx, id) }
