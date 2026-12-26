package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/upstream"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// Port of 9router src/lib/oauth/providers/zed.js — RSA keypair native-app
// sign-in (not OAuth): prepareConfig makes a keypair, buildAuthUrl returns
// zed.dev/native_app_signin, exchangeToken decrypts the callback token.

type zedPendingLogin struct {
	verifier string
	systemID string
	expires  time.Time
}

func (c *Client) zedAuthorizeURL(state string) (string, error) {
	b := builtinOAuthByID["zed"]
	auth, err := upstream.CreateZedNativeAuthData(b.webBaseUrl, b.defaultNativeAppPort, "")
	if err != nil {
		return "", err
	}
	c.zedMu.Lock()
	defer c.zedMu.Unlock()
	if c.zedPending == nil {
		c.zedPending = map[string]zedPendingLogin{}
	}
	now := time.Now()
	for k, v := range c.zedPending {
		if now.After(v.expires) {
			delete(c.zedPending, k)
		}
	}
	c.zedPending[state] = zedPendingLogin{verifier: auth.PrivateKeyVerifier, systemID: auth.SystemID, expires: now.Add(15 * time.Minute)}
	return auth.AuthURL, nil
}

// zedExchange: code is the pasted callback URL/query/JSON.
func (c *Client) zedExchange(ctx context.Context, code, state string) (port.OAuthLogin, error) {
	c.zedMu.Lock()
	pending, ok := c.zedPending[state]
	delete(c.zedPending, state)
	c.zedMu.Unlock()
	if !ok {
		return port.OAuthLogin{}, errors.New("Missing Zed private key verifier; restart the login flow")
	}
	userID, encrypted, err := upstream.ParseZedCallbackPayload(code)
	if err != nil {
		return port.OAuthLogin{}, err
	}
	token, err := upstream.DecryptZedAccessToken(encrypted, pending.verifier)
	if err != nil {
		return port.OAuthLogin{}, err
	}
	// postExchange: best-effort user info → organization, email, name.
	var user map[string]any
	b := builtinOAuthByID["zed"]
	base := b.cloudBaseUrl
	if base == "" {
		base = upstream.ZedCloudBaseURL
	}
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/client/users/me", nil); err == nil {
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Authorization", userID+" "+token)
		if pending.systemID != "" {
			req.Header.Set("x-zed-system-id", pending.systemID)
		}
		if resp, err := c.HTTP.Do(req); err == nil {
			if resp.StatusCode/100 == 2 {
				_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&user)
			}
			resp.Body.Close()
		}
	}
	org := upstream.ResolveZedOrganizationID("", user)
	email, _ := user["email"].(string)
	name, _ := user["name"].(string)
	if name == "" {
		name, _ = user["display_name"].(string)
	}
	return port.OAuthLogin{
		Tokens: connection.Tokens{AccessToken: token}, Email: email, DisplayName: name,
		PSD: map[string]any{"authMethod": "oauth", "userId": userID, "systemId": pending.systemID, "organizationId": org},
	}, nil
}
