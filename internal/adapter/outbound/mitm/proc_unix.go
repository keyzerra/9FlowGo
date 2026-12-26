//go:build !windows

package mitm

import (
	"errors"
	"os/exec"
	"os/signal"
	"syscall"
)

func hideWindow(*exec.Cmd) {}

func ignoreBrokenPipe() { signal.Ignore(syscall.SIGPIPE) }

// pidExists reports a live process, also one owned by another user (EPERM).
func pidExists(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
