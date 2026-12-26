package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// forcedSSEToJSON mirrors handleForcedSSEToJson (9router
// open-sse/handlers/chatCore/sseToJsonHandler.js): the provider streamed
// although the client asked for JSON (Copilot /v1/messages, Codex, Kiro, ...).
// The upstream SSE (in format from) is first normalized to OpenAI chunks, then
// aggregated with parseSSEToOpenAIResponse and returned as an OpenAI
// chat.completion body the caller translates to the client format.
func forcedSSEToJSON(tr port.Translator, from shared.Format, model string, raw []byte) ([]byte, *failure) {
	sse := raw
	if from != shared.FormatOpenAI {
		st := tr.NewStreamTranslator(from, shared.FormatOpenAI, model)
		var buf bytes.Buffer
		err := readSSE(bytes.NewReader(raw), func(ev port.SSEEvent) error {
			out, err := st.Event(ev)
			buf.Write(out)
			return err
		})
		if err != nil {
			return nil, &failure{status: http.StatusBadGateway, message: "Failed to convert streaming response to JSON"}
		}
		buf.Write(st.Finish())
		sse = buf.Bytes()
	}
	parsed := ParseSSEToOpenAIResponse(sse, model)
	if parsed == nil {
		return nil, &failure{status: http.StatusBadGateway, message: "Invalid SSE response for non-streaming request"}
	}
	if e, ok := parsed["error"].(map[string]any); ok {
		status := http.StatusBadGateway
		if s, ok := e["status"].(float64); ok && s >= 400 && s <= 599 {
			status = int(s)
		}
		msg, _ := e["message"].(string)
		if msg == "" {
			msg = "Upstream SSE stream failed"
		}
		return nil, &failure{status: status, message: msg}
	}
	// Keep reasoning_content only when content is empty (thinking-only answers).
	for _, c := range asSlice(parsed["choices"]) {
		if m := asMap(asMap(c)["message"]); m != nil {
			if rc, _ := m["reasoning_content"].(string); rc != "" {
				if s, _ := m["content"].(string); s != "" {
					delete(m, "reasoning_content")
				}
			}
		}
	}
	b, err := json.Marshal(parsed)
	if err != nil {
		return nil, &failure{status: http.StatusBadGateway, message: "Failed to convert streaming response to JSON"}
	}
	return b, nil
}

// ParseSSEToOpenAIResponse mirrors parseSSEToOpenAIResponse: fold OpenAI chat
// SSE chunks into one chat.completion. Returns nil when no chunk was seen and
// {error} when the stream carried an error chunk.
func ParseSSEToOpenAIResponse(raw []byte, fallbackModel string) map[string]any {
	var chunks []map[string]any
	var streamErr any
	for _, line := range strings.Split(string(raw), "\n") {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, "data:") {
			continue
		}
		payload := strings.TrimSpace(t[5:])
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var c map[string]any
		if json.Unmarshal([]byte(payload), &c) != nil {
			continue
		}
		if e, ok := c["error"]; ok && e != nil {
			streamErr = e
		} else {
			chunks = append(chunks, c)
		}
	}
	if streamErr != nil {
		return map[string]any{"error": streamErr}
	}
	if len(chunks) == 0 {
		return nil
	}
	type tc struct {
		id, name, args string
	}
	var content, reasoning strings.Builder
	tools := map[int]*tc{}
	finish := any("stop")
	var usage any
	for _, c := range chunks {
		choices := asSlice(c["choices"])
		var choice, delta map[string]any
		if len(choices) > 0 {
			choice = asMap(choices[0])
			delta = asMap(choice["delta"])
		}
		if s, ok := delta["content"].(string); ok {
			content.WriteString(s)
		}
		reasoning.WriteString(extractReasoningText(delta))
		if fr, ok := choice["finish_reason"]; ok && fr != nil && fr != "" {
			finish = fr
		}
		if u, ok := c["usage"].(map[string]any); ok {
			usage = u
		}
		for _, t := range asSlice(delta["tool_calls"]) {
			tm := asMap(t)
			idx := 0
			if f, ok := tm["index"].(float64); ok {
				idx = int(f)
			}
			cur := tools[idx]
			if cur == nil {
				cur = &tc{}
				tools[idx] = cur
			}
			if id, _ := tm["id"].(string); id != "" {
				cur.id = id
			}
			fn := asMap(tm["function"])
			if n, _ := fn["name"].(string); n != "" {
				cur.name += n
			}
			if a, _ := fn["arguments"].(string); a != "" {
				cur.args += a
			}
		}
	}
	msg := map[string]any{"role": "assistant"}
	switch {
	case content.Len() > 0:
		msg["content"] = content.String()
	case len(tools) > 0:
		msg["content"] = nil
	default:
		msg["content"] = ""
	}
	if reasoning.Len() > 0 {
		msg["reasoning_content"] = reasoning.String()
	}
	if len(tools) > 0 {
		idxs := make([]int, 0, len(tools))
		for i := range tools {
			idxs = append(idxs, i)
		}
		sort.Ints(idxs)
		calls := make([]any, 0, len(idxs))
		for _, i := range idxs {
			t := tools[i]
			calls = append(calls, map[string]any{"id": t.id, "type": "function",
				"function": map[string]any{"name": t.name, "arguments": t.args}})
		}
		msg["tool_calls"] = calls
	}
	first := chunks[0]
	id, _ := first["id"].(string)
	if id == "" {
		id = fmt.Sprintf("chatcmpl-%d", time.Now().UnixMilli())
	}
	created := first["created"]
	if created == nil {
		created = time.Now().Unix()
	}
	model, _ := first["model"].(string)
	if model == "" {
		model = fallbackModel
	}
	if model == "" {
		model = "unknown"
	}
	out := map[string]any{"id": id, "object": "chat.completion", "created": created, "model": model,
		"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": finish}}}
	if usage != nil {
		out["usage"] = usage
	}
	return out
}

// extractReasoningText mirrors translator/concerns/reasoning.js.
func extractReasoningText(delta map[string]any) string {
	if delta == nil {
		return ""
	}
	if s, _ := delta["reasoning_content"].(string); s != "" {
		return s
	}
	if s, _ := delta["reasoning"].(string); s != "" {
		return s
	}
	if d, ok := delta["reasoning_details"].([]any); ok {
		var b strings.Builder
		for _, x := range d {
			if s, ok := x.(string); ok {
				b.WriteString(s)
				continue
			}
			m := asMap(x)
			if s, _ := m["text"].(string); s != "" {
				b.WriteString(s)
			} else if s, _ := m["content"].(string); s != "" {
				b.WriteString(s)
			}
		}
		return b.String()
	}
	if parts, ok := delta["content"].([]any); ok {
		var b strings.Builder
		for _, p := range parts {
			pm := asMap(p)
			if pm["type"] != "thinking" {
				continue
			}
			switch t := pm["thinking"].(type) {
			case string:
				b.WriteString(t)
			case []any:
				for _, x := range t {
					if s, _ := asMap(x)["text"].(string); s != "" {
						b.WriteString(s)
					}
				}
			}
		}
		return b.String()
	}
	return ""
}

// responsesSSEToJSON mirrors convertResponsesStreamToJson (9router
// open-sse/transformer/streamToJsonConverter.js): fold a Responses SSE stream
// into the final response object, output items in index order.
func responsesSSEToJSON(raw []byte) []byte {
	items := map[int]any{}
	maxIndex := -1
	now := time.Now()
	out := map[string]any{"id": "", "object": "response", "created_at": now.Unix(), "status": "in_progress"}
	usage := map[string]any{"input_tokens": 0, "output_tokens": 0, "total_tokens": 0}
	_ = readSSE(bytes.NewReader(raw), func(ev port.SSEEvent) error {
		var v map[string]any
		if ev.Data == "[DONE]" || json.Unmarshal([]byte(ev.Data), &v) != nil {
			return nil
		}
		typ := ev.Event
		if typ == "" {
			typ, _ = v["type"].(string)
		}
		resp := asMap(v["response"])
		switch typ {
		case "response.created":
			if id, _ := resp["id"].(string); id != "" {
				out["id"] = id
			}
			if c, _ := resp["created_at"].(float64); c != 0 {
				out["created_at"] = c
			}
		case "response.output_item.done":
			f, _ := v["output_index"].(float64)
			if i := int(f); i >= 0 && i < 4096 {
				items[i] = v["item"]
				maxIndex = max(maxIndex, i)
			}
		case "response.completed", "response.done":
			out["status"] = "completed"
			if u := asMap(resp["usage"]); u != nil {
				usage = u
			}
		case "response.failed":
			out["status"] = "failed"
		}
		return nil
	})
	if out["id"] == "" {
		out["id"] = fmt.Sprintf("resp_%d", now.UnixMilli())
	}
	output := make([]any, 0, maxIndex+1)
	for i := 0; i <= maxIndex; i++ {
		if items[i] == nil {
			output = append(output, map[string]any{"type": "message", "content": []any{}, "role": "assistant"})
			continue
		}
		output = append(output, items[i])
	}
	out["output"], out["usage"] = output, usage
	b, _ := json.Marshal(out)
	return b
}
