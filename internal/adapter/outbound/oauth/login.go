package oauth

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// This file wires the built-in OAuth login flows (port of 9router's
// src/lib/oauth/providers/*.js) onto Client. Provider-specific detail
// (buildAuthUrl / exchangeToken / device_code / poll / mapTokens) follows the
// JS: a provider has its own transport when it diverges from the generic
// authorization-code-PKCE or device-code form exchange.

// chatgpt: OpenAI issues this host's ChatGPT client id (oaiapp_…) only on the
// callback. A failed code exchange must not lose it: the next sign-in reuses
// the registration (src/lib/oauth/utils/server.js rememberChatGptClientId).
var (
	chatgptClientIDMu     sync.RWMutex
	chatgptIssuedClientID string
	chatgptClientIDRe     = regexp.MustCompile(`^oaiapp_[A-Za-z0-9_-]+$`)
)

func rememberChatGptClientId(clientID string) string {
	if chatgptClientIDRe.MatchString(clientID) {
		chatgptClientIDMu.Lock()
		chatgptIssuedClientID = clientID
		chatgptClientIDMu.Unlock()
	}
	return getChatGptClientId()
}

func getChatGptClientId() string {
	chatgptClientIDMu.RLock()
	defer chatgptClientIDMu.RUnlock()
	return chatgptIssuedClientID
}

// newNonceBase64url mirrors randomBytes(32).toString("base64url").
func newNonceBase64url() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// chatgpt per-attempt state (nonce + code challenge), keyed by OAuth state.
func (c *Client) setChatGptNonce(state, nonce string) {
	c.chatgptMu.Lock()
	defer c.chatgptMu.Unlock()
	if c.chatgptNonce == nil {
		c.chatgptNonce = map[string]string{}
	}
	c.chatgptNonce[state] = nonce
}

func (c *Client) chatgptNonceByState(state string) string {
	c.chatgptMu.Lock()
	defer c.chatgptMu.Unlock()
	return c.chatgptNonce[state]
}

func (c *Client) setChatGptVerifier(state, challenge string) {
	c.chatgptMu.Lock()
	defer c.chatgptMu.Unlock()
	if c.chatgptVerifier == nil {
		c.chatgptVerifier = map[string]string{}
	}
	c.chatgptVerifier[state] = challenge
}

func (c *Client) chatgptTakeState(state string) (nonce, challenge string) {
	c.chatgptMu.Lock()
	defer c.chatgptMu.Unlock()
	nonce = c.chatgptNonce[state]
	challenge = c.chatgptVerifier[state]
	delete(c.chatgptNonce, state)
	delete(c.chatgptVerifier, state)
	return
}

//
// ponytail: the exotic providers (chatgpt dynamic client + nonce, antigravity
// pendingLogin session map, trae loginTraceID, windsurf implicit firebase,
// zed RSA native-app, cursor sqlite import, glm poll→api-key chain, qoder
// service, xiaomi ECDH) are not yet dispatched here; the generic handlers below
// cover claude/codex/iflow/github/gemini/xai/grok-cli/kimi/minimax/nous/
// opencode/muse. Wire the rest when their handler is ported.

// flowCfg resolves a provider's OAuth flow configuration, preferring an
// operator-supplied catalog.OAuthConfig (oauth-providers.json) and falling back
// to the embedded built-in config (item 1) so built-in providers can log in
// without operator configuration.
func flowCfg(p catalog.Provider) (builtinOAuth, bool) {
	b, ok := builtinOAuthByID[p.ID]
	return b, ok && b.flowType != ""
}

// builtinAuthorizeURL builds the authorization URL from the built-in config,
// dispatching on provider to match each source buildAuthUrl exactly. Providers
// without an exact handler use the generic pkce/auth-code param set.
func (c *Client) builtinAuthorizeURL(p catalog.Provider, redirectURI, state, codeChallenge string) (string, error) {
	b, ok := flowCfg(p)
	if p.ID == "agentastic" {
		// The sign-in is a page: the callback rides in agent_callback.
		return agentasticAuthorizeURL(b.authorizeUrl, redirectURI, state, codeChallenge), nil
	}
	if p.ID == "windsurf" {
		if !ok {
			return "", fmt.Errorf("provider windsurf has no built-in config")
		}
		return builtinWindsurfAuthorizeURL(b, redirectURI, state), nil
	}
	if p.ID == "kimchi" {
		if !ok {
			return "", fmt.Errorf("provider kimchi has no built-in config")
		}
		return kimchiAuthorizeURL(b, redirectURI, state), nil
	}
	if !ok || (b.authorizeUrl == "" && p.ID != "trae") { // Trae names its sign-in host per login
		return "", fmt.Errorf("provider %s has no built-in authorizeUrl", p.ID)
	}
	q := url.Values{}
	switch p.ID {
	case "claude":
		// code:"true", client_id, response_type, redirect_uri, scope,
		// code_challenge, code_challenge_method, state (URLSearchParams → alpha).
		q.Set("code", "true")
		q.Set("client_id", b.clientId)
		q.Set("response_type", "code")
		q.Set("redirect_uri", redirectURI)
		q.Set("scope", strings.Join(b.scopes, " "))
		q.Set("code_challenge", codeChallenge)
		q.Set("code_challenge_method", "S256")
		q.Set("state", state)
	case "gemini-cli", "gemini":
		// client_id, response_type, redirect_uri, scope, state, access_type,
		// prompt (no PKCE; Google auth-code).
		q.Set("client_id", b.clientId)
		q.Set("response_type", "code")
		q.Set("redirect_uri", redirectURI)
		q.Set("scope", strings.Join(b.scopes, " "))
		q.Set("state", state)
		q.Set("access_type", "offline")
		q.Set("prompt", "consent")
	case "google-ai-plan":
		// nonce stored per state; OIDC id_token verified at exchange.
		nb := make([]byte, 32)
		_, _ = rand.Read(nb)
		nonce := base64.RawURLEncoding.EncodeToString(nb)
		c.gapSet(state, nonce)
		q.Set("client_id", b.clientId)
		q.Set("response_type", "code")
		q.Set("redirect_uri", redirectURI)
		q.Set("scope", strings.Join(b.scopes, " "))
		q.Set("state", state)
		q.Set("access_type", "offline")
		q.Set("code_challenge", codeChallenge)
		q.Set("code_challenge_method", "S256")
		q.Set("nonce", nonce)
	case "trae":
		u, err := c.traeAuthorizeURL(context.Background(), b, redirectURI, state)
		return u, err
	case "zed":
		return c.zedAuthorizeURL(state)
	case "iflow":
		// loginMethod, type, redirect, state, client_id (extraParams static).
		q.Set("loginMethod", "phone")
		q.Set("type", "phone")
		q.Set("redirect", redirectURI)
		q.Set("state", state)
		q.Set("client_id", b.clientId)
	case "cline", "clinepass":
		// client_type, callback_url, redirect_uri (no client_id/return URL).
		q.Set("client_type", "extension")
		q.Set("callback_url", redirectURI)
		q.Set("redirect_uri", redirectURI)
	case "chatgpt":
		// SIWC dynamic client: issued client id (oaiapp_) if retained, else the
		// placeholder + agent_name_hint for a fresh registration. Nonce stored per
		// state; the exchange spans authorize → callback → exchange.
		issued := getChatGptClientId()
		c.setChatGptNonce(state, newNonceBase64url())
		c.setChatGptVerifier(state, codeChallenge)
		clientID := issued
		if clientID == "" {
			clientID = b.clientId
			q.Set("agent_name_hint", "ChatGPT")
		}
		q.Set("client_id", clientID)
		q.Set("response_type", "code")
		q.Set("redirect_uri", redirectURI)
		q.Set("scope", b.scope)
		q.Set("resource", b.resource)
		q.Set("state", state)
		q.Set("nonce", c.chatgptNonceByState(state))
		q.Set("code_challenge_method", "S256")
		q.Set("code_challenge", codeChallenge)
	default:
		// Generic pkce/auth-code param set (codex/xai/shared handler).
		q.Set("client_id", b.clientId)
		q.Set("response_type", "code")
		q.Set("redirect_uri", redirectURI)
		q.Set("state", state)
		if len(b.scopes) > 0 {
			q.Set("scope", strings.Join(b.scopes, " "))
		}
		if codeChallenge != "" {
			q.Set("code_challenge", codeChallenge)
			m := b.codeChallengeMethod
			if m == "" {
				m = "S256"
			}
			q.Set("code_challenge_method", m)
		}
		for k, v := range b.extraAuthParams {
			q.Set(k, v)
		}
	}
	return b.authorizeUrl + "?" + q.Encode(), nil
}

// builtinExchangeFlow exchanges an authorization code against a built-in
// provider and maps the token response to an OAuthLogin. Dispatches the exact
// transport (claude JSON+state, iflow Basic, otherwise generic form) and then
// applies the provider's mapTokens.
func (c *Client) builtinExchangeFlow(ctx context.Context, p catalog.Provider, code, redirectURI, verifier, state string) (port.OAuthLogin, error) {
	b, ok := flowCfg(p)
	if !ok {
		return port.OAuthLogin{}, fmt.Errorf("provider %s has no built-in tokenUrl", p.ID)
	}
	if p.ID == "windsurf" {
		l, err := c.windsurfExchange(ctx, b, code, redirectURI)
		return l, err
	}
	if p.ID == "kimchi" {
		// The callback carries the token itself, so there is nothing to exchange.
		return c.kimchiExchange(ctx, b, code)
	}
	if b.tokenUrl == "" && p.ID != "zed" { // Zed's callback carries the token
		return port.OAuthLogin{}, fmt.Errorf("provider %s has no built-in tokenUrl", p.ID)
	}
	var t connection.Tokens
	var scope, idToken string
	var err error
	var richResult *port.OAuthLogin
	switch p.ID {
	case "claude":
		var l port.OAuthLogin
		l, err = c.builtinExchangeCodeJSON(ctx, b, code, redirectURI, verifier, state)
		t, scope = l.Tokens, l.Scope
	case "iflow":
		var l port.OAuthLogin
		l, err = c.builtinExchangeCodeBasic(ctx, b, code, redirectURI, verifier)
		t, scope = l.Tokens, l.Scope
	case "antigravity":
		var l port.OAuthLogin
		l, err = c.antigravityExchange(ctx, b, code, redirectURI, verifier)
		if err == nil {
			richResult = &l
		}
	case "google-ai-plan":
		var l port.OAuthLogin
		l, err = c.googleAIPlanExchange(ctx, b, code, redirectURI, verifier, state)
		if err == nil {
			richResult = &l
		}
	case "cline", "clinepass":
		var l port.OAuthLogin
		l, err = c.clineExchangeCode(ctx, b, code, redirectURI)
		t, scope = l.Tokens, l.Scope
	case "chatgpt":
		var l port.OAuthLogin
		l, err = c.chatgptExchange(ctx, b, code, redirectURI, verifier, state)
		if err == nil {
			richResult = &l
		}
	case "trae":
		var l port.OAuthLogin
		l, err = c.traeExchange(ctx, b, code)
		if err == nil {
			richResult = &l
		}
	case "zed":
		var l port.OAuthLogin
		l, err = c.zedExchange(ctx, code, state)
		if err == nil {
			richResult = &l
		}
	case "agentastic":
		var l port.OAuthLogin
		l, err = c.agentasticExchange(ctx, b, code, redirectURI, verifier)
		if err == nil {
			richResult = &l
		}
	default:
		form := url.Values{
			"grant_type":   {"authorization_code"},
			"client_id":    {b.clientId},
			"code":         {code},
			"redirect_uri": {redirectURI},
		}
		if b.clientSecret != "" {
			form.Set("client_secret", b.clientSecret)
		}
		if verifier != "" {
			form.Set("code_verifier", verifier)
		}
		var tr tokenResponse
		var status int
		status, err = c.post(ctx, b.tokenUrl, form, &tr)
		if err != nil && tr.Error == "" {
			return port.OAuthLogin{}, err
		}
		t, err = tr.toTokens(c, status)
		scope, idToken = tr.Scope, tr.IDToken
	}
	if err != nil {
		return port.OAuthLogin{}, err
	}
	if richResult != nil {
		return *richResult, nil
	}
	l := port.OAuthLogin{Tokens: t, Scope: scope}
	if p.ID == "iflow" {
		l, err = c.mapIflowLogin(ctx, b, l)
	}
	if p.ID == "gemini-cli" {
		l, err = c.mapGeminiLogin(ctx, b, l)
	}
	mapCodeTokens(p.ID, &l, idToken)
	return l, err
}

// catalogOAuthFromBuiltin lifts a built-in config onto a catalog.OAuthConfig.
func catalogOAuthFromBuiltin(b builtinOAuth) *catalog.OAuthConfig {
	return &catalog.OAuthConfig{
		ClientID:     b.clientId,
		ClientSecret: b.clientSecret,
		AuthorizeURL: b.authorizeUrl,
		TokenURL:     b.tokenUrl,
		Scopes:       b.scopes,
	}
}

func (c *Client) builtinExchangeCodeJSON(ctx context.Context, b builtinOAuth, code, redirectURI, verifier, state string) (port.OAuthLogin, error) {
	authCode := code
	codeState := ""
	if i := strings.Index(code, "#"); i >= 0 {
		authCode = code[:i]
		codeState = code[i+1:]
	}
	if codeState == "" {
		codeState = state
	}
	body := map[string]any{
		"code":          authCode,
		"state":         codeState,
		"grant_type":    "authorization_code",
		"client_id":     b.clientId,
		"redirect_uri":  redirectURI,
		"code_verifier": verifier,
	}
	var tr tokenResponse
	status, err := c.postJSON(ctx, b.tokenUrl, body, &tr)
	if err != nil && tr.Error == "" {
		return port.OAuthLogin{}, err
	}
	t, err := tr.toTokens(c, status)
	return port.OAuthLogin{Tokens: t, Scope: tr.Scope}, err
}

// builtinExchangeCodeBasic exchanges a code with a Basic auth header (iflow).
func (c *Client) builtinExchangeCodeBasic(ctx context.Context, b builtinOAuth, code, redirectURI, verifier string) (port.OAuthLogin, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {b.clientId},
		"client_secret": {b.clientSecret},
	}
	if verifier != "" {
		form.Set("code_verifier", verifier)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.tokenUrl, strings.NewReader(form.Encode()))
	if err != nil {
		return port.OAuthLogin{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	basic := base64.StdEncoding.EncodeToString([]byte(b.clientId + ":" + b.clientSecret))
	req.Header.Set("Authorization", "Basic "+basic)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return port.OAuthLogin{}, err
	}
	defer resp.Body.Close()
	rb, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return port.OAuthLogin{}, err
	}
	var tr tokenResponse
	if jerr := json.Unmarshal(rb, &tr); jerr != nil {
		return port.OAuthLogin{}, fmt.Errorf("unexpected response (%d)", resp.StatusCode)
	}
	t, err := tr.toTokens(c, resp.StatusCode)
	return port.OAuthLogin{Tokens: t, Scope: tr.Scope}, err
}

// postJSON posts a JSON body and decodes JSON into out. It does not treat HTTP
// error statuses as transport failures (callers inspect the parsed body).
func (c *Client) postJSON(ctx context.Context, endpoint string, body any, out any) (int, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	rb, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if jerr := json.Unmarshal(rb, out); jerr != nil {
		return resp.StatusCode, fmt.Errorf("unexpected response from %s (%d)", endpoint, resp.StatusCode)
	}
	return resp.StatusCode, nil
}

// tokenToConnection converts a raw token exchange response into Tokens,
// mirroring the shared mapping in Client.token.
func (tr tokenResponse) toTokens(c *Client, status int) (connection.Tokens, error) {
	switch tr.Error {
	case "":
	case "authorization_pending":
		return connection.Tokens{}, port.ErrAuthorizationPending
	case "slow_down":
		return connection.Tokens{}, port.ErrSlowDown
	default:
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

// builtinStartDevice starts the device-code flow against a built-in provider.
// opencode-go/zen send a JSON body (supports_org_scope); the rest use the
// generic form body (client_id [+ scope]) matching github/grok-cli/kimi/nous.
func (c *Client) builtinStartDevice(ctx context.Context, p catalog.Provider) (port.DeviceAuthorization, error) {
	b, ok := flowCfg(p)
	if !ok || b.deviceCodeUrl == "" {
		if ok {
			if p.ID == "glm" {
				return c.glmStartDevice(ctx, b)
			}
			if p.ID == "kilocode" {
				return c.kilocodeStartDevice(ctx, b)
			}
			if p.ID == "freepi" {
				return c.freepiStartDevice(ctx, b)
			}
			if p.ID == "minimax-code" || p.ID == "minimax-code-global" {
				return c.minimaxStartDevice(ctx, b)
			}
			if p.ID == "codebuddy-cn" || p.ID == "codebuddy-intl" {
				return c.codebuddyStartDevice(ctx, b)
			}
			if p.ID == "opendesign" {
				return c.opendesignStartDevice(ctx, b)
			}
			if p.ID == "qoder" || p.ID == "qoder-cn" {
				return c.qoderStartDevice(ctx, b)
			}
			if p.ID == "kiro" {
				return c.kiroStartDevice(ctx, b, p.OAuth)
			}
		}
		return port.DeviceAuthorization{}, fmt.Errorf("provider %s has no built-in deviceCodeUrl", p.ID)
	}
	if p.ID == "opencode-go" || p.ID == "opencode-zen" {
		return c.opencodeStartDevice(ctx, b)
	}
	if p.ID == "kimi" || p.ID == "kimi-coding" {
		return c.kimiStartDevice(ctx, b)
	}
	if p.ID == "grok-cli" {
		return c.grokStartDevice(ctx, b)
	}
	if p.ID == "muse" {
		return c.museStartDevice(ctx, b)
	}
	form := url.Values{"client_id": {b.clientId}}
	if len(b.scopes) > 0 {
		form.Set("scope", strings.Join(b.scopes, " "))
	}
	var v struct {
		DeviceCode              string `json:"device_code"`
		UserCode                string `json:"user_code"`
		VerificationURI         string `json:"verification_uri"`
		VerificationURL         string `json:"verification_url"`
		VerificationURIComplete string `json:"verification_uri_complete"`
		ExpiresIn               int64  `json:"expires_in"`
		Interval                int64  `json:"interval"`
	}
	if _, err := c.post(ctx, b.deviceCodeUrl, form, &v); err != nil {
		return port.DeviceAuthorization{}, err
	}
	if v.DeviceCode == "" || v.UserCode == "" {
		return port.DeviceAuthorization{}, errors.New("device authorization response lacks device_code/user_code")
	}
	d := port.DeviceAuthorization{
		DeviceCode:              v.DeviceCode,
		UserCode:                v.UserCode,
		VerificationURI:         firstNonEmpty(v.VerificationURI, v.VerificationURL),
		VerificationURIComplete: v.VerificationURIComplete,
		ExpiresIn:               time.Duration(v.ExpiresIn) * time.Second,
		Interval:                time.Duration(v.Interval) * time.Second,
	}
	if d.Interval <= 0 {
		d.Interval = 5 * time.Second
	}
	if d.ExpiresIn <= 0 {
		d.ExpiresIn = 15 * time.Minute
	}
	return d, nil
}

// builtinPollFlow polls a built-in device-code provider via the generic form
// token exchange and maps the token response to an OAuthLogin. extra carries
// provider-held state from StartDevice (kimi deviceId) or the id_token.
func (c *Client) builtinPollFlow(ctx context.Context, p catalog.Provider, deviceCode string, extra map[string]any) (port.OAuthLogin, error) {
	b, ok := flowCfg(p)
	if !ok {
		return port.OAuthLogin{}, fmt.Errorf("provider %s has no built-in device tokenUrl", p.ID)
	}
	if p.ID == "glm" {
		return c.glmPollFlow(ctx, b, deviceCode, extra)
	}
	if p.ID == "kilocode" {
		return c.kilocodePollFlow(ctx, b, deviceCode)
	}
	if p.ID == "freepi" {
		return c.freepiPollFlow(ctx, b, deviceCode, extra)
	}
	if p.ID == "codebuddy-cn" || p.ID == "codebuddy-intl" {
		return c.codebuddyPollFlow(ctx, b, deviceCode)
	}
	if p.ID == "opendesign" {
		return c.opendesignPollFlow(ctx, b, deviceCode, extra)
	}
	if p.ID == "qoder" || p.ID == "qoder-cn" {
		return c.qoderPollFlow(ctx, b, deviceCode, extra)
	}
	if p.ID == "kiro" {
		return c.kiroPollFlow(ctx, b, deviceCode, extra)
	}
	if b.tokenUrl == "" {
		return port.OAuthLogin{}, fmt.Errorf("provider %s has no built-in device tokenUrl", p.ID)
	}
	if p.ID == "opencode-go" || p.ID == "opencode-zen" {
		return c.opencodePoll(ctx, b, deviceCode)
	}
	if p.ID == "kimi" || p.ID == "kimi-coding" {
		return c.kimiPollFlow(ctx, b, deviceCode, extra)
	}
	if p.ID == "minimax-code" || p.ID == "minimax-code-global" {
		return c.minimaxPollFlow(ctx, b, deviceCode, extra)
	}
	if p.ID == "grok-cli" {
		return c.grokPollFlow(ctx, b, deviceCode, extra)
	}
	form := url.Values{
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
		"device_code": {deviceCode},
		"client_id":   {b.clientId},
	}
	var tr tokenResponse
	var status int
	var err error
	if p.ID == "muse" {
		status, err = c.formPost(ctx, b.tokenUrl, form, map[string]string{"x-api-version": "1.0.0"}, &tr)
	} else {
		status, err = c.post(ctx, b.tokenUrl, form, &tr)
	}
	if err != nil && tr.Error == "" {
		return port.OAuthLogin{}, err
	}
	t, err := tr.toTokens(c, status)
	l := port.OAuthLogin{Tokens: t, Scope: tr.Scope, PSD: map[string]any{"authMethod": "device_code"}}
	if tr.Error == "authorization_pending" || tr.Error == "slow_down" {
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	}
	if p.ID == "nous" {
		l, err = c.mapNousLogin(ctx, b, l)
	} else if p.ID == "muse" {
		return c.mapMuseLogin(ctx, b, l, tr)
	}
	if id, _ := extra["kimiDeviceId"].(string); id != "" {
		l.PSD["deviceId"] = id
	}
	if p.ID == "github" {
		l, err = c.mapGithubLogin(ctx, b, l)
		if err != nil {
			return port.OAuthLogin{}, err
		}
	}
	mapDeviceTokens(p.ID, &l)
	return l, err
}

// opencodeStartDevice issues the JSON-body device code request for the OpenCode
// console, resolving relative verification URIs against the server base.
func (c *Client) opencodeStartDevice(ctx context.Context, b builtinOAuth) (port.DeviceAuthorization, error) {
	body := map[string]any{"client_id": b.clientId, "supports_org_scope": true}
	var v struct {
		DeviceCode              string  `json:"device_code"`
		UserCode                string  `json:"user_code"`
		VerificationURI         *string `json:"verification_uri"`
		VerificationURIComplete *string `json:"verification_uri_complete"`
		ExpiresIn               int64   `json:"expires_in"`
		Interval                int64   `json:"interval"`
	}
	status, err := c.postJSONKeep(ctx, b.deviceCodeUrl, body, &v, nil, b.userAgent)
	if err != nil {
		return port.DeviceAuthorization{}, err
	}
	if v.DeviceCode == "" {
		if status != 0 {
			return port.DeviceAuthorization{}, fmt.Errorf("opencode device sign-in response is missing device_code")
		}
		return port.DeviceAuthorization{}, fmt.Errorf("opencode device sign-in response is missing device_code")
	}
	server := stripTrailingSlash(b.server)
	ver := ""
	if v.VerificationURI != nil {
		ver = absoluteURL(*v.VerificationURI, server)
	}
	verComplete := ""
	if v.VerificationURIComplete != nil {
		verComplete = absoluteURL(*v.VerificationURIComplete, server)
	} else if v.VerificationURI != nil {
		verComplete = absoluteURL(*v.VerificationURI, server)
	}
	expires := v.ExpiresIn
	if expires == 0 {
		expires = 600
	}
	interval := v.Interval
	if interval == 0 {
		interval = 5
	}
	return port.DeviceAuthorization{
		DeviceCode: v.DeviceCode, UserCode: v.UserCode,
		VerificationURI: ver, VerificationURIComplete: verComplete,
		ExpiresIn: time.Duration(expires) * time.Second, Interval: time.Duration(interval) * time.Second,
	}, nil
}

// opencodePoll polls the OpenCode console token endpoint (JSON body) and enriches
// the login with the user email + workspace org.
func (c *Client) opencodePoll(ctx context.Context, b builtinOAuth, deviceCode string) (port.OAuthLogin, error) {
	body := map[string]any{
		"grant_type":  "urn:ietf:params:oauth:grant-type:device_code",
		"device_code": deviceCode,
		"client_id":   b.clientId,
	}
	var data struct {
		AccessToken  string      `json:"access_token"`
		RefreshToken string      `json:"refresh_token"`
		ExpiresIn    json.Number `json:"expires_in"`
		OrgID        json.Number `json:"org_id"`
		Error        string      `json:"error"`
		Description  string      `json:"error_description"`
	}
	if _, err := c.postJSONKeep(ctx, b.tokenUrl, body, &data, nil, b.userAgent); err != nil {
		return port.OAuthLogin{}, err
	}
	if data.Error != "" {
		// Source returns ok:true with the error body and lets the orchestrator
		// keep polling; any error is treated as pending (authorization_pending,
		// slow_down, poll_failed, HTTP status…).
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	}
	if data.AccessToken == "" {
		return port.OAuthLogin{}, fmt.Errorf("opencode poll: no access token")
	}
	server := stripTrailingSlash(b.server)
	user := opencodeUser(ctx, c.HTTP, b, server, "/api/user", data.AccessToken)
	orgs := opencodeOrgs(ctx, c.HTTP, b, server, "/api/orgs", data.AccessToken, data.OrgID.String())

	id := ""
	if v, ok := user["id"].(string); ok {
		id = v
	}
	email := ""
	if v, ok := user["email"].(string); ok {
		email = v
	}
	l := port.OAuthLogin{
		Tokens: connection.Tokens{AccessToken: data.AccessToken},
		Email:  email,
	}
	var expires time.Time
	if secs, err := data.ExpiresIn.Int64(); err == nil && secs > 0 {
		expires = c.Now().Add(time.Duration(secs) * time.Second)
		l.ExpiresAt = &expires
	}
	if data.RefreshToken != "" {
		l.RefreshToken = data.RefreshToken
	}
	psd := map[string]any{"authMethod": "oauth", "server": server}
	if id != "" {
		psd["accountId"] = id
	}
	if orgID, ok := orgs["id"].(string); ok && orgID != "" {
		psd["orgId"] = orgID
	}
	if orgName, ok := orgs["name"].(string); ok && orgName != "" {
		psd["orgName"] = orgName
	}
	l.PSD = psd
	return l, nil
}

// mapGithubLogin performs github's postExchange: fetch the Copilot token and
// the authenticated user, then map name/displayName/email + providerSpecificData.
func (c *Client) mapGithubLogin(ctx context.Context, b builtinOAuth, l port.OAuthLogin) (port.OAuthLogin, error) {
	type copilotToken struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
	}
	copilot := copilotToken{}
	c.apiGet(ctx, b.copilotTokenUrl, b, l.AccessToken, &copilot)
	user := map[string]any{}
	c.apiGet(ctx, b.userInfoUrl, b, l.AccessToken, &user)

	login := stringOf(user["login"])
	name := stringOf(user["name"])
	l.DisplayName = firstNonEmpty(name, login)
	if email := stringOf(user["email"]); email != "" {
		l.Email = email
	}
	psd := map[string]any{
		"copilotToken":          copilot.Token,
		"copilotTokenExpiresAt": copilot.ExpiresAt,
		"githubUserId":          user["id"],
		"githubLogin":           login,
		"githubName":            name,
		"githubEmail":           user["email"],
	}
	l.PSD = psd
	return l, nil
}

// apiGet GETs a bearer-authenticated endpoint into out; errors are ignored
// (fail-open, matching the JS that defaults failed fetches to exported {}).
func (c *Client) apiGet(ctx context.Context, u string, b builtinOAuth, accessToken string, out any) {
	if u == "" || accessToken == "" {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return
	}
	if accessToken != "" {
		req.Header.Set("Authorization", "Bearer "+accessToken)
	}
	req.Header.Set("Accept", "application/json")
	if b.apiVersion != "" {
		req.Header.Set("X-GitHub-Api-Version", b.apiVersion)
	}
	if b.userAgent != "" {
		req.Header.Set("User-Agent", b.userAgent)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

func numberOrString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case float64:
		return fmt.Sprintf("%.0f", x)
	default:
		return ""
	}
}

// mapCodeTokens applies a provider's mapTokens to a code-flow login.
func mapCodeTokens(provider string, l *port.OAuthLogin, idToken string) {
	switch provider {
	case "codex":
		if idToken == "" && l.AccessToken == "" {
			return
		}
		info := codexAccountInfo(idToken)
		l.Email = info.email
		if l.Email == "" { // extractEmailFromAccessToken
			at, _ := decodeJwtPayload(l.AccessToken)
			l.Email = firstString(at["email"], firstString(at["preferred_username"], at["sub"]))
		}
		if info.chatgptAccountID != "" || info.chatgptPlanType != "" {
			psd := map[string]any{}
			if info.chatgptAccountID != "" {
				psd["chatgptAccountId"] = info.chatgptAccountID
			}
			if info.chatgptPlanType != "" {
				psd["chatgptPlanType"] = info.chatgptPlanType
			}
			l.PSD = psd
		}
	case "xai":
		if email := decodeXaiIDTokenEmail(idToken); email != "" {
			l.Email = email
		}
		if idToken != "" {
			if l.PSD == nil {
				l.PSD = map[string]any{}
			}
			l.PSD["idToken"] = idToken
		}
	}
}

// codexAccountInfo mirrors extractCodexAccountInfo(idToken).
type codexInfo struct {
	email            string
	chatgptAccountID string
	chatgptPlanType  string
}

func codexAccountInfo(idToken string) codexInfo {
	if idToken == "" {
		return codexInfo{}
	}
	payload, _ := decodeJwtPayload(idToken)
	if payload == nil {
		return codexInfo{}
	}
	chatgpt, _ := payload["https://api.openai.com/auth"].(map[string]any)
	info := codexInfo{email: stringOf(payload["email"])}
	if chatgpt != nil {
		info.chatgptAccountID = firstString(chatgpt["chatgpt_account_id"], payload["account_id"])
		info.chatgptPlanType = firstString(chatgpt["chatgpt_plan_type"], payload["plan_type"])
	}
	return info
}

// decodeXaiIDTokenEmail mirrors decodeXaiIdTokenEmail(idToken).
func decodeXaiIDTokenEmail(idToken string) string {
	if idToken == "" {
		return ""
	}
	payload, _ := decodeJwtPayload(idToken)
	if payload == nil {
		return ""
	}
	return firstString(payload["email"], payload["preferred_username"], payload["sub"])
}

// decodeJwtPayload base64url-decodes the JWT claims (middle segment) and
// returns them as a map. A nil map means the token was not a 3-part JWT.
func decodeJwtPayload(token string) (map[string]any, error) {
	if token == "" {
		return nil, fmt.Errorf("empty JWT")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("not a JWT")
	}
	s := parts[1]
	// base64url → base64
	if pad := len(s) % 4; pad > 0 {
		s += strings.Repeat("=", 4-pad)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
	if err != nil {
		// Fall back to standard base64 for padded input.
		raw, err = base64.StdEncoding.DecodeString(s)
	}
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func stringOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func firstString(vals ...any) string {
	for _, v := range vals {
		if s := stringOf(v); s != "" {
			return s
		}
	}
	return ""
}

// mapIflowLogin performs iflow's postExchange: fetch user info to obtain the
// API key and email/phone (throws if missing). Sets apiKey/email/displayName.
func (c *Client) mapIflowLogin(ctx context.Context, b builtinOAuth, l port.OAuthLogin) (port.OAuthLogin, error) {
	u := b.userInfoUrl
	if u == "" {
		return l, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u+"?accessToken="+url.QueryEscape(l.AccessToken), nil)
	if err != nil {
		return l, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return l, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return l, fmt.Errorf("Failed to fetch user info: HTTP %d", resp.StatusCode)
	}
	var body struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Data    struct {
			APIKey   string `json:"apiKey"`
			Email    string `json:"email"`
			Phone    string `json:"phone"`
			Nickname string `json:"nickname"`
			Name     string `json:"name"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return l, fmt.Errorf("user info decode failed: %w", err)
	}
	if !body.Success {
		msg := body.Message
		if msg == "" {
			msg = "Unknown error"
		}
		return l, fmt.Errorf("User info request failed: %s", msg)
	}
	if strings.TrimSpace(body.Data.APIKey) == "" {
		return l, fmt.Errorf("Empty API key returned from iFlow")
	}
	email := strings.TrimSpace(body.Data.Email)
	if email == "" {
		email = strings.TrimSpace(body.Data.Phone)
	}
	if email == "" {
		return l, fmt.Errorf("Missing account email/phone in user info")
	}
	l.APIKey = body.Data.APIKey
	l.Email = email
	if n := body.Data.Nickname; n != "" {
		l.DisplayName = n
	} else {
		l.DisplayName = body.Data.Name
	}
	return l, nil
}

// mapDeviceTokens applies a provider's mapTokens to a device-flow login.
func mapDeviceTokens(provider string, l *port.OAuthLogin) {
	switch provider {
	case "github":
		// {accessToken, refreshToken, expiresIn}. Name/email/copilot psd come
		// from a post-exchange userInfo call (ponytail).
	}
}

// postJSONKeep posts a JSON body (with UA) and decodes into out. It ignores
// HTTP error statuses for the caller to inspect.
func (c *Client) postJSONKeep(ctx context.Context, endpoint string, body any, out any, _ *map[string]any, ua string) (int, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	rb, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if err := json.Unmarshal(rb, out); err != nil {
		return resp.StatusCode, err
	}
	return resp.StatusCode, nil
}

func stripTrailingSlash(s string) string { return strings.TrimRight(s, "/") }

// absoluteURL resolves a possibly-relative URL against the server base,
// mirroring the JS absoluteUrl (new URL(value, server+"/")).
func absoluteURL(value, server string) string {
	if value == "" {
		return ""
	}
	base, err := url.Parse(server + "/")
	if err != nil {
		return value
	}
	u, err := base.Parse(value) // "/console/device" replaces the server's own path
	if err != nil {
		return value
	}
	return u.String()
}

// opencodeUser GETs a console /api/user endpoint (fail-open).
func opencodeUser(ctx context.Context, hc *http.Client, b builtinOAuth, server, path, accessToken string) map[string]any {
	m := map[string]any{}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server+path, nil)
	if err != nil {
		return m
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	if b.userAgent != "" {
		req.Header.Set("User-Agent", b.userAgent)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return m
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return m
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&m)
	return m
}

// opencodeOrgs GETs /api/orgs and selects the org: the one matching orgID, else
// the first sorted by (name, then id). Returns {} when none.
func opencodeOrgs(ctx context.Context, hc *http.Client, b builtinOAuth, server, path, accessToken, orgID string) map[string]any {
	var list []map[string]any
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server+path, nil)
	if err != nil {
		return map[string]any{}
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	if b.userAgent != "" {
		req.Header.Set("User-Agent", b.userAgent)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return map[string]any{}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return map[string]any{}
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&list)
	if len(list) == 0 {
		return map[string]any{}
	}
	if orgID != "" {
		for _, o := range list {
			if sid, _ := o["id"].(string); sid == orgID {
				return o
			}
		}
	}
	sort.Slice(list, func(i, j int) bool {
		ni, _ := list[i]["name"].(string)
		nj, _ := list[j]["name"].(string)
		if ni != nj {
			return ni < nj
		}
		ii, _ := list[i]["id"].(string)
		ij, _ := list[j]["id"].(string)
		return ii < ij
	})
	return list[0]
}

// --- kimi device flow ---

// newDeviceID returns a random v4-style UUID used as the stable kimi device id
// for the whole OAuth session (mirrors crypto.randomUUID()).
func newDeviceID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	hex := fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
	return hex
}

// grokCliUserAgent is GROK_CLI_PAGER_USER_AGENT (grokShell 1.0.44 linux x86_64).
const grokCliUserAgent = "grok-pager/1.0.44 grok-shell/1.0.44 (linux; x86_64)"

// formPost posts an x-www-form-urlencoded body with extra headers and decodes
// the response into out. Unlike Client.post it does not treat HTTP >=400 as a
// hard error (device flows answer pending states with 400).
func (c *Client) formPost(ctx context.Context, endpoint string, form url.Values, headers map[string]string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	rb, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if jerr := json.Unmarshal(rb, out); jerr != nil {
		return resp.StatusCode, fmt.Errorf("non-json token response from %s (%d)", endpoint, resp.StatusCode)
	}
	return resp.StatusCode, nil
}

// kimiStartDevice issues the device code request with the X-Msh-* headers and a
// freshly generated device id. The device id is returned via Internal so the
// same id is reused for token polling (CLIProxyAPI parity).
func (c *Client) kimiStartDevice(ctx context.Context, b builtinOAuth) (port.DeviceAuthorization, error) {
	deviceID := newDeviceID()
	authDevice := b.deviceUrl
	if authDevice == "" {
		authDevice = "https://www.kimi.com/code/authorize_device"
	}
	var v struct {
		DeviceCode              string `json:"device_code"`
		UserCode                string `json:"user_code"`
		VerificationURI         string `json:"verification_uri"`
		VerificationURIComplete string `json:"verification_uri_complete"`
		ExpiresIn               int64  `json:"expires_in"`
		Interval                int64  `json:"interval"`
	}
	form := url.Values{"client_id": {b.clientId}}
	if _, err := c.formPost(ctx, b.deviceCodeUrl, form, buildKimiHeaders(deviceID), &v); err != nil {
		return port.DeviceAuthorization{}, err
	}
	d := port.DeviceAuthorization{
		DeviceCode:              v.DeviceCode,
		UserCode:                v.UserCode,
		VerificationURI:         firstNonEmpty(v.VerificationURI, authDevice),
		VerificationURIComplete: firstNonEmpty(v.VerificationURIComplete, authDevice+"?user_code="+v.UserCode),
		ExpiresIn:               time.Duration(v.ExpiresIn) * time.Second,
		Interval:                time.Duration(v.Interval) * time.Second,
		Internal:                map[string]any{"kimiDeviceId": deviceID},
	}
	if d.Interval <= 0 {
		d.Interval = 5 * time.Second
	}
	if d.ExpiresIn <= 0 {
		d.ExpiresIn = 15 * time.Minute
	}
	return d, nil
}

// kimiPollFlow polls the kimi token endpoint with the same X-Msh-* headers and
// the device id captured at StartDevice.
func (c *Client) kimiPollFlow(ctx context.Context, b builtinOAuth, deviceCode string, extra map[string]any) (port.OAuthLogin, error) {
	deviceID, _ := extra["kimiDeviceId"].(string)
	form := url.Values{
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
		"client_id":   {b.clientId},
		"device_code": {deviceCode},
	}
	var tr tokenResponse
	_, err := c.formPost(ctx, b.tokenUrl, form, buildKimiHeaders(deviceID), &tr)
	if err != nil && tr.Error == "" {
		return port.OAuthLogin{}, err
	}
	if tr.Error == "authorization_pending" || tr.Error == "slow_down" {
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	}
	if tr.AccessToken == "" {
		return port.OAuthLogin{}, fmt.Errorf("kimi poll: no access token")
	}
	exp := c.Now().Add(time.Duration(mustDuration(tr.ExpiresIn)))
	psd := map[string]any{"authMethod": "device_code"}
	if deviceID != "" {
		psd["deviceId"] = deviceID
	}
	return port.OAuthLogin{
		Tokens: connection.Tokens{AccessToken: tr.AccessToken, RefreshToken: tr.RefreshToken, ExpiresAt: &exp},
		Scope:  tr.Scope, PSD: psd,
	}, nil
}

func mustDuration(n json.Number) int64 {
	v, _ := n.Int64()
	return v
}

// grokStartDevice issues the grok-cli device code request with the official CLI
// user agent and the referrer=grok-build field.
func (c *Client) grokStartDevice(ctx context.Context, b builtinOAuth) (port.DeviceAuthorization, error) {
	form := url.Values{"client_id": {b.clientId}}
	if b.referrer != "" {
		form.Set("referrer", b.referrer)
	}
	if len(b.scopes) > 0 {
		form.Set("scope", strings.Join(b.scopes, " "))
	}
	var v struct {
		DeviceCode              string `json:"device_code"`
		UserCode                string `json:"user_code"`
		VerificationURI         string `json:"verification_uri"`
		VerificationURIComplete string `json:"verification_uri_complete"`
		ExpiresIn               int64  `json:"expires_in"`
		Interval                int64  `json:"interval"`
	}
	if _, err := c.formPost(ctx, b.deviceCodeUrl, form, map[string]string{"User-Agent": grokCliUserAgent}, &v); err != nil {
		return port.DeviceAuthorization{}, err
	}
	d := port.DeviceAuthorization{
		DeviceCode:              v.DeviceCode,
		UserCode:                v.UserCode,
		VerificationURI:         v.VerificationURI,
		VerificationURIComplete: v.VerificationURIComplete,
		ExpiresIn:               time.Duration(v.ExpiresIn) * time.Second,
		Interval:                time.Duration(v.Interval) * time.Second,
	}
	if d.Interval <= 0 {
		d.Interval = 5 * time.Second
	}
	if d.ExpiresIn <= 0 {
		d.ExpiresIn = 15 * time.Minute
	}
	return d, nil
}

// grokPollFlow polls auth.x.ai with the CLI user agent, then does the
// best-effort user-profile fetch from cli-chat-proxy.grok.com to surface
// email/userId/displayName + subscription fields.
func (c *Client) grokPollFlow(ctx context.Context, b builtinOAuth, deviceCode string, _ map[string]any) (port.OAuthLogin, error) {
	form := url.Values{
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
		"device_code": {deviceCode},
		"client_id":   {b.clientId},
	}
	var tr tokenResponse
	_, err := c.formPost(ctx, b.tokenUrl, form, map[string]string{"User-Agent": grokCliUserAgent}, &tr)
	if err != nil && tr.Error == "" {
		return port.OAuthLogin{}, err
	}
	if tr.Error == "authorization_pending" || tr.Error == "slow_down" {
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	}
	if tr.AccessToken == "" {
		return port.OAuthLogin{}, fmt.Errorf("grok poll: no access token")
	}
	user := c.grokUser(ctx, b, tr.AccessToken)
	email := decodeXaiIDTokenEmail(tr.IDToken)
	if email == "" {
		email = stringOf(user["email"])
	}
	userId := firstString(user["userId"], user["principalId"])
	displayName := strings.TrimSpace(firstString(user["firstName"], user["lastName"]))
	l := port.OAuthLogin{
		Tokens: connection.Tokens{AccessToken: tr.AccessToken, RefreshToken: tr.RefreshToken},
		Scope:  tr.Scope, Email: email, DisplayName: displayName,
		PSD: map[string]any{
			"authMethod":        "device_code",
			"idToken":           tr.IDToken,
			"email":             email,
			"userId":            userId,
			"hasGrokCodeAccess": user["hasGrokCodeAccess"],
			"subscriptionTier":  user["subscriptionTier"],
		},
	}
	if secs, err := tr.ExpiresIn.Int64(); err == nil && secs > 0 {
		exp := c.Now().Add(time.Duration(secs) * time.Second)
		l.ExpiresAt = &exp
	}
	return l, nil
}

// grokUser fetches the grok-cli user profile (best-effort, non-fatal). The
// endpoint defaults to the cli-chat-proxy path and can be overridden per
// config (used by tests).
func (c *Client) grokUser(ctx context.Context, b builtinOAuth, accessToken string) map[string]any {
	m := map[string]any{}
	u := b.userInfoUrl
	if u == "" {
		u = "https://cli-chat-proxy.grok.com/v1/user"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return m
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", grokCliUserAgent)
	req.Header.Set("x-xai-token-auth", "xai-grok-cli")
	req.Header.Set("x-grok-client-version", "1.0.44")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return m
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return m
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&m)
	return m
}

// --- nous device flow (postExchange: mint agent key) ---

// mapNousLogin mints the Nous agent key after a successful device exchange.
// Sets apiKey and the inference base URL (+ agent key metadata) in psd.
func (c *Client) mapNousLogin(ctx context.Context, b builtinOAuth, l port.OAuthLogin) (port.OAuthLogin, error) {
	if b.agentKeyUrl == "" {
		return l, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.agentKeyUrl,
		strings.NewReader(`{"min_ttl_seconds":7200}`))
	if err != nil {
		return l, nil // best-effort
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+l.AccessToken)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return l, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return l, nil
	}
	var data struct {
		APIKey    string `json:"api_key"`
		KeyID     any    `json:"key_id"`
		ExpiresAt any    `json:"expires_at"`
		ExpiresIn any    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&data); err != nil {
		return l, nil
	}
	if data.APIKey != "" {
		l.APIKey = data.APIKey
	}
	if l.PSD == nil {
		l.PSD = map[string]any{}
	}
	if b.inferenceBaseUrl != "" {
		l.PSD["inferenceBaseUrl"] = b.inferenceBaseUrl
	}
	if data.KeyID != nil {
		l.PSD["agentKeyId"] = data.KeyID
	}
	if data.ExpiresAt != nil {
		l.PSD["agentKeyExpiresAt"] = data.ExpiresAt
	}
	return l, nil
}

// --- muse device flow (x-api-version + postExchange: mint Model API key) ---

const museAPIVersion = "1.0.0"
const museKeyURL = "https://api.meta.ai/muse-code/key"

func (c *Client) museStartDevice(ctx context.Context, b builtinOAuth) (port.DeviceAuthorization, error) {
	form := url.Values{"client_id": {b.clientId}}
	var v struct {
		DeviceCode              string `json:"device_code"`
		UserCode                string `json:"user_code"`
		VerificationURI         string `json:"verification_uri"`
		VerificationURIComplete string `json:"verification_uri_complete"`
		ExpiresIn               int64  `json:"expires_in"`
		Interval                int64  `json:"interval"`
	}
	if _, err := c.formPost(ctx, b.deviceCodeUrl, form, map[string]string{"x-api-version": museAPIVersion}, &v); err != nil {
		return port.DeviceAuthorization{}, err
	}
	d := port.DeviceAuthorization{
		DeviceCode:              v.DeviceCode,
		UserCode:                v.UserCode,
		VerificationURI:         v.VerificationURI,
		VerificationURIComplete: v.VerificationURIComplete,
		ExpiresIn:               time.Duration(v.ExpiresIn) * time.Second,
		Interval:                time.Duration(v.Interval) * time.Second,
	}
	if d.Interval <= 0 {
		d.Interval = 5 * time.Second
	}
	if d.ExpiresIn <= 0 {
		d.ExpiresIn = 15 * time.Minute
	}
	return d, nil
}

// mapMuseLogin mints the Muse Model API key (onboard) and turns it into the
// access token; the Meta oauthAccessToken is kept in psd for a future re-mint.
func (c *Client) mapMuseLogin(ctx context.Context, b builtinOAuth, l port.OAuthLogin, tr tokenResponse) (port.OAuthLogin, error) {
	mint := func() (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, museKeyURL, strings.NewReader(`{"onboard":true}`))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Authorization", "Bearer "+l.AccessToken)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-api-version", museAPIVersion)
		return c.HTTP.Do(req)
	}
	var resp *http.Response
	var err error
	for attempt := 0; ; attempt++ {
		resp, err = mint()
		if err != nil {
			return l, fmt.Errorf("Muse Code key mint failed: %v", err)
		}
		transient := resp.StatusCode == 429 || resp.StatusCode >= 500
		if !transient || attempt >= 2 {
			break
		}
		resp.Body.Close()
		select {
		case <-ctx.Done():
			return l, ctx.Err()
		case <-time.After(5 * time.Second * time.Duration(attempt+1)):
		}
	}
	defer resp.Body.Close()
	rb, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return l, fmt.Errorf("Muse Code key mint failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		var errBody struct {
			Title     string `json:"title"`
			Detail    string `json:"detail"`
			ActionURL string `json:"action_url"`
		}
		n := len(rb)
		if n > 200 {
			n = 200
		}
		msg := fmt.Sprintf("%d %s", resp.StatusCode, string(rb[:n]))
		if json.Unmarshal(rb, &errBody) == nil {
			if errBody.Title != "" || errBody.Detail != "" {
				msg = strings.Join([]string{errBody.Title, errBody.Detail}, ": ")
				if errBody.ActionURL != "" {
					msg += " — " + errBody.ActionURL
				}
			}
		}
		return l, fmt.Errorf("Muse Code key mint failed: %s", msg)
	}
	var payload struct {
		APIKey       string `json:"api_key"`
		IsSubsActive *bool  `json:"is_subs_active"`
		ActionURL    string `json:"action_url"`
		RequirePay   *bool  `json:"require_payment"`
		PayAction    string `json:"require_payment_action_url"`
		UserEmail    string `json:"user_email"`
		SubsTierName string `json:"subs_tier_name"`
	}
	if err := json.Unmarshal(rb, &payload); err != nil {
		return l, fmt.Errorf("Muse Code key mint returned invalid JSON")
	}
	if payload.IsSubsActive != nil && !*payload.IsSubsActive {
		return l, fmt.Errorf("Muse Code subscription is inactive — activate it on muse.ai first")
	}
	actionURL := firstNonEmpty(payload.ActionURL, payload.PayAction)
	if payload.APIKey == "" && ((payload.RequirePay != nil && *payload.RequirePay) || actionURL != "") {
		return l, fmt.Errorf("Muse Code subscription required%s", optPrefixMuse(actionURL))
	}
	if payload.APIKey == "" {
		return l, fmt.Errorf("Muse Code key response is missing api_key")
	}
	l.AccessToken = payload.APIKey
	l.RefreshToken = ""
	l.ExpiresAt = nil
	if payload.UserEmail != "" {
		l.Email = strings.ToLower(strings.TrimSpace(payload.UserEmail))
	}
	l.PSD = map[string]any{
		"authMethod":       "device_code",
		"oauthAccessToken": tr.AccessToken,
		"subscriptionTier": payload.SubsTierName,
	}
	return l, nil
}

func optPrefixMuse(s string) string {
	if s == "" {
		return ""
	}
	return ": " + s
}

// --- glm (ZCode CLI polling flow) ---

// initDeviceResponse is the ZCode cli/init payload.
type GLMInitData struct {
	FlowID       string `json:"flow_id"`
	AuthorizeURL string `json:"authorize_url"`
	PollInterval int64  `json:"poll_interval_sec"`
	ExpiresAt    any    `json:"expires_at"`
}

// glmStartDevice initializes the ZCode CLI polling flow and stores the poll
// token in Internal so the same token authorizes every poll.
func (c *Client) glmStartDevice(ctx context.Context, b builtinOAuth) (port.DeviceAuthorization, error) {
	pollToken := randomHex(32)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.cliInitUrl,
		strings.NewReader(`{"provider":"zai"}`))
	if err != nil {
		return port.DeviceAuthorization{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+pollToken)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return port.DeviceAuthorization{}, err
	}
	defer resp.Body.Close()
	rb, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return port.DeviceAuthorization{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return port.DeviceAuthorization{}, fmt.Errorf("ZCode OAuth init failed: %s", string(rb[:min(len(rb), 200)]))
	}
	var payload struct {
		Code any          `json:"code"`
		Msg  string       `json:"msg"`
		Data *GLMInitData `json:"data"`
	}
	if err := json.Unmarshal(rb, &payload); err != nil {
		return port.DeviceAuthorization{}, err
	}
	if !glmIsSuccess(payload.Code) || payload.Data == nil {
		msg := payload.Msg
		if msg == "" {
			msg = "ZCode OAuth init returned no data"
		}
		return port.DeviceAuthorization{}, fmt.Errorf("%s", msg)
	}
	d := payload.Data
	if d.FlowID == "" || d.AuthorizeURL == "" {
		return port.DeviceAuthorization{}, fmt.Errorf("ZCode OAuth init response missing flow_id/authorize_url")
	}
	expiresIn := glmRelativeSeconds(d.ExpiresAt)
	interval := d.PollInterval
	if interval <= 0 {
		interval = 3
	}
	obj := port.DeviceAuthorization{
		DeviceCode:              d.FlowID,
		VerificationURI:         d.AuthorizeURL,
		VerificationURIComplete: d.AuthorizeURL,
		Internal:                map[string]any{"zcodePollToken": pollToken},
	}
	if expiresIn > 0 {
		obj.ExpiresIn = time.Duration(expiresIn) * time.Second
	} else {
		obj.ExpiresIn = 5 * time.Minute
	}
	obj.Interval = time.Duration(interval) * time.Second
	return obj, nil
}

// glmPollFlow polls the ZCode flow; when ready it derives the coding-plan API
// key (business token → customer info → org/project → api keys → copy).
func (c *Client) glmPollFlow(ctx context.Context, b builtinOAuth, deviceCode string, extra map[string]any) (port.OAuthLogin, error) {
	pollToken, _ := extra["zcodePollToken"].(string)
	if pollToken == "" {
		return port.OAuthLogin{}, fmt.Errorf("ZCode poll: Missing ZCode poll token — restart the login flow")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.cliPollUrl+"/"+url.PathEscape(deviceCode), nil)
	if err != nil {
		return port.OAuthLogin{}, err
	}
	req.Header.Set("Authorization", "Bearer "+pollToken)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	}
	defer resp.Body.Close()
	rb, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return port.OAuthLogin{}, fmt.Errorf("ZCode poll failed (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return port.OAuthLogin{}, fmt.Errorf("ZCode poll failed (HTTP %d)", resp.StatusCode)
	}
	var payload struct {
		Code any    `json:"code"`
		Msg  string `json:"msg"`
		Data any    `json:"data"`
	}
	if err := json.Unmarshal(rb, &payload); err != nil {
		return port.OAuthLogin{}, fmt.Errorf("ZCode poll malformed")
	}
	if !glmIsSuccess(payload.Code) {
		return port.OAuthLogin{}, fmt.Errorf("%s", payload.Msg)
	}
	data, ok := payload.Data.(map[string]any)
	if !ok {
		data = map[string]any{}
	}
	status := stringOf(data["status"])
	switch status {
	case "", "pending":
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	case "failed":
		return port.OAuthLogin{}, fmt.Errorf("ZCode authorization failed or was cancelled")
	}
	if status != "ready" {
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	}
	providerData := map[string]any{}
	if pd, ok := data[b.providerId].(map[string]any); ok {
		providerData = pd
	} else if pid, ok := data["providerId"].(string); ok {
		if pd, ok := data[pid].(map[string]any); ok {
			providerData = pd
		}
	}
	zaiAT := firstString(providerData["access_token"], providerData["accessToken"], data["accessToken"], data["access_token"])
	if stringOf(zaiAT) == "" {
		return port.OAuthLogin{}, fmt.Errorf("ZCode poll response missing access token")
	}
	planAPIKey, businessToken, err := c.glmResolvePlanKey(ctx, b, stringOf(zaiAT))
	if err != nil {
		return port.OAuthLogin{}, err
	}
	user, _ := data["user"].(map[string]any)
	displayName := firstNonEmpty(stringOf(user["name"]), stringOf(user["email"]))
	psd := map[string]any{
		"authMethod":       "cli_poll",
		"zcodeJwtToken":    stringOf(data["token"]),
		"zaiBusinessToken": businessToken,
	}
	if n := stringOf(user["name"]); n != "" {
		psd["username"] = n
	}
	if uid := stringOf(user["user_id"]); uid != "" {
		psd["userId"] = uid
	}
	if rt := firstString(providerData["refresh_token"], providerData["refreshToken"], data["refresh_token"], data["refreshToken"]); stringOf(rt) != "" {
		psd["zaiRefreshToken"] = stringOf(rt)
	}
	return port.OAuthLogin{
		Tokens:      connection.Tokens{AccessToken: planAPIKey},
		Email:       stringOf(user["email"]),
		DisplayName: displayName,
		PSD:         psd,
	}, nil
}

// glmResolvePlanKey derives the coding-plan API key from the Z.AI OAuth token.
func (c *Client) glmResolvePlanKey(ctx context.Context, b builtinOAuth, zaiAT string) (planKey, businessToken string, err error) {
	businessToken, err = c.glmBusinessLogin(ctx, b, zaiAT)
	if err != nil {
		return "", "", err
	}
	headers := map[string]string{
		"Authorization": "Bearer " + businessToken,
		"Content-Type":  "application/json",
	}
	cust := c.glmOp(ctx, b, b.apiBaseUrl+"/api/biz/customer/getCustomerInfo", http.MethodGet, "", headers, true)
	loc := glmPickOrgProject(cust)
	if loc == nil {
		return "", "", fmt.Errorf("Unable to resolve Z.ai organization and project for the coding plan")
	}
	listURL := b.apiBaseUrl + "/api/biz/v1/organization/" + loc.organizationID + "/projects/" + loc.projectID + "/api_keys"
	var keys any
	method := http.MethodGet
	body := ""
	if gl, ok := c.glmOp2(ctx, b, listURL, method, body, headers, false); ok {
		keys = gl
	}
	// list may be [] (find/create) or object; mirror source find on array.
	keyEntry, needsCreate := glmFindKey(keys, b.planApiKeyName)
	if needsCreate {
		keyEntry = c.glmOpCreate(ctx, b, listURL, headers, b.planApiKeyName)
		if keyEntry == nil {
			return "", "", fmt.Errorf("Z.ai api_keys response failed")
		}
	}
	entry, _ := keyEntry.(map[string]any)
	apiKey := strings.TrimSpace(stringOf(entry["apiKey"]))
	if apiKey == "" {
		// recurse object-wrapped response
		if m, ok := keyEntry.(map[string]any); ok {
			apiKey = strings.TrimSpace(stringOf(m["apiKey"]))
		}
	}
	if apiKey == "" {
		return "", "", fmt.Errorf("Z.ai api_keys response is missing apiKey")
	}
	secretAny := c.glmOp(ctx, b, listURL+"/copy/"+url.PathEscape(apiKey), http.MethodPost, "", headers, true)
	secret := strings.TrimSpace(stringOf(secretAny["secretKey"]))
	if secret == "" {
		return "", "", fmt.Errorf("Z.ai api key copy response is missing secretKey")
	}
	return apiKey + "." + secret, businessToken, nil
}

func (c *Client) glmBusinessLogin(ctx context.Context, b builtinOAuth, zaiAT string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.businessLoginUrl,
		strings.NewReader(`{"token":`+jsonString(zaiAT)+`}`))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Z.ai business login request failed (HTTP %d)", resp.StatusCode)
	}
	var payload struct {
		Code any    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			AccessToken  string `json:"access_token"`
			AccessToken2 string `json:"accessToken"`
		} `json:"data"`
		AccessToken  string `json:"access_token"`
		AccessToken2 string `json:"accessToken"`
	}
	if err := json.Unmarshal(rb, &payload); err != nil {
		return "", fmt.Errorf("Z.ai business login response is not valid JSON")
	}
	token := strings.TrimSpace(firstNonEmpty(payload.Data.AccessToken, payload.Data.AccessToken2, payload.AccessToken, payload.AccessToken2))
	if token == "" {
		return "", fmt.Errorf("Z.ai business login response is missing access_token")
	}
	return token, nil
}

// glmOp performs a JSON business operation and returns its data map (or {}).
func (c *Client) glmOp(ctx context.Context, b builtinOAuth, url, method, body string, headers map[string]string, decodeData bool) map[string]any {
	req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
	if err != nil {
		return map[string]any{}
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return map[string]any{}
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var m map[string]any
	if err := json.Unmarshal(rb, &m); err != nil {
		return map[string]any{}
	}
	if m["success"] == false {
		return map[string]any{}
	}
	if v, ok := m["data"].(map[string]any); ok {
		return v
	}
	return m
}

func (c *Client) glmOp2(ctx context.Context, b builtinOAuth, url, method, body string, headers map[string]string, _ bool) (any, bool) {
	req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
	if err != nil {
		return nil, false
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var m map[string]any
	if err := json.Unmarshal(rb, &m); err != nil {
		return nil, false
	}
	if v, ok := m["data"]; ok {
		return v, true
	}
	return nil, false
}

func (c *Client) glmOpCreate(ctx context.Context, b builtinOAuth, listURL string, headers map[string]string, name string) any {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, listURL, strings.NewReader(`{"name":`+jsonString(name)+`}`))
	if err != nil {
		return nil
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var m map[string]any
	if err := json.Unmarshal(rb, &m); err != nil {
		return nil
	}
	return m["data"]
}

func glmFindKey(keys any, name string) (keyEntry any, needsCreate bool) {
	arr, ok := keys.([]any)
	if !ok {
		return nil, true
	}
	for _, item := range arr {
		if m, ok := item.(map[string]any); ok && stringOf(m["name"]) == name {
			return m, false
		}
	}
	return nil, true
}

type glmLocation struct {
	organizationID string
	projectID      string
}

func glmPickOrgProject(cust map[string]any) *glmLocation {
	orgsAny, _ := cust["organizations"].([]any)
	type orgProj struct {
		organizationID string
		organizationNm string
		projects       []map[string]any
	}
	var list []orgProj
	for _, o := range orgsAny {
		om, _ := o.(map[string]any)
		if om == nil {
			continue
		}
		op := orgProj{organizationID: stringOf(om["organizationId"]), organizationNm: stringOf(om["organizationName"])}
		projs, _ := om["projects"].([]any)
		for _, pr := range projs {
			pm, _ := pr.(map[string]any)
			if pm == nil {
				continue
			}
			if strings.TrimSpace(stringOf(pm["projectType"])) == "2" {
				continue
			}
			op.projects = append(op.projects, pm)
		}
		if op.organizationID != "" && len(op.projects) > 0 {
			list = append(list, op)
		}
	}
	if len(list) == 0 {
		return nil
	}
	var chosen *orgProj
	for i := range list {
		if glmIsDefault(list[i].organizationNm) {
			chosen = &list[i]
			break
		}
	}
	if chosen == nil {
		chosen = &list[0]
	}
	var proj map[string]any
	for _, p := range chosen.projects {
		if glmIsDefault(stringOf(p["projectName"])) {
			proj = p
			break
		}
	}
	if proj == nil {
		proj = chosen.projects[0]
	}
	oid := chosen.organizationID
	pid := stringOf(proj["projectId"])
	if oid == "" || pid == "" {
		return nil
	}
	return &glmLocation{organizationID: oid, projectID: pid}
}

func glmIsDefault(s string) bool {
	n := strings.ToLower(strings.TrimSpace(s))
	return strings.Contains(n, "默认机构") || strings.Contains(n, "默认项目") || n == "default"
}

func glmIsSuccess(code any) bool {
	switch v := code.(type) {
	case nil:
		return true
	case float64:
		return v == 0 || v == 200
	case string:
		return v == "0" || v == "200"
	case int:
		return v == 0 || v == 200
	default:
		return true
	}
}

func glmRelativeSeconds(v any) int64 {
	switch raw := v.(type) {
	case float64:
		if !(raw > 0) {
			return 0
		}
		if raw > 1e12 {
			raw /= 1000
		}
		sec := int64(raw) - time.Now().Unix()
		if sec <= 0 {
			return 0
		}
		return sec
	case string:
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return 0
		}
		return glmRelativeSeconds(f)
	}
	return 0
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// --- kilocode device flow ---

func (c *Client) kilocodeStartDevice(ctx context.Context, b builtinOAuth) (port.DeviceAuthorization, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.initiateUrl, nil)
	if err != nil {
		return port.DeviceAuthorization{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return port.DeviceAuthorization{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 429 {
		return port.DeviceAuthorization{}, fmt.Errorf("Too many pending authorization requests. Please try again later.")
	}
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return port.DeviceAuthorization{}, fmt.Errorf("Device auth initiation failed: %s", string(rb))
	}
	var data struct {
		Code            string `json:"code"`
		VerificationURL string `json:"verificationUrl"`
		ExpiresIn       int64  `json:"expiresIn"`
	}
	if err := json.Unmarshal(rb, &data); err != nil {
		return port.DeviceAuthorization{}, err
	}
	exp := data.ExpiresIn
	if exp <= 0 {
		exp = 300
	}
	return port.DeviceAuthorization{
		DeviceCode:              data.Code,
		UserCode:                data.Code,
		VerificationURI:         data.VerificationURL,
		VerificationURIComplete: data.VerificationURL,
		ExpiresIn:               time.Duration(exp) * time.Second,
		Interval:                3 * time.Second,
	}, nil
}

func (c *Client) kilocodePollFlow(ctx context.Context, b builtinOAuth, deviceCode string) (port.OAuthLogin, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.initiateUrl+"/"+url.PathEscape(deviceCode), nil)
	if err != nil {
		return port.OAuthLogin{}, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 202:
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	case 403:
		return port.OAuthLogin{}, fmt.Errorf("Authorization denied by user")
	case 410:
		return port.OAuthLogin{}, fmt.Errorf("Authorization code expired")
	}
	if resp.StatusCode != http.StatusOK {
		return port.OAuthLogin{}, fmt.Errorf("Poll failed: %d", resp.StatusCode)
	}
	var data struct {
		Status    string `json:"status"`
		Token     string `json:"token"`
		UserEmail string `json:"userEmail"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&data); err != nil {
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	}
	if data.Status != "approved" || data.Token == "" {
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	}
	orgID := c.kilocodeOrgID(ctx, b, data.Token)
	l := port.OAuthLogin{
		Tokens: connection.Tokens{AccessToken: data.Token},
		Email:  data.UserEmail,
	}
	if orgID != "" {
		l.PSD = map[string]any{"orgId": orgID}
	}
	return l, nil
}

func (c *Client) kilocodeOrgID(ctx context.Context, b builtinOAuth, token string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.apiBaseUrl+"/api/profile", nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var profile struct {
		Organizations []struct {
			ID string `json:"id"`
		} `json:"organizations"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&profile); err != nil {
		return ""
	}
	if len(profile.Organizations) > 0 {
		return profile.Organizations[0].ID
	}
	return ""
}

// --- minimax code device flow (PKCE) ---

// pkcePair generates an S256 code_verifier + code_challenge (RFC 7636).
func pkcePair() (verifier, challenge string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	verifier = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge
}

// minimaxStartDevice starts the MiniMax device flow with a fresh PKCE pair. The
// verifier (and a poll-by-user flag) are held in Internal for the poll.
func (c *Client) minimaxStartDevice(ctx context.Context, b builtinOAuth) (port.DeviceAuthorization, error) {
	dURL := b.deviceUrl
	if dURL == "" {
		return port.DeviceAuthorization{}, fmt.Errorf("provider has no minimax deviceUrl")
	}
	verifier, challenge := pkcePair()
	form := url.Values{
		"client_id":             {b.clientId},
		"scope":                 {"agent.default"},
		"audience":              {"agent-backend"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	var body map[string]any
	if _, err := c.postForm(ctx, dURL, form, map[string]string{}, &body); err != nil {
		return port.DeviceAuthorization{}, err
	}
	if body == nil {
		return port.DeviceAuthorization{}, fmt.Errorf("MiniMax device code response unusable")
	}
	userCode := stringOf(body["user_code"])
	deviceCode := stringOf(body["device_code"])
	uri := firstNonEmpty(stringOf(body["verification_uri_complete"]), stringOf(body["verification_uri"]), stringOf(body["verification_url"]))
	if userCode == "" || uri == "" {
		return port.DeviceAuthorization{}, fmt.Errorf("MiniMax device code response unusable")
	}
	pollByUser := deviceCode == ""
	expiresIn := minimaxDeadline(body)
	interval := minimaxInterval(body, pollByUser)
	obj := port.DeviceAuthorization{
		DeviceCode:              firstNonEmpty(deviceCode, userCode),
		UserCode:                userCode,
		VerificationURI:         uri,
		VerificationURIComplete: uri,
		ExpiresIn:               time.Duration(expiresIn) * time.Second,
		Interval:                time.Duration(interval) * time.Second,
		Internal: map[string]any{
			"codeVerifier":      verifier,
			"minimaxPollByUser": pollByUser,
		},
	}
	if obj.Interval <= 0 {
		obj.Interval = 5 * time.Second
	}
	if obj.ExpiresIn <= 0 {
		obj.ExpiresIn = 10 * time.Minute
	}
	return obj, nil
}

// minimaxDeadline mirrors normalizeDeadline: expires_in, else expired_in as
// seconds (or ms epoch → relative seconds).
func minimaxDeadline(body map[string]any) int64 {
	if e, ok := body["expires_in"].(float64); ok && e > 0 {
		return int64(e)
	}
	if e, ok := body["expired_in"].(float64); ok && e > 0 {
		if e < 1e12 {
			return int64(e)
		}
		sec := int64(math.Ceil((e - float64(time.Now().UnixMilli())) / 1000))
		if sec < 1 {
			sec = 1
		}
		return sec
	}
	return 0
}

// minimaxInterval mirrors normalizeInterval: seconds on the standard shape, ms→s
// on the user-code shape.
func minimaxInterval(body map[string]any, pollByUser bool) int64 {
	if iv, ok := body["interval"].(float64); ok && iv > 0 {
		v := int64(iv)
		if !pollByUser {
			return v
		}
		if v >= 60 {
			return int64(math.Round(iv / 1000))
		}
		return v
	}
	return 5
}

// minimaxPollFlow polls the MiniMax token endpoint with the stored verifier and
// the device/user code, mapping the site's pending envelope to pending errors.
func (c *Client) minimaxPollFlow(ctx context.Context, b builtinOAuth, deviceCode string, extra map[string]any) (port.OAuthLogin, error) {
	verifier, _ := extra["codeVerifier"].(string)
	pollByUser, _ := extra["minimaxPollByUser"].(bool)
	tokenURL := b.tokenUrl
	if tokenURL == "" {
		return port.OAuthLogin{}, fmt.Errorf("provider has no minimax tokenUrl")
	}
	form := url.Values{
		"grant_type":    {"urn:ietf:params:oauth:grant-type:device_code"},
		"client_id":     {b.clientId},
		"code_verifier": {verifier},
	}
	if pollByUser {
		form.Set("user_code", deviceCode)
	} else {
		form.Set("device_code", deviceCode)
	}
	var body map[string]any
	if _, err := c.postForm(ctx, tokenURL, form, map[string]string{}, &body); err != nil {
		return port.OAuthLogin{}, err
	}
	if body == nil {
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	}
	switch stringOf(body["status"]) {
	case "pending":
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	case "slow_down":
		return port.OAuthLogin{}, port.ErrSlowDown
	case "denied", "access_denied":
		return port.OAuthLogin{}, fmt.Errorf("access_denied")
	case "expired", "expired_token":
		return port.OAuthLogin{}, fmt.Errorf("expired_token")
	case "":
	default:
		return port.OAuthLogin{}, fmt.Errorf("unexpected_status:%s", stringOf(body["status"]))
	}
	if errStr := stringOf(body["error"]); errStr != "" {
		switch errStr {
		case "authorization_pending":
			return port.OAuthLogin{}, port.ErrAuthorizationPending
		case "slow_down":
			return port.OAuthLogin{}, port.ErrSlowDown
		}
		return port.OAuthLogin{}, fmt.Errorf("%s %s", errStr, stringOf(body["error_description"]))
	}
	if at := stringOf(body["access_token"]); at != "" {
		l := port.OAuthLogin{Tokens: connection.Tokens{AccessToken: at, RefreshToken: stringOf(body["refresh_token"])}}
		seconds := 3600.0
		if e, ok := body["expires_in"].(float64); ok && e > 0 {
			seconds = e
		}
		exp := c.Now().Add(time.Duration(seconds * float64(time.Second)))
		l.ExpiresAt = &exp
		return l, nil
	}
	return port.OAuthLogin{}, fmt.Errorf("no_access_token")
}

// postForm posts a form body with extra headers into out (map or struct).
func (c *Client) postForm(ctx context.Context, endpoint string, form url.Values, headers map[string]string, out any) (int, error) {
	return c.formPost(ctx, endpoint, form, headers, out)
}

// --- chatgpt (SIWC dynamic client + JWKS id_token verify) ---

// chatgptExchange exchanges the code with the issued client id and verifies the
// id_token against OpenAI's JWKS (RS256) + the per-attempt nonce. Mirrors
// chatgpt.js exchangeToken + verifyIdentity.
func (c *Client) chatgptExchange(ctx context.Context, b builtinOAuth, code, redirectURI, verifier, state string) (port.OAuthLogin, error) {
	// The callback carries the client id ChatGPT issued for this host next to
	// the code; callers pass its whole query ("?code=…&client_id=…").
	if raw, ok := strings.CutPrefix(code, "?"); ok {
		q, err := url.ParseQuery(raw)
		if err != nil || q.Get("code") == "" {
			return port.OAuthLogin{}, errors.New("no authorization code in the ChatGPT callback")
		}
		code = q.Get("code")
		rememberChatGptClientId(q.Get("client_id"))
	}
	issued := rememberChatGptClientId(getChatGptClientId())
	if issued == "" {
		// A returning sign-in reuses a retained registration; otherwise the
		// placeholder cannot be used for the exchange.
		issued = getChatGptClientId()
	}
	clientID := issued
	if clientID == "" {
		return port.OAuthLogin{}, fmt.Errorf("ChatGPT did not return an issued client id; start sign-in again")
	}
	if !chatgptClientIDRe.MatchString(clientID) {
		return port.OAuthLogin{}, fmt.Errorf("ChatGPT did not return an issued client id; start sign-in again")
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {clientID},
		"code":          {code},
		"code_verifier": {verifier},
		"redirect_uri":  {redirectURI},
		"resource":      {b.resource},
	}
	var tr struct {
		AccessToken       string      `json:"access_token"`
		RefreshToken      string      `json:"refresh_token"`
		IDToken           string      `json:"id_token"`
		ExpiresIn         json.Number `json:"expires_in"`
		Scope             string      `json:"scope"`
		Error             string      `json:"error"`
		ErrorDesc         string      `json:"error_description"`
		EarliestRefreshAt any         `json:"earliest_refresh_at"`
	}
	status, err := c.post(ctx, b.tokenUrl, form, &tr)
	if err != nil && tr.Error == "" {
		return port.OAuthLogin{}, err
	}
	if tr.Error != "" {
		detail := tr.Error
		if tr.ErrorDesc != "" {
			e := tr.ErrorDesc
			if len(e) > 200 {
				e = e[:200]
			}
			detail = tr.Error + ": " + e
		}
		var hint string
		if detail != "" {
			hint = ": " + detail
		}
		return port.OAuthLogin{}, fmt.Errorf("ChatGPT token exchange failed (HTTP %d)%s. Start sign-in again.", status, hint)
	}
	if tr.AccessToken == "" {
		return port.OAuthLogin{}, fmt.Errorf("ChatGPT sign-in returned no access token")
	}
	nonce, _ := c.chatgptTakeState(state)
	verified, err := c.verifyChatGptJWT(ctx, tr.IDToken, clientID, nonce)
	if err != nil {
		return port.OAuthLogin{}, err
	}
	l := port.OAuthLogin{Tokens: connection.Tokens{AccessToken: tr.AccessToken, RefreshToken: tr.RefreshToken}, Scope: tr.Scope}
	if secs, err := tr.ExpiresIn.Int64(); err == nil && secs > 0 {
		e := c.Now().Add(time.Duration(secs) * time.Second)
		l.ExpiresAt = &e
	}
	l.Email = verified.email
	scopes := strings.Fields(tr.Scope)
	permitted := false
	for _, s := range scopes {
		if s == "chatgpt.tokens.use.direct" || s == "chatgpt.tokens.use" {
			permitted = true
			break
		}
	}
	l.PSD = map[string]any{
		"issuer":   "https://auth.openai.com",
		"subject":  verified.sub,
		"clientId": clientID,
		"scopes":   scopes,
	}
	if tr.EarliestRefreshAt != nil {
		l.PSD["earliestRefreshAt"] = tr.EarliestRefreshAt
	}
	if !permitted {
		l.APIKey = "" // not applicable; surfaced via lastError by mapTokens
		l.PSD["lastError"] = "ChatGPT plan usage was not authorized. Sign in again to enable it."
	}
	// Remember the issued id even on failure so the next sign-in reuses it.
	rememberChatGptClientId(clientID)
	return l, nil
}

// verifiedIdentity is the JWT claim subset we accept for chatgpt.
type chatgptVerifiedIdentity struct {
	sub   string
	email string
}

// verifyChatGptJWT validates the id_token: signature (RS256 vs JWKS), claims
// (iss/aud/sub/exp) and nonce. Mirrors jose jwtVerify + nonce check.
func (c *Client) verifyChatGptJWT(ctx context.Context, idToken, clientID, nonce string) (chatgptVerifiedIdentity, error) {
	payload, headerKeys, err := parseJWT(idToken)
	if err != nil {
		return chatgptVerifiedIdentity{}, fmt.Errorf("ChatGPT identity could not be parsed; start sign-in again")
	}
	iss, _ := payload["iss"].(string)
	aud, _ := payload["aud"].(string)
	sub, _ := payload["sub"].(string)
	email, _ := payload["email"].(string)
	exp, _ := payload["exp"].(float64)
	if iss != "https://auth.openai.com" {
		return chatgptVerifiedIdentity{}, fmt.Errorf("ChatGPT identity validation failed; start sign-in again")
	}
	if aud != clientID {
		return chatgptVerifiedIdentity{}, fmt.Errorf("ChatGPT identity validation failed; start sign-in again")
	}
	hasSub := false
	if p, ok := payload["sub"].(string); ok && p != "" {
		hasSub = true
	}
	if _, ok := payload["iat"].(float64); !ok {
		// required claim iat
	}
	if !hasSub || exp == 0 || exp+60 < float64(time.Now().Unix()) {
		return chatgptVerifiedIdentity{}, fmt.Errorf("ChatGPT identity validation failed; start sign-in again")
	}
	if nonce == "" || payload["nonce"] != nonce {
		return chatgptVerifiedIdentity{}, fmt.Errorf("ChatGPT identity validation failed; start sign-in again")
	}
	if err := c.verifyRS256Signature(ctx, idToken, headerKeys); err != nil {
		return chatgptVerifiedIdentity{}, fmt.Errorf("ChatGPT identity validation failed; start sign-in again")
	}
	return chatgptVerifiedIdentity{sub: sub, email: email}, nil
}

// parseJWT splits token into payload map and header keys (kid/alg).
func parseJWT(token string) (payload map[string]any, header map[string]any, err error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, nil, fmt.Errorf("bad jwt")
	}
	header = map[string]any{}
	if hb, err2 := base64.RawURLEncoding.DecodeString(parts[0]); err2 == nil {
		_ = json.Unmarshal(hb, &header)
	}
	payload = map[string]any{}
	pb, err2 := base64.RawURLEncoding.DecodeString(parts[1])
	if err2 != nil {
		return nil, nil, err2
	}
	if err := json.Unmarshal(pb, &payload); err != nil {
		return nil, nil, err
	}
	return payload, header, nil
}

// verifyRS256Signature fetches the chatgpt JWKS and verifies the RS256 signature
// (allowing key rollover via kid rematch).
func (c *Client) verifyRS256Signature(ctx context.Context, idToken string, header map[string]any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://auth.openai.com/.well-known/jwks.json", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("jwks fetch %d", resp.StatusCode)
	}
	var jwks struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			Use string `json:"use"`
			Alg string `json:"alg"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&jwks); err != nil {
		return err
	}
	kid, _ := header["kid"].(string)
	alg, _ := header["alg"].(string)
	if alg != "RS256" {
		return fmt.Errorf("alg %s", alg)
	}
	var found *rsa.PublicKey
	for _, k := range jwks.Keys {
		if k.Kty == "RSA" && (kid == "" || k.Kid == kid) && k.Use == "sig" {
			nb, err1 := base64.RawURLEncoding.DecodeString(k.N)
			eb, err2 := base64.RawURLEncoding.DecodeString(k.E)
			if err1 == nil && err2 == nil {
				var n, e big.Int
				n.SetBytes(nb)
				e.SetBytes(eb)
				eInt := int(e.Int64())
				if eInt != 65537 && eInt != 3 && eInt == 0 {
					eInt = 65537
				}
				if eInt == 0 {
					eInt = 65537
				}
				pk := &rsa.PublicKey{N: &n, E: eInt}
				found = pk
				break
			}
		}
	}
	if found == nil {
		return fmt.Errorf("key not found")
	}
	parts := strings.Split(idToken, ".")
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return err
	}
	h := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	return rsa.VerifyPKCS1v15(found, crypto.SHA256, h[:], sig)
}

// --- windsurf (browser OAuth → RegisterUser → apiKey credential) ---

// builtinWindsurfAuthorizeURL builds the Windsurf browser sign-in URL.
func builtinWindsurfAuthorizeURL(b builtinOAuth, redirectURI, state string) string {
	q := url.Values{}
	q.Set("response_type", "token")
	q.Set("client_id", b.clientId)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	q.Set("prompt", "login")
	q.Set("redirect_parameters_type", "query")
	q.Set("workflow", "onboarding")
	return b.authBaseUrl + b.signInPath + "?" + q.Encode()
}

// windsurfSeatRequest POSTs a JSON body with the Windsurf UA. Mirrors
// windsurfSeatRequest (baseUrl + path, Accept/Content-Type/User-Agent).
func (c *Client) windsurfSeatRequest(ctx context.Context, baseURL, seatPath string, body map[string]any) (map[string]any, error) {
	endpoint := strings.TrimRight(baseURL, "/") + seatPath
	var reader io.Reader
	if body != nil {
		bb, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(bb)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "antigravity-cockpit-tools")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	rb, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Windsurf %s HTTP %d: %s", seatPath, resp.StatusCode, truncateStr(rb, 200))
	}
	var m map[string]any
	if err := json.Unmarshal(rb, &m); err != nil {
		return nil, fmt.Errorf("Windsurf %s invalid JSON", seatPath)
	}
	return m, nil
}

func truncateStr(b []byte, n int) string {
	if len(b) > n {
		b = b[:n]
	}
	return string(b)
}

// parseWindsurfCallback extracts firebaseIdToken (access_token/token) + state.
func parseWindsurfCallback(raw, expectedState string) (string, error) {
	text := strings.TrimSpace(raw)
	query := text
	if i := strings.IndexByte(text, '?'); i >= 0 {
		query = text[i+1:]
	} else if i := strings.IndexByte(text, '#'); i >= 0 {
		query = text[i+1:]
	}
	params := url.Values{}
	for k, vs := range (func() url.Values { q, _ := url.ParseQuery(query); return q })() {
		for _, v := range vs {
			params.Add(k, v)
		}
	}
	pick := func(keys ...string) string {
		for _, k := range keys {
			if v := params.Get(k); v != "" && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	if err := pick("error"); err != "" {
		if desc := pick("error_description"); desc != "" {
			return "", fmt.Errorf("Windsurf auth failed: %s (%s)", err, desc)
		}
		return "", fmt.Errorf("Windsurf auth failed: %s", err)
	}
	token := pick("access_token", "token")
	if token == "" {
		return "", fmt.Errorf("Windsurf callback missing access_token")
	}
	st := pick("state")
	if expectedState != "" && st != "" && st != expectedState {
		return "", fmt.Errorf("Windsurf callback state mismatch")
	}
	return token, nil
}

// windsurfRegisterUser POSTs firebase_id_token → {apiKey, apiServerUrl, name}.
func (c *Client) windsurfRegisterUser(ctx context.Context, b builtinOAuth, firebaseIDToken string) (apiKey, apiServerURL, name string, err error) {
	data, err := c.windsurfSeatRequest(ctx, b.registerApiBaseUrl, b.registerPath, map[string]any{"firebase_id_token": firebaseIDToken})
	if err != nil {
		return "", "", "", err
	}
	apiKey = firstNonEmpty(wsPick(data, "apiKey"), wsPick(data, "api_key"))
	if apiKey == "" {
		return "", "", "", fmt.Errorf("Windsurf RegisterUser missing apiKey")
	}
	apiServerURL = firstNonEmpty(wsPick(data, "apiServerUrl"), wsPick(data, "api_server_url"))
	if apiServerURL == "" {
		apiServerURL = b.defaultApiServerUrl
	}
	name = wsPick(data, "name")
	return apiKey, apiServerURL, name, nil
}

// windsurfUserInfo best-effort: GetOneTimeAuthToken → GetCurrentUser → email/name.
func (c *Client) windsurfUserInfo(ctx context.Context, b builtinOAuth, apiServerURL, firebaseIDToken string) (email, name string) {
	authRes, err := c.windsurfSeatRequest(ctx, apiServerURL, b.oneTimeAuthPath, map[string]any{"firebaseIdToken": firebaseIDToken})
	if err != nil {
		return "", ""
	}
	authToken := firstNonEmpty(wsPick(authRes, "authToken"), wsPick(authRes, "auth_token"))
	if authToken == "" {
		return "", ""
	}
	userRes, err := c.windsurfSeatRequest(ctx, apiServerURL, b.currentUserPath, map[string]any{"authToken": authToken, "includeSubscription": true})
	if err != nil {
		return "", ""
	}
	user := userRes
	if u, ok := userRes["user"].(map[string]any); ok {
		user = u
	}
	return wsPick(user, "email"), wsPick(user, "name")
}

// wsPick reads a trimmed string value from a decoded JSON map.
func wsPick(m map[string]any, key string) string {
	v := m[key]
	switch s := v.(type) {
	case string:
		return strings.TrimSpace(s)
	case nil:
		return ""
	default:
		return ""
	}
}

// windsurfExchange handles paste-token mode and the browser-callback RegisterUser
// flow, then best-effort postExchange for email/name. Mirrors windsurf.js.
func (c *Client) windsurfExchange(ctx context.Context, b builtinOAuth, code, redirectURI string) (port.OAuthLogin, error) {
	trimmed := strings.TrimSpace(code)
	var firebaseIDToken string
	var accessToken string
	var apiServerURL = b.defaultApiServerUrl
	authMethod := "oauth"
	if !strings.Contains(trimmed, "?") && !strings.Contains(trimmed, "access_token=") {
		// Paste-token mode.
		clean := strings.TrimLeft(trimmed, " ")
		if n := strings.Index(clean, " "); n > 0 && (strings.HasPrefix(strings.ToLower(clean), "bearer ")) {
			clean = clean[n+1:]
		}
		authMethod = "imported"
		if strings.HasPrefix(clean, "sk-ws-") {
			return port.OAuthLogin{Tokens: connection.Tokens{AccessToken: clean}, PSD: map[string]any{
				"authMethod": authMethod, "apiServerUrl": apiServerURL, "firebaseIdToken": clean,
			}}, nil
		}
		apiKey, server, _, err := c.windsurfRegisterUser(ctx, b, clean)
		if err != nil {
			return port.OAuthLogin{}, err
		}
		return port.OAuthLogin{Tokens: connection.Tokens{AccessToken: apiKey}, PSD: map[string]any{
			"authMethod": authMethod, "apiServerUrl": server, "firebaseIdToken": clean,
		}}, nil
	}
	var err error
	firebaseIDToken, err = parseWindsurfCallback(trimmed, "")
	if err != nil {
		return port.OAuthLogin{}, err
	}
	apiKey, server, _name, err := c.windsurfRegisterUser(ctx, b, firebaseIDToken)
	if err != nil {
		return port.OAuthLogin{}, err
	}
	accessToken = apiKey
	apiServerURL = server
	l := port.OAuthLogin{Tokens: connection.Tokens{AccessToken: accessToken}, PSD: map[string]any{
		"authMethod": authMethod, "apiServerUrl": apiServerURL, "firebaseIdToken": firebaseIDToken,
	}}
	email, name := c.windsurfUserInfo(ctx, b, apiServerURL, firebaseIDToken)
	l.Email = email
	l.DisplayName = name
	_ = _name
	return l, nil
}

// oauthPlatformEnum mirrors getOAuthPlatformEnum() (linux arm64=4 else 3 for
// this binary's platform).
func oauthPlatformEnum() int {
	if runtime.GOOS == "darwin" {
		if runtime.GOARCH == "arm64" {
			return 2
		}
		return 1
	}
	if runtime.GOOS == "linux" {
		if runtime.GOARCH == "arm64" {
			return 4
		}
		return 3
	}
	if runtime.GOOS == "windows" {
		return 5
	}
	return 0
}

// mapGeminiLogin performs gemini-cli's postExchange: user info email + code
// assist project id (both best-effort / fail-open).
func (c *Client) mapGeminiLogin(ctx context.Context, b builtinOAuth, l port.OAuthLogin) (port.OAuthLogin, error) {
	u := b.userInfoUrl
	if u == "" {
		u = "https://www.googleapis.com/oauth2/v1/userinfo"
	}
	user := c.apiGetFrom(ctx, u+"?alt=json", l.AccessToken)
	if email := stringOf(user["email"]); email != "" {
		l.Email = email
	}
	projectID := c.loadCodeAssistProject(ctx, l.AccessToken)
	if projectID != "" {
		l.ProjectID = projectID
	}
	return l, nil
}

// apiGetFrom GETs a bearer-authenticated URL into a map (fail-open).
func (c *Client) apiGetFrom(ctx context.Context, u, accessToken string) map[string]any {
	m := map[string]any{}
	if accessToken == "" {
		return m
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return m
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return m
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return m
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&m)
	return m
}

// loadCodeAssistProject fetches the cloud code assist project (best-effort).
func (c *Client) loadCodeAssistProject(ctx context.Context, accessToken string) string {
	body := map[string]any{
		"metadata": map[string]any{"ideType": 9, "platform": oauthPlatformEnum(), "pluginType": 2},
		"mode":     1,
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://cloudcode-pa.googleapis.com/v1internal:loadCodeAssist", bytes.NewReader(b))
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var data struct {
		Project any `json:"cloudaicompanionProject"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&data); err != nil {
		return ""
	}
	switch v := data.Project.(type) {
	case string:
		return v
	case map[string]any:
		if id, ok := v["id"].(string); ok {
			return id
		}
	}
	return ""
}

// clineExchangeCode decodes the cline code param (base64-wrapped JSON) and
// falls back to the token exchange endpoint. Mirrors cline.js exchangeToken.
func (c *Client) clineExchangeCode(ctx context.Context, b builtinOAuth, code, redirectURI string) (port.OAuthLogin, error) {
	if dec := decodeClineCode(code); dec != nil {
		return clineLoginFrom(base64Cline{decocode: dec}), nil
	}
	tokenURL := b.tokenUrl
	if tokenURL == "" {
		tokenURL = "https://api.cline.bot/api/v1/auth/token"
	}
	resp, err := c.postJSONRaw(ctx, tokenURL, map[string]any{
		"grant_type": "authorization_code", "code": code,
		"client_type": "extension", "redirect_uri": redirectURI,
	})
	if err != nil {
		return port.OAuthLogin{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		rb, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return port.OAuthLogin{}, fmt.Errorf("Cline token exchange failed: %s", string(rb))
	}
	var body struct {
		Data *struct {
			AccessToken  string `json:"accessToken"`
			RefreshToken string `json:"refreshToken"`
			ExpiresAt    string `json:"expiresAt"`
			UserInfo     *struct {
				Email     string `json:"email"`
				FirstName string `json:"firstName"`
				LastName  string `json:"lastName"`
			} `json:"userInfo"`
		} `json:"data"`
		AccessToken  string `json:"accessToken"`
		RefreshToken string `json:"refreshToken"`
		ExpiresAt    string `json:"expiresAt"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return port.OAuthLogin{}, err
	}
	at, rt, exp := body.AccessToken, body.RefreshToken, body.ExpiresAt
	var email, fn, ln string
	if d := body.Data; d != nil {
		if d.AccessToken != "" {
			at, rt, exp = d.AccessToken, d.RefreshToken, d.ExpiresAt
		}
		if d.UserInfo != nil {
			email, fn, ln = d.UserInfo.Email, d.UserInfo.FirstName, d.UserInfo.LastName
		}
	}
	l := clineLoginFrom(base64Cline{accessToken: at, refreshToken: rt, email: email, firstName: fn, lastName: ln, expiresAt: exp})
	l.APIKey = at
	return l, nil
}

// base64Cline is cline's decoded token object (from the base64 code param or the
// token-exchange endpoint).
type base64Cline struct {
	accessToken  string
	refreshToken string
	email        string
	firstName    string
	lastName     string
	expiresAt    string
	decocode     *base64Cline
}

func clineLoginFrom(t base64Cline) port.OAuthLogin {
	if t.decocode != nil {
		t = *t.decocode
	}
	l := port.OAuthLogin{
		Tokens: connection.Tokens{AccessToken: t.accessToken, RefreshToken: t.refreshToken},
		Email:  t.email,
		PSD: map[string]any{
			"firstName": t.firstName,
			"lastName":  t.lastName,
		},
	}
	if t.expiresAt != "" {
		if tt, err := time.Parse(time.RFC3339, t.expiresAt); err == nil {
			l.ExpiresAt = &tt
		}
	}
	return l
}

// decodeClineCode base64-decodes the cline code param and parses the JSON
// object it wraps; nil on any malformed content.
func decodeClineCode(code string) *base64Cline {
	if code == "" {
		return nil
	}
	b64 := code
	if pad := 4 - len(b64)%4; pad != 4 {
		b64 += strings.Repeat("=", pad)
	}
	decoded, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		// try url encoding
		decoded, err = base64.RawURLEncoding.DecodeString(code)
		if err != nil {
			return nil
		}
	}
	s := string(decoded)
	lastBrace := strings.LastIndex(s, "}")
	if lastBrace == -1 {
		return nil
	}
	var d struct {
		AccessToken  string `json:"accessToken"`
		RefreshToken string `json:"refreshToken"`
		Email        string `json:"email"`
		FirstName    string `json:"firstName"`
		LastName     string `json:"lastName"`
		ExpiresAt    string `json:"expiresAt"`
	}
	if err := json.Unmarshal([]byte(s[:lastBrace+1]), &d); err != nil {
		return nil
	}
	return &base64Cline{accessToken: d.AccessToken, refreshToken: d.RefreshToken, email: d.Email,
		firstName: d.FirstName, lastName: d.LastName, expiresAt: d.ExpiresAt}
}

// postJSONRaw POSTs a JSON body and returns the raw response (for callers that
// need status awareness).
func (c *Client) postJSONRaw(ctx context.Context, endpoint string, body any) (*http.Response, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	return c.HTTP.Do(req)
}

// --- codebuddy (Tencent) browser-device polling flow ---

// codebuddyStartDevice POSTs {stateUrl}?platform=... {} → {code:0, data:{state, authUrl}}.
func (c *Client) codebuddyStartDevice(ctx context.Context, b builtinOAuth) (port.DeviceAuthorization, error) {
	endpoint := b.stateUrl + "?platform=" + url.QueryEscape(b.platform)
	var v struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data *struct {
			State   string `json:"state"`
			AuthURL string `json:"authUrl"`
		} `json:"data"`
	}
	if _, err := c.postJSONHeader(ctx, endpoint, map[string]any{}, &v, codebuddyHeaders(b, true)); err != nil {
		return port.DeviceAuthorization{}, err
	}
	if v.Code != 0 || v.Data == nil || v.Data.State == "" || v.Data.AuthURL == "" {
		msg := v.Msg
		if msg == "" {
			msg = "missing state/authUrl"
		}
		return port.DeviceAuthorization{}, fmt.Errorf("CodeBuddy state error: %s", msg)
	}
	return port.DeviceAuthorization{
		DeviceCode:              v.Data.State,
		VerificationURI:         v.Data.AuthURL,
		VerificationURIComplete: v.Data.AuthURL,
		Interval:                codebuddyInterval(),
		ExpiresIn:               5 * time.Minute,
	}, nil
}

func codebuddyInterval() time.Duration {
	poll := int64(5) // pollInterval 5000ms
	return time.Duration(poll) * time.Second
}

func codebuddyHeaders(b builtinOAuth, start bool) map[string]string {
	h := map[string]string{
		"Accept":             "application/json",
		"User-Agent":         b.userAgent,
		"X-Requested-With":   "XMLHttpRequest",
		"X-No-Authorization": "true",
		"X-No-User-Id":       "true",
		"X-Product":          "SaaS",
	}
	h["X-Domain"] = "copilot.tencent.com"
	if b.platform == "ide" {
		h["X-Domain"] = "www.codebuddy.ai"
	}
	if start {
		h["Content-Type"] = "application/json"
	} else {
		h["X-No-Enterprise-Id"] = "true"
		h["X-No-Department-Info"] = "true"
	}
	return h
}

// codebuddyPollFlow GETs {tokenUrl}?state=... until code 0.
func (c *Client) codebuddyPollFlow(ctx context.Context, b builtinOAuth, deviceCode string) (port.OAuthLogin, error) {
	endpoint := b.tokenUrl + "?state=" + url.QueryEscape(deviceCode)
	var v struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data *struct {
			AccessToken  string `json:"accessToken"`
			RefreshToken string `json:"refreshToken"`
			ExpiresIn    int64  `json:"expiresIn"`
		} `json:"data"`
	}
	status, err := c.getJSONHeader(ctx, endpoint, &v, codebuddyHeaders(b, false))
	if err != nil {
		return port.OAuthLogin{}, err
	}
	if status != http.StatusOK {
		return port.OAuthLogin{}, fmt.Errorf("request_failed")
	}
	if v.Code == 11217 {
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	}
	if v.Code == 0 && v.Data != nil && v.Data.AccessToken != "" {
		l := port.OAuthLogin{Tokens: connection.Tokens{AccessToken: v.Data.AccessToken, RefreshToken: v.Data.RefreshToken}}
		if v.Data.ExpiresIn <= 0 {
			v.Data.ExpiresIn = 86400
		}
		e := c.Now().Add(time.Duration(v.Data.ExpiresIn) * time.Second)
		l.ExpiresAt = &e
		return l, nil
	}
	msg := v.Msg
	if msg == "" {
		msg = "unknown_error"
	}
	return port.OAuthLogin{}, fmt.Errorf("%s", msg)
}

// --- opendesign device flow (runtime key + control key + workspace) ---

func (c *Client) opendesignStartDevice(ctx context.Context, b builtinOAuth) (port.DeviceAuthorization, error) {
	var v map[string]any
	status, err := c.postOpendesign(ctx, b, b.apiBaseUrl+"/cli/device-authorizations", map[string]any{
		"cliVersion": "9router", "host": "9router", "profile": "prod",
	}, &v)
	if err != nil {
		return port.DeviceAuthorization{}, err
	}
	if status == 0 {
		return port.DeviceAuthorization{}, fmt.Errorf("OpenDesign sign-in failed")
	}
	if status < 200 || status >= 300 {
		return port.DeviceAuthorization{}, fmt.Errorf("OpenDesign sign-in failed (HTTP %d)", status)
	}
	deviceID := odText(v["deviceId"])
	deviceSecret := odText(v["deviceSecret"])
	activationURL := odText(v["activationUrl"])
	if deviceID == "" || deviceSecret == "" || activationURL == "" {
		return port.DeviceAuthorization{}, fmt.Errorf("OpenDesign sign-in response is missing device credentials")
	}
	exp := odSecondsUntil(odText(v["expiresAt"]))
	if exp <= 0 {
		exp = 600
	}
	interval := floatVal(v["pollIntervalSeconds"])
	if interval <= 0 {
		interval = 2
	}
	return port.DeviceAuthorization{
		DeviceCode:              deviceID,
		UserCode:                odText(v["userCode"]),
		VerificationURI:         activationURL,
		VerificationURIComplete: activationURL,
		ExpiresIn:               time.Duration(exp) * time.Second,
		Interval:                time.Duration(interval) * time.Second,
		Internal:                map[string]any{"opendesignDeviceSecret": deviceSecret},
	}, nil
}

// postOpendesign posts JSON with the OpenDesign UA + retry on transient 5xx.
func (c *Client) postOpendesign(ctx context.Context, b builtinOAuth, endpoint string, body map[string]any, out *map[string]any) (int, error) {
	var status int
	for attempt := 0; ; attempt++ {
		s, err := c.postJSONHeader(ctx, endpoint, body, out, map[string]string{
			"Accept": "application/json", "Content-Type": "application/json", "User-Agent": b.userAgent,
		})
		if err != nil {
			if attempt+1 >= 3 {
				return 0, err
			}
			continue
		}
		status = s
		if odTransient(status) && attempt+1 < 3 {
			continue
		}
		return status, nil
	}
}

func odTransient(status int) bool {
	switch status {
	case 502, 503, 504, 520, 521, 522, 523, 524:
		return true
	}
	return false
}

func odText(v any) string {
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func odSecondsUntil(iso string) int64 {
	if iso == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		return 0
	}
	return int64(time.Until(t).Seconds())
}

func floatVal(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int64:
		return float64(x)
	case int:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	}
	return 0
}

// opendesignPollFlow POSTs device token; on approve (runtime key) it resolves the
// control-key workspace id (best-effort postExchange).
func (c *Client) opendesignPollFlow(ctx context.Context, b builtinOAuth, deviceCode string, extra map[string]any) (port.OAuthLogin, error) {
	secret, _ := extra["opendesignDeviceSecret"].(string)
	if secret == "" {
		return port.OAuthLogin{}, fmt.Errorf("missing_device_secret")
	}
	var v map[string]any
	status, err := c.postOpendesign(ctx, b, b.apiBaseUrl+"/cli/device-authorizations/"+url.PathEscape(deviceCode)+"/token", map[string]any{"deviceSecret": secret}, &v)
	if err != nil {
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	}
	st := strings.ToLower(odText(v["status"]))
	controlKey := odText(v["controlKey"])
	runtimeKey := odText(v["runtimeKey"])
	if runtimeKey == "" {
		runtimeKey = odText(v["apiKey"])
	}
	if runtimeKey == "" {
		runtimeKey = odText(v["api_key"])
	}
	if runtimeKey == "" {
		runtimeKey = odText(v["access_token"])
	}
	if runtimeKey == "" && odText(v["accessToken"]) != "" {
		runtimeKey = odText(v["accessToken"])
	}
	if status >= 200 && status < 300 && runtimeKey != "" {
		l := port.OAuthLogin{Tokens: connection.Tokens{AccessToken: runtimeKey}}
		psd := map[string]any{"authMethod": "oauth"}
		if controlKey != "" {
			psd["opendesignControlKey"] = controlKey
			if ws := c.opendesignWorkspace(ctx, b, controlKey); ws != "" {
				psd["opendesignWorkspaceId"] = ws
			}
		}
		if em := odText(v["user"]); em != "" {
			var usr map[string]any
			if json.Unmarshal([]byte(em), &usr) == nil {
				if e := odText(usr["email"]); e != "" {
					l.Email = e
				}
			}
		}
		l.PSD = psd
		return l, nil
	}
	if status >= 200 && status < 300 && controlKey != "" {
		return port.OAuthLogin{}, fmt.Errorf("no_runtime_key")
	}
	if status == 401 || status == 404 || status == 410 || odDenied(st) {
		if st == "denied" || st == "rejected" {
			return port.OAuthLogin{}, fmt.Errorf("access_denied")
		}
		return port.OAuthLogin{}, fmt.Errorf("expired_token")
	}
	return port.OAuthLogin{}, port.ErrAuthorizationPending
}

func odDenied(st string) bool {
	switch st {
	case "expired", "canceled", "cancelled", "denied", "rejected":
		return true
	}
	return false
}

// opendesignWorkspace resolves the workspace id from the control key.
func (c *Client) opendesignWorkspace(ctx context.Context, b builtinOAuth, controlKey string) string {
	hdr := map[string]string{"Authorization": "Bearer " + controlKey, "Accept": "application/json", "Content-Type": "application/json", "User-Agent": b.userAgent}
	var cur map[string]any
	if s, err := c.getJSONHeader(ctx, b.apiBaseUrl+"/workspaces/current", &cur, hdr); err == nil && s >= 200 && s < 300 {
		if id := odText(cur["activeWorkspaceId"]); id != "" {
			return id
		}
		if id := odText(cur["workspaceId"]); id != "" {
			return id
		}
	}
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if s, err := c.getJSONHeader(ctx, b.apiBaseUrl+"/workspaces", &list, hdr); err == nil && s >= 200 && s < 300 {
		var ids []string
		for _, it := range list.Items {
			if id := odText(it["workspaceId"]); id != "" {
				ids = append(ids, id)
			}
		}
		if len(ids) == 1 {
			return ids[0]
		}
	}
	return ""
}

// --- qoder device flow (PKCE + nonce + machine_id) ---

// qoderStartDevice generates PKCE + nonce + machine id; the state/verifier stay in Internal.
func (c *Client) qoderStartDevice(ctx context.Context, b builtinOAuth) (port.DeviceAuthorization, error) {
	verifier, challenge := pkcePair()
	nonce := randomUUID()
	machineID := randomUUID()
	verifURL := b.loginUrl + "?challenge=" + url.QueryEscape(challenge) +
		"&challenge_method=S256&machine_id=" + url.QueryEscape(machineID) + "&nonce=" + url.QueryEscape(nonce)
	return port.DeviceAuthorization{
		DeviceCode:              nonce,
		UserCode:                strings.ToUpper(truncStr(nonce, 8)),
		VerificationURI:         b.loginUrl,
		VerificationURIComplete: verifURL,
		ExpiresIn:               5 * time.Minute,
		Interval:                2 * time.Second,
		Internal: map[string]any{
			"qoderNonce": nonce, "qoderVerifier": verifier, "qoderMachineId": machineID,
		},
	}, nil
}

func truncStr(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// qoderPollFlow GETs deviceToken?nonce&verifier; maps 202/404 to pending; then
// fetches user info best-effort.
func (c *Client) qoderPollFlow(ctx context.Context, b builtinOAuth, deviceCode string, extra map[string]any) (port.OAuthLogin, error) {
	nonce := deviceCode
	if v, _ := extra["qoderNonce"].(string); v != "" {
		nonce = v
	}
	verifier, _ := extra["qoderVerifier"].(string)
	machineID, _ := extra["qoderMachineId"].(string)
	if nonce == "" || verifier == "" {
		return port.OAuthLogin{}, fmt.Errorf("invalid_request: Missing nonce/verifier")
	}
	endpoint := b.deviceTokenUrl + "?nonce=" + url.QueryEscape(nonce) + "&verifier=" + url.QueryEscape(verifier) + "&challenge_method=S256"
	var v map[string]any
	status, err := c.getJSONHeader(ctx, endpoint, &v, map[string]string{"Accept": "application/json", "User-Agent": "Go-http-client/2.0"})
	if status == 0 && err != nil { // network failure: the next poll retries
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	}
	if status == 202 || status == 404 {
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	}
	if status < 200 || status >= 300 {
		msg := fmt.Sprintf("Qoder device token poll failed: HTTP %d", status)
		if m := odText(v["message"]); m != "" {
			msg = "Qoder device token poll failed: " + m
		}
		return port.OAuthLogin{}, fmt.Errorf("%s", msg)
	}
	if err != nil {
		return port.OAuthLogin{}, fmt.Errorf("Qoder device token poll: invalid JSON response")
	}
	token := odText(v["token"])
	if token == "" {
		return port.OAuthLogin{}, fmt.Errorf("Qoder device token poll returned 200 but no token")
	}
	expireMs := qoderExpire(v["expires_at"], v["expires_in"])
	remaining := int64((expireMs - float64(time.Now().UnixMilli())) / 1000)
	if remaining < 24*60*60 {
		remaining = 24 * 60 * 60
	}
	user := c.qoderUserInfo(ctx, b, token)
	uid := odText(v["user_id"])
	email := user["email"]
	if email == "" && uid != "" {
		email = "qoder-user-" + uid
	}
	psd := map[string]any{"authMethod": "device", "userId": uid, "machineId": machineID}
	if org := user["organizationId"]; org != "" {
		psd["organizationId"] = org
	}
	l := port.OAuthLogin{Tokens: connection.Tokens{AccessToken: token, RefreshToken: odText(v["refresh_token"])}, Email: email}
	if user["name"] != "" {
		l.DisplayName = user["name"]
	}
	if remaining >= 0 {
		e := c.Now().Add(time.Duration(remaining) * time.Second)
		l.ExpiresAt = &e
	}
	l.PSD = psd
	return l, nil
}

func qoderExpire(expiresAt, expiresIn any) float64 {
	if n, ok := expiresAt.(float64); ok && n > 0 {
		return n
	}
	if s, ok := expiresAt.(string); ok {
		s = strings.TrimSpace(s)
		if s != "" {
			if isDigits(s) {
				if ms, err := strconv.ParseFloat(s, 64); err == nil && ms > 0 {
					return ms
				}
			}
			if t, err := time.Parse(time.RFC3339, s); err == nil {
				return float64(t.UnixMilli())
			}
		}
	}
	if n, ok := expiresIn.(float64); ok && n >= 0 {
		return float64(time.Now().UnixMilli()) + n*1000
	}
	return float64(time.Now().UnixMilli()) + 30*24*60*60*1000
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (c *Client) qoderUserInfo(ctx context.Context, b builtinOAuth, token string) map[string]string {
	out := map[string]string{}
	var v map[string]any
	status, err := c.getJSONHeader(ctx, b.userInfoUrl, &v, map[string]string{
		"Authorization": "Bearer " + token, "Accept": "application/json", "User-Agent": "Go-http-client/2.0",
	})
	if err != nil || status >= 400 {
		return out
	}
	out["name"] = firstNonEmpty(odText(v["name"]), odText(v["username"]))
	out["email"] = odText(v["email"])
	out["organizationId"] = odText(v["organization_id"])
	return out
}

func randomUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func (c *Client) postJSONHeader(ctx context.Context, endpoint string, body any, out any, headers map[string]string) (int, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	rb, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	_ = resp
	if out != nil && len(rb) > 0 {
		if jerr := json.Unmarshal(rb, out); jerr != nil {
			return resp.StatusCode, fmt.Errorf("unexpected response from %s (%d)", endpoint, resp.StatusCode)
		}
	}
	return resp.StatusCode, nil
}

func (c *Client) getJSONHeader(ctx context.Context, endpoint string, out any, headers map[string]string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	rb, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if out != nil && len(rb) > 0 {
		if jerr := json.Unmarshal(rb, out); jerr != nil {
			return resp.StatusCode, fmt.Errorf("unexpected response from %s (%d)", endpoint, resp.StatusCode)
		}
	}
	return resp.StatusCode, nil
}

// --- kiro (AWS SSO OIDC device flow with client registration) ---

var awsRegionPattern = regexp.MustCompile(`^[a-z]{2}-[a-z]+-\d{1,2}$`)

func assertValidAwsRegion(region string) error {
	if !awsRegionPattern.MatchString(region) {
		return errors.New("Invalid region")
	}
	return nil
}

// kiroStartDevice registers an OIDC client then requests a device authorization
// (mirror requestDeviceCode). Stores the registered client creds + region in
// Internal so the poll/token exchange can use them. Region SSRF-guarded.
func (c *Client) kiroStartDevice(ctx context.Context, b builtinOAuth, o *catalog.OAuthConfig) (port.DeviceAuthorization, error) {
	opts := map[string]string{}
	if o != nil && o.ExtraAuthParams != nil {
		opts = o.ExtraAuthParams
	}
	region := firstNonEmpty(strings.TrimSpace(opts["region"]), "us-east-1")
	authMethod := "builder-id"
	if opts["authMethod"] == "idc" {
		authMethod = "idc"
	}
	if err := assertValidAwsRegion(region); err != nil {
		return port.DeviceAuthorization{}, err
	}
	startURL := firstNonEmpty(strings.TrimSpace(opts["startUrl"]), b.startUrl)
	registerURL := "https://oidc." + region + ".amazonaws.com/client/register"
	deviceAuthURL := "https://oidc." + region + ".amazonaws.com/device_authorization"

	// Step 1: register client.
	var clientInfo struct {
		ClientID     string `json:"clientId"`
		ClientSecret string `json:"clientSecret"`
	}
	status, err := c.postJSONHeader(ctx, registerURL, map[string]any{
		"clientName": b.clientName, "clientType": b.clientType, "scopes": toStrs(b.scopes),
		"grantTypes": toStrs(b.grantTypes), "issuerUrl": b.issuerUrl,
	}, &clientInfo, jsonHeaders())
	if err != nil {
		return port.DeviceAuthorization{}, fmt.Errorf("Client registration failed: %w", err)
	}
	if status < 200 || status >= 300 || clientInfo.ClientID == "" {
		return port.DeviceAuthorization{}, fmt.Errorf("Client registration failed (HTTP %d)", status)
	}

	// Step 2: device authorization.
	var deviceData struct {
		DeviceCode              string `json:"deviceCode"`
		UserCode                string `json:"userCode"`
		VerificationURI         string `json:"verificationUri"`
		VerificationURIComplete string `json:"verificationUriComplete"`
		ExpiresIn               int64  `json:"expiresIn"`
		Interval                int64  `json:"interval"`
	}
	status, err = c.postJSONHeader(ctx, deviceAuthURL, map[string]any{
		"clientId": clientInfo.ClientID, "clientSecret": clientInfo.ClientSecret, "startUrl": startURL,
	}, &deviceData, jsonHeaders())
	if err != nil {
		return port.DeviceAuthorization{}, fmt.Errorf("Device authorization failed: %w", err)
	}
	if status < 200 || status >= 300 || deviceData.DeviceCode == "" {
		return port.DeviceAuthorization{}, fmt.Errorf("Device authorization failed (HTTP %d)", status)
	}
	interval := deviceData.Interval
	if interval <= 0 {
		interval = 5
	}
	return port.DeviceAuthorization{
		DeviceCode:              deviceData.DeviceCode,
		UserCode:                deviceData.UserCode,
		VerificationURI:         deviceData.VerificationURI,
		VerificationURIComplete: deviceData.VerificationURIComplete,
		ExpiresIn:               time.Duration(deviceData.ExpiresIn) * time.Second,
		Interval:                time.Duration(interval) * time.Second,
		Internal: map[string]any{
			"kiroClientId": clientInfo.ClientID, "kiroClientSecret": clientInfo.ClientSecret,
			"kiroRegion": region, "kiroStartUrl": startURL, "kiroAuthMethod": authMethod,
		},
	}, nil
}

func toStrs(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func jsonHeaders() map[string]string {
	return map[string]string{"Content-Type": "application/json", "Accept": "application/json"}
}

// kiroPollFlow POSTs the device-code token exchange to the region OIDC token
// URL using the registered client creds held in Internal.
func (c *Client) kiroPollFlow(ctx context.Context, b builtinOAuth, deviceCode string, extra map[string]any) (port.OAuthLogin, error) {
	region := strOrDefault(extra["kiroRegion"], "us-east-1")
	if err := assertValidAwsRegion(region); err != nil {
		return port.OAuthLogin{}, err
	}
	clientID := strOrDefault(extra["kiroClientId"], "")
	clientSecret := strOrDefault(extra["kiroClientSecret"], "")
	tokenURL := "https://oidc." + region + ".amazonaws.com/token"
	var v struct {
		AccessToken  string `json:"accessToken"`
		RefreshToken string `json:"refreshToken"`
		ExpiresIn    int64  `json:"expiresIn"`
		ProfileArn   string `json:"profileArn"`
		Error        string `json:"error"`
		Description  string `json:"error_description"`
		Message      string `json:"message"`
	}
	status, err := c.postJSONHeader(ctx, tokenURL, map[string]any{
		"clientId": clientID, "clientSecret": clientSecret, "deviceCode": deviceCode,
		"grantType": "urn:ietf:params:oauth:grant-type:device_code",
	}, &v, jsonHeaders())
	if err != nil {
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	}
	if v.AccessToken != "" && status >= 200 && status < 300 {
		psd := map[string]any{
			"profileArn": v.ProfileArn, "clientId": clientID, "clientSecret": clientSecret,
			"region": region, "authMethod": strOrDefault(extra["kiroAuthMethod"], "builder-id"), "startUrl": strOrDefault(extra["kiroStartUrl"], ""),
		}
		var email string
		if c != nil {
			email = extractEmailFromJWT(v.AccessToken)
		}
		exp := time.Duration(v.ExpiresIn) * time.Second
		l := port.OAuthLogin{
			Tokens: connection.Tokens{AccessToken: v.AccessToken, RefreshToken: v.RefreshToken},
			Email:  email, PSD: psd,
		}
		if v.ExpiresIn > 0 {
			e := c.Now().Add(exp)
			l.ExpiresAt = &e
		}
		return l, nil
	}
	errDesc := firstNonEmpty(v.Description, v.Message)
	switch v.Error {
	case "", "authorization_pending":
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	case "slow_down":
		return port.OAuthLogin{}, port.ErrSlowDown
	default:
		return port.OAuthLogin{}, fmt.Errorf("kiro token: %s %s", v.Error, errDesc)
	}
}

func strOrDefault(v any, def string) string {
	if s, ok := v.(string); ok && s != "" {
		return s
	}
	return def
}

// extractEmailFromJWT pulls the (best-effort) email claim out of a kiro access
// token JWT; empty when absent or malformed (mirror extractEmailFromAccessToken).
func extractEmailFromJWT(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		payload, _ = base64.StdEncoding.DecodeString(parts[1])
	}
	if payload == nil {
		return ""
	}
	var claims struct {
		Email string `json:"email"`
	}
	if json.Unmarshal(payload, &claims) != nil {
		return ""
	}
	return claims.Email
}

// --- google-ai-plan (Google auth-code + DPoP + OIDC id_token) ---

func (c *Client) gapSet(state, nonce string) {
	c.gapMu.Lock()
	defer c.gapMu.Unlock()
	if c.gapNonce == nil {
		c.gapNonce = map[string]string{}
	}
	c.gapNonce[state] = nonce
}

func (c *Client) gapTake(state string) string {
	c.gapMu.Lock()
	defer c.gapMu.Unlock()
	n := c.gapNonce[state]
	delete(c.gapNonce, state)
	return n
}

// googleAIPlanExchange exchanges an auth code with a fresh P-256 DPoP device
// key, verifies the OIDC id_token claims + nonce, checks the quota scope, then
// maps the token response (mirror googleAiPlan.exchangeToken).
func (c *Client) googleAIPlanExchange(ctx context.Context, b builtinOAuth, code, redirectURI, verifier, state string) (port.OAuthLogin, error) {
	jwk, key, err := generateDpopKey()
	if err != nil {
		return port.OAuthLogin{}, err
	}
	proof, err := dpopProof(jwk, b.tokenUrl, sha256Base64Url(code), c.Now().Unix(), "")
	if err != nil {
		return port.OAuthLogin{}, err
	}
	var tr tokenResponse
	form := url.Values{
		"grant_type": {"authorization_code"}, "client_id": {b.clientId}, "client_secret": {b.clientSecret},
		"code": {code}, "code_verifier": {verifier}, "redirect_uri": {redirectURI},
	}
	var resp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		Scope        string `json:"scope"`
		IDToken      string `json:"id_token"`
	}
	status, err := c.postFormWithDPoP(ctx, b.tokenUrl, form, proof, &resp)
	_ = tr
	if err != nil {
		return port.OAuthLogin{}, err
	}
	if status < 200 || status >= 300 || resp.AccessToken == "" {
		return port.OAuthLogin{}, fmt.Errorf("Google sign-in failed (HTTP %d)", status)
	}
	if resp.IDToken == "" {
		return port.OAuthLogin{}, fmt.Errorf("Google didn't return the expected tokens. Sign in again.")
	}
	nonce := c.gapTake(state)
	email, err := c.verifyGoogleAIPlanIDToken(resp.IDToken, b.clientId, nonce)
	if err != nil {
		return port.OAuthLogin{}, err
	}
	if resp.RefreshToken == "" {
		return port.OAuthLogin{}, fmt.Errorf("Google didn't return a refresh token. Sign in again and approve access.")
	}
	hasQuota := false
	for _, s := range strings.Fields(resp.Scope) {
		if s == "https://www.googleapis.com/auth/generative-language.peruserquota" {
			hasQuota = true
			break
		}
	}
	if !hasQuota {
		return port.OAuthLogin{}, fmt.Errorf("Google didn't grant access to your Google AI plan. Sign in again and approve access.")
	}
	// Refresh once right away so a bad key fails now (mirror refreshGoogleAiPlanToken).
	if ok, _ := c.refreshGoogleAiPlanOnce(ctx, b, resp.RefreshToken, jwk, key); !ok {
		return port.OAuthLogin{}, fmt.Errorf("Google sign-in check failed (token refresh). Sign in again.")
	}
	return port.OAuthLogin{
		Tokens: connection.Tokens{AccessToken: resp.AccessToken, RefreshToken: resp.RefreshToken},
		Scope:  resp.Scope,
		Email:  email,
		PSD:    map[string]any{"dpopJwk": jwk},
	}, nil
}

// verifyGoogleAIPlanIDToken checks OIDC claims carried over TLS (no sig verify),
// mirroring verifyIdToken.
func (c *Client) verifyGoogleAIPlanIDToken(idToken, clientId, nonce string) (string, error) {
	parts := strings.Split(idToken, ".")
	if len(parts) < 2 {
		return "", fmt.Errorf("Google returned an unexpected identity. Sign in again.")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", fmt.Errorf("Google returned an unexpected identity. Sign in again.")
	}
	var claims struct {
		Iss   string `json:"iss"`
		Aud   string `json:"aud"`
		Exp   int64  `json:"exp"`
		Nonce string `json:"nonce"`
		Sub   string `json:"sub"`
		Email string `json:"email"`
	}
	if json.Unmarshal(payload, &claims) != nil {
		return "", fmt.Errorf("Google returned an unexpected identity. Sign in again.")
	}
	if (claims.Iss != "https://accounts.google.com" && claims.Iss != "accounts.google.com") ||
		claims.Aud != clientId || claims.Sub == "" || claims.Exp+60 < c.Now().Unix() || claims.Nonce != nonce {
		return "", fmt.Errorf("Google returned an unexpected identity. Sign in again.")
	}
	return claims.Email, nil
}

// postFormWithDPoP posts a form body with a DPoP header.
func (c *Client) postFormWithDPoP(ctx context.Context, endpoint string, form url.Values, proof string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("DPoP", proof)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	rb, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if out != nil && len(rb) > 0 {
		_ = json.Unmarshal(rb, out)
	}
	return resp.StatusCode, nil
}

// refreshGoogleAiPlanOnce performs one DPoP refresh retrying on nonce/clock skew.
func (c *Client) refreshGoogleAiPlanOnce(ctx context.Context, b builtinOAuth, refreshToken string, jwk map[string]any, _ *ecdsa.PrivateKey) (bool, error) {
	nonce := ""
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		proof, err := dpopProof(jwk, b.tokenUrl, randomJti(), c.Now().Unix(), nonce)
		if err != nil {
			return false, err
		}
		var out struct {
			AccessToken string `json:"access_token"`
			Error       string `json:"error"`
		}
		form := url.Values{"grant_type": {"refresh_token"}, "client_id": {b.clientId}, "client_secret": {b.clientSecret}, "refresh_token": {refreshToken}}
		status, err := c.postFormWithDPoP(ctx, b.tokenUrl, form, proof, &out)
		if err != nil {
			return false, err
		}
		if status >= 200 && status < 300 && out.AccessToken != "" {
			return true, nil
		}
		if status == 400 && out.Error == "invalid_grant" {
			return false, nil
		}
		lastErr = fmt.Errorf("refresh failed (%d %s)", status, out.Error)
	}
	return false, lastErr
}

// --- trae (ByteDance marscode) browser OAuth ---

// traeTakeVerifier not needed; machine/device context is stable per login.
type traeDeviceContext struct {
	pluginVersion string
	machineID     string
	deviceID      string
	xDeviceBrand  string
	xDeviceType   string
	xOSVersion    string
	xEnv          string
	xAppVersion   string
	xAppType      string
}

func buildTraeDeviceContext(b builtinOAuth) traeDeviceContext {
	return traeDeviceContext{
		pluginVersion: b.defaultPluginVersion,
		machineID:     randomUUID(),
		deviceID:      b.defaultDeviceId,
		xDeviceBrand:  "unknown",
		xDeviceType:   "unknown",
		xOSVersion:    "unknown",
		xEnv:          "",
		xAppVersion:   b.defaultAppVersion,
		xAppType:      b.defaultAppType,
	}
}

// traeAuthorizeURL fetches GetLoginGuidance to resolve the login host, then
// builds the browser verification URL (mirror prepareConfig + buildAuthUrl).
func (c *Client) traeAuthorizeURL(ctx context.Context, b builtinOAuth, redirectURI, state string) (string, error) {
	traceID := randomUUID() // Trae rejects ids of another shape
	loginHost, err := c.traeLoginGuidance(ctx, b, traceID)
	if err != nil {
		return "", err
	}
	ctxInfo := buildTraeDeviceContext(b)
	base := loginHost
	if !strings.HasPrefix(base, "http") {
		base = "https://" + strings.TrimLeft(base, "/")
	}
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	u.Path = b.authorizationPath
	q := u.Query()
	q.Set("login_version", "1")
	q.Set("auth_from", "trae")
	q.Set("login_channel", "native_ide")
	q.Set("plugin_version", ctxInfo.pluginVersion)
	q.Set("auth_type", "local")
	q.Set("client_id", b.clientId)
	q.Set("redirect", "0")
	q.Set("login_trace_id", traceID)
	q.Set("auth_callback_url", redirectURI)
	q.Set("machine_id", ctxInfo.machineID)
	q.Set("device_id", ctxInfo.deviceID)
	q.Set("x_device_id", ctxInfo.deviceID)
	q.Set("x_machine_id", ctxInfo.machineID)
	q.Set("x_device_brand", ctxInfo.xDeviceBrand)
	q.Set("x_device_type", ctxInfo.xDeviceType)
	q.Set("x_os_version", ctxInfo.xOSVersion)
	q.Set("x_env", ctxInfo.xEnv)
	q.Set("x_app_version", ctxInfo.xAppVersion)
	q.Set("x_app_type", ctxInfo.xAppType)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (c *Client) traeLoginGuidance(ctx context.Context, b builtinOAuth, loginTraceID string) (string, error) {
	body := map[string]string{"loginTraceID": loginTraceID, "login_trace_id": loginTraceID}
	lastErr := "no successful response"
	for _, url := range b.loginGuidanceUrls {
		var v map[string]any
		status, err := c.postJSONHeader(ctx, url, body, &v, map[string]string{
			"Accept": "application/json", "Content-Type": "application/json", "User-Agent": b.userAgent,
		})
		if err != nil {
			lastErr = url + " " + err.Error()
			continue
		}
		if status < 200 || status >= 300 {
			lastErr = fmt.Sprintf("%s HTTP %d", url, status)
			continue
		}
		if loginHost := jsonPath(v, "Result.LoginHost", "Result.loginHost", "Result.LoginURL", "result.loginHost", "data.Result.LoginHost", "data.loginHost", "LoginHost", "loginHost"); loginHost != "" {
			return loginHost, nil
		}
		lastErr = url + " missing LoginHost"
	}
	return "", fmt.Errorf("Trae GetLoginGuidance failed: %s", lastErr)
}

// jsonPath returns the first non-empty string at any of the given dotted paths.
func jsonPath(v map[string]any, paths ...string) string {
	for _, p := range paths {
		if s := walkPath(v, strings.Split(p, ".")); s != "" {
			return s
		}
	}
	return ""
}

func walkPath(v any, parts []string) string {
	if len(parts) == 0 {
		switch s := v.(type) {
		case string:
			return s
		case float64:
			return strconv.FormatFloat(s, 'f', -1, 64)
		}
		return ""
	}
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	return walkPath(m[parts[0]], parts[1:])
}

// traeExchange handles paste-token mode and callback-exchange mode. When the
// pasted value is a bare Cloud-IDE-JWT it is used directly; a callback URL is
// parsed for refreshToken then exchanged via ExchangeToken.
func (c *Client) traeExchange(ctx context.Context, b builtinOAuth, code string) (port.OAuthLogin, error) {
	trimmed := strings.TrimSpace(code)
	looksCallback := strings.ContainsAny(trimmed, "?&=") &&
		(strings.Contains(trimmed, "refreshToken") || strings.Contains(trimmed, "refresh_token"))
	if !looksCallback {
		clean := strings.TrimSpace(regexp.MustCompile(`^(Cloud-IDE-JWT|Bearer)\s+`).ReplaceAllString(trimmed, ""))
		exp := c.Now().Add(time.Duration(b.tokenLifetimeDays*24) * time.Hour)
		l := port.OAuthLogin{Tokens: connection.Tokens{AccessToken: clean}}
		l.ExpiresAt = &exp
		l.PSD = map[string]any{"authMethod": "imported", "aiRegion": "US-East", "region": "US-East", "tenant": "marscode", "scope": "marscode-us", "webId": "", "bizUserId": "", "userUniqueId": "", "appLanguage": "en", "appVersion": b.defaultAppVersion, "userRegion": "US", "userIdentity": "Free"}
		return l, nil
	}
	refreshToken, cloudideToken := parseTraeCallback(trimmed)
	return c.traeExchangeToken(ctx, b, refreshToken, cloudideToken)
}

func parseTraeCallback(raw string) (string, string) {
	text := strings.TrimSpace(raw)
	queryStr := text
	if i := strings.Index(text, "?"); i >= 0 {
		queryStr = text[i+1:]
	}
	if strings.HasPrefix(queryStr, "#") {
		queryStr = queryStr[1:]
	}
	vals, _ := url.ParseQuery(queryStr)
	pick := func(keys ...string) string {
		for _, k := range keys {
			if v := vals.Get(k); v != "" {
				return v
			}
		}
		return ""
	}
	return pick("refreshToken", "refresh_token", "RefreshToken"), pick("x-cloudide-token", "xCloudideToken", "accessToken", "access_token", "token")
}

func (c *Client) traeExchangeToken(ctx context.Context, b builtinOAuth, refreshToken, cloudideToken string) (port.OAuthLogin, error) {
	body := map[string]any{
		"ClientID": b.clientId, "RefreshToken": refreshToken, "ClientSecret": b.clientSecret, "UserID": "",
	}
	var lastErr error
	for _, origin := range b.apiOrigins {
		url := strings.TrimSuffix(origin, "/") + b.exchangeTokenPath
		hdr := map[string]string{"Accept": "application/json", "Content-Type": "application/json", "User-Agent": b.userAgent}
		if cloudideToken != "" {
			hdr["x-cloudide-token"] = cloudideToken
		}
		var v map[string]any
		status, err := c.postJSONHeader(ctx, url, body, &v, hdr)
		if err != nil {
			lastErr = err
			continue
		}
		if status < 200 || status >= 300 {
			lastErr = fmt.Errorf("%s HTTP %d", url, status)
			continue
		}
		accessToken := jsonPath(v, "Result.AccessToken", "Result.accessToken", "result.access_token", "accessToken")
		if accessToken == "" {
			lastErr = fmt.Errorf("%s %s", url, jsonPath(v, "message", "msg", "error", "Result.Message"))
			continue
		}
		newRefresh := firstNonEmpty(jsonPath(v, "Result.RefreshToken", "result.refresh_token", "refreshToken"), refreshToken)
		var expiresIn time.Duration
		if at := jsonPath(v, "Result.ExpiresAt", "Result.expiresAt", "result.expires_at", "expiresAt"); at != "" {
			secs := traeExpiresSeconds(at)
			if secs > 60 {
				expiresIn = time.Duration(secs) * time.Second
			}
		}
		if expiresIn <= 0 {
			expiresIn = time.Duration(b.tokenLifetimeDays*24) * time.Hour
		}
		ui := c.traeUserInfo(ctx, b, accessToken)
		aiRegion := firstNonEmpty(ui["aiRegion"], "US-East")
		exp := c.Now().Add(expiresIn)
		l := port.OAuthLogin{
			Tokens:      connection.Tokens{AccessToken: accessToken, RefreshToken: newRefresh},
			Email:       ui["email"],
			DisplayName: ui["name"],
			Scope:       traeScopeForRegion(aiRegion),
			PSD: map[string]any{
				"authMethod": "oauth", "aiRegion": aiRegion, "region": firstNonEmpty(ui["region"], aiRegion),
				"tenant": firstNonEmpty(ui["tenant"], "marscode"), "userId": ui["userId"], "scope": traeScopeForRegion(aiRegion),
				"webId": "", "bizUserId": "", "userUniqueId": "", "appLanguage": "en", "appVersion": b.defaultAppVersion,
				"userRegion": traeUserRegion(aiRegion), "userIdentity": "Free",
			},
		}
		l.ExpiresAt = &exp
		return l, nil
	}
	return port.OAuthLogin{}, fmt.Errorf("Trae ExchangeToken failed: %v", lastErr)
}

func traeExpiresSeconds(s string) int64 {
	// Absolute epoch-seconds or date string.
	if secs, err := strconv.ParseInt(s, 10, 64); err == nil {
		return secs - time.Now().Unix()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return int64(t.Sub(time.Now()).Seconds())
	}
	return 0
}

func traeScopeForRegion(aiRegion string) string {
	r := strings.ToLower(aiRegion)
	if r == "sg" || strings.Contains(r, "singapore") {
		return "marscode-sg"
	}
	if r == "cn" || strings.Contains(r, "cn") || strings.Contains(r, "china") {
		return "marscode-cn"
	}
	return "marscode-us"
}

func traeUserRegion(aiRegion string) string {
	if aiRegion == "SG" {
		return "SG"
	}
	return "US"
}

func (c *Client) traeUserInfo(ctx context.Context, b builtinOAuth, accessToken string) map[string]string {
	out := map[string]string{}
	for _, origin := range b.apiOrigins {
		url := strings.TrimSuffix(origin, "/") + b.getUserInfoPath
		hdr := map[string]string{"Accept": "application/json", "Content-Type": "application/json", "User-Agent": b.userAgent, "x-cloudide-token": accessToken}
		var v map[string]any
		status, err := c.postJSONHeader(ctx, url, map[string]any{}, &v, hdr)
		if err != nil || status < 200 || status >= 300 {
			continue
		}
		out["email"] = jsonPath(v, "Result.NonPlainTextEmail", "Result.Email", "Result.email", "email", "data.email")
		out["name"] = jsonPath(v, "Result.ScreenName", "Result.Nickname", "Result.Name", "result.nickname", "nickname", "name")
		out["aiRegion"] = jsonPath(v, "Result.AIRegion", "Result.aiRegion", "aiRegion")
		out["region"] = jsonPath(v, "Result.Region", "Result.region", "region")
		out["tenant"] = jsonPath(v, "Result.TenantID", "Result.tenantId", "tenantId")
		out["userId"] = jsonPath(v, "Result.UserID", "Result.userId", "userId")
		return out
	}
	return out
}
