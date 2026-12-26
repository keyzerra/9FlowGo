package translator

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// CommandCodeStream converts CommandCode's AI SDK v5 events (one JSON object
// per line) to OpenAI chunks (9router commandcode-to-openai.js).
type CommandCodeStream struct {
	Model   string
	id      string
	created int64
	started bool // a delta was already sent
	tools   map[string]int
	finish  string
	usage   map[string]any
}

func (s *CommandCodeStream) chunk(delta map[string]any, finish any) map[string]any {
	return map[string]any{"id": s.id, "object": "chat.completion.chunk", "created": s.created, "model": s.Model,
		"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}}
}

// first adds the assistant role to the first delta.
func (s *CommandCodeStream) first(delta map[string]any) map[string]any {
	if !s.started {
		s.started = true
		delta["role"] = "assistant"
	}
	return s.chunk(delta, nil)
}

func commandCodeFinish(v any) string {
	switch r := asString(v); r {
	case "", "error":
		return "stop"
	case "tool-calls", "tool_use":
		return "tool_calls"
	case "content-filter":
		return "content_filter"
	default:
		return r
	}
}

func commandCodeUsage(raw map[string]any) map[string]any {
	in, out := asInt(raw["inputTokens"]), asInt(raw["outputTokens"])
	total := in + out
	if _, ok := raw["totalTokens"].(float64); ok {
		total = asInt(raw["totalTokens"])
	}
	u := map[string]any{"prompt_tokens": in, "completion_tokens": out, "total_tokens": total}
	d := asMap(raw["inputTokenDetails"])
	details := map[string]any{}
	if n := asInt(d["cacheReadTokens"]); n > 0 {
		details["cached_tokens"] = n
	}
	if n := asInt(d["cacheWriteTokens"]); n > 0 {
		details["cache_creation_tokens"] = n
	}
	if len(details) > 0 {
		u["prompt_tokens_details"] = details
	}
	return u
}

// CommandCodeEvent parses one upstream line, nil when it carries no event.
func CommandCodeEvent(line string) map[string]any {
	line = strings.TrimSpace(line)
	line = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
	var ev map[string]any
	if line == "" || line == "[DONE]" || json.Unmarshal([]byte(line), &ev) != nil {
		return nil
	}
	return ev
}

// Line converts one upstream line to SSE bytes. An error event mid-stream is
// returned as an error so the answer is not mistaken for a complete one.
func (s *CommandCodeStream) Line(line string) ([]byte, error) {
	ev := CommandCodeEvent(line)
	if ev == nil {
		return nil, nil
	}
	if ev["object"] == "chat.completion.chunk" {
		return sseData(ev), nil
	}
	kind := asString(ev["type"])
	if kind == "" {
		return nil, nil
	}
	if s.id == "" {
		now := time.Now()
		s.id, s.created, s.tools = fmt.Sprintf("chatcmpl-%d", now.UnixMilli()), now.Unix(), map[string]int{}
		if s.Model == "" {
			s.Model = "commandcode"
		}
	}
	pick := func(keys ...string) string {
		for _, k := range keys {
			if v := asString(ev[k]); v != "" {
				return v
			}
		}
		return ""
	}
	toolStart := func(idx int, id, args string) []byte {
		return sseData(s.first(map[string]any{"tool_calls": []any{map[string]any{"index": idx, "id": id, "type": "function",
			"function": map[string]any{"name": asString(ev["toolName"]), "arguments": args}}}}))
	}
	switch kind {
	case "text-delta":
		if t := pick("text", "delta"); t != "" {
			return sseData(s.first(map[string]any{"content": t})), nil
		}
	case "reasoning-delta":
		if t := pick("text"); t != "" {
			return sseData(s.first(map[string]any{"reasoning_content": t})), nil
		}
	case "tool-input-start":
		id := pick("id", "toolCallId")
		if id == "" {
			id = fmt.Sprintf("call_%d_%d", len(s.tools), time.Now().UnixMilli())
		}
		idx, ok := s.tools[id]
		if !ok {
			idx = len(s.tools)
			s.tools[id] = idx
		}
		return toolStart(idx, id, ""), nil
	case "tool-input-delta":
		if idx, ok := s.tools[pick("id", "toolCallId")]; ok {
			return sseData(s.chunk(map[string]any{"tool_calls": []any{map[string]any{"index": idx,
				"function": map[string]any{"arguments": pick("delta", "inputTextDelta")}}}}, nil)), nil
		}
	case "tool-call": // the whole call, unless its input was already streamed
		id := asString(ev["toolCallId"])
		if _, seen := s.tools[id]; seen {
			return nil, nil
		}
		idx := len(s.tools)
		s.tools[id] = idx
		args, ok := ev["input"].(string)
		if !ok {
			args = "{}"
			if ev["input"] != nil {
				args = compactJSON(ev["input"])
			}
		}
		return toolStart(idx, id, args), nil
	case "finish-step":
		s.finish = commandCodeFinish(ev["finishReason"])
		if u := asMap(ev["usage"]); u != nil {
			s.usage = u
		}
	case "finish":
		finish := s.finish
		if finish == "" {
			finish = commandCodeFinish(ev["finishReason"])
		}
		c := s.chunk(map[string]any{}, finish)
		u := asMap(ev["totalUsage"])
		if u == nil {
			u = s.usage
		}
		if u != nil {
			c["usage"] = commandCodeUsage(u)
		}
		return sseData(c), nil
	case "error":
		v := firstPresent(ev["error"], ev["message"], "unknown")
		msg, ok := v.(string)
		if !ok {
			msg = compactJSON(v)
		}
		return nil, fmt.Errorf("[CommandCode error: %s]", msg)
	}
	return nil, nil
}
