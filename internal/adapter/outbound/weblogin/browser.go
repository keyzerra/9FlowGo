// Port of 9router open-sse/executors/browserExecutableCheck.js and the
// display helpers from services/virtualDisplay.js.
package weblogin

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

func isLinux() bool { return runtime.GOOS == "linux" }

// MissingDisplayMessage mirrors MISSING_DISPLAY_MESSAGE.
const MissingDisplayMessage = "Missing X server or $DISPLAY: a headed browser needs a display. " +
	"Install Xvfb (apt-get install xvfb) or run with xvfb-run."

// MissingDisplayError mirrors MissingDisplayError.
type MissingDisplayError struct{ Detail string }

func (e *MissingDisplayError) Error() string {
	if e.Detail != "" {
		return MissingDisplayMessage + " (" + e.Detail + ")"
	}
	return MissingDisplayMessage
}

// IsMissingBrowserExecutable mirrors isMissingBrowserExecutable.
func IsMissingBrowserExecutable(message string) bool {
	lower := strings.ToLower(message)
	return strings.Contains(lower, "executable doesn't exist") ||
		strings.Contains(lower, "executablenotfound") ||
		strings.Contains(lower, "playwright install") ||
		(strings.Contains(lower, "chromium") && strings.Contains(lower, "download"))
}

// ResolveSystemChromeExecutable mirrors resolveSystemChromeExecutable.
func ResolveSystemChromeExecutable() string {
	env := func(k string) string { return os.Getenv(k) }
	candidates := []string{
		env("NINEROUTER_BROWSER_BIN"),
		env("CHROME_PATH"),
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/usr/bin/google-chrome",
		"/usr/bin/google-chrome-stable",
		"/usr/bin/chromium",
		"/usr/bin/chromium-browser",
	}
	if pf := env("PROGRAMFILES"); pf != "" {
		candidates = append(candidates, filepath.Join(pf, "Google", "Chrome", "Application", "chrome.exe"))
	}
	if pf := env("PROGRAMFILES(X86)"); pf != "" {
		candidates = append(candidates, filepath.Join(pf, "Google", "Chrome", "Application", "chrome.exe"))
	}
	if lad := env("LOCALAPPDATA"); lad != "" {
		candidates = append(candidates, filepath.Join(lad, "Google", "Chrome", "Application", "chrome.exe"))
	}
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

// IsMissingDisplay mirrors isMissingDisplay.
func IsMissingDisplay(message string) bool {
	lower := strings.ToLower(message)
	return strings.Contains(lower, "xserver") ||
		strings.Contains(lower, "x server") ||
		strings.Contains(lower, "headed browser without") ||
		strings.Contains(lower, "$display")
}

// HasDisplay mirrors hasDisplay.
func HasDisplay() bool {
	return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}

type virtualDisplay struct {
	cmd     *exec.Cmd
	display string
}

var activeDisplay *virtualDisplay

// EnsureVirtualDisplay mirrors ensureVirtualDisplay (Xvfb per process on Linux
// when no DISPLAY is set). Returns "" when no display is needed.
func EnsureVirtualDisplay(timeout time.Duration) (string, error) {
	if os.Getenv("GOOS") != "" {
		// GOOS is only set in test overrides; normal path below uses runtime.
	}
	if !isLinux() || HasDisplay() {
		return "", nil
	}
	if activeDisplay != nil && activeDisplay.cmd != nil && activeDisplay.cmd.ProcessState == nil {
		return activeDisplay.display, nil
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return "", &MissingDisplayError{Detail: "pipe failed"}
	}
	cmd := exec.Command("Xvfb", "-displayfd", "3", "-screen", "0", "1280x1024x24", "-nolisten", "tcp")
	cmd.ExtraFiles = []*os.File{pw}
	cmd.Stdin = nil
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		detail := err.Error()
		if errors.Is(err, exec.ErrNotFound) {
			detail = "Xvfb not found"
		}
		return "", &MissingDisplayError{Detail: detail}
	}
	_ = pw.Close()
	lineCh := make(chan string, 1)
	go func() {
		buf := make([]byte, 32)
		n, _ := pr.Read(buf)
		lineCh <- string(buf[:n])
		_ = pr.Close()
	}()
	select {
	case line := <-lineCh:
		re := regexp.MustCompile(`^(\d+)\n`)
		m := re.FindStringSubmatch(line)
		if m == nil {
			_ = cmd.Process.Kill()
			return "", &MissingDisplayError{Detail: "Xvfb exited"}
		}
		display := ":" + m[1]
		activeDisplay = &virtualDisplay{cmd: cmd, display: display}
		return display, nil
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		return "", &MissingDisplayError{Detail: "Xvfb start timeout"}
	}
}

// StopVirtualDisplay mirrors stopVirtualDisplay.
func StopVirtualDisplay() {
	if activeDisplay != nil && activeDisplay.cmd != nil && activeDisplay.cmd.Process != nil {
		_ = activeDisplay.cmd.Process.Kill()
	}
	activeDisplay = nil
}

// MissingBrowserMessage is returned when a browser-backed path is unavailable.
func MissingBrowserMessage() string {
	return fmt.Sprintf("No Chrome/Chromium executable found — set CHROME_PATH or install Google Chrome")
}
