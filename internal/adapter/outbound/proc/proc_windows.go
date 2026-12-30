//go:build windows

package proc

import (
	"os"
	"os/exec"
	"syscall"
)

// Alive reports whether the process exists.
func Alive(pid int) bool {
	h, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if syscall.GetExitCodeProcess(h, &code) != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}

// Terminate asks the process to end.
func Terminate(p *os.Process) error { return p.Kill() }

// Detach lets the process outlive 9FlowGo. It gets a console without a window:
// with none at all, Windows opens a window for every program it starts, and the
// python.exe of a virtual environment starts another one.
func Detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000 | 0x00000200} // CREATE_NO_WINDOW | CREATE_NEW_PROCESS_GROUP
}

// Hide keeps a console window from opening.
func Hide(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}
