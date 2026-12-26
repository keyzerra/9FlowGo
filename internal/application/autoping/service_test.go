package autoping

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/settings"
)

type fakeSettings struct {
	port.SettingsRepository
	s settings.Settings
}

func (f fakeSettings) Get(context.Context) (settings.Settings, error) { return f.s, nil }

type fakeConns struct {
	port.ConnectionRepository
	c *connection.Connection
}

func (f fakeConns) ListByProvider(_ context.Context, p string) ([]*connection.Connection, error) {
	if p != f.c.Provider {
		return nil, nil
	}
	return []*connection.Connection{f.c}, nil
}
func (f fakeConns) Get(context.Context, string) (*connection.Connection, error) { return f.c, nil }
func (f fakeConns) Save(context.Context, *connection.Connection) error          { return nil }

type fakeAccounts struct {
	sent int
	err  error
}

func (f *fakeAccounts) EnsureFresh(context.Context, string) error { return nil }
func (f *fakeAccounts) SendAs(context.Context, string, string, map[string]any) error {
	f.sent++
	return f.err
}

type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

func newTest(provider, quota string, cfg *settings.AutoPing) (*Service, *fakeAccounts, *clock, *time.Time) {
	st := settings.Settings{ClaudeAutoPing: cfg}
	if provider == "codex" {
		st = settings.Settings{CodexAutoPing: cfg}
	}
	acc, clk := &fakeAccounts{}, &clock{time.Date(2026, 3, 4, 8, 0, 0, 0, time.UTC)}
	reset := clk.now.Add(time.Hour)
	c := &connection.Connection{ID: "c", Provider: provider, Active: true, AuthType: connection.AuthOAuth}
	return &Service{Settings: fakeSettings{s: st}, Connections: fakeConns{c: c}, Accounts: acc, Clock: clk,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Quota: func(context.Context, string) (map[string]any, error) {
			return map[string]any{"quotas": map[string]any{quota: map[string]any{
				"used": 1, "total": 100, "resetAt": reset.Format(time.RFC3339)}}}, nil
		}}, acc, clk, &reset
}

func TestPingOncePerReset(t *testing.T) {
	s, acc, clk, reset := newTest("claude", "session (5h)", &settings.AutoPing{Connections: map[string]bool{"c": true}})
	tick := func(want int) {
		t.Helper()
		if s.Tick(context.Background()); acc.sent != want {
			t.Fatalf("at %s: sent %d, want %d", clk.now, acc.sent, want)
		}
	}
	tick(0)
	clk.now = reset.Add(20 * time.Second)
	*reset = reset.Add(5 * time.Hour) // the provider already reports the next window
	tick(1)
	clk.now = clk.now.Add(time.Minute)
	tick(1)
}

func TestCodexPingsWhenResetSlides(t *testing.T) {
	s, acc, clk, reset := newTest("codex", "session", &settings.AutoPing{Connections: map[string]bool{"c": true}})
	s.Tick(context.Background())
	clk.now = clk.now.Add(time.Minute)
	s.Tick(context.Background()) // the window runs: its reset time stands still
	if acc.sent != 0 {
		t.Fatalf("sent %d for a running window", acc.sent)
	}
	clk.now, *reset = clk.now.Add(time.Minute), reset.Add(time.Minute)
	s.Tick(context.Background())
	clk.now, *reset = clk.now.Add(time.Minute), reset.Add(time.Minute)
	s.Tick(context.Background())
	if acc.sent != 1 {
		t.Fatalf("sent %d, want 1 (then the minimum interval)", acc.sent)
	}
}

func TestScheduleSlots(t *testing.T) {
	raw := json.RawMessage(`{"enabled":true,"anchor":"09:30","timezone":"Asia/Jakarta","windowHours":5,"slotsPerDay":3}`)
	sch := parseSchedule(raw)
	jkt, _ := time.LoadLocation("Asia/Jakarta")
	for _, c := range []struct {
		h, m int
		want string
	}{{9, 29, ""}, {9, 30, "2026-03-04#0"}, {10, 0, "2026-03-04#0"}, {10, 1, ""}, {14, 45, "2026-03-04#1"}, {19, 31, "2026-03-04#2"}} {
		if got := sch.dueSlot(time.Date(2026, 3, 4, c.h, c.m, 0, 0, jkt)); got != c.want {
			t.Errorf("%02d:%02d: %q, want %q", c.h, c.m, got, c.want)
		}
	}
	if parseSchedule(json.RawMessage(`{"enabled":false}`)) != nil || parseSchedule(nil) != nil {
		t.Error("a disabled schedule must be nil")
	}
	s, acc, clk, _ := newTest("claude", "session (5h)", &settings.AutoPing{Schedules: map[string]json.RawMessage{"c": raw}})
	clk.now = time.Date(2026, 3, 4, 9, 31, 0, 0, jkt)
	s.Tick(context.Background())
	clk.now = clk.now.Add(time.Minute)
	s.Tick(context.Background())
	if acc.sent != 1 {
		t.Fatalf("slot sent %d times", acc.sent)
	}
}
