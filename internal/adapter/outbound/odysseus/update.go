package odysseus

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/proc"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/toolbox"
	app "github.com/keyzerra/9FlowGo/internal/application/odysseus"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// carried goes along to a new version.
var carried = []string{"data", ".env", "logs"}

// dataBefore holds, in the former version, the databases as they were: the new
// version changes their structure when it first starts.
const dataBefore = ".data-before-update"

var versionLine = regexp.MustCompile(`(?m)^APP_VERSION\s*=\s*["']([^"']+)`)

// Version is that of the installed program, or "".
func (l *Local) Version() string {
	b, err := os.ReadFile(filepath.Join(l.Dir(), "src", "constants.py"))
	if err != nil {
		return ""
	}
	if m := versionLine.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
}

// UserData lists what Uninstall removes with data.
func (l *Local) UserData() []app.Folder {
	out := []app.Folder{}
	for _, n := range carried {
		if p := filepath.Join(l.Dir(), n); exists(p) {
			out = append(out, app.Folder{Path: p, Size: toolbox.Size(p)})
		}
	}
	return out
}

// patiently repeats what Windows refuses while a program that has just ended,
// or a virus scanner, still holds a file.
func patiently(do func() error) error {
	err := do()
	for i := 0; i < 50 && err != nil && runtime.GOOS == "windows" && !errors.Is(err, fs.ErrNotExist); i++ {
		time.Sleep(200 * time.Millisecond)
		err = do()
	}
	return err
}

func rename(from, to string) error { return patiently(func() error { return os.Rename(from, to) }) }
func removeAll(path string) error  { return patiently(func() error { return os.RemoveAll(path) }) }

func (l *Local) former() string { return l.Dir() + ".old" }

// ownChanges refuses an installation made with git that the user has edited.
func (l *Local) ownChanges(ctx context.Context) error {
	if !exists(filepath.Join(l.Dir(), ".git")) {
		return nil
	}
	cmd := exec.CommandContext(ctx, "git", "status", "--porcelain")
	cmd.Dir = l.Dir()
	proc.Hide(cmd)
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("%w: it was installed with git, and git does not answer. Update it with git pull in %s", shared.ErrInvalid, l.Dir())
	}
	if s := strings.TrimSpace(string(out)); s != "" {
		return fmt.Errorf("%w: you have changed files of Odysseus yourself, and an update would lose that. Update it with git in %s", shared.ErrConflict, l.Dir())
	}
	return nil
}

// Update puts the newest version in the place of the installed one and starts
// it. Until that answers, the former version and its data can come back.
func (l *Local) Update(ctx context.Context, ready func(string) bool, step func(string)) (string, error) {
	if !l.Installed() {
		return "", fmt.Errorf("%w: Odysseus is not installed on this computer", shared.ErrInvalid)
	}
	if err := l.ownChanges(ctx); err != nil {
		return "", err
	}
	py, err := findPython(ctx)
	if err != nil {
		return "", err
	}
	logf, err := l.newLog()
	if err != nil {
		return "", err
	}
	defer logf.Close()

	step(app.StepDownload)
	next := l.Dir() + ".new"
	if err := removeAll(next); err != nil {
		return "", err
	}
	defer removeAll(next)
	if err := os.MkdirAll(next, 0o755); err != nil {
		return "", err
	}
	if err := l.download(ctx, next); err != nil {
		return "", fmt.Errorf("could not download Odysseus: %w", err)
	}
	if !exists(filepath.Join(next, "app.py")) || !exists(filepath.Join(next, "requirements.txt")) {
		return "", errors.New("the download is not Odysseus")
	}
	if err := l.writeMark(next); err != nil {
		return "", err
	}

	ran := ready(l.URL())
	if ran {
		if err := l.Stop(ctx); err != nil {
			return "", err
		}
	}
	at, err := l.replace(ctx, py, next, logf, ready, step)
	if err == nil {
		_ = removeAll(l.former())
		return at, nil
	}
	// The user's own time limit may be over; going back must not depend on it.
	back := context.WithoutCancel(ctx)
	_ = l.Stop(back)
	if undo := l.goBack(); undo != nil {
		return "", fmt.Errorf("%w. Going back to the former version failed too (%v): it is in %s", err, undo, l.former())
	}
	if ran {
		if _, again := l.Start(back, ready); again != nil {
			return "", fmt.Errorf("%w. The former version is back, but does not start: %v", err, again)
		}
	}
	return "", fmt.Errorf("%w. The former version is back", err)
}

func (l *Local) replace(ctx context.Context, py, next string, logf *os.File, ready func(string) bool, step func(string)) (string, error) {
	if err := removeAll(l.former()); err != nil {
		return "", err
	}
	if err := rename(l.Dir(), l.former()); err != nil {
		return "", err
	}
	if err := rename(next, l.Dir()); err != nil {
		return "", err
	}
	step(app.StepPackages)
	if err := l.packages(ctx, py, logf); err != nil {
		return "", err
	}
	step(app.StepData)
	if err := copyFiles(filepath.Join(l.former(), "data"), filepath.Join(l.former(), dataBefore)); err != nil {
		return "", err
	}
	if err := move(l.former(), l.Dir()); err != nil {
		return "", err
	}
	if err := l.setup(ctx, logf); err != nil {
		return "", err
	}
	step(app.StepStart)
	at, err := l.Start(ctx, ready)
	if err != nil {
		return "", err
	}
	return at, os.Remove(l.mark())
}

// goBack puts the former version and its data in place again.
func (l *Local) goBack() error {
	if !exists(l.former()) {
		return nil // it never left
	}
	if exists(l.Dir()) {
		// Only what had moved: data still in the former version is the real one.
		for _, n := range carried {
			src, dst := filepath.Join(l.Dir(), n), filepath.Join(l.former(), n)
			if exists(src) && !exists(dst) {
				if err := rename(src, dst); err != nil {
					return err
				}
			}
		}
		if err := removeAll(l.Dir()); err != nil {
			return err
		}
	}
	before := filepath.Join(l.former(), dataBefore)
	if exists(before) {
		// The logs a newer SQLite left do not belong to the former databases.
		for _, pattern := range []string{"*-wal", "*-shm"} {
			list, _ := filepath.Glob(filepath.Join(l.former(), "data", pattern))
			for _, f := range list {
				_ = os.Remove(f)
			}
		}
		if err := copyFiles(before, filepath.Join(l.former(), "data")); err != nil {
			return err
		}
		if err := removeAll(before); err != nil {
			return err
		}
	}
	return rename(l.former(), l.Dir())
}

// Recover ends an update that was cut off, for instance by a power failure.
// Another 9FlowGo that is updating right now is left alone.
func (l *Local) Recover() error {
	if !exists(l.former()) {
		return nil
	}
	if exists(l.Dir()) {
		b, err := os.ReadFile(l.mark())
		if errors.Is(err, fs.ErrNotExist) {
			return removeAll(l.former()) // it had ended
		}
		if pid, _ := strconv.Atoi(strings.TrimSpace(string(b))); pid > 0 && pid != os.Getpid() && proc.Alive(pid) {
			return nil
		}
	}
	return l.goBack()
}

func (l *Local) writeMark(dir string) error {
	return os.WriteFile(filepath.Join(dir, unfinished), []byte(strconv.Itoa(os.Getpid())), 0o600)
}

// move takes what is carried from one folder to the other.
func move(from, to string) error {
	for _, n := range carried {
		src, dst := filepath.Join(from, n), filepath.Join(to, n)
		if !exists(src) {
			continue
		}
		if err := removeAll(dst); err != nil {
			return err
		}
		if err := rename(src, dst); err != nil {
			return err
		}
	}
	return nil
}

// copyFiles copies the files right in a folder: the databases, settings and
// the account, not the uploads below it.
func copyFiles(from, to string) error {
	list, err := os.ReadDir(from)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	for _, e := range list {
		if !e.Type().IsRegular() {
			continue
		}
		if err := copyFile(filepath.Join(from, e.Name()), filepath.Join(to, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(from, to string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	return errors.Join(err, dst.Close())
}
