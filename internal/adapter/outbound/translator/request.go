package translator

import (
	"encoding/json"
	"strings"
)

// ===================== OpenAI → Claude =====================

const claudeCodeIdentity = "You are Claude Code, Anthropic's official CLI for Claude."

func openAIToClaudeRequest(model string, body map[string]any, stream bool) map[string]any {
	out := map[string]any{"model": model, "stream": stream}

	maxTokens := asInt(body["max_tokens"])
	if maxTokens == 0 {
		maxTokens = asInt(body["max_completion_tokens"])
	}
	if maxTokens <= 0 {
		maxTokens = DefaultMaxTokens
	}
	out["max_tokens"] = maxTokens
	copyIfSet(out, body, "temperature", "temperature")
	if out["temperature"] == nil { // recent Claude models refuse both
		copyIfSet(out, body, "top_p", "top_p")
	}
	switch s := body["stop"].(type) {
	case string:
		out["stop_sequences"] = []any{s}
	case []any:
		out["stop_sequences"] = s
	}
	if md := asMap(body["metadata"]); md != nil {
		if uid := asString(md["user_id"]); uid != "" {
			out["metadata"] = map[string]any{"user_id": uid}
		}
	} else if u := asString(body["user"]); u != "" {
		out["metadata"] = map[string]any{"user_id": u}
	}

	var system []string
	var messages []map[string]any
	push := func(role string, blocks []any) {
		if len(blocks) == 0 {
			return
		}
		// Claude requires alternating roles: merge consecutive same-role messages.
		if n := len(messages); n > 0 && messages[n-1]["role"] == role {
			messages[n-1]["content"] = append(messages[n-1]["content"].([]any), blocks...)
			return
		}
		messages = append(messages, map[string]any{"role": role, "content": blocks})
	}

	for _, raw := range asSlice(body["messages"]) {
		msg := asMap(raw)
		role := asString(msg["role"])
		switch role {
		case "system", "developer":
			if t := textOf(msg["content"]); t != "" {
				system = append(system, t)
			}
		case "user":
			push("user", openAIContentToClaude(msg["content"]))
		case "assistant":
			var blocks []any
			if t := textOf(msg["content"]); t != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": t})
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
				blocks = append(blocks, map[string]any{
					"type": "tool_use", "id": asString(tc["id"]), "name": asString(fn["name"]), "input": input,
				})
			}
			push("assistant", blocks)
		case "tool":
			push("user", []any{map[string]any{
				"type": "tool_result", "tool_use_id": asString(msg["tool_call_id"]), "content": textOf(msg["content"]),
				"is_error": msg["is_error"] == true || msg["status"] == "error", // strict parsers want it present
			}})
		}
	}

	if rf := asMap(body["response_format"]); rf != nil {
		switch asString(rf["type"]) {
		case "json_schema":
			if js := asMap(rf["json_schema"]); js != nil && js["schema"] != nil {
				b, _ := json.MarshalIndent(js["schema"], "", "  ")
				system = append(system, "You must respond with valid JSON that strictly follows this JSON schema:\n```json\n"+
					string(b)+"\n```\nRespond ONLY with the JSON object, no other text.")
			}
		case "json_object":
			system = append(system, "You must respond with valid JSON. Respond ONLY with a JSON object, no other text.")
		}
	}
	// As in 9router, every Claude-format endpoint sees the Claude Code identity
	// first and the client's own instructions after it.
	blocks := []any{map[string]any{"type": "text", "text": claudeCodeIdentity}}
	if len(system) > 0 {
		blocks = append(blocks, map[string]any{"type": "text", "text": strings.Join(system, "\n")})
	}
	out["system"] = blocks
	if messages == nil {
		messages = []map[string]any{}
	}
	out["messages"] = messages

	if tools := asSlice(body["tools"]); len(tools) > 0 {
		var ct []any
		for _, tRaw := range tools {
			t := asMap(tRaw)
			fn := asMap(t["function"])
			if fn == nil {
				continue
			}
			schema := fn["parameters"]
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			tool := map[string]any{"name": asString(fn["name"]), "input_schema": schema}
			if d := asString(fn["description"]); d != "" {
				tool["description"] = d
			}
			ct = append(ct, tool)
		}
		if len(ct) > 0 {
			out["tools"] = ct
		}
	}
	applyClaudeThinking(model, out, asString(body["reasoning_effort"]))
	if claudeThinkingOn(out) {
		restoreClaudeThinking(messages)
	}
	switch tc := body["tool_choice"].(type) {
	case string:
		switch tc {
		case "auto":
			out["tool_choice"] = map[string]any{"type": "auto"}
		case "required":
			out["tool_choice"] = map[string]any{"type": "any"}
		case "none":
			out["tool_choice"] = map[string]any{"type": "none"}
		}
	case map[string]any:
		if name := asString(asMap(tc["function"])["name"]); name != "" {
			out["tool_choice"] = map[string]any{"type": "tool", "name": name}
		}
	}
	return out
}

func openAIContentToClaude(content any) []any {
	switch c := content.(type) {
	case string:
		if c == "" {
			return nil
		}
		return []any{map[string]any{"type": "text", "text": c}}
	case []any:
		var out []any
		for _, pRaw := range c {
			p := asMap(pRaw)
			switch asString(p["type"]) {
			case "text":
				out = append(out, map[string]any{"type": "text", "text": asString(p["text"])})
			case "image_url":
				url := asString(asMap(p["image_url"])["url"])
				if url == "" {
					url = asString(p["image_url"])
				}
				if img := imageBlockFromURL(url); img != nil {
					out = append(out, img)
				}
			}
		}
		return out
	}
	return nil
}

// imageBlockFromURL converts a data URI or http(s) URL into a Claude image block.
func imageBlockFromURL(url string) map[string]any {
	if strings.HasPrefix(url, "data:") {
		meta, data, ok := strings.Cut(url[len("data:"):], ",")
		if !ok {
			return nil
		}
		mediaType, _, _ := strings.Cut(meta, ";")
		return map[string]any{"type": "image", "source": map[string]any{
			"type": "base64", "media_type": mediaType, "data": data,
		}}
	}
	if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") {
		return map[string]any{"type": "image", "source": map[string]any{"type": "url", "url": url}}
	}
	return nil
}

// textOf flattens string or [{type:text,text}] content into plain text.
func textOf(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, pRaw := range c {
			p := asMap(pRaw)
			if t := asString(p["type"]); t == "text" || t == "input_text" || t == "output_text" {
				parts = append(parts, asString(p["text"]))
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// ===================== Claude → OpenAI =====================

func claudeToOpenAIRequest(model string, body map[string]any, stream bool) map[string]any {
	out := map[string]any{"model": model, "stream": stream}
	copyIfSet(out, body, "max_tokens", "max_tokens")
	copyIfSet(out, body, "temperature", "temperature")
	copyIfSet(out, body, "top_p", "top_p")
	copyIfSet(out, body, "stop_sequences", "stop")
	if md := asMap(body["metadata"]); md != nil {
		if uid := asString(md["user_id"]); uid != "" {
			out["user"] = uid
		}
	}
	if e := claudeThinkingToEffort(body); e != "" {
		out["reasoning_effort"] = e
	}

	var messages []any
	if sys := textOf(body["system"]); sys != "" {
		messages = append(messages, map[string]any{"role": "system", "content": sys})
	}

	for _, raw := range asSlice(body["messages"]) {
		msg := asMap(raw)
		role := asString(msg["role"])
		if s, ok := msg["content"].(string); ok {
			messages = append(messages, map[string]any{"role": role, "content": s})
			continue
		}
		var parts []any
		var toolCalls []any
		var toolResults []any
		for _, bRaw := range asSlice(msg["content"]) {
			b := asMap(bRaw)
			switch asString(b["type"]) {
			case "text":
				parts = append(parts, map[string]any{"type": "text", "text": asString(b["text"])})
			case "image":
				src := asMap(b["source"])
				url := asString(src["url"])
				if asString(src["type"]) == "base64" {
					url = "data:" + asString(src["media_type"]) + ";base64," + asString(src["data"])
				}
				if url != "" {
					parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{"url": url}})
				}
			case "tool_use":
				args, _ := json.Marshal(b["input"])
				toolCalls = append(toolCalls, map[string]any{
					"id": asString(b["id"]), "type": "function",
					"function": map[string]any{"name": asString(b["name"]), "arguments": string(args)},
				})
			case "tool_result":
				content := textOf(b["content"])
				if isErr, _ := b["is_error"].(bool); isErr && content != "" {
					content = "[tool error] " + content
				}
				toolResults = append(toolResults, map[string]any{
					"role": "tool", "tool_call_id": asString(b["tool_use_id"]), "content": content,
				})
			}
			// thinking / redacted_thinking blocks have no OpenAI equivalent and are dropped.
		}
		// Tool results must directly follow the assistant tool_calls message.
		messages = append(messages, toolResults...)
		if len(parts) == 0 && len(toolCalls) == 0 {
			continue
		}
		m := map[string]any{"role": role}
		if role == "assistant" {
			m["content"] = joinTextParts(parts)
			if len(toolCalls) > 0 {
				m["tool_calls"] = toolCalls
			}
		} else if onlyText(parts) {
			m["content"] = joinTextParts(parts)
		} else {
			m["content"] = parts
		}
		messages = append(messages, m)
	}
	if messages == nil {
		messages = []any{}
	}
	out["messages"] = messages

	if tools := asSlice(body["tools"]); len(tools) > 0 {
		var ot []any
		for _, tRaw := range tools {
			t := asMap(tRaw)
			if asString(t["name"]) == "" || t["input_schema"] == nil {
				continue // server tools (web_search, …) have no OpenAI equivalent
			}
			fn := map[string]any{"name": asString(t["name"]), "parameters": t["input_schema"]}
			if d := asString(t["description"]); d != "" {
				fn["description"] = d
			}
			ot = append(ot, map[string]any{"type": "function", "function": fn})
		}
		if len(ot) > 0 {
			out["tools"] = ot
		}
	}
	if tc := asMap(body["tool_choice"]); tc != nil {
		switch asString(tc["type"]) {
		case "auto":
			out["tool_choice"] = "auto"
		case "any":
			out["tool_choice"] = "required"
		case "none":
			out["tool_choice"] = "none"
		case "tool":
			out["tool_choice"] = map[string]any{"type": "function", "function": map[string]any{"name": asString(tc["name"])}}
		}
	}
	return out
}

func onlyText(parts []any) bool {
	for _, p := range parts {
		if asString(asMap(p)["type"]) != "text" {
			return false
		}
	}
	return true
}

func joinTextParts(parts []any) any {
	var b strings.Builder
	for i, p := range parts {
		if asString(asMap(p)["type"]) != "text" {
			continue
		}
		if i > 0 && b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(asString(asMap(p)["text"]))
	}
	if b.Len() == 0 {
		return nil
	}
	return b.String()
}
