package translator

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

// Google Gemini generateContent ⇄ Chat Completions.

func geminiUsage(m map[string]any) usage.TokenUsage {
	if m == nil {
		return usage.TokenUsage{}
	}
	t := usage.TokenUsage{
		Prompt:     asInt(m["promptTokenCount"]),
		Completion: asInt(m["candidatesTokenCount"]) + asInt(m["thoughtsTokenCount"]),
		CacheRead:  asInt(m["cachedContentTokenCount"]),
		Reasoning:  asInt(m["thoughtsTokenCount"]),
	}
	t.Prompt -= t.CacheRead
	if t.Prompt < 0 {
		t.Prompt = 0
	}
	return t
}

func geminiUsageObject(u usage.TokenUsage) map[string]any {
	prompt := u.Prompt + u.CacheRead + u.CacheWrite
	m := map[string]any{"promptTokenCount": prompt, "candidatesTokenCount": max(0, u.Completion-u.Reasoning), "totalTokenCount": prompt + u.Completion}
	if u.Reasoning > 0 {
		m["thoughtsTokenCount"] = u.Reasoning
	}
	if u.CacheRead > 0 {
		m["cachedContentTokenCount"] = u.CacheRead
	}
	return m
}

var geminiFinishToOpenAI = map[string]string{
	"STOP": "stop", "MAX_TOKENS": "length", "SAFETY": "content_filter", "RECITATION": "content_filter",
	"BLOCKLIST": "content_filter", "PROHIBITED_CONTENT": "content_filter", "SPII": "content_filter",
	"MALFORMED_FUNCTION_CALL": "stop",
}

var openAIFinishToGemini = map[string]string{
	"stop": "STOP", "length": "MAX_TOKENS", "content_filter": "SAFETY", "tool_calls": "STOP",
}

// ===================== request =====================

func geminiToOpenAIRequest(model string, body map[string]any, stream bool) map[string]any {
	out := map[string]any{"model": model, "stream": stream}
	if gc := asMap(body["generationConfig"]); gc != nil {
		copyIfSet(out, gc, "maxOutputTokens", "max_tokens")
		if e := geminiThinkingToEffort(gc); e != "" {
			out["reasoning_effort"] = e
		}
		copyIfSet(out, gc, "temperature", "temperature")
		copyIfSet(out, gc, "topP", "top_p")
		copyIfSet(out, gc, "stopSequences", "stop")
		if asString(gc["responseMimeType"]) == "application/json" {
			if schema := gc["responseSchema"]; schema != nil {
				out["response_format"] = map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "response", "schema": schema}}
			} else if schema := gc["responseJsonSchema"]; schema != nil {
				out["response_format"] = map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "response", "schema": schema}}
			} else {
				out["response_format"] = map[string]any{"type": "json_object"}
			}
		}
	}

	var messages []any
	if sys := geminiText(asMap(body["systemInstruction"])); sys != "" {
		messages = append(messages, map[string]any{"role": "system", "content": sys})
	}
	// Gemini function calls carry no id (older API) → assign ids and match
	// responses by name, in order.
	pending := map[string][]string{}
	callN := 0
	for _, cRaw := range asSlice(body["contents"]) {
		c := asMap(cRaw)
		role := asString(c["role"])
		var parts []any
		var toolCalls []any
		var toolMsgs []any
		for _, pRaw := range asSlice(c["parts"]) {
			p := asMap(pRaw)
			switch {
			case p["text"] != nil:
				if thought, _ := p["thought"].(bool); thought {
					continue
				}
				parts = append(parts, map[string]any{"type": "text", "text": asString(p["text"])})
			case p["inlineData"] != nil:
				d := asMap(p["inlineData"])
				parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{
					"url": "data:" + asString(d["mimeType"]) + ";base64," + asString(d["data"])}})
			case p["fileData"] != nil:
				parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{"url": asString(asMap(p["fileData"])["fileUri"])}})
			case p["functionCall"] != nil:
				fc := asMap(p["functionCall"])
				id := asString(fc["id"])
				if id == "" {
					id = "call_" + itoaInt(callN)
					callN++
				}
				name := asString(fc["name"])
				pending[name] = append(pending[name], id)
				args, _ := json.Marshal(fc["args"])
				if string(args) == "null" {
					args = []byte("{}")
				}
				toolCalls = append(toolCalls, map[string]any{"id": id, "type": "function",
					"function": map[string]any{"name": name, "arguments": string(args)}})
			case p["functionResponse"] != nil:
				fr := asMap(p["functionResponse"])
				name := asString(fr["name"])
				id := asString(fr["id"])
				if id == "" && len(pending[name]) > 0 {
					id, pending[name] = pending[name][0], pending[name][1:]
				}
				resp, _ := json.Marshal(fr["response"])
				toolMsgs = append(toolMsgs, map[string]any{"role": "tool", "tool_call_id": id, "content": string(resp)})
			}
		}
		messages = append(messages, toolMsgs...)
		if len(parts) == 0 && len(toolCalls) == 0 {
			continue
		}
		if role == "model" {
			m := map[string]any{"role": "assistant", "content": joinTextParts(parts)}
			if len(toolCalls) > 0 {
				m["tool_calls"] = toolCalls
			}
			messages = append(messages, m)
			continue
		}
		if onlyText(parts) {
			messages = append(messages, map[string]any{"role": "user", "content": joinTextParts(parts)})
		} else {
			messages = append(messages, map[string]any{"role": "user", "content": parts})
		}
	}
	if messages == nil {
		messages = []any{}
	}
	out["messages"] = messages

	var tools []any
	for _, tRaw := range asSlice(body["tools"]) {
		for _, fdRaw := range asSlice(asMap(tRaw)["functionDeclarations"]) {
			fd := asMap(fdRaw)
			params := fd["parameters"]
			if params == nil {
				params = fd["parametersJsonSchema"]
			}
			if params == nil {
				params = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			fn := map[string]any{"name": asString(fd["name"]), "parameters": lowerSchemaTypes(params)}
			if d := asString(fd["description"]); d != "" {
				fn["description"] = d
			}
			tools = append(tools, map[string]any{"type": "function", "function": fn})
		}
	}
	if len(tools) > 0 {
		out["tools"] = tools
	}
	if fcc := asMap(asMap(body["toolConfig"])["functionCallingConfig"]); fcc != nil {
		switch strings.ToUpper(asString(fcc["mode"])) {
		case "AUTO":
			out["tool_choice"] = "auto"
		case "NONE":
			out["tool_choice"] = "none"
		case "ANY":
			if names := asSlice(fcc["allowedFunctionNames"]); len(names) == 1 {
				out["tool_choice"] = map[string]any{"type": "function", "function": map[string]any{"name": asString(names[0])}}
			} else {
				out["tool_choice"] = "required"
			}
		}
	}
	return out
}

func geminiText(content map[string]any) string {
	var parts []string
	for _, pRaw := range asSlice(content["parts"]) {
		if t := asString(asMap(pRaw)["text"]); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n")
}

// geminiSafety turns Gemini's own content filters off, as every other API here
// has none.
var geminiSafety = func() []any {
	var out []any
	for _, c := range []string{"HATE_SPEECH", "DANGEROUS_CONTENT", "SEXUALLY_EXPLICIT", "HARASSMENT", "CIVIC_INTEGRITY"} {
		out = append(out, map[string]any{"category": "HARM_CATEGORY_" + c, "threshold": "OFF"})
	}
	return out
}()

func openAIToGeminiRequest(model string, body map[string]any, stream bool) map[string]any {
	out := map[string]any{"safetySettings": geminiSafety}
	gc := map[string]any{}
	if mt := asInt(body["max_tokens"]); mt > 0 {
		gc["maxOutputTokens"] = mt
	} else if mt := asInt(body["max_completion_tokens"]); mt > 0 {
		gc["maxOutputTokens"] = mt
	}
	copyIfSet(gc, body, "temperature", "temperature")
	copyIfSet(gc, body, "top_p", "topP")
	copyIfSet(gc, body, "top_k", "topK")
	if IsGemini4Model(model) { // it refuses the sampling settings
		delete(gc, "temperature")
		delete(gc, "topP")
		delete(gc, "topK")
	}
	switch s := body["stop"].(type) {
	case string:
		gc["stopSequences"] = []any{s}
	case []any:
		gc["stopSequences"] = s
	}
	if rf := asMap(body["response_format"]); rf != nil {
		switch asString(rf["type"]) {
		case "json_schema":
			gc["responseMimeType"] = "application/json"
			if schema := asMap(rf["json_schema"])["schema"]; schema != nil {
				gc["responseSchema"] = cleanGeminiSchema(schema)
			}
		case "json_object":
			gc["responseMimeType"] = "application/json"
		}
	}
	applyGeminiThinking(model, gc, asString(body["reasoning_effort"]))
	if len(gc) > 0 {
		out["generationConfig"] = gc
	}

	// Results by call id. An id may come back in a later turn, so each call
	// takes the oldest result nobody took yet.
	results := map[string][]any{}
	msgs := asSlice(body["messages"])
	for _, raw := range msgs {
		if msg := asMap(raw); asString(msg["role"]) == "tool" {
			id := asString(msg["tool_call_id"])
			results[id] = append(results[id], msg["content"])
		}
	}
	usedIDs := map[string]bool{}
	var system []string
	var contents []map[string]any
	push := func(role string, parts []any) {
		if len(parts) == 0 {
			return
		}
		if n := len(contents); n > 0 && contents[n-1]["role"] == role {
			contents[n-1]["parts"] = append(contents[n-1]["parts"].([]any), parts...)
			return
		}
		contents = append(contents, map[string]any{"role": role, "parts": parts})
	}
	for n, raw := range msgs {
		msg := asMap(raw)
		switch asString(msg["role"]) {
		case "system", "developer":
			if t := textOf(msg["content"]); t != "" {
				system = append(system, t)
			}
		case "user":
			push("user", openAIContentToGemini(msg["content"]))
		case "assistant":
			var parts []any
			if t := textOf(msg["content"]); t != "" {
				parts = append(parts, map[string]any{"text": t})
			}
			var answers []any
			answered := n < len(msgs)-1
			for i, tcRaw := range asSlice(msg["tool_calls"]) {
				tc := asMap(tcRaw)
				fn := asMap(tc["function"])
				var args any = map[string]any{}
				if a := asString(fn["arguments"]); a != "" {
					_ = json.Unmarshal([]byte(a), &args)
				}
				// Gemini wants every id once in the whole history.
				origID := asString(tc["id"])
				id := origID
				for k := 2; id != "" && usedIDs[id]; k++ {
					id = origID + "-" + strconv.Itoa(k)
				}
				usedIDs[id] = true
				name := SanitizeGeminiFunctionName(asString(fn["name"]))
				call := map[string]any{"name": name, "args": args}
				answer := map[string]any{"name": name, "response": map[string]any{"result": ""}}
				if id != "" {
					call["id"], answer["id"] = id, id
				}
				part := map[string]any{"functionCall": call}
				if sig := geminiCallSignature(origID, model, i == 0); sig != "" {
					part["thoughtSignature"] = sig
				}
				parts = append(parts, part)
				if q := results[origID]; len(q) > 0 {
					results[origID], answered = q[1:], true
					answer["response"] = geminiToolResult(textOf(q[0]))
				}
				answers = append(answers, map[string]any{"functionResponse": answer})
			}
			push("model", parts)
			if answered { // a call without a result gets an empty one: the counts must match
				push("user", answers)
			}
		}
	}
	if len(contents) == 0 && len(system) > 0 {
		push("user", []any{map[string]any{"text": strings.Join(system, "\n")}})
		system = nil
	}
	contents = userEnds(contents)
	if len(system) > 0 {
		out["systemInstruction"] = map[string]any{"role": "user", "parts": []any{map[string]any{"text": strings.Join(system, "\n")}}}
	}
	if contents == nil {
		contents = []map[string]any{}
	}
	out["contents"] = contents

	var decls []any
	for _, tRaw := range asSlice(body["tools"]) {
		fn := asMap(asMap(tRaw)["function"])
		if fn == nil {
			continue
		}
		d := map[string]any{"name": SanitizeGeminiFunctionName(asString(fn["name"]))}
		if desc := asString(fn["description"]); desc != "" {
			d["description"] = desc
		}
		if p := fn["parameters"]; p != nil {
			d["parameters"] = cleanGeminiSchema(p)
		}
		decls = append(decls, d)
	}
	if len(decls) > 0 {
		out["tools"] = []any{map[string]any{"functionDeclarations": decls}}
	}
	switch tc := body["tool_choice"].(type) {
	case string:
		mode := map[string]string{"auto": "AUTO", "none": "NONE", "required": "ANY"}[tc]
		if mode != "" {
			out["toolConfig"] = map[string]any{"functionCallingConfig": map[string]any{"mode": mode}}
		}
	case map[string]any:
		if name := asString(asMap(tc["function"])["name"]); name != "" {
			out["toolConfig"] = map[string]any{"functionCallingConfig": map[string]any{"mode": "ANY", "allowedFunctionNames": []any{SanitizeGeminiFunctionName(name)}}}
		}
	}
	return out
}

// geminiToolResult wraps a tool's output the way Gemini expects it.
func geminiToolResult(content string) map[string]any {
	var v any
	if json.Unmarshal([]byte(content), &v) != nil || v == nil {
		v = content
	}
	switch v.(type) {
	case map[string]any, []any:
	default:
		v = map[string]any{"result": v}
	}
	return map[string]any{"result": v}
}

// userEnds makes the conversation start and end with the user, as Gemini requires.
func userEnds(contents []map[string]any) []map[string]any {
	if len(contents) == 0 {
		return contents
	}
	if contents[0]["role"] != "user" {
		contents = append([]map[string]any{{"role": "user", "parts": []any{map[string]any{"text": "..."}}}}, contents...)
	}
	last := contents[len(contents)-1]
	if last["role"] != "model" {
		return contents
	}
	var parts []any
	for _, p := range asSlice(last["parts"]) {
		if call := asMap(asMap(p)["functionCall"]); call != nil {
			answer := map[string]any{"name": call["name"], "response": map[string]any{"result": "Continue."}}
			if call["id"] != nil {
				answer["id"] = call["id"]
			}
			parts = append(parts, map[string]any{"functionResponse": answer})
		}
	}
	if parts == nil {
		parts = []any{map[string]any{"text": "Continue."}}
	}
	return append(contents, map[string]any{"role": "user", "parts": parts})
}

func openAIContentToGemini(content any) []any {
	switch c := content.(type) {
	case string:
		if c == "" {
			return nil
		}
		return []any{map[string]any{"text": c}}
	case []any:
		var out []any
		for _, pRaw := range c {
			p := asMap(pRaw)
			switch asString(p["type"]) {
			case "text":
				out = append(out, map[string]any{"text": asString(p["text"])})
			case "image_url":
				url := asString(asMap(p["image_url"])["url"])
				if strings.HasPrefix(url, "data:") {
					meta, data, ok := strings.Cut(url[len("data:"):], ",")
					if ok {
						mime, _, _ := strings.Cut(meta, ";")
						out = append(out, map[string]any{"inlineData": map[string]any{"mimeType": mime, "data": data}})
					}
				} else if url != "" {
					out = append(out, map[string]any{"fileData": map[string]any{"mimeType": guessImageMime(url), "fileUri": url}})
				}
			}
		}
		return out
	}
	return nil
}

func guessImageMime(url string) string {
	u := strings.ToLower(url)
	switch {
	case strings.HasSuffix(u, ".png"):
		return "image/png"
	case strings.HasSuffix(u, ".webp"):
		return "image/webp"
	case strings.HasSuffix(u, ".gif"):
		return "image/gif"
	}
	return "image/jpeg"
}

// geminiSchemaKeys is the JSON-schema subset Gemini's function declarations accept.
var geminiSchemaKeys = map[string]bool{
	"type": true, "format": true, "description": true, "nullable": true, "enum": true, "properties": true,
	"required": true, "items": true, "minItems": true, "maxItems": true, "minimum": true, "maximum": true,
	"anyOf": true, "minLength": true, "maxLength": true, "pattern": true, "title": true, "propertyOrdering": true,
}

// cleanGeminiSchema drops unsupported keywords ($schema, additionalProperties, …)
// and turns ["string","null"] type unions into type + nullable.
func cleanGeminiSchema(v any) any {
	switch s := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range s {
			if !geminiSchemaKeys[k] {
				continue
			}
			switch k {
			case "properties":
				props := map[string]any{}
				for name, pv := range asMap(val) {
					props[name] = cleanGeminiSchema(pv)
				}
				out[k] = props
			case "items":
				out[k] = cleanGeminiSchema(val)
			case "anyOf":
				var alts []any
				for _, a := range asSlice(val) {
					alts = append(alts, cleanGeminiSchema(a))
				}
				out[k] = alts
			case "type":
				if types, ok := val.([]any); ok {
					for _, t := range types {
						if asString(t) == "null" {
							out["nullable"] = true
						} else if out["type"] == nil {
							out["type"] = t
						}
					}
				} else {
					out[k] = val
				}
			default:
				out[k] = val
			}
		}
		return out
	case []any:
		var out []any
		for _, x := range s {
			out = append(out, cleanGeminiSchema(x))
		}
		return out
	}
	return v
}

// lowerSchemaTypes converts Gemini's upper-case types ("OBJECT") to JSON schema.
func lowerSchemaTypes(v any) any {
	switch s := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range s {
			if k == "type" {
				if t, ok := val.(string); ok {
					out[k] = strings.ToLower(t)
					continue
				}
			}
			out[k] = lowerSchemaTypes(val)
		}
		return out
	case []any:
		out := make([]any, len(s))
		for i, x := range s {
			out[i] = lowerSchemaTypes(x)
		}
		return out
	}
	return v
}

// ===================== response =====================

func geminiToOpenAIResponse(v map[string]any, model string) map[string]any {
	var text, reasoning strings.Builder
	var toolCalls []any
	finish := "stop"
	if cands := asSlice(v["candidates"]); len(cands) > 0 {
		c := asMap(cands[0])
		for _, pRaw := range asSlice(asMap(c["content"])["parts"]) {
			p := asMap(pRaw)
			switch {
			case p["functionCall"] != nil:
				fc := asMap(p["functionCall"])
				args, _ := json.Marshal(fc["args"])
				id := firstNonEmptyStr(asString(fc["id"]), newCallID())
				rememberGeminiCall(id, p)
				toolCalls = append(toolCalls, map[string]any{"id": id, "type": "function",
					"function": map[string]any{"name": asString(fc["name"]), "arguments": string(args)}})
			case p["text"] != nil:
				if thought, _ := p["thought"].(bool); thought {
					reasoning.WriteString(asString(p["text"]))
				} else {
					text.WriteString(asString(p["text"]))
				}
			}
		}
		finish = mapStop(geminiFinishToOpenAI, asString(c["finishReason"]), "stop")
	}
	if len(toolCalls) > 0 && finish == "stop" {
		finish = "tool_calls"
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
		"id": "chatcmpl-" + firstNonEmptyStr(asString(v["responseId"]), time.Now().Format("20060102150405")), "object": "chat.completion",
		"created": time.Now().Unix(), "model": model,
		"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": finish}},
		"usage":   openAIUsageObject(geminiUsage(asMap(v["usageMetadata"]))),
	}
}

func openAIToGeminiResponse(v map[string]any, model string) map[string]any {
	var parts []any
	finish := "STOP"
	if choices := asSlice(v["choices"]); len(choices) > 0 {
		ch := asMap(choices[0])
		msg := asMap(ch["message"])
		if r := asString(msg["reasoning_content"]); r != "" {
			parts = append(parts, map[string]any{"text": r, "thought": true})
		}
		if t := textOf(msg["content"]); t != "" {
			parts = append(parts, map[string]any{"text": t})
		}
		for _, tcRaw := range asSlice(msg["tool_calls"]) {
			fn := asMap(asMap(tcRaw)["function"])
			var args any = map[string]any{}
			_ = json.Unmarshal([]byte(asString(fn["arguments"])), &args)
			parts = append(parts, map[string]any{"functionCall": map[string]any{"name": asString(fn["name"]), "args": args}})
		}
		finish = mapStop(openAIFinishToGemini, asString(ch["finish_reason"]), "STOP")
	}
	if parts == nil {
		parts = []any{}
	}
	return map[string]any{
		"candidates":    []any{map[string]any{"content": map[string]any{"role": "model", "parts": parts}, "finishReason": finish, "index": 0}},
		"usageMetadata": geminiUsageObject(openAIUsage(v)),
		"modelVersion":  model,
	}
}

// ===================== stream: Gemini chunks → OpenAI chunks =====================

type geminiToOpenAIStream struct {
	base    *chunkWriter
	started bool
	tools   int
	finish  string
	u       usage.TokenUsage
	done    bool
}

func newGeminiToOpenAIStream(model string) *geminiToOpenAIStream {
	return &geminiToOpenAIStream{base: newChunkWriter(model)}
}

func (s *geminiToOpenAIStream) Event(ev port.SSEEvent) ([]byte, error) {
	v, ok := ev.Object()
	if !ok {
		return nil, nil
	}
	v = unwrapEnvelope(v)
	var out []byte
	if !s.started {
		s.started = true
		out = s.base.chunk(map[string]any{"role": "assistant", "content": ""}, nil)
	}
	if m := asMap(v["usageMetadata"]); m != nil {
		s.u = geminiUsage(m)
	}
	if e := asMap(v["error"]); e != nil {
		return append(out, sseData(map[string]any{"error": map[string]any{"message": asString(e["message"]), "type": "upstream_error"}})...), nil
	}
	cands := asSlice(v["candidates"])
	if len(cands) == 0 {
		return out, nil
	}
	c := asMap(cands[0])
	for _, pRaw := range asSlice(asMap(c["content"])["parts"]) {
		p := asMap(pRaw)
		switch {
		case p["functionCall"] != nil:
			fc := asMap(p["functionCall"])
			args, _ := json.Marshal(fc["args"])
			id := firstNonEmptyStr(asString(fc["id"]), newCallID())
			rememberGeminiCall(id, p)
			out = append(out, s.base.chunk(map[string]any{"tool_calls": []any{map[string]any{"index": s.tools, "id": id, "type": "function",
				"function": map[string]any{"name": asString(fc["name"]), "arguments": string(args)}}}}, nil)...)
			s.tools++
		case p["text"] != nil:
			key := "content"
			if thought, _ := p["thought"].(bool); thought {
				key = "reasoning_content"
			}
			if t := asString(p["text"]); t != "" {
				out = append(out, s.base.chunk(map[string]any{key: t}, nil)...)
			}
		}
	}
	if fr := asString(c["finishReason"]); fr != "" {
		s.finish = mapStop(geminiFinishToOpenAI, fr, "stop")
	}
	return out, nil
}

func (s *geminiToOpenAIStream) Finish() []byte {
	if s.done {
		return nil
	}
	s.done = true
	finish := firstNonEmptyStr(s.finish, "stop")
	if s.tools > 0 && finish == "stop" {
		finish = "tool_calls"
	}
	return append(s.base.final(finish, s.u), []byte("data: [DONE]\n\n")...)
}

func (s *geminiToOpenAIStream) Usage() usage.TokenUsage { return s.u }

// ===================== stream: OpenAI chunks → Gemini chunks =====================

type openAIToGeminiStream struct {
	model  string
	calls  map[int64]*geminiCall
	order  []int64
	finish string
	u      usage.TokenUsage
	done   bool
}

type geminiCall struct {
	name string
	args strings.Builder
}

func newOpenAIToGeminiStream(model string) *openAIToGeminiStream {
	return &openAIToGeminiStream{model: model, calls: map[int64]*geminiCall{}}
}

func (s *openAIToGeminiStream) chunk(parts []any, finish string, withUsage bool) []byte {
	cand := map[string]any{"content": map[string]any{"role": "model", "parts": parts}, "index": 0}
	if finish != "" {
		cand["finishReason"] = finish
	}
	v := map[string]any{"candidates": []any{cand}, "modelVersion": s.model}
	if withUsage {
		v["usageMetadata"] = geminiUsageObject(s.u)
	}
	return sseData(v)
}

func (s *openAIToGeminiStream) Event(ev port.SSEEvent) ([]byte, error) {
	if ev.Data == "[DONE]" {
		return s.final(), nil
	}
	v, ok := ev.Object()
	if !ok {
		return nil, nil
	}
	if v["usage"] != nil {
		s.u = openAIUsage(v)
	}
	var out []byte
	for _, chRaw := range asSlice(v["choices"]) {
		ch := asMap(chRaw)
		d := asMap(ch["delta"])
		var parts []any
		if r := asString(d["reasoning_content"]); r != "" {
			parts = append(parts, map[string]any{"text": r, "thought": true})
		}
		if t := asString(d["content"]); t != "" {
			parts = append(parts, map[string]any{"text": t})
		}
		if len(parts) > 0 {
			out = append(out, s.chunk(parts, "", false)...)
		}
		// Gemini sends whole function calls: buffer argument fragments.
		for _, tcRaw := range asSlice(d["tool_calls"]) {
			tc := asMap(tcRaw)
			k := asInt(tc["index"])
			c := s.calls[k]
			if c == nil {
				c = &geminiCall{}
				s.calls[k] = c
				s.order = append(s.order, k)
			}
			fn := asMap(tc["function"])
			if n := asString(fn["name"]); n != "" {
				c.name = n
			}
			c.args.WriteString(asString(fn["arguments"]))
		}
		if f := asString(ch["finish_reason"]); f != "" {
			s.finish = f
		}
	}
	return out, nil
}

func (s *openAIToGeminiStream) final() []byte {
	if s.done {
		return nil
	}
	s.done = true
	var parts []any
	for _, k := range s.order {
		c := s.calls[k]
		var args any = map[string]any{}
		_ = json.Unmarshal([]byte(c.args.String()), &args)
		parts = append(parts, map[string]any{"functionCall": map[string]any{"name": c.name, "args": args}})
	}
	if parts == nil {
		parts = []any{}
	}
	return s.chunk(parts, mapStop(openAIFinishToGemini, s.finish, "STOP"), true)
}

func (s *openAIToGeminiStream) Finish() []byte          { return s.final() }
func (s *openAIToGeminiStream) Usage() usage.TokenUsage { return s.u }
