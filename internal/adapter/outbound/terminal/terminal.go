// Package terminal runs interactive shells on pseudo-terminals for the
// dashboard's Terminal page. A shell outlives the page showing it: it runs
// until it exits, is closed, or the router stops.
package terminal

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/creack/pty"
)

const (
	// MaxSessions bounds the shells open at once.
	MaxSessions = 10
	// maxScrollback is the output kept per shell for a page that comes back.
	maxScrollback = 256 << 10
	killGrace     = 2 * time.Second
)

var (
	ErrTooMany     = errors.New("too many open terminals; close one first")
	ErrNotFound    = errors.New("terminal not found")
	ErrUnsupported = errors.New("the terminal is not available on this operating system")
)

// routerOnlyEnv are the router's own settings and secrets, which programs
// started from the shell must not inherit.
var routerOnlyEnv = []string{"API_KEY_SECRET", "ADMIN_TOKEN", "JWT_SECRET", "SHUTDOWN_SECRET", "INITIAL_PASSWORD",
	"MACHINE_ID_SALT", "ROUTER_PASSWORD", "ROUTER_API_KEY", "CLOUDFLARE_TUNNEL_TOKEN", "PORT"}

// Info describes an open shell.
type Info struct {
	ID        string    `json:"id"`
	Shell     string    `json:"shell"`
	CreatedAt time.Time `json:"createdAt"`
}

// Manager owns the open shells.
type Manager struct {
	Shell string // default: $SHELL, then the first one found
	Dir   string // default: the home directory

	mu       sync.Mutex
	sessions []*Session
	closed   bool
}

// Session is one shell.
type Session struct {
	Info
	cmd  *exec.Cmd
	tty  *os.File
	done chan struct{} // closed once the shell exited and its output is in

	mu      sync.Mutex
	buf     []byte
	start   int64         // stream offset of buf[0]
	sent    int64         // output up to here was shown by a page
	changed chan struct{} // closed and replaced on new output
	kick    context.CancelFunc
	win     pty.Winsize
	code    int
}

func (m *Manager) shell() (string, error) {
	if runtime.GOOS == "windows" {
		return "", ErrUnsupported
	}
	for _, s := range []string{m.Shell, os.Getenv("SHELL"), "bash", "zsh", "sh"} {
		if s == "" {
			continue
		}
		if p, err := exec.LookPath(s); err == nil {
			return p, nil
		}
	}
	return "", errors.New("no shell found")
}

func shellEnv(env []string) []string {
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(routerOnlyEnv, name) || name == "TERM" || name == "COLORTERM"
	})
	return append(out, "TERM=xterm-256color", "COLORTERM=truecolor")
}

func size(cols, rows int) *pty.Winsize {
	return &pty.Winsize{Cols: uint16(min(max(cols, 2), 1000)), Rows: uint16(min(max(rows, 1), 1000))}
}

// Open starts a shell in the home directory.
func (m *Manager) Open(cols, rows int) (Info, error) {
	sh, err := m.shell()
	if err != nil {
		return Info{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return Info{}, errors.New("the router is stopping")
	}
	if len(m.sessions) >= MaxSessions {
		return Info{}, ErrTooMany
	}
	id := make([]byte, 8)
	if _, err := rand.Read(id); err != nil {
		return Info{}, err
	}
	home, _ := os.UserHomeDir()
	cmd := exec.Command(sh)
	if runtime.GOOS == "darwin" { // terminals on macOS start login shells
		cmd.Args = append(cmd.Args, "-l")
	}
	cmd.Dir, cmd.Env = cmp.Or(m.Dir, home), shellEnv(os.Environ())
	win := size(cols, rows)
	tty, err := pty.StartWithSize(cmd, win)
	if err != nil {
		return Info{}, err
	}
	s := &Session{Info: Info{ID: hex.EncodeToString(id), Shell: filepath.Base(sh), CreatedAt: time.Now()},
		cmd: cmd, tty: tty, win: *win, done: make(chan struct{}), changed: make(chan struct{})}
	m.sessions = append(m.sessions, s)
	go m.run(s)
	return s.Info, nil
}

// run collects the output until the shell exits.
func (m *Manager) run(s *Session) {
	read := make(chan struct{})
	go func() {
		defer close(read)
		b := make([]byte, 32<<10)
		for {
			n, err := s.tty.Read(b)
			s.add(b[:n])
			if err != nil {
				return
			}
		}
	}()
	_ = s.cmd.Wait()
	select { // a background job may hold the terminal open
	case <-read:
	case <-time.After(300 * time.Millisecond):
	}
	_ = s.tty.Close()
	s.mu.Lock()
	s.code = s.cmd.ProcessState.ExitCode()
	s.mu.Unlock()
	m.mu.Lock()
	m.sessions = slices.DeleteFunc(m.sessions, func(o *Session) bool { return o == s })
	m.mu.Unlock()
	close(s.done)
}

func (s *Session) add(b []byte) {
	if len(b) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf = append(s.buf, b...)
	// Trimmed in larger steps, at a line so no escape sequence is cut.
	if over := len(s.buf) - maxScrollback; over > maxScrollback/4 {
		if i := bytes.IndexByte(s.buf[over:], '\n'); i >= 0 {
			over += i + 1
		}
		s.buf = slices.Clone(s.buf[over:])
		s.start += int64(over)
	}
	close(s.changed)
	s.changed = make(chan struct{})
}

// List returns the open shells, oldest first.
func (m *Manager) List() []Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Info, 0, len(m.sessions))
	for _, s := range m.sessions {
		out = append(out, s.Info)
	}
	return out
}

// Get returns an open shell.
func (m *Manager) Get(id string) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		if s.ID == id {
			return s, nil
		}
	}
	return nil, ErrNotFound
}

// Close ends a shell and what runs in it.
func (m *Manager) Close(id string) error {
	s, err := m.Get(id)
	if err != nil {
		return err
	}
	s.end()
	return nil
}

func (s *Session) end() {
	hangup(s.cmd.Process, false)
	select {
	case <-s.done:
	case <-time.After(killGrace):
		hangup(s.cmd.Process, true)
		<-s.done
	}
}

// CloseAll ends every shell; no new one can be opened.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	m.closed = true
	all := slices.Clone(m.sessions)
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, s := range all {
		wg.Go(s.end)
	}
	wg.Wait()
}

// Write types into the shell.
func (s *Session) Write(b []byte) error {
	_, err := s.tty.Write(b)
	return err
}

// Resize tells the shell the size of its window.
func (s *Session) Resize(cols, rows int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.win = *size(cols, rows)
	return pty.Setsize(s.tty, &s.win)
}

// Size is the window the kept output was drawn for.
func (s *Session) Size() (cols, rows int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return int(s.win.Cols), int(s.win.Rows)
}

// Attach shows the shell on a page. replay gets the output an earlier page
// already showed (possibly none), then live gets everything after it. A shell
// has one page at a time: a newer one ends this call with context.Canceled.
// It returns the exit code once the shell ended.
func (s *Session) Attach(ctx context.Context, replay, live func([]byte) error) (int, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.mu.Lock()
	if s.kick != nil {
		s.kick()
	}
	s.kick = cancel
	at := max(s.sent, s.start)
	old := slices.Clone(s.buf[:at-s.start])
	s.mu.Unlock()
	if err := replay(old); err != nil {
		return 0, err
	}
	for {
		s.mu.Lock()
		if ctx.Err() != nil {
			s.mu.Unlock()
			return 0, ctx.Err()
		}
		at = max(at, s.start) // a page too slow for the output skips ahead
		next := slices.Clone(s.buf[at-s.start:])
		at += int64(len(next))
		s.sent = max(s.sent, at)
		changed := s.changed
		s.mu.Unlock()
		if len(next) > 0 {
			if err := live(next); err != nil {
				return 0, err
			}
			continue
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-s.done:
			s.mu.Lock()
			code := s.code
			rest := at < s.start+int64(len(s.buf))
			s.mu.Unlock()
			if !rest {
				return code, nil
			}
		}
	}
}
