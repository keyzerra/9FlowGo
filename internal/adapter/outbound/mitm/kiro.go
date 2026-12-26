package mitm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Port of 9router src/mitm/handlers/kiro.js: CodeWhisperer request → OpenAI
// chat completions, OpenAI SSE → AWS EventStream frames.

// kiroState is the response translator state.
type kiroState struct {
	model        any
	tools        map[string]kiroTool // by tool call index
	hasToolCalls bool
	finishSent   bool
	usage        any
	inThink      bool
	thinkBuf     string
	initialSent  bool
}

type kiroTool struct{ id, name any }

var thinkOpenRe = regexp.MustCompile(`(?i)<thinking>|<think>`)

// extractThinking splits <thinking>/<think> blocks from text, buffering a
// block whose closing tag has not arrived yet.
func extractThinking(text string, st *kiroState) (thinking, rest string) {
	if text == "" {
		return "", ""
	}
	if st.inThink && st.thinkBuf != "" {
		text = st.thinkBuf + text
		st.thinkBuf, st.inThink = "", false
	}
	loc := thinkOpenRe.FindStringIndex(text)
	if loc == nil {
		return "", text
	}
	closeTag := "</thinking>"
	if loc[1]-loc[0] == len("<think>") {
		closeTag = "</think>"
	}
	end := strings.Index(text[loc[1]:], closeTag)
	if end < 0 {
		st.inThink, st.thinkBuf = true, text[loc[0]:]
		return "", jsTrim(text[:loc[0]])
	}
	end += loc[1]
	// Further blocks in the remainder are removed from the text only.
	_, rest = extractThinking(jsTrim(text[:loc[0]])+jsTrim(text[end+len(closeTag):]), &kiroState{})
	return text[loc[1]:end], rest
}

func encodeHeader(name, value string) []byte {
	b := append([]byte{byte(len(name))}, name...)
	b = append(b, 7) // string
	b = binary.BigEndian.AppendUint16(b, uint16(len(value)))
	return append(b, value...)
}

// eventFrame builds one AWS EventStream message with the three headers the
// Smithy decoder requires.
func eventFrame(eventType string, payload *object, contentType string) []byte {
	body := stringify(payload)
	headers := slices.Concat(encodeHeader(":message-type", "event"), encodeHeader(":event-type", eventType), encodeHeader(":content-type", contentType))
	b := binary.BigEndian.AppendUint32(nil, uint32(12+len(headers)+len(body)+4))
	b = binary.BigEndian.AppendUint32(b, uint32(len(headers)))
	b = binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(b))
	b = append(append(b, headers...), body...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(b))
}

func frame(eventType string, kv ...any) []byte {
	return eventFrame(eventType, obj(kv...), "application/json")
}

// withInitial prepends the initial-response frame once per stream.
func (st *kiroState) withInitial(frames ...[]byte) [][]byte {
	if st.initialSent {
		return frames
	}
	st.initialSent = true
	return append([][]byte{eventFrame("initial-response", obj("conversationId", ""), "application/x-amz-json-1.0")}, frames...)
}

var errBadChunk = errors.New("unexpected chunk shape")

// convert turns one OpenAI chunk (nil = end of stream) into frames.
func (st *kiroState) convert(chunk any) ([][]byte, error) {
	if !truthy(chunk) {
		if st.finishSent {
			return nil, nil
		}
		if st.inThink && st.thinkBuf != "" {
			thinking := st.thinkBuf
			st.inThink, st.thinkBuf = false, ""
			return st.withInitial(frame("reasoningContentEvent", "content", thinking, "modelId", or(st.model, "kiro-unknown"))), nil
		}
		return st.withInitial(frame("messageStopEvent")), nil
	}
	var frames [][]byte
	var choice any
	if cs := arr(dig(chunk, "choices")); len(cs) > 0 {
		choice = cs[0]
	}
	delta := dig(choice, "delta")
	if !truthy(st.model) {
		st.model = dig(chunk, "model")
	}
	model := or(st.model, "unknown")
	if u := dig(chunk, "usage"); truthy(u) {
		st.usage = u
	}

	if tcs := dig(delta, "tool_calls"); truthy(tcs) {
		st.hasToolCalls = true
		list, ok := tcs.([]any)
		if !ok {
			return nil, errBadChunk
		}
		for _, tc := range list {
			idx := "0"
			if i := dig(tc, "index"); i != nil {
				idx = fmt.Sprint(i)
			}
			id, name := dig(tc, "id"), dig(tc, "function", "name")
			known, seen := st.tools[idx]
			if truthy(id) && truthy(name) && !seen {
				known = kiroTool{id, name}
				st.tools[idx] = known
				frames = append(frames, frame("toolUseEvent", "name", name, "toolUseId", id))
			}
			if args := dig(tc, "function", "arguments"); truthy(args) {
				if _, ok := args.(string); !ok {
					return nil, errBadChunk
				}
				frames = append(frames, frame("toolUseEvent", "input", args,
					"name", or(known.name, name, ""), "toolUseId", or(known.id, id, "")))
			}
		}
	}

	if rc := dig(delta, "reasoning_content"); truthy(rc) {
		frames = append(frames, frame("reasoningContentEvent", "content", rc, "modelId", model))
	}
	if c := dig(delta, "content"); truthy(c) {
		s, ok := c.(string)
		if !ok {
			return nil, errBadChunk
		}
		thinking, text := extractThinking(s, st)
		if thinking != "" {
			frames = append(frames, frame("reasoningContentEvent", "content", thinking, "modelId", model))
		}
		if text != "" {
			frames = append(frames, frame("assistantResponseEvent", "content", text, "modelId", model))
		}
	}
	if truthy(dig(choice, "finish_reason")) {
		frames = append(frames, st.finish()...)
	}
	if len(frames) == 0 && st.initialSent {
		return nil, nil
	}
	return st.withInitial(frames...), nil
}

// finish ends a tool-call answer with stop:true per tool, a text answer with
// messageStopEvent, then reports usage.
func (st *kiroState) finish() [][]byte {
	var frames [][]byte
	if st.hasToolCalls {
		idx := make([]string, 0, len(st.tools))
		for i := range st.tools {
			idx = append(idx, i)
		}
		slices.Sort(idx) // string order, as Array.prototype.sort
		for _, i := range idx {
			frames = append(frames, frame("toolUseEvent", "name", st.tools[i].name, "stop", true, "toolUseId", st.tools[i].id))
		}
	} else {
		frames = append(frames, frame("messageStopEvent"))
	}
	st.finishSent = true
	if st.usage != nil {
		frames = append(frames, frame("usageEvent", "inputTokens", or(dig(st.usage, "prompt_tokens"), 0),
			"outputTokens", or(dig(st.usage, "completion_tokens"), 0)))
	}
	st.tools = map[string]kiroTool{}
	return frames
}

// ---- request ----

var inlineImageMIME = map[string]string{"png": "image/png", "jpeg": "image/jpeg", "jpg": "image/jpeg", "gif": "image/gif", "webp": "image/webp"}

// kiroUserMessages converts a userInputMessage: one tool message per tool
// result, then the user's text and images.
func kiroUserMessages(uim any) []any {
	var out []any
	results := arr(dig(uim, "userInputMessageContext", "toolResults"))
	for _, tr := range results {
		var texts []string
		for _, c := range arr(dig(tr, "content")) {
			texts = append(texts, str(dig(c, "text")))
		}
		out = append(out, obj("role", "tool", "tool_call_id", or(dig(tr, "toolUseId"), ""), "content", strings.Join(texts, "\n")))
	}
	text := jsTrim(str(dig(uim, "content")))
	var parts []any
	for _, im := range arr(dig(uim, "images")) {
		mime, data := inlineImageMIME[str(dig(im, "format"))], str(dig(im, "source", "bytes"))
		if mime != "" && data != "" {
			parts = append(parts, obj("type", "image_url", "image_url", obj("url", "data:"+mime+";base64,"+data)))
		}
	}
	switch {
	case len(parts) > 0:
		if text != "" {
			parts = append([]any{obj("type", "text", "text", text)}, parts...)
		}
		out = append(out, obj("role", "user", "content", parts))
	case text != "" || len(results) == 0:
		out = append(out, obj("role", "user", "content", text))
	}
	return out
}

func kiroAssistantMessage(arm any) *object {
	uses := arr(dig(arm, "toolUses"))
	if len(uses) == 0 {
		return obj("role", "assistant", "content", or(dig(arm, "content"), ""))
	}
	calls := make([]any, 0, len(uses))
	for _, tu := range uses {
		// OpenAI wants the arguments as a JSON string.
		var args string
		switch in := dig(tu, "input").(type) {
		case nil:
			args = "{}"
		case string:
			args = in
		default:
			args = string(stringify(in))
		}
		calls = append(calls, obj("id", or(dig(tu, "toolUseId"), "call_"+strconv.FormatInt(time.Now().UnixMilli(), 10)), "type", "function",
			"function", obj("name", or(dig(tu, "name"), ""), "arguments", args)))
	}
	return obj("role", "assistant", "content", or(dig(arm, "content"), nil), "tool_calls", calls)
}

func kiroMessages(body any) []any {
	var out []any
	cs := dig(body, "conversationState")
	for _, item := range arr(dig(cs, "history")) {
		if u := dig(item, "userInputMessage"); truthy(u) {
			out = append(out, kiroUserMessages(u)...)
		} else if a := dig(item, "assistantResponseMessage"); truthy(a) {
			out = append(out, kiroAssistantMessage(a))
		}
	}
	if u := dig(cs, "currentMessage", "userInputMessage"); truthy(u) {
		out = append(out, kiroUserMessages(u)...)
	}
	return out
}

// kiroTools reads the tools of the current message, else of the first history
// item that has any.
func kiroTools(body any) []any {
	path := []string{"userInputMessage", "userInputMessageContext", "tools"}
	cs := dig(body, "conversationState")
	list := arr(dig(dig(cs, "currentMessage"), path...))
	if len(list) == 0 {
		for _, h := range arr(dig(cs, "history")) {
			if t := dig(h, path...); truthy(t) {
				list = arr(t)
				break
			}
		}
	}
	var out []any
	for _, item := range list {
		spec := or(dig(item, "toolSpecification"), item)
		name := dig(spec, "name")
		out = append(out, obj("type", "function", "function", obj(
			"name", or(name, ""),
			"description", or(dig(spec, "description"), "Tool: "+fmt.Sprint(or(name, "unknown"))),
			"parameters", or(dig(spec, "inputSchema", "json"), obj("type", "object", "properties", obj(), "required", []any{})))))
	}
	return out
}

// isEventStream detects a binary AWS EventStream body.
func isEventStream(b []byte) bool {
	if len(b) < 12 {
		return false
	}
	total, headers := int64(binary.BigEndian.Uint32(b)), int64(binary.BigEndian.Uint32(b[4:]))
	return total > 12 && total < 1000000 && headers < total-12
}

// kiroRequest converts the CodeWhisperer body to a chat completions body.
func kiroRequest(body []byte, model string) ([]byte, error) {
	if isEventStream(body) {
		return nil, fmt.Errorf("Binary EventStream format detected (%dB) - request should use passthrough instead of intercept", len(body))
	}
	v, err := parseJSON(body)
	if err != nil {
		return nil, err
	}
	msgs := kiroMessages(v)
	if len(msgs) == 0 {
		return nil, errors.New("codeWhispererToMessages produced 0 messages — check request body")
	}
	out := obj("model", model, "messages", msgs, "stream", true)
	if tools := kiroTools(v); len(tools) > 0 {
		out.set("tools", tools)
		out.set("tool_choice", "auto")
	}
	return stringify(out), nil
}

func (s *server) interceptKiro(w *writer, r *http.Request, body []byte, model string) {
	err := func() error {
		in, err := kiroRequest(body, model)
		if err != nil {
			return err
		}
		resp, err := s.router.post(r.Context(), in, "/v1/chat/completions", r.Header)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		st := &kiroState{model: model, tools: map[string]kiroTool{}}
		return pipeEventStream(w, resp, st.convert)
	}()
	if err != nil {
		errf("[Kiro MITM] Request processing failed: %v", err)
		w.fail(http.StatusInternalServerError, obj("message", err.Error(), "type", "mitm_error", "handler", "kiro"))
	}
}
