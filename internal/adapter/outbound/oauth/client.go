// Package oauth is an OAuth 2.0 client (authorization code + PKCE, device code,
// refresh) with a provider-specific refresh runtime for built-in providers and
// a generic operator-configured path for custom endpoints.
package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/useragent"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// Client implements port.OAuthClient.
type Client struct {
	HTTP   *http.Client
	Now    func() time.Time
	Logger *slog.Logger

	dedup    *dedupCache
	credLock *credentialLock

	// chatgpt per-attempt state keyed by OAuth state (nonce + code challenge).
	chatgptMu       sync.Mutex
	chatgptNonce    map[string]string
	chatgptVerifier map[string]string

	// google-ai-plan per-state OIDC nonce (mirror pendingNonces).
	gapMu    sync.Mutex
	gapNonce map[string]string

	// zed per-state RSA private-key verifier + system id (prepareConfig).
	zedMu      sync.Mutex
	zedPending map[string]zedPendingLogin
}

var _ port.OAuthClient = (*Client)(nil)

// New returns a client with a bounded timeout (token endpoints are quick).
func New() *Client {
	return newClient(nil, nil, nil)
}

func newClient(httpClient *http.Client, now func() time.Time, log *slog.Logger) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second, Transport: useragent.Wrap(nil)}
	}
	if now == nil {
		now = time.Now
	}
	return &Client{HTTP: httpClient, Now: now, Logger: log,
		dedup: newDedupCache(), credLock: newCredentialLock(),
		chatgptNonce: map[string]string{}, chatgptVerifier: map[string]string{},
		gapNonce: map[string]string{},
	}
}

// runtime exposes the refresh handlers bound to this client's state.
func (c *Client) runtime() refreshHTTP {
	return refreshHTTP{http: c.HTTP, now: c.Now, log: c.Logger, dedup: c.dedup}
}

func cfgOf(p catalog.Provider) (*catalog.OAuthConfig, error) {
	if p.OAuth == nil || p.OAuth.ClientID == "" || p.OAuth.TokenURL == "" {
		return nil, fmt.Errorf("provider %s has no OAuth configuration", p.ID)
	}
	return p.OAuth, nil
}

func (c *Client) AuthorizeURL(p catalog.Provider, redirectURI, state, codeChallenge string) (string, error) {
	// Built-in providers use their exact source buildAuthUrl dispatcher; only
	// operator-configured providers (no embedded flow) use the generic builder.
	if _, ok := flowCfg(p); ok {
		return c.builtinAuthorizeURL(p, redirectURI, state, codeChallenge)
	}
	o, err := cfgOf(p)
	if err != nil {
		return "", err
	}
	if !o.SupportsCode() {
		return "", fmt.Errorf("provider %s has no authorizeUrl", p.ID)
	}
	u, err := url.Parse(o.AuthorizeURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	for k, v := range o.ExtraAuthParams {
		q.Set(k, v)
	}
	q.Set("response_type", "code")
	q.Set("client_id", o.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	if len(o.Scopes) > 0 {
		q.Set("scope", strings.Join(o.Scopes, " "))
	}
	if codeChallenge != "" {
		q.Set("code_challenge", codeChallenge)
		q.Set("code_challenge_method", "S256")
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (c *Client) ExchangeCode(ctx context.Context, p catalog.Provider, code, redirectURI, verifier, state string) (port.OAuthLogin, error) {
	if _, ok := flowCfg(p); ok {
		return c.builtinExchangeFlow(ctx, p, code, redirectURI, verifier, state)
	}
	o, err := cfgOf(p)
	if err != nil {
		return port.OAuthLogin{}, err
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirectURI}}
	if verifier != "" {
		form.Set("code_verifier", verifier)
	}
	t, err := c.token(ctx, o, form)
	l := port.OAuthLogin{Tokens: t}
	if err == nil && p.ID == "gitlab" {
		c.gitlabUser(ctx, o, &l)
	}
	return l, err
}

// gitlabUser adds who signed in, and to which GitLab. The login stands without
// the names.
func (c *Client) gitlabUser(ctx context.Context, o *catalog.OAuthConfig, l *port.OAuthLogin) {
	base := strings.TrimSuffix(o.TokenURL, "/oauth/token")
	l.PSD = map[string]any{"baseUrl": base, "clientId": o.ClientID, "authKind": "oauth"}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v4/user", nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+l.AccessToken)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	var u struct {
		Username    string `json:"username"`
		Name        string `json:"name"`
		Email       string `json:"email"`
		PublicEmail string `json:"public_email"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&u) != nil {
		return
	}
	l.Email = firstNonEmpty(u.Email, u.PublicEmail)
	l.DisplayName = firstNonEmpty(u.Name, u.Username)
	l.PSD["username"], l.PSD["name"], l.PSD["email"] = u.Username, u.Name, l.Email
}

func (c *Client) Refresh(ctx context.Context, p catalog.Provider, refreshToken string) (connection.Tokens, error) {
	if refreshToken == "" {
		return connection.Tokens{}, errors.New("no refresh token")
	}
	// Built-in OAuth providers have a provider-specific refresh transport; the
	// runtime dispatcher chooses it. Custom/operator providers keep the generic
	// form-encoded exchange against their configured token URL.
	if o, ok := builtinOAuthByID[p.ID]; ok && o.refreshURL() != "" {
		creds := CredentialOps{RefreshToken: refreshToken}
		res := c.runtime().refreshByProvider(ctx, p.ID, creds)
		if res == nil {
			return connection.Tokens{}, errors.New("token refresh returned no result")
		}
		if res.IsError() {
			return connection.Tokens{}, fmt.Errorf("token refresh failed: %s %s", res.Error, res.Code)
		}
		return mergeRefreshedCredentials(p.ID, creds, res.Creds, c.Now()).ToTokens(), nil
	}
	return c.genericRefresh(ctx, p, refreshToken)
}

func (c *Client) genericRefresh(ctx context.Context, p catalog.Provider, refreshToken string) (connection.Tokens, error) {
	o, err := cfgOf(p)
	if err != nil {
		return connection.Tokens{}, err
	}
	return c.token(ctx, o, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}})
}

func (c *Client) StartDevice(ctx context.Context, p catalog.Provider) (port.DeviceAuthorization, error) {
	if _, ok := flowCfg(p); ok {
		return c.builtinStartDevice(ctx, p)
	}
	o, err := cfgOf(p)
	if err != nil {
		return port.DeviceAuthorization{}, err
	}
	if !o.SupportsDevice() {
		return port.DeviceAuthorization{}, fmt.Errorf("provider %s has no deviceCodeUrl", p.ID)
	}
	form := url.Values{"client_id": {o.ClientID}}
	if len(o.Scopes) > 0 {
		form.Set("scope", strings.Join(o.Scopes, " "))
	}
	var v struct {
		DeviceCode              string `json:"device_code"`
		UserCode                string `json:"user_code"`
		VerificationURI         string `json:"verification_uri"`
		VerificationURL         string `json:"verification_url"` // Google spelling
		VerificationURIComplete string `json:"verification_uri_complete"`
		ExpiresIn               int64  `json:"expires_in"`
		Interval                int64  `json:"interval"`
	}
	if _, err := c.post(ctx, o.DeviceCodeURL, form, &v); err != nil {
		return port.DeviceAuthorization{}, err
	}
	if v.DeviceCode == "" || v.UserCode == "" {
		return port.DeviceAuthorization{}, errors.New("device authorization response lacks device_code/user_code")
	}
	d := port.DeviceAuthorization{
		DeviceCode: v.DeviceCode, UserCode: v.UserCode,
		VerificationURI: firstNonEmpty(v.VerificationURI, v.VerificationURL), VerificationURIComplete: v.VerificationURIComplete,
		ExpiresIn: time.Duration(v.ExpiresIn) * time.Second, Interval: time.Duration(v.Interval) * time.Second,
	}
	if d.Interval <= 0 {
		d.Interval = 5 * time.Second
	}
	if d.ExpiresIn <= 0 {
		d.ExpiresIn = 15 * time.Minute
	}
	return d, nil
}

func (c *Client) PollDevice(ctx context.Context, p catalog.Provider, deviceCode string, extra map[string]any) (port.OAuthLogin, error) {
	if _, ok := flowCfg(p); ok {
		return c.builtinPollFlow(ctx, p, deviceCode, extra)
	}
	o, err := cfgOf(p)
	if err != nil {
		return port.OAuthLogin{}, err
	}
	t, err := c.token(ctx, o, url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {deviceCode}})
	return port.OAuthLogin{Tokens: t}, err
}

type tokenResponse struct {
	AccessToken  string      `json:"access_token"`
	RefreshToken string      `json:"refresh_token"`
	ExpiresIn    json.Number `json:"expires_in"`
	Error        string      `json:"error"`
	Description  string      `json:"error_description"`
	Scope        string      `json:"scope"`
	IDToken      string      `json:"id_token"`
}

func (c *Client) token(ctx context.Context, o *catalog.OAuthConfig, form url.Values) (connection.Tokens, error) {
	form.Set("client_id", o.ClientID)
	if o.ClientSecret != "" {
		form.Set("client_secret", o.ClientSecret)
	}
	var tr tokenResponse
	status, err := c.post(ctx, o.TokenURL, form, &tr)
	if err != nil && tr.Error == "" {
		return connection.Tokens{}, err
	}
	switch tr.Error {
	case "":
	case "authorization_pending":
		return connection.Tokens{}, port.ErrAuthorizationPending
	case "slow_down":
		return connection.Tokens{}, port.ErrSlowDown
	default:
		// Never echo tokens; error/description are safe to show.
		return connection.Tokens{}, fmt.Errorf("token endpoint (%d): %s %s", status, tr.Error, tr.Description)
	}
	if tr.AccessToken == "" {
		return connection.Tokens{}, fmt.Errorf("token endpoint (%d) returned no access_token", status)
	}
	t := connection.Tokens{AccessToken: tr.AccessToken, RefreshToken: tr.RefreshToken}
	if secs, err := tr.ExpiresIn.Int64(); err == nil && secs > 0 {
		exp := c.Now().Add(time.Duration(secs) * time.Second)
		t.ExpiresAt = &exp
	}
	return t, nil
}

// post sends a form and decodes JSON (or form-encoded) into out.
func (c *Client) post(ctx context.Context, endpoint string, form url.Values, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if jerr := json.Unmarshal(b, out); jerr != nil {
		// Some servers answer application/x-www-form-urlencoded.
		vals, perr := url.ParseQuery(string(b))
		if perr != nil || len(vals) == 0 {
			return resp.StatusCode, fmt.Errorf("unexpected response from %s (%d)", endpoint, resp.StatusCode)
		}
		m := map[string]any{}
		for k := range vals {
			m[k] = vals.Get(k)
		}
		nb, _ := json.Marshal(m)
		if err := json.Unmarshal(nb, out); err != nil {
			return resp.StatusCode, err
		}
	}
	if resp.StatusCode >= 400 {
		return resp.StatusCode, fmt.Errorf("%s returned %d", endpoint, resp.StatusCode)
	}
	return resp.StatusCode, nil
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
