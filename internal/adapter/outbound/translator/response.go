package translator

import (
	"encoding/json"
	"strings"
	"time"
)

var claudeStopToOpenAI = map[string]string{
	"end_turn":      "stop",
	"stop_sequence": "stop",
	"max_tokens":    "length",
	"tool_use":      "tool_calls",
	"refusal":       "content_filter",
}

var openAIStopToClaude = map[string]string{
	"stop":           "end_turn",
	"length":         "max_tokens",
	"tool_calls":     "tool_use",
	"function_call":  "tool_use",
	"content_filter": "refusal",
}

func mapStop(m map[string]string, v, def string) string {
	if v == "" {
		return def
	}
	if r, ok := m[v]; ok {
		return r
	}
	return def
}

func claudeToOpenAIResponse(v map[string]any, model string) map[string]any {
	var text, reasoning strings.Builder
	var toolCalls []any
	var sigs claudeThinkingCollector
	defer sigs.save()
	for _, bRaw := range asSlice(v["content"]) {
		b := asMap(bRaw)
		sigs.block(b)
		switch asString(b["type"]) {
		case "text":
			text.WriteString(asString(b["text"]))
		case "thinking":
			reasoning.WriteString(asString(b["thinking"]))
		case "tool_use":
			args, _ := json.Marshal(b["input"])
			toolCalls = append(toolCalls, map[string]any{
				"id": asString(b["id"]), "type": "function",
				"function": map[string]any{"name": asString(b["name"]), "arguments": string(args)},
			})
		}
	}
	msg := map[string]any{"role": "assistant", "content": text.String()}
	if reasoning.Len() > 0 {
		msg["reasoning_content"] = reasoning.String()
	}
	if len(toolCalls) > 0 {
		msg["tool_calls"] = toolCalls
		if text.Len() == 0 {
			msg["content"] = nil
		}
	}
	u := claudeUsage(asMap(v["usage"]))
	prompt := u.Prompt + u.CacheRead + u.CacheWrite
	usageObj := map[string]any{
		"prompt_tokens": prompt, "completion_tokens": u.Completion, "total_tokens": prompt + u.Completion,
	}
	if u.CacheRead > 0 {
		usageObj["prompt_tokens_details"] = map[string]any{"cached_tokens": u.CacheRead}
	}
	id := asString(v["id"])
	if id == "" {
		id = "chatcmpl-" + time.Now().Format("20060102150405")
	}
	return map[string]any{
		"id": id, "object": "chat.completion", "created": time.Now().Unix(), "model": model,
		"choices": []any{map[string]any{
			"index": 0, "message": msg,
			"finish_reason": mapStop(claudeStopToOpenAI, asString(v["stop_reason"]), "stop"),
		}},
		"usage": usageObj,
	}
}

func openAIToClaudeResponse(v map[string]any, model string) map[string]any {
	var content []any
	stop := ""
	if choices := asSlice(v["choices"]); len(choices) > 0 {
		ch := asMap(choices[0])
		msg := asMap(ch["message"])
		stop = asString(ch["finish_reason"])
		if r := asString(msg["reasoning_content"]); r != "" {
			content = append(content, map[string]any{"type": "thinking", "thinking": r, "signature": ""})
		}
		if t := textOf(msg["content"]); t != "" {
			content = append(content, map[string]any{"type": "text", "text": t})
		}
		for _, tcRaw := range asSlice(msg["tool_calls"]) {
			tc := asMap(tcRaw)
			fn := asMap(tc["function"])
			var input any = map[string]any{}
			if args := asString(fn["arguments"]); args != "" {
				if err := json.Unmarshal([]byte(args), &input); err != nil {
					input = map[string]any{"_raw": args}
				}
			}
			content = append(content, map[string]any{
				"type": "tool_use", "id": asString(tc["id"]), "name": asString(fn["name"]), "input": input,
			})
		}
	}
	if content == nil {
		content = []any{}
	}
	u := openAIUsage(v)
	usageObj := map[string]any{"input_tokens": u.Prompt, "output_tokens": u.Completion}
	if u.CacheRead > 0 {
		usageObj["cache_read_input_tokens"] = u.CacheRead
	}
	id := asString(v["id"])
	if id == "" || !strings.HasPrefix(id, "msg_") {
		id = "msg_" + strings.TrimPrefix(id, "chatcmpl-")
	}
	return map[string]any{
		"id": id, "type": "message", "role": "assistant", "model": model, "content": content,
		"stop_reason": mapStop(openAIStopToClaude, stop, "end_turn"), "stop_sequence": nil, "usage": usageObj,
	}
}
