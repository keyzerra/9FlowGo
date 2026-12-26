//go:build !windows

package terminal

import (
	"os"
	"syscall"
)

// hangup ends the shell's process group, like closing a terminal window.
// Interactive shells pass the hangup on to their jobs.
func hangup(p *os.Process, force bool) {
	sig := syscall.SIGHUP
	if force {
		sig = syscall.SIGKILL
	}
	_ = syscall.Kill(-p.Pid, sig)
}
