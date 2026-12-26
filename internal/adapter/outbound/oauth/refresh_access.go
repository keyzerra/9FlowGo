package oauth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"log/slog"
)

// TokenExpiryBufferMS matches the JS TOKEN_EXPIRY_BUFFER_MS.
const TokenExpiryBufferMS = 5 * time.Minute

const providerRefreshLeadMS = TokenExpiryBufferMS

// HomeClock abstracts the reference clock for dedup/lead decisions so tests can
// drive time deterministically. defaultNow is the production reference.
func defaultNow() time.Time { return time.Now() }

// classifyOAuthRefreshError matches the JS helper: extracts an OAuth error
// code/description and whether it is permanent (the grant is gone).
func classifyOAuthRefreshError(errorText string, status int) (code, description string, permanent bool) {
	var parsed map[string]any
	if errorText != "" {
		_ = json.Unmarshal([]byte(errorText), &parsed)
	}
	c := ""
	if parsed != nil {
		switch v := parsed["error"].(type) {
		case string:
			c = v
		default:
			if m, ok := parsed["error"].(map[string]any); ok {
				c, _ = m["code"].(string)
			}
		}
		if c == "" {
			if v, ok := parsed["error_code"].(string); ok {
				c = v
			}
		}
	}
	desc, _ := parsed["error_description"].(string)
	if desc == "" {
		desc, _ = parsed["message"].(string)
	}
	if desc == "" {
		desc = errorText
	}
	combined := strings.ToLower(c + " " + desc)
	for _, m := range []string{"refresh_token_expired", "refresh_token_reused", "refresh_token_invalidated", "invalid_grant"} {
		if strings.Contains(combined, m) {
			return c, desc, true
		}
	}
	return c, desc, false
}

// refreshClient is a minimal HTTP surface set by the owning Client so the
// runtime shares its bounded client and clock.
type refreshHTTP struct {
	http  *http.Client
	now   func() time.Time
	log   *slog.Logger
	dedup *dedupCache
}

func (h refreshHTTP) Do(req *http.Request) (*http.Response, error) { return h.http.Do(req) }

// postJSON sends a JSON body and decodes JSON into out.
func (h refreshHTTP) postJSON(ctx context.Context, endpoint string, body any, out any, extraHeaders map[string]string) (int, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	return h.post(ctx, endpoint, "application/json", b, out, extraHeaders)
}

// postForm sends a form-encoded body and decodes JSON into out.
func (h refreshHTTP) postForm(ctx context.Context, endpoint string, form url.Values, out any, extraHeaders map[string]string) (int, error) {
	return h.post(ctx, endpoint, "application/x-www-form-urlencoded", []byte(form.Encode()), out, extraHeaders)
}

func (h refreshHTTP) post(ctx context.Context, endpoint, contentType string, body []byte, out any, extraHeaders map[string]string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	resp, err := h.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if err := json.Unmarshal(b, out); err != nil {
		return resp.StatusCode, fmt.Errorf("unexpected response from %s (%d): %w", endpoint, resp.StatusCode, err)
	}
	return resp.StatusCode, nil
}

func (h refreshHTTP) warnf(provider, format string, args ...any) {
	if h.log != nil {
		h.log.Warn("TOKEN_REFRESH: "+provider, "msg", fmt.Sprintf(format, args...))
	}
}
func (h refreshHTTP) errorf(provider, format string, args ...any) {
	if h.log != nil {
		h.log.Error("TOKEN_REFRESH: "+provider, "msg", fmt.Sprintf(format, args...))
	}
}

// refreshAccessToken implements the generic path (refreshAccessToken in
// providers.js): config/profile-driven body, with per-provider profile.
func (h refreshHTTP) refreshAccessToken(ctx context.Context, provider string, creds CredentialOps) *RefreshResult {
	cfg := builtinOAuthByID[provider]
	profile := cfg.profile
	endpoint := cfg.refreshURL()

	if profile != nil && profile.url != "" {
		endpoint = profile.url
	}
	if endpoint == "" {
		h.warnf(provider, "No refresh URL configured for provider: %s", provider)
		return nil
	}
	if creds.RefreshToken == "" {
		h.warnf(provider, "No refresh token available for provider: %s", provider)
		return nil
	}

	dedupKey := provider
	if profile != nil && profile.dedupKey != "" {
		dedupKey = profile.dedupKey
	}
	key := dedupKey + ":" + creds.RefreshToken

	return h.dedup.Do(key, func() *RefreshResult {
		format, payload := buildRefreshBody(profile, cfg, creds.RefreshToken)
		headers := map[string]string{}
		if profile != nil && profile.basicAuth {
			headers["Authorization"] = "Basic " + base64.StdEncoding.EncodeToString([]byte(cfg.clientId+":"+cfg.clientSecret))
		}
		if profile != nil && profile.kimiHeaders {
			for k, v := range buildKimiHeaders(psdString(creds.ProviderSpecificData, "deviceId")) {
				headers[k] = v
			}
		}

		var tokens map[string]any
		var status int
		var err error
		if format == "json" {
			status, err = h.postJSON(ctx, endpoint, payload, &tokens, headers)
		} else {
			status, err = h.postForm(ctx, endpoint, payload.(url.Values), &tokens, headers)
		}
		if err != nil {
			h.errorf(provider, "Error refreshing token: %v", err)
			return nil
		}
		if status >= 400 {
			b, _ := json.Marshal(tokens)
			h.errorf(provider, "Failed to refresh token, status %d", status)
			_ = b
			return nil
		}
		return resultFromTokenMap(tokens, creds.RefreshToken)
	}, h.now)
}

func buildRefreshBody(profile *refreshProfile, cfg builtinOAuth, refreshToken string) (string, any) {
	format := "form"
	if profile != nil && profile.bodyFormat == "json" {
		format = "json"
	}
	includeSecret := true
	if profile != nil && profile.includeClientSecret != nil {
		includeSecret = *profile.includeClientSecret
	}
	payload := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {cfg.clientId},
	}
	if includeSecret && cfg.clientSecret != "" {
		payload.Set("client_secret", cfg.clientSecret)
	}
	if format == "json" {
		m := map[string]any{}
		for k, vs := range payload {
			m[k] = vs[0]
		}
		return format, m
	}
	return format, payload
}

// resultFromTokenMap builds a RefreshResult from a decoded token JSON object.
func resultFromTokenMap(tokens map[string]any, oldRefresh string) *RefreshResult {
	if tokens == nil {
		return nil
	}
	access := strToken(tokens["access_token"])
	if access == "" {
		return nil
	}
	refresh := strToken(tokens["refresh_token"])
	if refresh == "" {
		refresh = oldRefresh
	}
	res := &RefreshResult{Creds: CredentialOps{AccessToken: access, RefreshToken: refresh}}
	if v, ok := tokens["expires_in"]; ok {
		if f, ok := numToken(v); ok {
			res.Creds.ExpiresIn = f
			res.Creds.ExpiresAt = defaultNow().Add(time.Duration(f) * time.Second)
			res.Creds.HasExpiresAt = true
		}
	}
	if id := strToken(tokens["id_token"]); id != "" {
		res.Creds.IDToken = id
	}
	return res
}

func strToken(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func numToken(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case int:
		return int64(n), true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i, true
		}
	}
	return 0, false
}

func psdString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}
