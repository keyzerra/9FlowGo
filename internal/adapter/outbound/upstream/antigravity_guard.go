package upstream

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Ports of 9router open-sse/services/antigravity429Guard.js (refused request
// bodies are answered locally instead of being sent again) and of the strike
// breaker in src/sse/services/antigravityQuota.js.

const (
	refusalBlockBase    = 2 * time.Minute
	refusalBlockMax     = 30 * time.Minute
	refusalStrikeWindow = time.Hour
	refusalMaxEntries   = 500

	strikeWindow    = time.Minute
	strikeThreshold = 3
	strikeBlock     = 15 * time.Minute

	antigravityPromptRejected = "Antigravity rejected this request (upstream 429 RESOURCE_EXHAUSTED with no quota details, so this is not your quota). " +
		"Antigravity refuses system prompts that carry certain third-party agent text. The router rewrites the known strings " +
		"and retries a refused prompt once with the system text moved into the first user turn, but this request was still refused."
)

type refusal struct {
	blockedUntil time.Time
	strikes      int
}

type strike struct {
	count int
	since time.Time
}

type antigravityGuard struct {
	sync.Mutex
	refusals map[string]refusal
	strikes  map[string]strike
}

var agGuard = &antigravityGuard{refusals: map[string]refusal{}, strikes: map[string]strike{}}

// antigravity429Budget is how many upstream 429s one request may spend.
func antigravity429Budget() int { return min(envInt("ANTIGRAVITY_MAX_429_ATTEMPTS", 2), 12) }

// refusalKey identifies "the same request to the same account"; ids that
// change per call are left out.
func refusalKey(account string, envelope map[string]any) string {
	r := tsMap(envelope["request"])
	b, _ := json.Marshal([]any{account, envelope["model"], r["systemInstruction"], r["contents"], r["tools"], r["toolConfig"], r["generationConfig"]})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (g *antigravityGuard) remember(key string, hint time.Duration, now time.Time) {
	g.Lock()
	defer g.Unlock()
	strikes := 1
	if p, ok := g.refusals[key]; ok && !p.blockedUntil.Add(refusalStrikeWindow).Before(now) {
		strikes = p.strikes + 1
	}
	block := time.Duration(math.Min(float64(refusalBlockBase)*math.Pow(2, float64(strikes-1)), float64(refusalBlockMax)))
	if hint > 0 {
		block = min(hint, refusalBlockMax)
	}
	g.refusals[key] = refusal{now.Add(block), strikes}
	oldest := ""
	for k, r := range g.refusals {
		if r.blockedUntil.Add(refusalStrikeWindow).Before(now) {
			delete(g.refusals, k)
		} else if k != key && (oldest == "" || r.blockedUntil.Before(g.refusals[oldest].blockedUntil)) {
			oldest = k
		}
	}
	if len(g.refusals) > refusalMaxEntries {
		delete(g.refusals, oldest)
	}
}

// replay is the local answer for a blocked re-send ("" when it may go out).
// It is a 400: a verdict on this request, not on the account.
func (g *antigravityGuard) replay(key string, now time.Time) string {
	g.Lock()
	defer g.Unlock()
	r, ok := g.refusals[key]
	if !ok || !r.blockedUntil.After(now) {
		return ""
	}
	secs := max(1, int(math.Ceil(r.blockedUntil.Sub(now).Seconds())))
	return fmt.Sprintf("Antigravity refused this exact request with 429 RESOURCE_EXHAUSTED and the router is not resending it to Antigravity "+
		"for another %ds (repeat %d), to avoid hammering the upstream. If the account still has quota, the upstream is refusing the request "+
		"content itself (for example a third-party agent identity in the system prompt); change the request or use another provider.", secs, r.strikes)
}

// strike counts a 409/429 for one connection and model. The third within a
// minute returns the end of a 15 minute block.
func (g *antigravityGuard) strike(key string, now time.Time) time.Time {
	g.Lock()
	defer g.Unlock()
	s := g.strikes[key]
	if s.count == 0 || now.Sub(s.since) > strikeWindow {
		s = strike{since: now}
	}
	s.count++
	if s.count >= strikeThreshold {
		delete(g.strikes, key)
		return now.Add(strikeBlock)
	}
	g.strikes[key] = s
	return time.Time{}
}

func (g *antigravityGuard) clearStrikes(key string) {
	g.Lock()
	delete(g.strikes, key)
	g.Unlock()
}

var (
	bareExhausted    = regexp.MustCompile(`^Resource has been exhausted \(e\.g\. check quota\)\.?$`)
	resetAfterRe     = regexp.MustCompile(`(?i)reset after (\d+h)?(\d+m)?(\d+s)?`)
	leadingInt       = regexp.MustCompile(`^\s*(\d+)`)
	leadingFloat     = regexp.MustCompile(`^\s*(\d*\.?\d+)`)
	agTransientError = regexp.MustCompile(`(?i)high\s+traffic|agent\s+(execution\s+)?terminated\s+due\s+to\s+error|capacity|temporarily\s+unavailable|timeout|stream\s+(ended|closed|terminated|interrupted)|empty\s+response`)
)

// isPromptRejection tells a content refusal (bare RESOURCE_EXHAUSTED, no
// details) from a real quota error.
func isPromptRejection(status int, body []byte) bool {
	if status != http.StatusTooManyRequests {
		return false
	}
	var v map[string]any
	_ = json.Unmarshal(body, &v)
	err := tsMap(v["error"])
	msg, _ := err["message"].(string)
	return err["status"] == "RESOURCE_EXHAUSTED" && bareExhausted.MatchString(strings.TrimSpace(msg)) && len(tsSlice(err["details"])) == 0
}

func seconds(s string) time.Duration {
	if m := leadingInt.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		return time.Duration(n) * time.Second
	}
	return 0
}

// retryHeaderDelay is parseRetryHeaders.
func retryHeaderDelay(h http.Header, now time.Time) time.Duration {
	if v := h.Get("Retry-After"); v != "" {
		if d := seconds(v); d > 0 {
			return d
		}
		if t, err := http.ParseTime(v); err == nil {
			return max(0, t.Sub(now))
		}
	}
	if d := seconds(h.Get("X-Ratelimit-Reset-After")); d > 0 {
		return d
	}
	if d := seconds(h.Get("X-Ratelimit-Reset")); d > 0 {
		return max(0, time.Unix(int64(d/time.Second), 0).Sub(now))
	}
	return 0
}

// antigravityRetryDelay is computeRetryDelay; false vetoes the retry.
func antigravityRetryDelay(status int, h http.Header, body []byte, attempt int, now time.Time) (time.Duration, bool) {
	if isPromptRejection(status, body) {
		return 0, false
	}
	const longest = 10 * time.Second
	d := retryHeaderDelay(h, now)
	if m := resetAfterRe.FindStringSubmatch(string(body)); d == 0 && m != nil {
		d, _ = time.ParseDuration(m[1] + m[2] + m[3])
	}
	if d > 0 {
		return d, d <= longest
	}
	limit := 15 * time.Second
	switch status {
	case http.StatusTooManyRequests:
		limit = longest
	case 500, 502, 503, 504:
	default:
		if !agTransientError.Match(body) {
			return 0, false
		}
	}
	return min(time.Second<<attempt, limit), true
}

// antigravityResetsAt reads the exact quota reset of a 409/429 body.
func antigravityResetsAt(body []byte, now time.Time) time.Time {
	var v map[string]any
	_ = json.Unmarshal(body, &v)
	for _, raw := range tsSlice(tsMap(v["error"])["details"]) {
		d := tsMap(raw)
		if s, _ := tsMap(d["metadata"])["quotaResetTimeStamp"].(string); s != "" {
			if t, err := time.Parse(time.RFC3339, s); err == nil && t.After(now) {
				return t
			}
		}
		if s, _ := d["retryDelay"].(string); s != "" {
			if m := leadingFloat.FindStringSubmatch(s); m != nil {
				if f, _ := strconv.ParseFloat(m[1], 64); f > 0 {
					return now.Add(time.Duration(f * float64(time.Second)))
				}
			}
		}
	}
	return time.Time{}
}
