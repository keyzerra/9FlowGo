package oauthflow

import (
	"context"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) Now() time.Time { return c.t }

type fakeClient struct {
	port.OAuthClient
	polls   int
	answers []error
}

func (f *fakeClient) StartDevice(context.Context, catalog.Provider) (port.DeviceAuthorization, error) {
	return port.DeviceAuthorization{DeviceCode: "dc", UserCode: "U", ExpiresIn: time.Minute, Interval: 5 * time.Second}, nil
}

func (f *fakeClient) PollDevice(context.Context, catalog.Provider, string, map[string]any) (port.OAuthLogin, error) {
	f.polls++
	if len(f.answers) > 0 {
		err := f.answers[0]
		f.answers = f.answers[1:]
		return port.OAuthLogin{}, err
	}
	return port.OAuthLogin{Tokens: connection.Tokens{AccessToken: "a"}}, nil
}

type providers struct{}

func (providers) Provider(_ context.Context, id string) (catalog.Provider, bool, error) {
	return catalog.Provider{ID: id, OAuth: &catalog.OAuthConfig{ClientID: "c", TokenURL: "https://t", DeviceCodeURL: "https://d"}}, true, nil
}

type memConns struct {
	port.ConnectionRepository
	saved []*connection.Connection
}

func (m *memConns) Save(_ context.Context, c *connection.Connection) error {
	m.saved = append(m.saved, c)
	return nil
}

func TestDevicePollingRespectsInterval(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	fc := &fakeClient{answers: []error{port.ErrAuthorizationPending, port.ErrSlowDown}}
	conns := &memConns{}
	s := &Service{Client: fc, Providers: providers{}, Connections: conns, Clock: clk, NewID: func() string { return "id1" }}
	ctx := context.Background()

	d, err := s.StartDevice(ctx, "p", "n")
	if err != nil {
		t.Fatal(err)
	}
	st, _, _ := s.PollDevice(ctx, d.FlowID) // pending
	if st != StatusPending || fc.polls != 1 {
		t.Fatal(st, fc.polls)
	}
	s.PollDevice(ctx, d.FlowID) // too early: answered locally
	if fc.polls != 1 {
		t.Fatal("polled the provider faster than the interval")
	}
	clk.t = clk.t.Add(5 * time.Second)
	s.PollDevice(ctx, d.FlowID) // slow_down → interval 10s
	clk.t = clk.t.Add(5 * time.Second)
	s.PollDevice(ctx, d.FlowID)
	if fc.polls != 2 {
		t.Fatalf("slow_down must widen the interval, polls=%d", fc.polls)
	}
	clk.t = clk.t.Add(5 * time.Second)
	st, c, err := s.PollDevice(ctx, d.FlowID)
	if err != nil || st != StatusComplete || c == nil || len(conns.saved) != 1 {
		t.Fatal(st, c, err)
	}

	// Expired flows are gone.
	d2, _ := s.StartDevice(ctx, "p", "n")
	clk.t = clk.t.Add(2 * time.Minute)
	if _, _, err := s.PollDevice(ctx, d2.FlowID); err == nil {
		t.Fatal("expired flow must fail")
	}
	_ = shared.ErrNotFound
}

func TestDevicePollHonorsAdvertisedSlowDown(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	fc := &fakeClient{answers: []error{port.SlowDownError{RetryAfter: 30 * time.Second}}}
	s := &Service{Client: fc, Providers: providers{}, Connections: &memConns{}, Clock: clk,
		NewID: func() string { return "id1" }}
	d, err := s.StartDevice(context.Background(), "p", "n")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.PollDevice(context.Background(), d.FlowID); err != nil {
		t.Fatal(err)
	}
	if got := s.DeviceInterval(d.FlowID); got != 30 {
		t.Fatalf("advertised interval ignored: %d", got)
	}
	clk.t = clk.t.Add(10 * time.Second)
	if fc.polls != 1 {
		t.Fatalf("polled before the advertised interval: %d", fc.polls)
	}
	clk.t = clk.t.Add(20 * time.Second)
	if _, _, err := s.PollDevice(context.Background(), d.FlowID); err != nil {
		t.Fatal(err)
	}
	if fc.polls != 2 {
		t.Fatalf("never polled after the advertised interval: %d", fc.polls)
	}
}
