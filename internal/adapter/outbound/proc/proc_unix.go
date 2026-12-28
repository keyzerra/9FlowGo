//go:build !windows

// Package proc starts, watches and ends processes that outlive 9FlowGo.
package proc

import (
	"os"
	"os/exec"
	"syscall"
)

// Alive reports whether the process exists.
func Alive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return p.Signal(syscall.Signal(0)) == nil
}

// Terminate asks the process to end.
func Terminate(p *os.Process) error { return p.Signal(syscall.SIGTERM) }

// Detach puts the process in its own session so it outlives 9FlowGo.
func Detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// Hide keeps a console window from opening on Windows.
func Hide(*exec.Cmd) {}
