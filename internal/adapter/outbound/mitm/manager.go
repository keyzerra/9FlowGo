package mitm

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/settings"
)

// Port of 9router src/mitm/manager.js, src/lib/mitmAliasCache.js and the MITM
// parts of initializeApp.js and appUpdater.js.

const (
	maxRestarts  = 5
	restartReset = time.Minute
	encryptSalt  = "9router-mitm-pwd"
	// PlaceholderKey is sent when the gateway has no API key yet.
	PlaceholderKey = "sk_9router"
)

var restartDelays = []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 30 * time.Second, time.Minute}

// AliasStore persists the model map per tool as raw JSON (key order matters
// for prefix matching).
type AliasStore interface {
	MITMAliases(ctx context.Context) (map[string]json.RawMessage, error)
	SetMITMAliases(ctx context.Context, tool string, mappings json.RawMessage) error
}

// Manager controls the proxy process from the gateway.
type Manager struct {
	dir       Dir
	settings  port.SettingsRepository
	aliases   AliasStore
	machineID string
	log       *slog.Logger
	sys       *system

	mu           sync.Mutex
	child        *child
	starting     bool
	restarting   bool // also set while stopping, to suppress restarts
	restartCount int
	lastStart    time.Time
	password     string // sudo password, in memory only
}

var _ port.MITM = (*Manager)(nil)

// child is the proxy process we started (the sudo process on macOS/Linux).
type child struct {
	cmd  *exec.Cmd
	done chan struct{}

	mu      sync.Mutex
	lastErr string
}

func (c *child) alive() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

// NewManager builds a manager for the data directory. machineID derives the
// key that encrypts the saved sudo password.
func NewManager(dataDir, machineID string, st port.SettingsRepository, aliases AliasStore, log *slog.Logger) *Manager {
	m := &Manager{dir: Dir(dataDir), settings: st, aliases: aliases, machineID: machineID, log: log, sys: newSystem()}
	m.sys.logf = func(f string, a ...any) { log.Info("[MITM] " + fmt.Sprintf(f, a...)) }
	m.sys.errf = func(f string, a ...any) { log.Error("[MITM] " + fmt.Sprintf(f, a...)) }
	return m
}

// ---- sudo password ----

func (m *Manager) CachedPassword() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.password
}

func (m *Manager) SetCachedPassword(p string) {
	m.mu.Lock()
	m.password = p
	m.mu.Unlock()
}

func (m *Manager) gcm() cipher.AEAD {
	key := sha256.Sum256([]byte(m.machineID + encryptSalt))
	b, _ := aes.NewCipher(key[:])
	g, _ := cipher.NewGCM(b)
	return g
}

// encrypt returns "iv:tag:data" in hex (AES-256-GCM), the original's format.
func (m *Manager) encrypt(plain string) string {
	iv := make([]byte, 12)
	if _, err := rand.Read(iv); err != nil {
		return ""
	}
	out := m.gcm().Seal(nil, iv, []byte(plain), nil)
	n := len(out) - 16
	return hex.EncodeToString(iv) + ":" + hex.EncodeToString(out[n:]) + ":" + hex.EncodeToString(out[:n])
}

func (m *Manager) decrypt(stored string) string {
	p := strings.Split(stored, ":")
	if len(p) != 3 {
		return ""
	}
	iv, e1 := hex.DecodeString(p[0])
	tag, e2 := hex.DecodeString(p[1])
	data, e3 := hex.DecodeString(p[2])
	if e1 != nil || e2 != nil || e3 != nil || len(iv) != 12 {
		return ""
	}
	out, err := m.gcm().Open(nil, iv, append(data, tag...), nil)
	if err != nil {
		return ""
	}
	return string(out)
}

// SavedPassword decrypts the stored sudo password ("" when none).
func (m *Manager) SavedPassword(ctx context.Context) string {
	st, err := m.settings.Get(ctx)
	if err != nil || st.MITMSudoEncrypted == "" {
		return ""
	}
	return m.decrypt(st.MITMSudoEncrypted)
}

// SudoPassword is the password the user gave earlier ("" when none).
func (m *Manager) SudoPassword(ctx context.Context) string { return m.anyPassword(ctx, "") }

func (m *Manager) anyPassword(ctx context.Context, given string) string {
	if given != "" {
		return given
	}
	if p := m.CachedPassword(); p != "" {
		return p
	}
	return m.SavedPassword(ctx)
}

func (m *Manager) update(ctx context.Context, fn func(*settings.Settings)) {
	st, err := m.settings.Get(ctx)
	if err == nil {
		fn(&st)
		err = m.settings.Save(ctx, st)
	}
	if err != nil {
		m.sys.errf("Failed to save settings: %v", err)
	}
}

// remember stores the state after a successful start.
func (m *Manager) remember(ctx context.Context, password string) {
	enc := ""
	if password != "" {
		enc = m.encrypt(password)
		m.SetCachedPassword(password)
	}
	m.update(ctx, func(s *settings.Settings) {
		s.MITMEnabled, s.MITMCertInstalled = true, true
		if enc != "" {
			s.MITMSudoEncrypted = enc
		}
	})
}

func (m *Manager) forgetPassword() {
	m.mu.Lock()
	m.password, m.restarting = "", true
	m.mu.Unlock()
	m.update(context.Background(), func(s *settings.Settings) { s.MITMSudoEncrypted = "" })
}

func (m *Manager) checkPassword(password string) error {
	err := m.sys.checkPassword(password)
	if err != nil {
		m.forgetPassword()
	}
	return err
}

func (m *Manager) IsWindows() bool         { return m.sys.goos == "windows" }
func (m *Manager) IsAdmin() bool           { return m.sys.isAdmin() }
func (m *Manager) NeedsSudoPassword() bool { return m.sys.needsPassword() }

// ---- processes ----

// commandLine returns the arguments of a process ("" when unknown).
func commandLine(pid int) string {
	if b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline"); err == nil {
		return strings.ReplaceAll(string(b), "\x00", " ")
	}
	out, _ := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "args=").Output()
	return string(out)
}

// savedPID returns the recorded proxy process if it still runs, removing a
// stale file. The command line is checked so a recycled PID is never signaled.
func (m *Manager) savedPID() int {
	b, err := os.ReadFile(m.dir.pidFile())
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if pid > 1 && pidExists(pid) && (m.IsWindows() || strings.Contains(commandLine(pid), ServerCommand)) {
		return pid
	}
	_ = os.Remove(m.dir.pidFile())
	return 0
}

func (m *Manager) kill(pid int, force bool, password string) {
	if m.IsWindows() {
		args := []string{"/PID", strconv.Itoa(pid), "/T"}
		if force {
			args = append(args, "/F")
		}
		c := exec.Command("taskkill", args...)
		hideWindow(c)
		_ = c.Run()
		return
	}
	sig := "TERM"
	if force {
		sig = "KILL"
	}
	cmd := fmt.Sprintf("pkill -%s -P %d 2>/dev/null; kill -%s %d 2>/dev/null; true", sig, pid, sig, pid)
	if _, err := m.sys.run(cmd, password); err != nil {
		_ = exec.Command("sh", "-c", cmd).Run()
	}
}

// killLeftover ends a proxy left by an earlier run.
func (m *Manager) killLeftover(password string) {
	if pid := m.savedPID(); pid != 0 {
		m.kill(pid, true, password)
		time.Sleep(500 * time.Millisecond)
	}
	_ = os.Remove(m.dir.pidFile())
	exe, err := os.Executable()
	if m.IsWindows() || err != nil {
		return
	}
	// "[ ]" keeps the pattern from matching the shell that runs pkill; the
	// gateway itself has no mitm-server argument.
	pattern := quoteSh(regexp.QuoteMeta(exe) + "[ ]" + ServerCommand)
	if exec.Command("sh", "-c", "pgrep -f "+pattern).Run() == nil {
		_, _ = m.sys.run("pkill -KILL -f "+pattern+" 2>/dev/null || true", password)
		time.Sleep(500 * time.Millisecond)
	}
}

// KillByPIDFile ends the proxy without prompting, before the binary is
// replaced or the app shuts down for an update.
func (m *Manager) KillByPIDFile() {
	m.mu.Lock()
	m.restarting = true // the exit is expected
	m.mu.Unlock()
	pid := m.savedPID()
	if pid == 0 {
		return
	}
	if m.IsWindows() {
		m.kill(pid, true, "")
	} else {
		cmd := fmt.Sprintf("pkill -KILL -P %d; kill -KILL %d", pid, pid)
		if exec.Command("sudo", "-n", "sh", "-c", cmd).Run() != nil {
			_ = exec.Command("sh", "-c", cmd).Run()
		}
	}
	_ = os.Remove(m.dir.pidFile())
}

var ssOwnerRe = regexp.MustCompile(`\(\("([^"]+)",pid=(\d+)`)

func lsofBin() string {
	for _, p := range []string{"/usr/sbin/lsof", "/usr/bin/lsof", "/sbin/lsof"} {
		if exists(p) {
			return p
		}
	}
	return "lsof"
}

// port443Owner finds the process listening on 443. The lookup runs through
// sudo because the owner is usually another user, whose sockets are hidden.
func (m *Manager) port443Owner(password string) *port.MITMPortOwner {
	if m.IsWindows() {
		out, err := powershell(`$c = Get-NetTCPConnection -LocalPort 443 -State Listen -ErrorAction SilentlyContinue | Select-Object -First 1; ` +
			`if ($c) { "$($c.OwningProcess) $((Get-Process -Id $c.OwningProcess).ProcessName)" }`)
		f := strings.Fields(out)
		if err != nil || len(f) == 0 {
			return nil
		}
		pid, _ := strconv.Atoi(f[0])
		if pid <= 4 {
			return nil
		}
		return &port.MITMPortOwner{PID: pid, Name: strings.Join(append(f[1:], ""), "")}
	}
	out, _ := m.sys.run(lsofBin()+" -nP -iTCP:443 -sTCP:LISTEN -t 2>/dev/null || true", password)
	if f := strings.Fields(out); len(f) > 0 {
		if pid, _ := strconv.Atoi(f[0]); pid > 0 {
			name, _ := exec.Command("ps", "-p", f[0], "-o", "comm=").Output()
			return &port.MITMPortOwner{PID: pid, Name: shortName(string(name))}
		}
	}
	// Linux without lsof.
	out, _ = m.sys.run("ss -Hltnp 'sport = :443' 2>/dev/null || true", password)
	if g := ssOwnerRe.FindStringSubmatch(out); g != nil {
		pid, _ := strconv.Atoi(g[2])
		return &port.MITMPortOwner{PID: pid, Name: g[1]}
	}
	return nil
}

func shortName(s string) string {
	s = strings.TrimSpace(s)
	s = s[strings.LastIndexByte(s, '/')+1:]
	if s == "" {
		return "unknown"
	}
	return s
}

func port443Free() bool {
	ln, err := net.Listen("tcp", "127.0.0.1:443")
	if err != nil {
		return false
	}
	ln.Close()
	return true
}

// ---- start / stop ----

// Status reports the proxy, certificate and DNS state.
func (m *Manager) Status(context.Context) port.MITMStatus {
	st := port.MITMStatus{DNSStatus: m.sys.dnsStatus(), CertExists: exists(m.dir.rootCert())}
	m.mu.Lock()
	c := m.child
	m.mu.Unlock()
	if c != nil && c.alive() {
		st.PID = c.cmd.Process.Pid
	} else {
		st.PID = m.savedPID()
	}
	st.Running = st.PID != 0
	st.CertTrusted = st.CertExists && m.sys.certInstalled(m.dir.rootCert())
	return st
}

func (m *Manager) routerBase(ctx context.Context) string {
	st, err := m.settings.Get(ctx)
	raw := strings.TrimSpace(st.MITMRouterBaseURL)
	if err != nil || raw == "" {
		return DefaultRouterBase
	}
	if u, err := url.Parse(raw); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return DefaultRouterBase
	}
	return strings.TrimRight(raw, "/")
}

func (m *Manager) lock() error {
	if err := m.dir.ensure(); err != nil {
		return err
	}
	claim := func() error {
		f, err := os.OpenFile(m.dir.lockFile(), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = f.WriteString(strconv.Itoa(os.Getpid()))
		return err
	}
	err := claim()
	if !errors.Is(err, os.ErrExist) {
		return err
	}
	b, _ := os.ReadFile(m.dir.lockFile())
	// Our own PID is stale too: starts within this process are serialized.
	if pid, _ := strconv.Atoi(strings.TrimSpace(string(b))); pid > 0 && pid != os.Getpid() && pidExists(pid) {
		return errors.New("MITM server is already starting (lock contention)")
	}
	_ = os.Remove(m.dir.lockFile())
	return claim()
}

// Start creates and trusts the CA if needed and starts the proxy (no DNS).
// It returns *port.MITMPortBusyError when another program holds port 443 and
// force is false.
func (m *Manager) Start(ctx context.Context, apiKey, password string, force bool) (int, error) {
	m.mu.Lock()
	switch {
	case m.starting:
		m.mu.Unlock()
		return 0, errors.New("MITM server is already starting (lock contention)")
	case m.child != nil && m.child.alive():
		m.mu.Unlock()
		return 0, errors.New("MITM server is already running")
	}
	m.starting = true
	m.mu.Unlock()
	defer func() { m.mu.Lock(); m.starting = false; m.mu.Unlock() }()

	m.syncAliases(ctx)
	if pid := m.savedPID(); pid != 0 {
		m.sys.logf("♻️ Reusing existing process (PID: %d)", pid)
		m.remember(ctx, password)
		return pid, nil
	}
	if err := m.checkPassword(password); err != nil {
		return 0, err
	}
	if err := m.lock(); err != nil {
		return 0, err
	}
	defer os.Remove(m.dir.lockFile())
	m.killLeftover(password)

	if !port443Free() {
		if owner := m.port443Owner(password); owner != nil {
			if !force {
				return 0, &port.MITMPortBusyError{Owner: *owner}
			}
			m.sys.logf("Killing process on port 443 (PID %d, name=%s)...", owner.PID, owner.Name)
			if m.IsWindows() {
				m.kill(owner.PID, true, "")
			} else {
				_, _ = m.sys.run("kill -9 "+strconv.Itoa(owner.PID), password)
			}
			time.Sleep(800 * time.Millisecond)
		}
	}
	if err := m.prepareCert(ctx, password); err != nil {
		return 0, err
	}
	c, err := m.spawn(apiKey, m.routerBase(ctx), password)
	if err != nil {
		return 0, fmt.Errorf("MITM server failed to start. %w", err)
	}
	if !waitHealthy(c, 8*time.Second) {
		m.mu.Lock()
		if m.child == c {
			m.child = nil // its exit is not a crash to recover from
		}
		m.mu.Unlock()
		if c.alive() {
			m.kill(c.cmd.Process.Pid, true, password)
		}
		_ = os.Remove(m.dir.pidFile())
		c.mu.Lock()
		reason := c.lastErr
		c.mu.Unlock()
		if reason == "" {
			reason = "Check sudo password or port 443 access."
			if o := m.port443Owner(password); o != nil {
				reason += " Port 443 already in use by " + o.Name + "."
			}
		}
		return 0, errors.New("MITM server failed to start. " + reason)
	}
	pid := c.cmd.Process.Pid
	m.setNodeCA(true)
	m.sys.logf("✅ Server healthy (PID: %d)", pid)
	for t, on := range m.sys.dnsStatus() {
		m.sys.logf("🌐 DNS %s: %s", t, map[bool]string{true: "✅ active", false: "❌ inactive"}[on])
	}
	m.remember(ctx, password)
	m.mu.Lock()
	m.restarting = false // a wrong password may have disabled restarts
	m.mu.Unlock()
	return pid, nil
}

func (m *Manager) prepareCert(ctx context.Context, password string) error {
	password = m.anyPassword(ctx, password)
	cert := m.dir.rootCert()
	if !exists(cert) || !exists(m.dir.rootKey()) || certExpired(cert) {
		if exists(cert) {
			m.sys.logf("🔐 Cert expired — uninstalling old cert...")
			_ = m.sys.uninstallCert(password, cert)
		}
		m.sys.logf("🔐 Generating Root CA...")
		_ = os.Remove(m.dir.rootKey())
		if err := m.dir.generateRootCA(); err != nil {
			return err
		}
	}
	if m.sys.certInstalled(cert) {
		m.sys.logf("🔐 Cert: already trusted ✅")
		return nil
	}
	if m.sys.goos == "linux" && !m.sys.sudoAvailable() {
		m.sys.logf("🔐 Cert: skipping system trust (no sudo). Install %s as a trusted CA on machines that use this proxy.", cert)
		return nil
	}
	if password == "" && m.sys.needsPassword() {
		return errors.New("Sudo password required to install Root CA certificate")
	}
	if err := m.sys.installCert(password, cert); err != nil {
		return fmt.Errorf("Failed to trust certificate: %w", err)
	}
	return nil
}

// lineWriter calls fn for every complete line.
type lineWriter struct {
	buf string
	fn  func(string)
}

func (w *lineWriter) Write(b []byte) (int, error) {
	w.buf += string(b)
	for {
		line, rest, ok := strings.Cut(w.buf, "\n")
		if !ok {
			return len(b), nil
		}
		w.buf = rest
		if line = strings.TrimSpace(line); line != "" {
			w.fn(line)
		}
	}
}

// spawn starts this binary as the proxy process, through sudo when present.
func (m *Manager) spawn(apiKey, base, password string) (*child, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	env := []string{"ROUTER_API_KEY=" + apiKey, "MITM_ROUTER_BASE=" + base, "NODE_ENV=production", "DATA_DIR=" + string(m.dir)}
	if h := os.Getenv("MITM_LISTEN_HOST"); h != "" {
		env = append(env, "MITM_LISTEN_HOST="+h)
	}
	var cmd *exec.Cmd
	if m.sys.sudoAvailable() {
		// sudo resets the environment, so the variables go on the command
		// line, with HOME of the unprivileged user.
		home, _ := os.UserHomeDir()
		line := "exec env"
		for _, e := range append([]string{"HOME=" + home}, env...) {
			line += " " + quoteSh(e)
		}
		if cmd, err = sudoCmd(password, "-E", "sh", "-c", line+" "+quoteSh(exe)+" "+ServerCommand); err != nil {
			return nil, err
		}
	} else {
		cmd = exec.Command(exe, ServerCommand)
		cmd.Dir = os.TempDir()
		cmd.Env = append(os.Environ(), env...)
	}
	hideWindow(cmd)
	c := &child{cmd: cmd, done: make(chan struct{})}
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdout = &lineWriter{fn: func(l string) { m.log.Info(l) }}
	cmd.Stderr = &lineWriter{fn: func(l string) {
		m.log.Error(l)
		c.mu.Lock()
		c.lastErr = l
		c.mu.Unlock()
		if !m.IsWindows() && wrongPasswordRe.MatchString(l) {
			// Forget it and do not retry with it.
			m.forgetPassword()
		}
	}}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	m.child, m.lastStart = c, time.Now()
	_ = os.WriteFile(m.dir.pidFile(), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
	go func() {
		_ = cmd.Wait()
		code := cmd.ProcessState.ExitCode()
		close(c.done)
		m.sys.logf("Server exited (code: %d)", code)
		m.mu.Lock()
		current := m.child == c
		if current {
			m.child = nil
			_ = os.Remove(m.dir.pidFile())
		}
		restart := current && code != 0 && !m.restarting && !m.starting
		m.mu.Unlock()
		if restart {
			m.restartLater(apiKey)
		}
	}()
	return c, nil
}

// waitHealthy polls the health endpoint until it answers or c exits.
func waitHealthy(c *child, timeout time.Duration) bool {
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} // loopback, our own CA
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); {
		if !c.alive() {
			return false
		}
		if resp, err := client.Get("https://127.0.0.1:" + listenPort + healthPath); err == nil {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			v, _ := parseJSON(b)
			return dig(v, "ok") == true && c.alive()
		}
		select {
		case <-c.done:
		case <-time.After(500 * time.Millisecond):
		}
	}
	return false
}

// restartLater retries a crashed proxy with growing delays, at most
// maxRestarts times in a row.
func (m *Manager) restartLater(apiKey string) {
	m.mu.Lock()
	if m.restarting {
		m.mu.Unlock()
		return
	}
	m.restarting = true
	if time.Since(m.lastStart) >= restartReset {
		m.restartCount = 0
	}
	m.mu.Unlock()
	defer func() { m.mu.Lock(); m.restarting = false; m.mu.Unlock() }()

	ctx := context.Background()
	for {
		m.mu.Lock()
		attempt := m.restartCount
		m.restartCount++
		m.mu.Unlock()
		if attempt >= maxRestarts {
			m.sys.errf("Max restart attempts reached. Giving up.")
			return
		}
		delay := restartDelays[min(attempt, len(restartDelays)-1)]
		m.sys.logf("Restarting in %s... (%d/%d)", delay, attempt+1, maxRestarts)
		time.Sleep(delay)
		if st, err := m.settings.Get(ctx); err == nil && !st.MITMEnabled {
			m.sys.logf("MITM disabled, skipping restart")
			return
		}
		password := m.anyPassword(ctx, "")
		if password == "" && !m.IsWindows() {
			m.sys.errf("No cached password, cannot auto-restart")
			return
		}
		if _, err := m.Start(ctx, apiKey, password, false); err != nil {
			m.sys.errf("Restart attempt %d/%d failed: %v", attempt+1, maxRestarts, err)
			continue
		}
		m.sys.logf("🔄 Restarted successfully")
		m.mu.Lock()
		m.restartCount = 0
		m.mu.Unlock()
		return
	}
}

// Stop ends the proxy and removes every DNS entry.
func (m *Manager) Stop(ctx context.Context, password string) error {
	if err := m.checkPassword(password); err != nil {
		return err
	}
	m.mu.Lock()
	m.restarting, m.restartCount = true, 0
	c := m.child
	m.mu.Unlock()
	m.sys.logf("⏹ Stopping server...")
	pid := 0
	if c != nil && c.alive() {
		pid = c.cmd.Process.Pid
	} else {
		pid = m.savedPID()
	}
	gone := func() bool {
		if c != nil {
			return !c.alive()
		}
		return !pidExists(pid)
	}
	if pid != 0 {
		m.sys.logf("Killing server (PID: %d)...", pid)
		m.kill(pid, false, password)
		for i := 0; i < 20 && !gone(); i++ {
			time.Sleep(100 * time.Millisecond)
		}
		if !gone() {
			m.kill(pid, true, password)
		}
	}
	if m.IsWindows() {
		if err := m.cleanHostsWindows(); err != nil {
			m.sys.errf("Failed to clean hosts: %v", err)
		}
	} else {
		m.sys.removeAllDNS(password)
	}
	m.setNodeCA(false)
	_ = os.Remove(m.dir.pidFile())
	_ = os.Remove(m.dir.lockFile())
	m.update(ctx, func(s *settings.Settings) { s.MITMEnabled = false })
	m.mu.Lock()
	m.child, m.restarting = nil, false
	m.mu.Unlock()
	return nil
}

func (m *Manager) cleanHostsWindows() error {
	if m.sys.isAdmin() {
		m.sys.removeAllDNSNow()
		return nil
	}
	quoted := []string{}
	for _, h := range allToolHosts() {
		quoted = append(quoted, quotePS(h))
	}
	file := quotePS(m.sys.hostsFile)
	return m.sys.elevated("$hosts = @(" + strings.Join(quoted, ",") + ")\n$lines = Get-Content -LiteralPath " + file + "\n" +
		"$filtered = $lines | Where-Object { $line = $_; -not ($hosts | Where-Object { $line -match [regex]::Escape($_) }) }\n" +
		"Set-Content -LiteralPath " + file + " -Value $filtered\nipconfig /flushdns | Out-Null")
}

// setNodeCA makes GUI Node apps (Electron IDEs) trust the CA on macOS and
// Windows, or undoes it.
func (m *Manager) setNodeCA(on bool) {
	var c *exec.Cmd
	switch {
	case m.sys.goos == "darwin" && on:
		c = exec.Command("launchctl", "setenv", "NODE_EXTRA_CA_CERTS", m.dir.rootCert())
	case m.sys.goos == "darwin":
		c = exec.Command("launchctl", "unsetenv", "NODE_EXTRA_CA_CERTS")
	case m.sys.goos == "windows" && on:
		c = exec.Command("setx", "NODE_EXTRA_CA_CERTS", m.dir.rootCert())
	case m.sys.goos == "windows":
		c = exec.Command("reg", "delete", `HKCU\Environment`, "/F", "/V", "NODE_EXTRA_CA_CERTS")
	default:
		return
	}
	hideWindow(c)
	if err := c.Run(); err != nil {
		m.sys.logf("NODE_EXTRA_CA_CERTS: %v", err)
	}
}

// SetDNS turns the redirect of one tool on (needs a running proxy) or off.
func (m *Manager) SetDNS(ctx context.Context, tool string, on bool, password string) error {
	if on && !m.Status(ctx).Running {
		return errors.New("MITM server is not running. Start the server first.")
	}
	if err := m.sys.setDNS(tool, on, m.anyPassword(ctx, password)); err != nil {
		return err
	}
	m.update(ctx, func(s *settings.Settings) {
		next := map[string]bool{tool: on}
		for k, v := range s.DNSToolEnabled {
			if k != tool {
				next[k] = v
			}
		}
		s.DNSToolEnabled = next
	})
	return nil
}

// TrustCert installs the existing CA in the system trust store.
func (m *Manager) TrustCert(ctx context.Context, password string) error {
	cert := m.dir.rootCert()
	if !exists(cert) {
		return errors.New("Root CA not found. Start server first to generate it.")
	}
	if m.sys.goos == "linux" && !m.sys.sudoAvailable() {
		m.sys.logf("🔐 Cert: system trust unavailable (no sudo). Use file: %s", cert)
		return nil
	}
	password = m.anyPassword(ctx, password)
	if password == "" && m.sys.needsPassword() {
		return errors.New("Sudo password required to trust certificate")
	}
	if err := m.sys.installCert(password, cert); err != nil {
		return err
	}
	if password != "" {
		m.SetCachedPassword(password)
	}
	return nil
}

// ---- model aliases ----

// Aliases returns the model map of one tool ({} when unset).
func (m *Manager) Aliases(ctx context.Context, tool string) (json.RawMessage, error) {
	all, err := m.AllAliases(ctx)
	if err != nil {
		return nil, err
	}
	if v, ok := all[tool]; ok {
		return v, nil
	}
	return json.RawMessage("{}"), nil
}

func (m *Manager) AllAliases(ctx context.Context) (map[string]json.RawMessage, error) {
	return m.aliases.MITMAliases(ctx)
}

// SetAliases stores the non-empty mappings of a tool and refreshes the cache
// file the proxy reads.
func (m *Manager) SetAliases(ctx context.Context, tool string, mappings json.RawMessage) (json.RawMessage, error) {
	v, err := parseJSON(mappings)
	in, ok := v.(*object)
	if err != nil || !ok {
		return nil, errors.New("mappings must be an object")
	}
	filtered := obj()
	for _, k := range in.keys {
		if !truthy(in.vals[k]) {
			continue
		}
		s, ok := in.vals[k].(string)
		if !ok {
			return nil, fmt.Errorf("mapping %q must be a string", k)
		}
		if s = jsTrim(s); s != "" {
			filtered.set(k, s)
		}
	}
	raw := json.RawMessage(stringify(filtered))
	if err := m.aliases.SetMITMAliases(ctx, tool, raw); err != nil {
		return nil, err
	}
	m.syncAliases(ctx)
	return raw, nil
}

// syncAliases writes the database map to the cache file.
func (m *Manager) syncAliases(ctx context.Context) {
	all, err := m.AllAliases(ctx)
	if err == nil {
		out := obj()
		for t, raw := range all {
			if v, perr := parseJSON(raw); perr == nil {
				out.set(t, v)
			}
		}
		err = m.dir.writeAliases(out)
	}
	if err != nil {
		m.sys.errf("alias cache: %v", err)
	}
}

// ---- app lifecycle ----

// AutoStart brings the proxy and its DNS entries back when it was on.
func (m *Manager) AutoStart(ctx context.Context, apiKey func(context.Context) string) {
	st, err := m.settings.Get(ctx)
	if err != nil || !st.MITMEnabled {
		return
	}
	m.syncAliases(ctx)
	if m.Status(ctx).Running {
		return
	}
	password := m.SavedPassword(ctx)
	if password == "" && !m.IsWindows() {
		m.sys.logf("MITM was enabled but no saved password found, skipping auto-start")
		return
	}
	key := apiKey(ctx)
	if key == "" {
		key = PlaceholderKey
	}
	m.sys.logf("MITM was enabled, auto-starting...")
	if _, err := m.Start(ctx, key, password, false); err != nil {
		m.sys.errf("auto-start failed: %v", err)
		return
	}
	for _, t := range tools {
		if st.DNSToolEnabled[t] {
			if err := m.sys.setDNS(t, true, password); err != nil {
				m.sys.errf("DNS %s: restore failed — %v", t, err)
			}
		}
	}
}

// Cleanup removes the DNS entries at gateway exit when permitted.
func (m *Manager) Cleanup() { m.sys.removeAllDNSNow() }
