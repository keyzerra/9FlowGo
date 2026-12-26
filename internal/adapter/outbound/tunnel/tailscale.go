package tunnel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	apptunnel "github.com/keyzerra/9FlowGo/internal/application/tunnel"
)

// Tailscale publishes the port with Tailscale Funnel, from 9router
// src/lib/tunnel/tailscale. It runs its own tailscaled on a socket under the
// data dir, apart from a Tailscale the system may already use. With the sudo
// password the daemon gets a real network interface, which Funnel needs for
// dependable TLS; without it the userspace mode is used.
type Tailscale struct {
	Dir    string // state, socket and certificates (DATA_DIR/tailscale)
	BinDir string // a tailscale binary here is found too (DATA_DIR/bin)
	// Password returns the saved sudo password ("" when there is none).
	Password func(ctx context.Context) string
	Sys      System // optional: replaced in tests

	mu      sync.Mutex
	funnel  bool // last probe
	probed  time.Time
	probing bool
}

// System runs programs for the driver.
type System interface {
	GOOS() string
	// Look returns the path of a program ("" when missing).
	Look(name string) string
	// Run waits for a program and returns stdout and stderr together.
	Run(ctx context.Context, stdin, name string, args ...string) (string, error)
	// Follow runs a program and reports its lines until it ends.
	Follow(ctx context.Context, name string, args []string, line func(string)) error
	// Daemon starts a program that outlives the gateway.
	Daemon(stdin, name string, args ...string) error
	Sleep(time.Duration)
}

var (
	_ apptunnel.Driver   = (*Tailscale)(nil)
	_ apptunnel.Checker  = (*Tailscale)(nil)
	_ apptunnel.Detached = (*Tailscale)(nil)
)

const (
	probeTTL     = 10 * time.Second
	probeTimeout = 1500 * time.Millisecond
	systemSocket = "/var/run/tailscale/tailscaled.sock"
)

var (
	funnelURLRe  = regexp.MustCompile(`https://login\.tailscale\.com/\S+`)
	notLoggedIn  = regexp.MustCompile(`(?i)NoState|unexpected state|not logged in|Logged ?out|NeedsLogin`)
	errNoLogin   = errors.New("tailscale up timed out without auth URL")
	loginTimeout = 15 * time.Second
	loginPoll    = 500 * time.Millisecond
)

func (t *Tailscale) Name() string   { return "tailscale" }
func (t *Tailscale) Detached() bool { return true }

func (t *Tailscale) sys() System {
	if t.Sys != nil {
		return t.Sys
	}
	return hostSystem{}
}

func (t *Tailscale) socket() string { return filepath.Join(t.Dir, "tailscaled.sock") }

func (t *Tailscale) bin() string {
	if p := t.sys().Look("tailscale"); p != "" {
		return p
	}
	name := "tailscale"
	if t.sys().GOOS() == "windows" {
		name += ".exe"
	}
	for _, p := range []string{filepath.Join(t.BinDir, name), `C:\Program Files\Tailscale\tailscale.exe`} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func (t *Tailscale) Available() bool { return t.bin() != "" }

// args addresses our own daemon.
func (t *Tailscale) args(a ...string) []string {
	if t.sys().GOOS() == "windows" {
		return a
	}
	return append([]string{"--socket", t.socket()}, a...)
}

type tsStatus struct {
	BackendState string
	AuthURL      string
	Self         struct {
		Online  bool
		DNSName string
	}
}

func (s tsStatus) loggedIn() bool { return s.BackendState == "Running" && s.Self.Online }

func (s tsStatus) url() string {
	if n := strings.TrimSuffix(s.Self.DNSName, "."); n != "" {
		return "https://" + n
	}
	return ""
}

func (t *Tailscale) status(ctx context.Context, timeout time.Duration, args []string) (st tsStatus, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, _ := t.sys().Run(ctx, "", t.bin(), args...)
	if i := strings.IndexByte(out, '{'); i > 0 { // warnings come first
		out = out[i:]
	}
	return st, json.NewDecoder(strings.NewReader(out)).Decode(&st) == nil && st.BackendState != ""
}

func (t *Tailscale) own(ctx context.Context) (tsStatus, bool) {
	return t.status(ctx, 5*time.Second, t.args("status", "--json"))
}

func (t *Tailscale) funnelUp(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	out, err := t.sys().Run(ctx, "", t.bin(), t.args("funnel", "status", "--json")...)
	var v struct{ AllowFunnel map[string]bool }
	if i := strings.IndexByte(out, '{'); i > 0 {
		out = out[i:]
	}
	up := err == nil && json.NewDecoder(strings.NewReader(out)).Decode(&v) == nil && len(v.AllowFunnel) > 0
	t.mu.Lock()
	t.funnel, t.probed = up, time.Now()
	t.mu.Unlock()
	return up
}

// Running reports whether our node serves a funnel; the answer is kept for a
// few seconds, as the dashboard polls it.
func (t *Tailscale) Running() bool {
	t.mu.Lock()
	up, fresh := t.funnel, time.Since(t.probed) < probeTTL
	t.mu.Unlock()
	if fresh || !t.Available() {
		return up && fresh
	}
	return t.funnelUp(context.Background())
}

func (t *Tailscale) Start(ctx context.Context, opts apptunnel.StartOptions) (apptunnel.StartResult, error) {
	var res apptunnel.StartResult
	if !t.Available() {
		return res, errors.New("Tailscale not installed")
	}
	pw := ""
	if t.Password != nil {
		pw = t.Password(ctx)
	}
	if err := t.StartDaemon(ctx, pw); err != nil {
		return res, err
	}
	if st, _ := t.own(ctx); !st.loggedIn() {
		u, err := t.Login(ctx, opts.Hostname)
		if err != nil || u != "" {
			return apptunnel.StartResult{AuthURL: u}, err
		}
	}
	t.reset(ctx)
	out, err := t.publish(ctx, opts.Port)
	if u := funnelURLRe.FindString(out); u != "" && strings.Contains(out, "Funnel is not enabled") {
		return apptunnel.StartResult{EnableURL: u}, nil
	}
	if err != nil {
		if ctx.Err() == nil && notLoggedIn.MatchString(out) {
			if u, lerr := t.Login(ctx, opts.Hostname); lerr == nil && u != "" {
				return apptunnel.StartResult{AuthURL: u}, nil
			}
		}
		return res, fmt.Errorf("tailscale funnel failed: %s", firstNonEmpty(strings.TrimSpace(out), err.Error()))
	}
	st, _ := t.own(ctx)
	if !st.loggedIn() || !t.funnelUp(ctx) {
		t.reset(ctx)
		return res, errors.New("Tailscale not connected. Device may have been removed. Please re-login.")
	}
	if res.URL = st.url(); res.URL == "" {
		return res, errors.New("Tailscale did not report a DNS name (MagicDNS must be enabled)")
	}
	t.certificate(ctx, strings.TrimPrefix(res.URL, "https://"))
	return res, nil
}

// publish runs `funnel --bg`, which ends once the port is served, or prints a
// link and waits while the tailnet does not allow Funnel.
func (t *Tailscale) publish(ctx context.Context, port int) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var mu sync.Mutex
	var out strings.Builder
	err := t.sys().Follow(ctx, t.bin(), t.args("funnel", "--bg", strconv.Itoa(port)), func(l string) {
		mu.Lock()
		defer mu.Unlock()
		out.WriteString(l + "\n")
		if s := out.String(); strings.Contains(s, "Funnel is not enabled") && funnelURLRe.MatchString(s) {
			cancel()
		}
	})
	mu.Lock()
	defer mu.Unlock()
	return out.String(), err
}

func (t *Tailscale) reset(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_, _ = t.sys().Run(ctx, "", t.bin(), t.args("funnel", "--bg", "reset")...)
	t.mu.Lock()
	t.funnel, t.probed = false, time.Time{}
	t.mu.Unlock()
}

// certificate asks for the TLS certificate early; Funnel gets it by itself
// otherwise, only slower.
func (t *Tailscale) certificate(ctx context.Context, host string) {
	dir := filepath.Join(t.Dir, "certs")
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, _ = t.sys().Run(ctx, "", t.bin(), t.args("cert", "--cert-file", filepath.Join(dir, host+".crt"),
		"--key-file", filepath.Join(dir, host+".key"), host)...)
}

func (t *Tailscale) Stop(ctx context.Context) error {
	if t.Available() {
		t.reset(ctx)
	}
	return nil
}

// Login runs `tailscale up` and returns the link to open in a browser, or ""
// when the node is logged in already. The command goes on waiting for the
// login in the background.
func (t *Tailscale) Login(ctx context.Context, hostname string) (string, error) {
	args := t.args("up", "--accept-routes")
	if hostRe.MatchString(hostname) {
		args = append(args, "--hostname="+hostname)
	}
	found := make(chan string, 1)
	ended := make(chan error, 1)
	upCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	go func() {
		defer cancel()
		ended <- t.sys().Follow(upCtx, t.bin(), args, func(l string) {
			if u := authURLRe.FindString(l); u != "" {
				select {
				case found <- u:
				default:
				}
			}
		})
	}()
	deadline := time.After(loginTimeout)
	poll := time.NewTicker(loginPoll)
	defer poll.Stop()
	for {
		select {
		case u := <-found:
			return u, nil
		case err := <-ended:
			ended = nil
			if errors.Is(err, exec.ErrNotFound) {
				return "", err
			}
		case <-poll.C:
		case <-deadline:
			cancel()
			return "", errNoLogin
		case <-ctx.Done():
			cancel()
			return "", ctx.Err()
		}
		if st, _ := t.own(ctx); st.AuthURL != "" { // Windows shows it only here
			return st.AuthURL, nil
		} else if st.loggedIn() {
			return "", nil
		}
	}
}

var hostRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,63}$`)

// daemonMode finds our daemon: running, and with a network interface (tun).
func (t *Tailscale) daemonMode(ctx context.Context) (running, tun bool) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := t.sys().Run(ctx, "", "pgrep", "-af", t.daemonPattern())
	if err != nil || strings.TrimSpace(out) == "" {
		return false, false
	}
	return true, !strings.Contains(out, "--tun=userspace-networking")
}

func (t *Tailscale) daemonPattern() string { return "tailscaled.*" + regexp.QuoteMeta(t.socket()) }

// sudo runs a command as root; without a password only when none is needed.
func (t *Tailscale) sudo(ctx context.Context, pw string, args ...string) error {
	if pw == "" {
		_, err := t.sys().Run(ctx, "", "sudo", append([]string{"-n"}, args...)...)
		return err
	}
	_, err := t.sys().Run(ctx, pw+"\n", "sudo", append([]string{"-S", "-p", ""}, args...)...)
	return err
}

// StartDaemon starts our tailscaled, or keeps the one that runs in the right
// mode. A daemon with a network interface is never replaced by a lesser one.
func (t *Tailscale) StartDaemon(ctx context.Context, pw string) error {
	sys := t.sys()
	if sys.GOOS() == "windows" { // a Windows service
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, _ = sys.Run(c, "", "net", "start", "Tailscale")
		cancel()
		for range 20 {
			if st, ok := t.own(ctx); ok && st.BackendState != "NoState" || ctx.Err() != nil {
				break
			}
			sys.Sleep(500 * time.Millisecond)
		}
		return ctx.Err()
	}
	running, tun := t.daemonMode(ctx)
	want := pw != "" || tun
	if running {
		if _, ok := t.own(ctx); ok && tun == want {
			return nil
		}
		c, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, _ = sys.Run(c, "", "pkill", "-9", "-f", t.daemonPattern())
		_ = t.sudo(c, pw, "pkill", "-9", "-f", t.daemonPattern())
		cancel()
		sys.Sleep(1500 * time.Millisecond)
	}
	if err := os.MkdirAll(t.Dir, 0o700); err != nil {
		return err
	}
	t.reclaim(ctx, pw)
	daemon := firstNonEmpty(sys.Look("tailscaled"), "tailscaled")
	args := []string{"--socket=" + t.socket(), "--statedir=" + t.Dir}
	var err error
	if want {
		opt := []string{"-n"}
		if pw != "" {
			opt = []string{"-S", "-p", ""}
		}
		err = sys.Daemon(pw+"\n", "sudo", append(append(opt, daemon), args...)...)
	} else {
		err = sys.Daemon("", daemon, append(args, "--tun=userspace-networking")...)
	}
	if err != nil {
		return fmt.Errorf("start tailscaled: %w", err)
	}
	for range 10 { // its socket needs a moment
		sys.Sleep(500 * time.Millisecond)
		if _, ok := t.own(ctx); ok || ctx.Err() != nil {
			break
		}
	}
	return ctx.Err()
}

// reclaim gives state files written by a daemon that ran as root back to the
// user, who could not start the userspace mode otherwise.
func (t *Tailscale) reclaim(ctx context.Context, pw string) {
	foreign := false
	_ = filepath.WalkDir(t.Dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			foreign = true
			return filepath.SkipDir
		}
		if d.Type().IsRegular() {
			f, err := os.OpenFile(p, os.O_RDWR, 0)
			if err != nil {
				foreign = true
				return filepath.SkipAll
			}
			f.Close()
		}
		return nil
	})
	if foreign {
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		_ = t.sudo(c, pw, "chown", "-R", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), t.Dir)
	}
}

// Check reports the readiness for the dashboard (api/tunnel/tailscale-check).
func (t *Tailscale) Check(ctx context.Context) map[string]any {
	sys := t.sys()
	out := map[string]any{"installed": t.Available(), "platform": map[string]string{"windows": "win32"}[sys.GOOS()], "loggedIn": false,
		"daemonRunning": false, "customDaemonRunning": false, "systemDaemonRunning": false,
		"brewAvailable":     sys.GOOS() == "darwin" && sys.Look("brew") != "",
		"hasCachedPassword": t.Password != nil && t.Password(ctx) != ""}
	if out["platform"] == "" {
		out["platform"] = sys.GOOS()
	}
	if out["installed"] != true {
		return out
	}
	st, custom := t.status(ctx, probeTimeout, t.args("status", "--json"))
	system := false
	if _, err := os.Stat(systemSocket); err == nil && sys.GOOS() != "windows" {
		s, _ := t.status(ctx, probeTimeout, []string{"--socket", systemSocket, "status", "--json"})
		system = s.BackendState == "Running"
	}
	out["customDaemonRunning"], out["systemDaemonRunning"], out["daemonRunning"] = custom, system, custom || system
	out["loggedIn"] = st.loggedIn()
	return out
}

// ---------------- the host ----------------

// toolDirs are searched before PATH: a gateway started by the desktop often
// has a short one.
var toolDirs = []string{"/usr/local/bin", "/opt/homebrew/bin", "/usr/sbin", "/usr/bin", "/bin", "/snap/bin"}

type hostSystem struct{}

func (hostSystem) GOOS() string          { return runtime.GOOS }
func (hostSystem) Sleep(d time.Duration) { time.Sleep(d) }

func (hostSystem) Look(name string) string {
	if runtime.GOOS != "windows" {
		for _, d := range toolDirs {
			if st, err := os.Stat(filepath.Join(d, name)); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
				return filepath.Join(d, name)
			}
		}
	}
	p, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	return p
}

func toolEnv() []string {
	return append(os.Environ(), "PATH="+strings.Join(append(append([]string{}, toolDirs...), os.Getenv("PATH")), string(os.PathListSeparator)))
}

func (h hostSystem) command(ctx context.Context, name string, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, firstNonEmpty(h.Look(name), name), args...)
	if runtime.GOOS != "windows" {
		cmd.Env = toolEnv()
	}
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

func (h hostSystem) Run(ctx context.Context, stdin, name string, args ...string) (string, error) {
	cmd := h.command(ctx, name, args)
	cmd.Stdin = strings.NewReader(stdin)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

func (h hostSystem) Follow(ctx context.Context, name string, args []string, line func(string)) error {
	return execRunner(ctx, name, args, "", line)
}

func (h hostSystem) Daemon(stdin, name string, args ...string) error {
	cmd := h.command(context.Background(), name, args)
	cmd.Dir = os.TempDir()
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
