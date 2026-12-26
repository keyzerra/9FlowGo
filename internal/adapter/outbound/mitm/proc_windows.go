//go:build windows

package mitm

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

func hideWindow(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }

func ignoreBrokenPipe() {}

func pidExists(pid int) bool {
	c := exec.Command("tasklist", "/FI", "PID eq "+strconv.Itoa(pid), "/FO", "CSV", "/NH")
	hideWindow(c)
	out, err := c.Output()
	exe, _ := os.Executable()
	name := exe[strings.LastIndexByte(exe, '\\')+1:]
	return err == nil && strings.Contains(strings.ToLower(string(out)), strings.ToLower(name))
}
