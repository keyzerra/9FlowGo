package tunnel

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/settings"
)

type memSettings struct{ s settings.Settings }

func (m *memSettings) Get(context.Context) (settings.Settings, error)    { return m.s, nil }
func (m *memSettings) Save(_ context.Context, s settings.Settings) error { m.s = s; return nil }

type clk struct{}

func (clk) Now() time.Time { return time.Unix(1, 0) }

type drv struct{ up bool }

func (d *drv) Name() string               { return "cloudflare" }
func (d *drv) Available() bool            { return true }
func (d *drv) Running() bool              { return d.up }
func (d *drv) Stop(context.Context) error { d.up = false; return nil }
func (d *drv) Start(context.Context, StartOptions) (StartResult, error) {
	d.up = true
	return StartResult{URL: "https://q1.trycloudflare.com"}, nil
}

type reg struct{ ids []string }

func (r *reg) Register(_ context.Context, id, u string) (string, error) {
	r.ids = append(r.ids, id)
	return "https://r" + id + ".registry.example", nil
}
func (r *reg) Unregister(context.Context, string) {}

func TestRegistryKeepsStableShortID(t *testing.T) {
	st := settings.Default()
	ms := &memSettings{s: st}
	r := &reg{}
	s := &Service{Drivers: []Driver{&drv{}}, Registry: r, Settings: ms, Clock: clk{}}
	a, err := s.Enable(context.Background(), "cloudflare")
	if err != nil || a.PublicURL == "" || len(a.ShortID) != 8 {
		t.Fatalf("%+v %v", a, err)
	}
	if !s.IsTunnelHost("r" + a.ShortID + ".registry.example") {
		t.Fatal("registry host must count as a tunnel host")
	}
	s.Disable(context.Background(), "cloudflare")
	b, _ := s.Enable(context.Background(), "cloudflare")
	if b.ShortID != a.ShortID || ms.s.TunnelShortID != a.ShortID {
		t.Fatalf("short id must be stable: %q vs %q", a.ShortID, b.ShortID)
	}
	if _, err := s.Install(context.Background(), "cloudflare", InstallOptions{}, func(string) {}); err == nil {
		t.Fatal("no installer configured must be an error")
	}
}

// slow is a driver whose start waits until it is cancelled or released.
type slow struct {
	drv
	name    string
	missing bool
	started chan struct{}
	res     StartResult
	block   bool
}

func (d *slow) Name() string    { return d.name }
func (d *slow) Available() bool { return !d.missing }
func (d *slow) Start(ctx context.Context, _ StartOptions) (StartResult, error) {
	if d.block {
		close(d.started)
		<-ctx.Done()
		return StartResult{}, ctx.Err()
	}
	d.up = d.res.URL != ""
	return d.res, nil
}

type loader struct{ d *slow }

func (l loader) Install(context.Context, InstallOptions, func(string)) (InstallResult, error) {
	l.d.missing = false
	return InstallResult{}, nil
}
func (loader) Download() (bool, int) { return true, 42 }

func TestStatusAnswersAndDisableCancelsWhileStarting(t *testing.T) {
	d := &slow{name: "cloudflare", block: true, started: make(chan struct{})}
	ms := &memSettings{s: settings.Default()}
	s := &Service{Drivers: []Driver{d}, Settings: ms, Clock: clk{}}
	done := make(chan error, 1)
	go func() { _, err := s.Enable(context.Background(), "cloudflare"); done <- err }()
	<-d.started
	if st := s.Status(); len(st) != 1 || st[0].Enabled || st[0].Running {
		t.Fatalf("status while starting: %+v", st)
	}
	if _, err := s.Disable(context.Background(), "cloudflare"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("start after disable: %v", err)
	}
	if len(ms.s.TunnelsEnabled) != 0 {
		t.Fatal("a cancelled start must not be remembered")
	}
}

func TestEnableDownloadsAMissingProgram(t *testing.T) {
	d := &slow{name: "cloudflare", missing: true, res: StartResult{URL: "https://a.trycloudflare.com"}}
	s := &Service{Drivers: []Driver{d}, Settings: &memSettings{s: settings.Default()}, Clock: clk{}, Installers: map[string]Installer{"cloudflare": loader{d}}}
	if st, err := s.Enable(context.Background(), "cloudflare"); err != nil || st.URL != "https://a.trycloudflare.com" {
		t.Fatalf("%+v %v", st, err)
	}
	if on, pct := s.Download(); !on || pct != 42 {
		t.Fatalf("download %v %d", on, pct)
	}
}

func TestLoginFirstIsNotEnabledYet(t *testing.T) {
	d := &slow{name: "tailscale", res: StartResult{AuthURL: "https://login.tailscale.com/a/1"}}
	ms := &memSettings{s: settings.Default()}
	s := &Service{Drivers: []Driver{d}, Settings: ms, Clock: clk{}}
	st, err := s.Enable(context.Background(), "tailscale")
	if err != nil || st.AuthURL == "" || len(ms.s.TunnelsEnabled) != 0 {
		t.Fatalf("%+v %v %v", st, err, ms.s.TunnelsEnabled)
	}
}

func TestCrashedTunnelStaysEnabledWithItsAddress(t *testing.T) {
	d := &drv{}
	ms := &memSettings{s: settings.Default()}
	s := &Service{Drivers: []Driver{d}, Settings: ms, Clock: clk{}}
	if _, err := s.Enable(context.Background(), "cloudflare"); err != nil {
		t.Fatal(err)
	}
	d.up = false
	fresh := &Service{Drivers: []Driver{d}, Settings: ms, Clock: clk{}} // also after a restart
	for _, x := range []*Service{s, fresh} {
		if st := x.Status()[0]; !st.Enabled || st.Running || st.URL != "https://q1.trycloudflare.com" {
			t.Fatalf("%+v", st)
		}
		if !x.IsTunnelHost("q1.trycloudflare.com:443") {
			t.Fatal("the saved address is still a tunnel address")
		}
	}
}

func TestUnhealthyTunnelIsReported(t *testing.T) {
	s := &Service{Healthy: func(context.Context, string) bool { return false }}
	ctx, cancel := context.WithCancel(context.Background())
	if err := s.waitHealthy(ctx, 0, "https://x"); err == nil || !strings.Contains(err.Error(), "Health check timeout") {
		t.Fatal(err)
	}
	cancel()
	if err := s.waitHealthy(ctx, time.Hour, "https://x"); err == nil || errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
