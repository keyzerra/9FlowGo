package translator

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Antigravity (Cloud Code envelope around Gemini). Ports of 9router
// translator/request/antigravity-to-openai.js, the antigravity half of
// openai-to-gemini.js, formats/gemini.js and the Gemini branches of
// concerns/thinkingUnified.js. The executor fills in project, session and
// request ids.

// unwrapEnvelope returns the payload of a {response: …} reply.
func unwrapEnvelope(v map[string]any) map[string]any {
	if v["candidates"] == nil {
		if r := asMap(v["response"]); r != nil {
			return r
		}
	}
	return v
}

// ===================== antigravity → openai =====================

const (
	maxTokensCeiling = 64000 // DEFAULT_MAX_TOKENS
	minToolTokens    = 32000 // DEFAULT_MIN_TOKENS
)

func antigravityToOpenAIRequest(model string, body map[string]any, stream bool) (map[string]any, error) {
	req := asMap(body["request"])
	if req == nil {
		req = body
	}
	out := map[string]any{"model": model, "stream": stream}
	if gc := asMap(req["generationConfig"]); gc != nil {
		if mt := asInt(gc["maxOutputTokens"]); mt > 0 {
			if len(asSlice(req["tools"])) > 0 {
				mt = max(mt, minToolTokens)
			}
			out["max_tokens"] = min(mt, maxTokensCeiling)
		}
		copyIfSet(out, gc, "temperature", "temperature")
		copyIfSet(out, gc, "topP", "top_p")
		copyIfSet(out, gc, "topK", "top_k")
		switch b := asInt(asMap(gc["thinkingConfig"])["thinkingBudget"]); {
		case b <= 0:
		case b <= 2048:
			out["reasoning_effort"] = "low"
		case b <= 16384:
			out["reasoning_effort"] = "medium"
		default:
			out["reasoning_effort"] = "high"
		}
	}
	messages := []any{}
	system := asString(req["systemInstruction"])
	for _, p := range asSlice(asMap(req["systemInstruction"])["parts"]) {
		system += asString(asMap(p)["text"])
	}
	if system != "" {
		messages = append(messages, map[string]any{"role": "system", "content": system})
	}
	for _, c := range asSlice(req["contents"]) {
		msgs, err := antigravityContent(asMap(c))
		if err != nil {
			return nil, err
		}
		messages = append(messages, msgs...)
	}
	out["messages"] = messages
	if groups, ok := req["tools"].([]any); ok {
		tools := []any{}
		for _, g := range groups {
			for _, f := range asSlice(asMap(g)["functionDeclarations"]) {
				fn := asMap(f)
				params := normalizeSchemaTypes(fn["parameters"])
				if params == nil {
					params = map[string]any{"type": "object", "properties": map[string]any{}}
				}
				tools = append(tools, map[string]any{"type": "function", "function": map[string]any{
					"name": fn["name"], "description": asString(fn["description"]), "parameters": params}})
			}
		}
		out["tools"] = tools
	}
	return out, nil
}

// normalizeSchemaTypes lowercases Gemini type names and drops enumDescriptions.
func normalizeSchemaTypes(v any) any {
	s := asMap(v)
	if s == nil {
		return v
	}
	out := make(map[string]any, len(s))
	for k, val := range s {
		switch k {
		case "enumDescriptions":
			continue
		case "type":
			if t, ok := val.(string); ok {
				val = strings.ToLower(t)
			}
		case "items":
			val = normalizeSchemaTypes(val)
		case "properties":
			if props := asMap(val); props != nil {
				m := make(map[string]any, len(props))
				for name, p := range props {
					m[name] = normalizeSchemaTypes(p)
				}
				val = m
			}
		}
		out[k] = val
	}
	return out
}

func antigravityContent(c map[string]any) ([]any, error) {
	list, ok := c["parts"].([]any)
	if !ok {
		return nil, nil
	}
	role := asString(c["role"])
	if role == "model" {
		role = "assistant"
	}
	var parts, calls, results []any
	reasoning := ""
	for _, raw := range list {
		p := asMap(raw)
		text, hasText := p["text"].(string)
		if thought, _ := p["thought"].(bool); thought && text != "" {
			reasoning += text
			continue
		}
		if text != "" {
			parts = append(parts, map[string]any{"type": "text", "text": text})
		}
		if hasText && asString(p["thoughtSignature"]) != "" {
			continue
		}
		if d := asMap(p["inlineData"]); d != nil {
			part, err := inlineDataPart(d)
			if err != nil {
				return nil, err
			}
			parts = append(parts, part)
		}
		if fc := asMap(p["functionCall"]); fc != nil {
			args := fc["args"]
			if args == nil {
				args = map[string]any{}
			}
			name := asString(fc["name"])
			calls = append(calls, map[string]any{"id": firstNonEmptyStr(asString(fc["id"]), "call_"+name), "type": "function",
				"function": map[string]any{"name": name, "arguments": compactJSON(args)}})
		}
		if fr := asMap(p["functionResponse"]); fr != nil {
			resp := fr["response"]
			if r := asMap(resp)["result"]; truthy(r) {
				resp = r
			}
			if !truthy(resp) {
				resp = map[string]any{}
			}
			results = append(results, map[string]any{"role": "tool",
				"tool_call_id": firstNonEmptyStr(asString(fr["id"]), "call_"+asString(fr["name"])), "content": compactJSON(resp)})
		}
	}
	if len(parts) == 0 && len(calls) == 0 && reasoning == "" {
		return results, nil
	}
	if len(results) > 0 || len(calls) > 0 {
		role = "assistant"
	}
	msg := map[string]any{"role": role}
	if len(parts) == 1 && asMap(parts[0])["type"] == "text" {
		msg["content"] = asMap(parts[0])["text"]
	} else if len(parts) > 0 {
		msg["content"] = parts
	}
	if reasoning != "" {
		msg["reasoning_content"] = reasoning
	}
	if len(calls) > 0 {
		msg["tool_calls"] = calls
	}
	return append(results, msg), nil
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case bool:
		return x
	case float64:
		return x != 0
	}
	return true
}

// compactJSON is JSON.stringify: no HTML escaping, no trailing newline.
func compactJSON(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return strings.TrimSuffix(b.String(), "\n")
}

var inlineCharset = regexp.MustCompile(`(?i);\s*charset\s*=\s*"?([^";\s]+)`)

func inlineDataPart(d map[string]any) (map[string]any, error) {
	raw := asString(d["mimeType"])
	mime, _, _ := strings.Cut(raw, ";")
	mime = strings.ToLower(strings.TrimSpace(mime))
	data, ok := d["data"].(string)
	if !ok {
		return nil, errors.New("Invalid inline data payload")
	}
	if strings.HasPrefix(mime, "image/") {
		return map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:" + mime + ";base64," + data}}, nil
	}
	switch {
	case strings.HasPrefix(mime, "text/"), strings.HasSuffix(mime, "+json"), strings.HasSuffix(mime, "+xml"),
		mime == "application/json", mime == "application/xml", mime == "application/yaml", mime == "application/x-yaml":
	default:
		return nil, errors.New("Unsupported inline data media type")
	}
	charset := "utf-8"
	if m := inlineCharset.FindStringSubmatch(raw); m != nil {
		charset = m[1]
	}
	b, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		b, err = base64.RawStdEncoding.DecodeString(data)
	}
	if err == nil {
		var text string
		if text, err = decodeCharset(charset, b); err == nil {
			return map[string]any{"type": "text", "text": text}, nil
		}
	}
	return nil, errors.New("Invalid inline text data or charset")
}

// windows1252 maps 0x80–0x9F; WHATWG reads latin1 and ascii labels this way.
var windows1252 = [32]rune{0x20AC, 0x81, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021, 0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0x8D, 0x017D, 0x8F,
	0x90, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014, 0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0x9D, 0x017E, 0x0178}

// decodeCharset decodes strictly.
// ponytail: UTF-8/16 and Latin-1 only; legacy CJK/Cyrillic labels are a 400.
// Use golang.org/x/text/encoding/htmlindex if a client ever sends them.
func decodeCharset(label string, b []byte) (string, error) {
	switch strings.ToLower(label) {
	case "utf-8", "utf8":
		if !utf8.Valid(b) {
			return "", errors.New("invalid UTF-8")
		}
		return string(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))), nil
	case "utf-16", "utf-16le", "utf-16be":
		if len(b)%2 != 0 {
			return "", errors.New("invalid UTF-16")
		}
		units := make([]uint16, 0, len(b)/2)
		for i := 0; i < len(b); i += 2 {
			if strings.EqualFold(label, "utf-16be") {
				units = append(units, uint16(b[i])<<8|uint16(b[i+1]))
			} else {
				units = append(units, uint16(b[i+1])<<8|uint16(b[i]))
			}
		}
		if len(units) > 0 && units[0] == 0xFEFF {
			units = units[1:]
		}
		return string(utf16.Decode(units)), nil
	case "us-ascii", "ascii", "iso-8859-1", "latin1", "windows-1252", "cp1252":
		var sb strings.Builder
		for _, c := range b {
			if c >= 0x80 && c <= 0x9F {
				sb.WriteRune(windows1252[c-0x80])
			} else {
				sb.WriteRune(rune(c))
			}
		}
		return sb.String(), nil
	}
	return "", fmt.Errorf("unknown charset %s", label)
}

// ===================== openai → antigravity =====================

var (
	thinkingSuffix    = regexp.MustCompile(`^(.*)\(([^()]+)\)\s*$`)
	gemini4Model      = regexp.MustCompile(`(?i)(?:^|/)gemini-(?:4|helium)(?:$|[-.(])`)
	invalidFuncName   = regexp.MustCompile(`[^a-zA-Z0-9_.:\-]`)
	validFuncStart    = regexp.MustCompile(`^[a-zA-Z_]`)
	billingHeaderLine = regexp.MustCompile(`(?im)^x-anthropic-billing-header:[^\n]*(?:\r?\n)*`)
)

// IsGemini4Model mirrors isGemini4Model in providers/capabilities.js.
func IsGemini4Model(model string) bool { return gemini4Model.MatchString(model) }

// SanitizeGeminiFunctionName makes a name match [a-zA-Z_][a-zA-Z0-9_.:-]{0,63}.
func SanitizeGeminiFunctionName(name string) string {
	if name == "" {
		return "_unknown"
	}
	s := invalidFuncName.ReplaceAllString(name, "_")
	if !validFuncStart.MatchString(s) {
		s = "_" + s
	}
	return s[:min(len(s), 64)]
}

func toAntigravity(from shared.Format, model string, body map[string]any, stream bool) (map[string]any, error) {
	clean, override := parseThinkingSuffix(model)
	intent := extractThinking(body)
	var out map[string]any
	if from == shared.FormatAntigravity {
		out = body
		out["model"] = clean
	} else {
		pivot := body
		if from != shared.FormatOpenAI {
			budget := asInt(asMap(body["thinking"])["budget_tokens"])
			pivot = reqToOpenAI[from](clean, body, stream)
			if from == shared.FormatClaude {
				pivot["max_tokens"] = adjustClaudeMaxTokens(pivot, budget, int64(antigravityCaps(clean).maxOutput))
			}
		}
		out = openAIToAntigravityRequest(clean, pivot)
	}
	if override != nil {
		intent = override
	}
	applyAntigravityThinking(clean, out, intent)
	return out, nil
}

// adjustClaudeMaxTokens mirrors adjustMaxTokens on the Claude → OpenAI leg:
// room for tool arguments and for the thinking budget, capped at the model.
func adjustClaudeMaxTokens(body map[string]any, budget, ceiling int64) int64 {
	n := asInt(body["max_tokens"])
	if n == 0 {
		n = maxTokensCeiling
	}
	if len(asSlice(body["tools"])) > 0 {
		n = max(n, minToolTokens)
	}
	if budget > 0 && n <= budget {
		n = budget + 1024
	}
	return min(n, ceiling)
}

func openAIToAntigravityRequest(model string, body map[string]any) map[string]any {
	var req map[string]any
	if strings.Contains(strings.ToLower(model), "claude") {
		req = antigravityClaudeRequest(model, body)
	} else {
		req = antigravityGeminiRequest(model, body)
	}
	if tools := antigravityTools(body["tools"]); tools != nil {
		req["tools"] = tools
		req["toolConfig"] = map[string]any{"functionCallingConfig": map[string]any{"mode": "VALIDATED"}}
	}
	return map[string]any{"project": "", "model": model, "userAgent": "antigravity", "request": req}
}

func antigravityTools(v any) []any {
	decls := []any{}
	for _, raw := range asSlice(v) {
		t := asMap(raw)
		fn, schema := asMap(t["function"]), any(nil)
		if asString(t["name"]) != "" && t["input_schema"] != nil {
			fn, schema = t, t["input_schema"]
		} else if fn != nil {
			schema = fn["parameters"]
		} else {
			continue
		}
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		decls = append(decls, map[string]any{"name": SanitizeGeminiFunctionName(asString(fn["name"])),
			"description": asString(fn["description"]), "parameters": CleanJSONSchemaForAntigravity(schema)})
	}
	if len(decls) == 0 {
		return nil
	}
	return []any{map[string]any{"functionDeclarations": decls}}
}

func antigravityGeminiRequest(model string, body map[string]any) map[string]any {
	gc := map[string]any{}
	if !IsGemini4Model(model) {
		copyIfSet(gc, body, "temperature", "temperature")
		copyIfSet(gc, body, "top_p", "topP")
		copyIfSet(gc, body, "top_k", "topK")
	}
	copyIfSet(gc, body, "max_tokens", "maxOutputTokens")
	req := map[string]any{"generationConfig": gc}

	messages := asSlice(body["messages"])
	// An id is only unique within its turn: results queue per id and are
	// consumed in order, and repeated ids are renamed (#4273, #4532).
	results := map[string][]any{}
	names := map[string]string{}
	for _, raw := range messages {
		m := asMap(raw)
		if id := asString(m["tool_call_id"]); m["role"] == "tool" && id != "" {
			results[id] = append(results[id], m["content"])
		}
		for _, tc := range asSlice(m["tool_calls"]) {
			if n := asString(asMap(asMap(tc)["function"])["name"]); n != "" {
				names[asString(asMap(tc)["id"])] = n
			}
		}
	}
	used := map[string]bool{}
	unique := func(id string) string {
		if id == "" {
			return id
		}
		out := id
		for n := 2; used[out]; n++ {
			out = fmt.Sprintf("%s-%d", id, n)
		}
		used[out] = true
		return out
	}
	var contents []any
	for i, raw := range messages {
		m := asMap(raw)
		role := asString(m["role"])
		switch {
		case (role == "system" || role == "developer") && len(messages) > 1:
			req["systemInstruction"] = map[string]any{"role": "user", "parts": []any{map[string]any{"text": plainText(m["content"], "")}}}
		case role == "user", role == "system", role == "developer":
			if parts := geminiParts(m["content"]); len(parts) > 0 {
				contents = append(contents, map[string]any{"role": "user", "parts": parts})
			}
		case role == "assistant":
			var parts []any
			if t := plainText(m["content"], ""); t != "" {
				parts = append(parts, map[string]any{"text": t})
			}
			type callRef struct{ orig, emit, name string }
			var refs []callRef
			pending := false
			for _, tcRaw := range asSlice(m["tool_calls"]) {
				tc := asMap(tcRaw)
				if tc["type"] != "function" {
					continue
				}
				fn := asMap(tc["function"])
				ref := callRef{orig: asString(tc["id"]), name: asString(fn["name"])}
				ref.emit = unique(ref.orig)
				var args any
				_ = json.Unmarshal([]byte(firstNonEmptyStr(asString(fn["arguments"]), "{}")), &args)
				parts = append(parts, map[string]any{"functionCall": withID(ref.emit, map[string]any{
					"name": SanitizeGeminiFunctionName(ref.name), "args": args})})
				refs = append(refs, ref)
				pending = pending || len(results[ref.orig]) > 0
			}
			if len(parts) > 0 {
				contents = append(contents, map[string]any{"role": "model", "parts": parts})
			}
			if len(refs) == 0 || !pending && i == len(messages)-1 {
				continue
			}
			replies := make([]any, 0, len(refs))
			for _, ref := range refs {
				var content any = ""
				if q := results[ref.orig]; len(q) > 0 {
					content, results[ref.orig] = q[0], q[1:]
				}
				name := firstNonEmptyStr(ref.name, names[ref.orig], ref.orig)
				resp := content
				if s, ok := content.(string); ok {
					var v any
					if json.Unmarshal([]byte(s), &v) == nil && v != nil {
						resp = v
					}
				}
				if asMap(resp) == nil && (asSlice(resp) == nil || asSlice(content) != nil) {
					resp = map[string]any{"result": resp}
				}
				replies = append(replies, map[string]any{"functionResponse": withID(ref.emit, map[string]any{
					"name": SanitizeGeminiFunctionName(name), "response": map[string]any{"result": resp}})})
			}
			contents = append(contents, map[string]any{"role": "user", "parts": replies})
		}
	}
	req["contents"] = NormalizeGeminiContents(contents, model)
	return req
}

func withID(id string, m map[string]any) map[string]any {
	if id != "" {
		m["id"] = id
	}
	return m
}

func plainText(content any, sep string) string {
	if s, ok := content.(string); ok {
		return s
	}
	var out []string
	for _, p := range asSlice(content) {
		if m := asMap(p); m["type"] == "text" {
			out = append(out, asString(m["text"]))
		}
	}
	return strings.Join(out, sep)
}

// geminiParts mirrors convertOpenAIContentToParts.
func geminiParts(content any) []any {
	if s, ok := content.(string); ok {
		return []any{map[string]any{"text": s}}
	}
	var parts []any
	inline := func(uri string) {
		if meta, data, ok := strings.Cut(strings.TrimPrefix(uri, "data:"), ","); ok {
			mime, _, _ := strings.Cut(meta, ";")
			parts = append(parts, map[string]any{"inlineData": map[string]any{"mime_type": mime, "data": data}})
		}
	}
	for _, raw := range asSlice(content) {
		p := asMap(raw)
		switch p["type"] {
		case "text":
			parts = append(parts, map[string]any{"text": p["text"]})
		case "image_url":
			u := asString(asMap(p["image_url"])["url"])
			if strings.HasPrefix(u, "data:") {
				inline(u)
			} else if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
				parts = append(parts, map[string]any{"fileData": map[string]any{"fileUri": u, "mimeType": remoteImageMime(u)}})
			}
		case "input_audio":
			a := asMap(p["input_audio"])
			if data := asString(a["data"]); data != "" {
				format := firstNonEmptyStr(asString(a["format"]), "wav")
				if format == "mp3" {
					format = "mpeg"
				}
				parts = append(parts, map[string]any{"inlineData": map[string]any{"mime_type": "audio/" + format, "data": data}})
			}
		case "audio_url":
			if u := asString(asMap(p["audio_url"])["url"]); strings.HasPrefix(u, "data:") {
				inline(u)
			}
		case "file":
			if u := asString(asMap(p["file"])["file_data"]); strings.HasPrefix(u, "data:") {
				inline(u)
			}
		}
	}
	return parts
}

func remoteImageMime(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "image/png"
	}
	path := strings.ToLower(u.Path)
	for ext, mime := range map[string]string{".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif", ".bmp": "image/bmp"} {
		if strings.HasSuffix(path, ext) {
			return mime
		}
	}
	return "image/png"
}

// antigravityClaudeRequest covers Claude models on Cloud Code: OpenAI →
// Claude blocks → Gemini parts, of which only text and tools survive.
func antigravityClaudeRequest(model string, body map[string]any) map[string]any {
	maxTokens := asInt(body["max_tokens"])
	if maxTokens == 0 {
		maxTokens = maxTokensCeiling
	}
	if len(asSlice(body["tools"])) > 0 {
		maxTokens = max(maxTokens, minToolTokens)
	}
	ceiling := int64(antigravityCaps(model).maxOutput)
	gc := map[string]any{"temperature": 1, "maxOutputTokens": min(maxTokens, ceiling)}
	if truthy(body["temperature"]) {
		gc["temperature"] = body["temperature"]
	}
	req := map[string]any{"generationConfig": gc}

	var system []string
	addSystem := func(s string) {
		if s = billingHeaderLine.ReplaceAllString(s, ""); s != "" {
			system = append(system, s)
		}
	}
	names := map[string]string{}
	var contents []any
	push := func(role string, parts []any) {
		if len(parts) > 0 {
			contents = append(contents, map[string]any{"role": role, "parts": parts})
		}
	}
	textParts := func(content any) (parts []any) {
		if s, ok := content.(string); ok && s != "" {
			return []any{map[string]any{"text": s}}
		}
		for _, raw := range asSlice(content) {
			if p := asMap(raw); p["type"] == "text" && asString(p["text"]) != "" {
				parts = append(parts, map[string]any{"text": p["text"]})
			}
		}
		return parts
	}
	for _, raw := range asSlice(body["messages"]) {
		for _, tc := range asSlice(asMap(raw)["tool_calls"]) {
			names[asString(asMap(tc)["id"])] = asString(asMap(asMap(tc)["function"])["name"])
		}
	}
	for _, raw := range asSlice(body["messages"]) {
		m := asMap(raw)
		switch asString(m["role"]) {
		case "system", "developer":
			for _, p := range textParts(m["content"]) {
				addSystem(asString(asMap(p)["text"]))
			}
		case "user":
			push("user", textParts(m["content"]))
		case "assistant":
			parts := textParts(m["content"])
			for _, tcRaw := range asSlice(m["tool_calls"]) {
				tc := asMap(tcRaw)
				if tc["type"] != "function" {
					continue
				}
				fn := asMap(tc["function"])
				var args any
				if json.Unmarshal([]byte(asString(fn["arguments"])), &args) != nil {
					args = fn["arguments"]
				}
				if !truthy(args) {
					args = map[string]any{}
				}
				parts = append(parts, map[string]any{"functionCall": withID(asString(tc["id"]), map[string]any{
					"name": SanitizeGeminiFunctionName(asString(fn["name"])), "args": args})})
			}
			push("model", parts)
		case "tool":
			id := asString(m["tool_call_id"])
			name := "tool"
			if names[id] != "" {
				name = SanitizeGeminiFunctionName(names[id])
			}
			text := claudeResultText(m["content"])
			var result any
			if json.Unmarshal([]byte(text), &result) != nil || !truthy(result) {
				result = text
			}
			push("user", []any{map[string]any{"functionResponse": withID(id, map[string]any{
				"name": name, "response": map[string]any{"result": result}})}})
		}
	}
	if rf := asMap(body["response_format"]); rf != nil {
		if schema := asMap(rf["json_schema"])["schema"]; rf["type"] == "json_schema" && schema != nil {
			b, _ := json.MarshalIndent(schema, "", "  ")
			system = append(system, "You must respond with valid JSON that strictly follows this JSON schema:\n```json\n"+
				string(b)+"\n```\nRespond ONLY with the JSON object, no other text.")
		} else if rf["type"] == "json_object" {
			system = append(system, "You must respond with valid JSON. Respond ONLY with a JSON object, no other text.")
		}
	}
	// The Claude Code identity never travels here; a block naming it is dropped.
	if text := strings.Join(system, "\n"); text != "" && !strings.Contains(text, "You are Claude Code") {
		req["systemInstruction"] = map[string]any{"role": "user", "parts": []any{map[string]any{"text": text}}}
	}
	req["contents"] = NormalizeGeminiContents(contents, model)
	return req
}

// claudeResultText joins a tool result; images stay as their Claude block JSON.
func claudeResultText(content any) string {
	list, ok := content.([]any)
	if !ok {
		return asString(content)
	}
	var out []string
	for _, raw := range list {
		p := asMap(raw)
		if p["type"] == "text" {
			if t := asString(p["text"]); t != "" {
				out = append(out, t)
			}
		} else if u := asString(asMap(p["image_url"])["url"]); u != "" {
			src := map[string]any{"type": "url", "url": u}
			if meta, data, ok := strings.Cut(strings.TrimPrefix(u, "data:"), ","); ok && strings.HasPrefix(u, "data:") {
				mime, _, _ := strings.Cut(meta, ";")
				src = map[string]any{"type": "base64", "media_type": mime, "data": data}
			}
			out = append(out, compactJSON(map[string]any{"type": "image", "source": src}))
		}
	}
	return strings.Join(out, "\n")
}

// NormalizeGeminiContents merges adjacent same-role turns, drops empty parts
// and guarantees that the first and the last turn are the user's.
func NormalizeGeminiContents(contents []any, model string) []any {
	responsesLast := IsGemini4Model(model)
	out := []any{}
	for _, raw := range contents {
		c := asMap(raw)
		role := asString(c["role"])
		var parts []any
		for _, pRaw := range asSlice(c["parts"]) {
			p := asMap(pRaw)
			if len(p) == 0 {
				continue
			}
			if fr := asMap(p["functionResponse"]); fr != nil && (asMap(fr["response"]) != nil || asSlice(fr["response"]) != nil) {
				p, fr = cloneMap(p), cloneMap(fr)
				fr["response"] = renameReservedKeys(fr["response"])
				p["functionResponse"] = fr
			}
			parts = append(parts, p)
		}
		if role == "" || len(parts) == 0 {
			continue
		}
		if n := len(out); n > 0 && asMap(out[n-1])["role"] == role {
			last := asMap(out[n-1])
			merged := append(asSlice(last["parts"]), parts...)
			if responsesLast {
				slices.SortStableFunc(merged, func(a, b any) int { return isFuncResponse(a) - isFuncResponse(b) })
			}
			last["parts"] = merged
			continue
		}
		c = cloneMap(c)
		c["parts"] = parts
		out = append(out, c)
	}
	if len(out) == 0 {
		return out
	}
	if asMap(out[0])["role"] != "user" {
		out = append([]any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "..."}}}}, out...)
	}
	last := asMap(out[len(out)-1])
	if last["role"] != "model" {
		return out
	}
	var replies []any
	for _, raw := range asSlice(last["parts"]) {
		if fc := asMap(asMap(raw)["functionCall"]); fc != nil {
			replies = append(replies, map[string]any{"functionResponse": withID(asString(fc["id"]), map[string]any{
				"name": firstNonEmptyStr(asString(fc["name"]), "tool"), "response": map[string]any{"result": "Continue."}})})
		}
	}
	if replies == nil {
		replies = []any{map[string]any{"text": "Continue."}}
	}
	return append(out, map[string]any{"role": "user", "parts": replies})
}

func isFuncResponse(p any) int {
	if asMap(p)["functionResponse"] != nil {
		return 1
	}
	return 0
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// renameReservedKeys renames `$ref` in tool results: Gemini reads it as a
// pointer into functionResponse.parts and rejects the request.
func renameReservedKeys(v any) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = renameReservedKeys(e)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			if k == "$ref" {
				k = "_ref"
			}
			out[k] = renameReservedKeys(e)
		}
		return out
	}
	return v
}

// ===================== schema =====================

var (
	geminiTypes  = map[string]bool{"string": true, "number": true, "integer": true, "boolean": true, "object": true, "array": true}
	geminiFields = map[string]bool{"type": true, "description": true, "enum": true, "items": true, "properties": true, "required": true,
		"nullable": true, "minimum": true, "maximum": true, "pattern": true, "propertyOrdering": true}
)

// CleanJSONSchemaForAntigravity reduces a JSON schema to Gemini's proto subset.
// The input is not modified.
func CleanJSONSchemaForAntigravity(schema any) any {
	if asMap(schema) == nil {
		return schema
	}
	b, _ := json.Marshal(schema)
	var s map[string]any
	_ = json.Unmarshal(b, &s)
	for _, pass := range []func(map[string]any){mergeAllOf, convertPrefixItems, flattenUnions, flattenTypeArrays} {
		walkSchema(s, pass)
	}
	finalizeGeminiSchema(s)
	return s
}

// walkSchema visits s, then its subschemas. A properties map is a collection
// of schemas, never a schema itself.
func walkSchema(s map[string]any, visit func(map[string]any)) {
	visit(s)
	for _, p := range asMap(s["properties"]) {
		if m := asMap(p); m != nil {
			walkSchema(m, visit)
		}
	}
	if m := asMap(s["items"]); m != nil {
		walkSchema(m, visit)
	}
	for _, k := range []string{"allOf", "anyOf", "oneOf", "prefixItems"} {
		for _, x := range asSlice(s[k]) {
			if m := asMap(x); m != nil {
				walkSchema(m, visit)
			}
		}
	}
}

func mergeAllOf(s map[string]any) {
	list, ok := s["allOf"].([]any)
	if !ok {
		return
	}
	props := map[string]any{}
	var required []any
	for _, raw := range list {
		item := asMap(raw)
		for k, v := range asMap(item["properties"]) {
			props[k] = v
		}
		for _, r := range asSlice(item["required"]) {
			if !slices.Contains(required, r) {
				required = append(required, r)
			}
		}
	}
	delete(s, "allOf")
	if len(props) > 0 {
		merged := cloneMap(asMap(s["properties"]))
		for k, v := range props {
			merged[k] = v
		}
		s["properties"] = merged
	}
	if required != nil {
		s["required"] = append(slices.Clone(asSlice(s["required"])), required...)
	}
}

func nonNullSchemas(list []any) (out []any) {
	for _, x := range list {
		if m := asMap(x); m != nil && m["type"] != "null" {
			out = append(out, m)
		}
	}
	return out
}

func convertPrefixItems(s map[string]any) {
	list := asSlice(s["prefixItems"])
	if len(list) == 0 {
		return
	}
	if variants := nonNullSchemas(list); s["items"] == nil && len(variants) == 1 {
		s["items"] = variants[0]
	} else if s["items"] == nil && len(variants) > 1 {
		s["items"] = map[string]any{"anyOf": variants}
	}
	delete(s, "prefixItems")
}

func flattenUnions(s map[string]any) {
	for _, k := range []string{"anyOf", "oneOf"} {
		variants := nonNullSchemas(asSlice(s[k]))
		if len(variants) == 0 {
			continue
		}
		best, bestScore := map[string]any(nil), -1
		for _, v := range variants {
			m, score := asMap(v), 0
			switch {
			case m["type"] == "object" || m["properties"] != nil:
				score = 3
			case m["type"] == "array" || m["items"] != nil:
				score = 2
			case m["type"] != nil:
				score = 1
			}
			if score > bestScore {
				best, bestScore = m, score
			}
		}
		delete(s, k)
		for key, v := range best {
			s[key] = v
		}
	}
}

func flattenTypeArrays(s map[string]any) {
	list, ok := s["type"].([]any)
	if !ok {
		return
	}
	var types []string
	for _, t := range list {
		if n := asString(t); n != "null" {
			types = append(types, n)
		}
	}
	switch {
	case len(types) == 0:
		s["type"] = "string"
		return
	case len(types) == 1:
		s["type"] = types[0]
		return
	case s["properties"] != nil && slices.Contains(types, "object"):
		s["type"] = "object"
		return
	case asMap(s["items"])["type"] != nil && slices.Contains(types, "array"):
		s["type"] = "array"
		return
	}
	for _, t := range []string{"string", "number", "integer", "boolean", types[0]} {
		if slices.Contains(types, t) {
			s["type"] = t
			return
		}
	}
}

func finalizeGeminiSchema(s map[string]any) {
	enum, hasEnum := s["enum"].([]any)
	if c, ok := s["const"]; !hasEnum && ok {
		enum, hasEnum = []any{c}, true
	}
	typ := strings.ToLower(asString(s["type"]))
	known := false
	for k := range s {
		known = known || geminiFields[k]
	}
	switch {
	case geminiTypes[typ]:
	case asMap(s["properties"]) != nil:
		typ = "object"
	case asMap(s["items"]) != nil:
		typ = "array"
	case hasEnum || known:
		typ = "string"
	default:
		typ = "object"
	}
	s["type"] = typ
	keepIf := func(k string, ok bool) {
		if !ok {
			delete(s, k)
		}
	}
	for k := range s {
		keepIf(k, geminiFields[k])
	}
	_, isStr := s["description"].(string)
	keepIf("description", isStr)
	_, isBool := s["nullable"].(bool)
	keepIf("nullable", isBool)
	keepIf("enum", false)
	if typ == "string" && len(enum) > 0 {
		values := make([]any, len(enum))
		for i, v := range enum {
			if str, ok := v.(string); ok {
				values[i] = str
			} else {
				values[i] = compactJSON(v)
			}
		}
		s["enum"] = values
	}
	_, isStr = s["pattern"].(string)
	keepIf("pattern", typ == "string" && isStr)
	for _, k := range []string{"minimum", "maximum"} {
		n, isNum := s[k].(float64)
		keepIf(k, isNum && !math.IsInf(n, 0) && (typ == "number" || typ == "integer"))
	}
	if typ == "array" {
		items := asMap(s["items"])
		if len(items) == 0 {
			items = map[string]any{"type": "string"}
		}
		finalizeGeminiSchema(items)
		s["items"] = items
	} else {
		delete(s, "items")
	}
	if typ != "object" {
		delete(s, "properties")
		delete(s, "required")
		delete(s, "propertyOrdering")
		return
	}
	props := asMap(s["properties"])
	if len(props) == 0 {
		s["properties"] = map[string]any{"reason": map[string]any{"type": "string", "description": "Brief explanation of why you are calling this tool"}}
		s["required"] = []any{"reason"}
		delete(s, "propertyOrdering")
		return
	}
	for name, raw := range props {
		if child := asMap(raw); child != nil {
			finalizeGeminiSchema(child)
		} else {
			props[name] = map[string]any{"type": "string"}
		}
	}
	for _, k := range []string{"required", "propertyOrdering"} {
		var valid []any
		for _, n := range asSlice(s[k]) {
			if _, ok := props[asString(n)]; ok && !slices.Contains(valid, n) {
				valid = append(valid, n)
			}
		}
		keepIf(k, false)
		if valid != nil {
			s[k] = valid
		}
	}
}

// ===================== thinking =====================

type thinkingIntent struct {
	mode   string // none | auto | level | budget
	level  string
	budget int
}

func levelIntent(e string) *thinkingIntent {
	switch e = strings.ToLower(e); e {
	case "":
		return nil
	case "none", "off":
		return &thinkingIntent{mode: "none"}
	case "auto":
		return &thinkingIntent{mode: "auto"}
	}
	return &thinkingIntent{mode: "level", level: e}
}

// parseThinkingSuffix splits "model(high)" / "model(8192)".
func parseThinkingSuffix(model string) (string, *thinkingIntent) {
	m := thinkingSuffix.FindStringSubmatch(model)
	if m == nil {
		return model, nil
	}
	clean, raw := strings.TrimSpace(m[1]), strings.ToLower(strings.TrimSpace(m[2]))
	if n := 0; strings.Trim(raw, "0123456789") == "" {
		_, _ = fmt.Sscan(raw, &n)
		return clean, &thinkingIntent{mode: "budget", budget: n}
	}
	if _, ok := levelBudget[raw]; ok || raw == "none" || raw == "off" || raw == "auto" || raw == "ultra" {
		return clean, levelIntent(raw)
	}
	return clean, nil
}

// extractThinking reads the client's intent from any request dialect.
func extractThinking(body map[string]any) *thinkingIntent {
	for _, e := range []any{asMap(body["output_config"])["effort"], body["reasoning_effort"], asMap(body["reasoning"])["effort"]} {
		if i := levelIntent(asString(e)); i != nil {
			return i
		}
	}
	budgetOrAuto := func(b int64) *thinkingIntent {
		if b > 0 {
			return &thinkingIntent{mode: "budget", budget: int(b)}
		}
		return &thinkingIntent{mode: "auto"}
	}
	if t := asMap(body["thinking"]); t != nil {
		switch t["type"] {
		case "disabled":
			return &thinkingIntent{mode: "none"}
		case "adaptive", "enabled":
			return budgetOrAuto(asInt(t["budget_tokens"]))
		}
	}
	for _, src := range []any{body["thinkingConfig"], asMap(body["generationConfig"])["thinkingConfig"],
		asMap(asMap(body["request"])["generationConfig"])["thinkingConfig"]} {
		tc := asMap(src)
		if tc == nil {
			continue
		}
		if l, ok := tc["thinkingLevel"].(string); ok {
			return &thinkingIntent{mode: "level", level: strings.ToLower(l)}
		}
		if v, ok := tc["thinkingBudget"]; ok {
			if asInt(v) == 0 {
				return &thinkingIntent{mode: "none"}
			}
			return budgetOrAuto(asInt(v))
		}
		break
	}
	switch body["enable_thinking"] {
	case false:
		return &thinkingIntent{mode: "none"}
	case true:
		return budgetOrAuto(asInt(body["thinking_budget"]))
	}
	return nil
}

type agCaps struct {
	reasoning  bool
	budget     bool // thinkingBudget instead of thinkingLevel
	levels     []string
	maxOutput  int
	untranslat bool // reasoning_effort only, which Cloud Code does not take
}

// antigravityCaps is getCapabilitiesForModel("antigravity", …) plus
// getThinkingLevels, reduced to the fields used here.
func antigravityCaps(model string) agCaps {
	m := strings.ToLower(model)
	has := func(s string) bool { return strings.Contains(m, s) }
	switch {
	case has("image"), m == "gemini-pro-agent":
		return agCaps{maxOutput: 64000}
	case has("claude-opus-4-6"):
		return agCaps{reasoning: true, budget: true, maxOutput: 64000}
	case has("claude"):
		return agCaps{reasoning: true, levels: []string{"low", "medium", "high", "max"}, maxOutput: 128000}
	case has("gemini-4-hydrogen"), has("gemini-helium"), has("gemini-4-neon"):
		return agCaps{reasoning: true, levels: []string{"low", "medium", "high", "xhigh"}, maxOutput: 65536}
	case has("gemini-4"):
		return agCaps{reasoning: true, levels: []string{"low", "medium", "high"}, maxOutput: 65536}
	case has("gemini-3.1-pro"):
		return agCaps{reasoning: true, levels: []string{"minimal", "low", "medium", "high"}, maxOutput: 65535}
	case has("gemini-3"):
		return agCaps{reasoning: true, levels: []string{"minimal", "low", "medium", "high"}, maxOutput: 65536}
	case has("gpt-oss"):
		return agCaps{reasoning: true, untranslat: true, maxOutput: 64000}
	}
	return agCaps{maxOutput: 64000}
}

func applyAntigravityThinking(model string, out map[string]any, intent *thinkingIntent) {
	caps := antigravityCaps(model)
	if caps.reasoning && intent == nil {
		return
	}
	for _, k := range []string{"thinking", "reasoning_effort", "reasoning", "thinkingConfig", "enable_thinking", "thinking_budget", "output_config"} {
		delete(out, k)
	}
	req := asMap(out["request"])
	if req == nil {
		return
	}
	gc := cloneMap(asMap(req["generationConfig"]))
	delete(gc, "thinkingConfig")
	req["generationConfig"] = gc
	if !caps.reasoning || caps.untranslat {
		return
	}
	floor := 0
	if caps.budget {
		if intent.mode == "none" {
			gc["thinkingConfig"] = map[string]any{"thinkingBudget": 0, "includeThoughts": false}
			return
		}
		budget := -1
		switch intent.mode {
		case "budget":
			budget = intent.budget
		case "level":
			if b, ok := levelBudget[intent.level]; ok {
				budget = b
			}
		}
		gc["thinkingConfig"] = map[string]any{"thinkingBudget": budget, "includeThoughts": true}
		switch {
		case budget == -1:
			floor = 32768
		case budget <= 1024:
			floor = 8192
		case budget <= 8192:
			floor = 16384
		case budget <= 24576:
			floor = 32768
		default:
			floor = 65535
		}
	} else {
		level := geminiLevel(intent, caps.levels)
		gc["thinkingConfig"] = map[string]any{"thinkingLevel": level, "includeThoughts": level != "minimal"}
		switch level {
		case "minimal":
			floor = 4096
		case "low":
			floor = 8192
		case "medium":
			floor = 16384
		default:
			floor = 65535
		}
	}
	floor = min(floor, caps.maxOutput)
	if asInt(gc["maxOutputTokens"]) < int64(floor) {
		gc["maxOutputTokens"] = floor
	}
}

// geminiLevel mirrors toGeminiThinkingLevel and the clamp of "gemini-level".
func geminiLevel(i *thinkingIntent, levels []string) string {
	level := "high"
	switch i.mode {
	case "none":
		level = "minimal"
	case "level":
		level = i.level
	case "budget":
		level = firstNonEmptyStr(budgetLevel(i.budget), "medium")
	}
	if level == "ultra" {
		level = "max"
	}
	if !slices.Contains(levels, level) {
		if level == "max" && slices.Contains(levels, "xhigh") {
			return "xhigh"
		}
		if level == "max" || level == "xhigh" {
			return "high"
		}
		return levels[0] // no such tier: the lowest one
	}
	return level
}
