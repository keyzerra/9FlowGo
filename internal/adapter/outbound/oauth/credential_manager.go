package oauth

import (
	"context"
	"sync"
	"time"
)

// refreshHandler resolves a provider's refresh to the correct transport.
func (h refreshHTTP) refreshByProvider(ctx context.Context, provider string, creds CredentialOps) *RefreshResult {
	if creds.RefreshToken == "" {
		return nil
	}
	switch provider {
	case "gemini":
		return h.refreshGoogleToken(ctx, "gemini", creds.RefreshToken)
	case "gemini-cli":
		return h.refreshGoogleToken(ctx, "gemini-cli", creds.RefreshToken)
	case "antigravity":
		return h.refreshGoogleToken(ctx, "antigravity", creds.RefreshToken)
	case "google-ai-plan":
		return h.refreshGoogleAiPlanToken(ctx, creds)
	case "claude":
		return h.refreshClaudeOAuthToken(ctx, creds.RefreshToken)
	case "codex":
		return h.refreshCodexToken(ctx, creds.RefreshToken)
	case "chatgpt":
		return h.refreshChatgptToken(ctx, creds)
	case "iflow":
		return h.refreshIflowToken(ctx, creds.RefreshToken)
	case "github":
		return h.refreshGitHubToken(ctx, creds.RefreshToken)
	case "kiro":
		return h.refreshKiroToken(ctx, creds)
	case "cursor":
		return h.refreshCursorSession(ctx, creds)
	case "xai", "grok-cli", "gcli":
		return h.refreshXaiToken(ctx, provider, creds.RefreshToken)
	case "codebuddy-cn":
		return h.refreshCodeBuddyToken(ctx, "codebuddy-cn", creds.RefreshToken)
	case "codebuddy-intl":
		return h.refreshCodeBuddyToken(ctx, "codebuddy-intl", creds.RefreshToken)
	case "trae":
		return h.refreshTraeToken(ctx, creds.RefreshToken)
	case "cline", "clinepass":
		return h.refreshClineToken(ctx, provider, creds.RefreshToken)
	case "agentastic":
		return h.refreshAgentasticToken(ctx, creds.RefreshToken)
	case "zed":
		return h.refreshZedToken()
	case "qoder", "qoder-cn":
		return nil // device tokens last ~30 days and cannot be refreshed (403)
	case "windsurf":
		return h.refreshWindsurfToken()
	case "kimi", "kimi-coding":
		return h.refreshKimiToken(ctx, creds.RefreshToken, creds)
	case "minimax-code":
		return h.refreshMiniMaxCodeToken(ctx, "minimax-code", creds.RefreshToken)
	case "minimax-code-global":
		return h.refreshMiniMaxCodeToken(ctx, "minimax-code-global", creds.RefreshToken)
	case "nous":
		return h.refreshNousToken(ctx, creds.RefreshToken)
	case "opencode-go", "opencode-zen":
		return h.refreshOpencodeToken(ctx, provider, creds.RefreshToken)
	case "vertex", "vertex-partner":
		return h.refreshVertexToken(ctx, creds)
	default:
		// Generic fallback: form-encoded with client_id + client_secret.
		return h.refreshAccessToken(ctx, provider, creds)
	}
}

// getRefreshLeadMs matches the JS getRefreshLeadMs: per-provider lead, the
// kimi-coding → kimi legacy alias, else the 5-minute buffer.
func getRefreshLeadMs(provider string) time.Duration {
	if c, ok := builtinOAuthByID[provider]; ok && c.refreshLeadMs > 0 {
		return time.Duration(c.refreshLeadMs) * time.Millisecond
	}
	if provider == "kimi-coding" {
		if c, ok := builtinOAuthByID["kimi"]; ok && c.refreshLeadMs > 0 {
			return time.Duration(c.refreshLeadMs) * time.Millisecond
		}
	}
	return TokenExpiryBufferMS
}

// isUnrecoverableRefreshError: see RefreshResult.IsUnrecoverableRefreshError.
func isUnrecoverableRefreshError(r *RefreshResult) bool { return r.IsUnrecoverableRefreshError() }

// credentialLock guards one provider's connection against concurrent refreshes
// (withCredentialRefreshLock). Keyed by a stable connection id.
type credentialLock struct {
	mu sync.Mutex
	m  map[string]*credentialFuture
}

type credentialFuture struct {
	done chan struct{}
	res  *RefreshResult
}

func newCredentialLock() *credentialLock { return &credentialLock{m: map[string]*credentialFuture{}} }

// withCredentialRefreshLock matches the JS withCredentialRefreshLock: concurrent
// refreshes for the same key share one in-flight exchange.
func (l *credentialLock) Do(key string, fn func() *RefreshResult) *RefreshResult {
	l.mu.Lock()
	if f, ok := l.m[key]; ok {
		l.mu.Unlock()
		return f.wait()
	}
	f := &credentialFuture{done: make(chan struct{})}
	l.m[key] = f
	l.mu.Unlock()

	res := fn()

	l.mu.Lock()
	delete(l.m, key)
	l.mu.Unlock()
	close(f.done)
	f.res = res
	return res
}

func (f *credentialFuture) wait() *RefreshResult {
	<-f.done
	return f.res
}

// credentialLockKey mirrors getRefreshLockKey: a stable id, defaulting to the
// last 16 chars of the refresh token.
func credentialLockKey(provider, connID, refreshToken string) string {
	id := connID
	if id != "" {
		return provider + ":" + id
	}
	if len(refreshToken) >= 16 {
		return provider + ":" + refreshToken[len(refreshToken)-16:]
	}
	return provider + ":default"
}
