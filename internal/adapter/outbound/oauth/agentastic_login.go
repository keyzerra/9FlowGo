package oauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// Agentastic signs in through a page, not an OAuth endpoint: the browser is sent
// to agentastic.com/signup with a PKCE challenge and the loopback redirect, and
// comes back with the code. The exchange is a JSON POST with grant_type=pkce
// and the Supabase anon key as both apikey and bearer.
//
// The sign-in page also hands the terminal a code shaped
// "agentastic:<state>:<code>", which is the callback of another sign-in; the
// last part is what the token endpoint wants.

const agentasticAnonKey = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJpc3MiOiJzdXBhYmFzZSIsInJlZiI6ImFkYWlqdmV3cm5sbGJ2dWlsYXZnIiwicm9sZSI6ImFub24iLCJpYXQiOjE3NDcwMTkyMDIsImV4cCI6MjA2MjU5NTIwMn0.UZiNOfW1I8D5AIqdp6GXyouxHdVKRsehc38vr4J2ZrU"

var agentasticHeaders = map[string]string{
	"Content-Type":  "application/json",
	"Accept":        "application/json",
	"apikey":        agentasticAnonKey,
	"Authorization": "Bearer " + agentasticAnonKey,
	"User-Agent":    catalog.AgentasticUserUA,
}

// agentasticAuthorizeURL is the sign-in page: the callback carries the state and
// the challenge travels as agent_challenge.
func agentasticAuthorizeURL(authorizeURL, redirectURI, state, codeChallenge string) string {
	cb := redirectURI
	if state != "" {
		if u, err := url.Parse(cb); err == nil {
			q := u.Query()
			q.Set("state", state)
			u.RawQuery = q.Encode()
			cb = u.String()
		}
	}
	q := url.Values{}
	q.Set("agent_callback", cb)
	q.Set("agent_challenge", codeChallenge)
	q.Set("agent_flow", "3")
	base := authorizeURL
	if base == "" {
		base = "https://www.agentastic.com/signup"
	}
	if u, err := url.Parse(base); err == nil {
		u.RawQuery = q.Encode()
		return u.String()
	}
	return base + "?" + q.Encode()
}

// agentasticAuthCode reduces what the page returns to the code the token
// endpoint accepts.
func agentasticAuthCode(raw string) string {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return ""
	}
	if strings.Contains(clean, "://") || strings.Contains(clean, "code=") {
		if i := strings.Index(clean, "code="); i >= 0 {
			v := clean[i+len("code="):]
			if amp := strings.IndexAny(v, "&#"); amp >= 0 {
				v = v[:amp]
			}
			if t := strings.TrimSpace(v); t != "" {
				return t
			}
		}
	}
	if i := strings.LastIndex(clean, ":"); i > 0 && strings.HasPrefix(clean, "agentastic:") {
		return clean[i+1:]
	}
	return clean
}

type agentasticTokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	TokenType    string `json:"token_type"`
	Code         string `json:"error_code"`
	Msg          string `json:"msg"`
	Error        string `json:"error"`
	Description  string `json:"error_description"`
	User         struct {
		Email string `json:"email"`
	} `json:"user"`
}

func (r agentasticTokens) failure(status int) error {
	msg := firstNonEmpty(r.Msg, r.Error, r.Description)
	if msg == "" {
		msg = fmt.Sprintf("HTTP %d", status)
	}
	return fmt.Errorf("Agentastic: %s", msg)
}

// agentasticExchange posts the code and the verifier to grant_type=pkce.
func (c *Client) agentasticExchange(ctx context.Context, b builtinOAuth, code, redirectURI, verifier string) (port.OAuthLogin, error) {
	authCode := agentasticAuthCode(code)
	if authCode == "" {
		return port.OAuthLogin{}, errors.New("Agentastic sign-in returned no code")
	}
	tokenURL := firstNonEmpty(b.tokenUrl, "https://auth.agentastic.ai/auth/v1/token") + "?grant_type=pkce"
	var t agentasticTokens
	status, err := c.postJSONHeader(ctx, tokenURL, map[string]any{
		"auth_code":     authCode,
		"code_verifier": verifier,
	}, &t, agentasticHeaders)
	if err != nil {
		return port.OAuthLogin{}, err
	}
	if status < 200 || status >= 300 || t.AccessToken == "" {
		return port.OAuthLogin{}, t.failure(status)
	}
	out := port.OAuthLogin{
		Tokens: connection.Tokens{
			AccessToken:  t.AccessToken,
			RefreshToken: t.RefreshToken,
		},
		PSD: map[string]any{"authMethod": "supabase_pkce"},
	}
	if t.ExpiresIn > 0 {
		exp := c.Now().Add(time.Duration(t.ExpiresIn) * time.Second)
		out.Tokens.ExpiresAt = &exp
	}
	out.Email = t.User.Email
	// The token response carries no name, so the account endpoint names it.
	if me, ok := c.agentasticAccount(ctx, t.AccessToken); ok {
		out.Email, out.DisplayName = firstNonEmpty(me.Email, t.User.Email), me.Name
		out.PSD["userId"] = me.ID
		out.PSD["tier"] = firstNonEmpty(me.Tier, "free")
	}
	if out.DisplayName == "" {
		out.DisplayName = out.Email
	}
	return out, nil
}

type agentasticAccount struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name"`
	Tier  string `json:"tier"`
}

// agentasticAccount reads the account the token belongs to. A failure here only
// leaves the account unnamed; the sign-in still worked.
func (c *Client) agentasticAccount(ctx context.Context, accessToken string) (agentasticAccount, bool) {
	var me agentasticAccount
	h := map[string]string{"Accept": "application/json", "User-Agent": catalog.AgentasticUserUA,
		"Authorization": "Bearer " + accessToken}
	if s, err := c.getJSONHeader(ctx, "https://api.agentastic.ai/v1/user", &me, h); err == nil && s == http.StatusOK && me.ID != "" {
		return me, true
	}
	return agentasticAccount{}, false
}
