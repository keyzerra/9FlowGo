package mitm

import (
	"bytes"
	"crypto/sha1"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Port of 9router src/mitm/cert/install.js: the CA in the system trust store.

const linuxCertName = "9router-root-ca.crt"

// linuxTrust lists the trust directories by distribution family (Debian,
// Arch, Fedora, openSUSE); the first is the default.
var linuxTrust = []struct{ dir, cmd string }{
	{"/usr/local/share/ca-certificates", "update-ca-certificates"},
	{"/etc/ca-certificates/trust-source/anchors", "update-ca-trust"},
	{"/etc/pki/ca-trust/source/anchors", "update-ca-trust"},
	{"/etc/pki/trust/anchors", "update-ca-certificates"},
}

func linuxStore() (dest, cmd string) {
	c := linuxTrust[0]
	for _, t := range linuxTrust {
		if exists(t.dir) {
			c = t
			break
		}
	}
	return filepath.Join(c.dir, linuxCertName), c.cmd
}

func fingerprint(certPath string) string {
	c, err := readCert(certPath)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%X", sha1.Sum(c.Raw))
}

const macKeychain = "/Library/Keychains/System.keychain"

// certInstalled reports whether exactly this certificate is trusted; a stale
// one with the same name does not count.
func (s *system) certInstalled(certPath string) bool {
	if s.goos == "linux" {
		dest, _ := linuxStore()
		want, err := os.ReadFile(certPath)
		got, err2 := os.ReadFile(dest)
		return err == nil && err2 == nil && bytes.Equal(want, got)
	}
	fp := fingerprint(certPath)
	if fp == "" {
		return false
	}
	if s.goos == "windows" {
		c := exec.Command("certutil", "-store", "Root", fp)
		hideWindow(c)
		return c.Run() == nil
	}
	out, err := exec.Command("security", "find-certificate", "-a", "-c", rootCACN, "-Z", macKeychain).Output()
	return err == nil && strings.Contains(strings.ToUpper(string(out)), "SHA-1 HASH: "+fp) &&
		exec.Command("security", "verify-cert", "-c", certPath, "-p", "ssl", "-k", macKeychain).Run() == nil
}

func (s *system) installCert(password, certPath string) error {
	if !exists(certPath) {
		return fmt.Errorf("Certificate file not found: %s", certPath)
	}
	if s.certInstalled(certPath) {
		s.logf("🔐 Cert: already trusted ✅")
		return nil
	}
	switch s.goos {
	case "windows":
		err := s.elevated("certutil -delstore Root " + quotePS(rootCACN) + " 2>$null | Out-Null\n" +
			"& certutil -addstore Root " + quotePS(certPath) + " 2>&1 | Out-Null\n" +
			`if ($LASTEXITCODE -ne 0) { throw "certutil exit $LASTEXITCODE" }`)
		if err != nil {
			return fmt.Errorf("Failed to install certificate: %w", err)
		}
	case "darwin":
		_, err := s.run("security delete-certificate -c "+quoteSh(rootCACN)+" "+macKeychain+" 2>/dev/null || true; "+
			"security add-trusted-cert -d -r trustRoot -k "+macKeychain+" "+quoteSh(certPath), password)
		if err != nil {
			if strings.Contains(err.Error(), "canceled") {
				return errors.New("User canceled authorization")
			}
			return errors.New("Certificate install failed")
		}
	default:
		if !s.sudoAvailable() {
			s.logf("🔐 Cert: cannot install to system store without sudo — trust this file on clients: %s", certPath)
			updateNSS(certPath, true)
			return nil
		}
		dest, cmd := linuxStore()
		if _, err := s.run("cp "+quoteSh(certPath)+" "+quoteSh(dest)+" && chmod 644 "+quoteSh(dest)+" && ("+cmd+" 2>/dev/null || true)", password); err != nil {
			return fmt.Errorf("Certificate install failed: %w", err)
		}
		updateNSS(certPath, true)
	}
	s.logf("🔐 Cert: ✅ installed to the system trust store")
	return nil
}

func (s *system) uninstallCert(password, certPath string) error {
	if !s.certInstalled(certPath) {
		s.logf("🔐 Cert: not found in system store")
		return nil
	}
	var err error
	switch s.goos {
	case "windows":
		err = s.elevated("certutil -delstore Root " + quotePS(rootCACN))
	case "darwin":
		_, err = s.run("security delete-certificate -Z "+fingerprint(certPath)+" "+macKeychain, password)
	default:
		updateNSS("", false)
		if !s.sudoAvailable() {
			return nil
		}
		dest, cmd := linuxStore()
		_, err = s.run("rm -f "+quoteSh(dest)+" && ("+cmd+" 2>/dev/null || true)", password)
	}
	if err != nil {
		return fmt.Errorf("Failed to uninstall certificate: %w", err)
	}
	s.logf("🔐 Cert: ✅ uninstalled from the system trust store")
	return nil
}

// updateNSS adds or removes the CA in the user's Chromium and Firefox
// databases (Linux, best effort; needs NSS certutil).
func updateNSS(certPath string, add bool) {
	home, err := os.UserHomeDir()
	if _, lerr := exec.LookPath("certutil"); err != nil || lerr != nil {
		return
	}
	dirs := []string{filepath.Join(home, ".pki/nssdb"), filepath.Join(home, "snap/chromium/current/.pki/nssdb")}
	for _, base := range []string{".mozilla/firefox", "snap/firefox/common/.mozilla/firefox"} {
		profiles, _ := filepath.Glob(filepath.Join(home, base, "*"))
		for _, p := range profiles {
			if exists(filepath.Join(p, "cert9.db")) || exists(filepath.Join(p, "cert8.db")) {
				dirs = append(dirs, p)
			}
		}
	}
	args := []string{"-D", "-n", rootCACN}
	if add {
		args = []string{"-A", "-t", "C,,", "-n", rootCACN, "-i", certPath}
	}
	for _, d := range dirs {
		if exists(d) && exec.Command("certutil", append([]string{"-d", "sql:" + d}, args...)...).Run() != nil {
			_ = exec.Command("certutil", append([]string{"-d", d}, args...)...).Run()
		}
	}
}
