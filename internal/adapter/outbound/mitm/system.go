package mitm

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf16"
)

// Port of 9router src/mitm/dns/dnsConfig.js and winElevated.js: elevation and
// the hosts file.

// system is the host the manager changes; tests replace its functions.
type system struct {
	goos      string
	hostsFile string
	// run executes a shell command with sudo (password on stdin), or directly
	// when sudo is not installed (containers).
	run func(command, password string) (string, error)
	// elevated runs a PowerShell script as administrator (Windows).
	elevated      func(script string) error
	sudoAvailable func() bool
	sudoFree      func() bool // sudo works without a password
	// checkPassword verifies a sudo password with a single attempt, so a typo
	// is not repeated by the following commands (PAM may lock the account).
	checkPassword func(password string) error
	isAdmin       func() bool
	logf, errf    func(format string, a ...any)
}

func newSystem() *system {
	s := &system{goos: runtime.GOOS, hostsFile: "/etc/hosts", logf: logf, errf: errf}
	if s.goos == "windows" {
		root := os.Getenv("SystemRoot")
		if root == "" {
			root = `C:\Windows`
		}
		s.hostsFile = filepath.Join(root, "System32", "drivers", "etc", "hosts")
	}
	s.sudoAvailable = func() bool {
		if s.goos == "windows" {
			return false
		}
		_, err := exec.LookPath("sudo")
		return err == nil
	}
	s.sudoFree = func() bool { return exec.Command("sudo", "-n", "true").Run() == nil }
	s.isAdmin = func() bool {
		if s.goos == "windows" {
			c := exec.Command("net", "session")
			hideWindow(c)
			return c.Run() == nil
		}
		return os.Getuid() == 0
	}
	s.checkPassword = func(password string) error {
		if password == "" || !s.sudoAvailable() {
			return nil
		}
		c, err := sudoCmd(password, "-k", "true") // -k ignores cached credentials
		if err == nil {
			err = c.Run()
		}
		if err != nil {
			return errWrongPassword
		}
		return nil
	}
	s.run = s.runSudo
	s.elevated = s.runElevated
	return s
}

// needsPassword reports whether sudo exists and asks for a password.
func (s *system) needsPassword() bool {
	return s.goos != "windows" && s.sudoAvailable() && !s.sudoFree()
}

// sudoCmd returns a command run by sudo with the password on stdin. Messages
// are forced to English because failures are recognized by their text.
func sudoCmd(password string, args ...string) (*exec.Cmd, error) {
	if strings.ContainsAny(password, "\r\n\x00") {
		return nil, errors.New("invalid sudo password")
	}
	c := exec.Command("sudo", append([]string{"-S", "-p", ""}, args...)...)
	c.Env = append(os.Environ(), "LC_ALL=C")
	c.Stdin = strings.NewReader(password + "\n")
	return c, nil
}

func (s *system) runSudo(command, password string) (string, error) {
	c := exec.Command("sh", "-c", command)
	if s.sudoAvailable() {
		var err error
		if c, err = sudoCmd(password, "sh", "-c", command); err != nil {
			return "", err
		}
	}
	var stdout, stderr strings.Builder
	c.Stdout, c.Stderr = &stdout, &stderr
	if err := c.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", errors.New(msg)
		}
		return "", err
	}
	return stdout.String(), nil
}

var errWrongPassword = errors.New("Wrong sudo password")

var wrongPasswordRe = regexp.MustCompile(`(?i)incorrect password|no password was provided|incorrect authentication|authentication fail`)

func quotePS(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'" }
func quoteSh(v string) string { return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'" }

func encodedPS(script string) string {
	var b []byte
	for _, u := range utf16.Encode([]rune(script)) {
		b = append(b, byte(u), byte(u>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}

func powershell(script string) (string, error) {
	c := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand", encodedPS(script))
	hideWindow(c)
	out, err := c.CombinedOutput()
	if err != nil && len(out) > 0 {
		err = errors.New(strings.TrimSpace(string(out)))
	}
	return string(out), err
}

// runElevated shows one UAC prompt unless the process is already elevated.
func (s *system) runElevated(script string) error {
	if !s.isAdmin() {
		script = `$proc = Start-Process powershell -ArgumentList @('-NoProfile','-NonInteractive','-ExecutionPolicy','Bypass',` +
			`'-WindowStyle','Hidden','-EncodedCommand','` + encodedPS(script) + `') -Verb RunAs -Wait -PassThru -WindowStyle Hidden; ` +
			`if ($proc.ExitCode -ne 0) { throw "Elevated command exited with code $($proc.ExitCode)" }`
	}
	_, err := powershell(script)
	if err != nil && (strings.Contains(err.Error(), "canceled by the user") || strings.Contains(err.Error(), "operation was canceled")) {
		return errors.New("User canceled UAC prompt")
	}
	return err
}

// ---- hosts file ----

func (s *system) eol() string {
	if s.goos == "windows" {
		return "\r\n"
	}
	return "\n"
}

func (s *system) readHosts() string { b, _ := os.ReadFile(s.hostsFile); return string(b) }

func containsAny(line string, hosts []string) bool {
	for _, h := range hosts {
		if strings.Contains(line, h) {
			return true
		}
	}
	return false
}

// normalize trims trailing blank lines and ends the file with one newline.
func (s *system) normalize(content string) string {
	return strings.TrimRight(content, " \t\r\n\v\f") + s.eol()
}

func (s *system) withoutHosts(content string, hosts []string) string {
	var keep []string
	for _, l := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		if !containsAny(l, hosts) {
			keep = append(keep, l)
		}
	}
	return s.normalize(strings.Join(keep, s.eol()))
}

// dnsStatus reports per tool whether all its hosts are redirected.
func (s *system) dnsStatus() map[string]bool {
	content := s.readHosts()
	out := map[string]bool{}
	for _, t := range tools {
		out[t] = true
		for _, h := range ToolHosts[t] {
			out[t] = out[t] && strings.Contains(content, h)
		}
	}
	return out
}

func (s *system) writeHosts(next, password string) error {
	if s.goos == "windows" {
		if err := replaceHosts(s.hostsFile, next); err != nil {
			return err
		}
		return s.elevated("ipconfig /flushdns | Out-Null")
	}
	if _, err := s.run("printf '%s' "+quoteSh(next)+" | tee "+quoteSh(s.hostsFile)+" > /dev/null", password); err != nil {
		return err
	}
	flush := "resolvectl flush-caches 2>/dev/null || true"
	if s.goos == "darwin" {
		flush = "dscacheutil -flushcache && killall -HUP mDNSResponder"
	}
	_, err := s.run(flush, password)
	return err
}

// replaceHosts swaps the file in with a rollback on failure (Windows).
func replaceHosts(target, next string) error {
	tmp, bak := target+".9router.new", target+".9router.bak"
	defer os.Remove(tmp)
	if err := os.WriteFile(tmp, []byte(next), 0o644); err != nil {
		return err
	}
	_ = os.Remove(bak)
	if err := os.Rename(target, bak); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Rename(bak, target)
		return err
	}
	_ = os.Remove(bak)
	return nil
}

func dnsError(action string, err error) error {
	if wrongPasswordRe.MatchString(err.Error()) {
		return errWrongPassword
	}
	return fmt.Errorf("Failed to %s DNS entry: %w", action, err)
}

// setDNS adds or removes the hosts entries of one tool.
func (s *system) setDNS(tool string, on bool, password string) error {
	hosts, ok := ToolHosts[tool]
	if !ok {
		return fmt.Errorf("Unknown tool: %s", tool)
	}
	raw, err := os.ReadFile(s.hostsFile)
	if err != nil { // never replace a file that could not be read
		return dnsError(map[bool]string{true: "add", false: "remove"}[on], err)
	}
	content := string(raw)
	var change []string
	for _, h := range hosts {
		if strings.Contains(content, h) != on {
			change = append(change, h)
		}
	}
	if len(change) == 0 {
		s.logf("🌐 DNS %s: already %s", tool, map[bool]string{true: "active", false: "inactive"}[on])
		return nil
	}
	if !on {
		if err := s.writeHosts(s.withoutHosts(content, change), password); err != nil {
			return dnsError("remove", err)
		}
		s.logf("🌐 DNS %s: ✅ removed %s", tool, strings.Join(change, ", "))
		return nil
	}
	next := s.normalize(content)
	for _, h := range change {
		next += "127.0.0.1 " + h + s.eol()
	}
	if err := s.writeHosts(next, password); err != nil {
		return dnsError("add", err)
	}
	s.logf("🌐 DNS %s: ✅ added %s", tool, strings.Join(change, ", "))
	return nil
}

func (s *system) removeAllDNS(password string) {
	for _, t := range tools {
		if err := s.setDNS(t, false, password); err != nil {
			s.errf("DNS %s: failed to remove — %v", t, err)
		}
	}
}

// removeAllDNSNow removes every tool entry without elevation, for shutdown.
// It does nothing when the process may not write the hosts file.
func (s *system) removeAllDNSNow() {
	content := s.readHosts()
	if content == "" || !containsAny(content, allToolHosts()) {
		return
	}
	if err := os.WriteFile(s.hostsFile, []byte(s.withoutHosts(content, allToolHosts())), 0o644); err != nil {
		return
	}
	var c *exec.Cmd
	switch s.goos {
	case "windows":
		c = exec.Command("ipconfig", "/flushdns")
	case "darwin":
		c = exec.Command("sh", "-c", "dscacheutil -flushcache && killall -HUP mDNSResponder")
	default:
		c = exec.Command("resolvectl", "flush-caches")
	}
	hideWindow(c)
	_ = c.Run()
}
