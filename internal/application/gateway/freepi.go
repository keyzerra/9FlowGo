package gateway

import (
	"context"
	"fmt"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// FreePi pays for its free models with ads. Requests report them automatically
// (as freepi-bridge does); the dashboard can still fetch and report one.

type freepiAds interface {
	FreepiAd(ctx context.Context, call port.UpstreamCall) (*port.FreepiAd, error)
	FreepiAdSeen(ctx context.Context, call port.UpstreamCall, id string) error
	FreepiWaiting() []string
}

// freepiAds finds the ad calls behind the activity tracker NewChatService puts
// around the executor.
func (s *ChatService) freepiAds() (freepiAds, bool) {
	ex := s.d.Executor
	if t, ok := ex.(trackedExecutor); ok {
		ex = t.next
	}
	ads, ok := ex.(freepiAds)
	return ads, ok
}

func (s *ChatService) freepiCall(ctx context.Context, connID string) (freepiAds, port.UpstreamCall, error) {
	conn, err := s.d.Connections.Get(ctx, connID)
	if err != nil {
		return nil, port.UpstreamCall{}, err
	}
	ads, ok := s.freepiAds()
	if !ok || conn.Provider != "freepi" {
		return nil, port.UpstreamCall{}, fmt.Errorf("%w: not a Freepi account", shared.ErrInvalid)
	}
	p, ok, err := s.d.Resolver.Provider(ctx, conn.Provider)
	if err != nil || !ok {
		return nil, port.UpstreamCall{}, fmt.Errorf("%w: unknown provider", shared.ErrInvalid)
	}
	st, err := s.d.Settings.Get(ctx)
	if err != nil {
		return nil, port.UpstreamCall{}, err
	}
	return ads, s.upstreamCall(ctx, &request{settings: st, internal: true}, p, "", conn), nil
}

// FreepiAd returns the ad to show for an account, nil when there is none.
func (s *ChatService) FreepiAd(ctx context.Context, connID string) (*port.FreepiAd, error) {
	ads, call, err := s.freepiCall(ctx, connID)
	if err != nil {
		return nil, err
	}
	return ads.FreepiAd(ctx, call)
}

// FreepiWaiting lists the accounts whose requests wait for an ad.
func (s *ChatService) FreepiWaiting() []string {
	if ads, ok := s.freepiAds(); ok {
		return ads.FreepiWaiting()
	}
	return []string{}
}

// FreepiAdSeen reports an ad that was on screen.
func (s *ChatService) FreepiAdSeen(ctx context.Context, connID, adID string) error {
	ads, call, err := s.freepiCall(ctx, connID)
	if err != nil {
		return err
	}
	return ads.FreepiAdSeen(ctx, call, adID)
}
