package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// account loads one stored connection and its provider.
func (s *ChatService) account(ctx context.Context, connID string) (*connection.Connection, catalog.Provider, error) {
	c, err := s.d.Connections.Get(ctx, connID)
	if err != nil {
		return nil, catalog.Provider{}, err
	}
	p, ok, err := s.d.Resolver.Provider(ctx, c.Provider)
	if err == nil && !ok {
		err = fmt.Errorf("%w: unknown provider %q", shared.ErrInvalid, c.Provider)
	}
	return c, p, err
}

// LiveModelIDs asks a connection's provider for its models.
func (s *ChatService) LiveModelIDs(ctx context.Context, connID string) ([]string, error) {
	v, err := s.ProviderModels(ctx, connID)
	if err != nil {
		return nil, err
	}
	list, _ := v["models"].([]any)
	ids := make([]string, 0, len(list))
	for _, it := range list {
		if m, ok := it.(map[string]any); ok {
			if id, _ := m["id"].(string); id != "" {
				ids = append(ids, id)
			}
		}
	}
	return ids, nil
}

// AccountModels asks an account of a built-in provider for its models, with all
// that is told about each: an error unless the provider itself answered.
func (s *ChatService) AccountModels(ctx context.Context, connID string) ([]map[string]any, error) {
	v, err := s.ProviderModels(ctx, connID)
	if err != nil {
		return nil, err
	}
	if v["source"] != "live" {
		return nil, errors.New("the provider has no model list")
	}
	list, _ := v["models"].([]any)
	var rows []map[string]any
	for _, it := range list {
		if m := asMap(it); rowID(m) != "" {
			rows = append(rows, m)
		}
	}
	return rows, nil
}

// EnsureFresh renews a connection's access token when it is about to expire.
func (s *ChatService) EnsureFresh(ctx context.Context, connID string) error {
	c, p, err := s.account(ctx, connID)
	if err != nil || !c.NeedsRefresh(s.d.Clock.Now(), RefreshLead) {
		return err
	}
	_, err = s.refresh(ctx, p, c.ID, c.AccessToken)
	return err
}

// SendAs sends a body in the provider's own format with one connection and
// reads the answer to its end. No failover, cooldown or usage record applies.
func (s *ChatService) SendAs(ctx context.Context, connID, model string, body map[string]any) error {
	c, p, err := s.account(ctx, connID)
	if err != nil {
		return err
	}
	st, err := s.d.Settings.Get(ctx)
	if err != nil {
		return err
	}
	body = maps.Clone(body)
	body["model"] = model
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	call := s.upstreamCall(ctx, &request{settings: st, started: s.d.Clock.Now(), internal: true}, p, model, c)
	call.Body = raw
	call.Stream, _ = body["stream"].(bool)
	resp, err := s.d.Executor.Execute(ctx, call)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.Status >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		return newError(resp.Status, "%s", clip(extractErrorMessage(b), 240))
	}
	_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, 16<<20))
	return err
}
