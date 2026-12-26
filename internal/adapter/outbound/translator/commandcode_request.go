package translator

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// Port of 9router translator/request/openai-to-commandcode.js. The upstream
// takes the system prompt as a string, and every message as content blocks.

const (
	commandCodeMaxTokens = 64000
	// The gateway rejects a larger max_tokens.
	commandCodeOutputCap = 200000
)

var (
	ccLevels   = []string{"off", "low", "medium", "high", "xhigh", "max"}
	ccDataURI  = regexp.MustCompile(`^data:([^;]+);base64,(.+)$`)
	ccTextOnly = []string{
		"deepseek/deepseek-v4-pro",
		"deepseek/deepseek-v4-flash",
		"deepseek/deepseek-v4-flash-fast",
		"zai-org/glm-5.3",
		"zai-org/glm-5.2",
		"zai-org/glm-5.2-fast",
		"zai-org/glm-5.1",
		"zai-org/glm-5",
		"minimaxai/minimax-m2.7",
		"minimax/minimax-m2.7-free",
		"minimaxai/minimax-m2.5",
		"xiaomi/mimo-v2.5-pro",
		"qwen/qwen3.6-max-preview",
		"qwen/qwen3.7-max",
		"meituan/longcat-2.0:free",
		"stepfun/step-3.5-flash",
		"tencent/hy4-preview",
		"tencent/hy3",
		"tencent/hy3-paid",
		"nvidia/nemotron-3-ultra-550b-a55b",
		"poolside/laguna-s-2.1-free",
		"inclusionai/ling-3.0-flash-free",
		"inclusionai/ling-3.0-flash-sante:free",
	}
)

// CommandCodeEnv is the workspace the request reports.
type CommandCodeEnv struct {
	ThreadID, WorkingDir, Date, Platform string
	// ClaudeClient applies the max_tokens floor of the Claude → OpenAI leg,
	// ThinkingBudget being the client's thinking.budget_tokens.
	ClaudeClient   bool
	ThinkingBudget int64
}

// commandCodeTextOnly mirrors isCommandCodeTextOnly (models without image input).
func commandCodeTextOnly(model string) bool {
	key := strings.ToLower(model)
	for _, id := range ccTextOnly {
		base := id[strings.LastIndex(id, "/")+1:]
		if key == id || key == base || strings.HasSuffix(key, "/"+base) {
			return true
		}
	}
	return false
}

// OpenAIToCommandCode builds the /alpha/generate envelope from a Chat
// Completions body.
func OpenAIToCommandCode(model string, body map[string]any, env CommandCodeEnv) map[string]any {
	clean, override := parseThinkingSuffix(model)
	messages, system := commandCodeMessages(asSlice(body["messages"]), commandCodeTextOnly(clean))
	var maxTokens any = commandCodeMaxTokens
	if env.ClaudeClient {
		ceiling := int64(commandCodeOutputCap)
		if clean == "claude-haiku-5-5" {
			ceiling = 128000
		}
		maxTokens = adjustClaudeMaxTokens(body, env.ThinkingBudget, ceiling)
	} else if v := firstPresent(body["max_tokens"], body["max_output_tokens"]); v != nil {
		maxTokens = v
	}
	temperature := firstPresent(body["temperature"], 0.3)
	params := map[string]any{"model": clean, "messages": messages, "stream": true, "max_tokens": maxTokens, "temperature": temperature}
	if system != "" {
		params["system"] = system
	}
	if tools := commandCodeTools(asSlice(body["tools"])); len(tools) > 0 {
		params["tools"] = tools
	}
	if v := body["top_p"]; v != nil {
		params["top_p"] = v
	}
	intent := extractThinking(body)
	if override != nil {
		intent = override
	}
	if l := commandCodeLevel(intent); l != "" {
		params["reasoning_effort"] = l
	}
	return map[string]any{
		"threadId": env.ThreadID, "memory": nil, "taste": nil, "skills": nil, "permissionMode": "standard",
		"config": map[string]any{
			"workingDir": env.WorkingDir, "date": env.Date, "environment": env.Platform, "structure": []any{},
			"isGitRepo": false, "currentBranch": "", "mainBranch": "", "gitStatus": "", "recentCommits": []any{},
		},
		"params": params,
	}
}

func commandCodeLevel(i *thinkingIntent) string {
	if i == nil || i.mode == "none" {
		return ""
	}
	level := i.level
	switch i.mode {
	case "auto":
		level = "high"
	case "budget":
		level = budgetLevel(i.budget)
	}
	if level == "minimal" {
		level = "low"
	}
	if !slices.Contains(ccLevels, level) {
		return ""
	}
	return level
}

func firstPresent(vs ...any) any {
	for _, v := range vs {
		if v != nil {
			return v
		}
	}
	return nil
}

func ccText(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

// ccFlatten mirrors flattenText.
func ccFlatten(content any) string {
	switch c := content.(type) {
	case nil:
		return ""
	case string:
		return c
	case []any:
		var parts []string
		for _, p := range c {
			if s, ok := p.(string); ok {
				parts = append(parts, s)
			} else if s, ok := asMap(p)["text"].(string); ok {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	}
	return compactJSON(content)
}

func ccImage(part map[string]any) map[string]any {
	block := func(uri, mime string) map[string]any {
		return map[string]any{"type": "image", "image": uri, "mimeType": mime, "mediaType": mime}
	}
	switch part["type"] {
	case "image_url":
		uri, ok := part["image_url"].(string)
		if !ok {
			uri = asString(asMap(part["image_url"])["url"])
		}
		if m := ccDataURI.FindStringSubmatch(uri); m != nil {
			return block(uri, m[1])
		}
	case "image":
		if uri := asString(part["image"]); strings.HasPrefix(uri, "data:") {
			mime := asString(part["mimeType"])
			if m := ccDataURI.FindStringSubmatch(uri); mime == "" && m != nil {
				mime = m[1]
			}
			if mime == "" {
				mime = "image/png"
			}
			return block(uri, mime)
		}
		src := asMap(part["source"])
		if data, ok := src["data"].(string); ok && src["type"] == "base64" {
			mime := asString(src["media_type"])
			if mime == "" {
				mime = "image/png"
			}
			return block("data:"+mime+";base64,"+data, mime)
		}
	}
	return nil
}

// ccOmitted replaces media the model cannot read (stripUnsupportedModalities):
// audio and files always, images for text-only models.
func ccOmitted(content any, textOnly, last bool) any {
	list, ok := content.([]any)
	if !ok {
		return content
	}
	kinds := map[any]int{"input_audio": 1, "audio_url": 1, "file": 2}
	if textOnly {
		kinds["image_url"], kinds["image"] = 3, 3
	}
	current := []string{"", "[audio omitted: model has no audio support]", "[file omitted: model has no document support]", "[image omitted: model has no vision support]"}
	previous := []string{"", "[Previous audio omitted from context.]", "[Previous file omitted from context.]", "[Previous image omitted from context.]"}
	out := make([]any, 0, len(list))
	var removed []int
	for _, p := range list {
		if k := kinds[asMap(p)["type"]]; k == 0 {
			out = append(out, p)
		} else if !slices.Contains(removed, k) {
			removed = append(removed, k)
		}
	}
	for _, k := range removed {
		if last {
			out = append(out, ccText(current[k]))
		} else {
			out = append(out, ccText(previous[k]))
		}
	}
	return out
}

func ccBlocks(content any) []any {
	list, ok := content.([]any)
	if !ok {
		return []any{ccText(ccFlatten(content))}
	}
	out := []any{}
	for _, p := range list {
		if s, ok := p.(string); ok {
			out = append(out, ccText(s))
			continue
		}
		m := asMap(p)
		if img := ccImage(m); img != nil {
			out = append(out, img)
		} else if s, ok := m["text"].(string); ok {
			out = append(out, ccText(s))
		}
	}
	if len(out) == 0 {
		return []any{ccText("")}
	}
	return out
}

func ccToolInput(v any) any {
	s, ok := v.(string)
	if v == nil || ok && strings.TrimSpace(s) == "" {
		return map[string]any{}
	}
	if !ok {
		return v
	}
	var parsed any
	if json.Unmarshal([]byte(s), &parsed) != nil {
		return map[string]any{"raw": s}
	}
	switch parsed.(type) {
	case map[string]any, []any:
		return parsed
	}
	return map[string]any{"value": parsed}
}

func commandCodeMessages(messages []any, textOnly bool) ([]any, string) {
	out := []any{}
	var system []string
	names := map[string]string{} // tool call id → name: tool turns usually omit it
	toolName := func(tc map[string]any) string {
		if n := asString(asMap(tc["function"])["name"]); n != "" {
			return n
		}
		return asString(tc["name"])
	}
	for _, raw := range messages {
		m := asMap(raw)
		if m["role"] != "assistant" {
			continue
		}
		for _, c := range asSlice(m["tool_calls"]) {
			tc := asMap(c)
			if id, n := asString(tc["id"]), toolName(tc); id != "" && n != "" {
				names[id] = n
			}
		}
	}
	for i, raw := range messages {
		m := asMap(raw)
		if m == nil {
			continue
		}
		content := ccOmitted(m["content"], textOnly, i == len(messages)-1)
		switch m["role"] {
		case "system":
			if t := ccFlatten(content); t != "" {
				system = append(system, t)
			}
		case "tool":
			id, kind := asString(m["tool_call_id"]), "text"
			if truthy(m["is_error"]) || m["status"] == "error" {
				kind = "error-text"
			}
			name := asString(m["name"])
			if name == "" {
				name = names[id]
			}
			if name == "" {
				name = "unknown"
			}
			out = append(out, map[string]any{"role": "tool", "content": []any{map[string]any{
				"type": "tool-result", "toolCallId": id, "toolName": name,
				"output": map[string]any{"type": kind, "value": ccFlatten(content)},
			}}})
		case "assistant":
			blocks := []any{}
			for _, k := range []string{"reasoning_content", "thought", "reasoning"} {
				if !truthy(m[k]) {
					continue
				}
				if rc := asString(m[k]); strings.TrimSpace(rc) != "" {
					blocks = append(blocks, map[string]any{"type": "reasoning", "text": rc})
				}
				break
			}
			if t := ccFlatten(content); t != "" {
				blocks = append(blocks, ccText(t))
			}
			for _, c := range asSlice(m["tool_calls"]) {
				tc := asMap(c)
				blocks = append(blocks, map[string]any{"type": "tool-call", "toolCallId": asString(tc["id"]), "toolName": toolName(tc),
					"input": ccToolInput(firstPresent(asMap(tc["function"])["arguments"], tc["input"]))})
			}
			if len(blocks) == 0 {
				blocks = append(blocks, ccText(""))
			}
			out = append(out, map[string]any{"role": "assistant", "content": blocks})
		default:
			out = append(out, map[string]any{"role": "user", "content": ccBlocks(content)})
		}
	}
	return out, strings.Join(system, "\n\n")
}

func commandCodeTools(tools []any) []any {
	var out []any
	for _, raw := range tools {
		t := asMap(raw)
		fn, schema := asMap(t["function"]), any(nil)
		if t["type"] == "function" && fn != nil {
			if schema = fn["parameters"]; !truthy(schema) {
				schema = map[string]any{"type": "object"}
			}
		} else if fn = t; truthy(t["name"]) {
			if schema = t["input_schema"]; !truthy(schema) {
				schema = t["parameters"]
			}
		}
		if !truthy(schema) {
			continue
		}
		tool := map[string]any{"input_schema": schema}
		copyIfSet(tool, fn, "name", "name")
		copyIfSet(tool, fn, "description", "description")
		out = append(out, tool)
	}
	return out
}
