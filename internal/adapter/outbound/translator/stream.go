package translator

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

func sseData(v any) []byte {
	b, _ := json.Marshal(v)
	return append(append([]byte("data: "), b...), '\n', '\n')
}

func sseEvent(name string, v any) []byte {
	b, _ := json.Marshal(v)
	var buf bytes.Buffer
	buf.WriteString("event: ")
	buf.WriteString(name)
	buf.WriteString("\ndata: ")
	buf.Write(b)
	buf.WriteString("\n\n")
	return buf.Bytes()
}

func rawEvent(ev port.SSEEvent) []byte {
	var buf bytes.Buffer
	if ev.Event != "" {
		buf.WriteString("event: " + ev.Event + "\n")
	}
	for _, line := range strings.Split(ev.Data, "\n") {
		buf.WriteString("data: " + line + "\n")
	}
	buf.WriteString("\n")
	return buf.Bytes()
}

// ===================== passthrough & chain =====================

// nullCount is a token count sent as null, as LiteLLM does. OpenAI's API has
// numbers there, and strict clients such as Grok Build fail on anything else.
// Inside a text the quotes are escaped, so it matches only real members.
var nullCount = regexp.MustCompile(`"((?:accepted_prediction|audio|cache_write|cached|image|reasoning|rejected_prediction|text|video)_tokens)"\s*:\s*null`)

func countsAsNumbers(data []byte) []byte {
	if !bytes.Contains(data, []byte("_tokens_details")) {
		return data
	}
	return nullCount.ReplaceAll(data, []byte(`"$1":0`))
}

// passthrough forwards events unchanged, but for nullCount, and reads usage.
type passthrough struct {
	acc func(u *usage.TokenUsage, v map[string]any)
	u   usage.TokenUsage
}

func (p *passthrough) Event(ev port.SSEEvent) ([]byte, error) {
	if p.acc != nil && ev.Data != "[DONE]" {
		if v, ok := ev.Object(); ok {
			p.acc(&p.u, v)
		}
	}
	return countsAsNumbers(rawEvent(ev)), nil
}
func (p *passthrough) Finish() []byte          { return nil }
func (p *passthrough) Usage() usage.TokenUsage { return p.u }

// streamUsage accumulates usage from one decoded SSE payload of each format.
var streamUsage = map[shared.Format]func(u *usage.TokenUsage, v map[string]any){
	shared.FormatOpenAI: func(u *usage.TokenUsage, v map[string]any) {
		if v["usage"] != nil {
			*u = openAIUsage(v)
		}
	},
	shared.FormatClaude: func(u *usage.TokenUsage, v map[string]any) {
		switch asString(v["type"]) {
		case "message_start":
			*u = claudeUsage(asMap(asMap(v["message"])["usage"]))
		case "message_delta":
			if mu := asMap(v["usage"]); mu != nil {
				claudeDelta(u, mu)
			}
		}
	},
	shared.FormatOpenAIResponses: func(u *usage.TokenUsage, v map[string]any) {
		if r := asMap(v["response"]); r != nil && r["usage"] != nil {
			*u = responsesUsage(asMap(r["usage"]))
		}
	},
	shared.FormatGemini: func(u *usage.TokenUsage, v map[string]any) {
		if m := asMap(v["usageMetadata"]); m != nil {
			*u = geminiUsage(m)
		}
	},
	shared.FormatAntigravity: func(u *usage.TokenUsage, v map[string]any) {
		if r := asMap(v["response"]); r != nil { // Cloud Code envelope
			v = r
		}
		if m := asMap(v["usageMetadata"]); m != nil {
			*u = geminiUsage(m)
		}
	},
}

// chain runs from → openai → to for pairs without a direct route.
type chain struct {
	first, second port.StreamTranslator
}

func (c *chain) feed(b []byte) ([]byte, error) {
	var out []byte
	for _, ev := range parseFrames(b) {
		o, err := c.second.Event(ev)
		if err != nil {
			return out, err
		}
		out = append(out, o...)
	}
	return out, nil
}

func (c *chain) Event(ev port.SSEEvent) ([]byte, error) {
	mid, err := c.first.Event(ev)
	if err != nil {
		return nil, err
	}
	return c.feed(mid)
}

func (c *chain) Finish() []byte {
	out, _ := c.feed(c.first.Finish())
	return append(out, c.second.Finish()...)
}

func (c *chain) Usage() usage.TokenUsage { return c.first.Usage() }

// parseFrames splits encoded SSE frames produced by this package.
func parseFrames(b []byte) []port.SSEEvent {
	var out []port.SSEEvent
	for _, frame := range strings.Split(string(b), "\n\n") {
		if strings.TrimSpace(frame) == "" {
			continue
		}
		var ev port.SSEEvent
		var data []string
		for _, line := range strings.Split(frame, "\n") {
			switch {
			case strings.HasPrefix(line, "event: "):
				ev.Event = line[len("event: "):]
			case strings.HasPrefix(line, "data: "):
				data = append(data, line[len("data: "):])
			}
		}
		ev.Data = strings.Join(data, "\n")
		out = append(out, ev)
	}
	return out
}

// ===================== Claude SSE → OpenAI chunks =====================

type claudeToOpenAIStream struct {
	model   string
	id      string
	created int64
	u       usage.TokenUsage
	// tool block index (Claude content index) → OpenAI tool_calls index
	toolIdx  map[int64]int
	nextTool int
	sigs     claudeThinkingCollector
	finish   string
	sentRole bool
	done     bool
}

func newClaudeToOpenAIStream(model string) *claudeToOpenAIStream {
	return &claudeToOpenAIStream{model: model, created: time.Now().Unix(), toolIdx: map[int64]int{},
		id: "chatcmpl-" + time.Now().Format("20060102150405")}
}

func (s *claudeToOpenAIStream) chunk(delta map[string]any, finish any) []byte {
	return sseData(map[string]any{
		"id": s.id, "object": "chat.completion.chunk", "created": s.created, "model": s.model,
		"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
	})
}

func (s *claudeToOpenAIStream) Event(ev port.SSEEvent) ([]byte, error) {
	v, ok := ev.Object()
	if !ok {
		return nil, nil // ignore non-JSON keep-alives
	}
	var out []byte
	switch asString(v["type"]) {
	case "message_start":
		m := asMap(v["message"])
		if id := asString(m["id"]); id != "" {
			s.id = id
		}
		s.u = claudeUsage(asMap(m["usage"]))
		s.sentRole = true
		out = s.chunk(map[string]any{"role": "assistant", "content": ""}, nil)
	case "content_block_start":
		b := asMap(v["content_block"])
		s.sigs.streamStart(b)
		if asString(b["type"]) == "tool_use" {
			idx := s.nextTool
			s.toolIdx[asInt(v["index"])] = idx
			s.nextTool++
			out = s.chunk(map[string]any{"tool_calls": []any{map[string]any{
				"index": idx, "id": asString(b["id"]), "type": "function",
				"function": map[string]any{"name": asString(b["name"]), "arguments": ""},
			}}}, nil)
		}
	case "content_block_stop":
		s.sigs.streamStop()
	case "content_block_delta":
		d := asMap(v["delta"])
		s.sigs.streamDelta(d)
		switch asString(d["type"]) {
		case "text_delta":
			out = s.chunk(map[string]any{"content": asString(d["text"])}, nil)
		case "thinking_delta":
			out = s.chunk(map[string]any{"reasoning_content": asString(d["thinking"])}, nil)
		case "input_json_delta":
			idx := s.toolIdx[asInt(v["index"])]
			out = s.chunk(map[string]any{"tool_calls": []any{map[string]any{
				"index": idx, "function": map[string]any{"arguments": asString(d["partial_json"])},
			}}}, nil)
		}
	case "message_delta":
		s.finish = mapStop(claudeStopToOpenAI, asString(asMap(v["delta"])["stop_reason"]), "stop")
		if u := asMap(v["usage"]); u != nil {
			claudeDelta(&s.u, u)
		}
	case "message_stop":
		s.sigs.save()
		out = s.final()
	case "error":
		msg := asString(asMap(v["error"])["message"])
		out = sseData(map[string]any{"error": map[string]any{"message": msg, "type": "upstream_error"}})
	}
	return out, nil
}

func (s *claudeToOpenAIStream) final() []byte {
	if s.done {
		return nil
	}
	s.done = true
	if s.finish == "" {
		s.finish = "stop"
	}
	out := s.chunk(map[string]any{}, s.finish)
	out = append(out, sseData(map[string]any{
		"id": s.id, "object": "chat.completion.chunk", "created": s.created, "model": s.model,
		"choices": []any{},
		"usage":   openAIUsageObject(s.u),
	})...)
	return out
}

func (s *claudeToOpenAIStream) Finish() []byte {
	out := s.final()
	return append(out, []byte("data: [DONE]\n\n")...)
}
func (s *claudeToOpenAIStream) Usage() usage.TokenUsage { return s.u }

// ===================== OpenAI chunks → Claude SSE =====================

type openAIToClaudeStream struct {
	model     string
	id        string
	started   bool
	blockOpen bool
	blockType string // "text" | "thinking" | "tool_use"
	index     int    // current Claude content index
	toolMap   map[int64]int
	finish    string
	u         usage.TokenUsage
	done      bool
}

func newOpenAIToClaudeStream(model string) *openAIToClaudeStream {
	return &openAIToClaudeStream{model: model, index: -1, toolMap: map[int64]int{},
		id: "msg_" + time.Now().Format("20060102150405")}
}

func (s *openAIToClaudeStream) start() []byte {
	if s.started {
		return nil
	}
	s.started = true
	return sseEvent("message_start", map[string]any{"type": "message_start", "message": map[string]any{
		"id": s.id, "type": "message", "role": "assistant", "model": s.model, "content": []any{},
		"stop_reason": nil, "stop_sequence": nil, "usage": map[string]any{"input_tokens": 0, "output_tokens": 0},
	}})
}

func (s *openAIToClaudeStream) closeBlock() []byte {
	if !s.blockOpen {
		return nil
	}
	s.blockOpen = false
	return sseEvent("content_block_stop", map[string]any{"type": "content_block_stop", "index": s.index})
}

func (s *openAIToClaudeStream) openBlock(kind string, block map[string]any) []byte {
	out := s.closeBlock()
	s.index++
	s.blockOpen, s.blockType = true, kind
	return append(out, sseEvent("content_block_start", map[string]any{
		"type": "content_block_start", "index": s.index, "content_block": block,
	})...)
}

func (s *openAIToClaudeStream) Event(ev port.SSEEvent) ([]byte, error) {
	if ev.Data == "[DONE]" {
		return s.final(), nil
	}
	v, ok := ev.Object()
	if !ok {
		return nil, nil
	}
	out := s.start()
	if v["usage"] != nil {
		s.u = openAIUsage(v)
	}
	for _, chRaw := range asSlice(v["choices"]) {
		ch := asMap(chRaw)
		d := asMap(ch["delta"])
		if r := asString(d["reasoning_content"]); r != "" {
			if !s.blockOpen || s.blockType != "thinking" {
				out = append(out, s.openBlock("thinking", map[string]any{"type": "thinking", "thinking": ""})...)
			}
			out = append(out, sseEvent("content_block_delta", map[string]any{
				"type": "content_block_delta", "index": s.index, "delta": map[string]any{"type": "thinking_delta", "thinking": r},
			})...)
		}
		if t := asString(d["content"]); t != "" {
			if !s.blockOpen || s.blockType != "text" {
				out = append(out, s.openBlock("text", map[string]any{"type": "text", "text": ""})...)
			}
			out = append(out, sseEvent("content_block_delta", map[string]any{
				"type": "content_block_delta", "index": s.index, "delta": map[string]any{"type": "text_delta", "text": t},
			})...)
		}
		for _, tcRaw := range asSlice(d["tool_calls"]) {
			tc := asMap(tcRaw)
			oi := asInt(tc["index"])
			fn := asMap(tc["function"])
			ci, known := s.toolMap[oi]
			if !known {
				out = append(out, s.openBlock("tool_use", map[string]any{
					"type": "tool_use", "id": asString(tc["id"]), "name": asString(fn["name"]), "input": map[string]any{},
				})...)
				s.toolMap[oi] = s.index
				ci = s.index
			}
			if args := asString(fn["arguments"]); args != "" {
				out = append(out, sseEvent("content_block_delta", map[string]any{
					"type": "content_block_delta", "index": ci, "delta": map[string]any{"type": "input_json_delta", "partial_json": args},
				})...)
			}
		}
		if f := asString(ch["finish_reason"]); f != "" {
			s.finish = f
		}
	}
	return out, nil
}

// final closes the message. It waits for [DONE] (or end of stream) rather than
// finish_reason, because OpenAI sends the usage chunk after finish_reason.
func (s *openAIToClaudeStream) final() []byte {
	if s.done {
		return nil
	}
	s.done = true
	out := s.start()
	out = append(out, s.closeBlock()...)
	out = append(out, sseEvent("message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": mapStop(openAIStopToClaude, s.finish, "end_turn"), "stop_sequence": nil},
		"usage": map[string]any{"input_tokens": s.u.Prompt, "output_tokens": s.u.Completion},
	})...)
	return append(out, sseEvent("message_stop", map[string]any{"type": "message_stop"})...)
}

func (s *openAIToClaudeStream) Finish() []byte          { return s.final() }
func (s *openAIToClaudeStream) Usage() usage.TokenUsage { return s.u }
