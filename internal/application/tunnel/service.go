// Package tunnel exposes the gateway through an external tunnel program
// (cloudflared quick/named tunnel, Tailscale Funnel). Missing programs can be
// installed on request (cloudflared: checksum-verified download into the
// data dir; Tailscale: the official installer, run with the sudo password
// the local user typed, passed on stdin and never stored).
package tunnel

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/settings"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// StartOptions are passed to Driver.Start.
type StartOptions struct {
	Port     int    // expose http://127.0.0.1:Port
	Hostname string // machine name for a new Tailscale login
}

// StartResult is a started tunnel, or what the user has to do first.
type StartResult struct {
	URL       string // public address
	AuthURL   string // Tailscale: log in here first
	EnableURL string // Tailscale: allow Funnel for the tailnet here first
}

// Driver controls one tunnel program.
type Driver interface {
	Name() string
	// Available reports whether the program is installed (and configured).
	Available() bool
	Start(ctx context.Context, opts StartOptions) (StartResult, error)
	Stop(ctx context.Context) error
	// Running reports whether the tunnel is still up.
	Running() bool
}

// Detached is implemented by drivers whose tunnel outlives the gateway
// (Tailscale runs in its own daemon): a shutdown leaves them alone.
type Detached interface{ Detached() bool }

// Downloader is an installer that needs nothing from the user: enabling a
// missing program downloads it.
type Downloader interface {
	Installer
	// Download reports a running download and its progress in percent.
	Download() (running bool, percent int)
}

// InstallOptions are passed to an Installer.
type InstallOptions struct {
	SudoPassword string // Tailscale on Linux/macOS; never stored or logged
	Hostname     string // Tailscale machine name
}

// InstallResult describes a finished install.
type InstallResult struct {
	Path    string `json:"path,omitempty"`
	AuthURL string `json:"authUrl,omitempty"` // Tailscale login link
}

// Installer installs a tunnel program.
type Installer interface {
	Install(ctx context.Context, opts InstallOptions, progress func(string)) (InstallResult, error)
}

// Registry maps a stable short id to the current (changing) quick-tunnel
// URL, so clients can keep one public address. Opt-in: only used when the
// operator configures a registry (TUNNEL_WORKER_URL).
type Registry interface {
	Register(ctx context.Context, shortID, tunnelURL string) (publicURL string, err error)
	Unregister(ctx context.Context, shortID string)
}

// State is reported to the dashboard.
type State struct {
	Provider  string `json:"provider"`
	Available bool   `json:"available"`
	// Enabled is the user's choice: it stays on while the watchdog brings a
	// dropped tunnel back.
	Enabled   bool       `json:"enabled"`
	Running   bool       `json:"running"`
	URL       string     `json:"url,omitempty"`
	PublicURL string     `json:"publicUrl,omitempty"` // registry address, if any
	ShortID   string     `json:"shortId,omitempty"`
	AuthURL   string     `json:"authUrl,omitempty"`   // log in first
	EnableURL string     `json:"enableUrl,omitempty"` // allow Funnel first
	Error     string     `json:"error,omitempty"`
	StartedAt *time.Time `json:"startedAt,omitempty"`
}

// Service tracks the tunnels.
type Service struct {
	Drivers    []Driver
	Installers map[string]Installer
	Registry   Registry // optional
	Settings   port.SettingsRepository
	LocalPort  int
	Clock      port.Clock
	Logger     interface{ Warn(string, ...any) }

	// Healthy probes {url}/api/health from the outside (optional).
	Healthy func(ctx context.Context, url string) bool
	// WarmUp delays the answer of a new quick tunnel until its name has
	// spread, so browsers do not cache a failed lookup.
	WarmUp time.Duration

	// Watchdog (optional): Online checks real internet reachability and
	// Fingerprint summarizes the active IPv4 interfaces.
	Online      func(ctx context.Context) bool
	Fingerprint func() string

	mu          sync.Mutex // guards the maps below
	state       map[string]*State
	ops         map[string]*operation
	lastRestart map[string]time.Time
	settingsMu  sync.Mutex
}

// operation serializes the starts and stops of one tunnel; a stop cancels a
// start in progress.
type operation struct {
	busy   sync.Mutex
	cancel context.CancelFunc // guarded by Service.mu
}

func (s *Service) op(name string) *operation {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ops == nil {
		s.ops = map[string]*operation{}
	}
	if s.ops[name] == nil {
		s.ops[name] = &operation{}
	}
	return s.ops[name]
}

// Health checks (9router lib/tunnel/*/config.js).
const (
	healthInterval  = 2 * time.Second
	quickTimeout    = 60 * time.Second
	funnelTimeout   = 20 * time.Second // certificates take longer: the watchdog looks again
	cloudflare      = "cloudflare"
	errCancelledMsg = "tunnel cancelled"
)

// waitHealthy polls until one of the addresses answers.
func (s *Service) waitHealthy(ctx context.Context, limit time.Duration, urls ...string) error {
	if s.Healthy == nil {
		return nil
	}
	deadline := time.Now().Add(limit)
	for {
		for _, u := range urls {
			if u != "" && s.Healthy(ctx, u) {
				return nil
			}
		}
		if ctx.Err() != nil {
			return errors.New(errCancelledMsg)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("Health check timeout after %dms", limit.Milliseconds())
		}
		select {
		case <-ctx.Done():
		case <-time.After(healthInterval):
		}
	}
}

// remember stores what must survive a restart.
func (s *Service) remember(ctx context.Context, fn func(*settings.Settings)) error {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	st, err := s.Settings.Get(ctx)
	if err != nil {
		return err
	}
	fn(&st)
	return s.Settings.Save(ctx, st)
}

func setEnabled(st *settings.Settings, name, url string, on bool) {
	st.TunnelsEnabled = slices.DeleteFunc(slices.Clone(st.TunnelsEnabled), func(n string) bool { return n == name })
	urls := maps.Clone(st.TunnelURLs)
	delete(urls, name)
	if on {
		st.TunnelsEnabled = append(st.TunnelsEnabled, name)
		if urls == nil {
			urls = map[string]string{}
		}
		urls[name] = url
	}
	st.TunnelURLs = urls
}

// shortID returns the stable id of this install, creating it once.
func (s *Service) shortID(ctx context.Context) (string, error) {
	var id string
	err := s.remember(ctx, func(st *settings.Settings) {
		if st.TunnelShortID == "" {
			st.TunnelShortID = newShortID()
		}
		id = st.TunnelShortID
	})
	return id, err
}

func (s *Service) driver(name string) (Driver, error) {
	for _, d := range s.Drivers {
		if d.Name() == name {
			return d, nil
		}
	}
	return nil, fmt.Errorf("%w: unknown tunnel provider %q", shared.ErrNotFound, name)
}

func (s *Service) entry(name string) *State {
	if s.state == nil {
		s.state = map[string]*State{}
	}
	st, ok := s.state[name]
	if !ok {
		st = &State{Provider: name}
		s.state[name] = st
	}
	return st
}

// Enable starts a tunnel, downloading its program when that needs nothing
// from the user. A result with AuthURL or EnableURL is not running yet.
// Callers from outside always need an API key (the HTTP layer's remoteGate),
// so this does not depend on the "Require API key" setting.
func (s *Service) Enable(ctx context.Context, name string) (State, error) {
	return s.enable(ctx, name, true)
}

func (s *Service) enable(ctx context.Context, name string, wait bool) (State, error) {
	d, err := s.driver(name)
	if err != nil {
		return State{}, err
	}
	op := s.op(name)
	if wait {
		op.busy.Lock()
	} else if !op.busy.TryLock() {
		return State{}, nil // being started or stopped already
	}
	defer op.busy.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.mu.Lock()
	op.cancel = cancel
	s.mu.Unlock()
	st, err := s.start(ctx, d)
	if err != nil {
		if ctx.Err() != nil {
			err = errors.New(errCancelledMsg)
		}
		s.set(name, func(e *State) { e.Error = err.Error() })
		return s.get(name), fmt.Errorf("%w: %v", shared.ErrUnavailable, err)
	}
	return st, nil
}

func (s *Service) start(ctx context.Context, d Driver) (State, error) {
	name := d.Name()
	if e := s.get(name); e.Running && d.Running() {
		// Reuse it only while it really answers: a network change can leave a
		// live process with a dead connection.
		if s.Healthy == nil || s.Healthy(ctx, e.URL) || e.PublicURL != "" && s.Healthy(ctx, e.PublicURL) {
			return e, nil
		}
	}
	if !d.Available() {
		dl, ok := s.Installers[name].(Downloader)
		if !ok {
			return State{}, fmt.Errorf("%s is not installed", name)
		}
		if _, err := dl.Install(ctx, InstallOptions{}, func(string) {}); err != nil {
			return State{}, err
		}
		if !d.Available() {
			return State{}, fmt.Errorf("%s is not configured", name)
		}
	}
	id, err := s.shortID(ctx)
	if err != nil {
		return State{}, err
	}
	res, err := d.Start(ctx, StartOptions{Port: s.LocalPort, Hostname: id})
	if err != nil {
		s.set(name, func(e *State) { e.Running = false })
		return State{}, err
	}
	if res.AuthURL != "" || res.EnableURL != "" {
		return State{Provider: name, Available: true, AuthURL: res.AuthURL, EnableURL: res.EnableURL}, nil
	}
	now := s.Clock.Now()
	s.set(name, func(e *State) {
		*e = State{Provider: name, Running: true, URL: res.URL, StartedAt: &now}
	})
	if err := s.remember(ctx, func(st *settings.Settings) { setEnabled(st, name, res.URL, true) }); err != nil {
		return State{}, err
	}
	s.register(ctx, name, id, res.URL)
	e := s.get(name)
	if name == cloudflare {
		if err := s.waitHealthy(ctx, quickTimeout, e.PublicURL, e.URL); err != nil {
			return State{}, err
		}
	} else if err := s.waitHealthy(ctx, funnelTimeout, e.URL); err != nil && ctx.Err() != nil {
		return State{}, err
	}
	return e, nil
}

// register gives a quick tunnel its stable public address.
func (s *Service) register(ctx context.Context, name, id, url string) {
	if s.Registry == nil || name != cloudflare {
		return
	}
	pub, err := s.Registry.Register(ctx, id, url)
	if err != nil {
		if s.Logger != nil {
			s.Logger.Warn("tunnel registry registration failed", "err", err)
		}
		return
	}
	s.set(name, func(e *State) { e.PublicURL, e.ShortID = pub, id })
}

// URLChanged records the new address of a quick tunnel that reconnected.
func (s *Service) URLChanged(name, url string) {
	ctx := context.Background()
	if !s.get(name).Running {
		return
	}
	s.set(name, func(e *State) { e.URL = url })
	_ = s.remember(ctx, func(st *settings.Settings) { setEnabled(st, name, url, true) })
	s.register(ctx, name, s.get(name).ShortID, url)
}

func (s *Service) get(name string) State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return *s.entry(name)
}

func (s *Service) set(name string, fn func(*State)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s.entry(name))
}

// Install installs the program behind a tunnel provider.
func (s *Service) Install(ctx context.Context, name string, opts InstallOptions, progress func(string)) (InstallResult, error) {
	if _, err := s.driver(name); err != nil {
		return InstallResult{}, err
	}
	in, ok := s.Installers[name]
	if !ok || in == nil {
		return InstallResult{}, fmt.Errorf("%w: automatic install is not available for %s on this system", shared.ErrInvalid, name)
	}
	if opts.Hostname == "" {
		opts.Hostname, _ = s.shortID(ctx)
	}
	if strings.ContainsAny(opts.SudoPassword, "\r\n\x00") || len(opts.SudoPassword) > 1024 {
		return InstallResult{}, fmt.Errorf("%w: invalid sudo password", shared.ErrInvalid)
	}
	res, err := in.Install(ctx, opts, progress)
	if err != nil {
		return res, fmt.Errorf("%w: %v", shared.ErrUnavailable, err)
	}
	return res, nil
}

const shortIDAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

func newShortID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = shortIDAlphabet[int(b[i])%len(shortIDAlphabet)]
	}
	return string(b)
}

// Disable stops a tunnel, also one that is still starting.
func (s *Service) Disable(ctx context.Context, name string) (State, error) {
	return s.disable(ctx, name, true)
}

// disable stops a tunnel; forget also drops it from the enabled list (a
// shutdown keeps it, so the next start restores it).
func (s *Service) disable(ctx context.Context, name string, forget bool) (State, error) {
	d, err := s.driver(name)
	if err != nil {
		return State{}, err
	}
	op := s.op(name)
	s.mu.Lock()
	if op.cancel != nil {
		op.cancel()
	}
	s.mu.Unlock()
	op.busy.Lock()
	defer op.busy.Unlock()
	err = d.Stop(ctx)
	if forget {
		if e := s.remember(ctx, func(st *settings.Settings) { setEnabled(st, name, "", false) }); err == nil {
			err = e
		}
	}
	if id := s.get(name).ShortID; s.Registry != nil && id != "" {
		s.Registry.Unregister(ctx, id)
	}
	s.set(name, func(e *State) {
		*e = State{Provider: name}
		if err != nil {
			e.Error = err.Error()
		}
	})
	return s.get(name), err
}

// Status reports every provider. A tunnel that is switched off is not probed.
func (s *Service) Status() []State {
	st, _ := s.Settings.Get(context.Background())
	out := make([]State, 0, len(s.Drivers))
	for _, d := range s.Drivers {
		e := s.get(d.Name())
		e.Enabled = slices.Contains(st.TunnelsEnabled, d.Name())
		e.Running = e.Enabled && d.Running()
		if e.URL == "" && e.Enabled {
			e.URL = st.TunnelURLs[d.Name()]
		}
		e.Available = d.Available()
		out = append(out, e)
	}
	return out
}

// Download reports a running program download.
func (s *Service) Download() (running bool, percent int) {
	for _, in := range s.Installers {
		if d, ok := in.(Downloader); ok {
			if running, percent = d.Download(); running {
				return running, percent
			}
		}
	}
	return false, percent
}

// Hosts returns the public hostnames of the enabled tunnels.
func (s *Service) Hosts() []string {
	var out []string
	add := func(raw string) {
		if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
			out = append(out, strings.ToLower(u.Hostname()))
		}
	}
	if st, err := s.Settings.Get(context.Background()); err == nil {
		for _, u := range st.TunnelURLs {
			add(u)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.state {
		if e.Running {
			add(e.URL)
			add(e.PublicURL)
		}
	}
	return out
}

// IsTunnelHost reports whether host (Host header, may include a port) is a
// running tunnel's public hostname.
func (s *Service) IsTunnelHost(host string) bool {
	if s == nil {
		return false
	}
	h := strings.ToLower(host)
	if i := strings.LastIndexByte(h, ':'); i > strings.LastIndexByte(h, ']') {
		h = h[:i]
	}
	for _, t := range s.Hosts() {
		if t == h {
			return true
		}
	}
	return false
}

// StopAll stops the tunnels that run inside the gateway (shutdown).
func (s *Service) StopAll(ctx context.Context) {
	for _, d := range s.Drivers {
		if x, ok := d.(Detached); ok && x.Detached() {
			continue
		}
		if d.Running() {
			_, _ = s.disable(ctx, d.Name(), false)
		}
	}
}

// Checker is optionally implemented by a driver: a readiness report for the
// dashboard (installed, daemon, login).
type Checker interface {
	Check(ctx context.Context) map[string]any
}

// Check returns the readiness report of a driver.
func (s *Service) Check(ctx context.Context, name string) (map[string]any, error) {
	d, err := s.driver(name)
	if err != nil {
		return nil, err
	}
	c, ok := d.(Checker)
	if !ok {
		return map[string]any{"installed": d.Available()}, nil
	}
	return c.Check(ctx), nil
}
