package translator

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Port of open-sse/translator/concerns/toolCall.js: providers refuse a history
// whose tool calls have no usable id or were never answered.

func toolIDChars(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '_' || r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return r
		}
		return -1
	}, s)
}

func toolID(id any, msg, call int, name any) string {
	s, _ := id.(string)
	if s = toolIDChars(s); s != "" {
		return s
	}
	s = fmt.Sprintf("call_msg%d_tc%d", msg, call)
	if n, _ := name.(string); n != "" {
		s += "_" + toolIDChars(n)
	}
	return s
}

// repairToolCalls gives every tool call a valid id, type and string arguments
// and, with answer set, adds an empty result to calls that have none. body's
// own messages are left alone.
func repairToolCalls(body map[string]any, answer bool) map[string]any {
	msgs, ok := body["messages"].([]any)
	if !ok {
		return body
	}
	msgs = slices.Clone(msgs)
	out := make([]any, 0, len(msgs))
	for i, m := range msgs {
		msg, ok := m.(map[string]any)
		if !ok {
			out = append(out, m)
			continue
		}
		msg = maps.Clone(msg)
		var ids, blocks []string // OpenAI calls, Claude tool_use blocks
		if calls, ok := msg["tool_calls"].([]any); ok && msg["role"] == "assistant" {
			calls = slices.Clone(calls)
			for j, c := range calls {
				call, ok := c.(map[string]any)
				if !ok {
					continue
				}
				call = maps.Clone(call)
				fn, _ := call["function"].(map[string]any)
				id := toolID(call["id"], i, j, fn["name"])
				call["id"], ids = id, append(ids, id)
				if t, _ := call["type"].(string); t == "" {
					call["type"] = "function"
				}
				if _, text := fn["arguments"].(string); !text && truthy(fn["arguments"]) {
					if b, err := json.Marshal(fn["arguments"]); err == nil {
						fn = maps.Clone(fn)
						fn["arguments"] = string(b)
						call["function"] = fn
					}
				}
				calls[j] = call
			}
			msg["tool_calls"] = calls
		}
		if id, _ := msg["tool_call_id"].(string); msg["role"] == "tool" && id != "" {
			msg["tool_call_id"] = toolID(id, i, 0, nil)
		}
		if parts, ok := msg["content"].([]any); ok {
			parts = slices.Clone(parts)
			for k, p := range parts {
				part, _ := p.(map[string]any)
				key := map[any]string{"tool_use": "id", "tool_result": "tool_use_id"}[part["type"]]
				id, _ := part[key].(string)
				if key == "" || id == "" {
					continue
				}
				part = maps.Clone(part)
				id = toolID(id, i, k, part["name"])
				part[key], parts[k] = id, part
				if key == "id" && msg["role"] == "assistant" {
					blocks = append(blocks, id)
				}
			}
			msg["content"] = parts
		}
		out = append(out, msg)
		if !answer || i+1 == len(msgs) || answersTool(msgs[i+1], append(slices.Clone(ids), blocks...)) {
			continue
		}
		for _, id := range ids {
			out = append(out, map[string]any{"role": "tool", "tool_call_id": id, "content": ""})
		}
		if len(blocks) > 0 { // Claude's results open the next user message
			var parts []any
			for _, id := range blocks {
				parts = append(parts, map[string]any{"type": "tool_result", "tool_use_id": id, "content": "[No response received]"})
			}
			next, _ := msgs[i+1].(map[string]any)
			if next["role"] != "user" {
				out = append(out, map[string]any{"role": "user", "content": parts})
				continue
			}
			next = maps.Clone(next)
			switch c := next["content"].(type) {
			case string:
				if c != "" {
					parts = append(parts, map[string]any{"type": "text", "text": c})
				}
			case []any:
				parts = append(parts, c...)
			}
			next["content"], msgs[i+1] = parts, next
		}
	}
	body = maps.Clone(body)
	body["messages"] = out
	return body
}

func answersTool(m any, ids []string) bool {
	msg, _ := m.(map[string]any)
	switch msg["role"] {
	case "tool":
		id, _ := msg["tool_call_id"].(string)
		return slices.Contains(ids, toolIDChars(id))
	case "user":
		parts, _ := msg["content"].([]any)
		for _, p := range parts {
			part, _ := p.(map[string]any)
			if id, _ := part["tool_use_id"].(string); part["type"] == "tool_result" && slices.Contains(ids, toolIDChars(id)) {
				return true
			}
		}
	}
	return false
}
