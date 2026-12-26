package oauth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	_ "modernc.org/sqlite" // Zed kv_store reader
)

// Port of 9router src/lib/oauth/utils/zedCredentials.js — read the signed-in
// Zed IDE session from the OS keyring and system_id from Zed's kv_store.

const (
	ZedDefaultCredentialsURL = "https://zed.dev"
	ZedKeyringLabel          = "zed-github-account"
)

// ZedIDECredentials is readZedIdeCredentials' result.
type ZedIDECredentials struct {
	Found          bool
	UserID         string
	AccessToken    string
	SystemID       string
	CredentialsURL string
	Error          string
}

func zedSettingsPaths() []string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		return []string{filepath.Join(home, "Library/Application Support/Zed/settings.json")}
	case "windows":
		local := os.Getenv("LOCALAPPDATA")
		if local == "" {
			local = filepath.Join(home, "AppData", "Local")
		}
		return []string{filepath.Join(local, "Zed", "settings.json")}
	}
	xdg := os.Getenv("XDG_CONFIG_HOME")
	if xdg == "" {
		xdg = filepath.Join(home, ".config")
	}
	return []string{filepath.Join(xdg, "zed", "settings.json")}
}

// ResolveZedCredentialsURL reads credentials_url / server_url from Zed settings.
func ResolveZedCredentialsURL() string {
	for _, p := range zedSettingsPaths() {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var s map[string]any
		if json.Unmarshal(b, &s) != nil {
			continue
		}
		for _, k := range []string{"credentials_url", "server_url"} {
			if v, ok := s[k].(string); ok && v != "" {
				return strings.TrimRight(v, "/")
			}
		}
	}
	return ZedDefaultCredentialsURL
}

// ZedGlobalDBPaths mirrors getZedGlobalDbPaths.
func ZedGlobalDBPaths() []string {
	home, _ := os.UserHomeDir()
	var base string
	switch runtime.GOOS {
	case "darwin":
		base = filepath.Join(home, "Library/Application Support/Zed/db")
	case "windows":
		local := os.Getenv("LOCALAPPDATA")
		if local == "" {
			local = filepath.Join(home, "AppData", "Local")
		}
		base = filepath.Join(local, "Zed", "db")
	default:
		xdg := os.Getenv("XDG_DATA_HOME")
		if xdg == "" {
			xdg = filepath.Join(home, ".local", "share")
		}
		base = filepath.Join(xdg, "zed", "db")
	}
	var out []string
	for _, c := range []string{"0-global", "0-stable", "0-preview"} {
		out = append(out, filepath.Join(base, c, "db.sqlite"))
	}
	return out
}

// ReadZedSystemID reads system_id from Zed's kv_store (read-only).
func ReadZedSystemID() string {
	for _, p := range ZedGlobalDBPaths() {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: p}).EscapedPath()+"?mode=ro")
		if err != nil {
			continue
		}
		var v sql.NullString
		err = db.QueryRow("SELECT value FROM kv_store WHERE key = ? LIMIT 1", "system_id").Scan(&v)
		db.Close()
		if err == nil && strings.TrimSpace(v.String) != "" {
			return strings.TrimSpace(v.String)
		}
	}
	return ""
}

func runTool(timeout time.Duration, name string, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errb strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	return out.String(), errb.String(), err
}

var (
	reSecretUsername = regexp.MustCompile(`attribute\.username\s*=\s*(\S+)`)
	reSecretLabel    = regexp.MustCompile(`(?m)^\s*label\s*=\s*(.+)$`)
	reSecretSecret   = regexp.MustCompile(`(?m)^\s*secret\s*=\s*(.*)$`)
)

type secretItem struct{ label, username, secret string }

func parseSecretToolSearch(text string) []secretItem {
	var it secretItem
	if m := reSecretUsername.FindStringSubmatch(text); m != nil {
		it.username = m[1]
	}
	if m := reSecretLabel.FindStringSubmatch(text); m != nil {
		it.label = strings.TrimSpace(m[1])
	}
	hasSecret := false
	if m := reSecretSecret.FindStringSubmatch(text); m != nil {
		it.secret, hasSecret = strings.TrimSpace(m[1]), true
	}
	if it.username == "" && !hasSecret && it.label == "" {
		return nil
	}
	return []secretItem{it}
}

func isNotFound(err error) bool { return errors.Is(err, exec.ErrNotFound) }

func readLinuxZed(credURL string) (string, string, string) {
	out, serr, err := runTool(8*time.Second, "secret-tool", "search", "--all", "url", credURL)
	if err != nil && isNotFound(err) {
		return "", "", "secret-tool not found (install libsecret / secret-tools)"
	}
	items := parseSecretToolSearch(serr + "\n" + out)
	for _, it := range items {
		if it.label == ZedKeyringLabel && it.username != "" && it.secret != "" {
			return it.username, it.secret, ""
		}
	}
	for _, it := range items {
		if it.username != "" && it.secret != "" {
			return it.username, it.secret, ""
		}
	}
	look, lerr, err := runTool(8*time.Second, "secret-tool", "lookup", "url", credURL)
	if err != nil {
		if isNotFound(err) {
			return "", "", "secret-tool not found (install libsecret / secret-tools)"
		}
		return "", "", firstNonEmpty(strings.TrimSpace(lerr), err.Error(), "Failed to read Linux keyring")
	}
	token := strings.TrimSpace(look)
	if token == "" {
		return "", "", "Empty Zed keyring secret"
	}
	for _, it := range items {
		if it.username != "" {
			return it.username, token, ""
		}
	}
	return "", "", "Zed keyring entry missing username (user id)"
}

var (
	reMacPassword = regexp.MustCompile(`(?m)password:\s*"(.*)"\s*$`)
	reMacEmptyPw  = regexp.MustCompile(`(?m)password:\s*$`)
	reMacAcct1    = regexp.MustCompile(`"acct"<blob>="([^"]*)"`)
	reMacAcct2    = regexp.MustCompile(`"acct"<blob>=0x[0-9A-Fa-f]+\s+"([^"]*)"`)
	reBackslash   = regexp.MustCompile(`\\(.)`)
)

func readMacZed(credURL string) (string, string, string) {
	stripped := strings.TrimRight(regexp.MustCompile(`(?i)^https?://`).ReplaceAllString(credURL, ""), "/")
	seen := map[string]bool{}
	lastErr := ""
	for _, server := range []string{credURL, stripped, "zed.dev"} {
		if server == "" || seen[server] {
			continue
		}
		seen[server] = true
		out, serr, err := runTool(8*time.Second, "security", "find-internet-password", "-s", server, "-g")
		if err != nil {
			lastErr = firstNonEmpty(strings.TrimSpace(serr), err.Error(), lastErr)
			continue
		}
		combined := out + "\n" + serr
		password, hasPw := "", false
		if m := reMacPassword.FindStringSubmatch(combined); m != nil {
			password, hasPw = reBackslash.ReplaceAllString(m[1], "$1"), true
		} else if reMacEmptyPw.MatchString(combined) {
			hasPw = true
		}
		account := ""
		if m := reMacAcct1.FindStringSubmatch(combined); m != nil {
			account = m[1]
		} else if m := reMacAcct2.FindStringSubmatch(combined); m != nil {
			account = m[1]
		}
		if password != "" && account != "" {
			return account, password, ""
		}
		if hasPw && password != "" && account == "" {
			lastErr = "Found Zed keychain password but missing account (user id)"
		}
	}
	return "", "", firstNonEmpty(lastErr, "Zed credentials not found in macOS Keychain")
}

const zedWinScript = `$ErrorActionPreference = 'Stop'
Add-Type -TypeDefinition @"
using System;
using System.Runtime.InteropServices;
using System.Text;
public class ZedCred {
  [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
  public struct CREDENTIAL {
    public uint Flags; public uint Type; public string TargetName; public string Comment;
    public System.Runtime.InteropServices.ComTypes.FILETIME LastWritten;
    public uint CredentialBlobSize; public IntPtr CredentialBlob; public uint Persist;
    public uint AttributeCount; public IntPtr Attributes; public string TargetAlias; public string UserName;
  }
  [DllImport("advapi32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
  public static extern bool CredRead(string target, uint type, uint reservedFlag, out IntPtr credentialPtr);
  [DllImport("advapi32.dll", SetLastError = true)]
  public static extern void CredFree(IntPtr cred);
  public static string Read(string target) {
    IntPtr p;
    if (!CredRead(target, 1, 0, out p)) return null;
    try {
      var c = (CREDENTIAL)Marshal.PtrToStructure(p, typeof(CREDENTIAL));
      string secret = "";
      if (c.CredentialBlob != IntPtr.Zero && c.CredentialBlobSize > 0) {
        byte[] bytes = new byte[c.CredentialBlobSize];
        Marshal.Copy(c.CredentialBlob, bytes, 0, (int)c.CredentialBlobSize);
        secret = Encoding.UTF8.GetString(bytes);
      }
      return (c.UserName ?? "") + "\n" + secret;
    } finally { CredFree(p); }
  }
}
"@
$r = [ZedCred]::Read(%s)
if ($null -eq $r) { exit 2 }
Write-Output $r`

func readWindowsZed(credURL string) (string, string, string) {
	target, _ := json.Marshal("zed:url=" + credURL)
	script := strings.Replace(zedWinScript, "%s", string(target), 1)
	out, serr, err := runTool(15*time.Second, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 2 {
			return "", "", "Zed credentials not found in Windows Credential Manager"
		}
		return "", "", firstNonEmpty(strings.TrimSpace(serr), err.Error(), "Failed to read Windows credentials")
	}
	text := strings.TrimPrefix(out, "\uFEFF")
	nl := strings.Index(text, "\n")
	if nl < 0 {
		return "", "", "Malformed Windows credential payload"
	}
	user := strings.TrimSpace(text[:nl])
	token := strings.TrimSuffix(strings.TrimSuffix(text[nl+1:], "\n"), "\r")
	if user == "" || token == "" {
		return "", "", "Windows Credential Manager entry missing username or secret"
	}
	return user, token, ""
}

// ReadZedIDECredentials mirrors readZedIdeCredentials.
func ReadZedIDECredentials() ZedIDECredentials {
	credURL := ResolveZedCredentialsURL()
	var user, token, errMsg string
	switch runtime.GOOS {
	case "linux":
		user, token, errMsg = readLinuxZed(credURL)
	case "darwin":
		user, token, errMsg = readMacZed(credURL)
	case "windows":
		user, token, errMsg = readWindowsZed(credURL)
	default:
		return ZedIDECredentials{Error: "Zed auto-import is not supported on platform " + runtime.GOOS, CredentialsURL: credURL}
	}
	if user == "" || token == "" {
		return ZedIDECredentials{Error: firstNonEmpty(errMsg, "Zed IDE session not found in the system keyring. Sign in to Zed, then retry."), CredentialsURL: credURL}
	}
	sys := ReadZedSystemID()
	if sys == "" {
		sys = randomUUID()
	}
	return ZedIDECredentials{Found: true, UserID: user, AccessToken: token, SystemID: sys, CredentialsURL: credURL}
}
