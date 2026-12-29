// Package translator is the anti-corruption layer between API dialects.
//
// It pivots through the OpenAI Chat Completions format: every format knows how
// to convert to and from OpenAI, and a pair without a direct route goes
// from → openai → to. Supported formats: openai, claude, openai-responses, gemini,
// antigravity, kiro.
package translator

import (
	"encoding/json"
	"fmt"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

// DefaultMaxTokens is used when a request without max_tokens goes to Claude,
// which requires the field.
const DefaultMaxTokens = 8192

// Translator implements port.Translator.
type Translator struct{}

func New() *Translator { return &Translator{} }

var _ port.Translator = (*Translator)(nil)

type (
	reqFn       func(model string, body map[string]any, stream bool) map[string]any
	respFn      func(v map[string]any, model string) map[string]any
	usageFn     func(v map[string]any) usage.TokenUsage
	streamMaker func(model string) port.StreamTranslator
)

// Conversions to the OpenAI pivot.
var reqToOpenAI = map[shared.Format]reqFn{
	shared.FormatClaude:          claudeToOpenAIRequest,
	shared.FormatOpenAIResponses: responsesToOpenAIRequest,
	shared.FormatGemini:          geminiToOpenAIRequest,
}

// Conversions from the OpenAI pivot.
var reqFromOpenAI = map[shared.Format]reqFn{
	shared.FormatClaude:          openAIToClaudeRequest,
	shared.FormatOpenAIResponses: openAIToResponsesRequest,
	shared.FormatGemini:          openAIToGeminiRequest,
}

// respToOpenAI converts a provider response (in its format) to OpenAI.
var respToOpenAI = map[shared.Format]respFn{
	shared.FormatClaude:          claudeToOpenAIResponse,
	shared.FormatOpenAIResponses: responsesToOpenAIResponse,
	shared.FormatGemini:          geminiToOpenAIResponse,
	shared.FormatAntigravity: func(v map[string]any, m string) map[string]any {
		return geminiToOpenAIResponse(unwrapEnvelope(v), m)
	},
	shared.FormatKiro:   kiroToOpenAIResponse,
	shared.FormatCursor: func(v map[string]any, _ string) map[string]any { return v },
}

// respFromOpenAI converts an OpenAI response to the client's format.
var respFromOpenAI = map[shared.Format]respFn{
	shared.FormatClaude:          openAIToClaudeResponse,
	shared.FormatOpenAIResponses: openAIToResponsesResponse,
	shared.FormatGemini:          openAIToGeminiResponse,
	shared.FormatAntigravity: func(v map[string]any, m string) map[string]any {
		return map[string]any{"response": openAIToGeminiResponse(v, m)}
	},
	shared.FormatKiro:   openAIToKiroResponse,
	shared.FormatCursor: func(v map[string]any, _ string) map[string]any { return v },
}

var usageOf = map[shared.Format]usageFn{
	shared.FormatOpenAI:          openAIUsage,
	shared.FormatClaude:          func(v map[string]any) usage.TokenUsage { return claudeUsage(asMap(v["usage"])) },
	shared.FormatOpenAIResponses: func(v map[string]any) usage.TokenUsage { return responsesUsage(asMap(v["usage"])) },
	shared.FormatGemini:          func(v map[string]any) usage.TokenUsage { return geminiUsage(asMap(v["usageMetadata"])) },
	shared.FormatAntigravity: func(v map[string]any) usage.TokenUsage {
		return geminiUsage(asMap(unwrapEnvelope(v)["usageMetadata"]))
	},
	// The Kiro executor answers in OpenAI chunks (see kiro_response.go).
	shared.FormatKiro: openAIUsage,
	// Cursor's executor emits OpenAI chunks (cursor_response.go).
	shared.FormatCursor: openAIUsage,
}

// streamToOpenAI turns provider SSE into OpenAI chunks; streamFromOpenAI the reverse.
var streamToOpenAI = map[shared.Format]streamMaker{
	shared.FormatClaude:          func(m string) port.StreamTranslator { return newClaudeToOpenAIStream(m) },
	shared.FormatOpenAIResponses: func(m string) port.StreamTranslator { return newResponsesToOpenAIStream(m) },
	shared.FormatGemini:          func(m string) port.StreamTranslator { return newGeminiToOpenAIStream(m) },
	shared.FormatAntigravity:     func(m string) port.StreamTranslator { return newGeminiToOpenAIStream(m) },
	shared.FormatKiro: func(string) port.StreamTranslator {
		return &passthrough{acc: streamUsage[shared.FormatOpenAI]}
	},
	shared.FormatCursor: func(string) port.StreamTranslator {
		return &passthrough{acc: streamUsage[shared.FormatOpenAI]}
	},
}

var streamFromOpenAI = map[shared.Format]streamMaker{
	shared.FormatClaude:          func(m string) port.StreamTranslator { return newOpenAIToClaudeStream(m) },
	shared.FormatOpenAIResponses: func(m string) port.StreamTranslator { return newOpenAIToResponsesStream(m) },
	shared.FormatGemini:          func(m string) port.StreamTranslator { return newOpenAIToGeminiStream(m) },
	shared.FormatAntigravity:     func(m string) port.StreamTranslator { return newOpenAIToAntigravityStream(m) },
}

func known(f shared.Format) bool { _, ok := usageOf[f]; return ok }

func unsupported(from, to shared.Format) error {
	return fmt.Errorf("no translator for %s → %s", from, to)
}

func (Translator) TranslateRequest(from, to shared.Format, model string, body map[string]any, stream bool) (map[string]any, error) {
	if !known(from) || !known(to) {
		return nil, unsupported(from, to)
	}
	body = repairToolCalls(body, to != shared.FormatKiro) // Kiro's translation repairs its own history
	if to == shared.FormatAntigravity {
		return toAntigravity(from, model, body, stream)
	}
	if to == shared.FormatKiro {
		return toKiro(from, model, body, stream)
	}
	if to == shared.FormatCursor {
		return toCursor(from, model, body, stream)
	}
	if from == to {
		return cleanForTarget(to, model, body), nil
	}
	pivot := body
	if from == shared.FormatAntigravity {
		var err error
		if pivot, err = antigravityToOpenAIRequest(model, body, stream); err != nil {
			return nil, err
		}
	} else if from != shared.FormatOpenAI {
		pivot = reqToOpenAI[from](model, body, stream)
	}
	if to == shared.FormatOpenAI {
		pivot["model"] = model
		pivot["stream"] = stream
		return pivot, nil
	}
	return reqFromOpenAI[to](model, pivot, stream), nil
}

// cleanForTarget fixes up a same-format body. Gemini carries the model and the
// stream flag in the URL and rejects unknown fields, so both are removed.
func cleanForTarget(to shared.Format, model string, body map[string]any) map[string]any {
	if to == shared.FormatGemini {
		delete(body, "model")
		delete(body, "stream")
		return body
	}
	body["model"] = model
	return body
}

func (Translator) TranslateResponse(from, to shared.Format, model string, body []byte) ([]byte, usage.TokenUsage, error) {
	if !known(from) || !known(to) {
		return nil, usage.TokenUsage{}, unsupported(from, to)
	}
	var v map[string]any
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, usage.TokenUsage{}, fmt.Errorf("upstream returned invalid JSON: %w", err)
	}
	u := usageOf[from](v)
	if from == to {
		return countsAsNumbers(body), u, nil
	}
	pivot := v
	if from != shared.FormatOpenAI {
		pivot = respToOpenAI[from](v, model)
	}
	if to != shared.FormatOpenAI {
		pivot = respFromOpenAI[to](pivot, model)
	}
	out, err := json.Marshal(pivot)
	return out, u, err
}

func (Translator) NewStreamTranslator(from, to shared.Format, model string) port.StreamTranslator {
	if from == to || !known(from) || !known(to) {
		return &passthrough{acc: streamUsage[from]}
	}
	if from == shared.FormatOpenAI {
		return streamFromOpenAI[to](model)
	}
	if to == shared.FormatOpenAI {
		return streamToOpenAI[from](model)
	}
	return &chain{first: streamToOpenAI[from](model), second: streamFromOpenAI[to](model)}
}

// ---- small helpers for untyped JSON ----

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func asInt(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int:
		return int64(n)
	case int64:
		return n
	case json.Number:
		i, _ := n.Int64()
		return i
	}
	return 0
}

// copyIfSet copies src[key] to dst[newKey] when present.
func copyIfSet(dst, src map[string]any, key, newKey string) {
	if v, ok := src[key]; ok && v != nil {
		dst[newKey] = v
	}
}

func openAIUsage(v map[string]any) usage.TokenUsage {
	u := asMap(v["usage"])
	if u == nil {
		return usage.TokenUsage{}
	}
	t := usage.TokenUsage{Prompt: asInt(u["prompt_tokens"]), Completion: asInt(u["completion_tokens"]),
		Reasoning: asInt(asMap(u["completion_tokens_details"])["reasoning_tokens"])}
	if d := asMap(u["prompt_tokens_details"]); d != nil {
		t.CacheRead = asInt(d["cached_tokens"])
		t.Prompt -= t.CacheRead
		if t.Prompt < 0 {
			t.Prompt = 0
		}
	}
	return t
}

// claudeDelta takes over the usage of a message_delta event. Its numbers are
// totals; services other than Anthropic may give the input only here.
func claudeDelta(t *usage.TokenUsage, u map[string]any) {
	n := claudeUsage(u)
	t.Completion = n.Completion
	if n.Prompt > 0 {
		t.Prompt = n.Prompt
	}
	if n.CacheRead > 0 {
		t.CacheRead = n.CacheRead
	}
	if n.CacheWrite > 0 {
		t.CacheWrite = n.CacheWrite
	}
	if n.CacheWrite1h > 0 {
		t.CacheWrite1h = n.CacheWrite1h
	}
}

func claudeUsage(u map[string]any) usage.TokenUsage {
	if u == nil {
		return usage.TokenUsage{}
	}
	return usage.TokenUsage{
		Prompt:       asInt(u["input_tokens"]),
		Completion:   asInt(u["output_tokens"]),
		CacheRead:    asInt(u["cache_read_input_tokens"]),
		CacheWrite:   asInt(u["cache_creation_input_tokens"]),
		CacheWrite1h: asInt(asMap(u["cache_creation"])["ephemeral_1h_input_tokens"]),
	}
}

// openAIUsageObject renders a TokenUsage as an OpenAI usage object.
func openAIUsageObject(u usage.TokenUsage) map[string]any {
	prompt := u.Prompt + u.CacheRead + u.CacheWrite
	obj := map[string]any{"prompt_tokens": prompt, "completion_tokens": u.Completion, "total_tokens": prompt + u.Completion}
	if u.CacheRead > 0 {
		obj["prompt_tokens_details"] = map[string]any{"cached_tokens": u.CacheRead}
	}
	if u.Reasoning > 0 {
		obj["completion_tokens_details"] = map[string]any{"reasoning_tokens": u.Reasoning}
	}
	return obj
}
