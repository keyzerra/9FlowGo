package gateway

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/useragent"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// Reading an account's quota at its provider, and what follows from the answer
// (9router api/usage/[connectionId], services/{claude,codex}QuotaRecovery.js).

// ErrCredentialRefresh means the account must be signed in again.
var ErrCredentialRefresh = errors.New("Credential refresh failed")

// quotaByAPIKey are the providers whose quota an API key can read (registry
// feature usageApikey). The others need a signed-in account.
var quotaByAPIKey = map[string]bool{"clinepass": true, "codebuddy-cn": true, "codebuddy-intl": true, "commandcode": true,
	"deeprelay": true, "deepseek": true, "glm": true, "glm-cn": true, "groq": true, "kimi": true, "kiro": true, "minimax": true,
	"minimax-cn": true, "ollama": true, "opencode-go": true, "opencode-zen": true, "opendesign-go": true, "openrouter": true,
	"qoder": true, "qoder-cn": true, "synthetic": true, "vercel-ai-gateway": true, "xiaomi-mimo": true}

// quotaByAccount are the ones the quota page lists for signed-in accounts only.
var quotaByAccount = map[string]bool{"antigravity": true, "claude": true, "codex": true, "cursor": true, "gemini-cli": true,
	"github": true, "google-ai-plan": true, "grok-cli": true, "minimax-code": true, "minimax-code-global": true, "zed": true}

// OnQuotaPage reports whether the quota page lists an account.
func OnQuotaPage(c *connection.Connection) bool {
	return quotaByAPIKey[c.Provider] ||
		quotaByAccount[c.Provider] && (c.AuthType == connection.AuthOAuth || c.AuthType == connection.AuthLease)
}

type quotaResult = map[string]any

// AccountQuota reads the quota of one connection. An account that is locked
// after a 429 is read afresh, and unlocked when its quota is back.
func (s *ChatService) AccountQuota(ctx context.Context, connID string, force bool) (map[string]any, error) {
	c, err := s.d.Connections.Get(ctx, connID)
	if err != nil {
		return nil, err
	}
	oauth := c.AuthType == connection.AuthOAuth
	if !oauth && c.AuthType != connection.AuthLease && !quotaByAPIKey[c.Provider] {
		return quotaResult{"message": "Usage not available for this connection"}, nil
	}
	if s.d.Quota == nil || !s.d.Quota.Supports(c.Provider) {
		return quotaResult{"message": "Usage API not implemented for " + c.Provider}, nil
	}
	if c, err = s.freshAccount(ctx, c); err != nil {
		return nil, err
	}
	limited := c.LastErrorStatus == http.StatusTooManyRequests
	read := func() (map[string]any, error) {
		return s.d.Quota.Fetch(ctx, s.quotaRequest(ctx, c, force || limited))
	}
	usage, err := read()
	if err == nil && oauth && c.RefreshToken != "" && authExpired(usage["message"]) {
		if fresh, rerr := s.renewAccount(ctx, c); rerr == nil {
			c = fresh
			usage, err = read()
		} else {
			s.warn("USAGE", "%s | force refresh failed: %s", c.Provider, loggedError(rerr.Error(), c.RefreshToken))
		}
	}
	if err != nil {
		return nil, err
	}
	if limited {
		s.releaseLocks(ctx, c, usage)
	}
	return usage, nil
}

// quotaRequest carries the account's credentials and its proxy. A failing
// proxy falls back to a direct call: reading a quota must not need it.
func (s *ChatService) quotaRequest(ctx context.Context, c *connection.Connection, force bool) port.QuotaRequest {
	q := port.QuotaRequest{Provider: c.Provider, APIKey: c.APIKey, AccessToken: c.AccessToken, Options: c.Options, Force: force}
	_, p, err := s.account(ctx, c.ID)
	if err != nil {
		return q
	}
	st, err := s.d.Settings.Get(ctx)
	if err != nil {
		return q
	}
	call := s.upstreamCall(ctx, &request{settings: st, started: s.d.Clock.Now(), internal: true}, p, "", c)
	if call.Proxy == nil {
		return q
	}
	route := *call.Proxy
	route.Strict = false
	call.Proxy = &route
	if do, ok := s.d.Executor.(interface {
		Do(call port.UpstreamCall, req *http.Request) (*http.Response, error)
	}); ok && route.URL != "" {
		q.Client = &http.Client{Transport: useragent.Wrap(routed(func(r *http.Request) (*http.Response, error) { return do.Do(call, r) }))}
	}
	return q
}

type routed func(*http.Request) (*http.Response, error)

func (f routed) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

var deadRefresh = regexp.MustCompile(`(?i)invalid_grant|refresh_token_(reused|expired|invalidated)|unrecoverable|invalid_request|no longer valid`)

// freshAccount renews a token that is about to expire. A failed renewal only
// counts when the refresh token is dead or there is no token left to try.
func (s *ChatService) freshAccount(ctx context.Context, c *connection.Connection) (*connection.Connection, error) {
	if c.AuthType != connection.AuthOAuth || !c.NeedsRefresh(s.d.Clock.Now(), RefreshLead) {
		return c, nil
	}
	fresh, err := s.renewAccount(ctx, c)
	switch {
	case err == nil:
		return fresh, nil
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case deadRefresh.MatchString(err.Error()):
		return nil, fmt.Errorf("%w: Refresh token invalid or reused. Please re-authorize the connection.", ErrCredentialRefresh)
	case c.AccessToken == "":
		return nil, fmt.Errorf("%w: Failed to refresh credentials. Please re-authorize the connection.", ErrCredentialRefresh)
	}
	return c, nil
}

func (s *ChatService) renewAccount(ctx context.Context, c *connection.Connection) (*connection.Connection, error) {
	_, p, err := s.account(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	return s.refresh(ctx, p, c.ID, c.AccessToken)
}

// authExpired finds a sign-in problem in a provider's own words.
func authExpired(texts ...any) bool {
	for _, t := range texts {
		low := strings.ToLower(asString(t))
		for _, p := range []string{"expired", "authentication", "unauthorized", "401", "re-authorize"} {
			if strings.Contains(low, p) {
				return true
			}
		}
	}
	return false
}

// ===================== locks =====================

func quotaNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	}
	return 0, false
}

func windowSpent(v any) bool {
	w := asMap(v)
	if used, ok := quotaNumber(w["used"]); ok {
		return used >= 100
	}
	left, ok := quotaNumber(w["remainingPercentage"])
	return ok && left <= 0
}

var claudeScoped = regexp.MustCompile(`^weekly (.+) \(7d\)$`)

// lockReleased reports whether a quota read proves that the limit behind a
// lock is gone. model is connection.AllModels for a lock on the whole account.
func lockReleased(provider string, usage map[string]any, model string) bool {
	quotas := asMap(usage["quotas"])
	switch provider {
	case "codex":
		return usage["limitReached"] == false
	case "claude":
		if usage["plan"] != "Claude Code" || len(quotas) == 0 || windowSpent(quotas["session (5h)"]) || windowSpent(quotas["weekly (7d)"]) {
			return false
		}
		for name, w := range quotas {
			if m := claudeScoped.FindStringSubmatch(name); m != nil && windowSpent(w) &&
				(model == connection.AllModels || strings.Contains(strings.ToLower(model), strings.ToLower(m[1]))) {
				return false
			}
		}
		return true
	}
	measured := false
	for _, v := range quotas {
		w := asMap(v)
		if w["unlimited"] == true {
			continue
		}
		left, ok := quotaNumber(w["remainingPercentage"])
		if !ok {
			total, _ := quotaNumber(w["total"])
			used, okUsed := quotaNumber(w["used"])
			if total <= 0 || !okUsed {
				continue
			}
			left = total - used
		}
		if left <= 0 {
			return false
		}
		measured = true
	}
	return measured
}

// releaseLocks unlocks an account whose quota came back early: reset or bought
// outside the router. read is the connection as it was before the quota read.
func (s *ChatService) releaseLocks(ctx context.Context, read *connection.Connection, usage map[string]any) bool {
	if asMap(usage["quotas"]) == nil || usage["message"] != nil {
		return false
	}
	s.selectMu.Lock()
	defer s.selectMu.Unlock()
	c, err := s.d.Connections.Get(ctx, read.ID)
	if err != nil || c.LastErrorStatus != http.StatusTooManyRequests || !reflect.DeepEqual(c.Locks, read.Locks) {
		return false // a new 429 may have landed meanwhile
	}
	now := s.d.Clock.Now()
	locks, active := maps.Clone(c.Locks), 0
	for model, until := range c.Locks {
		if until.After(now) {
			active++
			if !lockReleased(c.Provider, usage, model) {
				continue
			}
		}
		delete(locks, model)
	}
	if len(locks) == active && (active > 0 || !lockReleased(c.Provider, usage, connection.AllModels)) {
		return false
	}
	c.Locks = locks
	if len(locks) == 0 {
		c.MarkSuccess("", now)
	}
	if err := s.d.Connections.Save(ctx, c); err != nil {
		s.d.Logger.Error("save connection", "err", err)
		return false
	}
	s.info("AUTH", "%s | usage shows quota available, released %d 429 lock(s) for %s", c.Provider, active-len(locks), c.DisplayName())
	return true
}

// clearLocks forgets every lock after the account's limits were reset.
func (s *ChatService) clearLocks(ctx context.Context, connID string) {
	s.selectMu.Lock()
	defer s.selectMu.Unlock()
	c, err := s.d.Connections.Get(ctx, connID)
	if err == nil {
		c.Locks = map[string]time.Time{}
		c.MarkSuccess("", s.d.Clock.Now())
		err = s.d.Connections.Save(ctx, c)
	}
	if err != nil {
		s.d.Logger.Error("clear account locks", "err", err)
	}
}

// probeEvery is how often a locked account's quota is looked at; only these
// providers can prove that a limit was reset early.
var probeEvery = map[string]time.Duration{"claude": 5 * time.Minute, "codex": 3 * time.Minute}

type quotaProbes struct {
	mu   sync.Mutex
	last map[string]time.Time
}

// claim reports whether the account may be probed now, and takes the turn.
func (p *quotaProbes) claim(connID string, now time.Time, every time.Duration) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if at, ok := p.last[connID]; ok && now.Sub(at) < every {
		return false
	}
	if p.last == nil {
		p.last = map[string]time.Time{}
	}
	p.last[connID] = now
	return true
}

// recoverLocks asks the provider whether accounts locked for model by a 429
// are really still limited, and unlocks those that are not.
func (s *ChatService) recoverLocks(ctx context.Context, provider, model string) bool {
	every := probeEvery[provider]
	if every == 0 || s.d.Quota == nil {
		return false
	}
	conns, err := s.d.Connections.ListByProvider(ctx, provider)
	if err != nil {
		return false
	}
	now := s.d.Clock.Now()
	recovered := false
	for _, c := range conns {
		if !c.Active || c.LastErrorStatus != http.StatusTooManyRequests || !c.IsLockedFor(model, now) ||
			(provider == "claude" && c.AuthType != connection.AuthOAuth) || !s.probes.claim(c.ID, now, every) {
			continue
		}
		if fresh, err := s.freshAccount(ctx, c); err == nil {
			c = fresh
		}
		usage, err := s.d.Quota.Fetch(ctx, s.quotaRequest(ctx, c, true))
		if err != nil || !lockReleased(provider, usage, model) {
			continue
		}
		s.clearLocks(ctx, c.ID)
		s.info("AUTH", "%s | upstream usage reset detected, cleared locks for %s", provider, c.DisplayName())
		recovered = true
	}
	return recovered
}

// ===================== resets =====================

// ResetError is a refused reset request with its HTTP status.
type ResetError struct {
	Status int
	Msg    string
}

func (e *ResetError) Error() string { return e.Msg }

func (s *ChatService) resetter() (port.QuotaResetter, error) {
	if r, ok := s.d.Quota.(port.QuotaResetter); ok {
		return r, nil
	}
	return nil, errors.New("quota resets are not available")
}

// ResetClaude spends one Claude limit-reset grant (irreversible).
func (s *ChatService) ResetClaude(ctx context.Context, connID, grant string) (map[string]any, error) {
	r, err := s.resetter()
	if err != nil {
		return nil, err
	}
	c, err := s.d.Connections.Get(ctx, connID)
	if err != nil {
		return nil, err
	}
	if c.Provider != "claude" || c.AuthType != connection.AuthOAuth {
		return nil, &ResetError{http.StatusBadRequest, "Limit reset is only available for Claude OAuth connections."}
	}
	if c, err = s.freshAccount(ctx, c); err != nil {
		return nil, err
	}
	out, err := r.ClaudeReset(ctx, s.quotaRequest(ctx, c, true), grant, newUUID())
	if err == nil && out["ok"] == true {
		s.clearLocks(ctx, c.ID)
	}
	return out, err
}

func (s *ChatService) codexAccount(ctx context.Context, connID string) (*connection.Connection, error) {
	c, err := s.d.Connections.Get(ctx, connID)
	if err != nil {
		return nil, err
	}
	if c.Provider != "codex" {
		return nil, &ResetError{http.StatusBadRequest, "Codex reset credits are only available for Codex connections."}
	}
	if c.AccessToken == "" {
		return nil, &ResetError{http.StatusBadRequest, "Codex reset credits require an OAuth or access-token connection."}
	}
	return s.freshAccount(ctx, c)
}

// CodexCredits lists an account's rate-limit reset credits.
func (s *ChatService) CodexCredits(ctx context.Context, connID string) (map[string]any, error) {
	r, err := s.resetter()
	if err != nil {
		return nil, err
	}
	c, err := s.codexAccount(ctx, connID)
	if err != nil {
		return nil, err
	}
	out, err := r.CodexCredits(ctx, s.quotaRequest(ctx, c, true))
	if err != nil && c.RefreshToken != "" && authExpired(err.Error()) {
		if c, err = s.renewAccount(ctx, c); err != nil {
			return nil, err
		}
		out, err = r.CodexCredits(ctx, s.quotaRequest(ctx, c, true))
	}
	return out, err
}

// RedeemCodex spends one reset credit (irreversible). The id is made here, so
// a client cannot replay one; the retry after a renewed token reuses it.
func (s *ChatService) RedeemCodex(ctx context.Context, connID string) (port.CodexRedeem, string, error) {
	id := newUUID()
	r, err := s.resetter()
	if err != nil {
		return port.CodexRedeem{}, id, err
	}
	c, err := s.codexAccount(ctx, connID)
	if err != nil {
		return port.CodexRedeem{}, id, err
	}
	out, err := r.CodexConsume(ctx, s.quotaRequest(ctx, c, true), id)
	if err == nil && !out.OK && c.RefreshToken != "" && authExpired(out.Message, out.Code, out.Detail) {
		if fresh, rerr := s.renewAccount(ctx, c); rerr == nil {
			c = fresh
			out, err = r.CodexConsume(ctx, s.quotaRequest(ctx, c, true), id)
		}
	}
	if err == nil && out.OK {
		s.clearLocks(ctx, c.ID)
	}
	return out, id, err
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
