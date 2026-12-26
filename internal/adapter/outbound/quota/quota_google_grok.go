package quota

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"runtime"
	"strings"
	"time"
)

// Port of 9router open-sse/services/usage/google.js, antigravity-weekly.js
// and grok-cli.js (+ grokCliQuotaFrame.js).

const (
	antigravityVersion = "2.33.0"
	antigravityUA      = "antigravity/hub/" + antigravityVersion + " darwin/arm64"
	claudeUA           = "claude-cli/2.1.337 (external, cli)"
	grokCLIVersion     = "1.0.44"
	grokCLIUA          = "grok-shell/" + grokCLIVersion + " (linux; x86_64)"
	grokClientID       = "grok-shell"
)

func platformEnum() int {
	switch runtime.GOOS {
	case "darwin":
		if runtime.GOARCH == "arm64" {
			return 2
		}
		return 1
	case "linux":
		if runtime.GOARCH == "arm64" {
			return 4
		}
		return 3
	case "windows":
		return 5
	}
	return 0
}

func clientMetadata() map[string]any {
	return map[string]any{"ideType": 9, "platform": platformEnum(), "pluginType": 2}
}

func normalizeCloudCodeProjectID(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(strings.Trim(strings.TrimSpace(t), `"`))
	case map[string]any:
		return normalizeCloudCodeProjectID(t["id"])
	}
	return ""
}

// ---------- Gemini CLI ----------

func (f *Fetcher) geminiCli(ctx context.Context, _ string, key string, opts map[string]string) result {
	psd := f.providerPSD(opts)
	projectID := normalizeCloudCodeProjectID(psd["projectId"])
	plan := "Free"
	if projectID == "" {
		if sub := f.geminiSubscriptionInfo(ctx, key); sub != nil {
			projectID = normalizeCloudCodeProjectID(sub["cloudaicompanionProject"])
			if tier := obj(sub["currentTier"]); tier != nil {
				if n := str(tier["name"]); n != "" {
					plan = n
				}
			}
		}
	}
	if projectID == "" {
		return result{"plan": plan, "message": "Gemini CLI project ID not available. Reconnect Gemini CLI, or configure a Google Cloud project with Gemini Code Assist access before checking quota."}
	}
	body, _ := json.Marshal(map[string]any{"project": projectID})
	r, err := f.doJSON(ctx, http.MethodPost, f.url("gemini-cli.quota"), map[string]string{
		"Authorization": "Bearer " + key, "Content-Type": "application/json",
	}, body)
	if err != nil {
		return result{"message": "Gemini CLI error: " + err.Error()}
	}
	if r.status < 200 || r.status >= 300 {
		return result{"plan": plan, "message": fmt.Sprintf("Gemini CLI quota error (%d).", r.status)}
	}
	q := quotas{}
	for _, raw := range arr(r.json["buckets"]) {
		b := obj(raw)
		if b == nil {
			continue
		}
		modelID := str(b["modelId"])
		if modelID == "" || b["remainingFraction"] == nil {
			continue
		}
		rf := numOr(b["remainingFraction"], 0)
		const total = 1000
		remaining := math.Round(total * rf)
		used := math.Max(0, total-remaining)
		q[modelID] = map[string]any{"used": used, "total": float64(total), "resetAt": resetTime(b["resetTime"]),
			"remainingPercentage": rf * 100, "unlimited": false}
	}
	return result{"plan": plan, "quotas": q}
}

func (f *Fetcher) geminiSubscriptionInfo(ctx context.Context, key string) map[string]any {
	body, _ := json.Marshal(map[string]any{"metadata": clientMetadata()})
	r, err := f.doJSON(ctx, http.MethodPost, f.url("gemini-cli.load"), map[string]string{
		"Authorization": "Bearer " + key, "Content-Type": "application/json",
	}, body)
	if err != nil || r.status < 200 || r.status >= 300 {
		return nil
	}
	return r.json
}

// ---------- Antigravity ----------

var antigravityImportantModels = func() map[string]bool {
	ids := []string{
		"gemini-helium-low", "gemini-helium-medium", "gemini-helium-high", "gemini-helium-xhigh",
		"gemini-4-hydrogen-xhigh", "gemini-4-hydrogen-high", "gemini-4-hydrogen-medium", "gemini-4-hydrogen-low",
		"gemini-4-carbon-high", "gemini-4-carbon-medium", "gemini-4-carbon-low",
		"gemini-4-argon-high", "gemini-4-argon-medium", "gemini-4-argon-low",
		"gemini-4-neon-xhigh", "gemini-4-neon-high", "gemini-4-neon-medium", "gemini-4-neon-low",
		"gemini-3.8-flash-high", "gemini-3.8-flash-medium", "gemini-3.8-flash-low",
		"gemini-3.7-flash-high", "gemini-3.7-flash-medium", "gemini-3.7-flash-low",
		"gemini-3.6-flash-high", "gemini-3.6-flash-medium", "gemini-3.6-flash-low",
		"gemini-3.1-pro-high", "gemini-pro-agent", "gemini-3.1-pro-low",
		"claude-sonnet-5-5-max", "claude-sonnet-5-5-high", "claude-sonnet-5-5-medium", "claude-sonnet-5-5-low", "claude-sonnet-5-5",
		"claude-opus-5-5-max", "claude-opus-5-5-high", "claude-opus-5-5-medium", "claude-opus-5-5-low", "claude-opus-5-5",
		"claude-sonnet-4-6", "claude-opus-4-6-thinking", "gpt-5.3-codex-spark", "gpt-oss-120b-medium",
		"gemini-3.1-flash-image",
	}
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}()

func (f *Fetcher) antigravitySubscriptionInfo(ctx context.Context, key string) map[string]any {
	body, _ := json.Marshal(map[string]any{"metadata": clientMetadata(), "mode": 1})
	r, err := f.doJSON(ctx, http.MethodPost, f.url("antigravity.load"), map[string]string{
		"Authorization": "Bearer " + key, "User-Agent": antigravityUA, "Content-Type": "application/json",
	}, body)
	if err != nil || r.status < 200 || r.status >= 300 {
		return nil
	}
	return r.json
}

func (f *Fetcher) antigravity(ctx context.Context, _ string, key string, opts map[string]string) result {
	sub := f.antigravitySubscriptionInfo(ctx, key)
	projectID := ""
	if sub != nil {
		projectID = normalizeCloudCodeProjectID(sub["cloudaicompanionProject"])
	}
	payload := map[string]any{}
	if projectID != "" {
		payload["project"] = projectID
	}
	body, _ := json.Marshal(payload)
	r, err := f.doJSON(ctx, http.MethodPost, f.url("antigravity.quota"), map[string]string{
		"Authorization": "Bearer " + key, "User-Agent": antigravityUA, "Content-Type": "application/json",
		"X-Client-Name": "antigravity", "X-Client-Version": antigravityVersion,
	}, body)
	if err != nil {
		return result{"message": "Antigravity error: " + err.Error()}
	}
	if r.status == 403 {
		return result{"message": "Antigravity quota API access forbidden. Chat may still work.", "quotas": quotas{}}
	}
	if r.status == 401 {
		return result{"message": "Antigravity quota API authentication expired. Chat may still work.", "quotas": quotas{}}
	}
	if r.status < 200 || r.status >= 300 {
		return result{"message": fmt.Sprintf("Antigravity error: Antigravity API error: %d", r.status)}
	}
	q := quotas{}
	isFreeTier := true
	if sub != nil {
		if pt := obj(sub["paidTier"]); pt != nil {
			if id := str(pt["id"]); id != "" && id != "free-tier" {
				isFreeTier = false
			}
		}
	}
	if !isFreeTier {
		models := obj(r.json["models"])
		for modelKey, rawInfo := range models {
			info := obj(rawInfo)
			if info == nil || info["quotaInfo"] == nil {
				continue
			}
			if b, _ := info["isInternal"].(bool); b || !antigravityImportantModels[modelKey] {
				continue
			}
			qi := obj(info["quotaInfo"])
			rf := numOr(qi["remainingFraction"], 0)
			const total = 1000
			remaining := math.Round(total * rf)
			used := total - remaining
			name := firstStr(str(info["displayName"]), modelKey)
			q[modelKey] = map[string]any{"used": used, "total": float64(total), "resetAt": resetTime(qi["resetTime"]),
				"remainingPercentage": rf * 100, "unlimited": false, "displayName": name}
		}
	}

	weekly := f.fetchAntigravityWeekly(ctx, key, projectID)
	reconcile := func(target string, family func(string) bool) {
		wq := obj(weekly[target])
		if wq == nil {
			return
		}
		var entries []string
		for k := range q {
			if family(k) {
				entries = append(entries, k)
			}
		}
		if len(entries) == 0 {
			return
		}
		allExhausted := true
		for _, k := range entries {
			if numOr(obj(q[k])["remainingPercentage"], 0) != 0 {
				allExhausted = false
				break
			}
		}
		if !allExhausted || numOr(wq["remainingPercentage"], 0) <= 0 {
			return
		}
		var maxReset time.Time
		var maxResetStr any
		for _, k := range entries {
			if s := str(obj(q[k])["resetAt"]); s != "" {
				if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
					if maxReset.IsZero() || t.After(maxReset) {
						maxReset, maxResetStr = t, s
					}
				}
			}
		}
		wq["used"] = wq["total"]
		wq["remainingPercentage"] = 0.0
		if maxResetStr != nil {
			wq["resetAt"] = maxResetStr
		}
	}
	reconcile("gemini_argon_session", func(k string) bool { return strings.HasPrefix(k, "gemini-") && strings.Contains(k, "argon") })
	reconcile("gemini_session", func(k string) bool {
		return strings.HasPrefix(k, "gemini-") && !strings.Contains(k, "image") && !strings.Contains(k, "argon")
	})
	reconcile("claude_gpt_session", func(k string) bool { return strings.HasPrefix(k, "claude-") })
	for k, v := range weekly {
		q[k] = v
	}
	plan := "Unknown"
	if sub != nil {
		if tier := obj(sub["currentTier"]); tier != nil {
			if n := str(tier["name"]); n != "" {
				plan = n
			}
		}
	}
	return result{"plan": plan, "quotas": q, "subscriptionInfo": sub}
}

var antigravityGroupConfigs = []struct {
	match            func(string) bool
	weekly, session  string
	weeklyName, sess string
}{
	{func(s string) bool { return strings.Contains(strings.ToLower(s), "argon") },
		"gemini_argon_weekly", "gemini_argon_session", "Gemini 4 Argon (Weekly)", "Gemini 4 Argon (5h)"},
	{func(s string) bool { return strings.Contains(strings.ToLower(s), "gemini") },
		"gemini_weekly", "gemini_session", "Gemini (Weekly)", "Gemini (5h)"},
	{func(s string) bool {
		l := strings.ToLower(s)
		return strings.Contains(l, "claude") || strings.Contains(l, "gpt")
	}, "claude_gpt_weekly", "claude_gpt_session", "Claude & GPT (Weekly)", "Claude & GPT (5h)"},
}

func parseWeeklyQuotaSummary(data map[string]any) quotas {
	out := quotas{}
	if data == nil {
		return out
	}
	var groups []any
	if a, ok := data["groups"].([]any); ok {
		groups = a
	} else if qs := obj(data["quotaSummary"]); qs != nil {
		if a, ok := qs["groups"].([]any); ok {
			groups = a
		}
	}
	if groups == nil {
		return out
	}
	for _, g := range groups {
		gm := obj(g)
		if gm == nil {
			continue
		}
		displayName := str(gm["displayName"])
		buckets := arr(gm["buckets"])
		for _, b := range buckets {
			bm := obj(b)
			if bm == nil {
				continue
			}
			windowType := strings.ToLower(str(bm["window"]))
			bucketText := strings.ToLower(firstStr(str(bm["bucketId"]), "") + " " + str(bm["displayName"]))
			isWeekly := windowType == "weekly" || strings.Contains(bucketText, "weekly")
			isSession := windowType == "5h" || strings.Contains(bucketText, "five hour") || strings.Contains(bucketText, "5h") || strings.Contains(bucketText, "daily") || windowType == "daily"
			if !isWeekly && !isSession {
				continue
			}
			if bm["disabled"] == true && isWeekly {
				continue
			}
			rf := 0.0
			if bm["disabled"] != true {
				if n, ok := num(bm["remainingFraction"]); ok {
					rf = n
				} else {
					continue
				}
			}
			for _, cfg := range antigravityGroupConfigs {
				if !cfg.match(displayName) {
					continue
				}
				target, display := cfg.session, cfg.sess
				if isWeekly {
					target, display = cfg.weekly, cfg.weeklyName
				}
				if _, exists := out[target]; exists {
					break
				}
				const total = 1000
				remaining := math.Round(total * rf)
				used := math.Max(0, total-remaining)
				out[target] = map[string]any{"used": used, "total": float64(total), "resetAt": resetTime(bm["resetTime"]),
					"remainingPercentage": rf * 100, "unlimited": false, "displayName": display}
				break
			}
		}
	}
	return out
}

func (f *Fetcher) fetchAntigravityWeekly(ctx context.Context, key, projectID string) quotas {
	payload := map[string]any{}
	if projectID != "" {
		payload["project"] = projectID
	}
	body, _ := json.Marshal(payload)
	r, err := f.doJSON(ctx, http.MethodPost, f.url("antigravity.summary"), map[string]string{
		"Authorization": "Bearer " + key, "User-Agent": antigravityUA, "Content-Type": "application/json",
		"X-Client-Name": "antigravity", "X-Client-Version": antigravityVersion,
	}, body)
	if err != nil || r.status < 200 || r.status >= 300 {
		return quotas{}
	}
	return parseWeeklyQuotaSummary(r.json)
}

// ---------- Grok CLI ----------

func grokHeaders(key string, psd map[string]any) map[string]string {
	h := map[string]string{
		"Authorization": "Bearer " + key, "Accept": "application/json", "User-Agent": grokCLIUA,
		"x-xai-token-auth": "xai-grok-cli", "x-grok-client-identifier": grokClientID,
		"x-grok-client-version": grokCLIVersion, "x-grok-client-mode": "headless",
	}
	if email := psdStr(psd, "email"); email != "" {
		h["x-email"] = email
	}
	uid := firstStr(psdStr(psd, "userId"), psdStr(psd, "principalId"))
	if uid != "" {
		h["x-userid"] = uid
	}
	return h
}

func unwrapVal(v any, fallback float64) float64 {
	if v == nil {
		return fallback
	}
	if m, ok := v.(map[string]any); ok {
		if inner, ok := m["val"]; ok {
			if n, ok := num(inner); ok {
				return n
			}
			return fallback
		}
		return fallback
	}
	if n, ok := num(v); ok {
		return n
	}
	return fallback
}

func finiteOrNaN(v float64, ok bool) float64 {
	if !ok {
		return math.NaN()
	}
	return v
}

func grokSubscriptionTier(user, config map[string]any) string {
	var raw any
	if user != nil {
		raw = first(user, "subscriptionTier", "subscription_tier")
		if raw == nil {
			if sub := obj(user["subscription"]); sub != nil {
				raw = sub["tier"]
			}
		}
	}
	if raw == nil && config != nil {
		raw = first(config, "subscriptionTier", "subscription_tier")
	}
	s, _ := raw.(string)
	return strings.TrimSpace(s)
}

func grokResolvePlan(user, config map[string]any) string {
	if tier := grokSubscriptionTier(user, config); tier != "" {
		repl := strings.NewReplacer("_", " ", "-", " ")
		words := strings.Fields(repl.Replace(tier))
		for i, w := range words {
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
		return strings.Join(words, " ")
	}
	if user != nil && user["hasGrokCodeAccess"] == true {
		return "Grok Code"
	}
	return "Grok Build"
}

func grokPlanFromToken(key string) string {
	parts := strings.Split(key, ".")
	if len(parts) < 2 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		if raw2, err2 := base64.URLEncoding.DecodeString(parts[1]); err2 == nil {
			raw = raw2
		} else {
			return ""
		}
	}
	var payload map[string]any
	if json.Unmarshal(raw, &payload) != nil {
		return ""
	}
	tier, ok := num(payload["tier"])
	if !ok {
		return ""
	}
	return map[int]string{0: "Free", 1: "SuperGrok", 2: "X Basic", 3: "X Premium", 4: "X Premium Plus", 5: "SuperGrok Heavy", 6: "SuperGrok Lite"}[int(tier)]
}

func grokMakeQuota(used, total float64, resetAt any, unlimited bool) map[string]any {
	safeTotal := math.Max(0, total)
	safeUsed := math.Max(0, used)
	if unlimited || safeTotal == 0 {
		rp := 0.0
		if unlimited {
			rp = 100.0
		}
		return map[string]any{"used": safeUsed, "total": 0.0, "remainingPercentage": rp, "resetAt": resetAt, "unlimited": true}
	}
	remaining := math.Max(0, safeTotal-safeUsed)
	return map[string]any{"used": safeUsed, "total": safeTotal, "remainingPercentage": remaining / safeTotal * 100,
		"resetAt": resetAt, "unlimited": false}
}

func parseGrokCliBilling(billing, user map[string]any) (string, quotas, bool) {
	root := billing
	if root == nil {
		root = map[string]any{}
	}
	config := obj(root["config"])
	if config == nil {
		config = root
	}
	parseFirst := func(m map[string]any, keys ...string) any {
		if m == nil {
			return nil
		}
		for _, k := range keys {
			if v, ok := m[k]; ok && v != nil {
				if rt := resetTime(v); rt != nil {
					return rt
				}
			}
		}
		return nil
	}
	var periodEnd any
	if cp := obj(config["currentPeriod"]); cp != nil {
		periodEnd = parseFirst(cp, "end")
	}
	if periodEnd == nil {
		periodEnd = parseFirst(config, "billingPeriodEnd", "billing_period_end")
	}
	if periodEnd == nil {
		periodEnd = parseFirst(config, "resetAt", "resetsAt", "periodEnd")
	}
	if periodEnd == nil {
		periodEnd = parseFirst(root, "billingPeriodEnd", "billing_period_end", "resetAt", "resetsAt", "periodEnd")
	}
	qs := quotas{}
	tier := grokSubscriptionTier(user, config)
	subAccess := tier != "" && !strings.EqualFold(tier, "free") && !strings.EqualFold(tier, "none") && !strings.EqualFold(tier, "null")

	monthlyLimit := unwrapVal(firstNN(config["monthlyLimit"], config["monthly_limit"], root["monthlyLimit"], root["monthly_limit"]), math.NaN())
	includedUsed := unwrapVal(firstNN(config["includedUsed"], config["included_used"], root["includedUsed"], root["included_used"]), math.NaN())
	totalUsed := unwrapVal(firstNN(config["totalUsed"], config["total_used"], root["totalUsed"], root["total_used"]), math.NaN())
	if !math.IsNaN(monthlyLimit) && monthlyLimit > 0 {
		used := 0.0
		if !math.IsNaN(includedUsed) {
			used = includedUsed
		} else if !math.IsNaN(totalUsed) {
			used = totalUsed
		}
		qs["Monthly included"] = grokMakeQuota(used, monthlyLimit, periodEnd, false)
	}
	cap := unwrapVal(firstNN(config["onDemandCap"], root["onDemandCap"]), math.NaN())
	usedRaw := unwrapVal(firstNN(config["onDemandUsed"], root["onDemandUsed"]), math.NaN())
	if !math.IsNaN(cap) && cap > 0 {
		used := 0.0
		if !math.IsNaN(usedRaw) {
			used = math.Max(0, usedRaw)
		}
		qs["On-demand"] = grokMakeQuota(used, cap, periodEnd, false)
	} else if !subAccess && !math.IsNaN(cap) && cap == 0 && !math.IsNaN(usedRaw) {
		qs["On-demand"] = map[string]any{"used": 1.0, "total": 1.0, "remainingPercentage": 0.0, "resetAt": periodEnd, "unlimited": false}
	}
	prepaid := unwrapVal(firstNN(config["prepaidBalance"], root["prepaidBalance"]), math.NaN())
	if !math.IsNaN(prepaid) && prepaid > 0 {
		qs["Prepaid"] = map[string]any{"used": 0.0, "total": prepaid, "remainingPercentage": 100.0, "resetAt": nil, "unlimited": false}
	}
	usedPct := unwrapVal(firstNN(config["creditUsagePercent"], config["credit_usage_percent"], root["creditUsagePercent"]), math.NaN())
	if !math.IsNaN(usedPct) && usedPct >= 0 {
		qs["Weekly SuperGrok"] = grokMakeQuota(math.Max(0, math.Min(100, usedPct)), 100, periodEnd, false)
	}
	bags := []any{root["credits"], root["creditBalance"], root["usage"], config["credits"], config["includedCredits"], config["subscriptionCredits"]}
	for _, b := range bags {
		bag := obj(b)
		if bag == nil {
			continue
		}
		total := unwrapVal(firstNN(bag["total"], bag["limit"], bag["cap"], bag["allocation"], bag["amount"]), math.NaN())
		used := unwrapVal(firstNN(bag["used"], bag["spent"], bag["consumed"]), math.NaN())
		remaining := unwrapVal(firstNN(bag["remaining"], bag["balance"], bag["left"]), math.NaN())
		if qs["Credits"] == nil {
			if !math.IsNaN(total) && total > 0 {
				u := 0.0
				if !math.IsNaN(used) {
					u = used
				} else if !math.IsNaN(remaining) {
					u = math.Max(0, total-remaining)
				}
				reset := resetTime(firstNN(bag["resetAt"], bag["resetsAt"], bag["end"]))
				if reset == nil {
					reset = periodEnd
				}
				qs["Credits"] = grokMakeQuota(u, total, reset, false)
			} else if !math.IsNaN(remaining) && remaining >= 0 {
				total := 1.0
				rp := 0.0
				if remaining > 0 {
					total, rp = remaining, 100.0
				}
				qs["Credits"] = map[string]any{"used": 0.0, "total": total, "remainingPercentage": rp, "resetAt": periodEnd, "unlimited": false}
			}
		}
	}
	return grokResolvePlan(user, config), qs, subAccess
}

func (f *Fetcher) grokCli(ctx context.Context, _ string, key string, opts map[string]string) result {
	psd := f.providerPSD(opts)
	headers := grokHeaders(key, psd)
	type res struct {
		r   *reply
		err error
	}
	chBr, chUr := make(chan res, 1), make(chan res, 1)
	go func() {
		r, e := f.doJSON(ctx, http.MethodGet, f.url("grok-cli.billing"), headers, nil)
		chBr <- res{r, e}
	}()
	go func() { r, e := f.doJSON(ctx, http.MethodGet, f.url("grok-cli.user"), headers, nil); chUr <- res{r, e} }()
	br, ur := <-chBr, <-chUr
	if br.err != nil {
		return result{"message": "Grok CLI usage error: " + br.err.Error()}
	}
	r := br.r
	if r.status == 401 || r.status == 403 {
		return result{"message": "Grok CLI authentication expired. Please re-authorize."}
	}
	if r.status < 200 || r.status >= 300 {
		trimmed := ""
		if t := strings.TrimSpace(string(r.body)); t != "" {
			if len(t) > 200 {
				t = t[:200]
			}
			trimmed = ": " + t
		}
		return result{"message": fmt.Sprintf("Grok CLI billing API error (%d)%s", r.status, trimmed)}
	}
	if r.json == nil {
		return result{"message": "Grok CLI billing response was not JSON."}
	}
	var user map[string]any
	if ur.err == nil && ur.r.status >= 200 && ur.r.status < 300 {
		user = ur.r.json
	}
	plan, qq, subAccess := parseGrokCliBilling(r.json, user)
	if tp := grokPlanFromToken(key); tp != "" {
		plan = tp
	}
	if len(qq) == 0 {
		if gq := f.grokGrpcQuotas(ctx, key); gq != nil {
			return result{"plan": plan, "quotas": gq}
		}
		msg := "Grok Build connected, but no credit allotment was returned. Free promo may be exhausted."
		if subAccess {
			msg = "Subscription access is active; Grok does not expose a numeric included quota."
		}
		return result{"plan": plan, "message": msg, "quotas": quotas{}}
	}
	return result{"plan": plan, "quotas": qq}
}

func (f *Fetcher) grokGrpcQuotas(ctx context.Context, key string) quotas {
	body := []byte{0, 0, 0, 0, 0}
	r, err := f.doJSON(ctx, http.MethodPost, f.url("grok-cli.grpc"), map[string]string{
		"Authorization": "Bearer " + key, "Content-Type": "application/grpc-web+proto",
		"X-Grpc-Web": "1", "Accept": "application/grpc-web+proto",
	}, body)
	if err != nil || r.status < 200 || r.status >= 300 {
		return nil
	}
	percent, resetAt, ok := decodeGrokCreditsFrame(r.body)
	if !ok {
		return nil
	}
	used := math.Round(math.Max(0, math.Min(100, percent)))
	return quotas{"Weekly SuperGrok": grokMakeQuota(used, 100, resetAt, false)}
}

// ---------- gRPC-web credits frame ----------

type protoField struct {
	wireType int
	bytes    []byte
	value    uint64
}

func readProtoStringVarint(b []byte, off int) (uint64, int, bool) {
	var result uint64
	var shift uint
	for {
		if off >= len(b) || shift > 70 {
			return 0, off, false
		}
		by := b[off]
		off++
		result |= uint64(by&0x7f) << shift
		if by&0x80 == 0 {
			return result, off, true
		}
		shift += 7
	}
}

func protoFieldAt(b []byte, off int) (int, protoField, int, bool) {
	tag, next, ok := readProtoStringVarint(b, off)
	if !ok {
		return 0, protoField{}, off, false
	}
	num := int(tag >> 3)
	wt := int(tag & 7)
	if num == 0 {
		return 0, protoField{}, off, false
	}
	switch wt {
	case 0:
		v, n, ok := readProtoStringVarint(b, next)
		if !ok {
			return 0, protoField{}, off, false
		}
		return num, protoField{wireType: 0, value: v}, n, true
	case 2:
		ln, n, ok := readProtoStringVarint(b, next)
		if !ok || int(ln) < 0 || n+int(ln) > len(b) {
			return 0, protoField{}, off, false
		}
		return num, protoField{wireType: 2, bytes: b[n : n+int(ln)]}, n + int(ln), true
	case 1:
		if next+8 > len(b) {
			return 0, protoField{}, off, false
		}
		return num, protoField{wireType: 1, bytes: b[next : next+8]}, next + 8, true
	case 5:
		if next+4 > len(b) {
			return 0, protoField{}, off, false
		}
		return num, protoField{wireType: 5, bytes: b[next : next+4]}, next + 4, true
	}
	return 0, protoField{}, off, false
}

func decodeProtoFields(b []byte) (map[int]protoField, bool) {
	out := map[int]protoField{}
	for off := 0; off < len(b); {
		num, fld, next, ok := protoFieldAt(b, off)
		if !ok {
			return nil, false
		}
		out[num] = fld
		off = next
	}
	return out, true
}

func probeGrokFrame(b []byte, off int) (flag byte, start, length int, ok bool) {
	if off < 0 || len(b)-off < 5 {
		return 0, 0, 0, false
	}
	flag = b[off]
	if flag != 0 && flag != 1 && flag != 0x80 && flag != 0x81 {
		return 0, 0, 0, false
	}
	length = int(binary.BigEndian.Uint32(b[off+1 : off+5]))
	if length > len(b)-(off+5) {
		return 0, 0, 0, false
	}
	return flag, off + 5, length, true
}

func decodeGrokCreditsFrame(b []byte) (float64, any, bool) {
	if len(b) == 0 {
		return 0, nil, false
	}
	payload := b
	if _, _, _, ok := probeGrokFrame(b, 0); ok {
		payload = nil
		off := 0
		for off < len(b) {
			flag, start, length, ok := probeGrokFrame(b, off)
			if !ok {
				return 0, nil, false
			}
			off = start + length
			if flag&0x80 == 0 {
				payload = b[start : start+length]
				break
			}
		}
		if payload == nil {
			return 0, nil, false
		}
	}
	top, ok := decodeProtoFields(payload)
	if !ok {
		return 0, nil, false
	}
	ciField, ok := top[1]
	if !ok || ciField.wireType != 2 {
		return 0, nil, false
	}
	ci, ok := decodeProtoFields(ciField.bytes)
	if !ok {
		return 0, nil, false
	}
	ratio := 0.0
	if f, ok := ci[1]; ok {
		switch f.wireType {
		case 5:
			ratio = float64(math.Float32frombits(binary.LittleEndian.Uint32(f.bytes)))
		case 1:
			ratio = math.Float64frombits(binary.LittleEndian.Uint64(f.bytes))
		default:
			return 0, nil, false
		}
	}
	if math.IsNaN(ratio) || math.IsInf(ratio, 0) || ratio < 0 {
		return 0, nil, false
	}
	var resetAt any
	if f, ok := ci[5]; ok && f.wireType == 2 {
		if tf, ok := decodeProtoFields(f.bytes); ok {
			var sec, nanos uint64
			if sf, ok := tf[1]; ok && sf.wireType == 0 {
				sec = sf.value
			}
			if nf, ok := tf[2]; ok && nf.wireType == 0 {
				nanos = nf.value
			}
			millis := int64(sec)*1000 + int64(math.Round(float64(nanos)/1e6))
			resetAt = time.UnixMilli(millis).UTC().Format(time.RFC3339Nano)
		}
	}
	return math.Min(100, ratio*100), resetAt, true
}

func firstNN(vals ...any) any {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}
