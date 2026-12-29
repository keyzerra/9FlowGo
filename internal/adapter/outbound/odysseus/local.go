package odysseus

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/proc"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/toolbox"
	app "github.com/keyzerra/9FlowGo/internal/application/odysseus"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// SourceURL, with a commit, is the archive of that version, so that git is not needed.
const SourceURL = "https://codeload.github.com/" + repo + "/tar.gz/"

const (
	firstPort, lastPort = 7000, 7009 // macOS itself listens on 7000
	unit                = "odysseus.service"
	// unfinished marks a folder of ours whose installation has not ended.
	unfinished = ".9flow-go-installing"
)

// Local implements app.Local the way website/setup.md of Odysseus describes
// a native installation: a virtual environment, setup.py and uvicorn.
type Local struct {
	Home   string // the user's home; Odysseus goes in its folder "odysseus"
	Data   string // pid, address and logs
	Source string // the archive, instead of SourceURL and the newest commit
	// Commits is the feed of versions, commitsURL when empty.
	Commits string
	HTTP    *http.Client
}

func (l *Local) Dir() string          { return filepath.Join(l.Home, "odysseus") }
func (l *Local) data(n string) string { return filepath.Join(l.Data, n) }
func (l *Local) mark() string         { return filepath.Join(l.Dir(), unfinished) }
func exists(path string) bool         { _, err := os.Stat(path); return err == nil }
func address(port int) string         { return "http://127.0.0.1:" + strconv.Itoa(port) }
func (l *Local) read(name string) string {
	b, _ := os.ReadFile(l.data(name))
	return strings.TrimSpace(string(b))
}

func (l *Local) python() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(l.Dir(), "venv", "Scripts", "python.exe")
	}
	return filepath.Join(l.Dir(), "venv", "bin", "python")
}

func (l *Local) URL() string {
	if at := l.read("url"); at != "" {
		return at
	}
	return address(firstPort)
}

func (l *Local) Installed() bool {
	return exists(filepath.Join(l.Dir(), "app.py")) && exists(l.python()) && !exists(l.mark())
}

func (l *Local) LogLine() string {
	f, err := os.Open(l.data("install.log"))
	if err != nil {
		return ""
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > 4096 {
		_, _ = f.Seek(-4096, io.SeekEnd)
	}
	last := ""
	for sc := bufio.NewScanner(f); sc.Scan(); {
		if t := strings.TrimSpace(sc.Text()); t != "" {
			last = t
		}
	}
	return last
}

// environ is what Odysseus gets: its agents can run commands, so none of our secrets.
func environ(extra ...string) []string {
	return slices.DeleteFunc(toolbox.Environ(extra...), func(kv string) bool {
		return strings.HasPrefix(kv, "PYTHON") && !slices.Contains(extra, kv)
	})
}

func (l *Local) Install(ctx context.Context, user, password string, step func(string)) error {
	py, err := findPython(ctx)
	if err != nil {
		return err
	}
	logf, err := l.newLog()
	if err != nil {
		return err
	}
	defer logf.Close()

	step(app.StepDownload)
	if !l.free() {
		return fmt.Errorf("%w: the folder %s already has something else in it", shared.ErrConflict, l.Dir())
	}
	if err := os.MkdirAll(l.Dir(), 0o755); err != nil {
		return err
	}
	if err := l.writeMark(l.Dir()); err != nil {
		return err
	}
	if err := l.download(ctx, l.Dir()); err != nil {
		return fmt.Errorf("could not download Odysseus: %w", err)
	}

	step(app.StepPackages)
	if err := l.packages(ctx, py, logf); err != nil {
		return err
	}
	step(app.StepAccount)
	if err := l.setup(ctx, logf, "ODYSSEUS_ADMIN_USER="+user, "ODYSSEUS_ADMIN_PASSWORD="+password); err != nil {
		return err
	}
	return os.Remove(l.mark())
}

func (l *Local) newLog() (*os.File, error) {
	if err := os.MkdirAll(l.Data, 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(l.data("install.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
}

func (l *Local) run(ctx context.Context, logf *os.File, what string, env []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = l.Dir(), environ(env...), logf, logf
	proc.Hide(cmd)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s failed (%v): %s. The whole log is in %s", what, err, l.LogLine(), l.data("install.log"))
	}
	return nil
}

func (l *Local) packages(ctx context.Context, py string, logf *os.File) error {
	if err := l.run(ctx, logf, "preparing Python", nil, py, "-m", "venv", "venv"); err != nil {
		return err
	}
	err := l.run(ctx, logf, "installing the packages", nil, l.python(), "-m", "pip", "install", "--disable-pip-version-check", "--no-input", "--progress-bar", "off", "-r", "requirements.txt")
	if err != nil {
		if hint := pythonHint(ctx, py); hint != "" {
			return fmt.Errorf("%s%w", hint, err)
		}
	}
	return err
}

// setup makes the folders, the database and, once, the admin account.
func (l *Local) setup(ctx context.Context, logf *os.File, env ...string) error {
	return l.run(ctx, logf, "its setup", append(env, "PYTHONIOENCODING=utf-8", "ODYSSEUS_SKIP_ADMIN_PROMPT=1"), l.python(), "setup.py")
}

// kept are what Uninstall leaves unless the data goes too.
var kept = []string{"data", ".env"}

// free reports whether the folder is empty, half installed, or holds only
// what an earlier Uninstall left.
func (l *Local) free() bool {
	list, err := os.ReadDir(l.Dir())
	return err != nil || exists(l.mark()) || !slices.ContainsFunc(list, func(e os.DirEntry) bool { return !slices.Contains(kept, e.Name()) })
}

// KeptData reports chats and an account of an earlier installation.
func (l *Local) KeptData() bool {
	return !l.Installed() && exists(filepath.Join(l.Dir(), "data", "auth.json"))
}

// Uninstall removes the program, and with data also the chats and the account.
func (l *Local) Uninstall(_ context.Context, data bool) error {
	if !l.Installed() {
		return fmt.Errorf("%w: Odysseus is not installed on this computer", shared.ErrInvalid)
	}
	// Until all is gone this is a half installed folder, which Install completes.
	if err := l.writeMark(l.Dir()); err != nil {
		return err
	}
	list, err := os.ReadDir(l.Dir())
	if err != nil {
		return err
	}
	for _, e := range list {
		if e.Name() == unfinished || !data && slices.Contains(kept, e.Name()) {
			continue
		}
		if err := removeAll(filepath.Join(l.Dir(), e.Name())); err != nil {
			return err
		}
	}
	if err := os.Remove(l.mark()); err != nil {
		return err
	}
	_ = os.Remove(l.Dir()) // when it is empty
	return removeAll(l.Data)
}

func (l *Local) download(ctx context.Context, dir string) error {
	src, client := l.Source, l.HTTP
	id := ""
	if src == "" || l.Commits != "" {
		var err error
		if id, err = l.newest(ctx); err != nil {
			return err
		}
	}
	if src == "" {
		src = SourceURL + id
	}
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub answered with status %d", resp.StatusCode)
	}
	if err := toolbox.Untar(resp.Body, dir, true); err != nil || id == "" {
		return err
	}
	return os.WriteFile(filepath.Join(dir, commitFile), []byte(id+"\n"), 0o644)
}

// findPython returns a Python 3.11 or later that can make a virtual environment.
func findPython(ctx context.Context) (string, error) {
	path, err := findPythonBelow(ctx, tooNew)
	if err == nil {
		return path, nil
	}
	if newer, err := findPythonBelow(ctx, 100); err == nil {
		return newer, nil // it may work by now; pythonHint tells if not
	}
	return "", err
}

// tooNew is the first Python 3 for which not all packages of Odysseus were
// there: with 3.15 pip found no set that fits (tried 29 December 2026).
const tooNew = 15

// pythonHint explains why the packages may have failed.
func pythonHint(ctx context.Context, py string) string {
	cmd := exec.CommandContext(ctx, py, "-c", "import sys; print(sys.version_info.minor)")
	proc.Hide(cmd)
	out, _ := cmd.Output()
	if minor, _ := strconv.Atoi(strings.TrimSpace(string(out))); minor >= tooNew {
		return fmt.Sprintf("Odysseus may not support Python 3.%d yet. Install Python 3.%d beside it, then try again. ", minor, tooNew-1)
	}
	return ""
}

func findPythonBelow(ctx context.Context, minor int) (string, error) {
	cands := [][]string{}
	if runtime.GOOS == "windows" {
		cands = append(cands, []string{"py", "-3"}, []string{"py", "-3.14"}, []string{"py", "-3.13"}, []string{"py", "-3.12"}, []string{"py", "-3.11"})
	}
	dirs := []string{"", "/usr/bin", "/usr/local/bin", "/opt/homebrew/bin"} // "" is PATH
	for _, n := range []string{"python3", "python", "python3.14", "python3.13", "python3.12", "python3.11"} {
		for _, d := range dirs {
			if d == "" || runtime.GOOS != "windows" {
				cands = append(cands, []string{filepath.Join(d, n)})
			}
		}
	}
	noVenv := false
	for _, c := range cands {
		bin, err := exec.LookPath(c[0])
		if err != nil {
			continue
		}
		ask := func(code string) (string, error) {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin, append(append([]string{}, c[1:]...), "-c", code)...)
			cmd.Env = environ()
			out, err := cmd.Output()
			return strings.TrimSpace(string(out)), err
		}
		path, err := ask(fmt.Sprintf("import sys; assert (3, 11, 5) <= sys.version_info < (3, %d); print(sys.executable)", minor))
		if err != nil || path == "" {
			continue
		}
		if _, err := ask("import venv, ensurepip"); err != nil {
			noVenv = true
			continue
		}
		return path, nil
	}
	if noVenv {
		return "", fmt.Errorf("%w: Python lacks its venv module. On Debian and Ubuntu: sudo apt install python3-venv", shared.ErrInvalid)
	}
	return "", fmt.Errorf("%w: Odysseus needs Python 3.11.5 or later. Install it from python.org, then try again", shared.ErrInvalid)
}

// service reports a systemd unit the user has made for this Odysseus.
func (l *Local) service() bool {
	return runtime.GOOS == "linux" && exists(filepath.Join(l.Home, ".config", "systemd", "user", unit))
}

func systemctl(ctx context.Context, verb string) error {
	out, err := exec.CommandContext(ctx, "systemctl", "--user", verb, unit).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s: %s", verb, strings.TrimSpace(string(out)))
	}
	return nil
}

func (l *Local) Start(ctx context.Context, ready func(string) bool) (string, error) {
	// Only at an address of ours: another Odysseus may run on the usual port.
	if at := l.read("url"); at != "" && ready(at) {
		return at, nil
	}
	if err := os.MkdirAll(l.Data, 0o700); err != nil {
		return "", err
	}
	if l.service() {
		if err := systemctl(ctx, "start"); err != nil {
			return "", err
		}
		return l.wait(ctx, address(firstPort), ready, nil)
	}
	port := freePort()
	if port == 0 {
		return "", fmt.Errorf("no free port between %d and %d", firstPort, lastPort)
	}
	logf, err := os.OpenFile(l.data("server.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	defer logf.Close()
	cmd := exec.Command(l.python(), "-m", "uvicorn", "app:app", "--host", "127.0.0.1", "--port", strconv.Itoa(port))
	cmd.Dir, cmd.Stdout, cmd.Stderr = l.Dir(), logf, logf
	cmd.Env = environ("PYTHONIOENCODING=utf-8")
	proc.Detach(cmd)
	if err := cmd.Start(); err != nil {
		return "", err
	}
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	if err := os.WriteFile(l.data("pid"), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600); err != nil {
		_ = cmd.Process.Kill()
		return "", err
	}
	at, err := l.wait(ctx, address(port), ready, ended)
	if err != nil {
		_ = proc.Terminate(cmd.Process)
		_ = os.Remove(l.data("pid"))
	}
	return at, err
}

func (l *Local) wait(ctx context.Context, at string, ready func(string) bool, ended <-chan struct{}) (string, error) {
	for !ready(at) {
		select {
		case <-ctx.Done():
			return "", errors.New("Odysseus was started but does not answer yet. Look again in a minute")
		case <-ended:
			return "", fmt.Errorf("Odysseus ended right after it was started. Its log is in %s", l.data("server.log"))
		case <-time.After(500 * time.Millisecond):
		}
	}
	return at, os.WriteFile(l.data("url"), []byte(at), 0o600)
}

func freePort() int {
	for p := firstPort; p <= lastPort; p++ {
		ln, err := net.Listen("tcp", ":"+strconv.Itoa(p)) // on every address, as macOS does
		if err == nil {
			ln.Close()
			return p
		}
	}
	return 0
}

func (l *Local) Stop(ctx context.Context) error {
	if pid, _ := strconv.Atoi(l.read("pid")); pid > 0 && l.ours(pid) {
		p, err := os.FindProcess(pid)
		if err != nil {
			return err
		}
		_ = proc.Terminate(p)
		for i := 0; i < 100 && proc.Alive(pid); i++ {
			time.Sleep(100 * time.Millisecond)
		}
		if proc.Alive(pid) {
			_ = p.Kill()
		}
		// On Windows that was only the starter of the venv: the server itself
		// ends a moment later. Until then it would seem to run again.
		for i := 0; i < 100 && l.answers(); i++ {
			time.Sleep(100 * time.Millisecond)
		}
		return os.Remove(l.data("pid"))
	}
	if l.service() {
		return systemctl(ctx, "stop")
	}
	return fmt.Errorf("%w: Odysseus was not started from here. Stop it where you started it", shared.ErrConflict)
}

// ours guards against a pid that now belongs to another program: the port of
// our Odysseus must be in use, and on Linux its folder must match too.
func (l *Local) ours(pid int) bool {
	if !proc.Alive(pid) {
		return false
	}
	if cwd, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/cwd"); err == nil {
		dir, err := filepath.EvalSymlinks(l.Dir())
		return err == nil && cwd == dir
	}
	return l.answers()
}

// answers reports whether something listens at our address.
func (l *Local) answers() bool {
	u, err := url.Parse(l.URL())
	if err != nil {
		return false
	}
	c, err := net.DialTimeout("tcp", u.Host, time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}
