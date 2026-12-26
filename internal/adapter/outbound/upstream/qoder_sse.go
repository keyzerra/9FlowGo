package upstream

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// Port of 9router open-sse/shared/qoder/sse.js and wrapQoderSSE: unwrap the
// {statusCodeValue, body} envelopes into plain OpenAI SSE.

var qoderBilling112 = regexp.MustCompile(`"code"\s*:\s*"112"`)

// qoderEnvelope decodes one data line. ok is false when it is no JSON.
func qoderEnvelope(data string) (status int, inner string, ok bool) {
	var env struct {
		Status any             `json:"statusCodeValue"`
		Body   json.RawMessage `json:"body"`
	}
	if json.Unmarshal([]byte(data), &env) != nil {
		return 0, "", json.Valid([]byte(data))
	}
	status = http.StatusOK
	switch v := env.Status.(type) {
	case float64:
		status = int(v)
	case string:
		if n, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
			status = int(n)
		}
	}
	if json.Unmarshal(env.Body, &inner) != nil && string(env.Body) != "null" {
		inner = string(env.Body)
	}
	return status, inner, true
}

func qoderData(line string) (string, bool) {
	data, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
	return strings.TrimSpace(data), ok
}

// qoderBillingBlock reports a billing or quota refusal (codes 110 and 112).
// 10605 is the transient model queue, not a quota.
func qoderBillingBlock(inner string) bool {
	if strings.Contains(strings.ToLower(inner), "pricingurl") || qoderBilling112.MatchString(inner) {
		return true
	}
	var v map[string]any
	_ = json.Unmarshal([]byte(inner), &v)
	code := jsString(v["code"])
	return code == "110" || code == "112"
}

type qoderPeek struct {
	failed   bool
	status   int
	message  string
	consumed string // everything read so far
}

// peekQoder reads up to the first data line to find an upstream error.
func peekQoder(r *bufio.Reader) qoderPeek {
	var p qoderPeek
	for {
		line, err := r.ReadString('\n')
		p.consumed += line
		if data, ok := qoderData(line); ok {
			if data != "[DONE]" {
				if status, inner, valid := qoderEnvelope(data); valid && status != http.StatusOK {
					p.failed, p.status, p.message = true, status, firstNonEmpty(inner, fmt.Sprintf("upstream status %d", status))
				}
			}
			return p
		}
		if err != nil {
			return p
		}
	}
}

func qoderNum(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case string:
		if strings.TrimSpace(x) == "" {
			return 0, true
		}
		n, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return n, err == nil && !math.IsInf(n, 0) && !math.IsNaN(n)
	}
	return 0, false
}

// qoderUsage normalizes usage to prompt/completion tokens with the cache
// details where the other translators look for them.
func qoderUsage(raw any) map[string]any {
	u := asMapAny(raw)
	prompt, hasPrompt := qoderNum(notNil(u["prompt_tokens"], u["input_tokens"]))
	completion, hasCompletion := qoderNum(notNil(u["completion_tokens"], u["output_tokens"]))
	if !hasPrompt && !hasCompletion {
		return nil
	}
	out := map[string]any{"prompt_tokens": prompt, "completion_tokens": completion, "total_tokens": prompt + completion}
	if n, ok := qoderNum(u["total_tokens"]); ok {
		out["total_tokens"] = n
	}
	details := shallowCopy(asMapAny(u["prompt_tokens_details"]))
	if n, ok := qoderNum(notNil(details["cached_tokens"], u["cached_tokens"], u["prompt_cache_hit_tokens"], u["cache_read_input_tokens"])); ok {
		out["cached_tokens"], details["cached_tokens"] = n, n
	}
	if n, ok := qoderNum(notNil(details["cache_creation_tokens"], u["cache_creation_input_tokens"])); ok {
		details["cache_creation_tokens"] = n
	}
	if len(details) > 0 {
		out["prompt_tokens_details"] = details
	}
	cd := asMapAny(u["completion_tokens_details"])
	if cd != nil {
		out["completion_tokens_details"] = cd
	}
	if n, ok := qoderNum(notNil(u["reasoning_tokens"], cd["reasoning_tokens"])); ok {
		out["reasoning_tokens"] = n
	}
	return out
}

// qoderCoalescer merges Qoder's empty finish frame and its later usage-only
// frame into one final chunk, where clients look for usage.
type qoderCoalescer struct {
	w         io.Writer
	id, model string
	label     string // provider/model, named in error chunks
	created   int64
	finish    string
	usage     map[string]any
	forwarded bool // a finish_reason already went out with content
	done      bool
}

func (c *qoderCoalescer) data(s string) {
	fmt.Fprintf(c.w, "data: %s\n\n", strings.NewReplacer("\r\n", "", "\n", "").Replace(s))
}

func (c *qoderCoalescer) end() {
	if !c.done {
		c.done = true
		c.data("[DONE]")
	}
}

func (c *qoderCoalescer) terminal() {
	now := time.Now()
	if c.id == "" {
		c.id = fmt.Sprintf("qoder-%d", now.UnixMilli())
	}
	if c.created == 0 {
		c.created = now.Unix()
	}
	chunk := map[string]any{"id": c.id, "object": "chat.completion.chunk", "created": c.created, "model": c.model,
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": firstNonEmpty(c.finish, "stop")}}}
	if c.usage != nil {
		chunk["usage"] = c.usage
	}
	c.data(string(marshalRaw(chunk)))
	c.finish, c.usage = "", nil
}

func (c *qoderCoalescer) flush() {
	if !c.done && (c.usage != nil || c.finish != "" && !c.forwarded) {
		c.terminal()
	}
	c.end()
}

func (c *qoderCoalescer) inner(s string) {
	if s == "[DONE]" {
		c.flush()
		return
	}
	var v any
	if json.Unmarshal([]byte(s), &v) != nil {
		c.data(s)
		return
	}
	m := asMapAny(v)
	if m == nil {
		return
	}
	if id, _ := m["id"].(string); id != "" {
		c.id = id
	}
	if n, ok := m["created"].(float64); ok {
		c.created = int64(n)
	}
	if model, _ := m["model"].(string); model != "" {
		c.model = model
	}
	if u := qoderUsage(m["usage"]); u != nil {
		c.usage = u
	}
	var choice map[string]any
	if list, _ := m["choices"].([]any); len(list) > 0 {
		choice = asMapAny(list[0])
	}
	delta := asMapAny(choice["delta"])
	finish := jsString(firstAny(choice["finish_reason"], delta["finish_reason"], m["finish_reason"]))
	content, _ := delta["content"].(string)
	reasoning, _ := delta["reasoning_content"].(string)
	tools, _ := delta["tool_calls"].([]any)
	if content != "" || reasoning != "" || len(tools) > 0 || !isEmptyJS(delta["role"]) {
		c.data(s)
		if finish != "" {
			c.forwarded, c.finish = true, ""
			if c.usage != nil {
				c.finish = finish
			}
		}
		if c.finish != "" && c.usage != nil {
			c.terminal()
			c.end()
		}
		return
	}
	if finish != "" {
		c.finish = finish
	}
	if (c.finish != "" || c.forwarded) && c.usage != nil {
		c.terminal()
		c.end()
	}
}

func (c *qoderCoalescer) line(l string) {
	data, ok := qoderData(l)
	if !ok {
		return
	}
	if data == "[DONE]" {
		c.flush()
		return
	}
	status, inner, valid := qoderEnvelope(data)
	if !valid {
		return
	}
	switch {
	case status == 0 || status == http.StatusOK:
		if inner != "" {
			c.inner(inner)
		}
	case qoderBillingBlock(inner):
		c.data(string(marshalRaw(map[string]any{"error": map[string]any{"message": inner, "code": "qoder_billing_block", "status": 403, "type": "quota_error"}})))
		c.end()
	default:
		now := time.Now()
		msg := qoderCut(firstNonEmpty(inner, fmt.Sprintf("upstream status %d", status)), 200)
		c.data(string(marshalRaw(map[string]any{"id": fmt.Sprintf("qoder-error-%d", now.UnixMilli()), "object": "chat.completion.chunk",
			"created": now.Unix(), "model": c.label, "choices": []any{map[string]any{"index": 0,
				"delta": map[string]any{"content": fmt.Sprintf("\n[qoder error %d: %s]", status, msg)}, "finish_reason": "stop"}}})))
		c.end()
	}
}

// qoderCut is truncate(): at most n UTF-16 units, then "...".
func qoderCut(s string, n int) string {
	if u := utf16.Encode([]rune(s)); len(u) > n {
		return string(utf16.Decode(u[:n])) + "..."
	}
	return s
}

// qoderStream unwraps src. Qoder keeps the socket open after the last frame,
// so upstream is closed as soon as that frame arrived.
func qoderStream(src *bufio.Reader, upstream io.Closer, model string) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() {
		defer upstream.Close()
		w := &stickyWriter{w: pw}
		c := &qoderCoalescer{w: w, model: model, label: model}
		for !c.done && w.err == nil {
			line, err := src.ReadString('\n')
			c.line(line)
			if err != nil {
				break
			}
		}
		c.flush()
		pw.Close()
	}()
	return &qoderBody{PipeReader: pr, upstream: upstream}
}

// stickyWriter remembers that the reader went away.
type stickyWriter struct {
	w   io.Writer
	err error
}

func (s *stickyWriter) Write(b []byte) (int, error) {
	if s.err != nil {
		return 0, s.err
	}
	n, err := s.w.Write(b)
	s.err = err
	return n, err
}

type qoderBody struct {
	*io.PipeReader
	upstream io.Closer
}

func (b *qoderBody) Close() error {
	b.upstream.Close()
	return b.PipeReader.Close()
}
