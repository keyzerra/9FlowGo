// Canned provider answers for gen_quota.mjs. A case is
// [name, connection, [[url part, status, body, headers?], ...]].
const R = "2026-11-20T10:00:00.000Z", RS = 1795168800, D = 86400000;
const err = (s, b = { error: { message: "nope" } }) => [["", s, b]];
const key = (provider, extra = {}) => ({ provider, authType: "apikey", apiKey: "KEY-1", ...extra });
const oauth = (provider, psd = {}, extra = {}) => ({ provider, authType: "oauth", accessToken: "TOK-1", providerSpecificData: psd, ...extra });
const out = [];
// A token per case: the original caches by token.
const add = (name, conn, res) => out.push([name, conn.accessToken?.startsWith("TOK-") ? { ...conn, accessToken: "TOK-" + (out.length + 1) } : conn, res]);
const errors = (name, conn, statuses = [401, 403, 500]) => statuses.forEach((s) => add(`${name} ${s}`, conn, err(s)));

// Claude
const win = (u, r = R) => ({ utilization: u, resets_at: r });
add("claude full", oauth("claude"), [["oauth/usage", 200, { five_hour: win(12.5), seven_day: win(100), seven_day_sonnet: win(3), seven_day_opus: null, extra_usage: { is_enabled: true },
  limits: [{ kind: "weekly_scoped", percent: 140, resets_at: R, scope: { model: { display_name: "Fable" } } }, { kind: "session", percent: 4 }],
  cedar_ember: { eligible: true, next_grant_id: "g2", cooldown_until: null, weekly_resets_at: R, grants: [
    { id: "g1", label: "One", resets_left: 1, resets_total: 2, starts_at: R, ends_at: R, clears: ["five_hour"], usable_now: true },
    { id: "g2", resets_left: 2, ends_at: R, clears: ["seven_day"], use_requires_limit: false }, { id: "g3", resets_left: 5, paused: true }] } }]]);
add("claude not eligible", oauth("claude"), [["oauth/usage", 200, { five_hour: win(1), cedar_ember: { eligible: false } }]]);
add("claude legacy", oauth("claude"), [["oauth/usage", 429, {}], ["/settings", 200, { organization_id: "org1", organization_name: "Acme", plan: "max" }], ["org1/usage", 200, { a: { used: 1 } }]]);
add("claude legacy no org", oauth("claude"), [["oauth/usage", 500, {}], ["/settings", 200, { organization_name: "Acme" }]]);
errors("claude", oauth("claude"), [401, 500]);

// Codex
const cw = (p, r = RS) => ({ used_percent: p, reset_at: r });
add("codex full", oauth("codex"), [["wham/usage", 200, { plan_type: "plus", rate_limit: { limit_reached: true, primary_window: cw(100), secondary_window: cw(40) }, code_review_rate_limit: { primary_window: cw(5) },
  additional_rate_limits: [{ limit_name: "GPT-5.3-Codex-Spark", rate_limit: { limit_reached: false, primary_window: cw(7), secondary_window: cw(8) } }], rate_limit_reset_credits: { available_count: 2 } }]]);
add("codex by id", oauth("codex"), [["wham/usage", 200, { summary: { plan: "pro" }, rate_limits_by_limit_id: { codex: { primary: { percent_used: "33", resets_at: R } }, codex_review: { primary: cw(1) }, spark: { secondary: cw(2) } } }]]);
add("codex empty", oauth("codex"), [["wham/usage", 200, {}]]);
errors("codex", oauth("codex"));

// GitHub
const snap = (e, r, u = false) => ({ entitlement: e, remaining: r, unlimited: u });
add("github paid", oauth("github"), [["copilot_internal", 200, { copilot_plan: "individual", quota_reset_date: "2026-12-01", quota_snapshots: { chat: snap(0, 0, true), completions: snap(0, 0, true), premium_interactions: snap(300, 120.5) } }]]);
add("github paid partial", oauth("github"), [["copilot_internal", 200, { copilot_plan: "business", quota_snapshots: { premium_interactions: snap(300, 300) } }]]);
add("github free", oauth("github"), [["copilot_internal", 200, { access_type_sku: "free_limited_copilot", limited_user_reset_date: "2026-12-01", monthly_quotas: { chat: 500, completions: 4000 }, limited_user_quotas: { chat: 40 } }]]);
add("github unknown", oauth("github"), [["copilot_internal", 200, {}]]);
errors("github", oauth("github"), [401, 500]);

// Gemini CLI, Antigravity, Google AI plan
add("gemini-cli stored project", oauth("gemini-cli", { projectId: "p1" }), [["retrieveUserQuota", 200, { buckets: [{ modelId: "gemini-3-pro", remainingFraction: 0.4567, resetTime: R }, { modelId: "x" }, { modelId: "gemini-3-flash", remainingFraction: 0 }] }]]);
add("gemini-cli lookup", oauth("gemini-cli"), [["loadCodeAssist", 200, { cloudaicompanionProject: { id: "p2" }, currentTier: { name: "Standard" } }], ["retrieveUserQuota", 200, { buckets: [] }]]);
add("gemini-cli no project", oauth("gemini-cli"), [["loadCodeAssist", 200, { currentTier: { name: "Free tier" } }]]);
add("gemini-cli quota error", oauth("gemini-cli", { projectId: "p1" }), err(429));
const q = (f, r = R) => ({ quotaInfo: { remainingFraction: f, resetTime: r }, displayName: "Shown" });
const summary = (gs) => ({ groups: gs }), b = (window, f, x = {}) => ({ window, remainingFraction: f, resetTime: R, ...x });
const load = (paid) => ({ cloudaicompanionProject: "proj", currentTier: { name: "Pro" }, ...(paid ? { paidTier: { id: "g1-pro" } } : {}) });
add("antigravity paid", oauth("antigravity"), [["loadCodeAssist", 200, load(true)], ["fetchAvailableModels", 200, { models: { "gemini-4-hydrogen-high": q(0.5), "gemini-4-argon-high": q(0), "claude-opus-5-5": q(0), "claude-sonnet-5-5": { quotaInfo: { resetTime: "2026-11-21T10:00:00Z" } }, "gpt-oss-120b-medium": q(1), "gemini-4-neon-xhigh": { ...q(1), isInternal: true }, other: q(1), "gemini-3.1-pro-high": {} } }],
  ["retrieveUserQuotaSummary", 200, summary([{ displayName: "Gemini 4 Argon", buckets: [b("weekly", 0.9), b("5h", 0.8)] }, { displayName: "Gemini models", buckets: [b("weekly", 0.25), b("5h", 1)] }, { displayName: "Claude and GPT", buckets: [b("weekly", 0.5), b("5h", 0.7)] }])]]);
add("antigravity free", oauth("antigravity", {}, { accessToken: "TOK-2" }), [["loadCodeAssist", 200, load(false)], ["fetchAvailableModels", 200, { models: { "gemini-4-hydrogen-high": q(0.5) } }],
  ["retrieveUserQuotaSummary", 200, { quotaSummary: summary([{ displayName: "Gemini", buckets: [b("weekly", 0.1, { disabled: true }), b("", 0.3, { bucketId: "x-weekly" }), b("daily", 0.3, { disabled: true })] }, { displayName: "Other", buckets: [b("weekly", 1)] }]) }]]);
add("antigravity gemini spent", oauth("antigravity", {}, { accessToken: "TOK-3" }), [["loadCodeAssist", 200, load(true)], ["fetchAvailableModels", 200, { models: { "gemini-4-hydrogen-high": q(0), "gemini-4-carbon-low": q(0, "2026-11-22T00:00:00Z"), "gemini-3.1-flash-image": q(1) } }],
  ["retrieveUserQuotaSummary", 200, summary([{ displayName: "Gemini", buckets: [b("5h", 0.6)] }])]]);
for (const s of [401, 403, 500]) add(`antigravity ${s}`, oauth("antigravity", {}, { accessToken: "TOK-" + s }), [["loadCodeAssist", 500, {}], ["fetchAvailableModels", s, {}]]);
add("google-ai-plan rows", oauth("google-ai-plan"), [["getUsagePerUserQuota", 200, { quotaItems: [{ type: "TOKENS", resetTime: R, remainingPercentage: 40 }, { type: "IMAGES", resetTime: R }] }]]);
add("google-ai-plan none", oauth("google-ai-plan"), [["getUsagePerUserQuota", 200, {}]]);
errors("google-ai-plan", oauth("google-ai-plan"), [400, 401, 403]);

// Kiro
const kiro = { subscriptionInfo: { subscriptionTitle: "KIRO PRO" }, nextDateReset: RS, usageBreakdownList: [{ resourceType: "AGENTIC_REQUEST", currentUsageWithPrecision: 10.5, usageLimitWithPrecision: 1000, freeTrialInfo: { currentUsageWithPrecision: 1, usageLimitWithPrecision: 500, freeTrialExpiry: RS + 100 } }] };
add("kiro get", oauth("kiro", { authMethod: "builder-id" }), [["getUsageLimits", 200, kiro]]);
add("kiro api key", { provider: "kiro", authType: "api_key", accessToken: "TOK-1", providerSpecificData: { authMethod: "api_key" } }, [["getUsageLimits", 200, kiro]]);
add("kiro external idp", oauth("kiro", { authMethod: "external_idp", profileArn: "arn:x" }), [["codewhisperer", 403, {}], ["q.us-east-1", 200, { usageBreakdownList: [] }]]);
add("kiro post", oauth("kiro", { authMethod: "google", profileArn: "arn:aws:codewhisperer:us-east-1:1:profile/P" }), [["getUsageLimits", 500, {}], ["codewhisperer", 200, kiro]]);
for (const m of ["idc", "google", "builder-id"]) add(`kiro 403 ${m}`, oauth("kiro", { authMethod: m }), err(403));
add("kiro 500", oauth("kiro", { authMethod: "builder-id" }), err(500, "oops"));

// MiniMax
const mm = (rows) => ({ base_resp: { status_code: 0 }, model_remains: rows });
const row = { model_name: "speech-to_text-tts-hd", current_interval_total_count: 100, current_interval_usage_count: 30, remains_time: 60000, current_weekly_total_count: 1000, current_weekly_usage_count: 5, weekly_end_time: RS * 1000 };
const pct = { model_name: "general", current_interval_total_count: 0, current_interval_remaining_percent: 64, end_time: RS * 1000, current_weekly_remaining_percent: 90, weekly_end_time: RS * 1000 };
for (const p of ["minimax", "minimax-cn"]) {
  add(`${p} counts`, key(p), [["/remains", 200, mm([row, { model_name: "none" }])]]);
  add(`${p} percent`, key(p), [["/remains", 200, mm([pct, { ...pct, model_name: "MiniMax-M*", current_interval_remaining_percent: 10 }])]]);
}
add("minimax fallback", key("minimax"), [["www.minimax.io", 500, {}], ["api.minimax.io", 200, mm([row, pct])]]);
add("minimax bad key", key("minimax"), [["", 200, { base_resp: { status_code: 1004, status_msg: "login fail" } }]]);
add("minimax api error", key("minimax"), [["", 200, { base_resp: { status_code: 7, status_msg: "busy" } }]]);
add("minimax empty", key("minimax"), [["", 200, mm([])]]);
errors("minimax", key("minimax"), [401, 429, 500]);

// GLM
const glm = { data: { level: "PRO", limits: [{ type: "TOKENS_LIMIT", unit: 3, number: 5, percentage: 12, nextResetTime: RS * 1000 }, { type: "CREDIT_LIMIT", unit: 6, number: 1, percentage: 30 }, { type: "TOKENS_LIMIT", percentage: 1 }, { type: "CREDIT_LIMIT", number: 9, percentage: 120 }, { type: "TIME_LIMIT", percentage: 5 }] } };
add("glm", key("glm"), [["", 200, glm]]);
add("glm-cn", key("glm-cn"), [["", 200, { data: { limits: [] } }]]);
add("glm oauth", oauth("glm"), [["", 200, glm]]);
errors("glm", key("glm"), [401, 500]);

// Kimi
const kimi = { user: { membership: { level: "LEVEL_ADVANCED" } }, usage: { limit: "2048", used: "214", remaining: "1834", resetTime: R }, limits: [{ detail: { limit: 200, remaining: 139, resetTime: R } }] };
add("kimi key", key("kimi"), [["", 200, kimi]]);
add("kimi oauth", oauth("kimi", { deviceId: "dev-1" }), [["", 200, { ...kimi, user: { membership: { level: "LEVEL_NEW" } }, usage: { limit: 10, used: 4 }, limits: [{ detail: { limit: 5 } }] }]]);
add("kimi none", key("kimi"), [["", 200, {}]]);
add("kimi no permission", oauth("kimi", { deviceId: "dev-1" }), err(403, { code: "permission_denied", details: [{ debug: { reason: "REASON_FEATURE_NO_PERMISSION", localizedMessage: { message: "Subscribe first" } } }] }));
errors("kimi", key("kimi"), [401, 500]);

// Balance and window providers with an API key
add("deepseek", key("deepseek"), [["", 200, { is_available: true, balance_infos: [{ currency: "usd", total_balance: "12.34", granted_balance: "1", topped_up_balance: "11.34" }, { currency: "CNY", total_balance: "0" }] }]]);
add("deepseek empty wallet", key("deepseek"), [["", 200, { is_available: false, balance_infos: [{ currency: "USD", total_balance: "0.00" }] }]]);
add("deepseek none", key("deepseek"), [["", 200, {}]]);
errors("deepseek", key("deepseek"));
add("groq", key("groq"), [["", 200, {}, { "x-ratelimit-limit-requests": "14400", "x-ratelimit-remaining-requests": "14370", "x-ratelimit-reset-requests": "2m59.56s", "x-ratelimit-limit-tokens": "18000", "x-ratelimit-remaining-tokens": "17997", "x-ratelimit-reset-tokens": "7.66s" }]]);
add("groq no headers", key("groq"), [["", 200, {}]]);
errors("groq", key("groq"));
add("openrouter paid", key("openrouter"), [["/key", 200, { data: { is_free_tier: false, free_model_daily_requests: { used: 3, limit: 1000 }, effective_budget: { limit_usd: 50, spend_usd: 7.5, resets_at: R } } }], ["/credits", 200, { data: { total_credits: 20, total_usage: 4.25 } }]]);
add("openrouter free", oauth("openrouter"), [["/key", 200, { data: { is_free_tier: true, free_model_daily_requests: { used: 50, limit: 50 } } }]]);
add("openrouter credits down", key("openrouter"), [["/key", 200, { data: {} }], ["/credits", 500, {}]]);
errors("openrouter", key("openrouter"));
add("synthetic", key("synthetic"), [["", 200, { subscription: { limit: 500, requests: 20, renewsAt: R }, search: { hourly: { limit: 250, requests: 0, renewsAt: R } }, planWeeklyLimit: { nextRegenAt: R, percentRemaining: 84.23 } }]]);
add("synthetic none", key("synthetic"), [["", 200, {}]]);
errors("synthetic", key("synthetic"));
add("deeprelay", key("deeprelay"), [["/balance", 200, { balance_cents: 445, balance_dollars: 4.45, burn_cents_per_hour: 12 }], ["/usage", 200, { data: [{ cost_cents: 150, bucket_start: R }, { cost_cents: 25.4, bucket_start: "2026-11-01T00:00:00Z" }] }]]);
add("deeprelay empty", key("deeprelay"), [["/balance", 200, { balance_cents: 0 }], ["/usage", 500, {}]]);
add("deeprelay scope", key("deeprelay"), err(403, { error: { code: "insufficient_scope" } }));
errors("deeprelay", key("deeprelay"));
add("vercel", key("vercel-ai-gateway"), [["", 200, { balance: "3.50", total_used: "4.50" }]]);
add("vercel none", key("vercel-ai-gateway"), [["", 200, { balance: "0", total_used: "0" }]]);
errors("vercel", key("vercel-ai-gateway"));
add("ollama paid", key("ollama"), [["/usage", 200, { limits: { session: { usage: 0.126 }, weekly: { usage: 1.4 } } }], ["/me", 200, { Plan: "pro" }]]);
add("ollama free", key("ollama"), [["/usage", 200, { limits: { monthly: { usage: 0.5 } } }], ["/me", 200, { Plan: "free", CreatedAt: "2026-01-31T08:00:00Z" }]]);
add("ollama balance", key("ollama"), [["/usage", 200, {}], ["/me", 500, {}], ["/balance", 200, { included: { session: { remaining_percent: 88.5, resets_at: R }, weekly: { remaining_percent: 10, resets_at: R }, allowance_usd: 20, balance_usd: 12.5, period: { until: R } }, purchased: { balance_usd: "3.5" } }]]);
add("ollama nothing", key("ollama"), [["/usage", 200, {}], ["/me", 200, {}], ["/balance", 404, {}]]);
errors("ollama", key("ollama"));
for (const p of ["opencode-go", "opencode-zen"]) {
  add(p, key(p), [["", 200, { usage: { rolling: { percent: 12.5, resetsAt: R }, weekly: { percent: "130", resetsAt: R }, monthly: {} } }]]);
  add(`${p} oauth`, oauth(p), [["", 200, { usage: { rolling: { percent: 0 } } }]]);
  add(`${p} none`, key(p), [["", 200, { usage: {} }]]);
  add(`${p} no body`, key(p), [["", 200, {}]]);
  add(`${p} entitlement`, key(p), err(403, { error: { type: "EntitlementError" } }));
  errors(p, key(p));
}

// CodeBuddy
const pack = (n, cycleDays, gapDays, x = {}) => ({ PackageName: n, CycleStartTime: RS * 1000, CycleEndTime: RS * 1000 + cycleDays * D, DeductionEndTime: RS * 1000 + (cycleDays + gapDays) * D, CycleCapacityUsed: 6.54, CycleCapacitySize: 500, CapacityUsed: 1, CapacitySize: 50, ...x });
for (const p of ["codebuddy-cn", "codebuddy-intl"]) {
  add(p, oauth(p), [["", 200, { code: 0, data: { Response: { Data: { Accounts: [pack("Bonus", 20, 0, { CapacityUsedPrecise: "1.25" }), pack("Base", 30, 300), pack("Base2", 29, 300, { CycleCapacitySizePrecise: "500.5" }), pack("Week", 7, 60), pack("Bonus2", 3, 0)] } } } }]]);
  add(`${p} key none`, key(p), [["", 200, { code: 0, data: {} }]]);
  add(`${p} code`, key(p), [["", 200, { code: 5, msg: "bad" }]]);
  errors(p, key(p));
}

// ClinePass, Command Code
const cline = { data: { limits: [{ type: "weekly", percentUsed: 20, resetsAt: R }, { type: "five_hour", percentUsed: "7.5", resetsAt: R }, { type: "monthly", percentUsed: 300 }, { type: "x" }] } };
add("clinepass key", key("clinepass"), [["", 200, cline]]);
add("clinepass oauth", oauth("clinepass"), [["", 200, cline]]);
add("clinepass none", key("clinepass"), [["", 200, {}]]);
errors("clinepass", key("clinepass"), [401, 500]);
add("commandcode", key("commandcode"), [["/whoami", 200, { org: { id: "o1" } }], ["/credits", 200, { credits: { monthlyCredits: 21, purchasedCredits: 1.5, freeCredits: 0 }, windowLimits: { fiveHour: { used: 2, cap: 8, resetAt: R }, weekly: { used: 0, cap: 20 } } }], ["/subscriptions", 200, { data: { planId: "pro", currentPeriodEnd: R } }]]);
add("commandcode no plan", key("commandcode"), [["/whoami", 200, {}], ["/credits", 200, { credits: { freeCredits: 3 } }], ["/subscriptions", 200, {}]]);
add("commandcode credits down", key("commandcode"), [["/whoami", 200, {}], ["/credits", 500, {}], ["/subscriptions", 200, {}]]);
errors("commandcode", key("commandcode"), [401, 500]);

// Cursor
const period = { billingCycleEnd: String(RS * 1000), planUsage: { limit: 2000, includedSpend: 512, remaining: 1488, totalPercentUsed: 25.6, autoPercentUsed: 10, apiPercentUsed: 120 }, spendLimitUsage: { individualLimit: 5000, individualUsed: 100 } };
add("cursor pro", oauth("cursor", { machineId: "m1" }), [["GetCurrentPeriodUsage", 200, period], ["GetPlanInfo", 200, { planInfo: { planName: "Pro" } }]]);
add("cursor percent only", oauth("cursor", { machineId: "m1" }), [["GetCurrentPeriodUsage", 200, { planUsage: { totalPercentUsed: 3 }, spendLimitUsage: { pooledLimit: 9000, pooledUsed: 3000, pooledRemaining: 6000 } }], ["GetPlanInfo", 500, {}]]);
add("cursor enterprise", oauth("cursor", { machineId: "m1" }, { accessToken: "user::TOK" }), [["GetCurrentPeriodUsage", 200, {}], ["auth/usage", 200, { "gpt-4": { numRequests: 40, maxRequestUsage: 500 }, "gpt-3.5": { numRequests: 1, maxRequestUsage: null }, startOfMonth: "2026-11-01T00:00:00.000Z" }], ["GetPlanInfo", 200, {}]]);
add("cursor nothing", oauth("cursor"), [["GetCurrentPeriodUsage", 200, { displayMessage: "Free plan" }], ["auth/usage", 200, {}]]);
errors("cursor", oauth("cursor"));

// Zed
const zed = (plan) => [["users/me", 200, { user: { id: 7 }, plan }]];
add("zed pro", oauth("zed", { userId: "7" }), zed({ plan_v3: "zed_pro", subscription_period: { ended_at: R }, usage: { edit_predictions: { used: 20, limit: "unlimited" }, model_requests: { used: 4, limit: { limited: 0 } } } }));
add("zed free", oauth("zed", { userId: "7" }), zed({ plan_v3: "zed_free", trial_started_at: R, usage: { edit_predictions: { used: 2500, limit: { limited: 2000 } }, model_requests: { used: 5, limit: 50 } } }));
add("zed overdue", oauth("zed", { userId: "7" }), zed({ plan_v2: "some_new_plan", has_overdue_invoices: true, usage: {} }));
add("zed no user", oauth("zed"), []);
errors("zed", oauth("zed", { userId: "7" }), [401, 500]);

// MiMo without an account session
add("xiaomi-mimo key", key("xiaomi-mimo", { accessToken: "TOK-1" }), [["user/usage", 200, { code: 0, data: { percent: 94, resetDate: "2026-11-23" } }]]);
errors("xiaomi-mimo", oauth("xiaomi-mimo"), [401, 500]);

// Qoder
const qo = { userQuota: { total: 100, used: 25, remaining: 75, unit: "credits" }, orgResourcePackage: {}, addOnQuota: { total: 2200, used: 1, remaining: 2199, detailUrl: "https://x" }, expiresAt: RS * 1000, totalUsagePercentage: 25, isQuotaExceeded: false };
for (const p of ["qoder", "qoder-cn"]) {
  add(p, oauth(p), [["quota/usage", 200, qo]]);
  add(`${p} never`, oauth(p), [["quota/usage", 200, { userQuota: { total: 5 }, expiresAt: 253402214400000 }]]);
}
errors("qoder", oauth("qoder"), [401, 500]);

// Grok
const v = (n) => ({ val: n });
const bill = (c) => [["/billing", 200, { config: c }]];
add("grok on-demand", oauth("grok-cli", { email: "a@b.c", userId: "u1" }), [...bill({ onDemandCap: v(100), onDemandUsed: v(25), prepaidBalance: v(5), billingPeriodEnd: R, monthlyLimit: v(50), includedUsed: v(10) }), ["/user", 200, { subscriptionTier: "super_grok" }]]);
add("grok spent", oauth("grok-cli"), [...bill({ onDemandCap: v(0), onDemandUsed: v(0), prepaidBalance: v(0), currentPeriod: { end: R } }), ["/user", 200, {}]]);
add("grok weekly", oauth("grok-cli"), [...bill({ creditUsagePercent: 34.5, billingPeriodEnd: R, isUnifiedBillingUser: true }), ["/user", 500, {}]]);
add("grok credits bag", oauth("grok-cli"), [["/billing", 200, { credits: { total: 10, remaining: 4, resetAt: R } }], ["/user", 200, { hasGrokCodeAccess: true }]]);
add("grok no numbers", oauth("grok-cli"), [...bill({}), ["/user", 200, { subscription_tier: "pro" }], ["GetGrokCreditsConfig", 500, {}]]);
add("grok jwt plan", oauth("grok-cli", {}, { accessToken: "h." + Buffer.from('{"tier":1}').toString("base64url") + ".s" }), [...bill({ creditUsagePercent: 1 }), ["/user", 500, {}]]);
errors("grok", oauth("grok-cli"));

// MiniMax Code
const plan = { base_resp: { status_code: 0 }, model_remains: [{ model_name: "general", current_interval_remaining_percent: 80, current_interval_status: 1, start_time: RS * 1000, end_time: RS * 1000 + 5 * 3600000, current_weekly_remaining_percent: 60, current_weekly_status: 1, weekly_end_time: RS * 1000 }, { model_name: "video", current_interval_status: 2, end_time: RS * 1000 }] };
const ws = { workspaces: [{ workspace_type: 1, workspace_id: 9 }, { workspace_type: 0, workspace_id: 5, has_token_plan: true, op_group_id: "grp", token_plan_tier: "Max", token_plan_expires_at: RS, opcredit_balance: "120" }] };
for (const p of ["minimax-code", "minimax-code-global"]) {
  add(p, oauth(p, { realUserID: "42" }), [["get_user_extra_info", 200, ws], ["get_membership_info", 200, { op_credit_summary: { total_remaining_amount: "99.5" } }], ["coding_plan/remains", 200, plan]]);
  add(`${p} free`, oauth(p), [["user/info", 200, { data: { userInfo: { realUserID: "1", userEmail: "a@b.c" } } }], ["get_user_extra_info", 200, { workspaces: [{ workspace_type: 0, workspace_id: 5, has_token_plan: false }] }], ["get_membership_info", 500, {}]]);
  add(`${p} refused`, oauth(p, { realUserID: "42" }), err(401));
}

// OpenDesign
const od = { "opendesignControlKey": "vela_ctrl_x" }, wsid = { workspaceId: "w1" };
const pre = { ...wsid, codingPlan: { eligible: true, windows: [{ durationSeconds: 18000, usedCredits: "32210", limitCredits: "50000", resetsAt: R }, { durationSeconds: 604800, usedCredits: "74282", limitCredits: "9007199254740993", resetsAt: R }] } };
add("opendesign", key("opendesign-go", { providerSpecificData: od }), [["preflight", 200, pre], ["wallet", 200, { ...wsid, balanceUsd: "1.1000" }], ["/workspaces", 200, { items: [wsid] }]]);
add("opendesign several", key("opendesign-go", { providerSpecificData: od }), [["/workspaces", 200, { items: [wsid, { workspaceId: "w2" }] }]]);
add("opendesign mismatch", key("opendesign-go", { providerSpecificData: { ...od, opendesignWorkspaceId: "w9" } }), [["preflight", 200, pre], ["wallet", 500, "down"]]);
add("opendesign no control key", key("opendesign-go"), []);

// Without a quota API
for (const p of ["iflow", "chatgpt"]) add(p, oauth(p), []);

export const NOW = Date.parse("2026-11-20T08:30:00Z");
export default out;
