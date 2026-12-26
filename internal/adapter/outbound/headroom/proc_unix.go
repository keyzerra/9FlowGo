//go:build !windows

package headroom

import (
	"os"
	"os/exec"
	"syscall"
)

func pidAlive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return p.Signal(syscall.Signal(0)) == nil
}

func terminate(p *os.Process) error { return p.Signal(syscall.SIGTERM) }

// detach puts the proxy in its own session so it outlives 9FlowGo.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
