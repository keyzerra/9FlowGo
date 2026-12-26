//go:build !windows

package tunnel

import (
	"os/exec"
	"syscall"
)

// detach starts cmd in a session of its own, so it outlives the gateway.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
