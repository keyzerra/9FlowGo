package upstream

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Port of 9router open-sse/executors/antigravity.js (Google Cloud Code with
// the Antigravity IDE's identity). The translator produced the envelope
// {project, model, userAgent, request}; this file completes and sends it.

const antigravityMaxOutput = 64000

var (
	agImageModel     = regexp.MustCompile(`(?i)image`)
	agSizeSuffix     = regexp.MustCompile(`(\d+)x(\d+)$`)
	agDashSizeSuffix = regexp.MustCompile(`-\d+x\d+$`)
	agThinkingSuffix = regexp.MustCompile(`\([^()]+\)\s*$`)
	agRequestID      = regexp.MustCompile(`^agent/[^/]+/\d+/[^/]+/\d+$`)
	agTotalTokens    = regexp.MustCompile(`(?s)^<total_tokens>.*</total_tokens>$`)
	agBlacklist      = []string{"output_config", "thinking", "reasoning_effort", "reasoning", "enable_thinking", "thinking_budget", "thinkingConfig"}
	agRetry          = mergeRetry(map[int]retryEntry{429: {attempts: 3}, 500: {attempts: 3}, 503: {attempts: 3}, 504: {}})
)

func init() {
	customExecutors[catalog.ExecutorAntigravity] = (*HTTPExecutor).executeAntigravity
}

func (e *HTTPExecutor) executeAntigravity(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	if call.Action == port.ActionListModels {
		return e.listModels(ctx, call)
	}
	var body map[string]any
	if err := json.Unmarshal(call.Body, &body); err != nil || body == nil {
		return errorResponse(http.StatusBadRequest, "invalid request body"), nil
	}
	model := strings.TrimSpace(agThinkingSuffix.ReplaceAllString(call.Model, ""))
	if agImageModel.MatchString(model) {
		return e.runAntigravity(ctx, call, model, body, false)
	}

	req := tsMap(body["request"])
	if req != nil && isEmptyJS(req["sessionId"]) {
		client := call.ClientBody
		if client == nil {
			client = body
		}
		req["sessionId"] = ToNumericSessionID(ResolveSessionID(call.ClientHeaders, client, call.ConnectionID, "", "antigravity"))
	}
	scope := ReasoningScope(ThinkingScopeInput{
		Provider: call.Provider.ID, Model: model, ConnectionID: call.ConnectionID, APIKey: call.ClientKey,
		Headers: call.ClientHeaders, Body: call.ClientBody, SourceFormat: call.SourceFormat, TargetFormat: shared.FormatAntigravity,
		AccountChanged: call.AccountChanged, ProjectID: psdString(call, "projectId"),
	})
	PrepareSignedTurns(body, scope)
	CompleteImportedToolHistory(body, scope)
	resp, err := e.runAntigravity(ctx, call, model, body, call.Stream)
	if err != nil {
		return nil, err
	}
	return CaptureSignedTurns(resp, scope), nil
}

// runAntigravity is AntigravityExecutor.execute.
func (e *HTTPExecutor) runAntigravity(ctx context.Context, call port.UpstreamCall, model string, body map[string]any, stream bool) (*port.UpstreamResponse, error) {
	project := e.cloudCodeProject(ctx, call)
	budget := antigravity429Budget()
	image := agImageModel.MatchString(model)
	r, err := e.sendAntigravity(ctx, call, model, project, body, stream, &budget)
	if err != nil {
		return nil, err
	}
	if !image && isPromptRejection(r.status, r.errBody) {
		agGuard.remember(r.key, retryHeaderDelay(r.header, e.now()), e.now())
		if moved := moveSystemToContents(body); moved != nil {
			slog.Warn("antigravity refused the system prompt, retrying with it in the first user turn", "model", model)
			body = moved
			if r, err = e.sendAntigravity(ctx, call, model, project, body, stream, &budget); err != nil {
				return nil, err
			}
			if isPromptRejection(r.status, r.errBody) {
				agGuard.remember(r.key, retryHeaderDelay(r.header, e.now()), e.now())
			}
		}
	}
	strikeKey := call.ConnectionID + "|" + call.Model
	if r.status >= 300 {
		return antigravityError(r, strikeKey, e.now()), nil
	}
	agGuard.clearStrikes(strikeKey)
	out := r.resp
	if stream {
		if bad := awaitFirstChunk(out, antigravityReadiness()); bad != nil {
			return bad, nil
		}
	}

	inner, _ := json.Marshal(r.envelope["request"])
	hops := geminiLongDecodeHops(call.Provider.ID, model, inner, false)
	if hops == 0 {
		return out, nil
	}
	nextHop := func(token string) io.ReadCloser {
		next := tsCopy(body)
		req := tsCopy(tsMap(body["request"]))
		req["continuationToken"] = token
		next["request"] = req
		r, err := e.sendAntigravity(ctx, call, model, project, next, stream, &budget)
		if err != nil || r.status >= 300 {
			slog.Warn("LONG_DECODE continuation hop failed", "err", err)
			return nil
		}
		return r.resp.Body
	}
	if stream {
		out.Body = continueGeminiStream(ctx, out.Body, nextHop, hops)
	} else {
		out.Body = continueGeminiJSON(out.Body, nextHop, hops)
	}
	return out, nil
}

// agResult is one finished exchange; errBody is read when status >= 300.
type agResult struct {
	status   int
	header   http.Header
	resp     *port.UpstreamResponse
	errBody  []byte
	envelope map[string]any
	key      string
}

// sendAntigravity is BaseExecutor.execute with the Antigravity hooks. budget
// counts down the upstream 429s left for this client request.
func (e *HTTPExecutor) sendAntigravity(ctx context.Context, call port.UpstreamCall, model, project string, body map[string]any,
	stream bool, budget *int) (*agResult, error) {
	account := firstNonEmpty(call.ConnectionID, psdString(call, "email"), "unknown")
	local := func(status int, msg string) *agResult {
		resp := errorResponse(status, msg)
		b, _ := io.ReadAll(resp.Body)
		return &agResult{status: status, header: http.Header{}, resp: resp, errBody: b}
	}
	action := "generateContent"
	if stream {
		action = "streamGenerateContent?alt=sse"
	}
	url := strings.TrimRight(call.Provider.BaseURL, "/") + "/v1internal:" + action
	for attempt := 0; ; {
		envelope := e.transformAntigravity(call, model, project, tsMap(deepCopyV(body)))
		if envelope["project"] == "" {
			return local(http.StatusUnprocessableEntity, "Missing Google projectId for this Antigravity account: automatic onboarding "+
				"(loadCodeAssist/onboardUser) did not assign a Cloud Code project. Sign in to the Antigravity IDE once "+
				"with this Google account, or add the Project ID to the connection (Google may require this account "+
				"to bring its own GCP project)."), nil
		}
		key := refusalKey(account, envelope)
		if msg := agGuard.replay(key, e.now()); msg != "" {
			return local(http.StatusBadRequest, msg), nil
		}
		raw, err := json.Marshal(envelope)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		for k, v := range call.Provider.Headers {
			req.Header.Set(k, v)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+call.Secret)
		if stream {
			req.Header.Set("Accept", "text/event-stream")
		}
		resp, err := e.send(ctx, call, req)
		status, delay, retry := http.StatusBadGateway, agRetry[http.StatusBadGateway].delay, true
		var res *agResult
		if err != nil {
			if ctx.Err() != nil {
				return nil, err
			}
		} else {
			status = resp.StatusCode
			res = &agResult{status: status, header: resp.Header, resp: upstreamResponse(resp), envelope: envelope, key: key}
			if status < 300 {
				return res, nil
			}
			res.errBody, _ = io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			if status == http.StatusTooManyRequests {
				*budget--
				retry = *budget > 0
			}
			if retry {
				delay, retry = antigravityRetryDelay(status, resp.Header, res.errBody, attempt+1, e.now())
			}
		}
		if !retry || attempt >= agRetry[status].attempts {
			return res, err
		}
		attempt++
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
}

// antigravityError is parseError plus the strike breaker.
func antigravityError(r *agResult, strikeKey string, now time.Time) *port.UpstreamResponse {
	if isPromptRejection(r.status, r.errBody) {
		return errorResponse(http.StatusBadRequest, antigravityPromptRejected)
	}
	out := r.resp
	out.Body = io.NopCloser(bytes.NewReader(r.errBody))
	if r.status == http.StatusTooManyRequests || r.status == http.StatusConflict {
		out.ResetsAt = antigravityResetsAt(r.errBody, now)
		if until := agGuard.strike(strikeKey, now); !until.IsZero() && until.After(out.ResetsAt) {
			out.ResetsAt = until
		}
	}
	return out
}

func antigravityReadiness() time.Duration {
	return time.Duration(envInt("ANTIGRAVITY_STREAM_READINESS_TIMEOUT_MS", envInt("STREAM_FIRST_CHUNK_TIMEOUT_MS", 200000))) * time.Millisecond
}

// awaitFirstChunk makes an accepted request that never streams fail over. It
// returns nil when data arrived (and stays readable), else the error reply.
func awaitFirstChunk(resp *port.UpstreamResponse, wait time.Duration) *port.UpstreamResponse {
	src := resp.Body
	buf := make([]byte, 32<<10)
	n, err := (&idleReader{ReadCloser: src, wait: wait}).Read(buf)
	if n > 0 && err != port.ErrUpstreamStalled {
		rest := io.Reader(src)
		if err != nil {
			rest = errReader{err}
		}
		resp.Body = prefixedBody{io.MultiReader(bytes.NewReader(buf[:n]), rest), src}
		return nil
	}
	src.Close()
	if err == port.ErrUpstreamStalled {
		return errorResponse(http.StatusGatewayTimeout, "Antigravity accepted the request but returned no stream data before the readiness timeout.")
	}
	return errorResponse(http.StatusBadGateway, "Antigravity closed the stream before sending any data.")
}

// moveSystemToContents puts the system text in front of the first user turn;
// nil when there is none.
func moveSystemToContents(body map[string]any) map[string]any {
	req := tsCopy(tsMap(body["request"]))
	var parts []any
	for _, raw := range tsSlice(tsMap(req["systemInstruction"])["parts"]) {
		if t, _ := tsMap(raw)["text"].(string); strings.TrimSpace(t) != "" {
			parts = append(parts, raw)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	delete(req, "systemInstruction")
	req["contents"] = append([]any{map[string]any{"role": "user", "parts": parts}}, tsSlice(req["contents"])...)
	out := tsCopy(body)
	out["request"] = req
	return out
}

// completeImportedToolHistory marks unsigned tool calls of an imported
// conversation with Google's documented placeholder.
func CompleteImportedToolHistory(body map[string]any, scope *ThinkingScope) {
	if scope == nil || !scope.Gemini || !scope.Policy.Enabled || scope.Policy.ImportedToolFallback == nil {
		return
	}
	fallback := scope.Policy.ImportedToolFallback(scope.Model)
	target := body
	if r := tsMap(body["request"]); r != nil {
		target = r
	}
	contents := tsSlice(target["contents"])
	if fallback == "" {
		return
	}
	for i := 0; i+1 < len(contents); i++ {
		turn, next := tsMap(contents[i]), tsMap(contents[i+1])
		if turn["role"] != "model" || next["role"] != "user" {
			continue
		}
		parts := tsSlice(turn["parts"])
		first := slices.IndexFunc(parts, func(p any) bool { return tsMap(p)["functionCall"] != nil })
		if first < 0 || !isEmptyJS(thoughtValue(parts[first])) {
			continue
		}
		fc := tsMap(tsMap(parts[first])["functionCall"])
		var reply map[string]any
		for _, p := range tsSlice(next["parts"]) {
			if reply = tsMap(tsMap(p)["functionResponse"]); reply != nil {
				break
			}
		}
		if isEmptyJS(fc["name"]) || reply == nil || reply["name"] != fc["name"] ||
			(!isEmptyJS(reply["id"]) && !isEmptyJS(fc["id"]) && reply["id"] != fc["id"]) {
			continue
		}
		parts = slices.Clone(parts)
		part := tsCopy(tsMap(parts[first]))
		part["thoughtSignature"] = fallback
		parts[first] = part
		turn = tsCopy(turn)
		turn["parts"] = parts
		contents[i] = turn
	}
}

// ===================== request envelope =====================

func seedUUID(seed string) string {
	h := sha256.Sum256([]byte(seed))
	b := h[:16]
	b[6] = b[6]&0x0f | 0x50
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// antigravityIdentity builds requestId and the labels describing the same step.
func (e *HTTPExecutor) antigravityIdentity(body map[string]any, session, model, kind string, turns int) (string, map[string]any) {
	id, _ := body["requestId"].(string)
	trajectory, step := "", 1
	if agRequestID.MatchString(id) {
		parts := strings.Split(id, "/")
		trajectory = parts[3]
		step, _ = strconv.Atoi(parts[4])
	} else {
		trajectory = seedUUID("antigravity:trajectory:" + session + ":" + model + ":" + kind)
		step = max(1, turns*2-1)
		id = fmt.Sprintf("agent/%s/%d/%s/%d", seedUUID("antigravity:conversation:"+session), e.now().UnixMilli(), trajectory, step)
	}
	claude := strconv.FormatBool(strings.Contains(strings.ToLower(model), "claude"))
	return id, map[string]any{"last_step_index": strconv.Itoa(max(0, step-1)), "trajectory_id": trajectory,
		"used_claude": claude, "used_claude_conservative": claude}
}

// transformAntigravity is transformRequest; body is modified.
func (e *HTTPExecutor) transformAntigravity(call port.UpstreamCall, model, project string, body map[string]any) map[string]any {
	if project == "" {
		p, _ := body["project"].(string)
		project = strings.TrimSpace(p)
	}
	account := firstNonEmpty(psdString(call, "email"), call.ConnectionID)
	if agImageModel.MatchString(model) {
		return e.antigravityImageEnvelope(call, model, project, account, body)
	}
	if m, _ := body["model"].(string); m != "" {
		model = m
	}
	req := tsMap(body["request"])
	if req == nil {
		req = map[string]any{}
	}
	session, _ := req["sessionId"].(string)
	if session == "" {
		session = ResolveSessionID(call.ClientHeaders, body, account, "", "antigravity")
	}
	session = firstNonEmpty(ToNumericSessionID(session), session)

	var contents []any
	for _, raw := range tsSlice(req["contents"]) {
		c := tsCopy(tsMap(raw))
		parts := []any{}
		for _, pRaw := range tsSlice(c["parts"]) {
			p := tsMap(pRaw)
			if p["functionResponse"] != nil {
				c["role"] = "user"
			}
			// Unsigned thought text is not replayable.
			if isEmptyJS(p["thought"]) || p["functionCall"] != nil || !isEmptyJS(p["thoughtSignature"]) || !isEmptyJS(p["thought_signature"]) {
				parts = append(parts, pRaw)
			}
		}
		c["parts"] = parts
		contents = append(contents, c)
	}
	contents = translator.NormalizeGeminiContents(contents, model)
	if strings.Contains(strings.ToLower(model), "claude") {
		claudeToolResultsFirst(contents)
	}
	req["contents"] = contents

	if groups := tsSlice(req["tools"]); len(groups) > 0 {
		req["tools"] = antigravityToolGroups(groups)
	}
	delete(req, "toolConfig")
	if len(tsSlice(req["tools"])) > 0 {
		req["toolConfig"] = map[string]any{"functionCallingConfig": map[string]any{"mode": "VALIDATED"}}
	}
	delete(req, "safetySettings")
	for _, k := range agBlacklist {
		delete(req, k)
		delete(body, k)
	}
	rewriteAntigravitySystem(req)

	gc := tsMap(req["generationConfig"])
	if gc == nil {
		gc = map[string]any{}
	}
	if translator.IsGemini4Model(model) {
		delete(gc, "temperature")
		delete(gc, "topP")
		delete(gc, "topK")
	}
	limit := antigravityMaxOutput
	if ok, _ := geminiLongDecodeCaps(call.Provider.ID, model); ok {
		limit = geminiLongDecodeMaxOutput
	}
	if n, ok := tsIntOK(gc["maxOutputTokens"]); ok && n > limit {
		gc["maxOutputTokens"] = limit
	}
	req["generationConfig"] = gc
	req["sessionId"] = session

	// requestType on the chat path earns a detail-free 429; the official client omits it.
	for _, k := range []string{"requestType", "stream", "stream_options", "_compact"} {
		delete(body, k)
	}
	id, labels := e.antigravityIdentity(body, session, model, "agent", len(contents))
	merged := map[string]any{}
	for k, v := range tsMap(req["labels"]) {
		merged[k] = v
	}
	for k, v := range labels {
		merged[k] = v
	}
	req["labels"] = merged
	body["project"], body["model"], body["userAgent"] = project, model, "antigravity"
	body["requestId"], body["request"] = id, req
	return body
}

// claudeToolResultsFirst: Vertex wants a tool result right after its call, and
// rejects Claude Code's rolling token notice inside such a turn.
func claudeToolResultsFirst(contents []any) {
	for _, raw := range contents {
		c := tsMap(raw)
		parts := tsSlice(c["parts"])
		has := func(k string) bool {
			return slices.ContainsFunc(parts, func(p any) bool { return tsMap(p)[k] != nil })
		}
		if c["role"] != "user" || !has("functionResponse") || has("functionCall") {
			continue
		}
		var results, others []any
		for _, p := range parts {
			t, _ := tsMap(p)["text"].(string)
			switch {
			case agTotalTokens.MatchString(strings.TrimSpace(t)):
			case tsMap(p)["functionResponse"] != nil:
				results = append(results, p)
			default:
				others = append(others, p)
			}
		}
		c["parts"] = append(results, others...)
	}
}

// antigravityToolGroups merges all declarations into the one group Google takes.
func antigravityToolGroups(groups []any) []any {
	seen := map[string]bool{}
	decls := []any{}
	for _, g := range groups {
		for _, raw := range tsSlice(tsMap(g)["functionDeclarations"]) {
			fn := tsCopy(tsMap(raw))
			n, _ := fn["name"].(string)
			name := translator.SanitizeGeminiFunctionName(n)
			if seen[name] {
				continue
			}
			seen[name] = true
			fn["name"] = name
			if p := fn["parameters"]; isEmptyJS(p) {
				fn["parameters"] = map[string]any{"type": "object", "required": []any{"reason"}, "properties": map[string]any{
					"reason": map[string]any{"type": "string", "description": "Brief explanation"}}}
			} else {
				fn["parameters"] = translator.CleanJSONSchemaForAntigravity(p)
			}
			decls = append(decls, fn)
		}
	}
	if len(decls) == 0 {
		return []any{}
	}
	return []any{map[string]any{"functionDeclarations": decls}}
}

// rewriteAntigravitySystem removes competing-client branding and opens the
// system prompt with the Antigravity identity.
func rewriteAntigravitySystem(req map[string]any) {
	sys := tsMap(req["systemInstruction"])
	parts := []any{}
	identity := false
	for _, raw := range tsSlice(sys["parts"]) {
		p := tsCopy(tsMap(raw))
		if len(p) == 0 {
			continue
		}
		if t, ok := p["text"].(string); ok {
			for _, r := range antigravityRewrites {
				t = r.re.ReplaceAllLiteralString(t, r.to)
			}
			if strings.TrimSpace(t) == "" {
				continue
			}
			p["text"] = t
			identity = identity || strings.Contains(t, "You are Antigravity")
		}
		parts = append(parts, p)
	}
	if identity {
		sys["parts"] = parts
		return
	}
	if len(parts) == 0 || sys == nil {
		sys = map[string]any{"role": "user"}
	}
	sys["parts"] = append([]any{map[string]any{"text": antigravityDefaultSystem}}, parts...)
	req["systemInstruction"] = sys
}

// ===================== images =====================

func (e *HTTPExecutor) antigravityImageEnvelope(call port.UpstreamCall, model, project, account string, body map[string]any) map[string]any {
	ratio := "1:1"
	if m := agSizeSuffix.FindStringSubmatch(model); m != nil {
		w, _ := strconv.Atoi(m[1])
		h, _ := strconv.Atoi(m[2])
		if w > 16 || h > 16 {
			a, b := w, h
			for b != 0 {
				a, b = b, a%b
			}
			w, h = w/a, h/a
		}
		ratio = fmt.Sprintf("%d:%d", w, h)
	}
	model = agDashSizeSuffix.ReplaceAllString(model, "")
	src := body
	if r := tsMap(body["request"]); r != nil {
		src = r
	}
	contents := []any{}
	for _, raw := range tsSlice(src["contents"]) {
		c := tsMap(raw)
		var parts []any
		for _, pRaw := range tsSlice(c["parts"]) {
			p := tsMap(pRaw)
			if t, ok := p["text"]; ok {
				parts = append(parts, map[string]any{"text": t})
			} else if d := tsMap(p["inlineData"]); !isEmptyJS(d["data"]) {
				parts = append(parts, map[string]any{"inlineData": d})
			}
		}
		if len(parts) > 0 {
			role, _ := c["role"].(string)
			contents = append(contents, map[string]any{"role": firstNonEmpty(role, "user"), "parts": parts})
		}
	}
	gc := map[string]any{"temperature": 1.0, "topP": 0.95, "topK": 40, "maxOutputTokens": 8192, "imageConfig": map[string]any{"aspectRatio": ratio}}
	if translator.IsGemini4Model(model) {
		delete(gc, "temperature")
		delete(gc, "topP")
		delete(gc, "topK")
	}
	session := ResolveSessionID(call.ClientHeaders, body, account, "", "antigravity")
	id, labels := e.antigravityIdentity(body, session, model, "image_gen", len(contents))
	return map[string]any{"project": project, "model": model, "userAgent": "antigravity", "requestType": "image_gen", "requestId": id,
		"request": map[string]any{"contents": contents, "generationConfig": gc, "sessionId": session, "labels": labels}}
}

var (
	agImageDataURI = regexp.MustCompile(`^data:(image/[^;]+);base64,(.+)$`)
	agRatio        = regexp.MustCompile(`^\d{1,2}:\d{1,2}$`)
	agBase64Start  = regexp.MustCompile(`^[A-Za-z0-9+/]`)
)

func antigravityImageInput(v any) map[string]any {
	if m := tsMap(v); m != nil {
		v = firstAny(tsMap(m["image_url"])["url"], m["url"], m["data"], m["b64_json"])
	}
	s, _ := v.(string)
	if m := agImageDataURI.FindStringSubmatch(s); m != nil {
		return map[string]any{"inlineData": map[string]any{"mimeType": m[1], "data": m[2]}}
	}
	if len(s) > 100 && agBase64Start.MatchString(s) && !strings.HasPrefix(s, "http") {
		return map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": s}}
	}
	return nil
}

// antigravityImage is handlers/imageProviders/antigravity.js: /v1/images
// answered by a Gemini image model through the executor.
func (e *HTTPExecutor) antigravityImage(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	var in map[string]any
	if json.Unmarshal(call.Body, &in) != nil {
		return errorResponse(http.StatusBadRequest, "Invalid JSON body"), nil
	}
	prompt, _ := in["prompt"].(string)
	if prompt == "" {
		return errorResponse(http.StatusBadRequest, "Missing required field: prompt"), nil
	}
	model := call.Model
	if !agImageModel.MatchString(model) {
		model = "gemini-3.1-flash-image"
	}
	ratio, _ := in["aspect_ratio"].(string)
	if !agRatio.MatchString(ratio) {
		ratio = ""
		if size, _ := in["size"].(string); size != "" {
			ratio = sizeToAspect(size)
		}
	}
	if suffix := strings.Replace(ratio, ":", "x", 1); suffix != "" && !strings.Contains(model, suffix) {
		model += "-" + suffix
	}
	text := prompt
	if neg, _ := in["negative_prompt"].(string); neg != "" {
		text += "\n\nNegative prompt: " + neg
	}
	var refs, parts []any
	for _, k := range []string{"reference_images", "images", "reference_image", "image"} {
		if list, ok := in[k].([]any); ok {
			refs = append(refs, list...)
		} else if !isEmptyJS(in[k]) {
			refs = append(refs, in[k])
		}
	}
	for _, r := range refs[:min(len(refs), 10)] {
		if p := antigravityImageInput(r); p != nil {
			parts = append(parts, p)
		}
	}
	parts = append(parts, map[string]any{"text": text})
	resp, err := e.runAntigravity(ctx, call, model, map[string]any{"contents": []any{map[string]any{"role": "user", "parts": parts}}}, false)
	if err != nil || resp.Status >= 300 {
		return resp, err
	}
	defer resp.Body.Close()
	var v map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 128<<20)).Decode(&v); err != nil {
		return errorResponse(http.StatusBadGateway, "Antigravity returned an invalid response"), nil
	}
	v, _ = unwrapGemini(v)
	data := []any{}
	if c := tsSlice(v["candidates"]); len(c) > 0 {
		for _, p := range tsSlice(tsMap(tsMap(c[0])["content"])["parts"]) {
			if d := tsMap(tsMap(p)["inlineData"]); !isEmptyJS(d["data"]) {
				data = append(data, map[string]any{"b64_json": d["data"]})
			}
		}
	}
	if len(data) == 0 {
		data = append(data, map[string]any{"b64_json": "", "revised_prompt": prompt})
	}
	out := map[string]any{"created": e.now().Unix(), "data": data}
	if u := tsMap(v["usageMetadata"]); u != nil {
		out["_usage"] = u
	}
	return (&mediaReq{e: e, call: call, body: in, client: clientFrom(ctx, e.Client)}).imageAnswer(ctx, out)
}
