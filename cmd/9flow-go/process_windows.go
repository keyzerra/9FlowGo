package main

import (
	"os"
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/selfupdate"
)

// replaceProcess goes on as the installed executable. Windows cannot swap a
// process, and the shell would take the console back if this one ended.
func replaceProcess() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	c := exec.Command(exe, os.Args[1:]...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = c.Run()
	if c.ProcessState == nil {
		return err
	}
	os.Exit(c.ProcessState.ExitCode())
	return nil
}

func ownGroup(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
}

// cleanPath takes dir out of the user's PATH where install.ps1 put it.
func cleanPath(dir string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	now, kind, err := k.GetStringValue("Path")
	if err != nil {
		return nil // there is none
	}
	var keep []string
	for _, e := range strings.Split(now, ";") {
		if !strings.EqualFold(strings.TrimRight(e, `\`), strings.TrimRight(dir, `\`)) {
			keep = append(keep, e)
		}
	}
	text := strings.Join(keep, ";")
	if text == now {
		return nil
	}
	if kind == registry.EXPAND_SZ {
		return k.SetExpandStringValue("Path", text)
	}
	return k.SetStringValue("Path", text)
}

// removeProgram: Windows does not delete a program while it runs, so a shell
// does it a moment later, again if something else still has it open.
func removeProgram(exe string) error {
	if _, err := selfupdate.MoveAside(exe); err != nil {
		return err
	}
	left := exe + ".old*" // this one, and what an update left
	c := exec.Command("cmd.exe")
	c.Env = append(os.Environ(), "FLOWGO_LEFT="+left) // a % in the path would be read as a variable
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW,
		CmdLine: `cmd.exe /d /c "for /l %i in (1,1,10) do @if exist "%FLOWGO_LEFT%" (ping -n 4 127.0.0.1 >nul & del /f /q "%FLOWGO_LEFT%")"`}
	return c.Start()
}

// background lets c outlive the console, without a window of its own.
func background(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW}
}
