package translator

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

// OpenAI Responses API (/v1/responses) ⇄ Chat Completions.

func responsesUsage(u map[string]any) usage.TokenUsage {
	if u == nil {
		return usage.TokenUsage{}
	}
	t := usage.TokenUsage{Prompt: asInt(u["input_tokens"]), Completion: asInt(u["output_tokens"]),
		Reasoning: asInt(asMap(u["output_tokens_details"])["reasoning_tokens"])}
	if d := asMap(u["input_tokens_details"]); d != nil {
		t.CacheRead = asInt(d["cached_tokens"])
		t.Prompt -= t.CacheRead
		if t.Prompt < 0 {
			t.Prompt = 0
		}
	}
	return t
}

func responsesUsageObject(u usage.TokenUsage) map[string]any {
	in := u.Prompt + u.CacheRead + u.CacheWrite
	return map[string]any{
		"input_tokens": in, "output_tokens": u.Completion, "total_tokens": in + u.Completion,
		"input_tokens_details":  map[string]any{"cached_tokens": u.CacheRead},
		"output_tokens_details": map[string]any{"reasoning_tokens": u.Reasoning},
	}
}

// ===================== request =====================

func responsesToOpenAIRequest(model string, body map[string]any, stream bool) map[string]any {
	out := map[string]any{"model": model, "stream": stream}
	copyIfSet(out, body, "max_output_tokens", "max_tokens")
	copyIfSet(out, body, "temperature", "temperature")
	copyIfSet(out, body, "top_p", "top_p")
	copyIfSet(out, body, "parallel_tool_calls", "parallel_tool_calls")
	if r := asMap(body["reasoning"]); r != nil && asString(r["effort"]) != "" {
		out["reasoning_effort"] = r["effort"]
	}
	if f := asMap(asMap(body["text"])["format"]); f != nil {
		switch asString(f["type"]) {
		case "json_schema":
			out["response_format"] = map[string]any{"type": "json_schema", "json_schema": map[string]any{
				"name": firstNonEmptyStr(asString(f["name"]), "response"), "schema": f["schema"], "strict": f["strict"],
			}}
		case "json_object":
			out["response_format"] = map[string]any{"type": "json_object"}
		}
	}

	var messages []any
	if ins := asString(body["instructions"]); ins != "" {
		messages = append(messages, map[string]any{"role": "system", "content": ins})
	}
	lastAssistant := func() map[string]any {
		if n := len(messages); n > 0 {
			if m := asMap(messages[n-1]); asString(m["role"]) == "assistant" {
				return m
			}
		}
		return nil
	}

	tools := responsesTools(body)
	// Reasoning goes with the assistant's next words or call: some models
	// refuse a history without it.
	thought := ""
	think := func(m map[string]any) {
		if thought != "" && m["reasoning_content"] == nil {
			m["reasoning_content"] = thought
		}
		thought = ""
	}

	switch in := body["input"].(type) {
	case string:
		messages = append(messages, map[string]any{"role": "user", "content": in})
	case []any:
		for _, raw := range in {
			item := asMap(raw)
			typ := asString(item["type"])
			switch {
			case typ == "reasoning":
				for _, k := range []string{"summary", "content"} {
					var texts []string
					for _, p := range asSlice(item[k]) {
						if t := asString(asMap(p)["text"]); t != "" {
							texts = append(texts, t)
						}
					}
					if len(texts) > 0 {
						thought = strings.TrimPrefix(thought+"\n"+strings.Join(texts, "\n"), "\n")
						break
					}
				}
			case typ == "function_call" || typ == "custom_tool_call":
				args := asString(item["arguments"])
				if typ == "custom_tool_call" {
					b, _ := json.Marshal(map[string]any{"input": asString(item["input"])})
					args = string(b)
				}
				tc := map[string]any{"id": firstNonEmptyStr(asString(item["call_id"]), asString(item["id"])), "type": "function",
					"function": map[string]any{"name": tools.alias(asString(item["namespace"]), asString(item["name"])), "arguments": args}}
				a := lastAssistant()
				if a != nil {
					a["tool_calls"] = append(asSlice(a["tool_calls"]), tc)
				} else {
					a = map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{tc}}
					messages = append(messages, a)
				}
				think(a)
			case typ == "function_call_output" || typ == "custom_tool_call_output":
				output := item["output"]
				s, ok := output.(string)
				if !ok {
					b, _ := json.Marshal(output)
					s = string(b)
				}
				messages = append(messages, map[string]any{"role": "tool", "tool_call_id": asString(item["call_id"]), "content": s})
			case typ == "message" || (typ == "" && item["role"] != nil):
				role := asString(item["role"])
				if role == "developer" {
					role = "system"
				}
				content := responsesContentToOpenAI(item["content"], role)
				m := map[string]any{"role": role, "content": content}
				if role == "assistant" {
					think(m)
				}
				thought = ""
				messages = append(messages, m)
			}
			// Server-side tool results have no Chat equivalent.
		}
	}
	if messages == nil {
		messages = []any{}
	}
	out["messages"] = messages

	if fns := tools.functions(); len(fns) > 0 {
		out["tools"] = fns
	}
	switch tc := body["tool_choice"].(type) {
	case string:
		out["tool_choice"] = tc
	case map[string]any:
		if name := asString(tc["name"]); name != "" {
			out["tool_choice"] = map[string]any{"type": "function", "function": map[string]any{"name": tools.alias(asString(tc["namespace"]), name)}}
		}
	}
	return out
}

func responsesContentToOpenAI(content any, role string) any {
	parts, ok := content.([]any)
	if !ok {
		return content // plain string
	}
	var out []any
	allText := true
	for _, pRaw := range parts {
		p := asMap(pRaw)
		switch asString(p["type"]) {
		case "input_text", "output_text", "text":
			out = append(out, map[string]any{"type": "text", "text": asString(p["text"])})
		case "input_image":
			url := asString(p["image_url"])
			if url != "" {
				allText = false
				out = append(out, map[string]any{"type": "image_url", "image_url": map[string]any{"url": url}})
			}
		}
	}
	if allText || role == "assistant" || role == "system" {
		return joinTextParts(out)
	}
	return out
}

func openAIToResponsesRequest(model string, body map[string]any, stream bool) map[string]any {
	out := map[string]any{"model": model, "stream": stream, "store": false}
	if mt := asInt(body["max_tokens"]); mt > 0 {
		out["max_output_tokens"] = mt
	} else if mt := asInt(body["max_completion_tokens"]); mt > 0 {
		out["max_output_tokens"] = mt
	}
	copyIfSet(out, body, "temperature", "temperature")
	copyIfSet(out, body, "top_p", "top_p")
	copyIfSet(out, body, "parallel_tool_calls", "parallel_tool_calls")
	if e := asString(body["reasoning_effort"]); e != "" {
		out["reasoning"] = map[string]any{"effort": e}
	}
	if rf := asMap(body["response_format"]); rf != nil {
		switch asString(rf["type"]) {
		case "json_schema":
			js := asMap(rf["json_schema"])
			out["text"] = map[string]any{"format": map[string]any{"type": "json_schema",
				"name": firstNonEmptyStr(asString(js["name"]), "response"), "schema": js["schema"], "strict": js["strict"]}}
		case "json_object":
			out["text"] = map[string]any{"format": map[string]any{"type": "json_object"}}
		}
	}

	var instructions []string
	var input []any
	for _, raw := range asSlice(body["messages"]) {
		msg := asMap(raw)
		role := asString(msg["role"])
		switch role {
		case "system", "developer":
			if t := textOf(msg["content"]); t != "" {
				instructions = append(instructions, t)
			}
		case "user", "assistant":
			textType := "input_text"
			if role == "assistant" {
				textType = "output_text"
			}
			var parts []any
			switch c := msg["content"].(type) {
			case string:
				if c != "" {
					parts = append(parts, map[string]any{"type": textType, "text": c})
				}
			case []any:
				for _, pRaw := range c {
					p := asMap(pRaw)
					switch asString(p["type"]) {
					case "text":
						parts = append(parts, map[string]any{"type": textType, "text": asString(p["text"])})
					case "image_url":
						if url := asString(asMap(p["image_url"])["url"]); url != "" {
							parts = append(parts, map[string]any{"type": "input_image", "image_url": url})
						}
					}
				}
			}
			if len(parts) > 0 {
				input = append(input, map[string]any{"type": "message", "role": role, "content": parts})
			}
			for _, tcRaw := range asSlice(msg["tool_calls"]) {
				tc := asMap(tcRaw)
				fn := asMap(tc["function"])
				input = append(input, map[string]any{"type": "function_call", "call_id": asString(tc["id"]),
					"name": asString(fn["name"]), "arguments": asString(fn["arguments"])})
			}
		case "tool":
			input = append(input, map[string]any{"type": "function_call_output",
				"call_id": asString(msg["tool_call_id"]), "output": textOf(msg["content"])})
		}
	}
	// Present even when empty: the token savers add their prompts to it.
	out["instructions"] = strings.Join(instructions, "\n")
	if input == nil {
		input = []any{}
	}
	out["input"] = input

	if tools := asSlice(body["tools"]); len(tools) > 0 {
		var rt []any
		for _, tRaw := range tools {
			fn := asMap(asMap(tRaw)["function"])
			if fn == nil {
				continue
			}
			t := map[string]any{"type": "function", "name": asString(fn["name"]), "parameters": fn["parameters"]}
			if d := asString(fn["description"]); d != "" {
				t["description"] = d
			}
			if fn["strict"] != nil {
				t["strict"] = fn["strict"]
			}
			rt = append(rt, t)
		}
		if len(rt) > 0 {
			out["tools"] = rt
		}
	}
	switch tc := body["tool_choice"].(type) {
	case string:
		out["tool_choice"] = tc
	case map[string]any:
		if name := asString(asMap(tc["function"])["name"]); name != "" {
			out["tool_choice"] = map[string]any{"type": "function", "name": name}
		}
	}
	return out
}

// ===================== response =====================

func responsesToOpenAIResponse(v map[string]any, model string) map[string]any {
	var text, reasoning strings.Builder
	var toolCalls []any
	for _, itRaw := range asSlice(v["output"]) {
		it := asMap(itRaw)
		switch asString(it["type"]) {
		case "message":
			for _, pRaw := range asSlice(it["content"]) {
				p := asMap(pRaw)
				if t := asString(p["type"]); t == "output_text" || t == "text" {
					text.WriteString(asString(p["text"]))
				}
			}
		case "reasoning":
			for _, sRaw := range asSlice(it["summary"]) {
				reasoning.WriteString(asString(asMap(sRaw)["text"]))
			}
		case "function_call":
			toolCalls = append(toolCalls, map[string]any{"id": asString(it["call_id"]), "type": "function",
				"function": map[string]any{"name": asString(it["name"]), "arguments": asString(it["arguments"])}})
		}
	}
	finish := "stop"
	if len(toolCalls) > 0 {
		finish = "tool_calls"
	}
	if asString(v["status"]) == "incomplete" && asString(asMap(v["incomplete_details"])["reason"]) == "max_output_tokens" {
		finish = "length"
	}
	msg := map[string]any{"role": "assistant", "content": text.String()}
	if len(toolCalls) > 0 {
		msg["tool_calls"] = toolCalls
		if text.Len() == 0 {
			msg["content"] = nil
		}
	}
	if reasoning.Len() > 0 {
		msg["reasoning_content"] = reasoning.String()
	}
	return map[string]any{
		"id": "chatcmpl-" + strings.TrimPrefix(asString(v["id"]), "resp_"), "object": "chat.completion",
		"created": time.Now().Unix(), "model": model,
		"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": finish}},
		"usage":   openAIUsageObject(responsesUsage(asMap(v["usage"]))),
	}
}

func openAIToResponsesResponse(v map[string]any, model string) map[string]any {
	id := "resp_" + strings.TrimPrefix(asString(v["id"]), "chatcmpl-")
	var output []any
	status := "completed"
	var incomplete any
	if choices := asSlice(v["choices"]); len(choices) > 0 {
		ch := asMap(choices[0])
		msg := asMap(ch["message"])
		if asString(ch["finish_reason"]) == "length" {
			status, incomplete = "incomplete", map[string]any{"reason": "max_output_tokens"}
		}
		if t := asString(msg["reasoning_content"]); t != "" {
			output = append(output, map[string]any{"type": "reasoning", "id": "rs_" + id[5:],
				"summary": []any{map[string]any{"type": "summary_text", "text": t}}})
		}
		if t := textOf(msg["content"]); t != "" {
			output = append(output, map[string]any{"type": "message", "id": "msg_" + id[5:], "role": "assistant", "status": "completed",
				"content": []any{map[string]any{"type": "output_text", "text": t, "annotations": []any{}}}})
		}
		for i, tcRaw := range asSlice(msg["tool_calls"]) {
			tc := asMap(tcRaw)
			fn := asMap(tc["function"])
			output = append(output, map[string]any{"type": "function_call", "id": "fc_" + itoaInt(i) + "_" + id[5:],
				"call_id": asString(tc["id"]), "name": asString(fn["name"]), "arguments": asString(fn["arguments"]), "status": "completed"})
		}
	}
	if output == nil {
		output = []any{}
	}
	return map[string]any{
		"id": id, "object": "response", "created_at": time.Now().Unix(), "status": status, "incomplete_details": incomplete,
		"model": model, "output": output, "usage": responsesUsageObject(openAIUsage(v)),
	}
}

// ===================== stream: Responses events → OpenAI chunks =====================

type responsesToOpenAIStream struct {
	base    *chunkWriter
	toolIdx map[int64]int // output_index → tool_calls index
	next    int
	finish  string
	u       usage.TokenUsage
	done    bool
}

func newResponsesToOpenAIStream(model string) *responsesToOpenAIStream {
	return &responsesToOpenAIStream{base: newChunkWriter(model), toolIdx: map[int64]int{}}
}

func (s *responsesToOpenAIStream) Event(ev port.SSEEvent) ([]byte, error) {
	v, ok := ev.Object()
	if !ok {
		return nil, nil
	}
	typ := asString(v["type"])
	if typ == "" {
		typ = ev.Event
	}
	var out []byte
	switch typ {
	case "response.created":
		if id := asString(asMap(v["response"])["id"]); id != "" {
			s.base.id = "chatcmpl-" + strings.TrimPrefix(id, "resp_")
		}
		out = s.base.chunk(map[string]any{"role": "assistant", "content": ""}, nil)
	case "response.output_text.delta":
		out = s.base.chunk(map[string]any{"content": asString(v["delta"])}, nil)
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		out = s.base.chunk(map[string]any{"reasoning_content": asString(v["delta"])}, nil)
	case "response.output_item.added":
		item := asMap(v["item"])
		if asString(item["type"]) == "function_call" {
			idx := s.next
			s.next++
			s.toolIdx[asInt(v["output_index"])] = idx
			out = s.base.chunk(map[string]any{"tool_calls": []any{map[string]any{"index": idx, "id": asString(item["call_id"]),
				"type": "function", "function": map[string]any{"name": asString(item["name"]), "arguments": ""}}}}, nil)
		}
	case "response.function_call_arguments.delta":
		idx := s.toolIdx[asInt(v["output_index"])]
		out = s.base.chunk(map[string]any{"tool_calls": []any{map[string]any{"index": idx,
			"function": map[string]any{"arguments": asString(v["delta"])}}}}, nil)
	case "response.completed", "response.incomplete":
		r := asMap(v["response"])
		s.u = responsesUsage(asMap(r["usage"]))
		switch {
		case typ == "response.incomplete":
			s.finish = "length"
		case s.next > 0:
			s.finish = "tool_calls"
		default:
			s.finish = "stop"
		}
		out = s.final()
	case "response.failed", "error":
		msg := asString(asMap(asMap(v["response"])["error"])["message"])
		if msg == "" {
			msg = firstNonEmptyStr(asString(v["message"]), asString(asMap(v["error"])["message"]), "upstream error")
		}
		out = sseData(map[string]any{"error": map[string]any{"message": msg, "type": "upstream_error"}})
	}
	return out, nil
}

func (s *responsesToOpenAIStream) final() []byte {
	if s.done {
		return nil
	}
	s.done = true
	return s.base.final(firstNonEmptyStr(s.finish, "stop"), s.u)
}

func (s *responsesToOpenAIStream) Finish() []byte {
	return append(s.final(), []byte("data: [DONE]\n\n")...)
}
func (s *responsesToOpenAIStream) Usage() usage.TokenUsage { return s.u }

// ===================== stream: OpenAI chunks → Responses events =====================

type openAIToResponsesStream struct {
	model   string
	id      string
	seq     int
	started bool
	done    bool
	output  []any // completed items, for response.completed
	// open message item
	msgOpen  bool
	msgIndex int
	msgText  strings.Builder
	// open reasoning item
	thinkOpen  bool
	thinkIndex int
	thinkID    string
	thinkText  strings.Builder
	// open function calls by OpenAI tool index
	calls  map[int64]*respCall
	order  []int64
	finish string
	u      usage.TokenUsage
	tools  *respTools // of the request, when some need their name back
}

type respCall struct {
	outputIndex int
	itemID      string
	callID      string
	name        string
	args        strings.Builder
}

func newOpenAIToResponsesStream(model string) *openAIToResponsesStream {
	return &openAIToResponsesStream{model: model, id: "resp_" + time.Now().Format("20060102150405.000000"), calls: map[int64]*respCall{}}
}

func (s *openAIToResponsesStream) emit(typ string, fields map[string]any) []byte {
	fields["type"] = typ
	fields["sequence_number"] = s.seq
	s.seq++
	return sseEvent(typ, fields)
}

func (s *openAIToResponsesStream) responseObj(status string, output []any) map[string]any {
	if output == nil {
		output = []any{}
	}
	r := map[string]any{"id": s.id, "object": "response", "created_at": time.Now().Unix(), "status": status,
		"model": s.model, "output": output}
	if status != "in_progress" {
		r["usage"] = responsesUsageObject(s.u)
	}
	if status == "incomplete" {
		r["incomplete_details"] = map[string]any{"reason": "max_output_tokens"}
	}
	return r
}

func (s *openAIToResponsesStream) start() []byte {
	if s.started {
		return nil
	}
	s.started = true
	out := s.emit("response.created", map[string]any{"response": s.responseObj("in_progress", nil)})
	return append(out, s.emit("response.in_progress", map[string]any{"response": s.responseObj("in_progress", nil)})...)
}

func (s *openAIToResponsesStream) nextIndex() int {
	return len(s.output) + boolToInt(s.msgOpen) + boolToInt(s.thinkOpen) + len(s.order)
}

func (s *openAIToResponsesStream) closeMessage() []byte {
	if !s.msgOpen {
		return nil
	}
	s.msgOpen = false
	itemID := "msg_" + s.id[5:]
	text := s.msgText.String()
	part := map[string]any{"type": "output_text", "text": text, "annotations": []any{}}
	item := map[string]any{"type": "message", "id": itemID, "role": "assistant", "status": "completed", "content": []any{part}}
	out := s.emit("response.output_text.done", map[string]any{"item_id": itemID, "output_index": s.msgIndex, "content_index": 0, "text": text})
	out = append(out, s.emit("response.content_part.done", map[string]any{"item_id": itemID, "output_index": s.msgIndex, "content_index": 0, "part": part})...)
	out = append(out, s.emit("response.output_item.done", map[string]any{"output_index": s.msgIndex, "item": item})...)
	s.output = append(s.output, item)
	return out
}

// think writes a piece of the model's reasoning as a summary, which is how
// Responses clients such as Codex show it.
func (s *openAIToResponsesStream) think(t string) (out []byte) {
	if !s.thinkOpen {
		out = append(s.closeMessage(), s.closeCalls()...)
		s.thinkOpen, s.thinkIndex = true, s.nextIndex()
		s.thinkID = "rs_" + itoaInt(s.thinkIndex) + "_" + s.id[5:]
		s.thinkText.Reset()
		out = append(out, s.emit("response.output_item.added", map[string]any{"output_index": s.thinkIndex,
			"item": map[string]any{"type": "reasoning", "id": s.thinkID, "summary": []any{}}})...)
		out = append(out, s.emit("response.reasoning_summary_part.added", map[string]any{"item_id": s.thinkID, "output_index": s.thinkIndex,
			"summary_index": 0, "part": map[string]any{"type": "summary_text", "text": ""}})...)
	}
	s.thinkText.WriteString(t)
	return append(out, s.emit("response.reasoning_summary_text.delta", map[string]any{"item_id": s.thinkID,
		"output_index": s.thinkIndex, "summary_index": 0, "delta": t})...)
}

func (s *openAIToResponsesStream) closeThink() []byte {
	if !s.thinkOpen {
		return nil
	}
	s.thinkOpen = false
	part := map[string]any{"type": "summary_text", "text": s.thinkText.String()}
	item := map[string]any{"type": "reasoning", "id": s.thinkID, "summary": []any{part}}
	at := func(more map[string]any) map[string]any {
		more["item_id"], more["output_index"], more["summary_index"] = s.thinkID, s.thinkIndex, 0
		return more
	}
	out := s.emit("response.reasoning_summary_text.done", at(map[string]any{"text": part["text"]}))
	out = append(out, s.emit("response.reasoning_summary_part.done", at(map[string]any{"part": part}))...)
	out = append(out, s.emit("response.output_item.done", map[string]any{"output_index": s.thinkIndex, "item": item})...)
	s.output = append(s.output, item)
	return out
}

func (s *openAIToResponsesStream) closeCalls() []byte {
	var out []byte
	for _, k := range s.order {
		c := s.calls[k]
		item := map[string]any{"type": "function_call", "id": c.itemID, "call_id": c.callID, "name": c.name,
			"arguments": c.args.String(), "status": "completed"}
		if s.tools.custom(c.name) { // unwrapped, so known in full only now
			text := asString(s.tools.restore(item)["input"])
			at := func(k string) map[string]any {
				return map[string]any{"item_id": item["id"], "output_index": c.outputIndex, k: text}
			}
			out = append(out, s.emit("response.custom_tool_call_input.delta", at("delta"))...)
			out = append(out, s.emit("response.custom_tool_call_input.done", at("input"))...)
			out = append(out, s.emit("response.output_item.done", map[string]any{"output_index": c.outputIndex, "item": item})...)
			s.output = append(s.output, item)
			continue
		}
		s.tools.restore(item)
		out = append(out, s.emit("response.function_call_arguments.done", map[string]any{"item_id": c.itemID, "output_index": c.outputIndex, "arguments": c.args.String()})...)
		out = append(out, s.emit("response.output_item.done", map[string]any{"output_index": c.outputIndex, "item": item})...)
		s.output = append(s.output, item)
	}
	s.order, s.calls = nil, map[int64]*respCall{}
	return out
}

func (s *openAIToResponsesStream) Event(ev port.SSEEvent) ([]byte, error) {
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
		if t := firstNonEmptyStr(asString(d["reasoning_content"]), asString(d["reasoning"])); t != "" {
			out = append(out, s.think(t)...)
		}
		if t := asString(d["content"]); t != "" {
			if !s.msgOpen {
				out = append(out, s.closeThink()...)
				out = append(out, s.closeCalls()...)
				s.msgIndex = s.nextIndex()
				s.msgOpen = true
				s.msgText.Reset()
				itemID := "msg_" + s.id[5:]
				out = append(out, s.emit("response.output_item.added", map[string]any{"output_index": s.msgIndex,
					"item": map[string]any{"type": "message", "id": itemID, "role": "assistant", "status": "in_progress", "content": []any{}}})...)
				out = append(out, s.emit("response.content_part.added", map[string]any{"item_id": itemID, "output_index": s.msgIndex,
					"content_index": 0, "part": map[string]any{"type": "output_text", "text": "", "annotations": []any{}}})...)
			}
			s.msgText.WriteString(t)
			out = append(out, s.emit("response.output_text.delta", map[string]any{"item_id": "msg_" + s.id[5:],
				"output_index": s.msgIndex, "content_index": 0, "delta": t})...)
		}
		for _, tcRaw := range asSlice(d["tool_calls"]) {
			tc := asMap(tcRaw)
			k := asInt(tc["index"])
			fn := asMap(tc["function"])
			c := s.calls[k]
			if c == nil {
				out = append(out, s.closeThink()...)
				out = append(out, s.closeMessage()...)
				c = &respCall{outputIndex: s.nextIndex(), callID: asString(tc["id"]), name: asString(fn["name"])}
				c.itemID = "fc_" + itoaInt(c.outputIndex) + "_" + s.id[5:]
				s.calls[k] = c
				s.order = append(s.order, k)
				out = append(out, s.emit("response.output_item.added", map[string]any{"output_index": c.outputIndex,
					"item": s.tools.restore(map[string]any{"type": "function_call", "id": c.itemID, "call_id": c.callID, "name": c.name,
						"arguments": "", "status": "in_progress"})})...)
			}
			if a := asString(fn["arguments"]); a != "" {
				c.args.WriteString(a)
				if s.tools.custom(c.name) {
					continue
				}
				out = append(out, s.emit("response.function_call_arguments.delta", map[string]any{"item_id": c.itemID,
					"output_index": c.outputIndex, "delta": a})...)
			}
		}
		if f := asString(ch["finish_reason"]); f != "" {
			s.finish = f
		}
	}
	return out, nil
}

func (s *openAIToResponsesStream) final() []byte {
	if s.done {
		return nil
	}
	s.done = true
	out := s.start()
	out = append(out, s.closeThink()...)
	out = append(out, s.closeMessage()...)
	out = append(out, s.closeCalls()...)
	status, typ := "completed", "response.completed"
	if s.finish == "length" {
		status, typ = "incomplete", "response.incomplete"
	}
	return append(out, s.emit(typ, map[string]any{"response": s.responseObj(status, s.output)})...)
}

func (s *openAIToResponsesStream) Finish() []byte          { return s.final() }
func (s *openAIToResponsesStream) Usage() usage.TokenUsage { return s.u }

// ---- shared helpers ----

// chunkWriter builds OpenAI chat.completion.chunk frames.
type chunkWriter struct {
	model   string
	id      string
	created int64
}

func newChunkWriter(model string) *chunkWriter {
	return &chunkWriter{model: model, created: time.Now().Unix(), id: "chatcmpl-" + time.Now().Format("20060102150405.000000")}
}

func (w *chunkWriter) chunk(delta map[string]any, finish any) []byte {
	return sseData(map[string]any{
		"id": w.id, "object": "chat.completion.chunk", "created": w.created, "model": w.model,
		"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
	})
}

// final emits the finish chunk followed by a usage-only chunk.
func (w *chunkWriter) final(finish string, u usage.TokenUsage) []byte {
	out := w.chunk(map[string]any{}, finish)
	return append(out, sseData(map[string]any{
		"id": w.id, "object": "chat.completion.chunk", "created": w.created, "model": w.model,
		"choices": []any{}, "usage": openAIUsageObject(u),
	})...)
}

func firstNonEmptyStr(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func itoaInt(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
