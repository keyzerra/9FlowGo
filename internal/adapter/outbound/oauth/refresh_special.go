package oauth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ── Google AI plan (DPoP) ─────────────────────────────────────────────────────
// Token endpoint requires a DPoP proof signed by the grant-bound key. Retries
// once on a fresh nonce and once on a clock-skew correction.

// dpopClockOffsetS mirrors the JS module-level clockOffsetS (offset from
// Google's clock, learned from a refused proof's Date header).
var (
	dpopClockMu         sync.Mutex
	dpopClockOffsetS    int64
	dpopServerTimeKnown bool
)

func dpopNowS() int64 {
	dpopClockMu.Lock()
	off := dpopClockOffsetS
	dpopClockMu.Unlock()
	return time.Now().Unix() + off
}

// postDpopToken sends a form request carrying the DPoP proof. Mirrors JS
// fetch(..., { redirect: "error" }): a redirect fails rather than being followed.
func (h refreshHTTP) postDpopToken(ctx context.Context, form url.Values, proof, tokenUrl string) (map[string]any, int, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenUrl, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, 0, ""
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("DPoP", proof)
	client := *h.http
	client.CheckRedirect = func(r *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, ""
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var tokens map[string]any
	_ = json.Unmarshal(b, &tokens)
	nonce := resp.Header.Get("dpop-nonce")
	// Learn clock skew from the server Date header (JS clockOffsetS).
	if serverTime, err := http.ParseTime(resp.Header.Get("Date")); err == nil {
		setServerDateOffset(serverTime.Unix() - time.Now().Unix())
	}
	return tokens, resp.StatusCode, nonce
}

func (h refreshHTTP) refreshGoogleAiPlanToken(ctx context.Context, creds CredentialOps) *RefreshResult {
	refreshToken := creds.RefreshToken
	if refreshToken == "" {
		return nil
	}
	psd := creds.ProviderSpecificData
	dpopJWK, _ := psd["dpopJwk"].(map[string]any)
	if !isDpopJwk(dpopJWK) {
		h.warnf("google-ai-plan", "connection has no DPoP key, sign in again")
		return &RefreshResult{Error: "unrecoverable_refresh_error"}
	}
	cfg := builtinOAuthByID["google-ai-plan"]
	key := "google-ai-plan:" + refreshToken
	return h.dedup.Do(key, func() *RefreshResult {
		nonce := psdString(psd, "dpopNonce")
		nonceRetried := false
		clockRetried := false
		for {
			jti := randomJti()
			proof, err := dpopProof(dpopJWK, cfg.tokenUrl, jti, dpopNowS(), nonce)
			if err != nil {
				return nil
			}
			form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken},
				"client_id": {cfg.clientId}, "client_secret": {cfg.clientSecret}}
			tokens, status, respNonce := h.postDpopToken(ctx, form, proof, cfg.tokenUrl)

			nextNonce := respNonce
			if nextNonce == "" {
				nextNonce = nonce
			}
			okBody := len(tokens) > 0 && strToken(tokens["access_token"]) != "" && numTokenValid(tokens["expires_in"])
			if status < 400 && okBody {
				res := resultFromTokenMap(tokens, refreshToken)
				if res == nil {
					return nil
				}
				psdOut := map[string]any{}
				if nextNonce != "" {
					psdOut["dpopNonce"] = nextNonce
				}
				if s, ok := tokens["scope"].(string); ok {
					psdOut["scope"] = s
				}
				res.Creds.ProviderSpecificData = psdOut
				return res
			}
			code := strToken(tokens["error"])
			if status == 400 && code == "use_dpop_nonce" && respNonce != "" && respNonce != nonce && !nonceRetried {
				nonceRetried = true
				nonce = respNonce
				continue
			}
			if status == 400 && code == "invalid_dpop_proof" && !clockRetried && serverTimeKnown() {
				clockRetried = true
				continue
			}
			if code == "invalid_grant" || code == "unauthorized_client" {
				return &RefreshResult{Error: "invalid_grant"}
			}
			return nil
		}
	}, h.now)
}

func numTokenValid(v any) bool {
	if n, ok := v.(float64); ok {
		return n > 0
	}
	if n, ok := v.(int64); ok {
		return n > 0
	}
	if n, ok := v.(int); ok {
		return n > 0
	}
	return false
}

// serverDateOffset returns the current clock offset seconds from Google, or 0
// if never learned (JS only retries the clock path when a Date header exists).
func serverDateOffset() int64 {
	dpopClockMu.Lock()
	defer dpopClockMu.Unlock()
	return dpopClockOffsetS
}

// serverTimeKnown mirrors JS serverTimeS truthiness: a Date header was seen on
// some token response, so a clock-skew retry is allowed (offset may be 0).
func serverTimeKnown() bool {
	dpopClockMu.Lock()
	defer dpopClockMu.Unlock()
	return dpopServerTimeKnown
}

// setServerDateOffset records a clock skew from the server Date header.
func setServerDateOffset(offsetS int64) {
	dpopClockMu.Lock()
	dpopClockOffsetS = offsetS
	if !dpopServerTimeKnown {
		dpopServerTimeKnown = true
	}
	dpopClockMu.Unlock()
}

// ── ChatGPT SIWC ─────────────────────────────────────────────────────────────
const (
	chatgptResource = "https://api.openai.com/v1"
)

func chatgptUnrecoverable(code string) bool {
	switch code {
	case "invalid_grant", "invalid_refresh_token", "token_expired", "refresh_token_expired",
		"refresh_token_invalidated", "refresh_token_reused", "invalid_client":
		return true
	}
	return false
}

func (h refreshHTTP) refreshChatgptToken(ctx context.Context, creds CredentialOps) *RefreshResult {
	clientID := psdString(creds.ProviderSpecificData, "clientId")
	if !strings.HasPrefix(clientID, "oaiapp_") || creds.RefreshToken == "" {
		h.warnf("chatgpt", "refresh needs the issued client id; re-login required")
		return &RefreshResult{Error: "unrecoverable_refresh_error", Code: "invalid_client"}
	}
	earliestMs := earliestRefreshMs(creds.ProviderSpecificData)
	if earliestMs > time.Now().UnixMilli() {
		if creds.AccessToken != "" && creds.HasExpiresAt && creds.ExpiresAt.UnixMilli() > time.Now().UnixMilli() {
			return &RefreshResult{Creds: CredentialOps{
				AccessToken:          creds.AccessToken,
				RefreshToken:         creds.RefreshToken,
				ExpiresAt:            creds.ExpiresAt,
				HasExpiresAt:         true,
				ProviderSpecificData: creds.ProviderSpecificData,
			}}
		}
		return &RefreshResult{Error: "temporary_refresh_error", Code: "refresh_not_ready", Status: 503}
	}

	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {clientID},
		"refresh_token": {creds.RefreshToken},
		"resource":      {chatgptResource},
	}
	var tokens map[string]any
	status, err := h.postForm(ctx, "https://auth.openai.com/api/accounts/oauth/token", form, &tokens, nil)
	if err != nil {
		return nil
	}
	if status >= 400 {
		code := codeOr(tokens)
		if chatgptUnrecoverable(code) {
			return &RefreshResult{Error: "unrecoverable_refresh_error", Code: code}
		}
		return &RefreshResult{Error: "temporary_refresh_error", Status: status}
	}
	if strToken(tokens["access_token"]) == "" || !numTokenValid(tokens["expires_in"]) {
		return nil
	}
	res := resultFromTokenMap(tokens, creds.RefreshToken)
	// JS: { ...existingPsd, earliestRefreshAt: tokens.earliest_refresh_at, scopes? }
	psdOut := map[string]any{}
	for k, v := range creds.ProviderSpecificData {
		psdOut[k] = v
	}
	if er := tokens["earliest_refresh_at"]; er != nil {
		psdOut["earliestRefreshAt"] = er
	}
	if sc, ok := tokens["scope"]; ok && sc != nil {
		if s, ok := sc.(string); ok {
			parts := strings.Fields(s)
			if len(parts) > 0 {
				psdOut["scopes"] = parts
			}
		}
	}
	res.Creds.ProviderSpecificData = psdOut
	return res
}

func earliestRefreshMs(psd map[string]any) int64 {
	raw := psd["earliestRefreshAt"]
	switch v := raw.(type) {
	case float64:
		return int64(v) * 1000
	case int64:
		return v * 1000
	case string:
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}
