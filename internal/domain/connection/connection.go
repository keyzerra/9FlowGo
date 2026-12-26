// Package connection holds the Connection aggregate: one credential for one
// provider plus its health state (per-model cooldown locks and backoff level).
package connection

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// AuthType is how the connection authenticates upstream.
type AuthType string

const (
	AuthAPIKey AuthType = "apikey"
	AuthOAuth  AuthType = "oauth"
	// AuthCookie is a browser-harvested cookie jar (web-cookie providers).
	AuthCookie AuthType = "cookie"
	// AuthLease borrows the MiniMax Code desktop app's sign-in; no secret is stored.
	AuthLease AuthType = "mcode-lease"
)

// Status is the health status shown to operators.
type Status string

const (
	StatusActive      Status = "active"
	StatusUnknown     Status = "unknown" // never checked
	StatusUnavailable Status = "unavailable"
	StatusError       Status = "error" // its last test failed; still used for requests
)

// AllModels is the lock key for an account-wide lock (no specific model).
const AllModels = "__all"

// MaxBackoffLevel caps the exponential backoff level.
const MaxBackoffLevel = 15

// Connection is the aggregate root.
type Connection struct {
	ID           string
	Provider     string
	Name         string
	AuthType     AuthType
	Priority     int
	Active       bool
	APIKey       string
	AccessToken  string
	RefreshToken string
	ExpiresAt    *time.Time

	Status          Status
	LastError       string
	LastErrorStatus int
	BackoffLevel    int
	// Locks maps model (or AllModels) → locked-until time.
	Locks map[string]time.Time

	// Options carries provider-specific settings (region, deployment, projectId, ...).
	Options map[string]string

	LastUsedAt          *time.Time
	ConsecutiveUseCount int

	CreatedAt time.Time
	UpdatedAt time.Time
}

// New validates and builds a connection.
func New(id, provider, name string, authType AuthType, priority int, apiKey string, now time.Time) (*Connection, error) {
	provider = strings.TrimSpace(provider)
	if id == "" || provider == "" {
		return nil, fmt.Errorf("%w: id and provider are required", shared.ErrInvalid)
	}
	if authType == "" {
		authType = AuthAPIKey
	}
	if authType != AuthAPIKey && authType != AuthOAuth && authType != AuthCookie {
		return nil, fmt.Errorf("%w: unknown authType %q", shared.ErrInvalid, authType)
	}
	if authType == AuthAPIKey && strings.TrimSpace(apiKey) == "" {
		return nil, fmt.Errorf("%w: apiKey is required", shared.ErrInvalid)
	}
	if priority <= 0 {
		priority = 1
	}
	return &Connection{
		ID: id, Provider: provider, Name: name, AuthType: authType, Priority: priority,
		Active: true, APIKey: strings.TrimSpace(apiKey), Status: StatusActive,
		Locks: map[string]time.Time{}, CreatedAt: now, UpdatedAt: now,
	}, nil
}

// NewOAuth builds a connection from an OAuth token set.
func NewOAuth(id, provider, name string, tokens Tokens, now time.Time) (*Connection, error) {
	if id == "" || provider == "" || tokens.AccessToken == "" {
		return nil, fmt.Errorf("%w: id, provider and access token are required", shared.ErrInvalid)
	}
	c := &Connection{ID: id, Provider: provider, Name: name, AuthType: AuthOAuth, Priority: 1, Active: true,
		Status: StatusActive, Locks: map[string]time.Time{}, CreatedAt: now}
	c.ApplyTokens(tokens, now)
	return c, nil
}

// NewLease builds a connection that borrows its token from the MiniMax Code
// desktop app installed under dataDir.
func NewLease(id, provider, name, dataDir string, now time.Time) (*Connection, error) {
	if id == "" || provider == "" || dataDir == "" {
		return nil, fmt.Errorf("%w: id, provider and data directory are required", shared.ErrInvalid)
	}
	c := &Connection{ID: id, Provider: provider, Name: name, AuthType: AuthLease, Priority: 1, Active: true,
		Status: StatusActive, Locks: map[string]time.Time{}, CreatedAt: now, UpdatedAt: now}
	SetPSD(c, map[string]any{"mcodeDataDir": dataDir})
	return c, nil
}

// Tokens is an OAuth token set.
type Tokens struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    *time.Time
	// APIKey is a key issued along with the tokens (Nous agent key).
	APIKey string
}

// ApplyTokens stores a refreshed token set. An empty refresh token keeps the old
// one (many providers only rotate it occasionally).
func (c *Connection) ApplyTokens(t Tokens, now time.Time) {
	c.AccessToken = t.AccessToken
	if t.RefreshToken != "" {
		c.RefreshToken = t.RefreshToken
	}
	if t.APIKey != "" {
		c.APIKey = t.APIKey
	}
	c.ExpiresAt = t.ExpiresAt
	c.UpdatedAt = now
}

// NeedsRefresh reports whether an OAuth token expires within lead.
func (c *Connection) NeedsRefresh(now time.Time, lead time.Duration) bool {
	return c.AuthType == AuthOAuth && c.RefreshToken != "" && c.ExpiresAt != nil && !c.ExpiresAt.After(now.Add(lead))
}

// Option returns an option value or def.
func (c *Connection) Option(key, def string) string {
	if v := c.Options[key]; v != "" {
		return v
	}
	return def
}

// Secret returns the credential sent upstream.
func (c *Connection) Secret() string {
	if c.AuthType == AuthOAuth {
		return c.AccessToken
	}
	return c.APIKey
}

// MaskedSecret returns a display-safe form of the secret.
func (c *Connection) MaskedSecret() string { return Mask(c.Secret()) }

// DisplayName is the operator-facing name.
func (c *Connection) DisplayName() string {
	if c.Name != "" {
		return c.Name
	}
	if len(c.ID) > 8 {
		return c.ID[:8]
	}
	return c.ID
}

// IsLockedFor reports whether the connection must not serve model at now.
// An account-wide lock blocks every model.
func (c *Connection) IsLockedFor(model string, now time.Time) bool {
	if until, ok := c.Locks[AllModels]; ok && until.After(now) {
		return true
	}
	if model == "" {
		return false
	}
	until, ok := c.Locks[model]
	return ok && until.After(now)
}

// EarliestLockUntil returns the earliest active lock expiry relevant to model.
func (c *Connection) EarliestLockUntil(model string, now time.Time) (time.Time, bool) {
	var best time.Time
	for _, key := range []string{model, AllModels} {
		if key == "" {
			continue
		}
		if until, ok := c.Locks[key]; ok && until.After(now) && (best.IsZero() || until.Before(best)) {
			best = until
		}
	}
	return best, !best.IsZero()
}

// CoolDown locks the connection for model (or account-wide when model is empty)
// until the given time and records the error.
func (c *Connection) CoolDown(model string, until time.Time, newBackoffLevel int, status int, reason string, now time.Time) {
	if c.Locks == nil {
		c.Locks = map[string]time.Time{}
	}
	key := model
	if key == "" {
		key = AllModels
	}
	c.Locks[key] = until
	c.Status = StatusUnavailable
	if len(reason) > 200 {
		reason = reason[:200]
	}
	c.LastError = reason
	c.LastErrorStatus = status
	if newBackoffLevel < 0 {
		newBackoffLevel = 0
	}
	if newBackoffLevel > MaxBackoffLevel {
		newBackoffLevel = MaxBackoffLevel
	}
	c.BackoffLevel = newBackoffLevel
	c.UpdatedAt = now
}

// MarkSuccess clears the lock of the model that just succeeded, the account-wide
// lock and any expired locks. Error state is reset only when no active lock remains.
// It returns true if anything changed (so callers can skip a write).
func (c *Connection) MarkSuccess(model string, now time.Time) bool {
	changed := false
	for key, until := range c.Locks {
		if key == AllModels || (model != "" && key == model) || !until.After(now) {
			delete(c.Locks, key)
			changed = true
		}
	}
	if len(c.Locks) == 0 && (c.Status != StatusActive || c.LastError != "" || c.BackoffLevel != 0) {
		c.Status = StatusActive
		c.LastError = ""
		c.LastErrorStatus = 0
		c.BackoffLevel = 0
		changed = true
	}
	if changed {
		c.UpdatedAt = now
	}
	return changed
}

// RecordTest stores the outcome of an operator-run credential test. A
// failure shows as the account's status and last error: it does not lock it.
func (c *Connection) RecordTest(ok bool, reason string, status int, now time.Time) {
	if ok {
		active := false
		for _, until := range c.Locks {
			if until.After(now) {
				active = true
			}
		}
		if !active {
			c.Status, c.LastError, c.LastErrorStatus = StatusActive, "", 0
		}
	} else {
		if len(reason) > 200 {
			reason = reason[:200]
		}
		c.Status, c.LastError, c.LastErrorStatus = StatusError, reason, status
	}
	c.UpdatedAt = now
}

// RecordUse updates round-robin bookkeeping.
func (c *Connection) RecordUse(now time.Time, sticky bool) {
	t := now
	c.LastUsedAt = &t
	if sticky {
		c.ConsecutiveUseCount++
	} else {
		c.ConsecutiveUseCount = 1
	}
}

// Mask hides all but the last 4 characters of a secret.
func Mask(s string) string {
	if s == "" {
		return ""
	}
	if len(s) <= 8 {
		return "****"
	}
	return s[:3] + "..." + s[len(s)-4:]
}

// OAuthPSDOptionsKey is the Connection.Options key holding the JSON-encoded
// provider-specific data (dpopJwk, agentKeyId, scopes, clientId, …), shared by
// the OAuth login and refresh paths.
const OAuthPSDOptionsKey = "oauth_psd"

// SetPSD stores provider-specific data on a connection under the reserved
// Options key (a JSON blob, since Options is map[string]string).
func SetPSD(c *Connection, psd map[string]any) {
	if c.Options == nil {
		c.Options = map[string]string{}
	}
	if b, err := json.Marshal(psd); err == nil {
		c.Options[OAuthPSDOptionsKey] = string(b)
	}
}
