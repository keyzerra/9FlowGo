package gateway

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"unicode/utf8"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
)

// History trimming for capacity-adapter models (9router capacityAdapter.js
// stripHistoryForContext). The fallback model may have a much smaller context
// window than the model the client chose, so the middle of the conversation is
// dropped until it fits. System messages, the opening messages and the current
// user turn stay, and a tool result never loses its call.

const (
	charsPerToken = 4 // rough estimate, no tokenizer
	headKeep      = 6 // opening messages kept when they fit
)

// fitContext returns req trimmed to model's context window.
func (s *ChatService) fitContext(ctx context.Context, req *request, model string) *request {
	ref, p, err := s.d.Resolver.ModelRef(ctx, model)
	if err != nil {
		return req
	}
	name, _, _ := translator.SplitThinkingSuffix(ref.Model)
	window := capNumber(s.modelCaps(ctx, p, name)["contextWindow"])
	if window <= 0 {
		window = 200000
	}
	out := *req
	out.cmd.Body = stripHistory(req.cmd.Body, window)
	return &out
}

func valueLen(v any) int {
	switch v := v.(type) {
	case nil:
		return 0
	case string:
		return utf8.RuneCountInString(v)
	case []any:
		return contentLen(v)
	case map[string]any:
		b, _ := json.Marshal(v)
		return utf8.RuneCount(b)
	}
	return 0
}

func contentLen(v any) int {
	if t, ok := v.(string); ok {
		return utf8.RuneCountInString(t)
	}
	n := 0
	for _, raw := range asSlice(v) {
		b := asMap(raw)
		if b == nil {
			continue
		}
		call, resp := asMap(b["functionCall"]), asMap(b["functionResponse"])
		text, isText := b["text"].(string)
		switch {
		case isText:
			n += utf8.RuneCountInString(text)
		case b["type"] == "tool_use":
			n += len(asString(b["name"])) + valueLen(b["input"])
		case b["type"] == "tool_result":
			n += valueLen(b["content"])
		case call != nil:
			n += len(asString(call["name"])) + valueLen(call["args"])
		case resp != nil:
			n += len(asString(resp["name"])) + valueLen(resp["response"])
		default: // media: billed apart from text
			n += 50
		}
	}
	return n
}

func itemLen(m map[string]any) int {
	content := m["content"]
	if content == nil {
		content = m["parts"]
	}
	n := contentLen(content)
	for _, c := range asSlice(m["tool_calls"]) {
		fn := asMap(asMap(c)["function"])
		n += len(asString(fn["name"])) + valueLen(fn["arguments"])
	}
	switch m["type"] {
	case "function_call", "custom_tool_call":
		args := m["arguments"]
		if args == nil {
			args = m["input"]
		}
		n += len(asString(m["name"])) + valueLen(args)
	case "function_call_output", "custom_tool_call_output":
		n += valueLen(m["output"])
	case "reasoning":
		n += contentLen(m["summary"])
	}
	return n
}

func itemsLen(ms []map[string]any) int {
	n := 0
	for _, m := range ms {
		n += itemLen(m)
	}
	return n
}

func isAssistantItem(m map[string]any) bool {
	switch m["type"] {
	case "function_call", "custom_tool_call", "reasoning":
		return true
	}
	return m["role"] == "assistant" || m["role"] == "model"
}

// toolLinks lists the tool-call ids an item makes and answers; the bools say
// whether it holds a call or a result at all (Gemini parts carry no id).
func toolLinks(m map[string]any) (calls, results []string, isCall, isResult bool) {
	add := func(list *[]string, id any) {
		if v := asString(id); v != "" {
			*list = append(*list, v)
		}
	}
	switch m["type"] {
	case "function_call", "custom_tool_call":
		isCall = true
		add(&calls, m["call_id"])
	case "function_call_output", "custom_tool_call_output":
		isResult = true
		add(&results, m["call_id"])
	}
	switch m["role"] {
	case "tool", "function":
		isResult = true
		add(&results, m["tool_call_id"])
	case "assistant":
		for _, c := range asSlice(m["tool_calls"]) {
			isCall = true
			add(&calls, asMap(c)["id"])
		}
	}
	for _, raw := range asSlice(m["content"]) {
		switch b := asMap(raw); b["type"] {
		case "tool_use":
			isCall = true
			add(&calls, b["id"])
		case "tool_result":
			isResult = true
			add(&results, b["tool_use_id"])
		}
	}
	for _, raw := range asSlice(m["parts"]) {
		p := asMap(raw)
		isCall = isCall || p["functionCall"] != nil
		isResult = isResult || p["functionResponse"] != nil
	}
	return
}

// stripHistory drops the middle of a conversation that exceeds 80% of window
// tokens (the rest is left for the answer). A body that fits is returned as is.
func stripHistory(body map[string]any, window int64) map[string]any {
	key := ""
	for _, k := range []string{"messages", "input", "contents"} {
		if _, ok := body[k].([]any); ok {
			key = k
			break
		}
	}
	if key == "" {
		if inner := asMap(body["request"]); inner != nil { // Antigravity envelope
			body = maps.Clone(body)
			body["request"] = stripHistory(inner, window)
		}
		return body
	}
	var system, rest []map[string]any
	for _, raw := range asSlice(body[key]) {
		m := asMap(raw)
		if m == nil {
			return body
		}
		if m["role"] == "system" || m["role"] == "developer" {
			system = append(system, m)
		} else {
			rest = append(rest, m)
		}
	}
	budget := int(window * charsPerToken * 8 / 10)
	fixed := valueLen(body["instructions"]) + valueLen(body["system"]) + itemsLen(system)
	if fixed+itemsLen(rest) <= budget {
		return body
	}

	// The tail is the current user turn, plus the calls its tool results answer.
	tail := len(rest)
	for tail > 0 && !isAssistantItem(rest[tail-1]) {
		tail--
	}
	needed, made := map[string]bool{}, map[string]bool{}
	hasResult, needCall := false, false
	for _, m := range rest[tail:] {
		_, results, _, isResult := toolLinks(m)
		hasResult = hasResult || isResult
		needCall = needCall || isResult && len(results) == 0
		for _, id := range results {
			needed[id] = true
		}
	}
	if hasResult {
		take := func() {
			tail--
			calls, results, isCall, _ := toolLinks(rest[tail])
			needCall = needCall && !isCall
			for _, id := range calls {
				made[id] = true
				delete(needed, id)
			}
			for _, id := range results {
				if !made[id] {
					needed[id] = true
				}
			}
		}
		for tail > 0 && isAssistantItem(rest[tail-1]) {
			take()
		}
		for tail > 0 && (len(needed) > 0 || needCall) {
			take()
		}
		for tail > 0 && rest[tail-1]["type"] == "reasoning" {
			tail--
		}
	}

	// Older items form units, so a call and its results go together.
	older := rest[:tail]
	var head []map[string]any
	var sizes []int // items per kept unit
	for i := 0; i < len(older) && len(head) < headKeep; {
		start, hasCall := i, false
		for i < len(older) && isAssistantItem(older[i]) {
			_, _, isCall, _ := toolLinks(older[i])
			hasCall = hasCall || isCall
			i++
		}
		if i == start {
			i++
		} else if hasCall {
			for i < len(older) {
				if _, _, _, isResult := toolLinks(older[i]); !isResult {
					break
				}
				i++
			}
		}
		head = append(head, older[start:i]...)
		sizes = append(sizes, i-start)
	}
	total := fixed + itemsLen(rest[tail:]) + itemsLen(head)
	for total > budget && len(sizes) > 0 {
		cut := len(head) - sizes[len(sizes)-1]
		total -= itemsLen(head[cut:])
		head, sizes = head[:cut], sizes[:len(sizes)-1]
	}
	if len(head) == len(older) {
		return body
	}
	kept := make([]any, 0, len(system)+len(head)+len(rest)-tail)
	for _, m := range slices.Concat(system, head, rest[tail:]) {
		kept = append(kept, m)
	}
	out := maps.Clone(body)
	out[key] = kept
	return out
}
