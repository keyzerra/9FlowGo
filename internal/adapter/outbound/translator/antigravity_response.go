package translator

import (
	"encoding/json"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

// openAIToAntigravityStream ports 9router
// translator/response/openai-to-antigravity.js: OpenAI chunks become
// {response: {candidates…}} events; tool calls are sent whole at the finish.
type openAIToAntigravityStream struct {
	model    string
	id       string
	calls    map[int64]*geminiCall
	order    []int64
	u        usage.TokenUsage
	usage    map[string]any
	finish   string
	finished bool
}

func newOpenAIToAntigravityStream(model string) *openAIToAntigravityStream {
	return &openAIToAntigravityStream{model: model, calls: map[int64]*geminiCall{}}
}

func (s *openAIToAntigravityStream) Usage() usage.TokenUsage { return s.u }

func (s *openAIToAntigravityStream) Event(ev port.SSEEvent) ([]byte, error) {
	var v map[string]any
	if ev.Data == "[DONE]" || json.Unmarshal([]byte(ev.Data), &v) != nil {
		return nil, nil // Gemini-family clients reject the [DONE] sentinel
	}
	if u := asMap(v["usage"]); u != nil {
		s.u, s.usage = openAIUsage(v), u
	}
	if s.id == "" {
		s.id = asString(v["id"])
		if m := asString(v["model"]); m != "" {
			s.model = m
		}
	}
	if v["error"] != nil {
		return sseData(v), nil
	}
	choices := asSlice(v["choices"])
	if len(choices) == 0 {
		return nil, nil
	}
	choice := asMap(choices[0])
	delta := asMap(choice["delta"])
	var parts []any
	if r := firstNonEmptyStr(asString(delta["reasoning_content"]), asString(delta["reasoning"])); r != "" {
		parts = append(parts, map[string]any{"thought": true, "text": r})
	}
	if t := asString(delta["content"]); t != "" {
		parts = append(parts, map[string]any{"text": t})
	}
	for _, raw := range asSlice(delta["tool_calls"]) {
		tc := asMap(raw)
		k := asInt(tc["index"])
		c := s.calls[k]
		if c == nil {
			c = &geminiCall{}
			s.calls[k] = c
			s.order = append(s.order, k)
		}
		fn := asMap(tc["function"])
		c.name += asString(fn["name"])
		c.args.WriteString(asString(fn["arguments"]))
	}
	if f := asString(choice["finish_reason"]); f != "" {
		// Held until the end: the usage chunk may follow the finish chunk.
		s.finish = f
	}
	if len(parts) == 0 {
		return nil, nil
	}
	return s.event(parts, ""), nil
}

func (s *openAIToAntigravityStream) event(parts []any, finish string) []byte {
	cand := map[string]any{"content": map[string]any{"role": "model", "parts": parts}}
	if finish != "" {
		cand["finishReason"] = finish
	}
	if s.id == "" {
		s.id = "resp_" + itoaInt(int(time.Now().UnixMilli()))
	}
	resp := map[string]any{"candidates": []any{cand}, "modelVersion": s.model, "responseId": s.id}
	if u := s.usage; u != nil {
		meta := map[string]any{"promptTokenCount": asInt(u["prompt_tokens"]), "candidatesTokenCount": asInt(u["completion_tokens"]),
			"totalTokenCount": asInt(u["total_tokens"])}
		if n := asInt(asMap(u["completion_tokens_details"])["reasoning_tokens"]); n > 0 {
			meta["thoughtsTokenCount"] = n
		}
		if n := asInt(asMap(u["prompt_tokens_details"])["cached_tokens"]); n > 0 {
			meta["cachedContentTokenCount"] = n
		}
		resp["usageMetadata"] = meta
	}
	return sseData(map[string]any{"response": resp})
}

func (s *openAIToAntigravityStream) Finish() []byte {
	if s.finished {
		return nil
	}
	s.finished = true
	parts := []any{}
	for _, k := range s.order {
		c := s.calls[k]
		var args any = map[string]any{}
		_ = json.Unmarshal([]byte(c.args.String()), &args)
		parts = append(parts, map[string]any{"functionCall": map[string]any{"name": c.name, "args": args}})
	}
	if len(parts) == 0 {
		parts = append(parts, map[string]any{"text": ""})
	}
	return s.event(parts, mapStop(openAIFinishToGemini, s.finish, "STOP"))
}
