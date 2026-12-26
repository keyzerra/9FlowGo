package routing

import "time"

// ErrorRule is a declarative rule for classifying an upstream error.
// Rules are evaluated top to bottom; the first match wins. A rule matches on
// Text (case-insensitive substring of the error body) or on Status.
type ErrorRule struct {
	Provider    string // empty = any provider
	Text        string
	Status      int
	Cooldown    time.Duration
	Backoff     bool // use exponential backoff instead of Cooldown
	ModelScoped bool
}

// Backoff configuration for rate limits: base·2^(level-1), capped.
const (
	BackoffBase          = 2 * time.Second
	BackoffMax           = 5 * time.Minute
	BackoffMaxLevel      = 15
	TransientCooldown    = 30 * time.Second
	MaxRateLimitCooldown = 30 * time.Minute
	cooldownLong         = 2 * time.Minute
	cooldownShort        = 5 * time.Second
)

// DefaultRules mirrors ERROR_RULES from open-sse/config/errorConfig.js.
var DefaultRules = []ErrorRule{
	// Text rules (order = priority)
	{Provider: "codex", Text: "model is not supported when using codex with a chatgpt account", Cooldown: MaxRateLimitCooldown},
	{Provider: "codebuddy-intl", Text: "request illegal", Backoff: true},
	{Provider: "codebuddy-intl", Text: "conversation id missing", Backoff: true},
	{Provider: "nvidia", Text: "degraded", Cooldown: 15 * time.Minute, ModelScoped: true},
	{Text: "no credentials", Cooldown: cooldownLong},
	{Text: "request not allowed", Cooldown: cooldownShort},
	{Text: "improperly formed request", Cooldown: cooldownLong},
	{Text: "rate limit", Backoff: true},
	{Text: "too many requests", Backoff: true},
	{Text: "rate_limit_exceeded", Backoff: true},
	{Text: "tokens per minute", Backoff: true},
	{Text: "requests per minute", Backoff: true},
	{Text: "exceeded your current quota", Backoff: true},
	{Text: "quota exceeded", Backoff: true},
	{Text: "insufficient credit", Backoff: true},
	{Text: "credit balance is too low", Backoff: true},
	{Text: "capacity", Backoff: true},
	{Text: "overloaded", Backoff: true},
	// Status rules
	{Status: 401, Cooldown: cooldownLong},
	{Status: 402, Cooldown: cooldownLong},
	{Status: 403, Cooldown: cooldownLong},
	{Status: 404, Cooldown: cooldownLong},
	{Status: 429, Backoff: true},
}
