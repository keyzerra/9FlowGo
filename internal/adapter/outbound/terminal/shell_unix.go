//go:build !windows

package terminal

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"

	"github.com/creack/pty"
)

// drainTime is how long output may still come once the shell exited: a
// background job may hold the terminal open.
const drainTime = 300 * time.Millisecond

type unixShell struct {
	cmd *exec.Cmd
	tty *os.File
}

func (m *Manager) shell() (string, error) {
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

func start(sh, dir string, env []string, w window) (shell, error) {
	cmd := exec.Command(sh)
	if runtime.GOOS == "darwin" { // terminals on macOS start login shells
		cmd.Args = append(cmd.Args, "-l")
	}
	cmd.Dir, cmd.Env = dir, env
	tty, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: w.cols, Rows: w.rows})
	if err != nil {
		return nil, err
	}
	return &unixShell{cmd: cmd, tty: tty}, nil
}

func (s *unixShell) Read(b []byte) (int, error)  { return s.tty.Read(b) }
func (s *unixShell) Write(b []byte) (int, error) { return s.tty.Write(b) }
func (s *unixShell) close()                      { _ = s.tty.Close() }

func (s *unixShell) resize(w window) error {
	return pty.Setsize(s.tty, &pty.Winsize{Cols: w.cols, Rows: w.rows})
}

func (s *unixShell) wait() int {
	_ = s.cmd.Wait()
	return s.cmd.ProcessState.ExitCode()
}

// end hangs up the shell's process group, like closing a terminal window.
// Interactive shells pass the hangup on to their jobs.
func (s *unixShell) end(force bool) {
	sig := syscall.SIGHUP
	if force {
		sig = syscall.SIGKILL
	}
	_ = syscall.Kill(-s.cmd.Process.Pid, sig)
}
