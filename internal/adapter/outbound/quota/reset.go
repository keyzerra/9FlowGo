package quota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Quota resets an account can spend: Claude's free "limit reset" grants and
// Codex rate-limit reset credits (9router usage/claude.js, usage/codex.js).

var _ port.QuotaResetter = (*Fetcher)(nil)

const claudeCLIAgent = "claude-cli/2.1.337 (external, cli)"

var grantID = regexp.MustCompile(`^[a-z0-9_-]{1,40}$`)

func (f *Fetcher) with(q port.QuotaRequest) *Fetcher {
	call := *f
	call.req = q
	if q.Client != nil {
		call.Client = q.Client
	}
	return &call
}

// ClaudeReset spends one grant, which refills the limits it lists.
func (f *Fetcher) ClaudeReset(ctx context.Context, q port.QuotaRequest, grant, requestID string) (map[string]any, error) {
	if q.AccessToken == "" {
		return nil, errors.New("No Claude access token available. Please re-authorize the connection.")
	}
	if !grantID.MatchString(grant) {
		return nil, errors.New("Invalid reset grant id.")
	}
	f = f.with(q)
	h := map[string]string{"Authorization": "Bearer " + q.AccessToken, "anthropic-beta": "oauth-2025-04-20",
		"anthropic-version": "2023-06-01", "User-Agent": claudeCLIAgent, "Content-Type": "application/json"}
	profile, err := f.doJSON(ctx, http.MethodGet, f.url("claude.profile"), h, nil)
	if err != nil {
		return nil, err
	}
	org := str(obj(profile.json["organization"])["uuid"])
	if profile.status >= 300 || org == "" {
		return nil, fmt.Errorf("Cannot resolve Claude organization (%d).", profile.status)
	}
	body, _ := json.Marshal(map[string]any{"program": "cedar_ember", "grant_id": grant, "request_id": requestID})
	r, err := f.doJSON(ctx, http.MethodPost, strings.ReplaceAll(f.url("claude.reset"), "{org_id}", url.PathEscape(org)), h, body)
	if err != nil {
		return nil, err
	}
	read := claudeReadOf(q.AccessToken) // the next read must show the refilled limits
	read.mu.Lock()
	read.result = nil
	read.mu.Unlock()
	return result{"ok": r.status < 300 && r.json["result"] == "reset", "status": r.status, "result": r.json["result"],
		"reason": r.json["reason"], "resetsLeft": r.json["resets_left"], "message": obj(r.json["error"])["message"]}, nil
}

// CodexCredits lists the reset credits of an account.
func (f *Fetcher) CodexCredits(ctx context.Context, q port.QuotaRequest) (map[string]any, error) {
	if q.AccessToken == "" {
		return nil, errors.New("No Codex access token available. Please re-authorize the connection.")
	}
	f = f.with(q)
	h := map[string]string{"Authorization": "Bearer " + q.AccessToken, "Accept": "application/json",
		"OpenAI-Beta": "codex-1", "originator": "codex_cli_rs"}
	psd := f.providerPSD(q.Options)
	if id := firstStr(psdStr(psd, "workspaceId"), psdStr(psd, "accountId"), psdStr(psd, "chatgptAccountId")); id != "" {
		h["ChatGPT-Account-ID"] = id
	}
	r, err := f.doJSON(ctx, http.MethodGet, f.url("codex.credits"), h, nil)
	if err != nil {
		return nil, err
	}
	if r.status >= 300 {
		msg := first(r.json, "message", "error", "detail")
		text := firstStr(str(msg), str(obj(msg)["message"]))
		if text == "" && msg != nil {
			b, _ := json.Marshal(msg)
			text = string(b)
		}
		return nil, errors.New(firstStr(text, fmt.Sprintf("Codex reset credits API unavailable (%d).", r.status)))
	}
	credits := []any{}
	for _, it := range arr(r.json["credits"]) {
		c := obj(it)
		credits = append(credits, map[string]any{"status": firstStr(str(c["status"]), "unknown"),
			"grantedAt": resetTime(first(c, "granted_at", "grantedAt")), "expiresAt": resetTime(first(c, "expires_at", "expiresAt"))})
	}
	return result{"availableCount": max(0, numOr(first(r.json, "available_count", "availableCount"), 0)), "credits": credits}, nil
}

// CodexConsume spends one credit. redeemID makes a repeated call harmless.
func (f *Fetcher) CodexConsume(ctx context.Context, q port.QuotaRequest, redeemID string) (port.CodexRedeem, error) {
	var out port.CodexRedeem
	if q.AccessToken == "" {
		return out, errors.New("No Codex access token available. Please re-authorize the connection.")
	}
	f = f.with(q)
	body, _ := json.Marshal(map[string]any{"redeem_request_id": redeemID})
	r, err := f.doJSON(ctx, http.MethodPost, f.url("codex.consume"), map[string]string{"Authorization": "Bearer " + q.AccessToken,
		"Accept": "application/json", "Content-Type": "application/json"}, body)
	if err != nil {
		return out, fmt.Errorf("Failed to consume Codex reset credit: %w", err)
	}
	if len(r.body) > 0 && !json.Valid(r.body) {
		return out, fmt.Errorf("Failed to consume Codex reset credit: the answer was not JSON (%d)", r.status)
	}
	out = port.CodexRedeem{Status: r.status, Code: str(r.json["code"]), WindowsReset: numOr(r.json["windows_reset"], 0),
		Message: str(r.json["message"]), Credit: r.json["credit"], Detail: firstStr(str(r.json["detail"]), str(r.json["error"]))}
	out.OK = r.status < 300 && (out.Code == "reset" || out.WindowsReset > 0)
	out.NoCredit = r.status < 300 && out.Code == "no_credit"
	return out, nil
}
