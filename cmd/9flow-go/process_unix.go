//go:build !windows

package main

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// replaceProcess goes on as the installed executable.
func replaceProcess() error { return reexec() }

func ownGroup(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// cleanPath takes dir out of the shells' settings where install.sh put it.
func cleanPath(dir string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	zsh, conf := cmp.Or(os.Getenv("ZDOTDIR"), home), cmp.Or(os.Getenv("XDG_CONFIG_HOME"), filepath.Join(home, ".config"))
	for _, p := range []string{filepath.Join(zsh, ".zshrc"), filepath.Join(home, ".bashrc"), filepath.Join(home, ".bash_profile"),
		filepath.Join(home, ".profile"), filepath.Join(conf, "fish", "conf.d", "9flow-go.fish")} {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		text, ok := withoutMark(string(b), dir)
		switch {
		case !ok:
			continue
		case strings.TrimSpace(text) == "" && strings.HasSuffix(p, ".fish"):
			err = os.Remove(p)
		default:
			err = os.WriteFile(p, []byte(text), 0o644) // the file is there: it keeps its rights
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func removeProgram(exe string) error { return os.Remove(exe) }

// background lets c outlive the terminal. On macOS it stays in the login
// session, without which there is no menu bar icon.
func background(c *exec.Cmd) {
	if runtime.GOOS == "darwin" {
		ownGroup(c)
		return
	}
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// leaveOwnWindow matters on Windows only: elsewhere no terminal opens at login.
func leaveOwnWindow() (bool, error) { return false, nil }
