package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func newStringReadCloser(s string) io.ReadCloser {
	return io.NopCloser(strings.NewReader(s))
}

// bypass intercepts certain Claude CLI patterns and returns a fake response
// without calling the upstream provider. Port of bypassHandler.js.

const defaultBypassText = "CLI Command Execution: Clear Terminal"

var skipPatterns = []string{
	"Please write a 5-10 word title for the following conversation:",
}

func (s *ChatService) checkBypass(cmd ChatCommand, ccFilterNaming bool) *ChatResult {
	if !strings.Contains(cmd.UserAgent, "claude-cli") {
		return nil
	}
	msgs, _ := cmd.Body["messages"].([]any)
	if len(msgs) == 0 {
		return nil
	}

	var shouldBypass, namingBypass bool

	// Pattern 1: Title extraction (last assistant message = "{")
	last := obj(msgs[len(msgs)-1])
	if str(last, "role") == "assistant" {
		content, _ := last["content"].([]any)
		if len(content) > 0 {
			first := obj(content[0])
			if str(first, "text") == "{" {
				shouldBypass = true
			}
		}
	}

	// Pattern 2: Warmup
	if !shouldBypass {
		if extractText(msgs[0]) == "Warmup" {
			shouldBypass = true
		}
	}

	// Pattern 3: Count (single user message)
	if !shouldBypass && len(msgs) == 1 {
		first := obj(msgs[0])
		if str(first, "role") == "user" && extractText(msgs[0]) == "count" {
			shouldBypass = true
		}
	}

	// Pattern 4: Skip patterns
	if !shouldBypass && len(skipPatterns) > 0 {
		var userText strings.Builder
		for _, m := range msgs {
			mo := obj(m)
			if str(mo, "role") == "user" {
				userText.WriteString(extractText(m))
				userText.WriteByte(' ')
			}
		}
		ut := userText.String()
		for _, p := range skipPatterns {
			if strings.Contains(ut, p) {
				shouldBypass = true
				break
			}
		}
	}

	// Pattern 5: CC naming request (isNewTopic in system prompt)
	if !shouldBypass && ccFilterNaming {
		systemText := extractSystemText(msgs, cmd.Body)
		if strings.Contains(systemText, "isNewTopic") {
			shouldBypass = true
			namingBypass = true
		}
	}

	if !shouldBypass {
		return nil
	}

	sourceFormat := cmd.SourceFormat
	model, _ := cmd.Body["model"].(string)
	stream := cmd.Body["stream"] != false

	text := defaultBypassText
	if namingBypass {
		userText := ""
		for _, m := range msgs {
			mo := obj(m)
			if str(mo, "role") == "user" {
				userText = extractText(m)
				break
			}
		}
		words := strings.Fields(strings.TrimSpace(userText))
		if len(words) > 3 {
			words = words[:3]
		}
		title := strings.Join(words, " ")
		b, _ := json.Marshal(map[string]any{"isNewTopic": true, "title": title})
		text = string(b)
	}

	if stream {
		return s.bypassStreamResponse(sourceFormat, model, text)
	}
	return s.bypassJSONResponse(sourceFormat, model, text)
}

func (s *ChatService) bypassJSONResponse(format shared.Format, model, text string) *ChatResult {
	resp := openaiBypassResponse(model, text)
	if format != shared.FormatOpenAI && s.d.Translator != nil {
		raw, _ := json.Marshal(resp)
		if out, _, err := s.d.Translator.TranslateResponse(shared.FormatOpenAI, format, model, raw); err == nil {
			return &ChatResult{Status: http.StatusOK, JSON: out}
		}
	}
	var out any = resp
	if format == shared.FormatClaude {
		out = claudeBypassResponse(model, text)
	}
	b, _ := json.Marshal(out)
	return &ChatResult{Status: http.StatusOK, JSON: b}
}

func (s *ChatService) bypassStreamResponse(format shared.Format, model, text string) *ChatResult {
	var sb strings.Builder
	if format != shared.FormatOpenAI && s.d.Translator != nil {
		tr := s.d.Translator.NewStreamTranslator(shared.FormatOpenAI, format, model)
		id := fmt.Sprintf("chatcmpl-%d", time.Now().UnixMilli())
		ts := time.Now().Unix()
		chunks := []map[string]any{
			{"id": id, "object": "chat.completion.chunk", "created": ts, "model": model,
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": text}, "finish_reason": nil}}},
			{"id": id, "object": "chat.completion.chunk", "created": ts, "model": model,
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
				"usage":   map[string]any{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}},
		}
		for _, c := range chunks {
			ev := port.SSEEvent{}
			b, _ := json.Marshal(c)
			ev.Data = string(b)
			if out, err := tr.Event(ev); err == nil {
				sb.Write(out)
			}
		}
		sb.Write(tr.Finish())
		sb.WriteString("data: [DONE]\n\n")
		return &ChatResult{Status: http.StatusOK, Stream: newStringReadCloser(sb.String())}
	}
	var chunks []string
	if format == shared.FormatClaude {
		chunks = claudeBypassStream(model, text)
	} else {
		chunks = openaiBypassStream(model, text)
	}
	for _, c := range chunks {
		sb.WriteString(c)
	}
	sb.WriteString("data: [DONE]\n\n")
	return &ChatResult{
		Status: http.StatusOK,
		Stream: newStringReadCloser(sb.String()),
	}
}

func openaiBypassResponse(model, text string) map[string]any {
	id := fmt.Sprintf("chatcmpl-%d", time.Now().UnixMilli())
	return map[string]any{
		"id": id, "object": "chat.completion",
		"created": time.Now().Unix(), "model": model,
		"choices": []any{map[string]any{
			"index":         0,
			"message":       map[string]any{"role": "assistant", "content": text},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
	}
}

func openaiBypassStream(model, text string) []string {
	id := fmt.Sprintf("chatcmpl-%d", time.Now().UnixMilli())
	ts := time.Now().Unix()
	c1, _ := json.Marshal(map[string]any{
		"id": id, "object": "chat.completion.chunk", "created": ts, "model": model,
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": text}, "finish_reason": nil}},
	})
	c2, _ := json.Marshal(map[string]any{
		"id": id, "object": "chat.completion.chunk", "created": ts, "model": model,
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
		"usage":   map[string]any{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
	})
	return []string{
		"data: " + string(c1) + "\n\n",
		"data: " + string(c2) + "\n\n",
	}
}

func claudeBypassResponse(model, text string) map[string]any {
	id := fmt.Sprintf("msg_%d", time.Now().UnixMilli())
	return map[string]any{
		"id": id, "type": "message", "role": "assistant", "model": model,
		"content":       []any{map[string]any{"type": "text", "text": text}},
		"stop_reason":   "end_turn",
		"stop_sequence": nil,
		"usage":         map[string]any{"input_tokens": 1, "output_tokens": 1},
	}
}

func claudeBypassStream(model, text string) []string {
	id := fmt.Sprintf("msg_%d", time.Now().UnixMilli())
	msgStart, _ := json.Marshal(map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id": id, "type": "message", "role": "assistant", "model": model,
			"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
			"usage": map[string]any{"input_tokens": 1, "output_tokens": 0},
		},
	})
	blockStart, _ := json.Marshal(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}})
	delta, _ := json.Marshal(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": text}})
	blockStop, _ := json.Marshal(map[string]any{"type": "content_block_stop", "index": 0})
	msgDelta, _ := json.Marshal(map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "end_turn", "stop_sequence": nil}, "usage": map[string]any{"output_tokens": 1}})
	msgStop, _ := json.Marshal(map[string]any{"type": "message_stop"})
	return []string{
		"event: message_start\ndata: " + string(msgStart) + "\n\n",
		"event: content_block_start\ndata: " + string(blockStart) + "\n\n",
		"event: content_block_delta\ndata: " + string(delta) + "\n\n",
		"event: content_block_stop\ndata: " + string(blockStop) + "\n\n",
		"event: message_delta\ndata: " + string(msgDelta) + "\n\n",
		"event: message_stop\ndata: " + string(msgStop) + "\n\n",
	}
}

// extractText gets the joined text from a message's content.
func extractText(msg any) string {
	m := obj(msg)
	switch c := m["content"].(type) {
	case string:
		return c
	case []any:
		var sb strings.Builder
		for _, item := range c {
			if o := obj(item); str(o, "type") == "text" {
				if sb.Len() > 0 {
					sb.WriteByte(' ')
				}
				sb.WriteString(str(o, "text"))
			}
		}
		return sb.String()
	}
	return ""
}

// extractSystemText gets system text from both messages array and body.system.
func extractSystemText(msgs []any, body map[string]any) string {
	for _, m := range msgs {
		mo := obj(m)
		if str(mo, "role") == "system" {
			return extractText(m)
		}
	}
	switch s := body["system"].(type) {
	case string:
		return s
	case []any:
		var sb strings.Builder
		for _, item := range s {
			if o := obj(item); str(o, "type") == "text" {
				sb.WriteString(str(o, "text"))
				sb.WriteByte(' ')
			}
		}
		return sb.String()
	}
	return ""
}

// obj/str helpers — reuse from elsewhere if available, defined locally for
// self-contained compilation.
func obj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}
