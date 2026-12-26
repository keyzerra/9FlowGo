package gateway

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/upstream"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

// The dashboard's Console Log shows one request as the lines 9router prints
// (src/sse/utils/logger.js, chatCore.js, combo.js):
//
//	🟢 ▶ POST client/model → provider/model · FMT: a→b · STREAM · 2 MSG · ACC:name
//	🟢 📊 DONE 812ms · TTFT 300ms · IN 100 (CACHE ↻40) · OUT 20
//
// Prompts and answers are never part of them; an error line carries the start
// of the provider's error text.

const maxLoggedError = 600

// line logs one line of a request; tag is its conversation's coloured dot.
func (s *ChatService) line(tag, symbol, format string, a ...any) {
	s.d.Logger.Info(tag + " " + symbol + " " + fmt.Sprintf(format, a...))
}

func (s *ChatService) info(area, format string, a ...any) {
	s.d.Logger.Info("ℹ️  [" + area + "] " + fmt.Sprintf(format, a...))
}

func (s *ChatService) warn(area, format string, a ...any) {
	s.d.Logger.Warn("⚠️  [" + area + "] " + fmt.Sprintf(format, a...))
}

var requestTags = []string{"🟢", "🔵", "🟣", "🟡", "🟠", "🔴", "⚪", "🟤"}

// sessionTag gives a conversation the same dot on every line.
func sessionTag(seed string) string {
	var h int32
	for _, u := range utf16.Encode([]rune(seed)) {
		h = h*31 + int32(u)
	}
	n := int64(h)
	if n < 0 {
		n = -n
	}
	return requestTags[n%int64(len(requestTags))]
}

// attemptLog is what the lines of one upstream attempt share.
type attemptLog struct {
	tag, target, url string
	started          time.Time
}

func (s *ChatService) startAttempt(req *request, ref catalog.ModelRef, p catalog.Provider, conn *connection.Connection) attemptLog {
	id := ""
	if conn != nil {
		id = conn.ID
	}
	seed := req.cmd.SessionID
	if seed == "" {
		seed = upstream.ResolveSessionID(req.cmd.SessionHeaders, req.cmd.Body, id, "", p.ID)
	}
	url, _, _ := strings.Cut(p.BaseURL, "?") // a query may hold a key
	return attemptLog{tag: sessionTag(seed), target: ref.String(), url: url, started: s.d.Clock.Now()}
}

// logRequest prints the ▶ line: body is the translated request.
func (s *ChatService) logRequest(l attemptLog, req *request, src, dst shared.Format, passthrough, stream bool, conn *connection.Connection, body map[string]any) {
	client, _ := req.cmd.Body["model"].(string)
	formats := "FMT: " + string(src) + "→" + string(dst)
	if passthrough {
		formats = "FMT: " + string(src) + " (passthrough)"
	}
	mode := "JSON"
	if stream {
		mode = "STREAM"
	}
	parts := []string{"POST " + firstNonEmpty(client, l.target) + " → " + l.target, formats, mode,
		fmt.Sprintf("%d MSG", firstLen(body, req.cmd.Body, "messages", "input", "contents"))}
	if n := firstLen(body, req.cmd.Body, "tools"); n > 0 {
		parts = append(parts, fmt.Sprintf("%d TOOL", n))
	}
	if t := translator.ThinkingLabel(body); t != "" {
		parts = append(parts, "THINK:"+t)
	}
	account := "-"
	if conn != nil {
		account = conn.DisplayName()
	}
	s.line(l.tag, "▶", "%s", strings.Join(append(parts, "ACC:"+account), " · "))
}

// firstLen is the length of the first non-empty list among keys, in body or
// else in the client's own request.
func firstLen(body, client map[string]any, keys ...string) int {
	for _, m := range []map[string]any{body, asMap(body["request"]), client} {
		for _, k := range keys {
			if l, ok := m[k].([]any); ok && len(l) > 0 {
				return len(l)
			}
		}
	}
	return 0
}

// logFailure prints the ✗ line of an attempt.
func (s *ChatService) logFailure(l attemptLog, f *failure, secret string) {
	status := f.status
	if status == 0 {
		status = 502
	}
	at := ""
	if strings.HasPrefix(l.url, "http") {
		at = "\n    URL: " + l.url
	}
	s.d.Logger.Error(fmt.Sprintf("%s ✗ ERROR %d · %s · %dms%s\n    [%d]: %s", l.tag, status, l.target,
		s.d.Clock.Now().Sub(l.started).Milliseconds(), at, status, loggedError(f.message, secret)))
}

func loggedError(msg, secret string) string {
	if secret != "" {
		msg = strings.ReplaceAll(msg, secret, "[redacted]")
	}
	return clip(msg, maxLoggedError)
}

// doneLine sums up a served request. The input count includes cached tokens.
func doneLine(rec usage.Record, ttft time.Duration) string {
	t := rec.Tokens
	in := fmt.Sprintf("IN %d", t.Prompt+t.CacheRead+t.CacheWrite)
	var cache []string
	if t.CacheRead > 0 {
		cache = append(cache, fmt.Sprintf("↻%d", t.CacheRead))
	}
	if t.CacheWrite > 0 {
		cache = append(cache, fmt.Sprintf("+%d", t.CacheWrite))
	}
	if len(cache) > 0 {
		in += " (CACHE " + strings.Join(cache, " ") + ")"
	}
	first := ""
	if ttft > 0 {
		first = fmt.Sprintf(" · TTFT %dms", ttft.Milliseconds())
	}
	return fmt.Sprintf("DONE %dms%s · %s · OUT %d", rec.LatencyMs, first, in, t.Completion)
}

// logRefusal reports a request the gateway itself turned down. Errors already
// on the console (an account's, a provider's) are left out.
func (s *ChatService) logRefusal(area string, err error) {
	if ge, ok := err.(*Error); ok && ge != nil && !ge.Upstream && !ge.logged {
		ge.logged = true
		msg := strings.TrimPrefix(ge.Message, shared.ErrNotFound.Error()+": ")
		if strings.HasPrefix(msg, "No active credentials") {
			area = "AUTH"
		}
		s.warn(area, "%s", clip(msg, maxLoggedError))
	}
}

func statusJSON(status int) string {
	b, _ := json.Marshal(map[string]int{"status": status})
	return string(b)
}
