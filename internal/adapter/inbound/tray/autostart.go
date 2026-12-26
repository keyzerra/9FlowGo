// Package tray runs 9FlowGo from the system tray and manages starting it
// at login (9router cli/src/cli/tray).
package tray

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const appName = "9flow-go"

// Autostart starts `<exe> tray` at login: an XDG autostart entry on Linux,
// a LaunchAgent on macOS, an HKCU Run value on Windows.
type Autostart struct {
	Exe  string // absolute path of the router binary
	Home string
}

// NewAutostart uses the running executable.
func NewAutostart() (*Autostart, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return &Autostart{Exe: exe, Home: home}, nil
}

func (a *Autostart) linuxPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		dir = filepath.Join(a.Home, ".config")
	}
	return filepath.Join(dir, "autostart", appName+".desktop")
}

func (a *Autostart) darwinPath() string {
	return filepath.Join(a.Home, "Library", "LaunchAgents", "com.keyzerra.9flow-go.plist")
}

// Enabled reports whether the login item is installed.
func (a *Autostart) Enabled() bool {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("reg", "query", `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, "/v", appName).Run() == nil
	case "darwin":
		_, err := os.Stat(a.darwinPath())
		return err == nil
	default:
		_, err := os.Stat(a.linuxPath())
		return err == nil
	}
}

// Enable installs the login item.
func (a *Autostart) Enable() error {
	if strings.ContainsAny(a.Exe, "\"\n\r") {
		return fmt.Errorf("executable path contains unsupported characters")
	}
	switch runtime.GOOS {
	case "windows":
		return exec.Command("reg", "add", `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, "/v", appName, "/t", "REG_SZ",
			"/d", `"`+a.Exe+`" tray`, "/f").Run()
	case "darwin":
		plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>com.keyzerra.9flow-go</string>
  <key>ProgramArguments</key><array><string>` + xmlEscape(a.Exe) + `</string><string>tray</string></array>
  <key>RunAtLoad</key><true/>
</dict></plist>
`
		return writeFile(a.darwinPath(), plist)
	default:
		entry := "[Desktop Entry]\nType=Application\nName=9FlowGo\nComment=AI router (tray)\nExec=\"" +
			strings.ReplaceAll(a.Exe, "%", "%%") + "\" tray\nTerminal=false\nX-GNOME-Autostart-enabled=true\n"
		return writeFile(a.linuxPath(), entry)
	}
}

// Disable removes the login item.
func (a *Autostart) Disable() error {
	switch runtime.GOOS {
	case "windows":
		if !a.Enabled() {
			return nil
		}
		return exec.Command("reg", "delete", `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, "/v", appName, "/f").Run()
	case "darwin":
		return removeIfExists(a.darwinPath())
	default:
		return removeIfExists(a.linuxPath())
	}
}

// Path is where the login item lives (for messages).
func (a *Autostart) Path() string {
	switch runtime.GOOS {
	case "windows":
		return `HKCU\Software\Microsoft\Windows\CurrentVersion\Run\` + appName
	case "darwin":
		return a.darwinPath()
	}
	return a.linuxPath()
}

func writeFile(p, s string) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(s), 0o644)
}

func removeIfExists(p string) error {
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// OpenBrowser opens url with the desktop's default handler.
func OpenBrowser(url string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		return exec.Command("open", url).Start()
	}
	return exec.Command("xdg-open", url).Start()
}
