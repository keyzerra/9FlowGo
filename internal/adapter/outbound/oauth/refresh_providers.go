package oauth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ── xAI (Grok) ───────────────────────────────────────────────────────────────
// xAI public PKCE client, no client_secret, form body. Grok CLI + gcli share it.
func (h refreshHTTP) refreshXaiToken(ctx context.Context, provider, refreshToken string) *RefreshResult {
	if refreshToken == "" {
		return nil
	}
	cfg := builtinOAuthByID[provider]
	key := "xai:" + refreshToken
	return h.dedup.Do(key, func() *RefreshResult {
		form := url.Values{
			"grant_type":    {"refresh_token"},
			"client_id":     {cfg.clientId},
			"refresh_token": {refreshToken},
		}
		var tokens map[string]any
		status, err := h.postForm(ctx, cfg.refreshURL(), form, &tokens, nil)
		if err != nil || status >= 400 {
			return errorOrNil(tokens)
		}
		return resultFromTokenMap(tokens, refreshToken)
	}, h.now)
}

// errorOrNil maps a failed xAI exchange. JS (providers.js refreshXaiToken):
// threw error whose message contains invalid_grant or invalid_request → returns
// { error: "invalid_grant" }; else null.
func errorOrNil(tokens map[string]any) *RefreshResult {
	var text string
	if o, ok := tokens["error"].(string); ok {
		text = o
	} else if m, ok := tokens["error_description"].(string); ok {
		text = m
	}
	all := strings.ToLower(text)
	if strings.Contains(all, "invalid_grant") || strings.Contains(all, "invalid_request") {
		return &RefreshResult{Error: "invalid_grant"}
	}
	return nil
}

// ── Claude ───────────────────────────────────────────────────────────────────
// JSON body, client_id only (no secret). Generic path via profile.
func (h refreshHTTP) refreshClaudeOAuthToken(ctx context.Context, refreshToken string) *RefreshResult {
	return h.refreshAccessToken(ctx, "claude", CredentialOps{RefreshToken: refreshToken})
}

// ── Google (gemini/gemini-cli/antigravity) ───────────────────────────────────
// Form body with client_id + client_secret (dedup keyed by clientId).
func (h refreshHTTP) refreshGoogleToken(ctx context.Context, provider, refreshToken string) *RefreshResult {
	if refreshToken == "" {
		return nil
	}
	cfg := builtinOAuthByID[provider]
	if cfg.clientId == "" {
		cfg = builtinOAuthByID["gemini-cli"]
	}
	key := "google:" + cfg.clientId + ":" + refreshToken
	return h.dedup.Do(key, func() *RefreshResult {
		form := url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {refreshToken},
			"client_id":     {cfg.clientId},
			"client_secret": {cfg.clientSecret},
		}
		var tokens map[string]any
		if status, err := h.postForm(ctx, cfg.tokenUrl, form, &tokens, nil); err != nil || status >= 400 {
			return nil
		}
		return resultFromTokenMap(tokens, refreshToken)
	}, h.now)
}

// ── Codex ────────────────────────────────────────────────────────────────────
// JSON body (client_id, no secret). invalid_grant etc → unrecoverable_refresh_error.
func (h refreshHTTP) refreshCodexToken(ctx context.Context, refreshToken string) *RefreshResult {
	if refreshToken == "" {
		return nil
	}
	cfg := builtinOAuthByID["codex"]
	key := "codex:" + refreshToken
	return h.dedup.Do(key, func() *RefreshResult {
		var tokens map[string]any
		status, err := h.postJSON(ctx, cfg.tokenUrl, map[string]any{
			"client_id":     cfg.clientId,
			"grant_type":    "refresh_token",
			"refresh_token": refreshToken,
		}, &tokens, nil)
		if err != nil {
			return nil
		}
		if status >= 400 {
			errorText := ""
			if m, ok := tokens["error_description"].(string); ok {
				errorText = m
			}
			_, _, permanent := classifyOAuthRefreshError(errorText, status)
			if permanent {
				return &RefreshResult{Error: "unrecoverable_refresh_error", Code: codeOr(tokens)}
			}
			return nil
		}
		res := resultFromTokenMap(tokens, refreshToken)
		if res == nil {
			return nil
		}
		if id, ok := tokens["id_token"].(string); ok && id != "" {
			res.Creds.IDToken = id
		}
		return res
	}, h.now)
}

func codeOr(tokens map[string]any) string {
	if c, ok := tokens["error"].(string); ok {
		return c
	}
	if m, ok := tokens["error"].(map[string]any); ok {
		if c, ok := m["code"].(string); ok {
			return c
		}
	}
	if c, ok := tokens["error_code"].(string); ok {
		return c
	}
	return ""
}

// ── Cline ────────────────────────────────────────────────────────────────────
// POST JSON {refreshToken, grantType, clientType}. Response {data:{accessToken,...}}
// or the body itself (tokens.accessToken). ClinePass shares the endpoints.
func (h refreshHTTP) refreshClineToken(ctx context.Context, provider, refreshToken string) *RefreshResult {
	if refreshToken == "" {
		return nil
	}
	cfg := builtinOAuthByID["cline"]
	if provider == "clinepass" {
		cfg = builtinOAuthByID["clinepass"]
	}
	key := "cline:" + refreshToken
	return h.dedup.Do(key, func() *RefreshResult {
		var tokens map[string]any
		status, err := h.postJSON(ctx, cfg.refreshUrl, map[string]any{
			"refreshToken": refreshToken,
			"grantType":    "refresh_token",
			"clientType":   "extension",
		}, &tokens, nil)
		if err != nil || status >= 400 {
			return nil
		}
		body := tokens["data"]
		data, _ := body.(map[string]any)
		if data != nil {
			tokens = data
		}
		access := strToken(tokens["accessToken"])
		if access == "" {
			return nil
		}
		refresh := strToken(tokens["refreshToken"])
		if refresh == "" {
			refresh = refreshToken
		}
		res := &RefreshResult{Creds: CredentialOps{AccessToken: access, RefreshToken: refresh}}
		var expiresIn int64 = 3600
		if e, ok := numToken(tokens["expiresIn"]); ok {
			expiresIn = e
		} else if e, ok := numToken(tokens["expires_in"]); ok {
			expiresIn = e
		}
		// JS: expiresAt is an absolute time — new Date(expiresAt).getTime() — so
		// compute seconds remaining; string dates and epoch numbers both handled.
		if ea, ok := tokens["expiresAt"]; ok {
			var absMs int64
			switch v := ea.(type) {
			case float64:
				absMs = int64(v)
			case int64:
				absMs = v
			case string:
				if t, err := time.Parse(time.RFC3339, v); err == nil {
					absMs = t.UnixMilli()
				}
			}
			if absMs > 0 {
				secs := (absMs - time.Now().UnixMilli()) / 1000
				if secs < 1 {
					secs = 1
				}
				res.Creds.ExpiresIn = secs
				res.Creds.ExpiresAt = time.Now().Add(time.Duration(secs) * time.Second)
				res.Creds.HasExpiresAt = true
			} else {
				res.Creds.ExpiresIn = expiresIn
				res.Creds.ExpiresAt = time.Now().Add(time.Duration(expiresIn) * time.Second)
				res.Creds.HasExpiresAt = true
			}
		} else {
			res.Creds.ExpiresIn = expiresIn
			res.Creds.ExpiresAt = time.Now().Add(time.Duration(expiresIn) * time.Second)
			res.Creds.HasExpiresAt = true
		}
		return res
	}, h.now)
}

// ── iFlow / GitHub ───────────────────────────────────────────────────────────
// iFlow: Basic auth header (profile). GitHub: optional client_secret. Both via
// the generic path.
func (h refreshHTTP) refreshIflowToken(ctx context.Context, refreshToken string) *RefreshResult {
	return h.refreshAccessToken(ctx, "iflow", CredentialOps{RefreshToken: refreshToken})
}
func (h refreshHTTP) refreshGitHubToken(ctx context.Context, refreshToken string) *RefreshResult {
	return h.refreshAccessToken(ctx, "github", CredentialOps{RefreshToken: refreshToken})
}

// ── Kimi ─────────────────────────────────────────────────────────────────────
// Form + X-Msh headers (profile). Delegate to generic.
func (h refreshHTTP) refreshKimiToken(ctx context.Context, refreshToken string, creds CredentialOps) *RefreshResult {
	return h.refreshAccessToken(ctx, "kimi", creds)
}

// ── Copilot ──────────────────────────────────────────────────────────────────
// GET copilotTokenUrl with Authorization: token <githubAccessToken>. Returns
// { token, expiresAt }.
func (h refreshHTTP) refreshCopilotToken(ctx context.Context, githubAccessToken string) *RefreshResult {
	if githubAccessToken == "" {
		return nil
	}
	cfg := builtinOAuthByID["github"]
	key := "copilot:" + githubAccessToken
	return h.dedup.Do(key, func() *RefreshResult {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.copilotTokenUrl, nil)
		if err != nil {
			return nil
		}
		req.Header.Set("Authorization", "token "+githubAccessToken)
		req.Header.Set("User-Agent", "GitHubCopilotChat/0.38.0")
		req.Header.Set("Editor-Version", "vscode/1.110.0")
		req.Header.Set("Editor-Plugin-Version", "copilot-chat/0.38.0")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("x-github-api-version", "2025-04-01")
		resp, err := h.http.Do(req)
		if err != nil {
			return nil
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return nil
		}
		var data struct {
			Token     string `json:"token"`
			ExpiresAt string `json:"expires_at"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
			return nil
		}
		res := &RefreshResult{Creds: CredentialOps{CopilotToken: data.Token, CopilotTokenExpiresAt: data.ExpiresAt}}
		return res
	}, h.now)
}

// ── CodeBuddy (CN + Intl) ────────────────────────────────────────────────────
// POST JSON {} with X-Refresh-Token header. Response {code:0, data:{accessToken}}.
func (h refreshHTTP) refreshCodeBuddyToken(ctx context.Context, provider, refreshToken string) *RefreshResult {
	if refreshToken == "" {
		return nil
	}
	cfg := builtinOAuthByID[provider]
	domain := "copilot.tencent.com"
	if provider == "codebuddy-intl" {
		domain = "www.codebuddy.ai"
	}
	key := provider + ":" + refreshToken
	return h.dedup.Do(key, func() *RefreshResult {
		var data struct {
			Code int `json:"code"`
			Msg  string
			Data struct {
				AccessToken  string `json:"accessToken"`
				RefreshToken string `json:"refreshToken"`
				ExpiresIn    int64  `json:"expiresIn"`
			} `json:"data"`
		}
		headers := map[string]string{
			"User-Agent":            cfg.userAgent,
			"X-Requested-With":      "XMLHttpRequest",
			"X-Domain":              domain,
			"X-Refresh-Token":       refreshToken,
			"X-Auth-Refresh-Source": "plugin",
			"X-Product":             "SaaS",
		}
		status, err := h.postJSON(ctx, cfg.refreshUrl, struct{}{}, &data, headers)
		if err != nil || status >= 400 || data.Code != 0 || data.Data.AccessToken == "" {
			return nil
		}
		refresh := data.Data.RefreshToken
		if refresh == "" {
			refresh = refreshToken
		}
		res := &RefreshResult{Creds: CredentialOps{AccessToken: data.Data.AccessToken, RefreshToken: refresh, ExpiresIn: data.Data.ExpiresIn}}
		if data.Data.ExpiresIn > 0 {
			res.Creds.ExpiresAt = time.Now().Add(time.Duration(data.Data.ExpiresIn) * time.Second)
			res.Creds.HasExpiresAt = true
		}
		return res
	}, h.now)
}

// ── Trae ─────────────────────────────────────────────────────────────────────
// POST JSON {ClientID, RefreshToken, ClientSecret, UserID}. Response {Result}.
func (h refreshHTTP) refreshTraeToken(ctx context.Context, refreshToken string) *RefreshResult {
	if refreshToken == "" {
		return nil
	}
	cfg := builtinOAuthByID["trae"]
	url := cfg.exchangeTokenURL
	if url == "" {
		url = cfg.tokenUrl
	}
	if url == "" {
		return nil
	}
	key := "trae:" + refreshToken
	return h.dedup.Do(key, func() *RefreshResult {
		clientID := cfg.clientId
		if clientID == "" {
			clientID = "ono9krqynydwx5"
		}
		clientSecret := cfg.clientSecret
		if clientSecret == "" {
			clientSecret = "-"
		}
		var payload map[string]any
		headers := map[string]string{"User-Agent": "Trae/1.0.0 antigravity-cockpit-tools"}
		status, err := h.postJSON(ctx, url, map[string]any{
			"ClientID":     clientID,
			"RefreshToken": refreshToken,
			"ClientSecret": clientSecret,
			"UserID":       "",
		}, &payload, headers)
		if err != nil || status >= 400 {
			return nil
		}
		result, _ := payload["Result"].(map[string]any)
		if result == nil {
			result, _ = payload["result"].(map[string]any)
		}
		if result == nil {
			result = payload
		}
		access := strToken(result["AccessToken"])
		if access == "" {
			access = strToken(result["accessToken"])
		}
		if access == "" {
			return nil
		}
		refresh := strToken(result["RefreshToken"])
		if refresh == "" {
			refresh = strToken(result["refreshToken"])
		}
		if refresh == "" {
			refresh = refreshToken
		}
		res := &RefreshResult{Creds: CredentialOps{AccessToken: access, RefreshToken: refresh}}
		var expiresAt any
		if v, ok := result["ExpiresAt"]; ok {
			expiresAt = v
		} else {
			expiresAt, _ = result["expiresAt"]
		}
		switch e := expiresAt.(type) {
		case float64:
			in := int64(e) - time.Now().Unix()
			if in < 1 {
				in = 1
			}
			res.Creds.ExpiresIn = in
			res.Creds.ExpiresAt = time.Now().Add(time.Duration(in) * time.Second)
			res.Creds.HasExpiresAt = true
		case string:
			if t, err := time.Parse(time.RFC3339, e); err == nil {
				ms := t.Sub(time.Now())
				if ms > 0 {
					res.Creds.ExpiresIn = int64(ms.Seconds())
					res.Creds.ExpiresAt = t
					res.Creds.HasExpiresAt = true
				}
			}
		}
		return res
	}, h.now)
}

// ── Zed ──────────────────────────────────────────────────────────────────────
// Long-lived access_token, no refresh possible. Always null.
func (h refreshHTTP) refreshZedToken() *RefreshResult { return nil }

// ── Windsurf ─────────────────────────────────────────────────────────────────
// apiKey is long-lived; no refresh. Always null.
func (h refreshHTTP) refreshWindsurfToken() *RefreshResult { return nil }

// ── MiniMax Code ─────────────────────────────────────────────────────────────
// Single-use refresh tokens (dedup by token value). invalid_grant → grant gone.
func (h refreshHTTP) refreshMiniMaxCodeToken(ctx context.Context, provider, refreshToken string) *RefreshResult {
	cfg := builtinOAuthByID[provider]
	if cfg.tokenUrl == "" || refreshToken == "" {
		return nil
	}
	key := provider + ":" + refreshToken
	return h.dedup.Do(key, func() *RefreshResult {
		form := url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {refreshToken},
			"client_id":     {"mcode-public"},
			"scope":         {"agent.default"},
			"audience":      {"agent-backend"},
		}
		var tokens map[string]any
		status, err := h.postForm(ctx, cfg.tokenUrl, form, &tokens, nil)
		if err != nil {
			return nil
		}
		if status == 400 && strToken(tokens["error"]) == "invalid_grant" {
			return &RefreshResult{Error: "invalid_grant"}
		}
		if status >= 400 || strToken(tokens["access_token"]) == "" {
			return nil
		}
		return resultFromTokenMap(tokens, refreshToken)
	}, h.now)
}

// ── OpenCode Console ─────────────────────────────────────────────────────────
// JSON, rotates both tokens. invalid_grant → grant gone. Go and Zen shared.
func (h refreshHTTP) refreshOpencodeToken(ctx context.Context, provider, refreshToken string) *RefreshResult {
	cfg := builtinOAuthByID["opencode-go"]
	if cfg.tokenUrl == "" || refreshToken == "" {
		return nil
	}
	key := "opencode-console:" + refreshToken
	return h.dedup.Do(key, func() *RefreshResult {
		var tokens map[string]any
		headers := map[string]string{"User-Agent": cfg.userAgent}
		status, err := h.postJSON(ctx, cfg.tokenUrl, map[string]any{
			"grant_type":    "refresh_token",
			"refresh_token": refreshToken,
			"client_id":     cfg.clientId,
		}, &tokens, headers)
		if err != nil {
			return nil
		}
		if status == 400 && strToken(tokens["error"]) == "invalid_grant" {
			return &RefreshResult{Error: "invalid_grant"}
		}
		if status >= 400 || strToken(tokens["access_token"]) == "" {
			return nil
		}
		res := resultFromTokenMap(tokens, refreshToken)
		if org, ok := tokens["org_id"].(string); ok && org != "" {
			res.Creds.ProviderSpecificData = map[string]any{"orgId": org}
		}
		return res
	}, h.now)
}

// ── Nous ─────────────────────────────────────────────────────────────────────
// refresh_token → access_token, then mint an agent_key.
func (h refreshHTTP) refreshNousToken(ctx context.Context, refreshToken string) *RefreshResult {
	if refreshToken == "" {
		return nil
	}
	cfg := builtinOAuthByID["nous"]
	key := "nous:" + refreshToken
	return h.dedup.Do(key, func() *RefreshResult {
		form := url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {refreshToken},
			"client_id":     {cfg.clientId},
		}
		var tokens map[string]any
		headers := map[string]string{"x-nous-refresh-token": refreshToken}
		status, err := h.postForm(ctx, cfg.tokenUrl, form, &tokens, headers)
		if err != nil || status >= 400 {
			return nil
		}
		access := strToken(tokens["access_token"])
		if access == "" {
			return nil
		}
		refresh := strToken(tokens["refresh_token"])
		if refresh == "" {
			refresh = refreshToken
		}
		res := &RefreshResult{Creds: CredentialOps{AccessToken: access, RefreshToken: refresh}}
		key := mintNousAgentKey(ctx, h, access)
		res.Creds.APIKey = key.AgentKey
		if key.AgentKey == "" {
			res.Creds.APIKey = access
		}
		res.Creds.AgentKey = key.AgentKey
		if key.AgentKeyID != "" {
			res.Creds.ProviderSpecificData = map[string]any{
				"agentKeyId": key.AgentKeyID,
			}
			if key.ExpiresAt != "" {
				res.Creds.ProviderSpecificData["agentKeyExpiresAt"] = key.ExpiresAt
			}
		}
		return res
	}, h.now)
}

type nousAgentKey struct {
	AgentKey   string
	AgentKeyID string
	ExpiresAt  string
}

func mintNousAgentKey(ctx context.Context, h refreshHTTP, accessToken string) nousAgentKey {
	var keyResp struct {
		APIKey    string `json:"api_key"`
		KeyID     string `json:"key_id"`
		ExpiresAt string `json:"expires_at"`
	}
	status, err := h.postJSON(ctx, "https://portal.nousresearch.com/api/oauth/agent-key", map[string]any{"min_ttl_seconds": 7200}, &keyResp, map[string]string{"Authorization": "Bearer " + accessToken})
	if err != nil || status >= 400 {
		return nousAgentKey{}
	}
	return nousAgentKey{AgentKey: keyResp.APIKey, AgentKeyID: keyResp.KeyID, ExpiresAt: keyResp.ExpiresAt}
}

// ── Agentastic ───────────────────────────────────────────────────────────────
// Supabase rotates the refresh token, so every renewal has to keep the new one;
// a used token answers refresh_token_already_used and signing in again is the
// only way back.
func (h refreshHTTP) refreshAgentasticToken(ctx context.Context, refreshToken string) *RefreshResult {
	if refreshToken == "" {
		return nil
	}
	key := "agentastic:" + refreshToken
	return h.dedup.Do(key, func() *RefreshResult {
		var tokens map[string]any
		status, err := h.postJSON(ctx, firstNonEmpty(builtinOAuthByID["agentastic"].tokenUrl,
			"https://auth.agentastic.ai/auth/v1/token")+"?grant_type=refresh_token",
			map[string]any{"refresh_token": refreshToken}, &tokens, agentasticHeaders)
		if err != nil || status >= 400 {
			if r := unrecoverableRefresh(status, tokens, err); r != nil {
				return r
			}
			return nil
		}
		access := strToken(tokens["access_token"])
		if access == "" {
			return nil
		}
		refresh := strToken(tokens["refresh_token"])
		if refresh == "" {
			refresh = refreshToken
		}
		secs := int64(60000)
		if e, ok := numToken(tokens["expires_in"]); ok && e > 0 {
			secs = e
		}
		res := &RefreshResult{Creds: CredentialOps{AccessToken: access, RefreshToken: refresh,
			ExpiresIn: secs, ExpiresAt: time.Now().Add(time.Duration(secs) * time.Second), HasExpiresAt: true}}
		return res
	}, h.now)
}

// unrecoverableRefresh reports a failure no retry can fix: Supabase answers a
// spent refresh token rather than a temporary one.
func unrecoverableRefresh(status int, tokens map[string]any, err error) *RefreshResult {
	if err == nil && status < 400 {
		return nil
	}
	code := strToken(tokens["error_code"])
	if code == "" {
		code = strToken(tokens["error"])
	}
	msg := strings.ToLower(strToken(tokens["msg"]) + strToken(tokens["error_description"]) + strToken(tokens["error"]))
	used := code == "refresh_token_already_used" || strings.Contains(msg, "already used") ||
		strings.Contains(msg, "refresh_token_not_found")
	if !used {
		return nil
	}
	if code == "" {
		code = "refresh_token_already_used"
	}
	return &RefreshResult{Error: "unrecoverable_refresh_error", Code: code, Status: status}
}
