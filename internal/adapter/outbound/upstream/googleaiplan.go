package upstream

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// Port of 9router open-sse/executors/google-ai-plan.js: Google AI Ultra plan
// on the Gemini Interactions API (stateless store:false). Requests arrive in
// Gemini generateContent shape and are converted to Interactions; stream
// events are folded back into Gemini chunks (or one Gemini JSON).

const (
	gaipPackedPrefix     = "gaip1:"
	gaipHeadBufferMax    = 15 * time.Second
	gaipPlanName         = "Google AI Ultra plan"
	gaipResetCountdownMS = 300000
)

var (
	gaipPlaceholderSigs = map[string]bool{
		defaultThinkingAGSignature:        true,
		defaultThinkingGeminiCLISignature: true,
		defaultThinkingVertexSignature:    true,
	}
	gaipForbiddenHeaders = map[string]bool{
		"x-goog-api-key": true, "x-goog-user-project": true, "dpop": true, "authorization": true,
	}
	gaipPropagationDelays = []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second}

	gaipAllowanceText   = regexp.MustCompile(`(?i)\breached (?:your monthly|today's)\b[^\n]*?\b(?:allowance|limit)\b`)
	gaipSanitizedQuota  = regexp.MustCompile(`(?i)\brate limit exceeded(?: for model \S+)? \((?:limit: (\d+) )?(?:tokens|requests|usage|allowance) per (?:month|day)\)`)
	gaipAllowanceQuota  = regexp.MustCompile(`Month|Per30Days|Week|PerDay`)
	gaipUpgradeTier     = regexp.MustCompile(`(?i)\bupgrade your tier\b`)
	gaipRetryIn         = regexp.MustCompile(`(?i)\bretry in\b`)
	gaipScopeInsuffic   = regexp.MustCompile(`(?i)\binsufficient authentication scopes\b|ACCESS_TOKEN_SCOPE_INSUFFICIENT`)
	gaipConfigProblem   = regexp.MustCompile(`(?i)SERVICE_DISABLED|oauth client is not authorized`)
	gaipPropagation     = regexp.MustCompile(`(?i)\bpropagation of the new permission may take a few minutes\b`)
	gaipUnsupportedLoc  = regexp.MustCompile(`(?i)\blocation is not supported\b|\bnot available in your current location\b`)
	gaipUnsupportedPlan = regexp.MustCompile(`(?i)not supported for per-user quota|(?:isn't|aren't) supported for this request`)
	gaipFinishReason    = map[string]string{"completed": "STOP", "requires_action": "STOP", "incomplete": "MAX_TOKENS"}
	gaipRPCStatusHTTP   = map[string]int{
		"INVALID_ARGUMENT": 400, "FAILED_PRECONDITION": 400, "UNAUTHENTICATED": 401,
		"PERMISSION_DENIED": 403, "NOT_FOUND": 404, "RESOURCE_EXHAUSTED": 429,
		"INTERNAL": 500, "UNAVAILABLE": 503, "DEADLINE_EXCEEDED": 504,
	}
)

func init() {
	customExecutors[catalog.ExecutorGoogleAIPlan] = (*HTTPExecutor).executeGoogleAIPlan
}

func gaipIsRealSignature(sig string) bool {
	return sig != "" && sig != geminiImportedHistory && !gaipPlaceholderSigs[sig] && !strings.HasPrefix(sig, gaipPackedPrefix)
}

func gaipPackSignature(thoughts []string, own string) string {
	if len(thoughts) == 0 && own == "" {
		return geminiImportedHistory
	}
	return gaipPackedPrefix + strings.Join(thoughts, ",") + ":" + own
}

func gaipUnpackSignature(sig string) ([]string, string) {
	if !strings.HasPrefix(sig, gaipPackedPrefix) {
		if gaipIsRealSignature(sig) {
			return nil, sig
		}
		return nil, ""
	}
	rest := strings.TrimPrefix(sig, gaipPackedPrefix)
	parts := strings.SplitN(rest, ":", 2)
	var thoughts []string
	for _, t := range strings.Split(parts[0], ",") {
		if gaipIsRealSignature(t) {
			thoughts = append(thoughts, t)
		}
	}
	own := ""
	if len(parts) == 2 && gaipIsRealSignature(parts[1]) {
		own = parts[1]
	}
	return thoughts, own
}

func gaipMediaContent(mime string, source map[string]any) map[string]any {
	if mime == "" {
		mime = "application/octet-stream"
	}
	kind := strings.SplitN(mime, "/", 2)[0]
	typ := "document"
	if kind == "image" || kind == "audio" || kind == "video" {
		typ = kind
	}
	out := map[string]any{"type": typ, "mime_type": mime}
	for k, v := range source {
		out[k] = v
	}
	return out
}

func gaipPartsText(v any) string {
	parts, _ := v.([]any)
	var out []string
	for _, p := range parts {
		if s, ok := p.(map[string]any)["text"].(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, "\n")
}

func gaipIsResultWrapper(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	if !ok || len(m) != 1 {
		return nil, false
	}
	if _, ok := m["result"]; !ok {
		return nil, false
	}
	return m, true
}

func gaipFunctionResultValue(response any) string {
	value := response
	for {
		m, ok := gaipIsResultWrapper(value)
		if !ok {
			break
		}
		value = m["result"]
	}
	if s, ok := value.(string); ok {
		return s
	}
	if value == nil {
		return `""`
	}
	b, err := json.Marshal(value)
	if err != nil {
		return `""`
	}
	return string(b)
}

func gaipContentsToSteps(contents []any) []any {
	steps := make([]any, 0)
	callSeq := 0
	unanswered := map[string][]string{}
	for _, rawContent := range contents {
		content, _ := rawContent.(map[string]any)
		if content == nil {
			continue
		}
		parts, _ := content["parts"].([]any)
		if content["role"] == "model" {
			var thoughts []any
			var rest []any
			for _, rawPart := range parts {
				part, _ := rawPart.(map[string]any)
				if part == nil {
					continue
				}
				sig := jsString(part["thoughtSignature"])
				if sig == "" {
					sig = jsString(part["thought_signature"])
				}
				if fc, ok := part["functionCall"].(map[string]any); ok {
					packed, own := gaipUnpackSignature(sig)
					for _, t := range packed {
						thoughts = append(thoughts, map[string]any{"type": "thought", "signature": t})
					}
					rest = append(rest, map[string]any{"call": fc, "own": own})
					continue
				}
				if part["thought"] == true || (jsString(part["text"]) == "" && sig != "") {
					if !gaipIsRealSignature(sig) {
						continue
					}
					th := map[string]any{"type": "thought", "signature": sig}
					if part["thought"] == true {
						if txt, ok := part["text"].(string); ok && txt != "" {
							th["summary"] = []any{map[string]any{"type": "text", "text": txt}}
						}
					}
					thoughts = append(thoughts, th)
					continue
				}
				if txt, ok := part["text"].(string); ok && strings.TrimSpace(txt) != "" {
					rest = append(rest, map[string]any{"text": txt})
				}
			}
			steps = append(steps, thoughts...)
			signed := len(thoughts) > 0
			for _, rawItem := range rest {
				item, _ := rawItem.(map[string]any)
				if txt, ok := item["text"].(string); ok {
					if n := len(steps); n > 0 {
						if last, ok := steps[n-1].(map[string]any); ok && last["type"] == "model_output" {
							last["content"] = append(last["content"].([]any), map[string]any{"type": "text", "text": txt})
							continue
						}
					}
					steps = append(steps, map[string]any{"type": "model_output", "content": []any{map[string]any{"type": "text", "text": txt}}})
					continue
				}
				fc, _ := item["call"].(map[string]any)
				id := jsString(fc["id"])
				if id == "" {
					callSeq++
					id = fmt.Sprintf("call_%d", callSeq)
				}
				own := jsString(item["own"])
				signature := own
				if signature == "" && !signed {
					signature = geminiImportedHistory
				}
				if own != "" {
					signed = true
				}
				step := map[string]any{"type": "function_call", "id": id, "name": jsString(fc["name"]), "arguments": fc["args"]}
				if step["arguments"] == nil {
					step["arguments"] = map[string]any{}
				}
				if signature != "" {
					step["signature"] = signature
				}
				steps = append(steps, step)
				if jsString(fc["id"]) == "" {
					name := jsString(fc["name"])
					unanswered[name] = append(unanswered[name], id)
				}
			}
			continue
		}
		var userContent []any
		flushUser := func() {
			if len(userContent) > 0 {
				steps = append(steps, map[string]any{"type": "user_input", "content": userContent})
			}
			userContent = nil
		}
		for _, rawPart := range parts {
			part, _ := rawPart.(map[string]any)
			if part == nil {
				continue
			}
			if fr, ok := part["functionResponse"].(map[string]any); ok {
				flushUser()
				callID := jsString(fr["id"])
				name := jsString(fr["name"])
				if callID == "" {
					if q := unanswered[name]; len(q) > 0 {
						callID = q[0]
						unanswered[name] = q[1:]
					} else {
						callSeq++
						callID = fmt.Sprintf("call_%d", callSeq)
					}
				}
				steps = append(steps, map[string]any{"type": "function_result", "call_id": callID, "name": name,
					"result": gaipFunctionResultValue(fr["response"]), "is_error": false})
				continue
			}
			inline, _ := part["inlineData"].(map[string]any)
			if inline == nil {
				inline, _ = part["inline_data"].(map[string]any)
			}
			if inline != nil && jsString(inline["data"]) != "" {
				mime := firstNonEmpty(jsString(inline["mimeType"]), jsString(inline["mime_type"]))
				userContent = append(userContent, gaipMediaContent(mime, map[string]any{"data": inline["data"]}))
				continue
			}
			file, _ := part["fileData"].(map[string]any)
			if file == nil {
				file, _ = part["file_data"].(map[string]any)
			}
			if file != nil {
				uri := firstNonEmpty(jsString(file["fileUri"]), jsString(file["file_uri"]))
				if uri != "" {
					mime := firstNonEmpty(jsString(file["mimeType"]), jsString(file["mime_type"]))
					userContent = append(userContent, gaipMediaContent(mime, map[string]any{"uri": uri}))
					continue
				}
			}
			if txt, ok := part["text"].(string); ok && strings.TrimSpace(txt) != "" {
				userContent = append(userContent, map[string]any{"type": "text", "text": txt})
			}
		}
		flushUser()
	}
	return steps
}

func gaipToolsToInteractions(tools []any) []any {
	out := make([]any, 0)
	for _, rawTool := range tools {
		tool, _ := rawTool.(map[string]any)
		if tool == nil {
			continue
		}
		fns, _ := tool["functionDeclarations"].([]any)
		for _, rawFn := range fns {
			fn, _ := rawFn.(map[string]any)
			if fn == nil {
				continue
			}
			params := fn["parameters"]
			if params == nil {
				params = fn["parametersJsonSchema"]
			}
			if params == nil {
				params = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			desc := jsString(fn["description"])
			out = append(out, map[string]any{"type": "function", "name": jsString(fn["name"]), "description": desc, "parameters": params})
		}
	}
	return out
}

func gaipToolChoice(toolConfig map[string]any) any {
	if toolConfig == nil {
		return nil
	}
	cfg, _ := toolConfig["functionCallingConfig"].(map[string]any)
	if cfg == nil {
		return nil
	}
	mode := strings.ToLower(jsString(cfg["mode"]))
	if mode == "" || mode == "auto" {
		return nil
	}
	if mode == "any" {
		if names, ok := cfg["allowedFunctionNames"].([]any); ok && len(names) > 0 {
			return map[string]any{"allowed_tools": map[string]any{"mode": "any", "tools": names}}
		}
	}
	if mode == "any" || mode == "none" {
		return mode
	}
	return nil
}

func gaipGenerationConfig(gc map[string]any) map[string]any {
	out := map[string]any{}
	if gc == nil {
		return out
	}
	thinking, _ := gc["thinkingConfig"].(map[string]any)
	if thinking != nil {
		if lv, ok := thinking["thinkingLevel"].(string); ok && lv != "" {
			out["thinking_level"] = strings.ToLower(lv)
			if thinking["includeThoughts"] != false {
				out["thinking_summaries"] = "auto"
			}
		}
	}
	copyNum := func(src, dst string) {
		if v, ok := gc[src].(float64); ok {
			out[dst] = v
		}
	}
	copyNum("maxOutputTokens", "max_output_tokens")
	copyNum("temperature", "temperature")
	copyNum("topP", "top_p")
	if stops, ok := gc["stopSequences"].([]any); ok && len(stops) > 0 {
		out["stop_sequences"] = append([]any{}, stops...)
	}
	return out
}

// geminiToInteractionsBody is geminiToInteractionsBody(model, body).
func geminiToInteractionsBody(model string, body map[string]any) map[string]any {
	req := body
	if r, ok := body["request"].(map[string]any); ok {
		req = r
	}
	system := gaipPartsText(gaipObj(req["systemInstruction"])["parts"])
	tools, _ := req["tools"].([]any)
	itools := gaipToolsToInteractions(tools)
	gc := gaipGenerationConfig(gaipObj(req["generationConfig"]))
	if len(itools) > 0 {
		if tc := gaipToolChoice(gaipObj(req["toolConfig"])); tc != nil {
			gc["tool_choice"] = tc
		}
	}
	m := strings.TrimPrefix(firstNonEmpty(model, jsString(body["model"])), "models/")
	contents, _ := req["contents"].([]any)
	out := map[string]any{
		"model":             m,
		"store":             false,
		"stream":            true,
		"generation_config": gc,
		"input":             gaipContentsToSteps(contents),
	}
	if system != "" {
		out["system_instruction"] = system
	}
	if len(itools) > 0 {
		out["tools"] = itools
	}
	return out
}

func gaipObj(v any) map[string]any { m, _ := v.(map[string]any); return m }

func gaipParseJSONObject(text string) map[string]any {
	if text == "" {
		return map[string]any{}
	}
	var parsed any
	if json.Unmarshal([]byte(text), &parsed) != nil {
		return map[string]any{}
	}
	m, _ := parsed.(map[string]any)
	if m == nil {
		return map[string]any{}
	}
	return m
}

type gaipOpenStep struct {
	kind      string
	id, name  string
	args      string
	signature string
}

// gaipFolder is InteractionsToGemini.
type gaipFolder struct {
	model           string
	responseID      string
	open            map[int]*gaipOpenStep
	completed       bool
	err             map[string]any
	parts           []map[string]any
	pendingThoughts []string
	finishReason    string
	usageMetadata   map[string]any
}

func newGaipFolder(model string) *gaipFolder {
	return &gaipFolder{model: model, responseID: fmt.Sprintf("gaip-%d", time.Now().UnixNano()), open: map[int]*gaipOpenStep{}}
}

func (f *gaipFolder) chunk(parts []map[string]any, finishReason string, usage map[string]any) map[string]any {
	partAny := make([]any, len(parts))
	for i, p := range parts {
		partAny[i] = p
	}
	candidate := map[string]any{"content": map[string]any{"role": "model", "parts": partAny}, "index": 0}
	if finishReason != "" {
		candidate["finishReason"] = finishReason
	}
	out := map[string]any{"candidates": []any{candidate}, "modelVersion": f.model, "responseId": f.responseID}
	if usage != nil {
		out["usageMetadata"] = usage
	}
	return out
}

func (f *gaipFolder) emit(out *[]map[string]any, part map[string]any) {
	f.parts = append(f.parts, part)
	*out = append(*out, f.chunk([]map[string]any{part}, "", nil))
}

func (f *gaipFolder) openStep(index int, typ string, step map[string]any) *gaipOpenStep {
	var entry *gaipOpenStep
	switch typ {
	case "thought":
		entry = &gaipOpenStep{kind: "thought", signature: jsString(step["signature"])}
	case "model_output":
		entry = &gaipOpenStep{kind: "text"}
	case "function_call":
		entry = &gaipOpenStep{kind: "call", id: jsString(step["id"]), name: jsString(step["name"]), signature: jsString(step["signature"])}
		if args, ok := step["arguments"].(map[string]any); ok && len(args) > 0 {
			if b, err := json.Marshal(args); err == nil {
				entry.args = string(b)
			}
		}
	}
	if entry != nil {
		f.open[index] = entry
	}
	return entry
}

func (f *gaipFolder) closeStep(index int, out *[]map[string]any) {
	entry, ok := f.open[index]
	if !ok {
		return
	}
	delete(f.open, index)
	if entry.kind == "thought" && entry.signature != "" {
		f.pendingThoughts = append(f.pendingThoughts, entry.signature)
	} else if entry.kind == "call" {
		fc := map[string]any{"name": entry.name, "args": gaipParseJSONObject(entry.args)}
		if entry.id != "" {
			fc["id"] = entry.id
		}
		part := map[string]any{"functionCall": fc, "thoughtSignature": gaipPackSignature(f.pendingThoughts, entry.signature)}
		f.pendingThoughts = nil
		f.emit(out, part)
	}
}

func (f *gaipFolder) closeAll(out *[]map[string]any) {
	keys := make([]int, 0, len(f.open))
	for k := range f.open {
		keys = append(keys, k)
	}
	// ascending order
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	for _, k := range keys {
		f.closeStep(k, out)
	}
}

func (f *gaipFolder) push(event map[string]any) []map[string]any {
	out := []map[string]any{}
	if event == nil {
		return out
	}
	eventType := jsString(event["event_type"])
	index, hasIndex := event["index"].(float64)
	switch eventType {
	case "step.start":
		if !hasIndex {
			break
		}
		step, _ := event["step"].(map[string]any)
		if step == nil {
			break
		}
		if _, exists := f.open[int(index)]; exists {
			break
		}
		entry := f.openStep(int(index), jsString(step["type"]), step)
		if entry == nil {
			break
		}
		if entry.kind == "thought" {
			if summary, ok := step["summary"].([]any); ok {
				for _, p := range summary {
					if txt := jsString(gaipObj(p)["text"]); txt != "" {
						f.emit(&out, map[string]any{"thought": true, "text": txt})
					}
				}
			}
		} else if entry.kind == "text" {
			if content, ok := step["content"].([]any); ok {
				for _, p := range content {
					if txt := jsString(gaipObj(p)["text"]); txt != "" {
						f.emit(&out, map[string]any{"text": txt})
					}
				}
			}
		}
	case "step.delta":
		delta, _ := event["delta"].(map[string]any)
		if !hasIndex || delta == nil {
			break
		}
		entry := f.open[int(index)]
		if entry == nil {
			inferred := ""
			switch jsString(delta["type"]) {
			case "text":
				inferred = "model_output"
			case "arguments_delta":
				inferred = "function_call"
			case "thought_summary", "thought_signature":
				inferred = "thought"
			}
			if inferred != "" {
				entry = f.openStep(int(index), inferred, map[string]any{})
			}
			if entry == nil {
				break
			}
		}
		switch jsString(delta["type"]) {
		case "thought_summary":
			if entry.kind == "thought" {
				if txt := jsString(gaipObj(delta["content"])["text"]); txt != "" {
					f.emit(&out, map[string]any{"thought": true, "text": txt})
				}
			}
		case "thought_signature":
			if jsString(delta["signature"]) != "" && entry.kind != "text" {
				entry.signature = jsString(delta["signature"])
			}
		case "text":
			if entry.kind == "text" {
				if txt := jsString(delta["text"]); txt != "" {
					f.emit(&out, map[string]any{"text": txt})
				}
			}
		case "arguments_delta":
			if entry.kind == "call" {
				if args := jsString(delta["arguments"]); args != "" {
					entry.args += args
				}
			}
		}
	case "step.stop":
		if hasIndex {
			f.closeStep(int(index), &out)
		}
	case "interaction.completed":
		f.closeAll(&out)
		interaction, _ := event["interaction"].(map[string]any)
		if interaction == nil {
			interaction = map[string]any{}
		}
		finishReason := gaipFinishReason[jsString(interaction["status"])]
		if finishReason == "" {
			errObj := map[string]any{}
			if ie, ok := interaction["error"].(map[string]any); ok {
				for k, v := range ie {
					errObj[k] = v
				}
			}
			if errObj["code"] == nil {
				errObj["code"] = 502
			}
			msg := jsString(errObj["message"])
			status := jsString(interaction["status"])
			if status == "" {
				status = "unknown"
			}
			if msg == "" {
				msg = fmt.Sprintf("Google AI plan interaction ended with status %q", status)
			}
			errObj["message"] = msg
			f.err = errObj
			break
		}
		for _, sig := range f.pendingThoughts {
			f.emit(&out, map[string]any{"thoughtSignature": sig})
		}
		f.pendingThoughts = nil
		usage := gaipObj(interaction["usage"])
		f.finishReason = finishReason
		f.usageMetadata = map[string]any{
			"promptTokenCount":        gaipNumOr(usage["total_input_tokens"], 0),
			"cachedContentTokenCount": gaipNumOr(usage["total_cached_tokens"], 0),
			"candidatesTokenCount":    gaipNumOr(usage["total_output_tokens"], 0),
			"thoughtsTokenCount":      gaipNumOr(usage["total_thought_tokens"], 0),
			"totalTokenCount":         gaipNumOr(usage["total_tokens"], 0),
		}
		out = append(out, f.chunk(nil, finishReason, f.usageMetadata))
		f.completed = true
	case "error":
		f.closeAll(&out)
		errObj, _ := event["error"].(map[string]any)
		if errObj == nil {
			errObj = map[string]any{"message": "Google AI plan stream error"}
		}
		f.err = errObj
	}
	return out
}

func gaipNumOr(v any, d float64) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return d
}

func (f *gaipFolder) toJSON() map[string]any {
	merged := make([]map[string]any, 0, len(f.parts))
	for _, part := range f.parts {
		txt, isText := part["text"].(string)
		_, hasFC := part["functionCall"]
		_, hasSig := part["thoughtSignature"]
		isText = isText && !hasFC && !hasSig
		if isText && len(merged) > 0 {
			last := merged[len(merged)-1]
			lastTxt, lastIsText := last["text"].(string)
			_, lastFC := last["functionCall"]
			_, lastSig := last["thoughtSignature"]
			lastIsText = lastIsText && !lastFC && !lastSig
			if lastIsText && (last["thought"] == true) == (part["thought"] == true) {
				last["text"] = lastTxt + txt
				continue
			}
		}
		cp := make(map[string]any, len(part))
		for k, v := range part {
			cp[k] = v
		}
		merged = append(merged, cp)
	}
	fr := f.finishReason
	if fr == "" {
		fr = "STOP"
	}
	return f.chunk(merged, fr, f.usageMetadata)
}

func gaipParseSSELine(line string) map[string]any {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "data:") {
		return nil
	}
	payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
	if payload == "" || payload == "[DONE]" {
		return nil
	}
	var m map[string]any
	if json.Unmarshal([]byte(payload), &m) != nil {
		return nil
	}
	return m
}

// gaipSseReader yields events from a response body until EOF or cancellation.
type gaipSseReader struct {
	ch     chan map[string]any
	cancel func()
}

func newGaipSseReader(body io.ReadCloser) *gaipSseReader {
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan map[string]any, 8)
	r := &gaipSseReader{ch: ch, cancel: func() { cancel(); _ = body.Close() }}
	go func() {
		defer close(ch)
		sc := bufio.NewScanner(body)
		sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
		for sc.Scan() {
			if ev := gaipParseSSELine(sc.Text()); ev != nil {
				select {
				case ch <- ev:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return r
}

func (r *gaipSseReader) next() (map[string]any, bool) {
	ev, ok := <-r.ch
	return ev, ok
}

func gaipErrorStatus(errObj map[string]any) int {
	switch code := errObj["code"].(type) {
	case float64:
		if code == float64(int(code)) && code >= 400 && code <= 599 {
			return int(code)
		}
	case string:
		if n, err := strconv.Atoi(code); err == nil && n >= 400 && n <= 599 {
			return n
		}
	}
	for _, k := range []string{"code", "status"} {
		if s := jsString(errObj[k]); s != "" {
			if v, ok := gaipRPCStatusHTTP[s]; ok {
				return v
			}
		}
	}
	return 502
}

func gaipErrorResponse(errObj map[string]any) *port.UpstreamResponse {
	status := gaipErrorStatus(errObj)
	b, _ := json.Marshal(map[string]any{"error": errObj})
	return &port.UpstreamResponse{Status: status, ContentType: "application/json", Body: io.NopCloser(bytes.NewReader(b))}
}

func gaipToGeminiJSON(body io.ReadCloser, model string) *port.UpstreamResponse {
	folder := newGaipFolder(model)
	reader := newGaipSseReader(body)
	defer reader.cancel()
	for {
		ev, ok := reader.next()
		if !ok {
			break
		}
		folder.push(ev)
		if folder.err != nil {
			return gaipErrorResponse(folder.err)
		}
	}
	if !folder.completed {
		return gaipErrorResponse(map[string]any{"code": 502, "message": "Google AI plan stream ended before the interaction completed"})
	}
	b, _ := json.Marshal(folder.toJSON())
	return &port.UpstreamResponse{Status: 200, ContentType: "application/json", Body: io.NopCloser(bytes.NewReader(b))}
}

func gaipToGeminiSSE(body io.ReadCloser, model string) *port.UpstreamResponse {
	folder := newGaipFolder(model)
	reader := newGaipSseReader(body)
	head := []map[string]any{}
	deadline := time.Now().Add(gaipHeadBufferMax)
	var pending map[string]any
	hasPending := false
	for len(head) == 0 && !folder.completed {
		if !hasPending {
			ev, ok := reader.next()
			if !ok {
				break
			}
			pending, hasPending = ev, true
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		// Wait for the pending event with a deadline: channel already read, so
		// just push it; buffering logic is effectively immediate because the
		// reader call blocks. Use a select through a helper channel.
		ev := pending
		hasPending = false
		head = append(head, folder.push(ev)...)
		if folder.err != nil {
			reader.cancel()
			return gaipErrorResponse(folder.err)
		}
	}
	pr, pw := io.Pipe()
	go func() {
		defer func() { reader.cancel(); _ = pw.Close() }()
		writeChunk := func(chunk map[string]any) error {
			b, err := json.Marshal(chunk)
			if err != nil {
				return err
			}
			_, err = pw.Write([]byte("data: " + string(b) + "\n\n"))
			return err
		}
		for _, chunk := range head {
			if err := writeChunk(chunk); err != nil {
				return
			}
		}
		for !folder.completed {
			ev, ok := reader.next()
			if !ok {
				_ = pw.CloseWithError(fmt.Errorf("Google AI plan stream ended before the interaction completed"))
				return
			}
			for _, chunk := range folder.push(ev) {
				if err := writeChunk(chunk); err != nil {
					return
				}
			}
			if folder.err != nil {
				_ = pw.CloseWithError(fmt.Errorf("Google AI plan stream error: %s", jsString(folder.err["message"])))
				return
			}
		}
	}()
	return &port.UpstreamResponse{Status: 200, ContentType: "text/event-stream", Body: pr}
}

func gaipRetryDelayMs(errObj map[string]any, header http.Header) (int, bool) {
	if details, ok := errObj["details"].([]any); ok {
		for _, raw := range details {
			d := gaipObj(raw)
			if strings.HasSuffix(jsString(d["@type"]), "google.rpc.RetryInfo") {
				if s := jsString(d["retryDelay"]); s != "" {
					if f, err := strconv.ParseFloat(strings.TrimSuffix(s, "s"), 64); err == nil {
						return int(f*1000 + 0.5), true
					}
				}
			}
		}
	}
	h := header.Get("Retry-After")
	if h == "" {
		return 0, false
	}
	if f, err := strconv.ParseFloat(h, 64); err == nil {
		return int(f * 1000), true
	}
	if ts, err := http.ParseTime(h); err == nil {
		ms := int(time.Until(ts).Milliseconds())
		if ms < 0 {
			ms = 0
		}
		return ms, true
	}
	return 0, false
}

func gaipQuotaViolation(errObj map[string]any) (allowance bool, value float64, hasValue bool) {
	details, _ := errObj["details"].([]any)
	for _, raw := range details {
		d := gaipObj(raw)
		if !strings.HasSuffix(jsString(d["@type"]), "google.rpc.QuotaFailure") {
			continue
		}
		violations, _ := d["violations"].([]any)
		var violation map[string]any
		for _, rawV := range violations {
			v := gaipObj(rawV)
			if gaipAllowanceQuota.MatchString(jsString(v["quotaId"])) {
				violation = v
				break
			}
		}
		if violation == nil && len(violations) > 0 {
			violation = gaipObj(violations[0])
		}
		if violation == nil {
			return false, 0, false
		}
		if qv, ok := violation["quotaValue"]; ok && strings.TrimSpace(fmt.Sprint(qv)) != "" {
			if f, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(qv)), 64); err == nil {
				value, hasValue = f, true
			}
		}
		return gaipAllowanceQuota.MatchString(jsString(violation["quotaId"])), value, hasValue
	}
	return false, 0, false
}

func gaipClassifyQuota(errObj map[string]any, message string, waitMs int, hasWait bool) string {
	allowanceText := gaipAllowanceText.MatchString(message)
	sanitized := gaipSanitizedQuota.FindStringSubmatch(message)
	allowance, value, hasValue := gaipQuotaViolation(errObj)
	upgradeOnly := gaipUpgradeTier.MatchString(message) && !gaipRetryIn.MatchString(message) && !hasWait
	if (sanitized != nil && sanitized[1] == "0") || (!allowanceText && ((hasValue && value == 0) || upgradeOnly)) {
		return "unavailable"
	}
	if allowanceText || sanitized != nil || allowance || (hasWait && waitMs >= gaipResetCountdownMS) {
		return "allowance"
	}
	return "burst"
}

func gaipParseError(status int, bodyText string, header http.Header) (int, string, time.Time) {
	var parsed any
	_ = json.Unmarshal([]byte(bodyText), &parsed)
	errAny := any(nil)
	if arr, ok := parsed.([]any); ok && len(arr) > 0 {
		errAny = gaipObj(arr[0])["error"]
	} else if m, ok := parsed.(map[string]any); ok {
		errAny = m["error"]
	}
	errObj, _ := errAny.(map[string]any)
	message := jsString(errAny)
	if message == "" {
		message = jsString(errObj["message"])
	}
	if message == "" {
		message = bodyText
	}
	if message == "" {
		message = fmt.Sprintf("HTTP %d", status)
	}
	var resetsAt time.Time
	if status == 429 {
		waitMs, hasWait := gaipRetryDelayMs(errObj, header)
		switch gaipClassifyQuota(errObj, message, waitMs, hasWait) {
		case "unavailable":
			return 400, "This model or feature isn't available on the " + gaipPlanName + ". Switch to another Gemini model.", time.Time{}
		case "allowance":
			if hasWait && waitMs >= gaipResetCountdownMS {
				resetsAt = time.Now().Add(time.Duration(waitMs) * time.Millisecond)
			}
			return status, "You've reached your monthly " + gaipPlanName + " allowance in third-party apps. Every plan model shares it.", resetsAt
		default:
			return status, "Google is limiting requests right now: " + message, time.Time{}
		}
	}
	if status == 403 && gaipScopeInsuffic.MatchString(bodyText) {
		return status, "The " + gaipPlanName + " access was not granted for this Google account. Reconnect and approve access.", time.Time{}
	}
	if status == 403 && gaipPropagation.MatchString(message) {
		return 503, "Google is still enabling the " + gaipPlanName + " for this account. Try again in a minute.", time.Time{}
	}
	if status == 403 && !gaipConfigProblem.MatchString(bodyText) {
		return status, "This Google account doesn't have an eligible " + gaipPlanName + " (https://ai.dev/ultra).", time.Time{}
	}
	if status == 400 && gaipUnsupportedPlan.MatchString(message) {
		return status, "This model or feature isn't available on the " + gaipPlanName + ". Switch to another Gemini model.", time.Time{}
	}
	if status == 400 && gaipUnsupportedLoc.MatchString(message) {
		return status, "Gemini API access isn't available in your region (" + message + ")", time.Time{}
	}
	return status, message, time.Time{}
}

func (e *HTTPExecutor) executeGoogleAIPlan(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	if call.Action == port.ActionListModels {
		return e.listModels(ctx, call)
	}
	var body map[string]any
	if json.Unmarshal(call.Body, &body) != nil || body == nil {
		return errorResponse(http.StatusBadRequest, "invalid request body"), nil
	}
	model := strings.TrimPrefix(firstNonEmpty(call.Model, jsString(body["model"])), "models/")
	request := geminiToInteractionsBody(model, body)
	raw, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	u := strings.TrimRight(call.Provider.BaseURL, "/") + "/interactions:createPerUserQuota"
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		for k, v := range call.Provider.Headers {
			if !gaipForbiddenHeaders[strings.ToLower(k)] {
				req.Header.Set(k, v)
			}
		}
		for k, v := range call.Headers {
			if !gaipForbiddenHeaders[strings.ToLower(k)] {
				req.Header.Set(k, v)
			}
		}
		if call.Secret != "" {
			req.Header.Set("Authorization", "Bearer "+call.Secret)
		}
		resp, err := e.send(ctx, call, req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == 403 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			if gaipPropagation.MatchString(string(b)) && attempt < len(gaipPropagationDelays) {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(gaipPropagationDelays[attempt]):
				}
				continue
			}
			return gaipHTTPError(resp.StatusCode, string(b), resp.Header), nil
		}
		if resp.StatusCode >= 300 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			resp.Body.Close()
			return gaipHTTPError(resp.StatusCode, string(b), resp.Header), nil
		}
		if call.Stream {
			return gaipToGeminiSSE(resp.Body, model), nil
		}
		return gaipToGeminiJSON(resp.Body, model), nil
	}
}

func gaipHTTPError(status int, bodyText string, header http.Header) *port.UpstreamResponse {
	st, msg, resetsAt := gaipParseError(status, bodyText, header)
	out := errorResponse(st, msg)
	b, _ := io.ReadAll(out.Body)
	out.Body = io.NopCloser(bytes.NewReader(b))
	out.ResetsAt = resetsAt
	return out
}
