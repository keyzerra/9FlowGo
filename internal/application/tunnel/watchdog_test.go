package tunnel

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/settings"
)

type moveClk struct{ t time.Time }

func (c *moveClk) Now() time.Time { return c.t }

func TestWatchdogRecover(t *testing.T) {
	ctx := context.Background()
	st := settings.Default()
	ms := &memSettings{s: st}
	d := &drv{}
	c := &moveClk{t: time.Unix(1000, 0)}
	online := true
	s := &Service{Drivers: []Driver{d}, Settings: ms, Clock: c, Online: func(context.Context) bool { return online }}

	if got := s.Recover(ctx, "startup"); len(got) != 0 {
		t.Fatalf("nothing enabled yet, restarted %v", got)
	}
	if _, err := s.Enable(ctx, "cloudflare"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(ms.s.TunnelsEnabled, "cloudflare") {
		t.Fatal("enable must persist")
	}
	// Shutdown keeps the enabled list; startup restores.
	s.StopAll(ctx)
	if d.up || !slices.Contains(ms.s.TunnelsEnabled, "cloudflare") {
		t.Fatal("StopAll must stop but remember")
	}
	if got := s.Recover(ctx, "startup"); len(got) != 1 || !d.up {
		t.Fatalf("startup restore: %v", got)
	}
	// Live process is trusted.
	if got := s.Recover(ctx, "watchdog"); len(got) != 0 {
		t.Fatalf("running tunnel restarted: %v", got)
	}
	// Crash: watchdog tick is within cooldown → skipped; force reason → restart.
	d.up = false
	if got := s.Recover(ctx, "watchdog"); len(got) != 0 {
		t.Fatalf("cooldown ignored: %v", got)
	}
	c.t = c.t.Add(RestartCooldown + time.Second)
	online = false
	if got := s.Recover(ctx, "watchdog"); len(got) != 0 {
		t.Fatalf("restarted while offline: %v", got)
	}
	online = true
	if got := s.Recover(ctx, "watchdog"); len(got) != 1 {
		t.Fatalf("after cooldown: %v", got)
	}
	// Disable forgets.
	s.Disable(ctx, "cloudflare")
	if len(ms.s.TunnelsEnabled) != 0 {
		t.Fatalf("disable must forget: %v", ms.s.TunnelsEnabled)
	}
	// Bad entries are refused by settings validation.
	bad := settings.Default()
	bad.TunnelsEnabled = []string{"../x"}
	if bad.Validate() == nil {
		t.Fatal("unknown tunnel accepted")
	}
}
