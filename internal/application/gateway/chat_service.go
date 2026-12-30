// Package gateway contains the core use case: routing an inference request
// through combos and accounts to an upstream provider.
package gateway

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/upstream"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/application/tokensaver"
	"github.com/keyzerra/9FlowGo/internal/domain/access"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/routing"
	"github.com/keyzerra/9FlowGo/internal/domain/settings"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

// RefreshLead is how long before expiry an OAuth token is refreshed.
const RefreshLead = 5 * time.Minute

// ChatCommand is the input of the Chat use case.
type ChatCommand struct {
	SourceFormat shared.Format
	Body         map[string]any
	APIKey       string // may be empty
	Endpoint     string
	// SessionID identifies a conversation for sticky smart combos (optional).
	SessionID string
	// ForwardHeaders are client headers passed to the provider when formats match
	// (e.g. anthropic-version, anthropic-beta).
	ForwardHeaders map[string]string
	// SessionHeaders are the client's session-identifying headers (lowercase
	// keys), read by provider executors that keep conversation sessions.
	SessionHeaders map[string]string
	// DisableTokenSaver is set when the client opted out of token savers
	// for this request (X-9router-Token-Saver: off).
	DisableTokenSaver bool
	// ClientTool is the recognized client CLI (DetectClientTool), "" if unknown.
	ClientTool string
	// CompactModel replaces the model of this one request (Claude Code's
	// compaction); the key must be allowed both.
	CompactModel string
	// Draft tries instructions from the Prompt Injection page (optional).
	Draft *InjectionDraft
	// UserAgent is the client's raw User-Agent header (bypass detection).
	UserAgent string
}

// ChatResult is the output. Exactly one of JSON or Stream is set.
type ChatResult struct {
	Status int
	JSON   []byte
	Stream io.ReadCloser // already-encoded client SSE
	// Routed is the provider/model that served the request.
	Routed string
}

// Deps groups the ports ChatService needs.
type Deps struct {
	Resolver    *Resolver
	Connections port.ConnectionRepository
	Keys        port.APIKeyRepository
	Settings    port.SettingsRepository
	Usage       port.UsageRepository
	Pricing     port.PricingRepository
	Translator  port.Translator
	Executor    port.UpstreamExecutor
	Refresher   port.TokenRefresher      // optional: enables OAuth token refresh
	Saver       *tokensaver.Saver        // optional: RTK, headroom, prompt injection
	RequestLog  port.RequestLog          // optional: debug request files
	ProxyPools  port.ProxyPoolRepository // optional: per-connection proxy pools
	Caps        CapsLookup               // optional: model capabilities for media routing
	Quota       port.QuotaFetcher        // optional: account quotas, resets and early unlocking
	// Levels lists a model's reasoning levels and ThinkingFormat the thinking
	// fields a provider declares ("" = the model's own); both optional.
	Levels         func(provider, model string, caps map[string]any) []string
	ThinkingFormat func(provider string, f shared.Format) string
	Clock          port.Clock
	KeyFormat      access.KeyFormat
	Logger         *slog.Logger
}

// ChatService implements the Chat, Media and CountTokens use cases.
type ChatService struct {
	d          Deps
	classifier routing.ErrorClassifier
	selector   routing.AccountSelector
	planner    *routing.ComboPlanner
	sticky     *routing.StickySessions
	speeds     *routing.Speeds // of the models, for "fastest" combos
	selectMu   sync.Mutex      // serializes account selection + bookkeeping (JS: selectionMutex)
	refreshMu  sync.Mutex      // one refresh at a time per process
	rotation   poolRotation
	probes     quotaProbes
	activity   *Activity
}

// NewChatService wires the service.
func NewChatService(d Deps, planner *routing.ComboPlanner) *ChatService {
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	act := newActivity()
	if d.Executor != nil {
		d.Executor = trackedExecutor{next: d.Executor, act: act}
	}
	return &ChatService{d: d, activity: act, classifier: routing.NewErrorClassifier(), planner: planner,
		sticky: routing.NewStickySessions(2 * time.Hour), speeds: routing.NewSpeeds()}
}

// Activity exposes the providers with calls in flight.
func (s *ChatService) Activity() *Activity { return s.activity }

// Planner exposes the combo planner so management can reset rotation state.
func (s *ChatService) Planner() *routing.ComboPlanner { return s.planner }

// Sticky exposes the session store of smart and fastest combos so management can reset it.
func (s *ChatService) Sticky() *routing.StickySessions { return s.sticky }

// request carries per-request state through combo recursion.
type request struct {
	cmd      ChatCommand
	settings settings.Settings
	keyID    string
	key      *access.APIKey
	started  time.Time
	// internal marks gateway-made calls (smart router, fusion panel/judge):
	// no token savers or prompt injection, which could break their contract.
	internal bool
}

// with returns a copy of req with another body/format (combo sub-requests).
func (r *request) with(format shared.Format, body map[string]any) *request {
	c := *r
	c.cmd.SourceFormat, c.cmd.Body = format, body
	c.cmd.ForwardHeaders = nil
	return &c
}

// Chat routes one inference request.
func (s *ChatService) Chat(ctx context.Context, cmd ChatCommand) (*ChatResult, error) {
	st, err := s.d.Settings.Get(ctx)
	if err != nil {
		return nil, err
	}
	key, err := s.authenticate(ctx, cmd.APIKey, st)
	if err != nil {
		return nil, err
	}
	res, err := s.chatAs(ctx, st, key, cmd, false)
	s.logRefusal("CHAT", err)
	return res, err
}

// ChatAsAdmin routes a request from a signed-in dashboard admin (the basic
// chat page): no API key, no per-key restrictions; token savers apply as for
// a client request.
func (s *ChatService) ChatAsAdmin(ctx context.Context, cmd ChatCommand) (*ChatResult, error) {
	st, err := s.d.Settings.Get(ctx)
	if err != nil {
		return nil, err
	}
	res, err := s.chatAs(ctx, st, nil, cmd, false)
	s.logRefusal("CHAT", err)
	return res, err
}

// chatAs routes an authenticated (or internal, key nil) chat request.
func (s *ChatService) chatAs(ctx context.Context, st settings.Settings, key *access.APIKey, cmd ChatCommand, internal bool) (*ChatResult, error) {
	modelStr, _ := cmd.Body["model"].(string)
	modelStr = stripContextMarker(strings.TrimSpace(modelStr))
	if modelStr == "" {
		return nil, newError(http.StatusBadRequest, "Missing model")
	}
	if cmd.CompactModel != "" {
		if key != nil && !s.keyAllows(ctx, key, modelStr) {
			return nil, newError(http.StatusForbidden, "API key is not allowed to use %q", modelStr)
		}
		modelStr = stripContextMarker(strings.TrimSpace(cmd.CompactModel))
	}
	if cmd.Body["model"] != modelStr {
		cmd.Body = maps.Clone(cmd.Body)
		cmd.Body["model"] = modelStr
	}

	// Check bypass patterns before any work (saves provider calls for
	// trivial CLI housekeeping requests like warmup, count, title extraction).
	if r := s.checkBypass(cmd, st.CCFilterNaming); r != nil {
		return r, nil
	}

	req := &request{cmd: cmd, settings: st, started: s.d.Clock.Now(), internal: internal}
	if key != nil {
		req.keyID, req.key = key.ID, key
	}

	// Authorize the requested target before any combo expansion or credential lookup.
	cb, err := s.d.Resolver.Combo(ctx, modelStr)
	if err != nil {
		return nil, err
	}
	if err := s.addGlobal(ctx, req); err != nil {
		return nil, err
	}
	if cb != nil {
		if !s.permits(ctx, key, access.Target{Combo: cb.Name}) {
			return nil, keyDenied(modelStr)
		}
		return s.runCombo(ctx, req, cb, nil, nil)
	}

	named := modelStr
	inj, err := s.d.Resolver.Injected(ctx, modelStr)
	if err != nil {
		return nil, err
	}
	if inj != nil {
		s.addOwn(req, inj)
		modelStr = inj.Model
	}
	ref, provider, err := s.d.Resolver.ModelRef(ctx, modelStr)
	if err != nil {
		return nil, toGatewayError(err)
	}
	bare := ref
	bare.Model, _, _ = translator.SplitThinkingSuffix(ref.Model)
	// A key may be allowed the model with instructions without the model itself.
	if !s.permits(ctx, key, access.Target{Model: bare}) && (inj == nil || !s.permits(ctx, key, access.Target{Combo: inj.Name})) {
		return nil, keyDenied(named)
	}
	if !internal {
		if res, ok, err := s.runAdapted(ctx, req, modelStr); ok {
			return res, err
		}
	}
	return s.runSingle(ctx, req, ref, provider)
}

// Authenticate checks the client key for read-only endpoints such as /v1/models.
func (s *ChatService) Authenticate(ctx context.Context, raw string) error {
	st, err := s.d.Settings.Get(ctx)
	if err != nil {
		return err
	}
	_, err = s.authenticate(ctx, raw, st)
	return err
}

// authenticate validates the client key. When RequireAPIKey is off a missing key
// is fine, but a key that IS sent and known is still checked (expiry, restrictions).
func (s *ChatService) authenticate(ctx context.Context, raw string, st settings.Settings) (*access.APIKey, error) {
	k, err := s.checkKey(ctx, raw, st)
	s.logRefusal("AUTH", err)
	return k, err
}

func (s *ChatService) checkKey(ctx context.Context, raw string, st settings.Settings) (*access.APIKey, error) {
	if raw == "" {
		if st.RequireAPIKey {
			return nil, newError(http.StatusUnauthorized, "Missing API key")
		}
		return nil, nil
	}
	// A key is known by its record alone: imported keys were signed elsewhere.
	k, err := s.d.Keys.GetByKey(ctx, raw)
	if errors.Is(err, shared.ErrNotFound) || err == nil && !k.Active && st.RequireAPIKey {
		if st.RequireAPIKey {
			return nil, newError(http.StatusUnauthorized, "Invalid API key")
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if k.ExpiresAt != nil && !k.ExpiresAt.After(s.d.Clock.Now()) {
		e := newError(http.StatusUnauthorized, "API key \"%s\" expired at %s.", firstNonEmpty(k.Name, k.ID), jsTime(*k.ExpiresAt))
		e.KeyCode = "key_expired"
		return nil, e
	}
	if err := s.checkKeyLimit(ctx, k); err != nil {
		return nil, err
	}
	return k, nil
}

// checkKeyLimit refuses a key that spent its limit for the current period.
func (s *ChatService) checkKeyLimit(ctx context.Context, k *access.APIKey) error {
	if k.Limit == nil || s.d.Usage == nil {
		return nil
	}
	start, end := k.Limit.Period(s.d.Clock.Now().Local())
	cost, tokens, err := s.d.Usage.KeyTotals(ctx, k.ID, start)
	if err != nil {
		return err
	}
	used := k.Limit.Used(cost, tokens)
	if used < k.Limit.Value {
		return nil
	}
	period, tail := k.Limit.Reset, " Raise the limit in the dashboard to continue."
	if period == "never" {
		period = "total"
	} else {
		tail = " Resets at " + jsTime(end) + "."
	}
	e := newError(http.StatusTooManyRequests, "API key \"%s\" reached its %s limit of %s (%s used).%s",
		firstNonEmpty(k.Name, k.ID), period, k.Limit.Amount(k.Limit.Value), k.Limit.Amount(used), tail)
	e.RetryAfter, e.KeyCode = end, "quota_exceeded"
	return e
}

// runSingle serves one provider/model, rotating accounts on credential errors.
func (s *ChatService) runSingle(ctx context.Context, req *request, ref catalog.ModelRef, p catalog.Provider) (*ChatResult, error) {
	var res *ChatResult
	err := s.withAccounts(ctx, req.settings, ref, p, func(conn *connection.Connection, acc accountState) *failure {
		var f *failure
		res, f = s.attempt(ctx, req, ref, p, conn, acc)
		return f
	})
	return res, err
}

// accountState tells an attempt where it stands in the account rotation.
type accountState struct {
	available int  // eligible accounts left, the current one included
	changed   bool // another account already failed this request
}

// optionalConn is the first active connection of a provider that needs none.
func (s *ChatService) optionalConn(ctx context.Context, provider string) *connection.Connection {
	conns, err := s.d.Connections.ListByProvider(ctx, provider)
	if err != nil {
		return nil
	}
	for _, c := range conns {
		if c.Active {
			return c
		}
	}
	return nil
}

// withAccounts runs fn with healthy accounts of provider p until one succeeds or
// the failure is not the credential's fault. It owns cooldowns and OAuth refresh.
func (s *ChatService) withAccounts(ctx context.Context, st settings.Settings, ref catalog.ModelRef, p catalog.Provider,
	fn func(conn *connection.Connection, acc accountState) *failure) error {

	if p.NoAuth {
		// A connection is optional: it only carries settings (a host, a proxy).
		if f := fn(s.optionalConn(ctx, p.ID), accountState{}); f != nil {
			return f.toError()
		}
		return nil
	}

	rules := rulesFrom(ctx)
	lockModel := ref.Model
	if rules != nil {
		lockModel = rules.lockModel
	}
	excluded := map[string]bool{}
	refreshed := map[string]bool{}
	var last *failure
	probed := false
	for {
		owner := p.ID // whose account serves the call
		conn, sel, err := s.pick(ctx, st, owner, lockModel, excluded)
		if err == nil && conn == nil && !sel.AllLocked && rules != nil && rules.fallback != "" {
			owner = rules.fallback
			if conn, sel, err = s.pick(ctx, st, owner, lockModel, excluded); conn != nil {
				s.info("AUTH", "%s reusing %s credentials", p.ID, owner)
			}
		}
		if err != nil {
			return err
		}
		if probeEvery[p.ID] > 0 && !probed {
			// A limit may have been reset at the provider: ask before giving
			// up, or on the side while another account serves the request.
			probed = true
			if conn == nil && sel.AllLocked {
				if s.recoverLocks(ctx, p.ID, lockModel) {
					continue
				}
			} else if conn != nil {
				go s.recoverLocks(context.WithoutCancel(ctx), p.ID, lockModel)
			}
		}
		if conn == nil {
			now := s.d.Clock.Now()
			if rules != nil {
				return rules.noAccount(p, sel, last, len(excluded) > 0, now)
			}
			switch {
			case sel.AllLocked:
				msg := sel.LastError
				if last != nil {
					msg = last.message
				}
				if msg == "" {
					msg = "Unavailable"
				}
				e := &Error{Status: http.StatusServiceUnavailable, RetryAfter: sel.RetryAfter, logged: true,
					Message: "[" + ref.String() + "] " + msg + " (" + routing.FormatRetryAfter(sel.RetryAfter, now) + ")"}
				s.warn("AUTH", "%s | all accounts locked for %s (%s)", p.ID, ref.Model, routing.FormatRetryAfter(sel.RetryAfter, now))
				s.warn("CHAT", "%s", loggedError(e.Message, ""))
				return e
			case len(excluded) == 0:
				return newError(http.StatusNotFound, "No active credentials for provider: %s", p.ID)
			case last != nil:
				return last.toError()
			default:
				return newError(http.StatusServiceUnavailable, "All accounts unavailable")
			}
		}

		if conn.NeedsRefresh(s.d.Clock.Now(), RefreshLead) && !refreshed[conn.ID] {
			refreshed[conn.ID] = true
			if c, err := s.refresh(ctx, p, conn.ID, conn.AccessToken); err == nil {
				conn = c
			} else {
				s.warn("TOKEN", "%s | refresh failed for %s: %s", p.ID, conn.DisplayName(), loggedError(err.Error(), conn.RefreshToken))
			}
		}

		if rules != nil && rules.usable != nil {
			// Skipped without a cooldown: the account stays usable for chat.
			if why := rules.usable(conn); why != "" {
				excluded[conn.ID] = true
				if last == nil {
					last = &failure{status: http.StatusForbidden, message: why}
				}
				continue
			}
		}

		f := fn(conn, accountState{available: sel.Available, changed: last != nil})
		if f == nil {
			s.onSuccess(ctx, conn.ID, lockModel)
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// An OAuth 401 usually means an expired token: refresh once and retry the same account.
		denied := f.status == http.StatusUnauthorized || rules != nil && f.status == http.StatusForbidden
		if denied && conn.AuthType == connection.AuthOAuth && conn.RefreshToken != "" && !refreshed[conn.ID] {
			refreshed[conn.ID] = true
			if _, err := s.refresh(ctx, p, conn.ID, conn.AccessToken); err == nil {
				s.d.Logger.Info("🔑 TOKEN REFRESHED · " + ref.String() + " · ACC:" + conn.DisplayName())
				continue
			}
		}

		if rules != nil && rules.untracked || rules.isClientFault(f.status) {
			return f.toError()
		}

		d := s.classifier.Classify(f.status, f.message, conn.BackoffLevel, owner)
		if f.status == 0 { // network error: transient, try another account
			d = routing.FallbackDecision{ShouldFallback: true, Cooldown: routing.TransientCooldown, NewBackoffLevel: conn.BackoffLevel}
		}
		if wait := f.resetsAt.Sub(s.d.Clock.Now()); !f.resetsAt.IsZero() && wait > 0 {
			// Exact reset from the provider overrides the backoff. Antigravity and
			// Claude windows are exact, the others keep the generic cap.
			if p.ID != "antigravity" && p.ID != "claude" {
				wait = min(wait, routing.MaxRateLimitCooldown)
			}
			d = routing.FallbackDecision{ShouldFallback: true, Cooldown: wait}
		}
		if d.RequestScoped || !d.ShouldFallback {
			return f.toError()
		}
		s.onFailure(ctx, conn.ID, lockModel, d, f)
		s.warn("AUTH", "%s locked %s for %ds [%d]", conn.DisplayName(), lockModel, int(d.Cooldown.Round(time.Second).Seconds()), f.status)
		if rules != nil && (rules.single || rules.billable && f.status != http.StatusUnauthorized &&
			f.status != http.StatusForbidden && f.status != http.StatusTooManyRequests) {
			return f.toError()
		}
		s.warn("FALLBACK", "⇄ ACC:%s UNAVAILABLE (%d) → NEXT ACCOUNT", conn.DisplayName(), f.status)
		excluded[conn.ID] = true
		last = f
	}
}

// refresh exchanges the connection's refresh token and persists the new tokens.
// used is the access token the caller saw: when the stored token differs,
// another request already refreshed it and no exchange is made.
func (s *ChatService) refresh(ctx context.Context, p catalog.Provider, connID, used string) (*connection.Connection, error) {
	if s.d.Refresher == nil {
		return nil, errors.New("provider has no OAuth configuration")
	}
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	c, err := s.d.Connections.Get(ctx, connID)
	if err != nil {
		return nil, err
	}
	// Another request may have refreshed it while we waited.
	if c.AccessToken != used {
		return c, nil
	}
	// Prefer the connection-aware refresh (providerSpecificData, apiKey) when
	// the refresher supports it, so Kiro/ChatGPT/Google-AI-Plan flows work.
	var t connection.Tokens
	if rc, ok := s.d.Refresher.(interface {
		RefreshConnection(ctx context.Context, p catalog.Provider, c *connection.Connection) (connection.Tokens, error)
	}); ok {
		t, err = rc.RefreshConnection(ctx, p, c)
	} else {
		t, err = s.d.Refresher.Refresh(ctx, p, c.RefreshToken)
	}
	if err != nil {
		return nil, err
	}
	s.selectMu.Lock()
	defer s.selectMu.Unlock()
	c, err = s.d.Connections.Get(ctx, connID)
	if err != nil {
		return nil, err
	}
	c.ApplyTokens(t, s.d.Clock.Now())
	return c, s.d.Connections.Save(ctx, c)
}

// pick selects an account and records round-robin bookkeeping atomically.
func (s *ChatService) pick(ctx context.Context, st settings.Settings, provider, model string,
	excluded map[string]bool) (*connection.Connection, routing.Selection, error) {

	s.selectMu.Lock()
	defer s.selectMu.Unlock()
	conns, err := s.d.Connections.ListByProvider(ctx, provider)
	if err != nil {
		return nil, routing.Selection{}, err
	}
	strategy, sticky := st.AccountStrategyFor(provider)
	now := s.d.Clock.Now()
	rules := rulesFrom(ctx)
	conns = slices.DeleteFunc(slices.Clone(conns), func(c *connection.Connection) bool { return !rules.allows(c) })
	if c := rules.pickPreferred(conns, model, excluded, now); c != nil {
		s.info("AUTH", "%s | pinned to %s", provider, c.DisplayName())
		return c, routing.Selection{Connection: c, Available: len(conns)}, nil
	}
	sel := s.selector.Pick(conns, model, excluded, strategy, sticky, now)
	if sel.Connection == nil {
		return nil, sel, nil
	}
	if strategy == routing.RoundRobin {
		sel.Connection.RecordUse(now, sel.Sticky)
		if err := s.d.Connections.Save(ctx, sel.Connection); err != nil {
			return nil, sel, err
		}
	}
	return sel.Connection, sel, nil
}

func (s *ChatService) onSuccess(ctx context.Context, connID, model string) {
	s.selectMu.Lock()
	defer s.selectMu.Unlock()
	// Read again: another request may have changed it. Most have nothing to clear.
	if ok, err := s.d.Connections.Untroubled(ctx, connID); ok || err != nil {
		return
	}
	c, err := s.d.Connections.Get(ctx, connID)
	if err != nil {
		return
	}
	if c.MarkSuccess(model, s.d.Clock.Now()) {
		if err := s.d.Connections.Save(ctx, c); err != nil {
			s.d.Logger.Error("save connection", "err", err)
		}
	}
}

func (s *ChatService) onFailure(ctx context.Context, connID, model string, d routing.FallbackDecision, f *failure) {
	s.selectMu.Lock()
	defer s.selectMu.Unlock()
	c, err := s.d.Connections.Get(ctx, connID)
	if err != nil {
		return
	}
	now := s.d.Clock.Now()
	c.CoolDown(model, now.Add(d.Cooldown), d.NewBackoffLevel, f.status, f.message, now)
	if err := s.d.Connections.Save(ctx, c); err != nil {
		s.d.Logger.Error("save connection", "err", err)
	}
}

// failure is a failed upstream attempt.
type failure struct {
	status     int // 0 = network error
	message    string
	retryAfter string
	resetsAt   time.Time
}

func (f *failure) toError() error {
	status := f.status
	if status == 0 {
		status = http.StatusBadGateway
	}
	return &Error{Status: status, Message: f.message, Upstream: true}
}

// Resolver returns the provider/model resolver.
func (s *ChatService) Resolver() *Resolver { return s.d.Resolver }

// SetRequestLog enables per-request debug files.
func (s *ChatService) SetRequestLog(l port.RequestLog) { s.d.RequestLog = l }

func (s *ChatService) upstreamCall(ctx context.Context, req *request, p catalog.Provider, model string,
	conn *connection.Connection) port.UpstreamCall {
	if ov, ok := req.settings.ProviderOverrides[p.ID]; ok && len(ov.Headers) > 0 {
		h := maps.Clone(p.Headers)
		if h == nil {
			h = map[string]string{}
		}
		for k, v := range ov.Headers {
			h[k] = v
		}
		p.Headers = h
	}
	call := port.UpstreamCall{Provider: p, Model: model, Proxy: s.proxyRoute(ctx, req.settings, p, conn), ClientHeaders: req.cmd.SessionHeaders}
	if conn != nil {
		call.ConnectionID = conn.ID
		call.Secret = callSecret(p, conn)
		call.Options = conn.Options
		call.Bearer = conn.AuthType == connection.AuthOAuth
		call.Lease = conn.AuthType == connection.AuthLease
		if call.Bearer {
			call.APIKey = conn.APIKey
		}
		if host := strings.TrimRight(conn.Options["baseUrl"], "/"); host != "" && p.ID == "ollama-local" {
			call.Provider.BaseURL = strings.TrimSuffix(host, "/v1") + "/v1/chat/completions"
		}
	}
	return call
}

// applyProviderThinking sets the operator's reasoning mode for a provider when
// the client asked for none (9router chatCore providerThinking).
func applyProviderThinking(body map[string]any, mode string) {
	switch {
	case mode == "" || mode == "auto":
	case mode == "on" || mode == "off":
		if body["thinking"] != nil {
			return
		}
		if mode == "on" {
			body["thinking"] = map[string]any{"type": "enabled", "budget_tokens": 10000}
		} else {
			body["thinking"] = map[string]any{"type": "disabled"}
		}
	case body["reasoning_effort"] == nil:
		body["reasoning_effort"] = mode
	}
}

// claudeProviderID names p the way the Claude request rules know it.
func claudeProviderID(p catalog.Provider) string {
	if p.Custom {
		return "anthropic-compatible-" + p.ID
	}
	return p.ID
}

// finalizeClaude applies the Claude request rules, and disguises the client's
// tool names for a signed-in Claude account.
func finalizeClaude(p catalog.Provider, dst shared.Format, conn *connection.Connection, body map[string]any, sessionID string) (map[string]any, map[string]string) {
	if dst != shared.FormatClaude || (p.ID != "claude" && !p.Custom) {
		return body, nil
	}
	oauth, connID := false, ""
	if conn != nil {
		oauth, connID = strings.Contains(conn.Secret(), "sk-ant-oat"), conn.ID
	}
	body = upstream.FinalizeClaudeRequest(body, claudeProviderID(p), dst, oauth, p.BaseURL, connID, sessionID)
	if p.ID == "claude" && oauth {
		return upstream.CloakClaudeTools(body)
	}
	return body, nil
}

// attempt performs one upstream chat call with one connection (nil for no-auth providers).
func (s *ChatService) attempt(ctx context.Context, req *request, ref catalog.ModelRef, p catalog.Provider,
	conn *connection.Connection, acc accountState) (result *ChatResult, failed *failure) {

	// Multi-endpoint providers: use the transport matching the client format
	// (or the model's target format) so the request needs no translation.
	asked := ref.String()
	level, hasLevel := "", false
	if !ownSuffix[p.Executor] {
		ref.Model, level, hasLevel = translator.SplitThinkingSuffix(ref.Model)
	}
	p = p.ForSource(req.cmd.SourceFormat, ref.Model)
	src, dst := req.cmd.SourceFormat, p.Format
	stream, _ := req.cmd.Body["stream"].(bool)

	// A custom model may name a different upstream id.
	wire := upstreamModel(p, ref.Model, req.cmd.Body)
	var strip []string
	if m, ok := p.Model(ref.Model); ok && m.Kind == "" {
		strip = m.Strip
	}
	connID := ""
	if conn != nil {
		connID = conn.ID
	}
	console := s.startAttempt(req, ref, p, conn)
	detail := s.newDetail(req, ref, connID, stream)
	detail.asked = asked
	defer func() {
		if failed != nil && ctx.Err() == nil {
			secret := ""
			if conn != nil {
				secret = callSecret(p, conn)
			}
			s.logFailure(console, failed, secret)
			detail.save(cmp.Or(failed.status, http.StatusBadGateway), usage.TokenUsage{}, 0)
		}
	}()
	scope := reasoningScope(req.cmd, p, wire, conn, src, dst, acc.changed)
	wireStream := stream || p.ForceStream
	passthrough := nativePassthrough(req.cmd.ClientTool, p, src, dst)
	caps := s.modelCaps(ctx, p, ref.Model)
	body := maps.Clone(req.cmd.Body)
	if !passthrough {
		body = dropUnsupportedMedia(src, body, caps)
	}
	if scope != nil {
		body = upstream.IsolateThinkingBlocks(body, scope)
	}
	body["model"] = wire
	if hasLevel {
		translator.SetThinkingLevel(src, body, level)
	}
	applyProviderThinking(body, req.settings.ProviderThinking[p.ID].Mode)
	client := maps.Clone(body)
	stripContentTypes(body, strip)
	delete(body, "_compact") // /responses/compact marker, read from ClientBody
	saverOn := s.d.Saver != nil && !req.internal
	var rtk *tokensaver.RTKStats
	if saverOn && dst == shared.FormatCursor && req.settings.RTKEnabled && !req.cmd.DisableTokenSaver {
		// Cursor's translation turns tool results into plain user text.
		body, rtk = tokensaver.CompressSource(body)
	}
	if !passthrough {
		var err error
		if body, err = s.d.Translator.TranslateRequest(src, dst, wire, body, wireStream); err != nil {
			return nil, &failure{status: http.StatusBadRequest, message: "translate request: " + err.Error()}
		}
	}
	if !passthrough {
		body = s.shapeForModel(p, src, dst, ref.Model, level, client, body, caps)
	}
	if removed := dedupeTools(body, req.cmd.ClientTool, wire); len(removed) > 0 {
		s.d.Logger.Debug("🔍 [TOOLDEDUP] stripped " + strings.Join(removed, ", "))
	}
	s.logRequest(console, req, src, dst, passthrough, stream, conn, body)
	if dst == shared.FormatOpenAI {
		injectReasoningContent(p.ID, ref.Model, body)
		if p.ForceStream {
			body["stream"] = true
		}
		if wireStream {
			// Ask OpenAI-compatible upstreams to report usage in the final chunk.
			so := maps.Clone(asMap(body["stream_options"]))
			if so == nil {
				so = map[string]any{}
			}
			so["include_usage"] = true
			body["stream_options"] = so
		} else {
			delete(body, "stream_options")
		}
	}
	if saverOn {
		saved := s.d.Saver.Apply(ctx, tokensaver.Input{Body: body, Format: dst, Provider: ref.Provider, Model: ref.Model, Wire: wire,
			Settings: req.settings, Enabled: !req.cmd.DisableTokenSaver, RTK: rtk})
		body = saved.Body
		if len(saved.Flags) > 0 {
			s.line(console.tag, "⚙", "%s", strings.Join(saved.Flags, " · "))
		}
		detail.setPxpipe(saved.Pxpipe)
	}
	if passthrough && req.cmd.ClientTool == "claude" {
		body = anchorClaudeCache(body)
	}
	body = prepareThinking(body, scope, p)
	sessionID := req.cmd.SessionID
	if sessionID == "" {
		sessionID = req.cmd.SessionHeaders["x-claude-code-session-id"]
	}
	body, toolNameMap := finalizeClaude(p, dst, conn, body, sessionID)
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, &failure{status: http.StatusBadRequest, message: err.Error()}
	}

	var rl port.RequestLogSession
	if s.d.RequestLog != nil && !req.internal {
		if rl = s.d.RequestLog.Start(src, dst, wire); rl != nil {
			rl.Client(req.cmd.Endpoint, req.cmd.Body)
			if src != shared.FormatOpenAI && !passthrough {
				if mid, err := s.d.Translator.TranslateRequest(src, shared.FormatOpenAI, wire, maps.Clone(req.cmd.Body), wireStream); err == nil {
					rl.OpenAI(mid)
				}
			}
			rl.Target(p.ID, raw)
		}
	}

	call := s.upstreamCall(ctx, req, p, wire, conn)
	call.Body, call.Stream = raw, wireStream
	call.ClientKey, call.SourceFormat, call.ClientBody = req.cmd.APIKey, src, req.cmd.Body
	call.AvailableAccounts, call.AccountChanged = acc.available, acc.changed
	if src == dst {
		call.Headers = req.cmd.ForwardHeaders
	}

	resp, err := s.d.Executor.Execute(ctx, call)
	if err != nil {
		if rl != nil {
			rl.Error("upstream request failed: " + err.Error())
		}
		return nil, &failure{status: 0, message: "upstream request failed: " + err.Error()}
	}
	if resp.Status >= 400 {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if rl != nil {
			rl.Provider(resp.Status, b)
		}
		return nil, &failure{status: resp.Status, message: extractErrorMessage(b), retryAfter: resp.RetryAfter, resetsAt: resp.ResetsAt}
	}

	if scope != nil && (scope.Capture || scope.TrackIssuer) && !scope.Policy.CaptureInExecutor &&
		p.Executor != catalog.ExecutorAntigravity && p.Executor != catalog.ExecutorClaude {
		switch {
		case scope.Policy.Adapter == "responses":
			resp = upstream.CaptureReasoning(resp, scope)
		case scope.Policy.Adapter == "claude":
			resp = upstream.CaptureClaudeThinking(resp, scope, scope.SourceFormat != string(shared.FormatClaude))
		case scope.Policy.Adapter == "chat" || scope.Gemini:
			resp = upstream.CaptureSignedTurns(resp, scope)
		}
	}

	rec := usage.Record{
		Timestamp: req.started, Provider: ref.Provider, Model: ref.Model, ConnectionID: connID,
		APIKeyID: req.keyID, Endpoint: req.cmd.Endpoint, Status: resp.Status, Stream: stream,
	}

	if stream && strings.Contains(resp.ContentType, "text/event-stream") {
		refused, up := firstEventError(resp.Body)
		if refused != nil {
			up.Close()
			if rl != nil {
				rl.Error("the upstream's stream began with an error: " + refused.message)
			}
			return nil, refused
		}
		if rl != nil {
			up = rl.ProviderStream(up)
		}
		out := s.pipeStream(up, s.d.Translator.ForRequest(src, req.cmd.Body).NewStreamTranslator(dst, src, ref.Model), rec, toolNameMap, console, detail)
		if rl != nil {
			out = rl.ConvertedStream(out)
		}
		return &ChatResult{Status: resp.Status, Stream: out, Routed: ref.String()}, nil
	}

	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if rl != nil {
		rl.Provider(resp.Status, b)
	}
	if errors.Is(err, port.ErrUpstreamStalled) {
		return nil, &failure{status: http.StatusGatewayTimeout, message: err.Error()}
	}
	if err != nil {
		return nil, &failure{status: 0, message: "read upstream body: " + err.Error()}
	}
	if len(toolNameMap) > 0 && dst == shared.FormatClaude {
		var v map[string]any
		if json.Unmarshal(b, &v) == nil {
			if nv := upstream.DecloakToolNames(v, toolNameMap); nv != nil {
				if nb, err := json.Marshal(nv); err == nil {
					b = nb
				}
			}
		}
	}
	// Provider forced streaming while the client wants JSON: aggregate the SSE.
	if strings.Contains(resp.ContentType, "text/event-stream") && src == shared.FormatOpenAIResponses && dst == src {
		// Same dialect on both sides: keep every output item (reasoning included).
		b = responsesSSEToJSON(b)
	} else if strings.Contains(resp.ContentType, "text/event-stream") {
		agg, f := forcedSSEToJSON(s.d.Translator, dst, ref.Model, b)
		if f != nil {
			return nil, f
		}
		b, dst = agg, shared.FormatOpenAI
	}
	out, tokens, err := s.d.Translator.ForRequest(src, req.cmd.Body).TranslateResponse(dst, src, ref.Model, b)
	if err != nil {
		return nil, &failure{status: http.StatusBadGateway, message: "translate response: " + err.Error()}
	}
	rec.Tokens = tokens
	s.recordUsage(rec, console.tag, 0)
	detail.save(resp.Status, tokens, 0)
	detail.timed(tokens, 0)
	if rl != nil {
		rl.Converted(out)
	}
	return &ChatResult{Status: resp.Status, JSON: out, Routed: ref.String()}, nil
}

// pipeStream translates upstream SSE into client SSE in a goroutine. Usage is
// recorded when the stream ends. Closing the returned reader (client gone)
// stops the goroutine and closes the upstream body.
func (s *ChatService) pipeStream(up io.ReadCloser, tr port.StreamTranslator, rec usage.Record, toolNameMap map[string]string, console attemptLog, detail *requestDetail) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() {
		defer up.Close()
		var werr error
		var ttft, text time.Duration // until the first event, until the first text
		var chars int                // of the answer, in case the provider reports no usage
		err := readSSE(up, func(ev port.SSEEvent) error {
			if ttft == 0 {
				ttft = max(s.d.Clock.Now().Sub(rec.Timestamp), time.Millisecond)
			}
			if len(toolNameMap) > 0 {
				var v map[string]any
				if json.Unmarshal([]byte(ev.Data), &v) == nil {
					if nv := upstream.DecloakStreamChunk(v, toolNameMap); nv != nil {
						if nb, err := json.Marshal(nv); err == nil {
							ev.Data = string(nb)
						}
					}
				}
			}
			if strings.HasPrefix(ev.Data, "{") {
				if v, ok := ev.Object(); ok { // once, for the translator as well
					ev.JSON = v
					chars += answerChars(v)
					if text == 0 && chars > 0 {
						text = max(s.d.Clock.Now().Sub(detail.started), time.Millisecond)
					}
				}
			}
			out, err := tr.Event(ev)
			if err != nil {
				return err
			}
			if len(out) > 0 {
				_, werr = pw.Write(out)
				return werr
			}
			return nil
		})
		if err == nil && werr == nil {
			if tail := tr.Finish(); len(tail) > 0 {
				_, werr = pw.Write(tail)
			}
		}
		rec.Tokens = tr.Usage()
		if rec.Tokens.Input()+rec.Tokens.Completion == 0 && err == nil {
			rec.Tokens = usage.TokenUsage{Prompt: detail.inputEstimate(), Completion: int64(chars+3) / 4}
		}
		if err != nil && werr == nil {
			s.d.Logger.Error(fmt.Sprintf("%s ✗ ERROR: %s · %s · %dms", console.tag, loggedError(err.Error(), ""), console.target,
				s.d.Clock.Now().Sub(console.started).Milliseconds()))
		}
		s.recordUsage(rec, console.tag, ttft)
		detail.save(rec.Status, rec.Tokens, ttft)
		if err == nil && werr == nil && text > 0 {
			detail.timed(rec.Tokens, text)
		}
		if err != nil {
			pw.CloseWithError(err)
			return
		}
		pw.Close()
	}()
	return pr
}

// recordUsage closes a served request: rec.Timestamp is its start and becomes
// its end, the moment the usage counts from.
func (s *ChatService) recordUsage(rec usage.Record, tag string, ttft time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	now := s.d.Clock.Now()
	rec.LatencyMs = now.Sub(rec.Timestamp).Milliseconds()
	rec.Timestamp = now
	if s.d.Pricing != nil {
		if p, ok, err := s.d.Pricing.Get(ctx, rec.Provider, rec.Model); err == nil && ok {
			rec.Cost = p.Cost(rec.Tokens)
		}
	}
	if s.d.Usage != nil && rec.Countable() {
		if err := s.d.Usage.Append(ctx, rec); err != nil {
			s.d.Logger.Error("record usage", "err", err)
		}
		s.activity.recorded()
	}
	s.line(tag, "📊", "%s", doneLine(rec, ttft))
}

// readSSE parses a text/event-stream body and calls fn per event.
func readSSE(r io.Reader, fn func(port.SSEEvent) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	var ev port.SSEEvent
	var data []string
	flush := func() error {
		if len(data) == 0 && ev.Event == "" {
			return nil
		}
		ev.Data = strings.Join(data, "\n")
		err := fn(ev)
		ev, data = port.SSEEvent{}, data[:0]
		return err
	}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if err := flush(); err != nil {
				return err
			}
		case strings.HasPrefix(line, ":"):
			// comment / keep-alive
		case strings.HasPrefix(line, "event:"):
			ev.Event = strings.TrimSpace(line[len("event:"):])
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(line[len("data:"):], " "))
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return flush()
}

func toGatewayError(err error) error {
	var ge *Error
	if errors.As(err, &ge) {
		return ge
	}
	switch {
	case errors.Is(err, shared.ErrInvalid):
		return &Error{Status: http.StatusBadRequest, Message: strings.TrimPrefix(err.Error(), shared.ErrInvalid.Error()+": ")}
	case errors.Is(err, shared.ErrNotFound):
		return &Error{Status: http.StatusNotFound, Message: strings.TrimPrefix(err.Error(), shared.ErrNotFound.Error()+": ")}
	}
	return err
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// stripContentTypes removes the content kinds a model cannot take (catalog
// Model.Strip), as 9router translator/index.js stripContentTypes does. An
// emptied content array becomes "" so the turn keeps its role.
func stripContentTypes(body map[string]any, strip []string) {
	if len(strip) == 0 {
		return
	}
	drop := func(kind any) bool {
		switch kind {
		case "image_url", "image":
			return slices.Contains(strip, "image")
		case "audio_url", "input_audio":
			return slices.Contains(strip, "audio")
		}
		return false
	}
	msgs, _ := body["messages"].([]any)
	for _, raw := range msgs {
		m, _ := raw.(map[string]any)
		parts, ok := m["content"].([]any)
		if !ok {
			continue
		}
		kept := make([]any, 0, len(parts))
		for _, p := range parts {
			if part, _ := p.(map[string]any); !drop(part["type"]) {
				kept = append(kept, p)
			}
		}
		if m["content"] = kept; len(kept) == 0 {
			m["content"] = ""
		}
	}
}

// reasoningScope builds the thinking replay scope for one upstream attempt.
func reasoningScope(cmd ChatCommand, p catalog.Provider, model string, conn *connection.Connection,
	src, dst shared.Format, accountChanged bool) *upstream.ThinkingScope {
	headers := cmd.SessionHeaders
	if headers == nil {
		headers = map[string]string{}
	}
	opts := map[string]string{}
	if conn != nil && conn.Options != nil {
		opts = conn.Options
	}
	psd := map[string]any{}
	if raw := opts[connection.OAuthPSDOptionsKey]; raw != "" {
		_ = json.Unmarshal([]byte(raw), &psd)
	}
	get := func(key string) string {
		if v, ok := psd[key].(string); ok && v != "" {
			return v
		}
		return opts[key]
	}
	connID := ""
	if conn != nil {
		connID = conn.ID
	}
	return upstream.ReasoningScope(upstream.ThinkingScopeInput{
		Provider: p.ID, Model: model, ConnectionID: connID, APIKey: cmd.APIKey,
		Headers: headers, Body: cmd.Body, SourceFormat: src, TargetFormat: dst,
		AccountChanged: accountChanged,
		WorkspaceID:    get("workspaceId"), ChatGPTAccountID: get("chatgptAccountId"),
		AccountID: get("accountId"), ProjectID: get("projectId"),
		ProviderProjectID: get("projectId"),
	})
}

// prepareThinking restores stored signatures after translation and savers,
// matching chatCore.js. Executors that own their dialect (Claude, Codex,
// Antigravity) do this themselves; the rest are handled here.
func prepareThinking(body map[string]any, scope *upstream.ThinkingScope, p catalog.Provider) map[string]any {
	if scope == nil {
		return body
	}
	if p.Executor == catalog.ExecutorAntigravity || p.Executor == catalog.ExecutorClaude || p.Executor == catalog.ExecutorCodex ||
		scope.Codex {
		return body
	}
	if scope.Policy.Adapter == "claude" {
		upstream.PrepareClaudeTurns(body, scope)
		upstream.AddDefaultThinkingClaude(body, scope.Policy.TextOnly)
		return body
	}
	if scope.Policy.Adapter == "responses" {
		if input, ok := body["input"].([]any); ok {
			cp := maps.Clone(body)
			cp["input"] = upstream.PrepareReasoningInput(input, scope, body)
			return cp
		}
		return body
	}
	upstream.PrepareSignedTurns(body, scope)
	upstream.CompleteImportedToolHistory(body, scope)
	return body
}
