package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/routing"
)

// accountRules adjusts withAccounts for the media endpoints: 9router serves
// each of them with its own account loop (src/sse/handlers/*.js).
type accountRules struct {
	// label names the route in the "all accounts locked" answer.
	label string
	// lockModel scopes the cooldown ("websearch:tavily"), so a failed search
	// does not take a shared chat key offline.
	lockModel string
	// prefer is used first when it is available (x-connection-id).
	prefer string
	// authType limits the accounts to one kind ("" = any).
	authType connection.AuthType
	// fallback names a provider whose accounts serve when there is none left.
	fallback string
	// billable: the upstream may have created the job already, so only the
	// errors it rejects beforehand (auth, quota) move to another account.
	billable bool
	// single: one attempt with one account (video polls, voice lists).
	single bool
	// untracked: a failure says nothing about the account.
	untracked bool
	// clientFaults are answered as they are, without a cooldown.
	clientFaults []int
	// usable returns why an account cannot serve this service ("" = it can).
	usable func(*connection.Connection) string
}

type accountRulesKey struct{}

func rulesFrom(ctx context.Context) *accountRules {
	r, _ := ctx.Value(accountRulesKey{}).(*accountRules)
	return r
}

func (r *accountRules) allows(c *connection.Connection) bool {
	return r == nil || r.authType == "" || c.AuthType == r.authType
}

// pickPreferred returns the pinned account when it can serve now.
func (r *accountRules) pickPreferred(conns []*connection.Connection, model string, excluded map[string]bool, now time.Time) *connection.Connection {
	if r == nil || r.prefer == "" {
		return nil
	}
	for _, c := range conns {
		if c.ID == r.prefer && c.Active && !excluded[c.ID] && !c.IsLockedFor(model, now) {
			return c
		}
	}
	return nil
}

// noAccount is the answer when no account is left.
func (r *accountRules) noAccount(p catalog.Provider, sel routing.Selection, last *failure, tried bool, now time.Time) *Error {
	switch {
	case sel.AllLocked && !r.single:
		status, msg := sel.LastStatus, sel.LastError
		if last != nil {
			status, msg = last.status, last.message
			if status == 0 {
				status = http.StatusBadGateway
			}
		}
		if status == 0 {
			status = http.StatusServiceUnavailable
		}
		return &Error{Status: status, RetryAfter: sel.RetryAfter, Shape: ShapeMessage,
			Message: "[" + r.label + "] " + firstNonEmpty(msg, "Unavailable") + " (" + routing.FormatRetryAfter(sel.RetryAfter, now) + ")"}
	case last != nil:
		e := last.toError().(*Error)
		e.Upstream = false
		return e
	case tried:
		return newError(http.StatusServiceUnavailable, "All accounts unavailable")
	}
	return newError(http.StatusBadRequest, "No credentials for provider: %s", p.ID)
}

// noImagePlan refuses ChatGPT Free accounts: their image tool is removed on
// the server (imageProviders/codex.js canUseCredentials). The token's claims
// win over the stored plan, which goes stale; an unknown plan is allowed.
func noImagePlan(c *connection.Connection) string {
	psd := map[string]any{}
	if raw := c.Options[connection.OAuthPSDOptionsKey]; raw != "" {
		_ = json.Unmarshal([]byte(raw), &psd)
	}
	id, _ := psd["idToken"].(string)
	plan := firstNonEmpty(planClaim(c.AccessToken), planClaim(id))
	if plan == "" {
		if plan, _ = psd["chatgptPlanType"].(string); plan == "" {
			plan = c.Options["chatgptPlanType"]
		}
	}
	if plan == "free" {
		return "No account entitled to image generation (ChatGPT Free plans are not supported)"
	}
	return ""
}

func planClaim(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(strings.NewReplacer("+", "-", "/", "_").Replace(parts[1]), "="))
	if err != nil {
		return ""
	}
	var v struct {
		Auth struct {
			Plan string `json:"chatgpt_plan_type"`
		} `json:"https://api.openai.com/auth"`
	}
	_ = json.Unmarshal(b, &v)
	return v.Auth.Plan
}

func (r *accountRules) isClientFault(status int) bool {
	return r != nil && slices.Contains(r.clientFaults, status)
}
