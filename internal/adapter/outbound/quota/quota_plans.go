package quota

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/upstream"
)

// Port of the remaining usage handlers in 9router open-sse/services/usage/:
// claude.js, cursor.js, kiro.js, codex.js, github.js, clinepass.js,
// commandcode.js, codebuddy-cn.js, google-ai-plan.js, xiaomi-mimo.js, zed.js,
// antigravity-weekly.js and services/minimaxCodeUsage.js.

// providerPSD decodes the connection's options blob (oauth_psd JSON).
func (f *Fetcher) providerPSD(opts map[string]string) map[string]any {
	if opts == nil {
		return nil
	}
	raw := opts["oauth_psd"]
	if raw == "" {
		return nil
	}
	var m map[string]any
	if json.Unmarshal([]byte(raw), &m) == nil {
		return m
	}
	return nil
}

func psdStr(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func psdBool(m map[string]any, k string, def bool) bool {
	if m == nil {
		return def
	}
	if b, ok := m[k].(bool); ok {
		return b
	}
	return def
}

// doJSON sends one request with custom headers and optional body.
func (f *Fetcher) doJSON(ctx context.Context, method, u string, headers map[string]string, body []byte) (*reply, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	c := f.Client
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	r := &reply{status: resp.StatusCode, header: resp.Header, body: b}
	_ = json.Unmarshal(b, &r.json)
	return r, nil
}

// ---------- Claude (claude.js) ----------

const (
	claudeUsageTTL  = 5 * time.Minute // the endpoint rate-limits frequent reads
	claudeCooldown  = 3 * time.Minute // after its 429; only this endpoint is affected
	claudeKeepReads = 500
)

// claudeRead is what is remembered about one Claude token. Its lock makes
// callers that ask at the same time share one read.
type claudeRead struct {
	mu            sync.Mutex
	result        result
	until         time.Time // the result is fresh
	cooldownUntil time.Time
}

var claudeReads = struct {
	mu sync.Mutex
	m  map[string]*claudeRead
}{m: map[string]*claudeRead{}}

func claudeReadOf(token string) *claudeRead {
	claudeReads.mu.Lock()
	defer claudeReads.mu.Unlock()
	r := claudeReads.m[token]
	if r == nil {
		if len(claudeReads.m) >= claudeKeepReads { // renewed tokens leave old ones behind
			clear(claudeReads.m)
		}
		r = &claudeRead{}
		claudeReads.m[token] = r
	}
	return r
}

// claude answers from a recent read unless forced, and prefers the last good
// read over a passing error.
func (f *Fetcher) claude(ctx context.Context, _ string, key string) result {
	r := claudeReadOf(key)
	r.mu.Lock()
	defer r.mu.Unlock()
	if !f.req.Force && r.result != nil && f.now().Before(r.until) {
		return maps.Clone(r.result)
	}
	out := f.readClaude(ctx, key, r)
	if _, ok := out["quotas"]; ok {
		r.result, r.until = maps.Clone(out), f.now().Add(claudeUsageTTL)
	} else if !f.req.Force && r.result != nil {
		return maps.Clone(r.result)
	}
	return out
}

func (f *Fetcher) readClaude(ctx context.Context, key string, state *claudeRead) result {
	now := f.now()
	if now.Before(state.cooldownUntil) {
		return f.claudeLegacy(ctx, key)
	}
	u := f.url("claude.usage") + "?cedar_ember=1"
	r, err := f.doJSON(ctx, http.MethodGet, u, map[string]string{
		"Authorization":     "Bearer " + key,
		"anthropic-beta":    "oauth-2025-04-20",
		"anthropic-version": "2023-06-01",
		"User-Agent":        claudeCLIAgent,
	}, nil)
	if err != nil {
		return result{"message": "Claude connected. Unable to fetch usage: " + err.Error()}
	}
	if r.status >= 200 && r.status < 300 {
		data := r.json
		q := quotas{}
		mk := func(win map[string]any) map[string]any {
			used, _ := num(win["utilization"])
			remaining := math.Max(0, 100-used)
			return map[string]any{"used": used, "total": 100, "remaining": remaining, "remainingPercentage": remaining,
				"resetAt": resetTime(win["resets_at"]), "unlimited": false}
		}
		hasUtil := func(v any) (map[string]any, bool) {
			m := obj(v)
			if m == nil {
				return nil, false
			}
			_, ok := num(m["utilization"])
			return m, ok
		}
		if w, ok := hasUtil(data["five_hour"]); ok {
			q["session (5h)"] = mk(w)
		}
		if w, ok := hasUtil(data["seven_day"]); ok {
			q["weekly (7d)"] = mk(w)
		}
		for k, v := range data {
			if strings.HasPrefix(k, "seven_day_") && k != "seven_day" {
				if w, ok := hasUtil(v); ok {
					q["weekly "+strings.TrimPrefix(k, "seven_day_")+" (7d)"] = mk(w)
				}
			}
		}
		for _, raw := range arr(data["limits"]) {
			l := obj(raw)
			if l == nil || str(l["kind"]) != "weekly_scoped" {
				continue
			}
			scope := obj(obj(l["scope"])["model"])
			name := strings.ToLower(strings.TrimSpace(str(scope["display_name"])))
			pct, okp := num(l["percent"])
			if name == "" || !okp {
				continue
			}
			q["weekly "+name+" (7d)"] = mk(map[string]any{"utilization": clamp(pct, 0, 100), "resets_at": l["resets_at"]})
		}
		out := result{"plan": "Claude Code", "quotas": q, "resetCredits": parseClaudeResetGrants(obj(data["cedar_ember"]))}
		if data["extra_usage"] != nil {
			out["extraUsage"] = data["extra_usage"]
		} else {
			out["extraUsage"] = nil
		}
		return out
	}
	if r.status == 429 {
		state.cooldownUntil = now.Add(claudeCooldown)
	}
	return f.claudeLegacy(ctx, key)
}

func (f *Fetcher) claudeLegacy(ctx context.Context, key string) result {
	h := map[string]string{"Authorization": "Bearer " + key, "anthropic-version": "2023-06-01"}
	sr, err := f.doJSON(ctx, http.MethodGet, f.url("claude.settings"), h, nil)
	if err != nil {
		return result{"message": "Claude connected. Unable to fetch usage: " + err.Error()}
	}
	if sr.status >= 200 && sr.status < 300 {
		plan := firstStr(str(sr.json["plan"]), "Unknown")
		org := str(sr.json["organization_name"])
		if orgID := str(sr.json["organization_id"]); orgID != "" {
			ur := strings.ReplaceAll(f.url("claude.org"), "{org_id}", orgID)
			if r, err := f.doJSON(ctx, http.MethodGet, ur, h, nil); err == nil && r.status >= 200 && r.status < 300 {
				return result{"plan": plan, "organization": org, "quotas": r.json}
			}
		}
		return result{"plan": plan, "organization": org, "message": "Claude connected. Usage details require admin access."}
	}
	return result{"message": "Claude connected. Usage API requires admin permissions."}
}

// parseClaudeResetGrants mirrors parseClaudeResetGrants.
func parseClaudeResetGrants(block map[string]any) any {
	if block == nil || block["eligible"] != true {
		return nil
	}
	rawGrants := arr(block["grants"])
	if rawGrants == nil && block["grants"] != nil {
		return nil
	}
	var grants []map[string]any
	var usable []map[string]any
	for _, g := range rawGrants {
		m := obj(g)
		if m == nil || str(m["id"]) == "" {
			continue
		}
		if m["paused"] == true {
			continue
		}
		left, _ := num(m["resets_left"])
		if left <= 0 {
			continue
		}
		usable = append(usable, m)
	}
	for _, g := range rawGrants {
		m := obj(g)
		if m != nil && str(m["id"]) != "" {
			grants = append(grants, m)
		}
	}
	if len(grants) == 0 && len(rawGrants) == 0 {
		return nil
	}
	var next map[string]any
	for _, g := range usable {
		if str(g["id"]) == str(block["next_grant_id"]) {
			next = g
			break
		}
	}
	if next == nil && len(usable) > 0 {
		next = usable[0]
	}
	sum := 0.0
	for _, g := range usable {
		v, _ := num(g["resets_left"])
		sum += v
	}
	outGrants := make([]any, 0, len(grants))
	for _, g := range grants {
		clears := []any{}
		if arr(g["clears"]) != nil {
			clears = arr(g["clears"])
		}
		rLeft, _ := num(g["resets_left"])
		rTotal, _ := num(g["resets_total"])
		outGrants = append(outGrants, map[string]any{
			"id": str(g["id"]), "label": str(g["label"]), "resetsLeft": rLeft, "resetsTotal": rTotal,
			"startsAt": g["starts_at"], "endsAt": g["ends_at"], "clears": clears,
			"paused": g["paused"] == true, "usableNow": g["usable_now"] == true,
			"useRequiresLimit": g["use_requires_limit"] != false,
		})
	}
	out := map[string]any{"availableCount": sum, "clears": []any{}, "cooldownUntil": block["cooldown_until"],
		"weeklyResetsAt": block["weekly_resets_at"], "grants": outGrants}
	if next != nil {
		out["nextGrantId"] = next["id"]
		out["expiresAt"] = next["ends_at"]
		if arr(next["clears"]) != nil {
			out["clears"] = arr(next["clears"])
		}
	} else {
		out["nextGrantId"], out["expiresAt"] = nil, nil
	}
	return out
}

// ---------- Cursor (cursor.js) ----------

func (f *Fetcher) cursor(ctx context.Context, _ string, key string, opts map[string]string) result {
	token := strings.TrimSpace(key)
	if token == "" {
		return result{"message": "Cursor access token not available. Reconnect Cursor to view quota."}
	}
	psd := f.providerPSD(opts)
	machineID := psdStr(psd, "machineId")
	headers, herr := upstream.BuildCursorHeaders(token, machineID, true, upstream.CursorHeaderOptions{})
	if herr != nil {
		return result{"message": "Cursor error: " + herr.Error()}
	}
	headers["content-type"] = "application/json"
	headers["accept"] = "application/json"
	post := func(u string) (*reply, error) {
		return f.doJSON(ctx, http.MethodPost, u, headers, []byte("{}"))
	}
	pr, err := post(f.url("cursor.period"))
	if err != nil {
		return result{"message": "Cursor error: " + err.Error()}
	}
	if pr.status == 401 || pr.status == 403 {
		return result{"plan": "Cursor", "message": "Cursor authentication failed. Reconnect the Cursor provider."}
	}
	q := quotas{}
	var periodData map[string]any
	if pr.status >= 200 && pr.status < 300 {
		periodData = pr.json
		addCursorPlanSpend(q, periodData)
		addCursorOnDemand(q, periodData)
	}
	if len(q) == 0 {
		h := map[string]string{"Authorization": "Bearer " + tokenAfterPrefix(token), "Accept": "application/json"}
		if ar, err := f.doJSON(ctx, http.MethodGet, f.url("cursor.auth"), h, nil); err == nil {
			if ar.status >= 200 && ar.status < 300 {
				addCursorAuthUsage(q, ar.json)
			} else if pr.status < 200 || pr.status >= 300 {
				return result{"plan": "Cursor", "message": fmt.Sprintf("Cursor usage API error (%d)%s", pr.status, snippet(pr.body))}
			}
		}
	}
	if len(q) == 0 {
		return result{"plan": "Cursor", "message": firstStr(str(periodData["displayMessage"]), "Cursor connected. No quota data returned for this plan.")}
	}
	plan := "Cursor"
	if pr, err := post(f.url("cursor.plan")); err == nil && pr.status >= 200 && pr.status < 300 {
		if name := strings.TrimSpace(str(obj(pr.json["planInfo"])["planName"])); name != "" {
			plan = "Cursor " + name
		}
	}
	return result{"plan": plan, "quotas": q}
}

func tokenAfterPrefix(token string) string {
	if i := strings.Index(token, "::"); i >= 0 {
		return token[i+2:]
	}
	return token
}

func centsToUSD(cents float64) float64 { return math.Round(cents) / 100 }

func cursorRemainingPct(used float64) float64 { return math.Max(0, 100-clamp(used, 0, 100)) }

func addCursorPlanSpend(q quotas, data map[string]any) bool {
	pu := obj(data["planUsage"])
	if pu == nil {
		return false
	}
	limit, _ := num(pu["limit"])
	usedRaw := pu["includedSpend"]
	if usedRaw == nil {
		usedRaw = pu["totalSpend"]
	}
	used, _ := num(usedRaw)
	remainingRaw := pu["remaining"]
	remaining, okR := num(remainingRaw)
	if !okR {
		remaining = math.Max(0, limit-used)
	}
	resetAt := resetTime(data["billingCycleEnd"])
	if limit > 0 {
		total := centsToUSD(limit)
		usedUSD := centsToUSD(used)
		remUSD := centsToUSD(remaining)
		var pct float64
		if p, ok := num(pu["totalPercentUsed"]); ok {
			pct = cursorRemainingPct(p)
		} else if total > 0 {
			pct = remUSD / total * 100
		}
		q["Plan (USD)"] = map[string]any{"used": usedUSD, "total": total, "remainingPercentage": pct, "resetAt": resetAt}
	} else if p, ok := num(pu["totalPercentUsed"]); ok {
		q["Included usage"] = map[string]any{"used": p, "total": 100, "remainingPercentage": cursorRemainingPct(p), "resetAt": resetAt}
	}
	if p, ok := num(pu["autoPercentUsed"]); ok {
		q["Auto models (%)"] = map[string]any{"used": p, "total": 100, "remainingPercentage": cursorRemainingPct(p), "resetAt": resetAt}
	}
	if p, ok := num(pu["apiPercentUsed"]); ok {
		q["Named models (%)"] = map[string]any{"used": p, "total": 100, "remainingPercentage": cursorRemainingPct(p), "resetAt": resetAt}
	}
	return len(q) > 0
}

func addCursorOnDemand(q quotas, data map[string]any) {
	sp := obj(data["spendLimitUsage"])
	if sp == nil {
		return
	}
	indLimit, _ := num(sp["individualLimit"])
	poolLimit, _ := num(sp["pooledLimit"])
	resetAt := resetTime(data["billingCycleEnd"])
	if indLimit > 0 {
		used, _ := num(sp["individualUsed"])
		rem, ok := num(sp["individualRemaining"])
		if !ok {
			rem = math.Max(0, indLimit-used)
		}
		remUSD := centsToUSD(rem)
		total := centsToUSD(indLimit)
		pct := 0.0
		if total > 0 {
			pct = remUSD / total * 100
		}
		q["On-demand (USD)"] = map[string]any{"used": centsToUSD(used), "total": total, "remainingPercentage": pct, "resetAt": resetAt}
		return
	}
	if poolLimit > 0 {
		used, _ := num(sp["pooledUsed"])
		rem, ok := num(sp["pooledRemaining"])
		if !ok {
			rem = math.Max(0, poolLimit-used)
		}
		remUSD := centsToUSD(rem)
		total := centsToUSD(poolLimit)
		pct := 0.0
		if total > 0 {
			pct = remUSD / total * 100
		}
		q["Team on-demand (USD)"] = map[string]any{"used": centsToUSD(used), "total": total, "remainingPercentage": pct, "resetAt": resetAt}
	}
}

func addCursorAuthUsage(q quotas, data map[string]any) bool {
	if data == nil {
		return false
	}
	resetAt := resetTime(data["startOfMonth"])
	added := false
	for k, v := range data {
		b := obj(v)
		if b == nil {
			continue
		}
		total, _ := num(b["maxRequestUsage"])
		if total <= 0 {
			continue
		}
		used, _ := num(b["numRequests"])
		q[k+" requests"] = map[string]any{"used": used, "total": total,
			"remainingPercentage": math.Max(0, (total-used)/total*100), "resetAt": resetAt}
		added = true
	}
	return added
}

// ---------- Kiro (kiro.js) ----------

func (f *Fetcher) kiro(ctx context.Context, _ string, key string, opts map[string]string) result {
	token := strings.TrimSpace(key)
	psd := f.providerPSD(opts)
	authMethod := firstStr(psdStr(psd, "authMethod"), "builder-id")
	profileARN := psdStr(psd, "profileArn")
	if authMethod != "api_key" && profileARN == "" {
		if authMethod == "google" || authMethod == "github" {
			profileARN = "arn:aws:codewhisperer:us-east-1:699475941385:profile/EHGA3GRVQMUK"
		} else {
			profileARN = "arn:aws:codewhisperer:us-east-1:638616132270:profile/AAAACCCCXXXX"
		}
	}
	baseHeaders := map[string]string{"Authorization": "Bearer " + token, "Accept": "application/json"}
	seed := firstStr(psdStr(psd, "clientId"), profileARN, token, "kiro-anonymous")
	machineSum := sha256.Sum256([]byte(seed))
	machineHex := hex.EncodeToString(machineSum[:])
	identity := "KiroIDE-1.4.154-" + machineHex
	baseHeaders["User-Agent"] = "aws-sdk-js/1.0.0 ua/2.1 os/windows#10.0.26200 lang/js md/nodejs#22.21.1 api/codewhispererruntime#1.0.0 m/N,E " + identity
	baseHeaders["x-amz-user-agent"] = "aws-sdk-js/1.0.0 " + identity
	if authMethod == "api_key" {
		baseHeaders["tokentype"] = "API_KEY"
	} else if authMethod == "external_idp" {
		baseHeaders["TokenType"] = "EXTERNAL_IDP"
	}
	params := url.Values{"isEmailRequired": {"true"}, "origin": {"AI_EDITOR"}, "resourceType": {"AGENTIC_REQUEST"}}
	type attempt struct {
		name string
		run  func() (*reply, error)
	}
	attempts := []attempt{
		{"codewhisperer-get", func() (*reply, error) {
			return f.doJSON(ctx, http.MethodGet, f.url("kiro.cw")+"/getUsageLimits?"+params.Encode(), baseHeaders, nil)
		}},
		{"codewhisperer-post", func() (*reply, error) {
			h := map[string]string{"Authorization": "Bearer " + token, "Content-Type": "application/x-amz-json-1.0",
				"x-amz-target": "AmazonCodeWhispererService.GetUsageLimits", "Accept": "application/json"}
			for k, v := range baseHeaders {
				h[k] = v
			}
			body := map[string]any{"origin": "AI_EDITOR", "resourceType": "AGENTIC_REQUEST"}
			if profileARN != "" {
				body["profileArn"] = profileARN
			}
			b, _ := json.Marshal(body)
			return f.doJSON(ctx, http.MethodPost, f.url("kiro.cw"), h, b)
		}},
		{"q-get", func() (*reply, error) {
			p := url.Values{"origin": {"AI_EDITOR"}, "resourceType": {"AGENTIC_REQUEST"}}
			if profileARN != "" {
				p.Set("profileArn", profileARN)
			}
			return f.doJSON(ctx, http.MethodGet, f.url("kiro.q")+"/getUsageLimits?"+p.Encode(), baseHeaders, nil)
		}},
	}
	sawAuth := false
	var errs []string
	for _, a := range attempts {
		r, err := a.run()
		if err != nil {
			errs = append(errs, a.name+":"+err.Error())
			continue
		}
		if r.status < 200 || r.status >= 300 {
			if r.status == 401 || r.status == 403 {
				sawAuth = true
			}
			text := ""
			if len(r.body) > 0 {
				text = ":" + string(r.body[:min(len(r.body), 300)])
			}
			errs = append(errs, fmt.Sprintf("%s:%d%s", a.name, r.status, text))
			continue
		}
		return parseKiroQuota(r.json)
	}
	if sawAuth && authMethod == "idc" {
		return result{"message": "Kiro quota API is unavailable for the current AWS IAM Identity Center session. Chat may still work. If this persists after renewing your session, reconnect Kiro.", "quotas": quotas{}}
	}
	if sawAuth && (authMethod == "google" || authMethod == "github") {
		return result{"message": "Kiro quota API authentication expired. Chat may still work.", "quotas": quotas{}}
	}
	if sawAuth {
		return result{"message": "Kiro quota API rejected the current token. Chat may still work.", "quotas": quotas{}}
	}
	msg := "Unable to fetch Kiro usage right now."
	if len(errs) > 0 {
		msg += " (" + errs[len(errs)-1] + ")"
	}
	return result{"message": msg, "quotas": quotas{}}
}

func parseKiroQuota(data map[string]any) result {
	q := quotas{}
	resetAt := resetTime(first(data, "nextDateReset", "resetDate"))
	for _, raw := range arr(data["usageBreakdownList"]) {
		b := obj(raw)
		if b == nil {
			continue
		}
		rt := strings.ToLower(firstStr(str(b["resourceType"]), "unknown"))
		used, _ := num(b["currentUsageWithPrecision"])
		total, _ := num(b["usageLimitWithPrecision"])
		q[rt] = map[string]any{"used": used, "total": total, "remaining": total - used, "resetAt": resetAt, "unlimited": false}
		if ft := obj(b["freeTrialInfo"]); ft != nil {
			fu, _ := num(ft["currentUsageWithPrecision"])
			ftTotal, _ := num(ft["usageLimitWithPrecision"])
			ftReset := resetTime(ft["freeTrialExpiry"])
			if ftReset == nil {
				ftReset = resetAt
			}
			q[rt+"_freetrial"] = map[string]any{"used": fu, "total": ftTotal, "remaining": ftTotal - fu,
				"resetAt": ftReset, "unlimited": false}
		}
	}
	plan := firstStr(str(obj(data["subscriptionInfo"])["subscriptionTitle"]), "Kiro")
	return result{"plan": plan, "quotas": q}
}

// ---------- Codex (codex.js) ----------

func (f *Fetcher) codex(ctx context.Context, _ string, key string) result {
	r, err := f.doJSON(ctx, http.MethodGet, f.url("codex"), map[string]string{
		"Authorization": "Bearer " + key, "Accept": "application/json",
	}, nil)
	if err != nil {
		return result{"message": "Codex connected. Usage API temporarily unavailable."}
	}
	if r.status < 200 || r.status >= 300 {
		return result{"message": fmt.Sprintf("Codex connected. Usage API temporarily unavailable (%d).", r.status)}
	}
	data := r.json
	normal := first(data, "rate_limit", "rate_limits")
	if normal == nil {
		if m := obj(data["rate_limits_by_limit_id"]); m != nil {
			normal = m["codex"]
		}
	}
	review := codexReviewRateLimit(data)
	spark := codexSparkRateLimit(data)
	q := quotas{}
	codexWindows(q, "", normal)
	codexWindows(q, "review", review)
	codexWindows(q, "spark", spark)
	avail := math.Max(0, numOr(obj(data["rate_limit_reset_credits"])["available_count"], 0))
	return result{
		"plan":               firstStr(str(data["plan_type"]), str(obj(data["summary"])["plan"]), "unknown"),
		"limitReached":       obj(codexRateLimitBody(normal))["limit_reached"] == true,
		"reviewLimitReached": obj(codexRateLimitBody(review))["limit_reached"] == true,
		"sparkLimitReached":  obj(codexRateLimitBody(spark))["limit_reached"] == true,
		"resetCredits":       map[string]any{"availableCount": avail},
		"quotas":             q,
	}
}

func codexRateLimitBody(snap any) map[string]any {
	m := obj(snap)
	if m == nil {
		return nil
	}
	if rl := obj(m["rate_limit"]); rl != nil {
		return rl
	}
	return m
}

func codexWindows(q quotas, prefix string, snap any) bool {
	rl := codexRateLimitBody(snap)
	if rl == nil {
		return false
	}
	snapMap := obj(snap)
	pick := func(k1, k2 string) any {
		if v := rl[k1]; v != nil {
			return v
		}
		if v := rl[k2]; v != nil {
			return v
		}
		if v := snapMap[k1]; v != nil {
			return v
		}
		return snapMap[k2]
	}
	added := false
	if primary := obj(pick("primary_window", "primary")); primary != nil {
		name := "session"
		if prefix != "" {
			name = prefix + "_session"
		}
		q[name] = codexWindow(primary)
		added = true
	}
	if secondary := obj(pick("secondary_window", "secondary")); secondary != nil {
		name := "weekly"
		if prefix != "" {
			name = prefix + "_weekly"
		}
		q[name] = codexWindow(secondary)
		added = true
	}
	return added
}

func codexWindow(w map[string]any) map[string]any {
	usedRaw := w["used_percent"]
	if usedRaw == nil {
		usedRaw = w["percent_used"]
	}
	used := clamp(numOr(usedRaw, 0), 0, 100)
	return map[string]any{"used": used, "total": 100, "remaining": math.Max(0, 100-used),
		"resetAt": resetTime(first(w, "reset_at", "resets_at", "resetAt")), "unlimited": false}
}

func codexReviewRateLimit(data map[string]any) any {
	if v := first(data, "code_review_rate_limit", "review_rate_limit"); v != nil {
		return v
	}
	if m := obj(data["rate_limits_by_limit_id"]); m != nil {
		if v := first(m, "code_review", "codex_review", "review"); v != nil {
			return v
		}
	}
	for _, e := range arr(data["additional_rate_limits"]) {
		em := obj(e)
		id := strings.ToLower(firstStr(str(em["limit_name"]), str(em["metered_feature"]), str(em["id"])))
		if id == "code_review" || id == "codex_review" || id == "review" || strings.Contains(id, "review") {
			return em
		}
	}
	return nil
}

func codexSparkRateLimit(data map[string]any) any {
	if v := first(data, "spark_rate_limit", "gpt_5_3_codex_spark_rate_limit"); v != nil {
		return v
	}
	if m := obj(data["rate_limits_by_limit_id"]); m != nil {
		if v := first(m, "gpt-5.3-codex-spark", "gpt_5_3_codex_spark", "spark"); v != nil {
			return v
		}
	}
	for _, e := range arr(data["additional_rate_limits"]) {
		em := obj(e)
		id := strings.ToLower(firstStr(str(em["limit_name"]), str(em["metered_feature"]), str(em["id"])))
		if strings.Contains(id, "spark") || strings.Contains(id, "5.3-codex-spark") {
			return em
		}
	}
	return nil
}

// ---------- GitHub Copilot (github.js) ----------

func (f *Fetcher) github(ctx context.Context, _ string, key string) result {
	r, err := f.doJSON(ctx, http.MethodGet, f.url("github"), map[string]string{
		"Authorization": "token " + key, "Accept": "application/json", "X-GitHub-Api-Version": "2022-11-28",
		"User-Agent": "GitHubCopilotChat/0.38.0", "Editor-Version": "vscode/1.100.0", "Editor-Plugin-Version": "copilot-chat/0.26.7",
	}, nil)
	if err != nil {
		return result{"error": "Failed to fetch GitHub usage: " + err.Error()}
	}
	if r.status < 200 || r.status >= 300 {
		return result{"error": "Failed to fetch GitHub usage: GitHub API error: " + string(r.body)}
	}
	data := r.json
	if snaps := obj(data["quota_snapshots"]); snaps != nil {
		resetAt := resetTime(data["quota_reset_date"])
		q := quotas{}
		for _, k := range []string{"chat", "completions", "premium_interactions"} {
			q[k] = githubSnapshot(snaps[k], resetAt)
		}
		return result{"plan": data["copilot_plan"], "resetDate": data["quota_reset_date"], "quotas": q}
	}
	if monthly := obj(data["monthly_quotas"]); monthly != nil {
		usedQ := obj(data["limited_user_quotas"])
		if usedQ == nil {
			usedQ = map[string]any{}
		}
		resetAt := resetTime(data["limited_user_reset_date"])
		q := quotas{}
		for _, k := range []string{"chat", "completions"} {
			q[k] = map[string]any{"used": numOr(usedQ[k], 0), "total": numOr(monthly[k], 0), "unlimited": false, "resetAt": resetAt}
		}
		return result{"plan": first(data, "copilot_plan", "access_type_sku"), "resetDate": data["limited_user_reset_date"], "quotas": q}
	}
	if data["limited_user_quotas"] != nil {
		usedQ := obj(data["limited_user_quotas"])
		resetAt := resetTime(data["limited_user_reset_date"])
		q := quotas{}
		for _, k := range []string{"chat", "completions"} {
			q[k] = map[string]any{"used": numOr(usedQ[k], 0), "total": 0.0, "unlimited": false, "resetAt": resetAt}
		}
		return result{"plan": first(data, "copilot_plan", "access_type_sku"), "resetDate": data["limited_user_reset_date"], "quotas": q}
	}
	return result{"message": "GitHub Copilot connected. Unable to parse quota data."}
}

func githubSnapshot(v any, resetAt any) map[string]any {
	m := obj(v)
	if m == nil {
		return map[string]any{"used": 0.0, "total": 0.0, "unlimited": true, "resetAt": resetAt}
	}
	ent := numOr(m["entitlement"], 0)
	rem := numOr(m["remaining"], 0)
	return map[string]any{"used": ent - rem, "total": ent, "remaining": rem, "unlimited": m["unlimited"] == true, "resetAt": resetAt}
}

// ---------- ClinePass (clinepass.js) ----------

func (f *Fetcher) clinepass(ctx context.Context, _ string, key string) result {
	key = strings.TrimSpace(key)
	if key == "" {
		return result{"message": "ClinePass access token or API key not available."}
	}
	h := map[string]string{"Accept": "application/json"}
	if f.req.APIKey == "" { // a signed-in account
		h["HTTP-Referer"] = "https://cline.bot"
		h["X-Title"] = "Cline"
		h["User-Agent"] = "9Router/0.6.5"
		h["X-PLATFORM"] = "linux"
		h["X-PLATFORM-VERSION"] = "go"
		h["X-CLIENT-TYPE"] = "9router"
		h["X-CLIENT-VERSION"] = "0.6.5"
		h["X-CORE-VERSION"] = "0.6.5"
		h["X-IS-MULTIROOT"] = "false"
		h["Authorization"] = "Bearer " + key
		if regexp.MustCompile(`^eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`).MatchString(key) {
			h["Authorization"] = "Bearer workos:" + key
		}
	} else {
		h["Authorization"] = "Bearer " + key
	}
	r, err := f.doJSON(ctx, http.MethodGet, f.url("clinepass"), h, nil)
	if err != nil {
		return result{"message": "ClinePass usage error: " + err.Error()}
	}
	if r.status == 401 || r.status == 403 {
		return result{"plan": "ClinePass", "message": "ClinePass authentication expired. Please re-authorize."}
	}
	if r.status < 200 || r.status >= 300 {
		return result{"plan": "ClinePass", "message": fmt.Sprintf("ClinePass usage API error (%d)%s", r.status, snippet(r.body))}
	}
	body := r.json
	if body == nil {
		return result{"message": "ClinePass usage response was not JSON."}
	}
	labels := map[string]string{"five_hour": "Session (5h)", "weekly": "Weekly (7d)", "monthly": "Monthly"}
	order := []string{"five_hour", "weekly", "monthly"}
	byType := map[string]map[string]any{}
	for _, raw := range arr(obj(body["data"])["limits"]) {
		it := obj(raw)
		if it == nil {
			continue
		}
		if _, ok := labels[str(it["type"])]; ok {
			byType[str(it["type"])] = it
		}
	}
	q := quotas{}
	for _, t := range order {
		if it := byType[t]; it != nil {
			used := clamp(numOr(it["percentUsed"], 0), 0, 100)
			q[labels[t]] = map[string]any{"used": used, "total": 100, "remainingPercentage": 100 - used, "resetAt": resetTime(it["resetsAt"])}
		}
	}
	if len(q) == 0 {
		return result{"plan": "ClinePass", "message": "ClinePass connected. No usage limits reported for this plan.", "quotas": quotas{}}
	}
	return result{"plan": "ClinePass", "quotas": q}
}

// ---------- CommandCode (commandcode.js) ----------

var commandCodePlanNames = map[string]string{
	"individual-go": "Go", "individual-go-v1": "Go", "individual-goat": "GOAT", "individual-pro": "Pro",
	"individual-pro-v1": "Pro", "individual-provider": "Provider", "individual-max": "Max",
	"individual-ultra": "Ultra", "teams-pro": "Teams Pro",
}
var commandCodePlanCaps = map[string]float64{
	"individual-go": 10, "individual-go-v1": 10, "individual-goat": 70, "individual-pro": 30,
	"individual-pro-v1": 80, "individual-provider": 15, "individual-max": 150, "individual-ultra": 300, "teams-pro": 40,
}
var commandCodeAliases = map[string]string{"go": "individual-go", "go-v1": "individual-go-v1", "goat": "individual-goat",
	"pro": "individual-pro", "provider": "individual-provider", "max": "individual-max", "ultra": "individual-ultra"}

func (f *Fetcher) commandcode(ctx context.Context, _ string, key string) result {
	key = strings.TrimSpace(key)
	if key == "" {
		return result{"message": "Command Code API key not available. Add a key to view usage."}
	}
	base := f.url("commandcode")
	slug := "home"
	if wd, err := os.Getwd(); err == nil {
		var b strings.Builder
		for _, c := range strings.ToLower(wd) {
			if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
				b.WriteRune(c)
			} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
				b.WriteByte('-')
			}
		}
		slug = strings.Trim(b.String(), "-")
		if slug == "" {
			slug = "home"
		}
	}
	sum := sha256.Sum256([]byte(time.Now().String() + key))
	hs := hex.EncodeToString(sum[:])
	sessionID := hs[0:8] + "-" + hs[8:12] + "-4" + hs[13:16] + "-8" + hs[17:20] + "-" + hs[20:32]
	headers := map[string]string{
		"Authorization": "Bearer " + key, "Accept": "application/json", "Content-Type": "application/json",
		"User-Agent": "cli", "x-command-code-version": "1.96.1", "x-cli-environment": "production",
		"x-cli-surface": "cli", "x-taste-learning": "false", "x-project-slug": slug, "x-session-id": sessionID,
	}
	whoami, err := f.doJSON(ctx, http.MethodGet, base+"/alpha/whoami?limits=1", headers, nil)
	if err != nil {
		return result{"message": "Command Code error: " + err.Error()}
	}
	if whoami.status == 401 || whoami.status == 403 {
		return result{"plan": "Command Code", "message": "Command Code authentication failed. Check the API key."}
	}
	if whoami.status < 200 || whoami.status >= 300 {
		return result{"plan": "Command Code", "message": fmt.Sprintf("Command Code usage API error (%d)", whoami.status)}
	}
	orgID := str(obj(whoami.json["org"])["id"])
	creditsURL := base + "/alpha/billing/credits"
	subsURL := base + "/alpha/billing/subscriptions"
	if orgID != "" {
		creditsURL += "?orgId=" + url.QueryEscape(orgID)
		subsURL += "?orgId=" + url.QueryEscape(orgID)
	}
	cr, err1 := f.doJSON(ctx, http.MethodGet, creditsURL, headers, nil)
	sr, err2 := f.doJSON(ctx, http.MethodGet, subsURL, headers, nil)
	if err1 != nil || err2 != nil {
		return result{"plan": "Command Code", "message": "Command Code error: " + errString(err1, err2)}
	}
	for _, r := range []*reply{cr, sr} {
		if r.status == 401 || r.status == 403 {
			return result{"plan": "Command Code", "message": "Command Code authentication failed. Check the API key."}
		}
	}
	if cr.status < 200 || cr.status >= 300 {
		return result{"plan": "Command Code", "message": fmt.Sprintf("Command Code credits API error (%d)", cr.status)}
	}
	if sr.status < 200 || sr.status >= 300 {
		return result{"plan": "Command Code", "message": fmt.Sprintf("Command Code subscriptions API error (%d)", sr.status)}
	}
	subsData := obj(sr.json["data"])
	rawPlan := str(subsData["planId"])
	planID := commandCodeAliases[strings.ToLower(strings.TrimSpace(rawPlan))]
	if planID == "" {
		planID = strings.ToLower(strings.TrimSpace(rawPlan))
	}
	plan := firstStr(commandCodePlanNames[planID], rawPlan, "Command Code")
	cap := commandCodePlanCaps[planID]
	creditObj := obj(cr.json["credits"])
	remaining := numOr(creditObj["monthlyCredits"], 0) + numOr(creditObj["purchasedCredits"], 0) + numOr(creditObj["freeCredits"], 0)
	used := 0.0
	total := remaining
	if cap > 0 {
		used = math.Max(0, cap-remaining)
		total = cap
	}
	q := quotas{}
	pctUsed, colorPct := 0.0, 100.0
	if cap > 0 {
		pctUsed = math.Round(used / cap * 100)
		colorPct = math.Round(remaining / cap * 100)
	}
	q["Credits"] = map[string]any{"name": "Monthly", "used": used, "total": total, "percentage": pctUsed,
		"colorPercentage": colorPct, "percentageIsUsed": true, "remaining": remaining, "unlimited": cap <= 0,
		"resetAt": resetTime(subsData["currentPeriodEnd"])}
	limits := obj(cr.json["windowLimits"])
	if w := commandCodeWindow(obj(limits["fiveHour"])); w != nil {
		w["name"] = "5-hour limit"
		q["Session (5h)"] = w
	}
	if w := commandCodeWindow(obj(limits["weekly"])); w != nil {
		w["name"] = "Weekly limit"
		q["Weekly"] = w
	}
	return result{"plan": plan, "quotas": q}
}

func errString(a, b error) string {
	if a != nil {
		return a.Error()
	}
	if b != nil {
		return b.Error()
	}
	return ""
}

func commandCodeWindow(w map[string]any) map[string]any {
	if w == nil {
		return nil
	}
	used, _ := num(w["used"])
	total, _ := num(w["cap"])
	if total <= 0 && used <= 0 {
		return nil
	}
	pct, color := 0.0, 100.0
	if total > 0 {
		pct = math.Round(used / total * 100)
		color = math.Round((total - used) / total * 100)
	}
	var resetAt any
	if w["resetAt"] != nil {
		resetAt = resetTime(w["resetAt"])
	}
	out := map[string]any{"used": used, "total": total, "percentage": pct, "colorPercentage": color,
		"percentageIsUsed": true, "remaining": math.Max(0, total-used), "unlimited": false, "resetAt": resetAt}
	if used == 0 && (w["resetAt"] == nil || w["resetAt"] == "") {
		out["emptyMessage"] = "No usage in this window"
	}
	return out
}

// ---------- CodeBuddy (codebuddy-cn.js) ----------

func (f *Fetcher) codebuddy(ctx context.Context, provider, key string) result {
	app := "CLI"
	if provider == "codebuddy-intl" {
		app = "IDE"
	}
	r, err := f.doJSON(ctx, http.MethodPost, f.url(provider), map[string]string{
		"Authorization": "Bearer " + key, "Content-Type": "application/json", "Accept": "application/json",
		"User-Agent": app + "/2.108.1 CodeBuddy/2.108.1", "X-Product": "SaaS", "X-IDE-Type": app, "X-IDE-Name": app,
		"x-requested-with": "XMLHttpRequest", "x-codebuddy-request": "1", // without these: 404
	}, []byte("{}"))
	if err != nil {
		return result{"message": fmt.Sprintf("CodeBuddy (%s) error: %s", provider, err.Error())}
	}
	if r.status == 401 || r.status == 403 {
		return result{"message": "CodeBuddy CN credential invalid or expired."}
	}
	if r.status < 200 || r.status >= 300 {
		return result{"message": fmt.Sprintf("CodeBuddy CN quota API error (%d).", r.status)}
	}
	if _, ok := num(r.json["code"]); !ok || numOr(r.json["code"], -1) != 0 {
		return result{"message": "CodeBuddy CN quota error: " + firstStr(str(r.json["msg"]), "unknown")}
	}
	data := obj(obj(obj(r.json["data"])["Response"])["Data"])
	accounts := arr(data["Accounts"])
	if len(accounts) == 0 {
		return result{"message": "CodeBuddy CN connected. No credit package found."}
	}
	type acc struct {
		m       map[string]any
		cycleMs float64
	}
	cycleEnd := func(m map[string]any) float64 {
		if v := resetTime(m["CycleEndTime"]); v != nil {
			if ts, err := time.Parse(time.RFC3339Nano, v.(string)); err == nil {
				return float64(ts.UnixMilli())
			}
		}
		return math.Inf(1)
	}
	isRefill := func(m map[string]any) bool {
		ce := cycleEnd(m)
		de, ok := num(m["DeductionEndTime"])
		return !math.IsInf(ce, 1) && ok && de-ce > 2*24*60*60*1000
	}
	var refills, bonuses []acc
	for _, raw := range accounts {
		m := obj(raw)
		if m == nil {
			continue
		}
		a := acc{m: m, cycleMs: cycleEnd(m)}
		if isRefill(m) {
			refills = append(refills, a)
		} else {
			bonuses = append(bonuses, a)
		}
	}
	sortAcc := func(xs []acc) {
		for i := 1; i < len(xs); i++ {
			for j := i; j > 0 && xs[j].cycleMs < xs[j-1].cycleMs; j-- {
				xs[j], xs[j-1] = xs[j-1], xs[j]
			}
		}
	}
	sortAcc(refills)
	sortAcc(bonuses)
	numPrecise := func(precise, plain any) float64 {
		if v, ok := num(precise); ok {
			return v
		}
		return numOr(plain, 0)
	}
	q := quotas{}
	seen := map[string]int{}
	for _, a := range refills {
		base := codebuddyCadence(a.m)
		seen[base]++
		name := base
		if seen[base] > 1 {
			name = fmt.Sprintf("%s %d", base, seen[base])
		}
		q[name] = map[string]any{
			"used":    numPrecise(a.m["CycleCapacityUsedPrecise"], a.m["CycleCapacityUsed"]),
			"total":   numPrecise(a.m["CycleCapacitySizePrecise"], a.m["CycleCapacitySize"]),
			"resetAt": resetTime(a.m["CycleEndTime"]), "unlimited": false, "recurring": true,
		}
	}
	for i, a := range bonuses {
		q[fmt.Sprintf("Bonus Pack %d", i+1)] = map[string]any{
			"used":    numPrecise(a.m["CapacityUsedPrecise"], a.m["CapacityUsed"]),
			"total":   numPrecise(a.m["CapacitySizePrecise"], a.m["CapacitySize"]),
			"resetAt": resetTime(a.m["CycleEndTime"]), "unlimited": false, "recurring": false,
		}
	}
	basePkg := map[string]any(nil)
	if len(refills) > 0 {
		basePkg = refills[0].m
	} else {
		basePkg = obj(accounts[0])
	}
	return result{"plan": firstStr(str(basePkg["PackageName"]), str(basePkg["SubProductName"]), "CodeBuddy"), "quotas": q}
}

func codebuddyCadence(m map[string]any) string {
	start := resetTime(m["CycleStartTime"])
	end := resetTime(m["CycleEndTime"])
	if s, ok := start.(string); ok {
		if e, ok := end.(string); ok {
			st, err1 := time.Parse(time.RFC3339Nano, s)
			en, err2 := time.Parse(time.RFC3339Nano, e)
			if err1 == nil && err2 == nil {
				days := en.Sub(st).Hours() / 24
				if days <= 1.5 {
					return "Daily"
				}
				if days <= 10 {
					return "Weekly"
				}
			}
		}
	}
	return "Monthly"
}

// ---------- Google AI Plan (google-ai-plan.js) ----------

var googleAIPlanModels = []struct{ id, name string }{
	{"gemini-4-hydrogen", "Gemini 4 Hydrogen"},
	{"gemini-4-neon", "Gemini 4 Neon"},
	{"gemini-4-carbon", "Gemini 4 Carbon"},
	{"gemini-3.5-flash-lite", "Gemini 3.5 Flash-Lite"},
	{"gemini-flash-lite-latest", "Gemini Flash-Lite Latest"},
}

func (f *Fetcher) googleAIPlan(ctx context.Context, _ string, key string) result {
	if key == "" {
		return result{"plan": "Google AI Ultra", "message": "Google AI Ultra access token not available."}
	}
	q := quotas{}
	type res struct {
		status int
		rows   map[string]map[string]any
	}
	results := make([]res, len(googleAIPlanModels))
	for i, m := range googleAIPlanModels {
		u := f.url("google-ai-plan") + "/" + url.PathEscape(m.id) + ":getUsagePerUserQuota"
		r, err := f.doJSON(ctx, http.MethodGet, u, map[string]string{
			"Accept": "application/json", "Authorization": "Bearer " + key, "User-Agent": "opencode/2.5.1",
		}, nil)
		if err != nil {
			continue
		}
		if r.status < 200 || r.status >= 300 {
			results[i] = res{status: r.status}
			continue
		}
		rows := map[string]map[string]any{}
		for _, raw := range arr(r.json["quotaItems"]) {
			it := obj(raw)
			if it == nil {
				continue
			}
			remaining := clamp(numOr(it["remainingPercentage"], 0), 0, 100)
			typ := strings.ToLower(str(it["type"]))
			named := typ != "" && typ != "tokens"
			key := m.id
			name := m.name
			if named {
				key = m.id + ":" + typ
				name = m.name + " (" + typ + ")"
			}
			rows[key] = map[string]any{"name": name, "used": 100 - remaining, "total": 100, "remaining": remaining,
				"remainingPercentage": remaining, "resetAt": resetTime(it["resetTime"]), "unlimited": false}
		}
		results[i] = res{rows: rows}
		q = mergeRows(q, rows)
	}
	if len(q) > 0 {
		return result{"plan": "Google AI Ultra", "quotas": q}
	}
	for _, r := range results {
		if r.status == 401 {
			return result{"plan": "Google AI Ultra", "message": "Google AI Ultra authentication failed. Reconnect the account."}
		}
	}
	for _, r := range results {
		if r.status == 403 {
			return result{"plan": "Google AI Ultra", "message": "This Google account doesn't have an eligible Google AI Ultra plan."}
		}
	}
	for _, r := range results {
		if r.status != 0 {
			return result{"plan": "Google AI Ultra", "message": fmt.Sprintf("Google AI Ultra quota error (%d).", r.status)}
		}
	}
	return result{"plan": "Google AI Ultra", "message": "Google AI Ultra returned no quota data."}
}

func mergeRows(dst quotas, src map[string]map[string]any) quotas {
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

// ---------- Xiaomi MiMo (xiaomi-mimo.js) ----------

func (f *Fetcher) xiaomiMimo(ctx context.Context, _ string, key string, opts map[string]string) result {
	psd := f.providerPSD(opts)
	// Session path first: weekly quota comes from the account service session.
	if f.MimoUsage != nil && psd != nil {
		account := f.MimoUsage(ctx, psd)
		if p, ok := num(account["percent"]); ok {
			remaining := clamp(math.Round(p), 0, 100)
			used := 100 - remaining
			var resetAt any
			if ra, ok := num(account["resetAt"]); ok && ra > 0 {
				resetAt = time.Unix(int64(ra), 0).UTC().Format(time.RFC3339Nano)
			} else if rd, ok := account["resetDate"].(string); ok && rd != "" {
				if ts, err := time.Parse("2006-01-02", rd); err == nil {
					resetAt = ts.UTC().Format(time.RFC3339Nano)
				}
			}
			return result{"plan": "Xiaomi MiMo Desktop", "quotas": quotas{"Weekly": map[string]any{
				"used": used, "total": 100, "remainingPercentage": remaining, "resetAt": resetAt, "unlimited": false}}}
		}
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return result{"message": "Xiaomi MiMo Desktop not connected. Add credentials to view usage."}
	}
	r, err := f.doJSON(ctx, http.MethodGet, f.url("xiaomi-mimo"), map[string]string{
		"Authorization": "Bearer " + key, "X-Mimo-Source": "mimocode-cli", "Accept": "application/json",
	}, nil)
	if err != nil {
		return result{"message": "Xiaomi MiMo Desktop usage error: " + err.Error()}
	}
	if r.status == 401 {
		return result{"plan": "Xiaomi MiMo Desktop", "message": "Weekly quota requires Xiaomi account session. API key alone is insufficient."}
	}
	if r.status < 200 || r.status >= 300 {
		return result{"plan": "Xiaomi MiMo Desktop", "message": fmt.Sprintf("Usage API error (%d)", r.status)}
	}
	data := obj(r.json["data"])
	codeOK := true
	if c, ok := num(r.json["code"]); ok {
		codeOK = c == 0
	}
	if !codeOK || data == nil {
		return result{"plan": "Xiaomi MiMo Desktop", "message": "Usage endpoint returned unexpected response."}
	}
	p, ok := num(data["percent"])
	if !ok {
		return result{"plan": "Xiaomi MiMo Desktop", "message": "Usage data missing percent field."}
	}
	remaining := clamp(math.Round(p), 0, 100)
	var resetAt any
	if rd, ok := data["resetDate"].(string); ok && rd != "" {
		if ts, err := time.Parse("2006-01-02", rd); err == nil {
			resetAt = ts.UTC().Format(time.RFC3339Nano)
		}
	}
	return result{"plan": "Xiaomi MiMo Desktop", "quotas": quotas{"Weekly": map[string]any{
		"used": 100 - remaining, "total": 100, "remainingPercentage": remaining, "resetAt": resetAt, "unlimited": false}}}
}

// ---------- Zed (zed.js) ----------

func (f *Fetcher) zed(ctx context.Context, _ string, key string, opts map[string]string) result {
	psd := f.providerPSD(opts)
	userID := psdStr(psd, "userId")
	key = strings.TrimSpace(key)
	if key == "" {
		return result{"message": "Zed access token not available. Re-connect Zed to view quota."}
	}
	if userID == "" {
		return result{"message": "Zed credential is missing user id. Re-connect Zed to view quota."}
	}
	zh := map[string]string{"Authorization": userID + " " + key, "Accept": "application/json"}
	if sid := psdStr(psd, "systemId"); sid != "" {
		zh["x-zed-system-id"] = sid
	}
	r, err := f.doJSON(ctx, http.MethodGet, f.url("zed"), zh, nil)
	if err != nil {
		return result{"message": "Zed error: " + err.Error()}
	}
	if r.status == 401 || r.status == 403 {
		return result{"message": "Zed authentication failed. Sign in again from the dashboard or Zed editor."}
	}
	if r.status < 200 || r.status >= 300 {
		text := firstStr(str(r.json["message"]), str(obj(r.json["error"])["message"]), str(r.json["error"]), string(r.body), fmt.Sprintf("HTTP %d", r.status))
		return result{"message": "Zed error: " + text[:min(len(text), 300)]}
	}
	return parseZedUsage(r.json)
}

func parseZedUsage(user map[string]any) result {
	plan := obj(user["plan"])
	var planID string
	if plan != nil {
		planID = firstStr(str(plan["plan_v3"]), str(plan["plan_v2"]), str(plan["plan"]))
	}
	if planID == "" {
		planID = str(user["plan_v3"])
	}
	var resetAt any
	if period := obj(plan["subscription_period"]); period != nil {
		resetAt = resetTime(period["ended_at"])
	}
	if resetAt == nil {
		if period := obj(plan["subscriptionPeriod"]); period != nil {
			resetAt = resetTime(period["endedAt"])
		}
	}
	q := quotas{}
	usage := obj(plan["usage"])
	if usage == nil {
		usage = map[string]any{}
	}
	if ep := obj(usage["edit_predictions"]); ep != nil {
		q["Edit Predictions"] = zedRow(numOr(ep["used"], 0), ep["limit"], resetAt)
	} else if ep := obj(usage["editPredictions"]); ep != nil {
		q["Edit Predictions"] = zedRow(numOr(ep["used"], 0), ep["limit"], resetAt)
	}
	var mr map[string]any
	if v := usage["model_requests"]; v != nil {
		mr = obj(v)
	} else if v := usage["modelRequests"]; v != nil {
		mr = obj(v)
	}
	if mr != nil {
		limitRaw := mr["limit"]
		if limitRaw == nil {
			limitRaw = mr["limit"]
		}
		info := zedLimit(limitRaw)
		if info.unlimited || info.total > 0 {
			q["Hosted Model Requests"] = zedRow(numOr(mr["used"], 0), limitRaw, resetAt)
		}
	}
	label := zedPlanLabel(planID)
	if plan["trial_started_at"] != nil || plan["trialStartedAt"] != nil {
		if !regexp.MustCompile(`(?i)trial`).MatchString(label) {
			label += " (Trial active)"
		}
	}
	var msg any
	if mr != nil && !zedTokenUnlimitedOrPositive(mr["limit"]) {
		msg = "Hosted AI models are billed per token (not request count). Edit Predictions are tracked below. Token spend is on dashboard.zed.dev."
	}
	if plan["has_overdue_invoices"] == true || plan["hasOverdueInvoices"] == true {
		msg = "This Zed account has overdue invoices. Usage may be blocked until billing is resolved."
	}
	return result{"plan": label, "quotas": q, "message": msg,
		"hasOverdueInvoices": plan["has_overdue_invoices"] == true || plan["hasOverdueInvoices"] == true,
		"trialStarted":       plan["trial_started_at"] != nil || plan["trialStartedAt"] != nil,
		"planId":             nilIfEmpty(planID), "resetAt": resetAt}
}

func zedTokenUnlimitedOrPositive(limit any) bool {
	if limit == nil {
		return true
	}
	info := zedLimit(limit)
	return info.unlimited || info.total > 0
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func zedPlanLabel(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "Zed"
	}
	switch strings.ToLower(raw) {
	case "zed_free":
		return "Zed Free"
	case "zed_pro":
		return "Zed Pro"
	case "zed_pro_trial":
		return "Zed Pro Trial"
	case "zed_student":
		return "Zed Student"
	case "zed_business":
		return "Zed Business"
	}
	words := strings.Fields(strings.ReplaceAll(raw, "_", " "))
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + strings.ToLower(w[1:])
	}
	return strings.Join(words, " ")
}

type zedLimitInfo struct {
	unlimited bool
	total     float64
}

func zedLimit(limit any) zedLimitInfo {
	switch v := limit.(type) {
	case nil:
		return zedLimitInfo{}
	case float64:
		return zedLimitInfo{total: math.Max(0, v)}
	case string:
		if strings.EqualFold(strings.TrimSpace(v), "unlimited") {
			return zedLimitInfo{unlimited: true}
		}
		if n, ok := num(strings.TrimSpace(v)); ok {
			return zedLimitInfo{total: math.Max(0, n)}
		}
		return zedLimitInfo{}
	case map[string]any:
		if v["unlimited"] == true {
			return zedLimitInfo{unlimited: true}
		}
		if n, ok := num(v["limited"]); ok {
			return zedLimitInfo{total: math.Max(0, n)}
		}
		if n, ok := num(v["Limited"]); ok {
			return zedLimitInfo{total: math.Max(0, n)}
		}
		return zedLimitInfo{}
	}
	return zedLimitInfo{}
}

func zedRow(used float64, limit any, resetAt any) map[string]any {
	used = math.Max(0, used)
	info := zedLimit(limit)
	if info.unlimited {
		return map[string]any{"used": used, "total": 0.0, "remainingPercentage": 100.0, "resetAt": resetAt, "unlimited": true}
	}
	if info.total <= 0 {
		return map[string]any{"used": used, "total": 0.0, "remainingPercentage": 0.0, "resetAt": resetAt, "unlimited": false}
	}
	clamped := math.Min(used, info.total)
	remaining := math.Max(0, info.total-clamped)
	return map[string]any{"used": clamped, "total": info.total, "remainingPercentage": remaining / info.total * 100,
		"resetAt": resetAt, "unlimited": false}
}

// ---------- MiniMax Code (minimaxCodeUsage.js) ----------

const minimaxCodeSignSecret = "I*7Cf%WZ#S&%1RlZJ&C2"

var minimaxCodeSites = map[string]struct{ agent, platform, lang string }{
	"minimax-code":        {"https://agent.minimaxi.com", "https://www.minimaxi.com", "zh"},
	"minimax-code-global": {"https://agent.minimax.io", "https://platform.minimax.io", "en"},
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// minimaxCodeSigned builds the signed account-API request (signedAccountRequest).
func minimaxCodeSigned(site struct{ agent, platform, lang string }, path, access, userID string, body map[string]any, now time.Time) (string, map[string]string, []byte) {
	nowMS := now.UnixMilli()
	_, tzOffset := now.Zone()
	// In MiniMax Code's order: the signature covers the query as sent.
	var at strings.Builder
	at.WriteString(path)
	for i, kv := range [][2]string{{"device_platform", "mcode"}, {"biz_id", "3"}, {"app_id", "3001"}, {"version_code", "22201"},
		{"unix", fmt.Sprint(nowMS)}, {"timezone_offset", fmt.Sprint(tzOffset)}, {"sys_language", site.lang}, {"lang", site.lang},
		{"device_id", "0"}, {"os_name", "linux"}, {"browser_name", "mcode"}, {"user_id", firstStr(strings.TrimSpace(userID), "0")}, {"client", "mcode"}} {
		at.WriteString(map[bool]string{true: "?", false: "&"}[i == 0] + kv[0] + "=" + url.QueryEscape(kv[1]))
	}
	u := site.agent + at.String()
	ts := fmt.Sprint(nowMS / 1000)
	var jsonBody []byte
	bodyStr := "{}"
	hasBody := body != nil
	if hasBody {
		jsonBody, _ = json.Marshal(body)
		bodyStr = string(jsonBody)
	}
	encAt := url.QueryEscape(at.String())
	sig := md5Hex(ts + minimaxCodeSignSecret)
	if hasBody {
		sig = md5Hex(ts + minimaxCodeSignSecret + bodyStr)
	}
	h := map[string]string{
		"Accept": "application/json", "Content-Type": "application/json", "User-Agent": "MiniMaxCode",
		"Authorization": "Bearer " + access,
		"yy":            md5Hex(encAt + "_" + bodyStr + md5Hex(fmt.Sprint(nowMS)) + "ooui"),
		"x-timestamp":   ts,
		"x-signature":   sig,
	}
	return u, h, jsonBody
}

type minimaxAccountError struct {
	refused bool
	msg     string
}

func (e *minimaxAccountError) Error() string { return e.msg }

func minimaxChecked(env map[string]any, what string) error {
	if env == nil {
		return &minimaxAccountError{msg: what + ": not JSON"}
	}
	if si := obj(env["statusInfo"]); si != nil {
		if code, ok := num(si["code"]); ok && code != 0 {
			if code == 1000048 {
				return &minimaxAccountError{refused: true, msg: what + ": the sign-in was refused"}
			}
			msg := firstStr(str(si["message"]), str(si["msg"]), "status "+fmt.Sprint(int(code)))
			return &minimaxAccountError{msg: what + ": " + msg}
		}
	}
	if br := obj(env["base_resp"]); br != nil {
		if code, ok := num(br["status_code"]); ok && code != 0 {
			msg := firstStr(str(br["status_msg"]), "status "+fmt.Sprint(int(code)))
			return &minimaxAccountError{msg: what + ": " + msg}
		}
	}
	return nil
}

func (f *Fetcher) minimaxAccountCall(ctx context.Context, site struct{ agent, platform, lang string }, path string, access, userID string, body map[string]any, what string) (map[string]any, error) {
	u, h, b := minimaxCodeSigned(site, path, access, userID, body, f.now())
	method := http.MethodGet
	var rd []byte
	if body != nil {
		method = http.MethodPost
		rd = b
	}
	r, err := f.doJSON(ctx, method, u, h, rd)
	if err != nil {
		return nil, &minimaxAccountError{msg: what + ": " + err.Error()}
	}
	if r.status == 401 || r.status == 403 {
		return nil, &minimaxAccountError{refused: true, msg: fmt.Sprintf("%s: the sign-in was refused (HTTP %d)", what, r.status)}
	}
	if r.status < 200 || r.status >= 300 {
		return nil, &minimaxAccountError{msg: fmt.Sprintf("%s: HTTP %d", what, r.status)}
	}
	if r.json == nil {
		return nil, &minimaxAccountError{msg: what + ": not JSON"}
	}
	if err := minimaxChecked(r.json, what); err != nil {
		return nil, err
	}
	return r.json, nil
}

func (f *Fetcher) minimaxCode(ctx context.Context, provider, key string, opts map[string]string) result {
	site, ok := minimaxCodeSites[provider]
	if !ok || key == "" {
		return result{"message": "Usage API not implemented for " + provider}
	}
	psd := f.providerPSD(opts)
	userID := psdStr(psd, "realUserID")
	email, name := "", ""
	if userID == "" {
		env, err := f.minimaxAccountCall(ctx, site, "/v1/api/user/info", key, "", nil, "account")
		if err != nil {
			return minimaxErrResult(err)
		}
		d := obj(env["data"])
		u := obj(d["userInfo"])
		if u == nil {
			u = obj(d["user_info"])
		}
		if u == nil {
			u = obj(env["userInfo"])
		}
		if u == nil {
			u = obj(env["user_info"])
		}
		userID = firstStr(str(u["realUserID"]), str(u["real_user_id"]))
		if userID == "" {
			return result{"message": "account: no user id in the reply"}
		}
		email = firstStr(str(u["userEmail"]), str(u["email"]), str(u["userMail"]), str(u["user_email"]))
		name = firstStr(str(u["name"]), str(u["userName"]), str(u["user_name"]))
	}
	m, err := f.minimaxMembership(ctx, site, key, userID)
	if err != nil {
		return minimaxErrResult(err)
	}
	q := quotas{}
	if bal, ok := m["balance"].(string); ok {
		n, _ := num(bal)
		q["Credits"] = map[string]any{"used": 0.0, "total": n, "isCreditBalance": true, "currency": "credits"}
	}
	if m["hasTokenPlan"] == true {
		if group, _ := m["opGroupId"].(string); group != "" {
			windows, werr := f.minimaxPlanWindowsErr(ctx, site, key, group)
			if werr != nil {
				q["M Plan windows"] = map[string]any{"name": "M Plan windows", "used": 0.0, "total": 0.0, "resetAt": nil, "message": werr.Error()}
			} else {
				for _, w := range windows {
					if nm, ok := w["name"].(string); ok {
						q[nm] = w
					}
				}
			}
		}
	}
	if len(q) == 0 {
		msg := "No usage data returned"
		if m["hasTokenPlan"] == false {
			msg = "Free account (no M Plan)"
		}
		q["Plan"] = map[string]any{"name": "Plan", "used": 0.0, "total": 0.0, "resetAt": nil, "message": msg}
	}
	plan := "Free"
	if m["hasTokenPlan"] == true {
		plan = "M Plan"
		if tier, ok := m["tier"].(string); ok && tier != "" {
			plan += " " + tier
		}
	}
	out := result{"quotas": q, "plan": plan}
	if exp, ok := num(m["expiresAt"]); ok && exp > 0 {
		if exp < 1e12 {
			exp *= 1000
		}
		out["planExpiresAt"] = time.UnixMilli(int64(exp)).UTC().Format(time.RFC3339Nano)
	}
	user := firstStr(email, name, psdStr(psd, "realUserID"), userID)
	if user != "" {
		out["user"] = user
	} else {
		out["user"] = nil
	}
	return out
}

func minimaxErrResult(err error) result {
	var ae *minimaxAccountError
	if errorsAs(err, &ae) && ae.refused {
		return result{"message": "MiniMax Code sign-in expired — unauthorized, please re-authorize (" + ae.msg + ")"}
	}
	return result{"message": err.Error()}
}

func errorsAs(err error, target **minimaxAccountError) bool {
	ae, ok := err.(*minimaxAccountError)
	if ok {
		*target = ae
	}
	return ok
}

func (f *Fetcher) minimaxMembership(ctx context.Context, site struct{ agent, platform, lang string }, access, userID string) (map[string]any, error) {
	type wsInfo struct {
		id any
		m  map[string]any
	}
	var ws *wsInfo
	env, err := f.minimaxAccountCall(ctx, site, "/matrix/api/v1/user/get_user_extra_info", access, userID, map[string]any{}, "workspace")
	if err != nil {
		var ae *minimaxAccountError
		if errorsAs(err, &ae) && ae.refused {
			return nil, err
		}
		env2, err2 := f.minimaxAccountCall(ctx, site, "/matrix/api/v1/commerce/get_membership_info", access, userID, map[string]any{}, "membership")
		if err2 != nil {
			return nil, err2
		}
		return parseMinimaxMembership(env2), nil
	}
	list := arr(env["workspaces"])
	if list == nil {
		if d := obj(env["data"]); d != nil {
			list = arr(d["workspaces"])
		}
	}
	for _, raw := range list {
		w := obj(raw)
		if w == nil || numOr(w["workspace_type"], -1) != 0 {
			continue
		}
		var id any
		if n, ok := num(w["workspace_id"]); ok && n >= 0 {
			id = n
		} else if s := str(w["workspace_id"]); s != "" {
			id = s
		}
		if id != nil {
			ws = &wsInfo{id: id, m: parseMinimaxMembership(w)}
			break
		}
	}
	if ws == nil {
		return map[string]any{}, nil
	}
	envM, merr := f.minimaxAccountCall(ctx, site, "/matrix/api/v1/commerce/get_membership_info", access, userID, map[string]any{"workspace_id": ws.id}, "membership")
	if merr != nil {
		var ae *minimaxAccountError
		if errorsAs(merr, &ae) && ae.refused {
			return nil, merr
		}
		return ws.m, nil
	}
	m := parseMinimaxMembership(envM)
	merged := map[string]any{}
	for k, v := range ws.m {
		merged[k] = v
	}
	for k, v := range m {
		merged[k] = v
	}
	if ws.m["hasTokenPlan"] == true || m["hasTokenPlan"] == true {
		merged["hasTokenPlan"] = true
	} else if ws.m["hasTokenPlan"] == false || m["hasTokenPlan"] == false {
		merged["hasTokenPlan"] = false
	}
	if g := firstStr(fmt.Sprint(ws.m["opGroupId"]), fmt.Sprint(m["opGroupId"])); g != "" {
		merged["opGroupId"] = g
	}
	return merged, nil
}

func parseMinimaxMembership(e map[string]any) map[string]any {
	d := obj(e["data"])
	pick := func(k string) any {
		if e != nil {
			if v, ok := e[k]; ok && v != nil {
				return v
			}
		}
		if d != nil {
			return d[k]
		}
		return nil
	}
	out := map[string]any{}
	if b, ok := pick("has_token_plan").(bool); ok {
		out["hasTokenPlan"] = b
	}
	if s := strings.TrimSpace(str(pick("op_group_id"))); s != "" {
		out["opGroupId"] = s
	}
	if s := strings.TrimSpace(str(pick("token_plan_tier"))); s != "" {
		out["tier"] = s
	}
	if n, ok := num(pick("token_plan_expires_at")); ok && n > 0 {
		out["expiresAt"] = n
	}
	balance := ""
	sum := obj(e["op_credit_summary"])
	if sum == nil {
		sum = obj(d["op_credit_summary"])
	}
	if sum != nil {
		balance = strings.TrimSpace(str(sum["total_remaining_amount"]))
	}
	if balance == "" {
		switch v := pick("opcredit_balance").(type) {
		case string:
			balance = strings.TrimSpace(v)
		case float64:
			balance = strconv.FormatFloat(v, 'f', -1, 64)
		}
	}
	if balance != "" {
		out["balance"] = balance
	}
	return out
}

func (f *Fetcher) minimaxPlanWindowsErr(ctx context.Context, site struct{ agent, platform, lang string }, access, group string) ([]map[string]any, error) {
	h := map[string]string{"Accept": "application/json", "Authorization": "Bearer " + access}
	if group != "" {
		h["X-Group-Id"] = group
	}
	r, err := f.doJSON(ctx, http.MethodGet, site.platform+"/v1/api/openplatform/coding_plan/remains", h, nil)
	if err != nil {
		return nil, err
	}
	if r.status < 200 || r.status >= 300 {
		return nil, fmt.Errorf("M Plan: HTTP %d", r.status)
	}
	ws, perr := parseMinimaxPlanWindowsErr(r.json)
	if perr != nil {
		return nil, perr
	}
	return ws, nil
}

func parseMinimaxPlanWindowsErr(body map[string]any) ([]map[string]any, error) {
	br := obj(body["base_resp"])
	if br != nil {
		if code, ok := num(br["status_code"]); ok && code != 0 {
			return nil, fmt.Errorf("%s", firstStr(str(br["status_msg"]), "MiniMax said "+fmt.Sprint(int(code))))
		}
	}
	if br == nil && arr(body["model_remains"]) == nil {
		return nil, fmt.Errorf("no plan in the reply")
	}
	var out []map[string]any
	ms := func(n float64) float64 {
		if n < 1e12 {
			return n * 1000
		}
		return n
	}
	for _, raw := range arr(body["model_remains"]) {
		k := obj(raw)
		if k == nil {
			continue
		}
		name := strings.TrimSpace(str(k["model_name"]))
		if name == "" {
			continue
		}
		ciStatus, _ := num(k["current_interval_status"])
		cwStatus, _ := num(k["current_weekly_status"])
		ciTotal, ciOk := num(k["current_interval_total_count"])
		cwTotal, cwOk := num(k["current_weekly_total_count"])
		if ciStatus == 3 && cwStatus == 3 && ciOk && ciTotal == 0 && cwOk && cwTotal == 0 {
			continue
		}
		general := strings.EqualFold(name, "general")
		type win struct {
			left       float64
			hasLeft    bool
			status     float64
			start, end float64
			week       bool
		}
		mkWin := func(leftKey, statusKey, startKey, endKey string, week bool) win {
			l, ok := num(k[leftKey])
			return win{left: l, hasLeft: ok, status: numOr(k[statusKey], 0), start: numOr(k[startKey], 0), end: numOr(k[endKey], 0), week: week}
		}
		for _, x := range []win{
			mkWin("current_interval_remaining_percent", "current_interval_status", "start_time", "end_time", false),
			mkWin("current_weekly_remaining_percent", "current_weekly_status", "weekly_start_time", "weekly_end_time", true),
		} {
			if x.status == 3 || (!x.hasLeft && x.status != 2) {
				continue
			}
			left := x.left
			if x.status == 2 {
				left = 0
			} else {
				left = clamp(left, 0, 100)
			}
			span := 0.0
			if x.start > 0 && x.end > x.start {
				span = ms(x.end) - ms(x.start)
			} else if x.week {
				span = 7 * 86400 * 1000
			}
			label := "Allowance"
			switch {
			case x.week:
				label = "7 days"
			case span > 86400*1000 && math.Mod(span, 86400*1000) == 0:
				label = fmt.Sprintf("%d days", int(span/(86400*1000)))
			case span >= 3600*1000 && math.Mod(span, 3600*1000) == 0:
				label = fmt.Sprintf("%d hours", int(span/(3600*1000)))
			case span > 0:
				label = fmt.Sprintf("%d minutes", int(span/60000))
			}
			windowName := label
			if !general {
				windowName = strings.ToUpper(name[:1]) + name[1:] + " · " + label
			}
			var resetAt any
			if x.end > 0 {
				resetAt = time.UnixMilli(int64(ms(x.end))).UTC().Format(time.RFC3339Nano)
			}
			out = append(out, map[string]any{"name": windowName, "used": 100 - left, "total": 100.0,
				"remaining": left, "remainingPercentage": left, "resetAt": resetAt})
		}
	}
	return out, nil
}

// firstStr mirrors JS `a || b || c`.
func firstStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
