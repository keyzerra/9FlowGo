package headroom

// Process manager for a local Headroom proxy (from 9router
// src/lib/headroom/{detect,process}.js and src/app/api/headroom/*). The
// proxy is started from the operator's installed `headroom` CLI; 9FlowGo
// only stops a process whose PID it recorded itself.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/proc"
)

// Extras are the optional compression extras and the packages that mark them.
var Extras = map[string][]string{"code": {"tree-sitter", "tree-sitter-language-pack"}, "ml": {"torch", "huggingface-hub"}}

// ExtraNames lists Extras in display order.
var ExtraNames = []string{"code", "ml"}

// Error carries a machine-readable code.
type Error struct {
	Code string
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

func coded(code, format string, a ...any) error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, a...)}
}

// Manager runs the proxy.
type Manager struct {
	Dir string // data dir for pid and logs

	mu sync.Mutex
}

func (m *Manager) pidFile() string    { return filepath.Join(m.Dir, "proxy.pid") }
func (m *Manager) logFile() string    { return filepath.Join(m.Dir, "proxy.log") }
func (m *Manager) installLog() string { return filepath.Join(m.Dir, "install.log") }
func (m *Manager) ensureDir() error   { return os.MkdirAll(m.Dir, 0o700) }
func extendedPath() string {
	return strings.Join(append(extraBins(), os.Getenv("PATH")), string(os.PathListSeparator))
}
func lookPathExt(name string) string {
	for _, dir := range filepath.SplitList(extendedPath()) {
		if dir == "" {
			continue
		}
		cands := []string{filepath.Join(dir, name)}
		if runtime.GOOS == "windows" {
			cands = []string{filepath.Join(dir, name+".exe"), filepath.Join(dir, name+".cmd")}
		}
		for _, c := range cands {
			if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
				return c
			}
		}
	}
	return ""
}

func extraBins() []string {
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		la, ad := os.Getenv("LOCALAPPDATA"), os.Getenv("APPDATA")
		var out []string
		for _, v := range []string{"313", "312", "311", "310"} {
			out = append(out, filepath.Join(la, "Programs", "Python", "Python"+v, "Scripts"))
		}
		return append(out, filepath.Join(ad, "Python", "Python313", "Scripts"))
	}
	out := []string{"/usr/local/bin", "/opt/homebrew/bin"}
	for _, v := range []string{"3.13", "3.12", "3.11", "3.10"} {
		out = append(out, "/Library/Frameworks/Python.framework/Versions/"+v+"/bin")
	}
	return append(out, filepath.Join(home, ".local", "bin"), "/usr/bin", "/bin")
}

// Binary returns the headroom CLI path, or "".
func Binary() string { return lookPathExt("headroom") }

var pyVersion = regexp.MustCompile(`(\d+)\.(\d+)`)

func run(ctx context.Context, timeout time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "PATH="+extendedPath())
	return cmd.Output()
}

// Python returns a Python >= 3.10, preferring one with headroom-ai installed.
func Python(ctx context.Context) string {
	var cands []string
	if bin := Binary(); bin != "" {
		dirs := []string{filepath.Dir(bin)}
		if real, err := filepath.EvalSymlinks(bin); err == nil && filepath.Dir(real) != dirs[0] {
			dirs = append([]string{filepath.Dir(real)}, dirs...)
		}
		for _, d := range dirs {
			for _, n := range []string{"python3", "python3.13", "python"} {
				if runtime.GOOS == "windows" {
					n += ".exe"
				}
				cands = append(cands, filepath.Join(d, n))
			}
		}
	}
	names := []string{"python3.13", "python3.12", "python3.11", "python3.10", "python3", "python"}
	for _, n := range names {
		if p := lookPathExt(n); p != "" {
			cands = append(cands, p)
		}
	}
	fallback := ""
	for _, c := range cands {
		out, err := run(ctx, 8*time.Second, c, "--version")
		if err != nil {
			continue
		}
		mm := pyVersion.FindStringSubmatch(string(out))
		if mm == nil {
			continue
		}
		maj, _ := strconv.Atoi(mm[1])
		min, _ := strconv.Atoi(mm[2])
		if maj < 3 || (maj == 3 && min < 10) {
			continue
		}
		if fallback == "" {
			fallback = c
		}
		if _, err := run(ctx, 8*time.Second, c, "-m", "pip", "show", "headroom-ai"); err == nil {
			return c
		}
	}
	return fallback
}

// InstalledExtras reports headroom-ai's version and extras.
func InstalledExtras(ctx context.Context, py string) map[string]any {
	none := map[string]any{"installed": false, "version": nil, "extras": map[string]bool{"code": false, "ml": false}}
	if py == "" {
		return none
	}
	out, err := run(ctx, 15*time.Second, py, "-m", "pip", "list", "--format=json", "--disable-pip-version-check")
	if err != nil {
		return none
	}
	var pkgs []struct{ Name, Version string }
	if json.Unmarshal(out, &pkgs) != nil {
		return none
	}
	names := map[string]string{}
	for _, p := range pkgs {
		names[strings.ToLower(p.Name)] = p.Version
	}
	v, ok := names["headroom-ai"]
	if !ok {
		return none
	}
	extras := map[string]bool{}
	for _, e := range ExtraNames {
		for _, mk := range Extras[e] {
			if _, ok := names[mk]; ok {
				extras[e] = true
			}
		}
		if !extras[e] {
			extras[e] = false
		}
	}
	return map[string]any{"installed": true, "version": v, "extras": extras}
}

// IsLoopbackURL reports whether the proxy URL is on this machine.
func IsLoopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch strings.Trim(u.Hostname(), "[]") {
	case "localhost", "127.0.0.1", "::1", "0.0.0.0":
		return true
	}
	return false
}

// Running probes {url}/health.
func Running(ctx context.Context, raw string) bool {
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(raw, "/")+"/health", nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode < 300
}

// Status is the dashboard status.
func (m *Manager) Status(ctx context.Context, proxyURL string) map[string]any {
	bin := Binary()
	py := Python(ctx)
	local := IsLoopbackURL(proxyURL)
	ex := map[string]any{"version": nil, "extras": map[string]bool{"code": false, "ml": false}}
	if bin != "" {
		ex = InstalledExtras(ctx, py)
	}
	var managed any
	if pid := m.ManagedPID(); pid > 0 {
		managed = pid
	}
	return map[string]any{"installed": bin != "", "path": nilIfEmpty(bin), "running": Running(ctx, proxyURL), "python": nilIfEmpty(py),
		"localUrl": local, "canStart": bin != "" && local, "version": ex["version"], "extras": ex["extras"], "url": proxyURL, "managedPid": managed}
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (m *Manager) readPID() int {
	b, err := os.ReadFile(m.pidFile())
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n
}

// ManagedPID returns the recorded PID if that process is alive.
func (m *Manager) ManagedPID() int {
	pid := m.readPID()
	if pid > 0 && proc.Alive(pid) {
		return pid
	}
	return 0
}

// PortOf returns the URL's port (default 8787).
func PortOf(raw string) int {
	if u, err := url.Parse(raw); err == nil {
		if p, err := strconv.Atoi(u.Port()); err == nil && p > 0 && p < 65536 {
			return p
		}
	}
	return 8787
}

// Start launches `headroom proxy --port N` unless a managed one runs.
func (m *Manager) Start(port int, codeAware, kompress bool) (map[string]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.start(port, codeAware, kompress)
}

func (m *Manager) start(port int, codeAware, kompress bool) (map[string]any, error) {
	bin := Binary()
	if bin == "" {
		return nil, coded("NOT_INSTALLED", "Headroom CLI not installed")
	}
	if pid := m.ManagedPID(); pid > 0 {
		return map[string]any{"pid": pid, "alreadyRunning": true}, nil
	}
	if port <= 0 || port >= 65536 {
		port = 8787
	}
	if err := m.ensureDir(); err != nil {
		return nil, err
	}
	logf, err := os.OpenFile(m.logFile(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	args := []string{"proxy", "--port", strconv.Itoa(port)}
	if codeAware {
		args = append(args, "--code-aware")
	}
	if !kompress {
		args = append(args, "--disable-kompress")
	}
	cmd := exec.Command(bin, args...)
	cmd.Stdout, cmd.Stderr = logf, logf
	proc.Detach(cmd)
	if err := cmd.Start(); err != nil {
		logf.Close()
		return nil, coded("SPAWN_FAILED", "Failed to spawn headroom proxy: %v", err)
	}
	pid := cmd.Process.Pid
	_ = os.WriteFile(m.pidFile(), []byte(strconv.Itoa(pid)), 0o600)
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait(); logf.Close() }()
	select {
	case err := <-exited:
		_ = os.Remove(m.pidFile())
		return nil, coded("EARLY_EXIT", "headroom proxy exited early (%v) — see headroom/proxy.log", err)
	case <-time.After(8 * time.Second):
	}
	return map[string]any{"pid": pid, "alreadyRunning": false}, nil
}

// Stop terminates the managed proxy (only the PID 9FlowGo recorded).
func (m *Manager) Stop() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stop(false)
}

func (m *Manager) stop(wait bool) map[string]any {
	pid := m.ManagedPID()
	_ = os.Remove(m.pidFile())
	if pid == 0 {
		return map[string]any{"stopped": false, "reason": "not_running"}
	}
	p, err := os.FindProcess(pid)
	if err == nil {
		_ = proc.Terminate(p)
		kill := func() {
			if proc.Alive(pid) {
				_ = p.Kill()
			}
		}
		if wait {
			for i := 0; i < 30 && proc.Alive(pid); i++ {
				time.Sleep(100 * time.Millisecond)
			}
			kill()
		} else {
			time.AfterFunc(2*time.Second, kill)
		}
	}
	return map[string]any{"stopped": true, "pid": pid}
}

// Restart stops and starts the proxy.
func (m *Manager) Restart(port int, codeAware, kompress bool) (map[string]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stop(true)
	return m.start(port, codeAware, kompress)
}

// LogTail returns the last lines of the install log.
func (m *Manager) LogTail(n int) string {
	b, err := os.ReadFile(m.installLog())
	if err != nil {
		return ""
	}
	lines := strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' || r == '\r' })
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func validExtras(in []string) []string {
	var out []string
	for _, e := range in {
		if _, ok := Extras[e]; ok {
			out = append(out, e)
		}
	}
	return out
}

func (m *Manager) pip(ctx context.Context, py string, args ...string) error {
	if err := m.ensureDir(); err != nil {
		return err
	}
	logf, err := os.OpenFile(m.installLog(), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, py, append([]string{"-m", "pip"}, args...)...)
	cmd.Stdout, cmd.Stderr = logf, logf
	return cmd.Run()
}

// InstallExtras runs `pip install --upgrade headroom-ai[proxy,<extras>]`.
func (m *Manager) InstallExtras(ctx context.Context, extras []string) (map[string]any, error) {
	req := validExtras(extras)
	py := Python(ctx)
	if py == "" {
		return nil, coded("NO_PYTHON", "Python >= 3.10 not found")
	}
	if Binary() == "" {
		return nil, coded("NOT_INSTALLED", "headroom-ai not installed (run `pip install headroom-ai[proxy]` first)")
	}
	spec := "headroom-ai[" + strings.Join(append([]string{"proxy"}, req...), ",") + "]"
	if err := m.pip(ctx, py, "install", "--upgrade", spec); err != nil {
		return nil, coded("INSTALL_FAILED", "pip install failed (%v) — see headroom/install.log", err)
	}
	out := InstalledExtras(ctx, py)
	out["success"], out["code"], out["spec"] = true, 0, spec
	return out, nil
}

// UninstallExtras removes the marker packages of the given extras.
func (m *Manager) UninstallExtras(ctx context.Context, extras []string) (map[string]any, error) {
	req := validExtras(extras)
	py := Python(ctx)
	if py == "" {
		return nil, coded("NO_PYTHON", "Python >= 3.10 not found")
	}
	seen := map[string]bool{}
	var pkgs []string
	for _, e := range req {
		for _, p := range Extras[e] {
			if !seen[p] {
				seen[p] = true
				pkgs = append(pkgs, p)
			}
		}
	}
	if len(pkgs) == 0 {
		return nil, coded("INVALID_EXTRAS", "No valid extras to remove")
	}
	if err := m.pip(ctx, py, append([]string{"uninstall", "-y"}, pkgs...)...); err != nil {
		return nil, coded("UNINSTALL_FAILED", "pip uninstall failed (%v) — see headroom/install.log", err)
	}
	out := InstalledExtras(ctx, py)
	out["success"], out["code"], out["removed"] = true, 0, pkgs
	return out, nil
}

// ExtrasStatus is GET /api/headroom/extras.
func (m *Manager) ExtrasStatus(ctx context.Context) map[string]any {
	out := InstalledExtras(ctx, Python(ctx))
	out["available"] = ExtraNames
	return out
}

// CodeOf returns an Error's code ("" otherwise).
func CodeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}
