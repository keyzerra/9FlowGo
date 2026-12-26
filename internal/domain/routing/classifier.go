// Package routing contains the core routing domain services: error
// classification, account selection and combo planning.
package routing

import (
	"strings"
	"time"
)

// FallbackDecision answers two different questions about a failed attempt:
//   - ShouldFallback: is the CREDENTIAL at fault? → cool it down and try the next account.
//   - RequestScoped: is the REQUEST itself rejected? → the account stays healthy, but a
//     combo may still try its next member.
type FallbackDecision struct {
	ShouldFallback  bool
	Cooldown        time.Duration
	NewBackoffLevel int
	ModelScoped     bool
	RequestScoped   bool
}

// ErrorClassifier turns an upstream failure into a FallbackDecision.
type ErrorClassifier struct {
	Rules []ErrorRule
}

// NewErrorClassifier returns a classifier with DefaultRules.
func NewErrorClassifier() ErrorClassifier { return ErrorClassifier{Rules: DefaultRules} }

// QuotaCooldown returns the exponential backoff for a level: 2s, 4s, 8s … max 5m.
func QuotaCooldown(level int) time.Duration {
	if level < 1 {
		level = 1
	}
	d := BackoffBase
	for i := 1; i < level; i++ {
		d *= 2
		if d >= BackoffMax {
			return BackoffMax
		}
	}
	return d
}

// Classify applies the rules. backoffLevel is the connection's current level.
func (c ErrorClassifier) Classify(status int, errorText string, backoffLevel int, provider string) FallbackDecision {
	lower := strings.ToLower(errorText)
	next := func() FallbackDecision {
		lvl := backoffLevel + 1
		if lvl > BackoffMaxLevel {
			lvl = BackoffMaxLevel
		}
		return FallbackDecision{ShouldFallback: true, Cooldown: QuotaCooldown(lvl), NewBackoffLevel: lvl}
	}

	for _, r := range c.Rules {
		if r.Provider != "" && r.Provider != provider {
			continue
		}
		if r.Text != "" && lower != "" && strings.Contains(lower, r.Text) {
			if r.Backoff {
				return next()
			}
			return FallbackDecision{ShouldFallback: true, Cooldown: r.Cooldown, NewBackoffLevel: backoffLevel, ModelScoped: r.ModelScoped}
		}
		if r.Status != 0 && r.Status == status {
			if r.Backoff {
				return next()
			}
			return FallbackDecision{ShouldFallback: true, Cooldown: r.Cooldown, NewBackoffLevel: backoffLevel}
		}
	}

	// A 4xx that matched no rule is caused by the request (validation, context
	// overflow). Cooling the account down would only hide the real error.
	if status >= 400 && status < 500 && status != 401 && status != 402 && status != 403 && status != 429 {
		return FallbackDecision{RequestScoped: true, NewBackoffLevel: backoffLevel}
	}
	// Anything else (5xx, network): transient cooldown.
	return FallbackDecision{ShouldFallback: true, Cooldown: TransientCooldown, NewBackoffLevel: backoffLevel}
}

// FormatRetryAfter renders "reset after 1h 2m 3s".
func FormatRetryAfter(until, now time.Time) string {
	d := until.Sub(now)
	if d <= 0 {
		return "reset after 0s"
	}
	total := int((d + time.Second - 1) / time.Second)
	h, m, s := total/3600, (total%3600)/60, total%60
	var parts []string
	if h > 0 {
		parts = append(parts, itoa(h)+"h")
	}
	if m > 0 {
		parts = append(parts, itoa(m)+"m")
	}
	if s > 0 || len(parts) == 0 {
		parts = append(parts, itoa(s)+"s")
	}
	return "reset after " + strings.Join(parts, " ")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
