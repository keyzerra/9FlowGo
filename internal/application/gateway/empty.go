package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// Empty-generation failover (9router services/emptyFailover.js).
//
// Some upstreams answer HTTP 200 and stream a terminal frame without any
// content, e.g. Gemini aborting with MALFORMED_FUNCTION_CALL, which the
// translator maps to finish_reason "stop". A combo would treat that as a
// success and hand the client an empty answer. The check is structural: the
// stream ended and no content frame was ever seen. Answer text and tool calls
// count as content; reasoning/thinking does not. A content-filter finish is
// legitimately empty and would recur on every member, so it is not retried.

// emptyPeekDeadline bounds how long a combo holds a stream while looking for
// its first content frame. When it elapses the stream is passed on as is
// (fail-open), so a slow but valid stream is never dropped.
var emptyPeekDeadline = func() time.Duration {
	if v := os.Getenv("EMPTY_PEEK_DEADLINE_MS"); v != "" {
		if d, err := time.ParseDuration(v + "ms"); err == nil && d > 0 {
			return d
		}
	}
	return 45 * time.Second
}()

type peekOutcome int

const (
	peekContent peekOutcome = iota
	peekEmpty
)

// peekState tracks complete SSE lines of a client-format stream.
type peekState struct {
	sawContent   bool
	finishReason string
	pending      string
}

// scan inspects the complete lines of text (prefixed with the pending
// fragment) and keeps the trailing partial line for the next call.
func (st *peekState) scan(text string) {
	lines := strings.Split(st.pending+text, "\n")
	st.pending = lines[len(lines)-1]
	for _, l := range lines[:len(lines)-1] {
		content, finish := inspectSSELine(l)
		if content {
			st.sawContent = true
		}
		if finish != "" {
			st.finishReason = finish
		}
	}
}

// inspectSSELine reports whether one client SSE line carries content and/or
// a finish reason (in OpenAI vocabulary). Non-data lines carry nothing.
func inspectSSELine(line string) (bool, string) {
	line = strings.TrimLeft(line, " \t")
	if !strings.HasPrefix(line, "data:") {
		return false, ""
	}
	data := strings.TrimSpace(line[len("data:"):])
	if data == "" || data == "[DONE]" {
		return false, ""
	}
	var obj map[string]any
	if json.Unmarshal([]byte(data), &obj) != nil {
		return false, ""
	}
	if t, ok := obj["type"].(string); ok {
		if _, hasChoices := obj["choices"]; !hasChoices {
			if strings.HasPrefix(t, "response.") {
				return inspectResponsesEvent(t, obj)
			}
			return inspectClaudeEvent(t, obj)
		}
	}
	if cands, ok := obj["candidates"].([]any); ok {
		return inspectGeminiChunk(cands)
	}
	content, finish := false, ""
	choices, _ := obj["choices"].([]any)
	for _, c := range choices {
		ch, _ := c.(map[string]any)
		d := asMap(ch["delta"])
		if d == nil {
			d = asMap(ch["message"])
		}
		if deltaHasClientContent(d) {
			content = true
		}
		if fr, _ := ch["finish_reason"].(string); fr != "" {
			finish = fr
		}
	}
	return content, finish
}

func nonEmpty(v any) bool {
	s, ok := v.(string)
	return ok && s != ""
}

// deltaHasClientContent: content text/parts, tool calls or output_text.
// role and reasoning_content alone are not content.
func deltaHasClientContent(d map[string]any) bool {
	if d == nil {
		return false
	}
	switch c := d["content"].(type) {
	case string:
		if c != "" {
			return true
		}
	case []any:
		if len(c) > 0 {
			return true
		}
	}
	if tc, ok := d["tool_calls"].([]any); ok && len(tc) > 0 {
		return true
	}
	return nonEmpty(d["output_text"])
}

func inspectClaudeEvent(t string, obj map[string]any) (bool, string) {
	switch t {
	case "content_block_delta":
		d := asMap(obj["delta"])
		switch d["type"] {
		case "text_delta":
			return nonEmpty(d["text"]), ""
		case "input_json_delta":
			return nonEmpty(d["partial_json"]), ""
		}
	case "content_block_start":
		b := asMap(obj["content_block"])
		switch b["type"] {
		case "tool_use", "server_tool_use":
			return true, ""
		case "text":
			return nonEmpty(b["text"]), ""
		}
	case "message_delta":
		if sr, _ := asMap(obj["delta"])["stop_reason"].(string); sr != "" {
			switch sr {
			case "refusal":
				return false, "content_filter"
			case "max_tokens":
				return false, "length"
			case "tool_use":
				return false, "tool_calls"
			}
			return false, "stop"
		}
	}
	return false, ""
}

func inspectResponsesEvent(t string, obj map[string]any) (bool, string) {
	switch t {
	case "response.output_text.delta", "response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
		return nonEmpty(obj["delta"]), ""
	case "response.output_text.done":
		return nonEmpty(obj["text"]), ""
	case "response.output_item.added", "response.output_item.done":
		it := asMap(obj["item"])
		return it["type"] == "function_call" || it["type"] == "custom_tool_call", ""
	case "response.completed":
		return false, "stop"
	case "response.incomplete":
		switch asMap(asMap(obj["response"])["incomplete_details"])["reason"] {
		case "content_filter":
			return false, "content_filter"
		case "max_output_tokens":
			return false, "length"
		}
		return false, "incomplete"
	case "response.failed":
		return false, "failed"
	}
	return false, ""
}

func inspectGeminiChunk(cands []any) (bool, string) {
	content, finish := false, ""
	for _, c := range cands {
		cm, _ := c.(map[string]any)
		parts, _ := asMap(cm["content"])["parts"].([]any)
		for _, p := range parts {
			pm, _ := p.(map[string]any)
			if th, _ := pm["thought"].(bool); th {
				continue
			}
			if nonEmpty(pm["text"]) || pm["functionCall"] != nil || pm["inlineData"] != nil {
				content = true
			}
		}
		if fr, _ := cm["finishReason"].(string); fr != "" {
			switch fr {
			case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII":
				finish = "content_filter"
			case "MAX_TOKENS":
				finish = "length"
			default:
				finish = strings.ToLower(fr)
			}
		}
	}
	return content, finish
}

// isNoRetryFinish: an empty stream with this finish is legitimate.
func isNoRetryFinish(fr string) bool {
	return strings.EqualFold(fr, "content_filter")
}

// peekStream reads s until the first content frame, the end of the stream,
// or the deadline. It returns the outcome, the finish reason seen so far and
// a reader that replays everything read plus the rest of s. Closing that
// reader closes s.
func peekStream(s io.ReadCloser, deadline time.Duration) (peekOutcome, string, io.ReadCloser) {
	r := &replayReader{src: s, ch: make(chan chunk, 16), stop: make(chan struct{})}
	go r.pump()

	var st peekState
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			return peekContent, st.finishReason, r // fail-open
		case c, ok := <-r.ch:
			if !ok {
				st.scan("\n")
				if st.sawContent {
					return peekContent, st.finishReason, r
				}
				return peekEmpty, st.finishReason, r
			}
			if c.err != nil {
				r.pushFront(c)
				if st.sawContent {
					return peekContent, st.finishReason, r
				}
				return peekEmpty, st.finishReason, r
			}
			r.head.Write(c.b)
			st.scan(string(c.b))
			if st.sawContent {
				return peekContent, st.finishReason, r
			}
		}
	}
}

type chunk struct {
	b   []byte
	err error
}

// replayReader serves the buffered head, then chunks pumped from src.
type replayReader struct {
	src     io.ReadCloser
	ch      chan chunk
	stop    chan struct{}
	head    bytes.Buffer
	front   *chunk
	cur     []byte
	done    bool
	closeMu sync.Once
}

func (r *replayReader) pump() {
	defer close(r.ch)
	for {
		buf := make([]byte, 32<<10)
		n, err := r.src.Read(buf)
		if n > 0 {
			select {
			case r.ch <- chunk{b: buf[:n]}:
			case <-r.stop:
				return
			}
		}
		if err != nil {
			if err != io.EOF {
				select {
				case r.ch <- chunk{err: err}:
				case <-r.stop:
				}
			}
			return
		}
	}
}

func (r *replayReader) pushFront(c chunk) { r.front = &c }

func (r *replayReader) Read(p []byte) (int, error) {
	if r.head.Len() > 0 {
		return r.head.Read(p)
	}
	for len(r.cur) == 0 {
		if r.done {
			return 0, io.EOF
		}
		var c chunk
		if r.front != nil {
			c, r.front = *r.front, nil
		} else {
			var ok bool
			c, ok = <-r.ch
			if !ok {
				r.done = true
				return 0, io.EOF
			}
		}
		if c.err != nil {
			r.done = true
			return 0, c.err
		}
		r.cur = c.b
	}
	n := copy(p, r.cur)
	r.cur = r.cur[n:]
	return n, nil
}

func (r *replayReader) Close() error {
	var err error
	r.closeMu.Do(func() {
		close(r.stop)
		err = r.src.Close()
	})
	return err
}

// zeroContent reports a finished 2xx JSON answer without anything usable: no
// text, tool call or reasoning, and no normal finish either.
func zeroContent(b []byte) bool {
	var v map[string]any
	if json.Unmarshal(b, &v) != nil {
		return false
	}
	if choices, ok := v["choices"].([]any); ok {
		if len(choices) == 0 {
			return true
		}
		ch := asMap(choices[0])
		msg := asMap(ch["message"])
		text, isText := msg["content"].(string)
		has := strings.TrimSpace(text) != "" || !isText && len(asSlice(msg["content"])) > 0 || len(asSlice(msg["tool_calls"])) > 0 ||
			msg["function_call"] != nil || strings.TrimSpace(asString(msg["reasoning_content"])) != ""
		switch ch["finish_reason"] {
		case "stop", "length", "tool_calls", "function_call":
			return false
		}
		return !has
	}
	if content, ok := v["content"].([]any); ok {
		for _, c := range content {
			c := asMap(c)
			if c["type"] == "tool_use" || c["type"] == "text" && strings.TrimSpace(asString(c["text"])) != "" {
				return false
			}
		}
		sr := asString(v["stop_reason"])
		return sr == "" || sr == "in_progress" || sr == "incomplete"
	}
	return false
}
