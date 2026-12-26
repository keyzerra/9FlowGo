package oauth

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// Kimchi browser-token login — port of 9router src/lib/oauth/providers/kimchi.js
// (and services/kimchi.js). There is no authorization code and no PKCE: the web
// app sends the token straight back on the callback query string, so the
// "code" this flow receives already is the access token.

// kimchiAuthorizeURL mirrors kimchi.buildAuthUrl: {webAppUrl}/cli-auth with the
// loopback callback and the state.
func kimchiAuthorizeURL(b builtinOAuth, redirectURI, state string) string {
	base := b.webAppUrl
	if base == "" {
		base = "https://app.kimchi.dev"
	}
	base = strings.TrimRight(base, "/")
	q := url.Values{"callback": {redirectURI}, "state": {state}}
	return base + "/cli-auth?" + q.Encode()
}

// kimchiExchange mirrors kimchi.exchangeToken + mapTokens: validate the token,
// then read the profile (best effort).
func (c *Client) kimchiExchange(ctx context.Context, b builtinOAuth, token string) (port.OAuthLogin, error) {
	accessToken := strings.TrimSpace(token)
	if accessToken == "" {
		return port.OAuthLogin{}, fmt.Errorf("Missing Kimchi token")
	}
	validation := b.validationUrl
	if validation == "" {
		validation = "https://api.cast.ai/v1/llm/openai/supported-providers"
	}
	status, err := c.kimchiValidate(ctx, validation, accessToken)
	if err != nil {
		return port.OAuthLogin{}, err
	}
	if status != http.StatusOK {
		return port.OAuthLogin{}, fmt.Errorf("Kimchi token validation failed: %d", status)
	}
	user := map[string]any{}
	if b.userInfoUrl != "" {
		user = c.apiGetFrom(ctx, b.userInfoUrl, accessToken)
	}
	userID := stringOf(user["id"])
	username := stringOf(user["username"])
	email := stringOf(user["email"])
	if email == "" && userID != "" {
		email = "kimchi-user-" + userID
	}
	name := stringOf(user["name"])
	if name == "" {
		name = username
	}
	return port.OAuthLogin{
		Tokens:      connection.Tokens{AccessToken: accessToken},
		Email:       email,
		DisplayName: name,
		PSD: map[string]any{
			"authMethod": "browser_token",
			"userId":     userID,
			"username":   username,
		},
	}, nil
}

// kimchiValidate GETs the validation endpoint and reports its status.
func (c *Client) kimchiValidate(ctx context.Context, endpoint, token string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}
