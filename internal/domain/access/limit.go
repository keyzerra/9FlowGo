package access

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Limit is a key's spending cap, per calendar period in the server's local
// time (9router src/shared/utils/keyLimits.js).
type Limit struct {
	Type  string  `json:"type"` // "usd" or "tokens"
	Value float64 `json:"value"`
	Reset string  `json:"reset"` // never, daily, weekly (from Monday), monthly
}

var limitMax = map[string]float64{"usd": 1_000_000, "tokens": 1_000_000_000_000}

// Validate checks a limit sent by a client.
func (l Limit) Validate() error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{shared.ErrInvalid}, a...)...)
	}
	limit, ok := limitMax[l.Type]
	if !ok {
		return bad("limit.type must be one of: usd, tokens")
	}
	switch l.Reset {
	case "never", "daily", "weekly", "monthly":
	default:
		return bad("limit.reset must be one of: never, daily, weekly, monthly")
	}
	if math.IsNaN(l.Value) || l.Value <= 0 || l.Value > limit {
		return bad("Limit must be greater than 0 and at most %.0f", limit)
	}
	if l.Type == "tokens" && l.Value != math.Trunc(l.Value) {
		return bad("Token limit must be a whole number")
	}
	return nil
}

// Period is the [start, end) window containing now; both are zero for "never".
func (l Limit) Period(now time.Time) (start, end time.Time) {
	y, m, d := now.Date()
	day := func(d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, now.Location()) }
	switch l.Reset {
	case "daily":
		return day(d), day(d + 1)
	case "weekly":
		monday := d - (int(now.Weekday())+6)%7
		return day(monday), day(monday + 7)
	case "monthly":
		return day(1), time.Date(y, m+1, 1, 0, 0, 0, 0, now.Location())
	}
	return time.Time{}, time.Time{}
}

// Used is the part of (cost, tokens) the limit is measured in.
func (l Limit) Used(cost float64, tokens int64) float64 {
	if l.Type == "tokens" {
		return float64(tokens)
	}
	return cost
}

// Amount formats n for messages: "$3.20" or "1.2M tokens".
func (l Limit) Amount(n float64) string {
	if l.Type != "tokens" {
		whole, frac, _ := strings.Cut(fmt.Sprintf("%.2f", n), ".")
		for i := len(whole) - 3; i > 0; i -= 3 {
			whole = whole[:i] + "," + whole[i:]
		}
		return "$" + whole + "." + frac
	}
	for _, u := range []struct {
		v float64
		s string
	}{{1e12, "T"}, {1e9, "B"}, {1e6, "M"}, {1e3, "K"}} {
		if n >= u.v {
			return strings.TrimSuffix(fmt.Sprintf("%.1f", n/u.v), ".0") + u.s + " tokens"
		}
	}
	return fmt.Sprintf("%.0f tokens", n)
}
