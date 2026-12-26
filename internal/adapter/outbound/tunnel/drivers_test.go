package tunnel

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	apptunnel "github.com/keyzerra/9FlowGo/internal/application/tunnel"
)

func TestParseQuickTunnelURL(t *testing.T) {
	line := `INF Requesting new quick Tunnel on trycloudflare.com... https://api.trycloudflare.com  |  https://shy-cat-42.trycloudflare.com  |`
	if got := ParseQuickTunnelURL(line); got != "https://shy-cat-42.trycloudflare.com" {
		t.Fatalf("got %q", got)
	}
	if got := ParseQuickTunnelURL("https://api.trycloudflare.com"); got != "" {
		t.Fatalf("api host must be ignored, got %q", got)
	}
}

// fakeBinary writes an executable shell script and returns its path.
func fakeBinary(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell script")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "cloudflared")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCloudflaredQuickTunnel(t *testing.T) {
	// Prints the URL on stderr like cloudflared, records argv/env, then idles.
	rec := filepath.Join(t.TempDir(), "rec")
	bin := fakeBinary(t, `echo "$@ TOKEN=$TUNNEL_TOKEN" > `+rec+`
echo "INF |  https://brave-fox-7.trycloudflare.com  |" >&2
exec sleep 30
`)
	c := &Cloudflared{Binary: bin, Timeout: 5 * time.Second}
	r, err := c.Start(context.Background(), apptunnel.StartOptions{Port: 20128})
	u := r.URL
	if err != nil {
		t.Fatal(err)
	}
	if u != "https://brave-fox-7.trycloudflare.com" || !c.Running() {
		t.Fatalf("url %q running %v", u, c.Running())
	}
	b, _ := os.ReadFile(rec)
	if !strings.Contains(string(b), "--url http://127.0.0.1:20128") {
		t.Fatalf("argv: %s", b)
	}
	if err := c.Stop(context.Background()); err != nil || c.Running() {
		t.Fatalf("stop: %v running=%v", err, c.Running())
	}
}

func TestCloudflaredNamedTunnelTokenNotInArgv(t *testing.T) {
	rec := filepath.Join(t.TempDir(), "rec")
	bin := fakeBinary(t, `echo "ARGS=$@ TOKEN=$TUNNEL_TOKEN" > `+rec+`
echo "INF Registered tunnel connection connIndex=0" >&2
exec sleep 30
`)
	c := &Cloudflared{Binary: bin, Token: "secret-token", PublicURL: "https://gw.example.com/", Timeout: 5 * time.Second}
	r, err := c.Start(context.Background(), apptunnel.StartOptions{Port: 1})
	u := r.URL
	if err != nil {
		t.Fatal(err)
	}
	defer c.Stop(context.Background())
	b, _ := os.ReadFile(rec)
	args := strings.SplitN(string(b), " TOKEN=", 2)
	if u != "https://gw.example.com" || strings.Contains(args[0], "secret-token") || !strings.Contains(args[1], "secret-token") {
		t.Fatalf("url %q rec %q", u, b)
	}
}

func TestCloudflaredExitReportsError(t *testing.T) {
	bin := fakeBinary(t, `echo "ERR failed to connect" >&2; exit 1`)
	c := &Cloudflared{Binary: bin, Timeout: 5 * time.Second}
	if _, err := c.Start(context.Background(), apptunnel.StartOptions{Port: 1}); err == nil || !strings.Contains(err.Error(), "failed to connect") {
		t.Fatalf("want exit error with log tail, got %v", err)
	}
}

func TestCloudflaredReportsNewAddressAndExit(t *testing.T) {
	bin := fakeBinary(t, `echo "https://one-1.trycloudflare.com $TUNNEL_TRANSPORT_PROTOCOL" >&2; sleep 0.2
echo "https://two-2.trycloudflare.com" >&2; sleep 0.2`)
	pid := filepath.Join(t.TempDir(), "x", "cloudflared.pid")
	urls, exits := make(chan string, 4), make(chan struct{}, 1)
	c := &Cloudflared{Binary: bin, Timeout: 5 * time.Second, PIDFile: pid, OnURL: func(u string) { urls <- u }, OnExit: func() { exits <- struct{}{} }}
	r, err := c.Start(context.Background(), apptunnel.StartOptions{Port: 1})
	if err != nil || r.URL != "https://one-1.trycloudflare.com" {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := os.Stat(pid); err != nil {
		t.Fatal("no PID file")
	}
	if u := <-urls; u != "https://two-2.trycloudflare.com" {
		t.Fatal(u)
	}
	select {
	case <-exits:
	case <-time.After(5 * time.Second):
		t.Fatal("the exit was not reported")
	}
	if _, err := os.Stat(pid); err == nil {
		t.Fatal("PID file left behind")
	}
}

func TestCloudflaredStartCanBeCancelled(t *testing.T) {
	c := &Cloudflared{Binary: fakeBinary(t, `exec sleep 30`), Timeout: time.Minute}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	if _, err := c.Start(ctx, apptunnel.StartOptions{Port: 1}); err == nil || c.Running() {
		t.Fatalf("err %v running %v", err, c.Running())
	}
}

// fakeTS is a computer with Tailscale; its answers depend on the state.
type fakeTS struct {
	mu                   sync.Mutex
	calls                []string
	stdin                []string
	daemon               string // arguments of the running daemon
	state, auth          string
	funnel, funnelDenied bool
}

func (f *fakeTS) GOOS() string        { return "linux" }
func (f *fakeTS) Sleep(time.Duration) {}
func (f *fakeTS) Look(n string) string {
	return "/usr/bin/" + n
}

func (f *fakeTS) Run(_ context.Context, stdin, name string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	line := filepath.Base(name) + " " + strings.Join(args, " ")
	f.calls, f.stdin = append(f.calls, line), append(f.stdin, stdin)
	switch {
	case strings.HasPrefix(line, "pgrep"):
		if f.daemon == "" {
			return "", errors.New("exit status 1")
		}
		return "77 " + f.daemon, nil
	case strings.Contains(line, "pkill"):
		f.daemon = ""
	case strings.HasSuffix(line, "funnel status --json"):
		if f.funnel {
			return `{"AllowFunnel":{"box.ts.net:443":true}}`, nil
		}
		return `{}`, nil
	case strings.HasSuffix(line, " status --json"):
		if f.daemon == "" || strings.Contains(line, "/var/run") {
			return "failed to connect", errors.New("exit status 1")
		}
		return `{"BackendState":"` + f.state + `","AuthURL":"` + f.auth + `","Self":{"Online":true,"DNSName":"box.tail1.ts.net."}}`, nil
	case strings.HasSuffix(line, "reset"):
		f.funnel = false
	}
	return "", nil
}

func (f *fakeTS) Follow(ctx context.Context, name string, args []string, line func(string)) error {
	f.mu.Lock()
	cmd := strings.Join(args, " ")
	f.calls = append(f.calls, filepath.Base(name)+" "+cmd)
	denied := f.funnelDenied
	if strings.Contains(cmd, "funnel --bg") && !denied {
		f.funnel = true
	}
	f.mu.Unlock()
	switch {
	case strings.Contains(cmd, " up "):
		line("To authenticate, visit: https://login.tailscale.com/a/abc123")
		<-ctx.Done()
		return ctx.Err()
	case denied:
		line("Funnel is not enabled on your tailnet.")
		line("To enable, visit: https://login.tailscale.com/f/funnel?node=n1")
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

func (f *fakeTS) Daemon(stdin, name string, args ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.daemon = filepath.Base(name) + " " + strings.Join(args, " ")
	f.calls, f.stdin = append(f.calls, "daemon "+f.daemon), append(f.stdin, stdin)
	return nil
}

func (f *fakeTS) called(part string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.ContainsFunc(f.calls, func(c string) bool { return strings.Contains(c, part) })
}

func newTS(t *testing.T, f *fakeTS, pw string) *Tailscale {
	return &Tailscale{Dir: filepath.Join(t.TempDir(), "tailscale"), Sys: f, Password: func(context.Context) string { return pw }}
}

func TestTailscaleConnects(t *testing.T) {
	f := &fakeTS{state: "Running"}
	ts := newTS(t, f, "")
	r, err := ts.Start(context.Background(), apptunnel.StartOptions{Port: 20128, Hostname: "abc123"})
	if err != nil || r.URL != "https://box.tail1.ts.net" || !ts.Running() {
		t.Fatalf("%+v %v running %v", r, err, ts.Running())
	}
	if !f.called("--tun=userspace-networking") || !f.called("--socket "+ts.socket()+" funnel --bg 20128") || f.called("sudo") {
		t.Fatalf("calls %q", f.calls)
	}
	n := len(f.calls)
	if err := ts.StartDaemon(context.Background(), ""); err != nil || slices.ContainsFunc(f.calls[n:], func(c string) bool { return strings.HasPrefix(c, "daemon") }) {
		t.Fatal("a healthy daemon must be kept")
	}
	if err := ts.Stop(context.Background()); err != nil || ts.Running() {
		t.Fatal("still running after stop")
	}
}

func TestTailscaleUsesTheSudoPasswordOnStdinOnly(t *testing.T) {
	f := &fakeTS{state: "Running"}
	ts := newTS(t, f, "hunter2-secret")
	if _, err := ts.Start(context.Background(), apptunnel.StartOptions{Port: 1}); err != nil {
		t.Fatal(err)
	}
	if !f.called("daemon sudo -S") || f.called("userspace") || f.called("hunter2") || !slices.Contains(f.stdin, "hunter2-secret\n") {
		t.Fatalf("calls %q", f.calls)
	}
}

func TestTailscaleAsksForLoginAndFunnel(t *testing.T) {
	f := &fakeTS{state: "NeedsLogin"}
	ts := newTS(t, f, "")
	r, err := ts.Start(context.Background(), apptunnel.StartOptions{Port: 1, Hostname: "abc123"})
	if err != nil || r.AuthURL != "https://login.tailscale.com/a/abc123" || !f.called("--hostname=abc123") {
		t.Fatalf("%+v %v", r, err)
	}
	f = &fakeTS{state: "Running", funnelDenied: true}
	r, err = newTS(t, f, "").Start(context.Background(), apptunnel.StartOptions{Port: 1})
	if err != nil || r.EnableURL != "https://login.tailscale.com/f/funnel?node=n1" || r.URL != "" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestTailscaleCheck(t *testing.T) {
	f := &fakeTS{state: "NeedsLogin", daemon: "tailscaled"}
	got := newTS(t, f, "pw").Check(context.Background())
	for k, want := range map[string]any{"installed": true, "platform": "linux", "daemonRunning": true, "customDaemonRunning": true, "loggedIn": false, "hasCachedPassword": true, "brewAvailable": false} {
		if got[k] != want {
			t.Errorf("%s = %v, want %v", k, got[k], want)
		}
	}
}
