// Package quota reads plan quotas and balances from provider APIs for the
// dashboard (from 9router open-sse/services/usage/*). Only API-key
// providers present in this catalog are covered.
//
// Results are {plan?, quotas:{name:{used,total,remainingPercentage,resetAt,
// unlimited,...}}, message?}. Provider failures are reported in "message"
// with HTTP 200, as the original does; secrets never appear in messages.
package quota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/upstream"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Fetcher implements port.QuotaFetcher.
type Fetcher struct {
	Client *http.Client
	Now    func() time.Time
	// URLs overrides endpoint URLs by key (tests).
	URLs map[string]string
	// MimoUsage reads the MiMo account-session weekly quota (provider-specific
	// session credential). nil = not wired (session-only usage unavailable).
	MimoUsage func(ctx context.Context, psd map[string]any) map[string]any
	// AntigravityWeekly reads the Antigravity weekly quota summary.
	AntigravityWeekly func(ctx context.Context, token string, psd map[string]any) map[string]any

	req port.QuotaRequest // the account being read
}

type result = map[string]any
type quotas = map[string]any

var defaultURLs = map[string]string{
	"glm":                 "https://api.z.ai/api/monitor/usage/quota/limit",
	"glm-cn":              "https://open.bigmodel.cn/api/monitor/usage/quota/limit",
	"minimax.1":           "https://www.minimax.io/v1/token_plan/remains",
	"minimax.2":           "https://api.minimax.io/v1/api/openplatform/coding_plan/remains",
	"minimax-cn.1":        "https://www.minimaxi.com/v1/api/openplatform/coding_plan/remains",
	"minimax-cn.2":        "https://api.minimaxi.com/v1/api/openplatform/coding_plan/remains",
	"deepseek":            "https://api.deepseek.com/user/balance",
	"groq":                "https://api.groq.com/openai/v1/models",
	"openrouter.key":      "https://openrouter.ai/api/v1/key",
	"openrouter.cr":       "https://openrouter.ai/api/v1/credits",
	"synthetic":           "https://api.synthetic.new/v2/quotas",
	"deeprelay.bal":       "https://api.deeprelay.ai/v1/billing/balance",
	"deeprelay.use":       "https://api.deeprelay.ai/v1/usage?bucket=day",
	"vercel":              "https://ai-gateway.vercel.sh/v1/credits",
	"ollama.usage":        "https://ollama.com/api/usage",
	"ollama.me":           "https://ollama.com/api/me",
	"ollama.balance":      "https://ollama.com/api/balance",
	"kimi":                "https://api.kimi.com/coding/v1/usages",
	"qoder":               "https://openapi.qoder.sh/api/v2/quota/usage",
	"qoder-cn":            "https://openapi.qoder.com.cn/api/v2/quota/usage",
	"opencode-go":         "https://opencode.ai/inference/go/v1/usage",
	"opencode-zen":        "https://opencode.ai/zen/v1/usage",
	"opendesign":          "https://amr-api.open-design.ai/api/v1",
	"claude.usage":        "https://api.anthropic.com/api/oauth/usage",
	"claude.profile":      "https://api.anthropic.com/api/oauth/profile",
	"claude.reset":        "https://api.anthropic.com/api/organizations/{org_id}/reset_rate_limits",
	"codex.credits":       "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits",
	"codex.consume":       "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits/consume",
	"claude.settings":     "https://api.anthropic.com/v1/settings",
	"claude.org":          "https://api.anthropic.com/v1/organizations/{org_id}/usage",
	"cursor.period":       "https://api2.cursor.sh/aiserver.v1.DashboardService/GetCurrentPeriodUsage",
	"cursor.plan":         "https://api2.cursor.sh/aiserver.v1.DashboardService/GetPlanInfo",
	"cursor.auth":         "https://api2.cursor.sh/auth/usage",
	"kiro.cw":             "https://codewhisperer.us-east-1.amazonaws.com",
	"kiro.q":              "https://q.us-east-1.amazonaws.com",
	"codex":               "https://chatgpt.com/backend-api/wham/usage",
	"github":              "https://api.github.com/copilot_internal/user",
	"clinepass":           "https://api.cline.bot/api/v1/users/me/plan/usage-limits",
	"commandcode":         "https://api.commandcode.ai",
	"codebuddy-cn":        "https://copilot.tencent.com/v2/billing/meter/get-user-resource",
	"codebuddy-intl":      "https://www.codebuddy.ai/v2/billing/meter/get-user-resource",
	"google-ai-plan":      "https://generativelanguage.googleapis.com/v1alpha/models",
	"xiaomi-mimo":         "https://aistudio.xiaomimimo.com/open-apis/v1/user/usage",
	"zed":                 "https://cloud.zed.dev/client/users/me",
	"minimax-code":        "https://agent.minimaxi.com",
	"minimax-code-global": "https://agent.minimax.io",
	"gemini-cli.quota":    "https://cloudcode-pa.googleapis.com/v1internal:retrieveUserQuota",
	"gemini-cli.load":     "https://cloudcode-pa.googleapis.com/v1internal:loadCodeAssist",
	"antigravity.quota":   "https://daily-cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels",
	"antigravity.summary": "https://daily-cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary",
	"antigravity.load":    "https://cloudcode-pa.googleapis.com/v1internal:loadCodeAssist",
	"grok-cli.billing":    "https://cli-chat-proxy.grok.com/v1/billing?format=credits",
	"grok-cli.user":       "https://cli-chat-proxy.grok.com/v1/user?include=subscription",
	"grok-cli.grpc":       "https://grok.com/grok_api_v2.GrokBuildBilling/GetGrokCreditsConfig",
}

var handlers = map[string]func(f *Fetcher, ctx context.Context, provider, key string) result{
	"glm": (*Fetcher).glm, "glm-cn": (*Fetcher).glm,
	"minimax": (*Fetcher).minimax, "minimax-cn": (*Fetcher).minimax,
	"deepseek": (*Fetcher).deepseek, "groq": (*Fetcher).groq, "openrouter": (*Fetcher).openrouter,
	"synthetic": (*Fetcher).synthetic, "deeprelay": (*Fetcher).deeprelay,
	"vercel-ai-gateway": (*Fetcher).vercel, "ollama": (*Fetcher).ollama,
	"kimi":        (*Fetcher).kimi,
	"opencode-go": (*Fetcher).opencodeGo, "opencode-zen": (*Fetcher).opencodeZen,
	"claude":         (*Fetcher).claude,
	"codex":          (*Fetcher).codex,
	"github":         (*Fetcher).github,
	"clinepass":      (*Fetcher).clinepass,
	"commandcode":    (*Fetcher).commandcode,
	"codebuddy-cn":   (*Fetcher).codebuddy,
	"codebuddy-intl": (*Fetcher).codebuddy,
	"google-ai-plan": (*Fetcher).googleAIPlan,
	"qoder":          (*Fetcher).qoder,
	"qoder-cn":       (*Fetcher).qoder,
	"iflow":          note("iFlow connected. Usage tracked per request."),
	"chatgpt": note("OpenAI exposes no quota API for Sign in with ChatGPT. " +
		"Check plan usage at https://chatgpt.com/settings/usage."),
}

// note answers for providers that publish no quota.
func note(message string) func(*Fetcher, context.Context, string, string) result {
	return func(*Fetcher, context.Context, string, string) result { return result{"message": message} }
}

// optHandlers receive the connection's provider-specific options in addition
// to the secret.
var optHandlers = map[string]func(f *Fetcher, ctx context.Context, provider, key string, opts map[string]string) result{
	"cursor":              (*Fetcher).cursor,
	"kiro":                (*Fetcher).kiro,
	"xiaomi-mimo":         (*Fetcher).xiaomiMimo,
	"zed":                 (*Fetcher).zed,
	"antigravity":         (*Fetcher).antigravity,
	"antigravity-weekly":  (*Fetcher).antigravity,
	"minimax-code":        (*Fetcher).minimaxCode,
	"minimax-code-global": (*Fetcher).minimaxCode,
	"gemini-cli":          (*Fetcher).geminiCli,
	"grok-cli":            (*Fetcher).grokCli,
}

// Supports reports whether provider has a quota API here.
func (f *Fetcher) Supports(provider string) bool {
	if _, ok := handlers[provider]; ok {
		return true
	}
	if _, ok := optHandlers[provider]; ok {
		return true
	}
	return provider == "opendesign-go"
}

// Providers lists the supported providers.
func (f *Fetcher) Providers() []string {
	out := make([]string, 0, len(handlers)+len(optHandlers)+1)
	for k := range handlers {
		out = append(out, k)
	}
	for k := range optHandlers {
		out = append(out, k)
	}
	return append(out, "opendesign-go")
}

// Fetch reads the quota of one account.
func (f *Fetcher) Fetch(ctx context.Context, q port.QuotaRequest) (map[string]any, error) {
	h, ok := handlers[q.Provider]
	oh, ook := optHandlers[q.Provider]
	if !ok && !ook && q.Provider != "opendesign-go" {
		return nil, fmt.Errorf("provider %s has no quota API", q.Provider)
	}
	q.APIKey, q.AccessToken = strings.TrimSpace(q.APIKey), strings.TrimSpace(q.AccessToken)
	call := f.with(q) // the handlers read this account's settings from it
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	key := firstStr(q.APIKey, q.AccessToken)
	if tokenFirst[q.Provider] {
		key = firstStr(q.AccessToken, q.APIKey)
	}
	var out result
	switch {
	case q.Provider == "opendesign-go":
		out = call.opendesign(ctx, q.Options)
	case key == "":
		return result{"message": "API key not available. Add a key to view usage."}, nil
	case ook:
		out = oh(call, ctx, q.Provider, key, q.Options)
	default:
		out = h(call, ctx, q.Provider, key)
	}
	failed, isErr := out["error"].(string)
	if m, ok := out["message"].(string); ok || isErr {
		m += failed
		for _, secret := range []string{q.APIKey, q.AccessToken, strings.TrimSpace(q.Options["opendesignControlKey"])} {
			if secret != "" {
				m = strings.ReplaceAll(m, secret, "[redacted]")
			}
		}
		if isErr {
			return nil, errors.New(m)
		}
		out["message"] = m
	}
	return out, nil
}

// tokenFirst are the providers whose quota belongs to the signed-in account:
// the access token is used even when an API key is stored next to it.
var tokenFirst = map[string]bool{"github": true, "gemini-cli": true, "google-ai-plan": true, "antigravity": true, "claude": true,
	"codex": true, "kiro": true, "grok-cli": true, "zed": true, "cursor": true, "xiaomi-mimo": true, "minimax-code": true,
	"minimax-code-global": true, "qoder": true, "qoder-cn": true, "codebuddy-cn": true, "codebuddy-intl": true}

func (f *Fetcher) url(k string) string {
	if u := f.URLs[k]; u != "" {
		return u
	}
	return defaultURLs[k]
}

func (f *Fetcher) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

type reply struct {
	status int
	header http.Header
	body   []byte
	json   map[string]any
}

func (f *Fetcher) call(ctx context.Context, method, u, key string, extra map[string]string) (*reply, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	for k, v := range extra {
		if v == "" {
			req.Header.Del(k)
		} else {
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
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	r := &reply{status: resp.StatusCode, header: resp.Header, body: b}
	_ = json.Unmarshal(b, &r.json)
	return r, nil
}

func netErr(name string, err error) result {
	msg := err.Error()
	if i := strings.LastIndex(msg, ": "); i > 0 && strings.Contains(msg, "http") {
		msg = msg[i+2:] // drop the URL net/http puts in front
	}
	return result{"message": name + " error: " + msg}
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if s == "" {
		return ""
	}
	if len(s) > 120 {
		s = s[:120]
	}
	return ": " + s
}

func obj(v any) map[string]any { m, _ := v.(map[string]any); return m }
func arr(v any) []any          { a, _ := v.([]any); return a }

func num(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, !math.IsNaN(t) && !math.IsInf(t, 0)
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	}
	return 0, false
}

func numOr(v any, d float64) float64 {
	if f, ok := num(v); ok {
		return f
	}
	return d
}

func first(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			return v
		}
	}
	return nil
}

func clamp(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }
func round2(v float64) float64        { return math.Round(v*100) / 100 }

// resetTime parses seconds/ms epochs (number or digits) and date strings.
func resetTime(v any) any {
	switch t := v.(type) {
	case float64:
		if t <= 0 {
			return nil
		}
		if t < 1e12 {
			t *= 1000
		}
		return time.UnixMilli(int64(t)).UTC().Format(time.RFC3339Nano)
	case string:
		if t == "" {
			return nil
		}
		if n, err := strconv.ParseFloat(t, 64); err == nil {
			return resetTime(n)
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02"} {
			if ts, err := time.Parse(layout, t); err == nil {
				return ts.UTC().Format(time.RFC3339Nano)
			}
		}
	}
	return nil
}

func pctQuota(remPct float64, resetAt any) map[string]any {
	remPct = clamp(remPct, 0, 100)
	return map[string]any{"used": round2(100 - remPct), "total": 100, "remainingPercentage": remPct, "resetAt": resetAt, "unlimited": false}
}

// ---------- providers ----------

func (f *Fetcher) glm(ctx context.Context, provider, key string) result {
	r, err := f.call(ctx, http.MethodGet, f.url(provider), key, nil)
	if err != nil {
		return netErr("GLM", err)
	}
	if r.status == 401 {
		return result{"message": "GLM API key invalid or expired."}
	}
	if r.status >= 400 {
		return result{"message": fmt.Sprintf("GLM quota API error (%d).", r.status)}
	}
	data := obj(r.json["data"])
	q := quotas{}
	for _, l := range arr(data["limits"]) {
		lm := obj(l)
		typ, _ := lm["type"].(string)
		if typ != "TOKENS_LIMIT" && typ != "CREDIT_LIMIT" {
			continue
		}
		used := numOr(lm["percentage"], 0)
		unit := numOr(lm["unit"], 0)
		var name string
		switch {
		case unit == 3:
			name = fmt.Sprintf("Session (%vh)", lm["number"])
		case unit == 6:
			name = "Weekly (7d)"
		case typ == "TOKENS_LIMIT":
			name = "Tokens"
		default:
			name = fmt.Sprintf("Limit (%v)", lm["number"])
		}
		var reset any
		if ms := numOr(lm["nextResetTime"], 0); ms > 0 {
			reset = time.UnixMilli(int64(ms)).UTC().Format(time.RFC3339Nano)
		}
		rem := math.Max(0, 100-used)
		q[name] = map[string]any{"used": used, "total": 100, "remaining": rem, "remainingPercentage": rem, "resetAt": reset, "unlimited": false}
	}
	plan := "Unknown"
	if lv, _ := data["level"].(string); lv != "" {
		plan = strings.ToUpper(lv[:1]) + strings.ToLower(lv[1:])
	}
	return result{"plan": plan, "quotas": q}
}

var (
	minimaxAuthRe = regexp.MustCompile(`(?i)token plan|coding plan|invalid api key|invalid key|unauthorized|inactive`)
	sepRe         = regexp.MustCompile(`[_-]+`)
)

func minimaxName(m map[string]any) string {
	raw := strings.TrimSpace(fmt.Sprint(first(m, "model_name", "modelName")))
	if raw == "" || raw == "<nil>" {
		return "MiniMax"
	}
	if raw == "MiniMax-M*" || raw == "general" {
		return "M-series"
	}
	words := strings.Fields(sepRe.ReplaceAllString(raw, " "))
	for i, w := range words {
		switch strings.ToLower(w) {
		case "to":
			words[i] = "to"
		case "tts":
			words[i] = "TTS"
		case "hd":
			words[i] = "HD"
		default:
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(words, " ")
}

func (f *Fetcher) minimax(ctx context.Context, provider, key string) result {
	urls := []string{f.url(provider + ".1"), f.url(provider + ".2")}
	last := ""
	for i, u := range urls {
		canFallback := i < len(urls)-1
		r, err := f.call(ctx, http.MethodGet, u, key, map[string]string{"Content-Type": "application/json"})
		if err != nil {
			last = err.Error()
			if canFallback {
				continue
			}
			break
		}
		base := obj(first(r.json, "base_resp", "baseResp"))
		code := numOr(first(base, "status_code", "statusCode"), 0)
		msg := strings.TrimSpace(fmt.Sprint(orElse(first(base, "status_msg", "statusMsg"), "")))
		if r.status == 401 || r.status == 403 || code == 1004 || minimaxAuthRe.MatchString(msg+" "+string(r.body)) {
			return result{"message": "MiniMax API key invalid or inactive. Use an active Token/Coding Plan key."}
		}
		if r.status >= 400 {
			last = fmt.Sprintf("MiniMax usage endpoint error (%d)", r.status)
			if (r.status == 404 || r.status == 405 || r.status >= 500) && canFallback {
				continue
			}
			return result{"message": "MiniMax connected. " + last}
		}
		if code != 0 {
			return result{"message": "MiniMax connected. " + firstStr(msg, "Upstream quota API error")}
		}
		remaining := strings.Contains(u, "/coding_plan/remains")
		now := f.now()
		q := quotas{}
		for _, it := range arr(first(r.json, "model_remains", "modelRemains")) {
			m := obj(it)
			name := minimaxName(m)
			add := func(label string, totalKeys, countKeys, pctKeys, remainsKeys, endKeys [2]string) {
				total := math.Max(0, numOr(first(m, totalKeys[0], totalKeys[1]), 0))
				pv, hasPct := num(first(m, pctKeys[0], pctKeys[1]))
				pct := clamp(pv, 0, 100)
				if total <= 0 && !hasPct {
					return
				}
				count := math.Max(0, numOr(first(m, countKeys[0], countKeys[1]), 0))
				if total <= 0 {
					total = 100
					if remaining {
						count = math.Round(total * pct / 100)
					} else {
						count = math.Round(total * (1 - pct/100))
					}
				}
				var used float64
				if remaining {
					used = math.Max(total-count, 0)
				} else {
					used = math.Min(count, total)
				}
				rem := math.Max(total-used, 0)
				rp := 0.0
				if hasPct {
					rp = pct
				} else if total > 0 {
					rp = clamp(rem/total*100, 0, 100)
				}
				var reset any
				if ms := numOr(first(m, remainsKeys[0], remainsKeys[1]), 0); ms > 0 {
					reset = now.Add(time.Duration(ms) * time.Millisecond).UTC().Format(time.RFC3339Nano)
				} else {
					reset = resetTime(first(m, endKeys[0], endKeys[1]))
				}
				q[name+" "+label] = map[string]any{"used": used, "total": total, "remaining": rem, "remainingPercentage": rp, "resetAt": reset, "unlimited": false}
			}
			add("(5h)", [2]string{"current_interval_total_count", "currentIntervalTotalCount"}, [2]string{"current_interval_usage_count", "currentIntervalUsageCount"},
				[2]string{"current_interval_remaining_percent", "currentIntervalRemainingPercent"}, [2]string{"remains_time", "remainsTime"}, [2]string{"end_time", "endTime"})
			add("(7d)", [2]string{"current_weekly_total_count", "currentWeeklyTotalCount"}, [2]string{"current_weekly_usage_count", "currentWeeklyUsageCount"},
				[2]string{"current_weekly_remaining_percent", "currentWeeklyRemainingPercent"}, [2]string{"weekly_remains_time", "weeklyRemainsTime"}, [2]string{"weekly_end_time", "weeklyEndTime"})
		}
		if len(q) == 0 {
			return result{"message": "MiniMax connected. No quota data was returned."}
		}
		return result{"quotas": q}
	}
	if last != "" {
		return result{"message": "MiniMax connected. Unable to fetch usage: " + last}
	}
	return result{"message": "MiniMax connected. Unable to fetch usage."}
}

func (f *Fetcher) deepseek(ctx context.Context, _, key string) result {
	r, err := f.call(ctx, http.MethodGet, f.url("deepseek"), key, map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return netErr("DeepSeek", err)
	}
	if r.status == 401 || r.status == 403 {
		return result{"plan": "DeepSeek", "message": "DeepSeek authentication failed. Check the API key."}
	}
	if r.status >= 400 {
		return result{"plan": "DeepSeek", "message": fmt.Sprintf("DeepSeek balance API error (%d)%s", r.status, snippet(r.body))}
	}
	if r.json == nil {
		return result{"message": "DeepSeek balance response was not JSON."}
	}
	q := quotas{}
	for _, it := range arr(r.json["balance_infos"]) {
		m := obj(it)
		cur, _ := m["currency"].(string)
		if cur == "" {
			continue
		}
		cur = strings.ToUpper(cur)
		total := math.Max(0, numOr(first(m, "total_balance", "totalBalance"), 0))
		rp := 0
		if total > 0 {
			rp = 100
		}
		q["Balance ("+cur+")"] = map[string]any{"used": 0, "total": total, "remainingPercentage": rp, "resetAt": nil, "unlimited": false,
			"isCreditBalance": true, "currency": cur}
	}
	if len(q) == 0 {
		return result{"plan": "DeepSeek", "message": "DeepSeek connected. No balance data returned."}
	}
	plan := "DeepSeek (Insufficient Balance)"
	if r.json["is_available"] == true || r.json["isAvailable"] == true {
		plan = "DeepSeek"
	}
	return result{"plan": plan, "quotas": q}
}

var groqDurRe = regexp.MustCompile(`(\d+(?:\.\d+)?)(ms|s|m|h)`)

func (f *Fetcher) groq(ctx context.Context, _, key string) result {
	r, err := f.call(ctx, http.MethodGet, f.url("groq"), key, nil)
	if err != nil {
		return netErr("Groq", err)
	}
	if r.status == 401 || r.status == 403 {
		return result{"plan": "Groq", "message": "Groq authentication failed. Check the API key."}
	}
	if r.status >= 400 {
		return result{"plan": "Groq", "message": fmt.Sprintf("Groq usage API error (%d)%s", r.status, snippet(r.body))}
	}
	build := func(kind string) map[string]any {
		limit, ok1 := num(r.header.Get("x-ratelimit-limit-" + kind))
		rem, ok2 := num(r.header.Get("x-ratelimit-remaining-" + kind))
		if r.header.Get("x-ratelimit-limit-"+kind) == "" || !ok1 || !ok2 {
			return nil
		}
		var reset any
		if ms := groqDurRe.FindAllStringSubmatch(r.header.Get("x-ratelimit-reset-"+kind), -1); len(ms) > 0 {
			total := 0.0
			for _, m := range ms {
				v, _ := strconv.ParseFloat(m[1], 64)
				total += v * map[string]float64{"h": 3600000, "m": 60000, "s": 1000, "ms": 1}[m[2]]
			}
			reset = f.now().Add(time.Duration(total) * time.Millisecond).UTC().Format(time.RFC3339Nano)
		}
		return map[string]any{"used": math.Max(0, limit-rem), "total": limit, "resetAt": reset, "unlimited": false}
	}
	q := quotas{}
	if v := build("requests"); v != nil {
		q["Requests"] = v
	}
	if v := build("tokens"); v != nil {
		q["Tokens"] = v
	}
	if len(q) == 0 {
		return result{"plan": "Groq", "message": "Groq connected. No rate-limit data reported for this key yet.", "quotas": quotas{}}
	}
	return result{"plan": "Groq", "quotas": q}
}

func (f *Fetcher) openrouter(ctx context.Context, _, key string) result {
	r, err := f.call(ctx, http.MethodGet, f.url("openrouter.key"), key, nil)
	if err != nil {
		return result{"plan": "OpenRouter", "message": "Unable to fetch OpenRouter usage right now.", "quotas": quotas{}}
	}
	if r.status == 401 || r.status == 403 {
		return result{"plan": "OpenRouter", "message": "OpenRouter authentication failed. Check the API key."}
	}
	if r.status >= 400 {
		return result{"plan": "OpenRouter", "message": fmt.Sprintf("OpenRouter usage API error (%d)%s", r.status, snippet(r.body))}
	}
	k := obj(r.json["data"])
	if k == nil {
		return result{"message": "OpenRouter usage response was not JSON."}
	}
	q := quotas{}
	if k["is_free_tier"] != true {
		if cr, err := f.call(ctx, http.MethodGet, f.url("openrouter.cr"), key, nil); err == nil && cr.status < 400 {
			cd := obj(cr.json["data"])
			if cd == nil {
				cd = cr.json
			}
			if cd != nil {
				q["credits"] = map[string]any{"name": "Credits", "unit": "USD", "used": numOr(first(cd, "total_usage", "used", "spent", "usage"), 0),
					"total": numOr(first(cd, "total_credits", "balance", "credit_balance", "limit"), 0), "resetAt": nil}
			}
		}
		if b := obj(k["effective_budget"]); b != nil {
			q["budget"] = map[string]any{"name": "Budget", "unit": "USD", "used": numOr(b["spend_usd"], 0), "total": numOr(b["limit_usd"], 0),
				"resetAt": resetTime(b["resets_at"])}
		}
	}
	if fr := obj(k["free_model_daily_requests"]); fr != nil {
		n := f.now().UTC()
		q["free_requests"] = map[string]any{"name": "Free requests", "unit": "requests", "used": numOr(fr["used"], 0), "total": numOr(fr["limit"], 0),
			"resetAt": time.Date(n.Year(), n.Month(), n.Day()+1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)}
	}
	return result{"plan": "OpenRouter", "quotas": q}
}

func (f *Fetcher) synthetic(ctx context.Context, _, key string) result {
	const plan = "Synthetic"
	r, err := f.call(ctx, http.MethodGet, f.url("synthetic"), key, nil)
	if err != nil {
		e := netErr("Synthetic", err)
		e["plan"] = plan
		return e
	}
	if r.status == 401 || r.status == 403 {
		return result{"plan": plan, "message": "Synthetic authentication failed. Check the API key."}
	}
	if r.status >= 400 {
		return result{"plan": plan, "message": fmt.Sprintf("Synthetic quotas API error (%d)%s", r.status, snippet(r.body))}
	}
	if r.json == nil {
		return result{"plan": plan, "message": "Synthetic quotas response was not JSON."}
	}
	q := quotas{}
	count := func(b map[string]any) map[string]any {
		total := numOr(b["limit"], 0)
		if total <= 0 {
			return nil
		}
		used := clamp(numOr(b["requests"], 0), 0, total)
		return map[string]any{"used": used, "total": total, "remainingPercentage": math.Round((total - used) / total * 100),
			"resetAt": resetTime(b["renewsAt"]), "unlimited": false}
	}
	if v := count(obj(r.json["subscription"])); v != nil {
		q["Subscription"] = v
	}
	if v := count(obj(obj(r.json["search"])["hourly"])); v != nil {
		q["Search (hourly)"] = v
	}
	if w := obj(r.json["planWeeklyLimit"]); w != nil {
		if p, ok := num(w["percentRemaining"]); ok {
			q["Weekly"] = pctQuota(p, resetTime(w["nextRegenAt"]))
		}
	}
	if len(q) == 0 {
		return result{"plan": plan, "message": "Synthetic connected. No quota data reported for this key.", "quotas": quotas{}}
	}
	return result{"plan": plan, "quotas": q}
}

func (f *Fetcher) deeprelay(ctx context.Context, _, key string) result {
	const plan = "DeepRelay"
	r, err := f.call(ctx, http.MethodGet, f.url("deeprelay.bal"), key, nil)
	if err != nil {
		return netErr("DeepRelay", err)
	}
	switch {
	case r.status == 401:
		return result{"plan": plan, "message": "DeepRelay authentication failed. Check the API key."}
	case r.status == 403:
		code := first(obj(r.json["error"]), "code", "type")
		if code == nil {
			code = r.json["code"]
		}
		if code == "insufficient_scope" {
			return result{"plan": plan, "message": "DeepRelay key is missing the billing:read scope needed to read the wallet."}
		}
		return result{"plan": plan, "message": "DeepRelay access forbidden for this API key."}
	case r.status >= 400:
		return result{"plan": plan, "message": fmt.Sprintf("DeepRelay balance API error (%d)%s", r.status, snippet(r.body))}
	case r.json == nil:
		return result{"plan": plan, "message": "DeepRelay balance response was not JSON."}
	}
	dollars := math.Round(numOr(r.json["balance_cents"], 0)) / 100
	if v, ok := r.json["balance_dollars"]; ok {
		dollars = numOr(v, 0)
	}
	rp := 0
	if dollars > 0 {
		rp = 100
	}
	q := quotas{"Balance ($)": map[string]any{"used": 0, "total": math.Max(0, round2(dollars)), "remainingPercentage": rp, "resetAt": nil, "unlimited": false, "unit": "USD"}}
	if burn := math.Round(numOr(r.json["burn_cents_per_hour"], 0)) / 100; burn > 0 {
		q["Burn rate ($/h)"] = map[string]any{"used": burn, "total": 0, "remainingPercentage": 100, "resetAt": nil, "unlimited": true, "unit": "USD"}
	}
	uctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if u, err := f.call(uctx, http.MethodGet, f.url("deeprelay.use"), key, nil); err == nil && u.status < 400 {
		rows := arr(u.json["data"])
		if len(rows) > 0 {
			cents := 0.0
			var earliest any
			for _, row := range rows {
				m := obj(row)
				cents += numOr(m["cost_cents"], 0)
				if s, ok := resetTime(m["bucket_start"]).(string); ok && (earliest == nil || s < earliest.(string)) {
					earliest = s
				}
			}
			q["Spend (30d)"] = map[string]any{"used": math.Round(cents) / 100, "total": 0, "remainingPercentage": 100, "resetAt": nil,
				"unlimited": true, "unit": "USD", "windowStart": earliest}
		}
	}
	return result{"plan": plan, "quotas": q}
}

func (f *Fetcher) vercel(ctx context.Context, _, key string) result {
	r, err := f.call(ctx, http.MethodGet, f.url("vercel"), key, nil)
	if err != nil {
		return netErr("Vercel AI Gateway", err)
	}
	if r.status == 401 || r.status == 403 {
		return result{"message": "Vercel AI Gateway API key invalid or expired."}
	}
	if r.status >= 400 {
		return result{"message": fmt.Sprintf("Vercel AI Gateway credits API error (%d)%s", r.status, snippet(r.body))}
	}
	balance, used := numOr(r.json["balance"], 0), numOr(r.json["total_used"], 0)
	const monthly = 5.0
	if balance <= 0 && used <= 0 {
		return result{"plan": "Pay-as-you-go", "message": "Vercel AI Gateway connected. No credit allocation found (BYOK or unfunded account).", "quotas": quotas{}}
	}
	return result{"plan": "Pay-as-you-go", "quotas": quotas{
		"Used (USD)":      map[string]any{"used": used, "total": 0, "remaining": 0, "remainingPercentage": 100, "unlimited": true},
		"Remaining (USD)": map[string]any{"used": balance, "total": monthly, "remaining": balance, "remainingPercentage": balance / monthly * 100, "unlimited": false},
	}}
}

func (f *Fetcher) ollama(ctx context.Context, _, key string) result {
	r, err := f.call(ctx, http.MethodGet, f.url("ollama.usage"), key, nil)
	if err != nil {
		return netErr("Ollama Cloud", err)
	}
	if r.status == 401 || r.status == 403 {
		return result{"message": "Ollama Cloud API key invalid or expired."}
	}
	if r.status >= 400 {
		return result{"message": fmt.Sprintf("Ollama Cloud usage API error (%d).", r.status)}
	}
	if r.json == nil {
		return result{"message": "Ollama Cloud usage response was not JSON."}
	}
	plan, planRaw := "Ollama Cloud", ""
	var created string
	if me, err := f.call(ctx, http.MethodPost, f.url("ollama.me"), key, map[string]string{"Content-Length": "0"}); err == nil && me.status < 400 {
		planRaw, _ = me.json["Plan"].(string)
		created, _ = me.json["CreatedAt"].(string)
		if planRaw != "" {
			plan = strings.ToUpper(planRaw[:1]) + strings.ToLower(planRaw[1:])
		}
	}
	var monthlyReset any
	if strings.EqualFold(planRaw, "free") && created != "" {
		if anchor, err := time.Parse(time.RFC3339Nano, created); err == nil {
			now := f.now().UTC()
			for i := 0; i < 1200; i++ {
				c := addMonths(anchor.UTC(), i)
				if c.After(now) {
					monthlyReset = c.UTC().Format(time.RFC3339Nano)
					break
				}
			}
		}
	}
	q := quotas{}
	limits := obj(r.json["limits"])
	for _, w := range []struct{ key, label string }{{"session", "Session (5h)"}, {"weekly", "Weekly (7d)"}, {"monthly", "Monthly"}} {
		ratio, ok := num(obj(limits[w.key])["usage"])
		if !ok {
			continue
		}
		usedPct := math.Round(clamp(ratio, 0, 1) * 100)
		var reset any
		if w.key == "monthly" {
			reset = monthlyReset
		}
		q[w.label] = map[string]any{"used": usedPct, "total": 100, "remainingPercentage": 100 - usedPct, "resetAt": reset, "unlimited": false}
	}
	if len(q) == 0 {
		if b, err := f.call(ctx, http.MethodGet, f.url("ollama.balance"), key, nil); err == nil && b.status < 400 {
			inc := obj(b.json["included"])
			for _, w := range []struct{ key, label string }{{"session", "Session (5h)"}, {"weekly", "Weekly (7d)"}} {
				if s := obj(inc[w.key]); s != nil {
					rem := 100.0
					if v, ok := num(s["remaining_percent"]); ok {
						rem = v
					}
					q[w.label] = pctQuota(rem, s["resets_at"])
				}
			}
			if inc["allowance_usd"] != nil && inc["balance_usd"] != nil {
				allowance, balance := numOr(inc["allowance_usd"], 0), numOr(inc["balance_usd"], 0)
				left := 0.0
				if allowance > 0 {
					left = round2(balance / allowance * 100)
				}
				q["Allowance ($)"] = map[string]any{"used": math.Max(0, round2(allowance-balance)), "total": allowance,
					"remainingPercentage": left, "resetAt": obj(inc["period"])["until"], "unlimited": false, "unit": "USD"}
			}
			if credits := numOr(obj(b.json["purchased"])["balance_usd"], 0); credits > 0 {
				q["Purchased Credits"] = map[string]any{"used": 0, "total": credits, "remainingPercentage": 100,
					"isCreditBalance": true, "currency": "$"}
			}
		}
	}
	if len(q) == 0 {
		return result{"plan": plan, "message": "Ollama Cloud did not report quota data for this connection.", "quotas": quotas{}}
	}
	return result{"plan": plan, "quotas": q}
}

func orElse(a, b any) any {
	if a != nil {
		return a
	}
	return b
}

// addMonths keeps the day of the month, or takes the month's last one.
func addMonths(t time.Time, n int) time.Time {
	first := time.Date(t.Year(), t.Month()+time.Month(n), 1, t.Hour(), t.Minute(), t.Second(), 0, time.UTC)
	return first.AddDate(0, 0, min(t.Day(), first.AddDate(0, 1, -1).Day())-1)
}

var kimiPlans = map[string]string{"LEVEL_BASIC": "Moderato", "LEVEL_INTERMEDIATE": "Allegretto", "LEVEL_ADVANCED": "Allegro", "LEVEL_STANDARD": "Vivace"}

// kimi reads Kimi Coding usage with a platform API key (x-api-key).
func (f *Fetcher) kimi(ctx context.Context, _, key string) result {
	hdr := map[string]string{"Authorization": "", "x-api-key": key, "Content-Type": "application/json"}
	if f.req.APIKey == "" { // a signed-in account
		hdr = upstream.BuildKimiHeaders(psdStr(f.providerPSD(f.req.Options), "deviceId"))
		hdr["Authorization"], hdr["Content-Type"] = "Bearer "+key, "application/json"
	}
	r, err := f.call(ctx, http.MethodGet, f.url("kimi"), "", hdr)
	if err != nil {
		return result{"plan": "Kimi Coding", "message": "Kimi Coding connected. Unable to fetch usage: " + err.Error()}
	}
	if r.status >= 400 {
		d0 := obj(firstOf(arr(r.json["details"])))
		dbg := obj(d0["debug"])
		if dbg == nil {
			dbg = obj(r.json["debug"])
		}
		localized, _ := obj(dbg["localizedMessage"])["message"].(string)
		if localized == "" {
			localized, _ = obj(d0["localizedMessage"])["message"].(string)
		}
		if localized == "" {
			localized, _ = r.json["message"].(string)
		}
		switch {
		case r.status == 401:
			return result{"plan": "Kimi Coding", "message": "Kimi authentication expired. Please re-authorize."}
		case r.status == 403:
			return result{"plan": "Kimi Coding", "message": firstStr(localized, "Kimi connected, but this account has no permission to view usage. Subscribe to Kimi Code to access quota.")}
		}
		sn := firstStr(localized, string(r.body))
		if len(sn) > 100 {
			sn = sn[:100]
		}
		return result{"plan": "Kimi Coding", "message": strings.TrimSuffix(fmt.Sprintf("Kimi Coding connected. API Error %d: %s", r.status, sn), ": ")}
	}
	if r.json == nil {
		return result{"plan": "Kimi Coding", "message": "Kimi Coding connected. Invalid JSON response from API."}
	}
	mk := func(used, total float64, remaining *float64, reset any) map[string]any {
		total, used = math.Max(0, total), math.Max(0, used)
		rp := 0.0
		switch {
		case total > 0 && remaining != nil:
			rp = math.Max(0, *remaining) / total * 100
		case total > 0:
			rp = math.Max(0, total-used) / total * 100
		}
		return map[string]any{"used": used, "total": total, "remainingPercentage": rp, "resetAt": reset, "unlimited": false}
	}
	q := quotas{}
	u := obj(r.json["usage"])
	if limit := numOr(first(u, "limit", "Limit"), 0); limit > 0 {
		var rem *float64
		if v, ok := num(first(u, "remaining", "Remaining")); ok {
			rem = &v
		}
		q["Weekly"] = mk(numOr(first(u, "used", "Used"), 0), limit, rem, resetTime(first(u, "resetTime", "ResetTime", "reset_at", "resetAt")))
	}
	for _, it := range arr(r.json["limits"]) {
		d := obj(obj(it)["detail"])
		limit := numOr(first(d, "limit", "Limit"), 0)
		if limit <= 0 {
			continue
		}
		rem := limit
		if v, ok := num(first(d, "remaining", "Remaining")); ok {
			rem = v
		}
		q["Ratelimit"] = mk(math.Max(0, limit-rem), limit, &rem, resetTime(first(d, "resetTime", "reset_at", "resetAt")))
	}
	plan := "Kimi Coding"
	if lv, _ := obj(obj(r.json["user"])["membership"])["level"].(string); lv != "" {
		if p, ok := kimiPlans[lv]; ok {
			plan = p
		} else {
			plan = strings.ToLower(strings.TrimPrefix(lv, "LEVEL_"))
		}
	}
	if len(q) == 0 {
		return result{"plan": plan, "message": "Kimi Coding connected. Usage tracked per request."}
	}
	return result{"plan": plan, "quotas": q}
}

func firstOf(a []any) any {
	if len(a) > 0 {
		return a[0]
	}
	return nil
}
