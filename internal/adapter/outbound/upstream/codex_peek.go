package upstream

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Bootstrap peek of executors/codex.js: Codex reports overload and rejected
// reasoning inside a 200 stream, so the handshake is held back until the first
// generated output shows whether the stream may be committed.

const (
	invalidReasoning       = "invalid_encrypted_content"
	codexPeekBytes         = 256 * 1024
	codexBootstrapMaxEvent = 16
	codexBootstrapMaxWait  = 4 * time.Minute
	codexCapacityMessage   = "Selected model is at capacity. Please try a different model."
)

var (
	codexRetryPatterns    = []string{"server_is_overloaded", "service_unavailable_error"}
	codexFallbackPatterns = []string{"selected model is at capacity", "model_at_capacity"}
	codexHandshakeEvents  = map[string]bool{"response.created": true, "response.in_progress": true, "response.metadata": true,
		"codex.rate_limits": true, "codex.response.metadata": true}
	codexOutputPatterns = []string{"event: response.output_text.delta", "event: response.function_call_arguments.delta",
		`"type":"response.output_text.delta"`, `"type":"response.function_call_arguments.delta"`}
	codexCapacityRe  = regexp.MustCompile(`(?i)Selected model is at capacity\. Please try a different model\.`)
	codexRejectedRe  = regexp.MustCompile(`(?i)encrypted[ _]content.{0,200}(?:could not be (?:verified|decrypted)|was not issued to this caller)`)
	responsesIdleEnv = "RESPONSES_JSON_IDLE_TIMEOUT_MS"
)

// responsesIdleTimeout is RESPONSES_JSON_IDLE_TIMEOUT_MS.
func responsesIdleTimeout() time.Duration {
	if n, err := strconv.Atoi(os.Getenv(responsesIdleEnv)); err == nil && n > 0 {
		return time.Duration(n) * time.Millisecond
	}
	return 120 * time.Second
}

// idleReader fails with port.ErrUpstreamStalled when one read takes longer
// than wait (utils/responsesJsonIdleTimeout.js).
type idleReader struct {
	io.ReadCloser
	wait time.Duration
}

func (r *idleReader) Read(p []byte) (int, error) {
	t := time.AfterFunc(r.wait, func() { r.ReadCloser.Close() })
	n, err := r.ReadCloser.Read(p)
	if !t.Stop() {
		return n, port.ErrUpstreamStalled
	}
	return n, err
}

func rejectedReasoningError(v any) bool {
	msg, _ := v.(string)
	if m := tsMap(v); m != nil {
		if m["code"] == invalidReasoning {
			return true
		}
		msg = tsString(m["message"])
	}
	return codexRejectedRe.MatchString(jsSlice(msg, 2000))
}

func codexNestedMessage(v any, depth int) string {
	if depth > 6 {
		return ""
	}
	switch x := v.(type) {
	case []any:
		for _, it := range x {
			if m := codexNestedMessage(it, depth+1); m != "" {
				return m
			}
		}
	case map[string]any:
		for _, m := range []any{x["message"], tsMap(x["error"])["message"], tsMap(tsMap(x["response"])["error"])["message"]} {
			if s, ok := m.(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if m := codexNestedMessage(x[k], depth+1); m != "" {
				return m
			}
		}
	}
	return ""
}

func codexSSEErrorMessage(text, fallback string) string {
	if m := codexCapacityRe.FindString(text); m != "" {
		return m
	}
	for _, line := range strings.Split(text, "\n") {
		data, ok := strings.CutPrefix(strings.TrimSuffix(line, "\r"), "data:")
		if data = strings.TrimSpace(data); !ok || data == "" || data == "[DONE]" {
			continue
		}
		var v any
		if json.Unmarshal([]byte(data), &v) == nil {
			if m := codexNestedMessage(v, 0); m != "" {
				return m
			}
		}
	}
	return firstNonEmptyStr(fallback, codexCapacityMessage)
}

func findPattern(text string, patterns []string) string {
	for _, p := range patterns {
		if strings.Contains(text, p) {
			return p
		}
	}
	return ""
}

// codexOverloadPattern returns the matched overload marker, "" when the error
// is about the request.
func codexOverloadPattern(body any) string {
	m := tsMap(body)
	typ, code := strings.ToLower(tsString(m["type"])), strings.ToLower(tsString(m["code"]))
	text := strings.ToLower(tsString(m["message"]))
	if s, ok := body.(string); ok {
		text = strings.ToLower(s)
	}
	if typ == "service_unavailable_error" || code == "server_is_overloaded" || typ == "rate_limit_error" || code == "rate_limit_exceeded" {
		return firstNonEmptyStr(code, typ)
	}
	text = strings.Join([]string{typ, code, text}, " ")
	return firstNonEmptyStr(findPattern(text, codexFallbackPatterns), findPattern(text, codexRetryPatterns))
}

type codexFrame struct{ kind, matched, message string }

// classifyCodexFrame mirrors classifyCodexBootstrapFrame.
func classifyCodexFrame(frame string) codexFrame {
	var data []string
	event := ""
	for _, line := range strings.Split(frame, "\n") {
		if d, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimLeft(d, " \t"))
		} else if e, ok := strings.CutPrefix(line, "event:"); ok && event == "" {
			event = strings.TrimSpace(e)
		}
	}
	joined := strings.Join(data, "\n")
	if strings.TrimSpace(joined) == "" {
		return codexFrame{kind: "comment"}
	}
	var v any
	if json.Unmarshal([]byte(joined), &v) != nil {
		return codexFrame{kind: "output"}
	}
	payload := tsMap(v)
	if event == "" {
		event = tsString(payload["type"])
	}
	errBody := payload["error"]
	if event == "response.failed" {
		errBody = firstAny(tsMap(payload["response"])["error"], payload["error"])
	} else if isEmptyJS(errBody) && tsString(payload["type"]) == "error" {
		errBody = payload
	}
	if !isEmptyJS(errBody) || event == "error" || event == "response.failed" {
		if rejectedReasoningError(errBody) {
			return codexFrame{kind: invalidReasoning}
		}
		if m := codexOverloadPattern(errBody); m != "" {
			return codexFrame{kind: "overload", matched: m, message: codexSSEErrorMessage(frame, m)}
		}
		return codexFrame{kind: "terminal"}
	}
	switch {
	case event == "keepalive":
		return codexFrame{kind: "heartbeat"}
	case codexHandshakeEvents[event]:
		return codexFrame{kind: "handshake"}
	}
	return codexFrame{kind: "output"}
}

// splitCodexFrames cuts complete SSE frames off pending. A trailing CR waits
// for its LF.
func splitCodexFrames(pending *string, chunk string) []string {
	s := *pending + chunk
	tail := ""
	if strings.HasSuffix(s, "\r") {
		tail, s = "\r", s[:len(s)-1]
	}
	parts := strings.Split(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"), "\n\n")
	*pending = parts[len(parts)-1] + tail
	return parts[:len(parts)-1]
}

type codexPeek struct {
	matched, message string
	accountFallback  bool
	startupOverload  bool
	stalled          bool
}

type prefixedBody struct {
	io.Reader
	io.Closer
}

// peekCodex reads resp until the stream may be committed. Without a match the
// bytes read are put back in front of resp.Body; with one the body is closed.
func peekCodex(resp *port.UpstreamResponse, now func() time.Time) codexPeek {
	if resp.Status < 200 || resp.Status > 299 {
		return codexPeek{}
	}
	sse := resp.ContentType == "" || strings.Contains(resp.ContentType, "text/event-stream")
	var (
		read       bytes.Buffer
		pending    string
		handshakes int
		p          codexPeek
		readErr    error
	)
	overload := func(f codexFrame) {
		p.matched, p.message, p.startupOverload = f.matched, f.message, true
		p.accountFallback = findPattern(f.matched, codexFallbackPatterns) == f.matched
	}
	started := now()
	buf := make([]byte, 32<<10)
loop:
	for read.Len() < codexPeekBytes {
		n, err := resp.Body.Read(buf)
		read.Write(buf[:n])
		if n > 0 && sse {
			for _, frame := range splitCodexFrames(&pending, string(buf[:n])) {
				if strings.TrimSpace(frame) == "" {
					continue
				}
				switch f := classifyCodexFrame(frame); f.kind {
				case invalidReasoning:
					p.matched = invalidReasoning
					break loop
				case "overload":
					overload(f)
					break loop
				case "comment", "heartbeat", "handshake":
					// Heartbeats of the queue only count against the time limit.
					if f.kind == "handshake" {
						if handshakes++; handshakes > codexBootstrapMaxEvent {
							break loop
						}
					}
					if now().Sub(started) > codexBootstrapMaxWait {
						break loop
					}
				default:
					break loop
				}
			}
		} else if n > 0 {
			lower := strings.ToLower(read.String())
			if m := findPattern(lower, codexFallbackPatterns); m != "" {
				p.matched, p.accountFallback = m, true
				break
			}
			if p.matched = findPattern(lower, codexRetryPatterns); p.matched != "" || findPattern(lower, codexOutputPatterns) != "" {
				break
			}
		}
		if err == nil {
			continue
		}
		if err == port.ErrUpstreamStalled {
			resp.Body.Close()
			return codexPeek{stalled: true}
		}
		if err == io.EOF && sse && strings.TrimSpace(pending) != "" {
			switch f := classifyCodexFrame(strings.TrimSuffix(pending, "\r")); f.kind {
			case invalidReasoning:
				p.matched = invalidReasoning
			case "overload":
				overload(f)
			}
		}
		readErr = err
		break
	}
	if p.matched != "" {
		resp.Body.Close()
		if p.message == "" {
			p.message = codexSSEErrorMessage(read.String(), p.matched)
		}
		return p
	}
	rest := io.Reader(resp.Body)
	if readErr != nil {
		rest = errReader{readErr}
	}
	resp.Body = prefixedBody{io.MultiReader(&read, rest), resp.Body}
	return p
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }
