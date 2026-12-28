package toolbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/proc"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Manager installs tools for one user.
type Manager struct {
	Home   string
	Root   string // our folder for Node.js and the tools
	BinDir string // where the starters go
	HTTP   *http.Client
	// GOOS and GOARCH are those of the running program.
	GOOS, GOARCH string

	work sync.Mutex // one installation at a time
	mu   sync.Mutex
	jobs map[string]*Job
}

// Job is what is being done with a tool, or how it last failed.
type Job struct {
	Running bool   `json:"running"`
	Action  string `json:"action"`
	Step    string `json:"step,omitempty"`
	Line    string `json:"line,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Tool is the state of one tool.
type Tool struct {
	// Kind: install (we can), extension (into VS Code), page, retired.
	Kind      string `json:"kind"`
	Installed bool   `json:"installed"`
	Managed   bool   `json:"managed"` // installed by us
	Version   string `json:"version,omitempty"`
	Path      string `json:"path,omitempty"`
	// Folder holds the program, or will once we install it. InOurs: it is
	// below Root, so it goes when 9FlowGo's data goes.
	Folder   string   `json:"folder,omitempty"`
	InOurs   bool     `json:"inOurs"`
	Commands []string `json:"commands,omitempty"`
	Page     string   `json:"page,omitempty"`
	Reason   string   `json:"reason,omitempty"` // why it cannot be installed here
	Note     string   `json:"note,omitempty"`
	// SharedWith are other apps that use the same settings and conversations.
	SharedWith string `json:"sharedWith,omitempty"`
	HasData    bool   `json:"hasData"` // uninstalling can remove its data too
	Job        *Job   `json:"job,omitempty"`
}

// record is kept in the folder of an installed tool.
type record struct {
	Version string   `json:"version"`
	Bins    []string `json:"bins"`
}

const recordFile = ".9flow-go.json"

// New returns a Manager for this computer.
func New(home, root string) *Manager {
	m := &Manager{Home: home, Root: root, BinDir: filepath.Join(home, ".local", "bin"), GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
		HTTP: &http.Client{Transport: http.DefaultTransport}}
	if m.windows() {
		// The folder of install.ps1, which is in the user's PATH already.
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			m.BinDir = filepath.Join(la, "Programs", "9FlowGo")
		}
	}
	return m
}

func (m *Manager) windows() bool            { return m.GOOS == "windows" }
func (m *Manager) app(id string) string     { return filepath.Join(m.Root, "apps", id) }
func (m *Manager) logFile(id string) string { return filepath.Join(m.Root, "logs", id+".log") }
func exists(path string) bool               { _, err := os.Stat(path); return err == nil }

func (m *Manager) record(id string) (r record, ok bool) {
	b, err := os.ReadFile(filepath.Join(m.app(id), recordFile))
	return r, err == nil && json.Unmarshal(b, &r) == nil
}

func (m *Manager) starter(bin string) string {
	if m.windows() {
		bin += ".cmd"
	}
	return filepath.Join(m.BinDir, bin)
}

// Tools reports every tool the page knows.
func (m *Manager) Tools() map[string]Tool {
	out := make(map[string]Tool, len(specs))
	for id := range specs {
		out[id] = m.Tool(id)
	}
	return out
}

// Tool reports one tool.
func (m *Manager) Tool(id string) Tool {
	s := specs[id]
	t := Tool{Kind: "install", Page: s.page, Commands: s.bins, Note: s.note,
		SharedWith: sharedWith[id], HasData: len(userData[id]) > 0}
	m.mu.Lock()
	if j := m.jobs[id]; j != nil {
		c := *j
		t.Job = &c
	}
	m.mu.Unlock()
	if t.Job != nil && t.Job.Running && t.Job.Line == "" {
		if s.npm != "" { // npm says nothing during a long download
			if n := Size(m.app(id)+".new", filepath.Join(m.Root, "cache")); t.Job.Step == "install" && n > 1<<20 {
				t.Job.Line = fmt.Sprintf("%d MB", n>>20)
			}
		} else {
			t.Job.Line = lastLine(m.logFile(id))
		}
	}
	switch {
	case s.retired:
		t.Kind = "retired"
		return t
	case s.page != "":
		t.Kind = "page"
		return t
	case s.vscode != "":
		t.Kind = "extension"
		t.Version = m.extension(s.vscode)
		t.Installed = t.Version != ""
		_, t.Managed = m.record(id)
		t.Managed = t.Managed && t.Installed
		if m.code() == "" {
			t.Reason = "VS Code was not found on this computer"
		}
		return t
	}
	t.Folder, t.InOurs = m.app(id), true
	if s.hermes {
		t.Folder, t.InOurs = m.hermesHome(), false
	}
	if r, ok := m.record(id); ok {
		t.Installed, t.Managed, t.Version = true, true, r.Version
		t.Path = m.starter(s.bins[0])
		if s.hermes {
			t.Path = m.hermesBin()
		}
		return t
	}
	if p := m.elsewhere(s.bins[0]); p != "" {
		t.Installed, t.Path, t.Folder, t.InOurs = true, p, "", false
		return t
	}
	t.Reason = m.unsupported(s)
	return t
}

func (m *Manager) unsupported(s spec) string {
	switch {
	case s.github != nil && s.github.asset(m.GOOS, m.GOARCH) == "", s.devin && devinTarget(m.GOOS, m.GOARCH) == "":
		return "its makers offer no version for this kind of computer"
	case s.npm != "" && nodeName(m.GOOS, m.GOARCH) == "":
		return "Node.js offers no version for this kind of computer"
	case s.npm != "" && m.GOOS == "linux" && musl():
		return "it needs a Linux with glibc"
	case s.hermes && !m.windows():
		if _, err := exec.LookPath("git"); err != nil {
			return "it needs git. Install git first"
		}
	}
	return ""
}

func musl() bool {
	l, _ := filepath.Glob("/lib/ld-musl-*")
	return len(l) > 0
}

// elsewhere finds a tool the user installed.
func (m *Manager) elsewhere(bin string) string {
	p, err := exec.LookPath(bin)
	if err != nil {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if m.ours(p) {
		return "" // a starter whose tool is gone
	}
	return p
}

// ours reports whether a file is one of our starters.
func (m *Manager) ours(path string) bool {
	b, err := os.ReadFile(path)
	return err == nil && len(b) < 4096 && strings.Contains(string(b), starterMark)
}

// Run begins an action (install, update or uninstall) and returns. data makes
// uninstall remove the settings and conversations too.
func (m *Manager) Run(id, action string, data bool) error {
	s, ok := specs[id]
	if !ok {
		return fmt.Errorf("%w: unknown tool %q", shared.ErrNotFound, id)
	}
	t := m.Tool(id)
	switch {
	case t.Kind != "install" && t.Kind != "extension":
		return fmt.Errorf("%w: this app is installed from its own page", shared.ErrInvalid)
	case action == "install" && t.Installed && !t.Managed:
		return fmt.Errorf("%w: it is already installed at %s", shared.ErrConflict, t.Path)
	case action == "install" && t.Reason != "":
		return fmt.Errorf("%w: %s", shared.ErrInvalid, t.Reason)
	case (action == "update" || action == "uninstall") && !t.Managed:
		return fmt.Errorf("%w: 9FlowGo did not install this tool, so it leaves it alone", shared.ErrConflict)
	case action != "install" && action != "update" && action != "uninstall":
		return fmt.Errorf("%w: action must be install, update or uninstall", shared.ErrInvalid)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.jobs == nil {
		m.jobs = map[string]*Job{}
	}
	if j := m.jobs[id]; j != nil && j.Running {
		return fmt.Errorf("%w: it is still being worked on", shared.ErrConflict)
	}
	m.jobs[id] = &Job{Running: true, Action: action, Step: "waiting"}
	_ = os.Remove(m.logFile(id))
	go func() {
		m.work.Lock()
		defer m.work.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
		defer cancel()
		unlock, err := m.lock(ctx)
		if err == nil {
			defer unlock()
			m.sweep()
		}
		if err != nil {
			// said below
		} else if action == "uninstall" {
			m.step(id, "remove")
			if err = m.uninstall(ctx, id, s); err == nil && data {
				m.step(id, "data")
				err = m.removeData(id)
			}
		} else {
			err = m.install(ctx, id, s)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if err == nil {
			delete(m.jobs, id)
			return
		}
		m.jobs[id] = &Job{Action: action, Error: err.Error()}
	}()
	return nil
}

// lock keeps the dashboard and the terminal from working on the tools at the
// same time. It lies beside Root, which goes with the last tool.
func (m *Manager) lock(ctx context.Context) (unlock func(), err error) {
	if err := os.MkdirAll(filepath.Dir(m.Root), 0o700); err != nil {
		return nil, err
	}
	for {
		unlock, ok, err := proc.TryLock(m.Root + ".lock")
		if err != nil || ok {
			return unlock, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// sweep removes what an installation left that was cut off, as when its
// terminal was closed. Only with the lock.
func (m *Manager) sweep() {
	for _, p := range []string{filepath.Join("apps", "*.new"), "node.new", "download-*"} {
		left, _ := filepath.Glob(filepath.Join(m.Root, p))
		for _, l := range left {
			_ = os.RemoveAll(l)
		}
	}
}

func (m *Manager) step(id, name string) {
	m.mu.Lock()
	if j := m.jobs[id]; j != nil {
		j.Step, j.Line = name, ""
	}
	m.mu.Unlock()
}

func (m *Manager) line(id, line string) {
	m.mu.Lock()
	if j := m.jobs[id]; j != nil {
		j.Line = line
	}
	m.mu.Unlock()
}

func (m *Manager) install(ctx context.Context, id string, s spec) error {
	switch {
	case s.vscode != "":
		m.step(id, "install")
		if err := m.codeRun(ctx, id, "--install-extension", s.vscode, "--force"); err != nil {
			return err
		}
		return m.save(m.app(id), record{Version: m.extension(s.vscode)})
	case s.hermes:
		return m.installHermes(ctx, id)
	}
	for _, b := range s.bins {
		if at := m.starter(b); exists(at) && !m.ours(at) {
			return fmt.Errorf("%w: %s is there already and is not from 9FlowGo", shared.ErrConflict, at)
		}
	}
	// Made beside the old one, so that a failed update leaves that in place.
	next := m.app(id) + ".new"
	if err := os.RemoveAll(next); err != nil {
		return err
	}
	if err := os.MkdirAll(next, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(next)
	var version string
	var targets map[string]string // command → file, relative to the folder
	var err error
	switch {
	case s.npm != "":
		version, targets, err = m.npmInstall(ctx, id, s, next)
	case s.github != nil:
		version, targets, err = m.githubInstall(ctx, id, s, next)
	case s.devin:
		version, targets, err = m.devinInstall(ctx, id, next)
	}
	if err != nil {
		return err
	}
	if err := m.save(next, record{Version: version, Bins: s.bins}); err != nil {
		return err
	}
	if err := m.swap(next, m.app(id)); err != nil {
		return err
	}
	m.step(id, "finish")
	for bin, file := range targets {
		if err := m.writeStarter(bin, filepath.Join(m.app(id), file), s); err != nil {
			return err
		}
	}
	return m.addToPath(ctx)
}

func (m *Manager) save(dir string, r record) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, recordFile), b, 0o600)
}

// swap puts the folder next in the place of dir.
func (m *Manager) swap(next, dir string) error {
	old := dir + ".old"
	if err := os.RemoveAll(old); err != nil {
		return inUse(err)
	}
	// Longer for the new one: scanning thousands of files takes its time.
	if err := rename(dir, old, 5*time.Second); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return inUse(err)
	}
	if err := rename(next, dir, time.Minute); err != nil {
		_ = os.Rename(old, dir)
		return err
	}
	_ = os.RemoveAll(old)
	return nil
}

func rename(from, to string, limit time.Duration) error {
	return proc.Patiently(limit, func() error { return os.Rename(from, to) })
}

func inUse(err error) error {
	return fmt.Errorf("%w: the tool is still running. Close it, then try again (%v)", shared.ErrConflict, err)
}

func (m *Manager) uninstall(ctx context.Context, id string, s spec) error {
	switch {
	case s.vscode != "":
		if err := m.codeRun(ctx, id, "--uninstall-extension", s.vscode); err != nil {
			return err
		}
	case s.hermes:
		if err := m.uninstallHermes(ctx, id); err != nil {
			return err
		}
	}
	// Moved first: on Windows a running tool is found out before anything is gone.
	dir, old := m.app(id), m.app(id)+".old"
	_ = os.RemoveAll(old)
	if err := rename(dir, old, 5*time.Second); err != nil {
		return inUse(err)
	}
	for _, b := range s.bins {
		if at := m.starter(b); m.ours(at) {
			if err := os.Remove(at); err != nil {
				return err
			}
		}
	}
	if err := proc.Patiently(10*time.Second, func() error { return os.RemoveAll(old) }); err != nil {
		return err
	}
	_ = os.Remove(m.logFile(id))
	m.clean()
	return m.removeLeftovers(s)
}

func (m *Manager) removeLeftovers(s spec) error {
	base := m.Home
	if s.hermes {
		base = m.hermesHome()
	}
	var errs []error
	for _, l := range s.leftovers {
		errs = append(errs, removeAll(filepath.Join(base, filepath.FromSlash(l))))
	}
	return errors.Join(errs...)
}

// clean removes what no installed tool needs.
func (m *Manager) clean() {
	_ = os.RemoveAll(filepath.Join(m.Root, "cache"))
	left, node := 0, false
	for id, s := range specs {
		if _, ok := m.record(id); ok {
			left++
			node = node || s.npm != ""
		}
	}
	if !node {
		_ = os.RemoveAll(filepath.Join(m.Root, "node"))
	}
	if left == 0 {
		_ = os.RemoveAll(filepath.Join(m.Root, "logs"))
		_ = os.Remove(filepath.Join(m.Root, "apps"))
		_ = os.Remove(m.Root)
	}
}

// private are the settings of 9FlowGo that no other program should get.
var private = map[string]bool{"ADMIN_TOKEN": true, "API_KEY_SECRET": true, "JWT_SECRET": true, "INITIAL_PASSWORD": true,
	"SHUTDOWN_SECRET": true, "MACHINE_ID": true, "MACHINE_ID_SALT": true, "CLOUDFLARE_TUNNEL_TOKEN": true, "ROUTER_API_KEY": true,
	"ROUTER_PASSWORD": true, "DATA_DIR": true, "PORT": true, "HOSTNAME": true, "BASE_URL": true, "PUBLIC_URL": true}

// Environ is the environment without those, and with extra.
func Environ(extra ...string) []string {
	var out []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		low := strings.ToLower(name)
		if !private[strings.ToUpper(name)] && !strings.HasPrefix(low, "npm_config_") && low != "node_options" {
			out = append(out, kv)
		}
	}
	return append(out, extra...)
}

// run writes the output of a command to the tool's log.
func (m *Manager) run(ctx context.Context, id, dir string, env []string, name string, args ...string) error {
	if err := os.MkdirAll(filepath.Dir(m.logFile(id)), 0o700); err != nil {
		return err
	}
	logf, err := os.OpenFile(m.logFile(id), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, env, logf, logf
	proc.Hide(cmd)
	cmd.WaitDelay = 10 * time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("it failed (%v): %s. The whole log is in %s", err, lastLine(m.logFile(id)), m.logFile(id))
	}
	return nil
}

// Size is that of the largest of the folders: npm keeps every package twice.
func Size(dirs ...string) (most int64) {
	for _, dir := range dirs {
		var n int64
		_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				if fi, err := d.Info(); err == nil {
					n += fi.Size()
				}
			}
			return nil
		})
		most = max(most, n)
	}
	return most
}

func lastLine(file string) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, 4096)
	st, err := f.Stat()
	if err != nil {
		return ""
	}
	n, _ := f.ReadAt(buf, max(0, st.Size()-int64(len(buf))))
	lines := strings.FieldsFunc(string(buf[:n]), func(r rune) bool { return r == '\n' || r == '\r' })
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(ansi.ReplaceAllString(lines[i], "")); t != "" {
			return strings.ToValidUTF8(t, "")
		}
	}
	return ""
}

// IDs lists the tools that can be installed.
func IDs() []string {
	var out []string
	for id, s := range specs {
		if !s.retired && s.page == "" {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// Starters are the installed tools that work through a starter of ours.
func (m *Manager) Starters() []string {
	var out []string
	for id, s := range specs {
		if _, ok := m.record(id); ok && s.vscode == "" && !s.hermes {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// RemoveAll removes those tools, for when 9FlowGo's data goes.
func (m *Manager) RemoveAll() error {
	for _, id := range m.Starters() {
		for _, b := range specs[id].bins {
			if at := m.starter(b); m.ours(at) {
				if err := os.Remove(at); err != nil {
					return err
				}
			}
		}
	}
	return os.RemoveAll(m.Root)
}
