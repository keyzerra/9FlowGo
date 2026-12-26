package translator

import (
	"encoding/json"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Port of 9router open-sse/translator/request/openai-to-cursor.js.
//
// Cursor can loop when tool output arrives as protobuf tool_results with a
// partial schema match, so the original represents every tool result as an XML
// block inside a user message instead, and the port keeps that: the structured
// tool_results path in cursor_proto.go stays unused by this translator.

// cursorDefaultMinTokens is DEFAULT_MIN_TOKENS from open-sse/config/runtimeConfig.js.
const cursorDefaultMinTokens = 32000

// cursorExtractContent mirrors extractContent: a string as is, an array reduced
// to the text parts, anything else empty.
func cursorExtractContent(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var b strings.Builder
		for _, raw := range c {
			part, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if part["type"] != "text" {
				continue
			}
			if text, ok := part["text"].(string); ok {
				b.WriteString(text)
			}
		}
		return b.String()
	}
	return ""
}

// cursorSanitizeToolResult mirrors sanitizeToolResultText: the control
// characters the backend rejects are dropped.
func cursorSanitizeToolResult(text string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r <= 0x08, r == 0x0b, r == 0x0c, r >= 0x0e && r <= 0x1f, r == 0x7f:
			return -1
		}
		return r
	}, text)
}

// cursorEscapeXML mirrors escapeXml: only &, < and > are escaped.
func cursorEscapeXML(text string) string {
	text = strings.ReplaceAll(text, "&", "&amp;")
	text = strings.ReplaceAll(text, "<", "&lt;")
	return strings.ReplaceAll(text, ">", "&gt;")
}

// cursorToolResultBlock mirrors buildToolResultBlock.
func cursorToolResultBlock(toolName, toolCallID, resultText string) string {
	if toolName == "" {
		toolName = "tool"
	}
	return strings.Join([]string{
		"<tool_result>",
		"<tool_name>" + cursorEscapeXML(toolName) + "</tool_name>",
		"<tool_call_id>" + cursorEscapeXML(toolCallID) + "</tool_call_id>",
		"<result>" + cursorEscapeXML(cursorSanitizeToolResult(resultText)) + "</result>",
		"</tool_result>",
	}, "\n")
}

// cursorNormalizeToolCallID mirrors normalizeToolCallId: Cursor packs a model
// call id behind a newline, and the bare id is the lookup key.
func cursorNormalizeToolCallID(id string) string {
	return strings.SplitN(id, "\n", 2)[0]
}

// CursorMessage is one message of the translated conversation. The field order
// is the original's object literal order, which the protobuf encoder and the
// JSON comparison both depend on.
type CursorMessage struct {
	Role      string           `json:"role"`
	Content   string           `json:"content"`
	ToolCalls []map[string]any `json:"tool_calls,omitempty"`
}

// cursorConvertMessages mirrors convertMessages.
func cursorConvertMessages(messages []any) []CursorMessage {
	result := []CursorMessage{}

	// tool_call_id → tool name, collected from the assistant turns first so a
	// later tool message can name the tool it answers.
	toolNames := map[string]string{}
	remember := func(toolCallID, toolName string) {
		if toolCallID == "" {
			return
		}
		if toolName == "" {
			toolName = "tool"
		}
		toolNames[toolCallID] = toolName
		if normalized := cursorNormalizeToolCallID(toolCallID); normalized != toolCallID {
			toolNames[normalized] = toolName
		}
	}
	for _, raw := range messages {
		msg, _ := raw.(map[string]any)
		if msg == nil || tsString(msg["role"]) != "assistant" {
			continue
		}
		if calls, ok := msg["tool_calls"].([]any); ok {
			for _, c := range calls {
				tc, _ := c.(map[string]any)
				fn, _ := tc["function"].(map[string]any)
				name := tsString(fn["name"])
				if name == "" {
					name = "tool"
				}
				remember(tsString(tc["id"]), name)
			}
		}
		if parts, ok := msg["content"].([]any); ok {
			for _, p := range parts {
				part, _ := p.(map[string]any)
				if part == nil || part["type"] != "tool_use" {
					continue
				}
				name := tsString(part["name"])
				if name == "" {
					name = "tool"
				}
				remember(tsString(part["id"]), name)
			}
		}
	}

	for _, raw := range messages {
		msg, _ := raw.(map[string]any)
		if msg == nil {
			continue
		}
		role := tsString(msg["role"])

		if role == "system" {
			result = append(result, CursorMessage{Role: "user",
				Content: "[System Instructions]\n" + cursorExtractContent(msg["content"])})
			continue
		}

		if role == "tool" {
			toolCallID := tsString(msg["tool_call_id"])
			toolName := tsString(msg["name"])
			if toolName == "" {
				toolName = toolNames[toolCallID]
			}
			if toolName == "" {
				toolName = "tool"
			}
			result = append(result, CursorMessage{Role: "user",
				Content: cursorToolResultBlock(toolName, toolCallID, cursorExtractContent(msg["content"]))})
			continue
		}

		if role != "user" && role != "assistant" {
			continue
		}

		// A user message with block content: text blocks and Claude tool results.
		if blocks, ok := msg["content"].([]any); ok && role == "user" {
			var parts []string
			for _, b := range blocks {
				block, _ := b.(map[string]any)
				if block == nil {
					continue
				}
				switch block["type"] {
				case "text":
					if text, ok := block["text"].(string); ok {
						parts = append(parts, text)
					}
				case "tool_result":
					toolCallID := tsString(block["tool_use_id"])
					toolName := toolNames[toolCallID]
					if toolName == "" {
						toolName = toolNames[cursorNormalizeToolCallID(toolCallID)]
					}
					if toolName == "" {
						toolName = "tool"
					}
					parts = append(parts, cursorToolResultBlock(toolName, toolCallID, cursorExtractContent(block["content"])))
				}
			}
			var kept []string
			for _, p := range parts {
				if p != "" {
					kept = append(kept, p)
				}
			}
			if joined := strings.Join(kept, "\n"); joined != "" {
				result = append(result, CursorMessage{Role: "user", Content: joined})
			}
			continue
		}

		content := cursorExtractContent(msg["content"])

		if calls, ok := msg["tool_calls"].([]any); ok && role == "assistant" && len(calls) > 0 {
			out := make([]map[string]any, 0, len(calls))
			for _, c := range calls {
				tc, _ := c.(map[string]any)
				// `index` is stripped: it belongs to the streaming delta, not a
				// finished tool call.
				rest := map[string]any{}
				for k, v := range tc {
					if k != "index" {
						rest[k] = v
					}
				}
				out = append(out, rest)
			}
			result = append(result, CursorMessage{Role: "assistant", Content: content, ToolCalls: out})
			continue
		}

		if blocks, ok := msg["content"].([]any); ok && role == "assistant" {
			extracted := []map[string]any{}
			for _, b := range blocks {
				block, _ := b.(map[string]any)
				if block == nil || block["type"] != "tool_use" {
					continue
				}
				id := tsString(block["id"])
				if id == "" {
					continue
				}
				name := tsString(block["name"])
				if name == "" {
					name = "tool"
				}
				input := block["input"]
				if input == nil {
					input = map[string]any{}
				}
				extracted = append(extracted, map[string]any{
					"id": id, "type": "function",
					"function": map[string]any{"name": name, "arguments": tsJSONStringify(input)},
				})
			}
			if len(extracted) > 0 {
				result = append(result, CursorMessage{Role: "assistant", Content: content, ToolCalls: extracted})
			} else if content != "" {
				result = append(result, CursorMessage{Role: "assistant", Content: content})
			}
			continue
		}

		if content != "" {
			result = append(result, CursorMessage{Role: role, Content: content})
		}
	}

	return result
}

// cursorDroppedRequestFields are the OpenAI/Anthropic-only keys the original
// destructures away before forwarding the rest.
var cursorDroppedRequestFields = []string{"user", "metadata", "tool_choice", "stream_options", "system"}

// OpenAIToCursorRequest mirrors openaiToCursorRequest: the rest of the body is
// forwarded, messages are rewritten and max_tokens is pinned.
func OpenAIToCursorRequest(body map[string]any) map[string]any {
	messages, _ := body["messages"].([]any)
	out := map[string]any{}
	for k, v := range body {
		out[k] = v
	}
	for _, key := range cursorDroppedRequestFields {
		delete(out, key)
	}
	converted := cursorConvertMessages(messages)
	asAny := make([]any, 0, len(converted))
	for _, m := range converted {
		asAny = append(asAny, m)
	}
	out["messages"] = asAny
	out["max_tokens"] = cursorDefaultMinTokens
	return out
}

// tsString reads a JSON string member, as JavaScript's `x || ""` would.
func tsString(v any) string {
	s, _ := v.(string)
	return s
}

// tsJSONStringify marshals like JSON.stringify (no HTML escaping, no newline).
func tsJSONStringify(v any) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return ""
	}
	return strings.TrimRight(b.String(), "\n")
}

// toCursor builds the Cursor request: the client body is routed through the
// OpenAI pivot first (a Claude or Responses client is converted), then run
// through openaiToCursorRequest. A Cursor-native body is used as is.
func toCursor(from shared.Format, model string, body map[string]any, stream bool) (map[string]any, error) {
	pivot := body
	if from != shared.FormatOpenAI && from != shared.FormatCursor {
		if from == shared.FormatAntigravity {
			var err error
			pivot, err = antigravityToOpenAIRequest(model, body, stream)
			if err != nil {
				return nil, err
			}
		} else if from != shared.FormatOpenAI {
			pivot = reqToOpenAI[from](model, body, stream)
		}
	}
	out := OpenAIToCursorRequest(pivot)
	out["model"] = model
	return out, nil
}
