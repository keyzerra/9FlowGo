package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	builtin "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// Port of 9router open-sse/executors/kiro.js: the request is finished here
// (profile ARN, system prefix, session replay, canonicalization), sent to the
// first surface that accepts the account's token, and the EventStream answer
// is turned into OpenAI SSE behind an integrity gate.
//
// SECURITY: Kiro is deprecated in the original with RISK_NOTICE — the account
// may be banned for use outside the IDE, which these headers imitate. The
// client's system prompt travels inside the first user turn, because the
// surface rejects a top-level systemPrompt with 400 REQUEST_BODY_INVALID.

func init() { customExecutors[catalog.ExecutorKiro] = (*HTTPExecutor).executeKiro }

var kiroRateExceeded = regexp.MustCompile(`USER_REQUEST_RATE_EXCEEDED`)

// kiroRepairInstructions are appended to the current user turn on a retry.
var kiroRepairInstructions = map[string]string{
	"tool":        "Retry the previous response because its Kiro tool_call wrapper was malformed. If you use the wrapper tool named tool_call, its input must contain a non-empty name and an arguments field.",
	"ellipsis":    "Retry the previous response because it ended with only an ellipsis. Return the complete final answer, not only ... or ….",
	"short_final": "Retry the previous response because its final only announced a future action. Complete the check now and return the result or a concrete blocker.",
}

func (e *HTTPExecutor) executeKiro(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	if call.Action == port.ActionListModels {
		return e.kiroListModels(ctx, call)
	}
	var body map[string]any
	if json.Unmarshal(call.Body, &body) != nil || body == nil {
		return errorResponse(http.StatusBadRequest, "invalid request body"), nil
	}
	payload, meta, refusal := e.kiroPayload(call, body)
	if refusal != nil {
		return refusal, nil
	}

	mode := strings.ToLower(firstNonEmpty(os.Getenv("NINEROUTER_KIRO_CREATE_RESPONSE"), os.Getenv("KIRO_CREATE_RESPONSE"), "auto"))
	if mode == "always" {
		if out := e.kiroCreateResponse(ctx, call, payload, meta); out != nil {
			return out, nil
		}
	}

	resp, err := e.kiroSend(ctx, call, payload)
	if err != nil {
		return nil, err
	}
	// Accounts in Kiro's create_response_api experiment answer the legacy
	// endpoint with 429 USER_REQUEST_RATE_EXCEEDED even on full quota.
	if resp.StatusCode == http.StatusTooManyRequests && mode != "off" {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader(b))
		if kiroRateExceeded.Match(b) {
			slog.Default().Warn("kiro rate limit on generateAssistantResponse, falling back to /v1/responses")
			if out := e.kiroCreateResponse(ctx, call, payload, meta); out != nil {
				return out, nil
			}
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return upstreamResponse(resp), nil
	}

	out := upstreamResponse(resp)
	out.ContentType = "text/event-stream"
	model := jsString(meta["model"])
	nameMap := kiroNameMap(meta)
	if strings.EqualFold(os.Getenv("KIRO_INTEGRITY_GATE"), "off") {
		// Streaming through forfeits the repair retry.
		out.Body = e.kiroStreamBody(resp.Body, model, nameMap)
		return out, nil
	}
	out.Body = e.kiroIntegrityGate(ctx, call, payload, meta, resp)
	return out, nil
}

// kiroNameMap is the sanitized→client tool-name map the translator left behind.
func kiroNameMap(meta map[string]any) map[string]string {
	out := map[string]string{}
	for original, sanitized := range asMapAny(meta["nameMap"]) {
		if name := jsString(sanitized); name != "" && name != original {
			out[name] = original
		}
	}
	return out
}

// kiroStreamBody transforms the EventStream as it arrives.
func (e *HTTPExecutor) kiroStreamBody(src io.ReadCloser, model string, nameMap map[string]string) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() {
		defer src.Close()
		state := newKiroStreamState(model, nameMap, 0, slog.Default())
		state.run(src, pw)
		pw.Close()
	}()
	return pr
}

// kiroPayload finishes the translated body: the account's profile, the system
// prefix, session replay and the strict conversation shape.
func (e *HTTPExecutor) kiroPayload(call port.UpstreamCall, body map[string]any) (map[string]any, map[string]any, *port.UpstreamResponse) {
	meta := asMapAny(body[translator.KiroMeta])
	delete(body, translator.KiroMeta)
	if meta == nil && asMapAny(body["conversationState"]) != nil { // already built (translator page)
		if arn := kiroProfileARN(call); arn != "" {
			body["profileArn"] = arn
		}
		return body, map[string]any{"model": call.Model, "upstream": call.Model}, nil
	}
	requested := firstNonEmpty(jsString(meta["model"]), call.Model)
	clean, upstream, agentic, _, override := translator.ResolveKiroModelIntent(requested)
	if u := jsString(meta["upstream"]); u != "" {
		upstream = u
	}

	// The thinking intent is read from the client's own request, in whatever
	// dialect it used.
	client := call.ClientBody
	if client == nil {
		client = body
	}
	thinkingBody := translator.ApplyKiroThinkingOverride(client, override)
	headers := map[string]string{}
	for k, v := range call.ClientHeaders {
		headers[k] = v
	}
	for k, v := range call.Headers {
		headers[k] = v
	}
	budget := translator.ResolveKiroThinkingBudget(thinkingBody, headers, clean)
	fields := translator.BuildKiroEffortFields(thinkingBody, upstream)
	native := translator.UsesKiroNativeGptEffort(thinkingBody, upstream)

	var parts []string
	if budget >= 0 && !native {
		parts = append(parts, translator.BuildKiroThinkingPrefix(budget))
	}
	if agentic {
		parts = append(parts, translator.KiroAgenticSystemPrompt)
	}
	if system := jsString(meta["system"]); system != "" {
		parts = append(parts, system)
	}
	systemPrompt := strings.Join(parts, "\n\n")
	currentTime := "[Context: Current time is " + e.now().UTC().Format("2006-01-02T15:04:05.000Z") + "]"
	prefix := currentTime
	if systemPrompt != "" {
		prefix = systemPrompt + "\n\n" + currentTime
	}

	identity := ResolveSessionIdentity(call.ClientHeaders, client, call.ConnectionID, call.Options["workspaceId"], "kiro")
	conversationID := identity.SessionID
	// Kept for parity: the original resolves a continuation id per session.
	_ = ResolveContinuationID(conversationID, call.ConnectionID, "kiro", identity.Ephemeral)

	cs := asMapAny(body["conversationState"])
	history, current, _ := applyKiroSessionReplay(kiroReplayInput{
		conversationID: conversationID, connectionID: call.ConnectionID, modelID: upstream,
		systemPrompt: systemPrompt, prefix: prefix, currentPrefix: currentTime,
		history: tsSlice(cs["history"]), current: asMapAny(cs["currentMessage"]),
	})

	toolSpecs := tsSlice(meta["toolSpecs"])
	nameMap := map[string]string{}
	for original, sanitized := range asMapAny(meta["nameMap"]) {
		nameMap[original] = jsString(sanitized)
	}
	canonical := translator.CanonicalizeKiroConversation(history, current, upstream, toolSpecs, nameMap)
	if !canonical.Valid() {
		// The canonicalizer already took its second chance (flatten every
		// structured tool turn, then re-validate). A body still invalid here
		// cannot be made shippable and Kiro would answer 400
		// REQUEST_BODY_INVALID, so refuse locally instead of spending an
		// upstream call and a cooldown. The taxonomy names the bad turn.
		reason := strings.Join(canonical.Errors, ", ")
		slog.Default().Error("kiro refusing invalid conversation", "errors", reason, "turns", len(canonical.History)+1)
		return nil, nil, errorResponse(http.StatusBadRequest,
			"kiro: conversation cannot be represented on the wire ("+firstNonEmpty(reason, "unknown")+")")
	}

	user := asMapAny(canonical.Current["userInputMessage"])
	currentMessage := map[string]any{
		"content": firstNonEmpty(jsString(user["content"]), ""),
		"modelId": upstream,
		"origin":  "AI_EDITOR",
	}
	if images := tsSlice(user["images"]); len(images) > 0 {
		currentMessage["images"] = images
	}
	if ctx := asMapAny(user["userInputMessageContext"]); ctx != nil {
		currentMessage["userInputMessageContext"] = ctx
	}

	payload := map[string]any{"conversationState": map[string]any{
		"chatTriggerType": "MANUAL",
		"conversationId":  conversationID,
		"currentMessage":  map[string]any{"userInputMessage": currentMessage},
		"history":         canonical.History,
	}}
	if arn := kiroProfileARN(call); arn != "" {
		payload["profileArn"] = arn
	}
	if fields != nil {
		payload["additionalModelRequestFields"] = fields
	}
	if inference := asMapAny(body["inferenceConfig"]); len(inference) > 0 {
		payload["inferenceConfig"] = inference
	}
	if meta == nil {
		meta = map[string]any{}
	}
	meta["model"], meta["upstream"] = requested, upstream
	return payload, meta, nil
}

// kiroSend walks the surfaces: an endpoint or auth failure falls through to
// the next one, while a payload-invalid 400 is terminal — the same body
// cannot be repaired by sending it elsewhere.
func (e *HTTPExecutor) kiroSend(ctx context.Context, call port.UpstreamCall, payload map[string]any) (*http.Response, error) {
	raw := marshalRaw(payload)
	endpoints := kiroEndpoints(call)
	var last *http.Response
	for i, url := range endpoints {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		kiroRequestHeaders(req, call)
		resp, err := e.send(ctx, call, req)
		if err != nil {
			if i+1 < len(endpoints) && ctx.Err() == nil {
				continue
			}
			return nil, err
		}
		if resp.StatusCode/100 == 2 || i+1 >= len(endpoints) {
			return resp, nil
		}
		if !kiroEndpointFallback[resp.StatusCode] && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < 500 {
			return resp, nil
		}
		// Keep the last answer in case every surface refuses.
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader(b))
		last = resp
	}
	if last != nil {
		return last, nil
	}
	return nil, fmt.Errorf("kiro: no endpoint answered")
}

// kiroAttempt is one verdict of the integrity gate.
type kiroAttempt struct {
	kind    string // complete | ellipsis | short_final | invalid_tool | retryable_stop | terminal_stop | upstream_error | missing_terminal
	message string
	diag    kiroDiag
	bytes   []byte
}

// kiroIntegrityGate buffers the transformed stream, judges it, and allows one
// bounded repair retry before releasing bytes to the client.
func (e *HTTPExecutor) kiroIntegrityGate(ctx context.Context, call port.UpstreamCall,
	payload, meta map[string]any, resp *http.Response) io.ReadCloser {

	pr, pw := io.Pipe()
	model := jsString(meta["model"])
	nameMap := kiroNameMap(meta)
	repairEnabled := psd(call)["kiroToolCallRepair"] != false && !strings.EqualFold(os.Getenv("KIRO_TOOL_CALL_REPAIR"), "false")
	maxBytes := envInt("KIRO_TOOL_CALL_REPAIR_BUFFER_MAX_BYTES", kiroRepairBufferMax)
	legacy := envInt("KIRO_TOOL_CALL_REPAIR_TIMEOUT_MS", envInt("STREAM_FIRST_CHUNK_TIMEOUT_MS", 200_000))
	ttft := time.Duration(envInt("KIRO_TOOL_CALL_REPAIR_TTFT_TIMEOUT_MS", legacy)) * time.Millisecond
	stall := time.Duration(envInt("KIRO_TOOL_CALL_REPAIR_STALL_TIMEOUT_MS", legacy)) * time.Millisecond

	go func() {
		defer pw.Close()
		// A gate that holds the stream must prove the socket lives.
		beat := time.NewTicker(10 * time.Second)
		defer beat.Stop()
		done := make(chan struct{})
		go func() {
			for {
				select {
				case <-done:
					return
				case <-beat.C:
					if _, err := pw.Write([]byte(": kiro-validation\n\n")); err != nil {
						return
					}
				}
			}
		}()
		defer close(done)

		first := e.kiroReadAttempt(ctx, resp.Body, model, nameMap, maxBytes, ttft, stall, "initial")
		switch {
		case first.kind == "complete":
			pw.Write(first.bytes)
			return
		case first.kind == "terminal_stop" || first.kind == "upstream_error":
			pw.Write(kiroIntegrityFailure(first))
			return
		case first.kind == "invalid_tool" && !repairEnabled:
			pw.Write(kiroSSEError("invalid_kiro_tool_call", first.message, first.diag))
			return
		}

		retryBody := payload
		if kind, ok := map[string]string{"ellipsis": "ellipsis", "short_final": "short_final", "invalid_tool": "tool"}[first.kind]; ok {
			retryBody = kiroWithRepairInstruction(payload, kind)
		}
		retry, err := e.kiroSend(ctx, call, retryBody)
		if ctx.Err() != nil {
			if retry != nil && retry.Body != nil {
				retry.Body.Close()
			}
			pw.CloseWithError(ctx.Err())
			return
		}
		if err != nil {
			// Exhausted/rejected retries surface a bounded gate failure, never a
			// replay of earlier provider output. Cancellation stays cancellation.
			if ctx.Err() != nil {
				pw.CloseWithError(ctx.Err())
				return
			}
			pw.Write(kiroSSEError("kiro_integrity_gate_failed", "no answer queued", nil))
			return
		}
		if retry.StatusCode/100 != 2 {
			status := retry.StatusCode
			timer := time.AfterFunc(stall, func() { retry.Body.Close() })
			prefix, readErr := io.ReadAll(io.LimitReader(retry.Body, min(int64(maxBytes), 4096)))
			if timer.Stop() {
				retry.Body.Close()
			}
			if ctx.Err() != nil {
				pw.CloseWithError(ctx.Err())
				return
			}
			message := string(prefix)
			if readErr != nil || message == "" {
				message = fmt.Sprintf("Kiro integrity retry failed with HTTP %d", status)
			}
			pw.Write(kiroSSEError("kiro_integrity_retry_upstream_error", message, map[string]any{"status": status}))
			return
		}
		second := e.kiroReadAttempt(ctx, retry.Body, model, nameMap, maxBytes, ttft, stall, "retry")
		switch second.kind {
		case "complete":
			pw.Write(second.bytes)
		case "terminal_stop", "upstream_error":
			pw.Write(kiroIntegrityFailure(second))
		default:
			code := map[string]string{
				"ellipsis":     "kiro_ellipsis_retry_failed",
				"short_final":  "kiro_short_final_retry_failed",
				"invalid_tool": "kiro_tool_call_repair_retry_failed",
			}[second.kind]
			if code == "" {
				code = "kiro_missing_terminal_retry_failed"
			}
			pw.Write(kiroSSEError(code,
				"Kiro integrity validation failed after one bounded retry: "+firstNonEmpty(second.message, second.kind),
				map[string]any{"attempts": []any{first.diag, second.diag}}))
		}
	}()
	return pr
}

// kiroWithRepairInstruction appends the instruction to the current user turn.
// It never goes into a top-level systemPrompt: kiro.dev answers any body
// carrying that field with 400 REQUEST_BODY_INVALID.
func kiroWithRepairInstruction(payload map[string]any, kind string) map[string]any {
	out := asMapAny(deepCopyV(payload))
	instruction := kiroRepairInstructions[kind]
	if instruction == "" {
		instruction = "Retry the previous incomplete Kiro response."
	}
	user := asMapAny(asMapAny(asMapAny(asMapAny(out["conversationState"])["currentMessage"])["userInputMessage"]))
	if user == nil {
		return out
	}
	if content, _ := user["content"].(string); content != "" {
		user["content"] = content + "\n\n" + instruction
	} else {
		user["content"] = instruction
	}
	return out
}

// kiroIntegrityFailure names the terminal failure for the client.
func kiroIntegrityFailure(a kiroAttempt) []byte {
	code := "kiro_unknown_stop_reason"
	switch {
	case a.diag.Provenance == "integrity_buffer_exceeded":
		code = "kiro_integrity_buffer_exceeded"
	case a.kind == "upstream_error":
		code = "kiro_upstream_eventstream_error"
	case a.diag.Disposition == "terminal_refusal":
		code = "kiro_terminal_refusal"
	case a.diag.Disposition == "terminal_incomplete":
		code = "kiro_terminal_incomplete"
	}
	return kiroSSEError(code, firstNonEmpty(a.message, "Kiro stream ended with a terminal failure"), a.diag)
}

// kiroReadAttempt transforms one answer into a buffer and judges it.
func (e *HTTPExecutor) kiroReadAttempt(ctx context.Context, src io.ReadCloser, model string,
	nameMap map[string]string, maxBytes int, ttft, stall time.Duration, attempt string) kiroAttempt {

	defer src.Close()
	state := newKiroStreamState(model, nameMap, max(1, maxBytes/2), slog.Default())
	buf := &kiroBoundedBuffer{limit: maxBytes}

	// Stop reading when the answer stalls: before the first byte it is the
	// time-to-first-token budget, afterwards the stall budget.
	watch, cancelWatch := context.WithCancel(ctx)
	defer cancelWatch()
	go func() {
		deadline := time.NewTimer(ttft)
		defer deadline.Stop()
		for {
			seen := buf.writes.Load()
			select {
			case <-watch.Done():
				return
			case <-deadline.C:
				if buf.writes.Load() == seen {
					buf.stall.Store(true)
					src.Close()
					return
				}
				deadline.Reset(stall)
			}
		}
	}()

	diag := state.run(src, buf)
	diag.Attempt = attempt
	if buf.exceeded {
		return kiroAttempt{kind: "terminal_stop",
			message: fmt.Sprintf("Kiro integrity buffer exceeded %d bytes", maxBytes),
			diag:    kiroDiag{Provenance: "integrity_buffer_exceeded", Attempt: attempt}}
	}
	if buf.stall.Load() {
		phase := "stalled"
		if buf.writes.Load() == 0 {
			phase = "timed out before first chunk"
		}
		return kiroAttempt{kind: "missing_terminal", message: "Kiro integrity validation " + phase,
			diag: kiroDiag{Attempt: attempt, Provenance: "transport_read_error", Transport: "upstream_error",
				Disposition: "terminal_incomplete", ResponseState: "no_semantic_output", EventCounts: map[string]int{}}}
	}

	content, reasoning, hasTools, upstreamErr := kiroInspectSSE(buf.Bytes())
	switch diag.Disposition {
	case "retryable_protocol_failure":
		kind := "retryable_stop"
		if diag.Provenance == "invalid_tool_call" {
			kind = "invalid_tool"
		}
		return kiroAttempt{kind: kind, message: upstreamErr, diag: diag}
	case "terminal_incomplete", "terminal_refusal", "unknown_failure":
		kind := "missing_terminal"
		switch diag.Provenance {
		case "upstream_eventstream_error":
			kind = "upstream_error"
		case "integrity_buffer_exceeded", "metadata_stop_reason", "message_stop_event":
			kind = "terminal_stop"
		}
		return kiroAttempt{kind: kind, message: upstreamErr, diag: diag}
	}
	if upstreamErr != "" {
		return kiroAttempt{kind: "missing_terminal", message: upstreamErr, diag: diag}
	}
	if !hasTools {
		if kiroEllipsisOnly(content) || (strings.TrimSpace(content) == "" && kiroEllipsisOnly(reasoning)) {
			return kiroAttempt{kind: "ellipsis", diag: diag}
		}
		if kiroShortFutureAction(content) {
			return kiroAttempt{kind: "short_final", diag: diag}
		}
	}
	return kiroAttempt{kind: "complete", diag: diag, bytes: buf.Bytes()}
}

// kiroBoundedBuffer collects the transformed stream up to a byte bound.
type kiroBoundedBuffer struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
	writes   atomic.Int64
	stall    atomic.Bool
}

func (b *kiroBoundedBuffer) Write(p []byte) (int, error) {
	if b.exceeded {
		return 0, fmt.Errorf("kiro integrity buffer exceeded %d bytes", b.limit)
	}
	if b.buf.Len()+len(p) > b.limit {
		b.exceeded = true
		return 0, fmt.Errorf("kiro integrity buffer exceeded %d bytes", b.limit)
	}
	b.writes.Add(1)
	return b.buf.Write(p)
}

func (b *kiroBoundedBuffer) Bytes() []byte { return b.buf.Bytes() }

// kiroInspectSSE reads back what the transform emitted.
func kiroInspectSSE(b []byte) (content, reasoning string, hasTools bool, upstreamErr string) {
	for _, line := range strings.Split(string(b), "\n") {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "" || data == "[DONE]" {
			continue
		}
		var event map[string]any
		if json.Unmarshal([]byte(data), &event) != nil {
			continue
		}
		if err := asMapAny(event["error"]); err != nil {
			upstreamErr = jsString(err["message"])
		}
		for _, raw := range tsSlice(event["choices"]) {
			delta := asMapAny(asMapAny(raw)["delta"])
			if s, ok := delta["content"].(string); ok {
				content += s
			}
			if s, ok := delta["reasoning_content"].(string); ok {
				reasoning += s
			}
			if len(tsSlice(delta["tool_calls"])) > 0 {
				hasTools = true
			}
		}
	}
	return content, reasoning, hasTools, upstreamErr
}

func kiroEllipsisOnly(v string) bool {
	switch strings.TrimSpace(v) {
	case "...", "…":
		return true
	}
	return false
}

// kiroCreateResponse runs the /v1/responses fallback; nil means "not usable",
// and the caller keeps the original answer.
func (e *HTTPExecutor) kiroCreateResponse(ctx context.Context, call port.UpstreamCall,
	payload, meta map[string]any) *port.UpstreamResponse {

	url := kiroCreateResponseURL(kiroRegion(call))
	crBody := kiroCreateResponseBody(payload, kiroProfileARN(call), jsString(meta["upstream"]))
	raw := marshalRaw(crBody)
	send := func() (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		kiroCreateResponseHeaders(req, call, kiroProfileARN(call))
		return e.send(ctx, call, req)
	}
	resp, err := send()
	if err != nil {
		slog.Default().Error("kiro CreateResponse network failure", "err", err)
		return nil
	}
	// Kiro allows one request at a time; absorb a burst with one retry.
	if resp.StatusCode == http.StatusTooManyRequests && ctx.Err() == nil {
		resp.Body.Close()
		slog.Default().Warn("kiro CreateResponse rate limited, retrying once")
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(1500 * time.Millisecond):
		}
		if resp, err = send(); err != nil {
			return nil
		}
	}
	if resp.StatusCode/100 != 2 {
		slog.Default().Warn("kiro CreateResponse refused", "status", resp.StatusCode)
		return upstreamResponse(resp)
	}
	out := upstreamResponse(resp)
	out.ContentType = "text/event-stream"
	out.Body = kiroCreateResponseStream(resp.Body, jsString(meta["model"]))
	return out
}

// kiroListModels reads the account's live catalog (ListAvailableModels).
func (e *HTTPExecutor) kiroListModels(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	profileARN := psdString(call, "profileArn")
	region := kiroRegion(call)
	// The region of the profile wins: that is where the catalog lives.
	if parts := strings.Split(profileARN, ":"); len(parts) >= 4 && parts[3] != "" {
		region = parts[3]
	}
	method := kiroAuthMethod(call)
	query := "?origin=AI_EDITOR"
	if profileARN != "" && method != "api_key" {
		query += "&profileArn=" + url.QueryEscape(profileARN)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://q."+region+".amazonaws.com/ListAvailableModels"+query, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range kiroIdentityHeaders(call, "runtime") {
		req.Header.Set(k, v)
	}
	req.Header.Set("x-amzn-kiro-agent-mode", "vibe")
	req.Header.Set("x-amzn-codewhisperer-optout", "true")
	req.Header.Set("amz-sdk-request", "attempt=1; max=1")
	req.Header.Set("amz-sdk-invocation-id", copilotRequestID())
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+call.Secret)
	switch method {
	case "api_key":
		req.Header.Set("TokenType", "API_KEY")
	case "external_idp":
		req.Header.Set("TokenType", "EXTERNAL_IDP")
	}
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return errorResponse(resp.StatusCode, "Kiro ListAvailableModels "+fmt.Sprint(resp.StatusCode)+": "+string(b)), nil
	}
	var list struct {
		Models []builtin.KiroLiveModel `json:"models"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&list) != nil {
		return errorResponse(http.StatusBadGateway, "invalid model list"), nil
	}
	models := builtin.KiroLiveModels(list.Models)
	if len(models) == 0 {
		return errorResponse(http.StatusBadGateway, "Kiro returned no models"), nil
	}
	data := make([]any, 0, len(models))
	for _, m := range models {
		data = append(data, map[string]any{"id": m.ID, "name": m.Name})
	}
	return jsonResult(map[string]any{"data": data})
}
