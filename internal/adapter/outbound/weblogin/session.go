// Port of 9router open-sse/services/webLogin.js — interactive web-login
// session state. The browser automation part of the original is unavailable
// in an HTTP-only build, so a login session immediately resolves to the same
// error the original reports when no Chrome/Chromium executable is present.
package weblogin

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// PollIntervalMS mirrors POLL_INTERVAL_MS.
	pollIntervalMS = 1500
	// LoginTimeoutMS mirrors LOGIN_TIMEOUT_MS.
	loginTimeoutMS = 300000
)

// Session mirrors the providerId -> session entry.
type Session struct {
	ProviderID        string `json:"provider"`
	Profile           string `json:"profile"`
	Status            string `json:"status"` // running | success | error | timeout | cancelled
	StartedAt         int64  `json:"startedAt"`
	Error             string `json:"error,omitempty"`
	Credential        string `json:"-"`
	SavedConnectionID string `json:"-"`
	AccountEmail      string `json:"-"`
}

var (
	sessionsMu   sync.Mutex
	sessions     = map[string]*Session{}
	busyProfiles = map[string]string{}
)

// WritableDataDir mirrors getWritableDataDir.
func WritableDataDir() string {
	candidates := []string{}
	if v := os.Getenv("DATA_DIR"); v != "" {
		candidates = append(candidates, v)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".9router"))
	}
	candidates = append(candidates, filepath.Join(os.TempDir(), "9router"))
	for _, base := range candidates {
		if err := os.MkdirAll(base, 0o755); err != nil {
			continue
		}
		if info, err := os.Stat(base); err == nil && info.IsDir() {
			return base
		}
	}
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return wd
}

// SanitizeProfileName mirrors sanitizeProfileName.
func SanitizeProfileName(name string) string {
	var b strings.Builder
	runes := []rune(strings.TrimSpace(name))
	if len(runes) > 40 {
		runes = runes[:40]
	}
	for _, r := range runes {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "default"
	}
	return b.String()
}

func profileDir(profileName string) string {
	return filepath.Join(WritableDataDir(), "browser-profiles", SanitizeProfileName(profileName))
}

// GetWebLoginStatus mirrors getWebLoginStatus.
func GetWebLoginStatus(providerID string) *Session {
	sessionsMu.Lock()
	defer sessionsMu.Unlock()
	return sessions[providerID]
}

// ListWebLoginProfiles mirrors listWebLoginProfiles.
func ListWebLoginProfiles() []string {
	root := filepath.Join(WritableDataDir(), "browser-profiles")
	entries, err := os.ReadDir(root)
	if err != nil {
		return []string{}
	}
	out := []string{}
	for _, e := range entries {
		if e.IsDir() && e.Name() != "web-login" {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// CancelWebLogin mirrors cancelWebLogin.
func CancelWebLogin(providerID string) bool {
	sessionsMu.Lock()
	defer sessionsMu.Unlock()
	s, ok := sessions[providerID]
	if !ok || s.Status != "running" {
		return false
	}
	s.Status = "cancelled"
	return true
}

// StartWebLogin mirrors startWebLogin. The original launches a headed Chrome
// window; without browser automation the session fails with the same error
// the original raises when no Chrome/Chromium executable exists.
func StartWebLogin(providerID, profileName string) (*Session, error) {
	cfg, ok := GetWebLoginConfig(providerID)
	if !ok {
		return nil, &LoginError{Msg: `No web-login config for provider "` + providerID + `"`}
	}
	_ = cfg
	sessionsMu.Lock()
	defer sessionsMu.Unlock()
	if existing, ok := sessions[providerID]; ok && existing.Status == "running" {
		return existing, nil
	}
	profile := SanitizeProfileName(profileName)
	if other, busy := busyProfiles[profile]; busy {
		return nil, &LoginError{Msg: `Profile "` + profile + `" is already open for ` + other + ` — finish that login first or pick another profile`}
	}
	sess := &Session{ProviderID: providerID, Profile: profile, Status: "running", StartedAt: time.Now().UnixMilli()}
	sessions[providerID] = sess
	busyProfiles[profile] = providerID
	// Browser launch is not available: resolve to the source's missing-Chrome error.
	sess.Status = "error"
	sess.Error = MissingBrowserMessage()
	delete(busyProfiles, profile)
	return sess, nil
}

// LoginError mirrors a thrown Error in startWebLogin.
type LoginError struct{ Msg string }

func (e *LoginError) Error() string { return e.Msg }
