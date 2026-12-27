//go:build windows

package mitm

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func hideWindow(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }

func ignoreBrokenPipe() {}

// pidExists reports a live process of this program. Windows soon gives the
// number of an ended one to another, so its name has to fit; an update may have
// moved the program aside, which only adds to the name.
func pidExists(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED) // it runs, with more rights
	}
	defer windows.CloseHandle(h)
	if state, err := windows.WaitForSingleObject(h, 0); err != nil || state != uint32(windows.WAIT_TIMEOUT) {
		return false // ended, somebody still holds it
	}
	name := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(name))
	if windows.QueryFullProcessImageName(h, 0, &name[0], &n) != nil {
		return true
	}
	exe, _ := os.Executable()
	return strings.HasPrefix(strings.ToLower(filepath.Base(windows.UTF16ToString(name[:n]))), programName(exe))
}

// programName is the name of exe without what an update adds to it.
func programName(exe string) string {
	name := strings.ToLower(filepath.Base(exe))
	if i := strings.Index(name, ".exe"); i >= 0 {
		name = name[:i+len(".exe")]
	}
	return name
}

// commandLine returns the arguments of a process ("" when unknown).
func commandLine(pid int) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint64, 1<<14) // 128 KB, more than the longest one
	var n uint32
	if windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]), uint32(len(buf)*8), &n) != nil {
		return ""
	}
	return (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0])).String()
}
