package oauth

import (
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// CredentialOps mirrors the dynamic credential map the JS refresh handlers
// read and write (accessToken, apiKey, token, copilotToken, providerSpecificData,
// …). Only the fields the refresh paths touch are modeled; unknown members are
// carried verbatim in Extra so a merge never drops a sibling credential.
type CredentialOps struct {
	AccessToken           string
	APIKey                string
	Token                 string
	RefreshToken          string
	IDToken               string
	ExpiresIn             int64
	ExpiresAt             time.Time
	HasExpiresAt          bool
	ProjectID             string
	CopilotToken          string
	CopilotTokenExpiresAt string
	LastRefreshAt         time.Time
	HasLastRefreshAt      bool
	ProviderSpecificData  map[string]any
	AgentKey              string
	AgentKeyID            string
	AgentKeyExpiresAt     string
	Extra                 map[string]any
}

// RefreshResult is one handler's answer: either a refreshed credential set or a
// structured error. A nil *RefreshResult means "could not refresh now, keep the
// old token" (the JS handlers return null for transient failure). A non-nil
// result with Error set is an explicit outcome (e.g. invalid_grant; see
// IsUnrecoverableRefreshError).
type RefreshResult struct {
	Creds CredentialOps
	// Error is an OAuth error code (matches the JS { error, code, status }).
	Error string
	Code  string
	// Status mirrors the JS error status (HTTP status or a synthetic 503).
	Status int
}

// IsError reports whether the result is a structured failure (vs a nil result).
func (r *RefreshResult) IsError() bool { return r != nil && r.Error != "" }

// IsUnrecoverableRefreshError matches the JS helper: these codes mean the
// grant is gone and re-auth is required.
func (r *RefreshResult) IsUnrecoverableRefreshError() bool {
	if !r.IsError() {
		return false
	}
	switch r.Error {
	case "unrecoverable_refresh_error", "refresh_token_reused", "invalid_request", "invalid_grant":
		return true
	}
	return false
}

// ToTokens projects the result onto the connection token set used by the
// gateway, preserving a nil-safe result.
func (r *RefreshResult) ToTokens() connection.Tokens {
	if r == nil || r.IsError() {
		return connection.Tokens{}
	}
	return r.Creds.ToTokens()
}

// ToTokens projects credential ops onto the connection token set.
func (o CredentialOps) ToTokens() connection.Tokens {
	t := connection.Tokens{AccessToken: o.AccessToken, RefreshToken: o.RefreshToken, APIKey: o.AgentKey}
	if o.HasExpiresAt && !o.ExpiresAt.IsZero() {
		e := o.ExpiresAt
		t.ExpiresAt = &e
	}
	return t
}

// FromConnection builds credential ops from a persisted OAuth connection, so
// handlers that need fields besides the refresh token (providerSpecificData,
// apiKey) receive them.
func FromConnection(c *connection.Connection) CredentialOps {
	o := CredentialOps{
		AccessToken:  c.AccessToken,
		RefreshToken: c.RefreshToken,
		APIKey:       c.APIKey,
	}
	if c.ExpiresAt != nil {
		o.ExpiresAt = *c.ExpiresAt
		o.HasExpiresAt = true
	}
	return o
}
