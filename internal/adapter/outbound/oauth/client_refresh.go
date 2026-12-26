package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// OptionsKey psd is defined in the domain (connection.OAuthPSDOptionsKey).

// AttachPSD stores provider-specific data on the connection under the reserved
// Options key (a JSON blob, since Connection.Options is map[string]string).
func AttachPSD(c *connection.Connection, psd map[string]any) {
	connection.SetPSD(c, psd)
}

// LoadOps builds the refresh runtime's credential ops from a connection,
// reading the stored provider-specific data blob.
func LoadOps(c *connection.Connection) CredentialOps {
	o := CredentialOps{
		AccessToken:  c.AccessToken,
		RefreshToken: c.RefreshToken,
		APIKey:       c.APIKey,
	}
	if c.ExpiresAt != nil {
		o.ExpiresAt = *c.ExpiresAt
		o.HasExpiresAt = true
	}
	if c.Options != nil {
		if blob, ok := c.Options[connection.OAuthPSDOptionsKey]; ok && blob != "" {
			var psd map[string]any
			if json.Unmarshal([]byte(blob), &psd) == nil {
				o.ProviderSpecificData = psd
			}
		}
	}
	return o
}

// StoreOps writes the credential ops back onto the connection (tokens, expiry
// and the provider-specific data blob).
func StoreOps(c *connection.Connection, o CredentialOps) {
	c.AccessToken = o.AccessToken
	if o.RefreshToken != "" {
		c.RefreshToken = o.RefreshToken
	}
	if o.HasExpiresAt {
		e := o.ExpiresAt
		c.ExpiresAt = &e
	}
	if o.ProviderSpecificData != nil {
		AttachPSD(c, o.ProviderSpecificData)
	}
}

// RefreshProviderCredentials mirrors refreshProviderCredentials in
// oauthCredentialManager.js: refresh under the per-connection lock, then merge.
// Returns the merged ops. It does NOT persist.
func (c *Client) RefreshProviderCredentials(ctx context.Context, provider, connID string, current CredentialOps) CredentialOps {
	key := credentialLockKey(provider, connID, current.RefreshToken)
	refreshed := c.credLock.Do(key, func() *RefreshResult {
		return c.runtime().refreshByProvider(ctx, provider, current)
	})
	if refreshed == nil || refreshed.IsError() {
		return current
	}
	return mergeRefreshedCredentials(provider, current, refreshed.Creds, c.Now())
}

// GetAccessToken mirrors getAccessToken in tokenRefresh.js: run the provider
// handler, returning the refreshed ops (nil when no refresh token).
func (c *Client) GetAccessToken(ctx context.Context, provider string, current CredentialOps) *RefreshResult {
	if current.RefreshToken == "" {
		return nil
	}
	return c.runtime().refreshByProvider(ctx, provider, current)
}

var _ port.OAuthClient = (*Client)(nil)

// RefreshConnection refreshes a connection's OAuth tokens using the full
// connection (providerSpecificData, apiKey) and writes the result back onto
// it. Returns connection.Tokens for the caller to persist. Unrecoverable
// errors surface as an error so the grant may be retired.
func (c *Client) RefreshConnection(ctx context.Context, p catalog.Provider, conn *connection.Connection) (connection.Tokens, error) {
	if conn == nil || conn.RefreshToken == "" {
		return connection.Tokens{}, errors.New("no refresh token")
	}
	// Custom / operator-configured providers have no built-in refresh runtime;
	// fall back to the generic form exchange so refresh still happens.
	if _, ok := builtinOAuthByID[p.ID]; !ok {
		t, err := c.genericRefresh(ctx, p, conn.RefreshToken)
		if err != nil {
			return connection.Tokens{}, err
		}
		if t.AccessToken != "" {
			conn.ApplyTokens(t, c.Now())
		}
		return t, nil
	}
	cur := LoadOps(conn)
	key := credentialLockKey(p.ID, conn.ID, cur.RefreshToken)
	refreshed := c.credLock.Do(key, func() *RefreshResult {
		return c.runtime().refreshByProvider(ctx, p.ID, cur)
	})
	if refreshed == nil {
		// Transient: keep the old token, no rotation.
		return connection.Tokens{AccessToken: conn.AccessToken, RefreshToken: conn.RefreshToken, ExpiresAt: conn.ExpiresAt}, nil
	}
	if refreshed.IsUnrecoverableRefreshError() {
		return connection.Tokens{}, fmt.Errorf("token refresh failed: %s", refreshed.Error)
	}
	merged := mergeRefreshedCredentials(p.ID, cur, refreshed.Creds, c.Now())
	StoreOps(conn, merged)
	return merged.ToTokens(), nil
}
