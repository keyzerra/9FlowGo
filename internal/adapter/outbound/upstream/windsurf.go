package upstream

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// Port of 9router open-sse/executors/windsurf.js — Codeium's gRPC-web chat.
//
// Wire protocol: gRPC-web over HTTPS (Content-Type: application/grpc-web+proto).
// Service exa.language_server_pb.LanguageServerService, method GetChatMessage:
// one unary protobuf request, a stream of CompletionChunk frames back, which
// this executor turns into OpenAI chat.completion.chunk SSE.
//
// Auth: the Codeium apiKey (sk-ws-… or Firebase-derived) travels both as a
// Bearer header and inside the protobuf Metadata.api_key field.

func init() { customExecutors[catalog.ExecutorWindsurf] = (*HTTPExecutor).executeWindsurf }

const (
	WindsurfChatURL = "https://server.codeium.com/exa.language_server_pb.LanguageServerService/GetChatMessage"

	windsurfIDEName    = "windsurf"
	windsurfIDEVersion = "3.14.0"
	windsurfExtVersion = "3.14.0"
	windsurfLocale     = "en-US"
)

// windsurfModelAlias maps a catalog model id to the Windsurf wire name
// (MODEL_ALIAS_MAP).
var windsurfModelAlias = map[string]string{
	// Cognition SWE
	"swe-1.6-fast": "swe-1-6-fast",
	"swe-1.6":      "swe-1-6",
	"swe-1.5-fast": "swe-1-5-fast",
	"swe-1.5":      "swe-1-5",
	// Claude Opus 4.7 — effort-tiered
	"claude-opus-4.7-max":    "claude-opus-4-7-max",
	"claude-opus-4.7-xhigh":  "claude-opus-4-7-xhigh",
	"claude-opus-4.7-high":   "claude-opus-4-7-high",
	"claude-opus-4.7-medium": "claude-opus-4-7-medium",
	"claude-opus-4.7-low":    "claude-opus-4-7-low",
	"claude-opus-4.7-review": "opus-4-7-review",
	// Claude Opus/Sonnet 4.6
	"claude-sonnet-4.6-thinking-1m": "claude-sonnet-4-6-thinking-1m",
	"claude-sonnet-4.6-1m":          "claude-sonnet-4-6-1m",
	"claude-sonnet-4.6-thinking":    "claude-sonnet-4-6-thinking",
	"claude-sonnet-4.6":             "claude-sonnet-4-6",
	"claude-opus-4.6-thinking":      "claude-opus-4-6-thinking",
	"claude-opus-4.6":               "claude-opus-4-6",
	// Claude 4.5
	"claude-opus-4.5-thinking":   "MODEL_CLAUDE_4_5_OPUS_THINKING",
	"claude-opus-4.5":            "MODEL_CLAUDE_4_5_OPUS",
	"claude-sonnet-4.5-thinking": "MODEL_PRIVATE_3",
	"claude-sonnet-4.5":          "MODEL_PRIVATE_2",
	"claude-haiku-4.5":           "MODEL_PRIVATE_11",
	// GPT-5.5
	"gpt-5.5-xhigh-fast":  "gpt-5-5-xhigh-priority",
	"gpt-5.5-high-fast":   "gpt-5-5-high-priority",
	"gpt-5.5-medium-fast": "gpt-5-5-medium-priority",
	"gpt-5.5-low-fast":    "gpt-5-5-low-priority",
	"gpt-5.5-none-fast":   "gpt-5-5-none-priority",
	"gpt-5.5-xhigh":       "gpt-5-5-xhigh",
	"gpt-5.5-high":        "gpt-5-5-high",
	"gpt-5.5-medium":      "gpt-5-5-medium",
	"gpt-5.5-low":         "gpt-5-5-low",
	"gpt-5.5-none":        "gpt-5-5-none",
	"gpt-5.5-review":      "gpt-5-5-review",
	"gpt-5.5":             "gpt-5-5-medium",
	// GPT-5.4
	"gpt-5.4-xhigh-fast":  "gpt-5-4-xhigh-priority",
	"gpt-5.4-high-fast":   "gpt-5-4-high-priority",
	"gpt-5.4-medium-fast": "gpt-5-4-medium-priority",
	"gpt-5.4-low-fast":    "gpt-5-4-low-priority",
	"gpt-5.4-none-fast":   "gpt-5-4-none-priority",
	"gpt-5.4-xhigh":       "gpt-5-4-xhigh",
	"gpt-5.4-high":        "gpt-5-4-high",
	"gpt-5.4-medium":      "gpt-5-4-medium",
	"gpt-5.4-low":         "gpt-5-4-low",
	"gpt-5.4-none":        "gpt-5-4-none",
	"gpt-5.4-mini-xhigh":  "gpt-5-4-mini-xhigh",
	"gpt-5.4-mini-high":   "gpt-5-4-mini-high",
	"gpt-5.4-mini-medium": "gpt-5-4-mini-medium",
	"gpt-5.4-mini-low":    "gpt-5-4-mini-low",
	"gpt-5.4":             "gpt-5-4-medium",
	// GPT-5.3 Codex
	"gpt-5.3-codex-xhigh-fast":  "gpt-5-3-codex-xhigh-priority",
	"gpt-5.3-codex-high-fast":   "gpt-5-3-codex-high-priority",
	"gpt-5.3-codex-medium-fast": "gpt-5-3-codex-medium-priority",
	"gpt-5.3-codex-low-fast":    "gpt-5-3-codex-low-priority",
	"gpt-5.3-codex-xhigh":       "gpt-5-3-codex-xhigh",
	"gpt-5.3-codex-high":        "gpt-5-3-codex-high",
	"gpt-5.3-codex-medium":      "gpt-5-3-codex-medium",
	"gpt-5.3-codex-low":         "gpt-5-3-codex-low",
	"gpt-5.3-codex":             "gpt-5-3-codex-medium",
	// GPT-5.2
	"gpt-5.2-xhigh":  "MODEL_GPT_5_2_XHIGH",
	"gpt-5.2-high":   "MODEL_GPT_5_2_HIGH",
	"gpt-5.2-medium": "MODEL_GPT_5_2_MEDIUM",
	"gpt-5.2-low":    "MODEL_GPT_5_2_LOW",
	"gpt-5.2-none":   "MODEL_GPT_5_2_NONE",
	"gpt-5.2":        "MODEL_GPT_5_2_MEDIUM",
	// GPT-5
	"gpt-5": "gpt-5",
	// GPT-4.1 / 4o
	"gpt-4.1":      "MODEL_CHAT_GPT_4_1_2025_04_14",
	"gpt-4.1-mini": "gpt-4.1-mini",
	"gpt-4o":       "MODEL_CHAT_GPT_4O_2024_08_06",
	// Gemini
	"gemini-3.1-pro-high":      "gemini-3-1-pro-high",
	"gemini-3.1-pro-low":       "gemini-3-1-pro-low",
	"gemini-3.1-pro":           "gemini-3-1-pro-high",
	"gemini-3.0-flash-high":    "MODEL_GOOGLE_GEMINI_3_0_FLASH_HIGH",
	"gemini-3.0-flash-medium":  "MODEL_GOOGLE_GEMINI_3_0_FLASH_MEDIUM",
	"gemini-3.0-flash-low":     "MODEL_GOOGLE_GEMINI_3_0_FLASH_LOW",
	"gemini-3.0-flash-minimal": "MODEL_GOOGLE_GEMINI_3_0_FLASH_MINIMAL",
	"gemini-3.0-flash":         "MODEL_GOOGLE_GEMINI_3_0_FLASH_HIGH",
	"gemini-2.5-pro":           "MODEL_GOOGLE_GEMINI_2_5_PRO",
	// Others
	"deepseek-v4": "deepseek-v4",
	"kimi-k2.6":   "kimi-k2-6",
	"kimi-k2.5":   "kimi-k2-5",
	"glm-5.1":     "glm-5-1",
}

// ResolveWindsurfModelID mirrors resolveWsModelId: an unmapped id is sent as is.
func ResolveWindsurfModelID(model string) string {
	if v, ok := windsurfModelAlias[model]; ok {
		return v
	}
	return model
}

// ===================== minimal protobuf encoder =====================

// pbVarint encodes a varint the way encodeVarint does (32-bit values).
func pbVarint(value uint32) []byte {
	var out []byte
	v := value
	for v > 0x7f {
		out = append(out, byte(v&0x7f)|0x80)
		v >>= 7
	}
	return append(out, byte(v&0x7f))
}

// pbField writes one length-delimited (wire type 2) field.
func pbField(fieldNum int, payload []byte) []byte {
	out := pbVarint(uint32(fieldNum<<3) | 2)
	out = append(out, pbVarint(uint32(len(payload)))...)
	return append(out, payload...)
}

func pbString(fieldNum int, value string) []byte {
	return pbField(fieldNum, []byte(value))
}

// WindsurfMessage is one chat turn on the wire (ChatMessage).
type WindsurfMessage struct {
	Role       string
	Content    string
	ToolCallID string
}

// buildWindsurfMetadata mirrors buildMetadata.
func buildWindsurfMetadata(apiKey, sessionID string) []byte {
	var out []byte
	out = append(out, pbString(1, apiKey)...)
	out = append(out, pbString(2, windsurfIDEName)...)
	out = append(out, pbString(3, windsurfIDEVersion)...)
	out = append(out, pbString(4, windsurfExtVersion)...)
	out = append(out, pbString(5, sessionID)...)
	return append(out, pbString(6, windsurfLocale)...)
}

// buildWindsurfChatMessage mirrors buildChatMessage.
func buildWindsurfChatMessage(m WindsurfMessage) []byte {
	out := append(pbString(1, m.Role), pbString(2, m.Content)...)
	if m.ToolCallID != "" {
		out = append(out, pbString(3, m.ToolCallID)...)
	}
	return out
}

// BuildWindsurfChatRequest mirrors buildGetChatMessageRequest. The session and
// cascade ids are random UUIDs in the original; they are parameters here so the
// encoding can be compared with the original's byte for byte.
func BuildWindsurfChatRequest(apiKey, model, sessionID, cascadeID string, messages []WindsurfMessage) []byte {
	out := pbField(1, buildWindsurfMetadata(apiKey, sessionID))
	out = append(out, pbString(2, cascadeID)...)
	out = append(out, pbField(3, pbString(1, model))...) // model_or_alias
	for _, m := range messages {
		out = append(out, pbField(4, buildWindsurfChatMessage(m))...)
	}
	return out
}

// GRPCWebFrame prefixes a payload with the gRPC-web frame header.
func GRPCWebFrame(payload []byte) []byte {
	frame := make([]byte, 5+len(payload))
	frame[0] = 0x00 // no compression
	binary.BigEndian.PutUint32(frame[1:5], uint32(len(payload)))
	copy(frame[5:], payload)
	return frame
}

// ===================== protobuf response decoder =====================

// pbReadVarint mirrors readVarint, including its 32-bit arithmetic.
func pbReadVarint(buf []byte, offset int) (uint32, int) {
	var result uint32
	var shift uint
	for offset < len(buf) {
		b := buf[offset]
		offset++
		result |= uint32(b&0x7f) << shift
		if b&0x80 == 0 {
			break
		}
		shift += 7
	}
	return result, offset
}

// pbStringField mirrors decodeStringField: the first length-delimited field
// with this number, decoded as text.
func pbStringField(buf []byte, targetField int) (string, bool) {
	offset := 0
	for offset < len(buf) {
		var tag uint32
		tag, offset = pbReadVarint(buf, offset)
		fieldNum, wireType := int(tag>>3), tag&0x07
		switch wireType {
		case 2:
			var length uint32
			length, offset = pbReadVarint(buf, offset)
			end := offset + int(length)
			if end > len(buf) || end < offset {
				return "", false
			}
			payload := buf[offset:end]
			offset = end
			if fieldNum == targetField {
				return string(payload), true
			}
		case 0:
			_, offset = pbReadVarint(buf, offset)
		case 1:
			offset += 8
		case 5:
			offset += 4
		default:
			return "", false
		}
	}
	return "", false
}

// windsurfDoneChunk mirrors decodeDoneChunk: DoneChunk.field1 = UsageStats
// {1: prompt_tokens, 2: completion_tokens}.
func windsurfDoneChunk(buf []byte) (int64, int64) {
	offset := 0
	var usage []byte
	for offset < len(buf) {
		var tag uint32
		tag, offset = pbReadVarint(buf, offset)
		fieldNum, wireType := int(tag>>3), tag&0x07
		if wireType == 2 {
			var length uint32
			length, offset = pbReadVarint(buf, offset)
			end := offset + int(length)
			if end > len(buf) || end < offset {
				break
			}
			if fieldNum == 1 {
				usage = buf[offset:end]
			}
			offset = end
		} else if wireType == 0 {
			_, offset = pbReadVarint(buf, offset)
		} else {
			break
		}
	}
	if usage == nil {
		return 0, 0
	}
	var prompt, completion int64
	offset = 0
	for offset < len(usage) {
		var tag uint32
		tag, offset = pbReadVarint(usage, offset)
		fieldNum, wireType := int(tag>>3), tag&0x07
		if wireType == 0 {
			var v uint32
			v, offset = pbReadVarint(usage, offset)
			switch fieldNum {
			case 1:
				prompt = int64(v)
			case 2:
				completion = int64(v)
			}
		} else if wireType == 2 {
			var length uint32
			length, offset = pbReadVarint(usage, offset)
			offset += int(length)
		} else {
			break
		}
	}
	return prompt, completion
}

// WindsurfChunk is one decoded CompletionChunk.
type WindsurfChunk struct {
	Kind       string // content | done | error | unknown
	Text       string
	Prompt     int64
	Completion int64
	Message    string
}

// DecodeWindsurfChunk mirrors decodeCompletionChunk. Field 2 (ToolCallChunk) is
// skipped, as in the original.
func DecodeWindsurfChunk(buf []byte) WindsurfChunk {
	offset := 0
	for offset < len(buf) {
		var tag uint32
		tag, offset = pbReadVarint(buf, offset)
		fieldNum, wireType := int(tag>>3), tag&0x07
		switch wireType {
		case 2:
			var length uint32
			length, offset = pbReadVarint(buf, offset)
			end := offset + int(length)
			if end > len(buf) || end < offset {
				return WindsurfChunk{Kind: "unknown"}
			}
			payload := buf[offset:end]
			offset = end
			switch fieldNum {
			case 1:
				if text, ok := pbStringField(payload, 1); ok {
					return WindsurfChunk{Kind: "content", Text: text}
				}
			case 3:
				p, c := windsurfDoneChunk(payload)
				return WindsurfChunk{Kind: "done", Prompt: p, Completion: c}
			case 4:
				msg, ok := pbStringField(payload, 1)
				if !ok {
					msg = "unknown windsurf error"
				}
				return WindsurfChunk{Kind: "error", Message: msg}
			}
		case 0:
			_, offset = pbReadVarint(buf, offset)
		case 1:
			offset += 8
		case 5:
			offset += 4
		default:
			return WindsurfChunk{Kind: "unknown"}
		}
	}
	return WindsurfChunk{Kind: "unknown"}
}

// ===================== OpenAI messages → Windsurf wire =====================

// windsurfMessages mirrors openAIMessagesToWs: text parts only.
func windsurfMessages(messages []any) []WindsurfMessage {
	out := make([]WindsurfMessage, 0, len(messages))
	for _, raw := range messages {
		m, _ := raw.(map[string]any)
		role := jsString(m["role"])
		if role == "" {
			role = "user"
		}
		content := ""
		switch c := m["content"].(type) {
		case string:
			content = c
		case []any:
			for _, p := range c {
				if part, ok := p.(map[string]any); ok && jsString(part["type"]) == "text" {
					content += jsString(part["text"])
				}
			}
		}
		out = append(out, WindsurfMessage{Role: role, Content: content, ToolCallID: jsString(m["tool_call_id"])})
	}
	return out
}

// ===================== executor =====================

func (e *HTTPExecutor) executeWindsurf(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	var body map[string]any
	if len(call.Body) > 0 {
		if err := json.Unmarshal(call.Body, &body); err != nil {
			return errorResponse(http.StatusBadRequest, "invalid request body"), nil
		}
	}
	msgs, _ := body["messages"].([]any)
	wsMessages := windsurfMessages(msgs)
	if len(wsMessages) == 0 {
		wsMessages = append(wsMessages, WindsurfMessage{Role: "user"})
	}
	model := ResolveWindsurfModelID(call.Model)
	payload := BuildWindsurfChatRequest(call.Secret, model, randomUUID(), randomUUID(), wsMessages)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, WindsurfChatURL, bytes.NewReader(GRPCWebFrame(payload)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/grpc-web+proto")
	req.Header.Set("Accept", "application/grpc-web+proto")
	if call.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+call.Secret)
	}
	req.Header.Set("User-Agent", "windsurf/"+windsurfIDEVersion)
	req.Header.Set("X-Grpc-Web", "1")
	for k, v := range call.Headers {
		req.Header.Set(k, v)
	}
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return errorResponse(http.StatusBadGateway, err.Error()), nil
	}
	if resp.StatusCode != http.StatusOK {
		return upstreamResponse(resp), nil
	}
	return &port.UpstreamResponse{Status: http.StatusOK, ContentType: "text/event-stream",
		Body: windsurfSSE(resp.Body, call.Model, e.now())}, nil
}

var windsurfGRPCStatus = regexp.MustCompile(`(?i)grpc-status:\s*(\d+)`)
var windsurfGRPCMessage = regexp.MustCompile(`(?i)grpc-message:\s*(.+)`)

// The chunk payloads are structs rather than maps so the field order on the
// wire is the original's (Go sorts map keys, JavaScript keeps insertion order).

type windsurfDelta struct {
	Role    string  `json:"role,omitempty"`
	Content *string `json:"content,omitempty"`
}

type windsurfChoice struct {
	Index        int           `json:"index"`
	Delta        windsurfDelta `json:"delta"`
	FinishReason *string       `json:"finish_reason"`
}

type windsurfUsage struct {
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	TotalTokens      int64 `json:"total_tokens"`
}

type windsurfSSEChunk struct {
	ID      string           `json:"id"`
	Object  string           `json:"object"`
	Created int64            `json:"created"`
	Model   string           `json:"model"`
	Choices []windsurfChoice `json:"choices"`
	Usage   *windsurfUsage   `json:"usage,omitempty"`
}

type windsurfErrBody struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    string `json:"code,omitempty"`
}

type windsurfErrChunk struct {
	Error windsurfErrBody `json:"error"`
}

func windsurfData(v any) []byte {
	b, _ := json.Marshal(v)
	return append(append([]byte("data: "), b...), '\n', '\n')
}

// windsurfSSE mirrors transformToSSE: gRPC-web frames in, OpenAI chunks out.
func windsurfSSE(upstream io.ReadCloser, model string, now time.Time) io.ReadCloser {
	responseID := fmt.Sprintf("chatcmpl-ws-%d", now.UnixMilli())
	created := now.Unix()
	pr, pw := io.Pipe()
	go func() {
		defer upstream.Close()
		chunk := func(delta windsurfDelta) []byte {
			return windsurfData(windsurfSSEChunk{ID: responseID, Object: "chat.completion.chunk",
				Created: created, Model: model,
				Choices: []windsurfChoice{{Index: 0, Delta: delta}}})
		}
		empty := ""
		write := func(b []byte) bool { _, err := pw.Write(b); return err == nil }

		var (
			roleEmitted bool
			totalText   string
			prompt      int64
			completion  int64
			hadError    string
		)
		handleFrame := func(flag byte, payload []byte) {
			if flag == 0x80 {
				// Trailer frame: grpc-status / grpc-message.
				trailer := string(payload)
				if m := windsurfGRPCStatus.FindStringSubmatch(trailer); m != nil && m[1] != "0" {
					if mm := windsurfGRPCMessage.FindStringSubmatch(trailer); mm != nil {
						text := strings.TrimSpace(mm[1])
						if dec, err := url.PathUnescape(text); err == nil {
							text = dec // decodeURIComponent
						}
						hadError = text
					} else {
						hadError = "gRPC status " + m[1]
					}
				}
				return
			}
			if flag != 0x00 {
				return
			}
			c := DecodeWindsurfChunk(payload)
			switch {
			case c.Kind == "content" && c.Text != "":
				totalText += c.Text
				if !roleEmitted {
					write(chunk(windsurfDelta{Role: "assistant", Content: &empty}))
					roleEmitted = true
				}
				write(chunk(windsurfDelta{Content: &c.Text}))
			case c.Kind == "done":
				prompt, completion = c.Prompt, c.Completion
			case c.Kind == "error":
				hadError = c.Message
			}
		}

		pending := []byte{}
		drain := func() {
			offset := 0
			for offset+5 <= len(pending) {
				flag := pending[offset]
				length := int32(binary.BigEndian.Uint32(pending[offset+1 : offset+5]))
				if length < 0 || offset+5+int(length) > len(pending) {
					break
				}
				handleFrame(flag, pending[offset+5:offset+5+int(length)])
				offset += 5 + int(length)
			}
			if offset > 0 {
				pending = pending[offset:]
			}
		}
		buf := make([]byte, 32<<10)
		for {
			n, err := upstream.Read(buf)
			if n > 0 {
				pending = append(pending, buf[:n]...)
				drain()
			}
			if err != nil {
				if err != io.EOF {
					write(windsurfData(windsurfErrChunk{windsurfErrBody{
						Message: "Windsurf stream error: " + err.Error(), Type: "windsurf_error"}}))
					write([]byte("data: [DONE]\n\n"))
					pw.Close()
					return
				}
				break
			}
		}
		drain()

		if hadError != "" {
			write(windsurfData(windsurfErrChunk{windsurfErrBody{
				Message: hadError, Type: "windsurf_error", Code: "upstream_error"}}))
			write([]byte("data: [DONE]\n\n"))
			pw.Close()
			return
		}
		// Unary fallback: nothing streamed but text decoded.
		if !roleEmitted && totalText != "" {
			write(chunk(windsurfDelta{Role: "assistant", Content: &empty}))
			write(chunk(windsurfDelta{Content: &totalText}))
		}
		stop := "stop"
		finish := windsurfSSEChunk{ID: responseID, Object: "chat.completion.chunk", Created: created,
			Model: model, Choices: []windsurfChoice{{Index: 0, FinishReason: &stop}}}
		if prompt > 0 || completion > 0 {
			finish.Usage = &windsurfUsage{PromptTokens: prompt, CompletionTokens: completion,
				TotalTokens: prompt + completion}
		}
		write(windsurfData(finish))
		write([]byte("data: [DONE]\n\n"))
		pw.Close()
	}()
	return pr
}
