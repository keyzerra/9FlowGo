package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Port of 9router open-sse/executors/codex.js — ChatGPT Codex backend
// (Responses API, always streaming, store=false).

const (
	encryptedReasoning    = "reasoning.encrypted_content"
	codexPersistentLevel  = "persistent"
	codexPersistentEffort = "disabled"
	codexImageTimeout     = 15 * time.Second
)

func init() { customExecutors[catalog.ExecutorCodex] = (*HTTPExecutor).executeCodex }

var (
	codexServerID    = regexp.MustCompile(`^(rs|fc|resp|msg)_`)
	modelLevelSuffix = regexp.MustCompile(`\([^()]+\)\s*$`)
	codexHostedTools = map[string]bool{"image_generation": true, "web_search": true, "web_search_preview": true, "file_search": true,
		"computer": true, "computer_use_preview": true, "code_interpreter": true, "mcp": true, "local_shell": true, "tool_search": true}
	codexAllowlist = map[string]bool{"model": true, "input": true, "instructions": true, "tools": true, "tool_choice": true,
		"stream": true, "store": true, "reasoning": true, "service_tier": true, "include": true, "prompt_cache_key": true,
		"client_metadata": true, "text": true, "parallel_tool_calls": true}
	codexSuffixLevels = []string{"none", "minimal", "low", "medium", "high", "xhigh"}
	codexGPT56Levels  = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}
)

// codexRequest is the transformed body plus what the headers and URL need.
type codexRequest struct {
	body      map[string]any
	sessionID string
	lite      bool
	compact   bool
}

func codexModel(p catalog.Provider, id string) (catalog.Model, bool) {
	return p.Model(strings.TrimSpace(modelLevelSuffix.ReplaceAllString(id, "")))
}

func codexIsLite(p catalog.Provider, id string) bool {
	m, ok := codexModel(p, id)
	return ok && m.ResponsesLite
}

// codexThinkingLevels mirrors getThinkingLevels("codex", model) where the set
// changes the outcome of normalizeReasoningEffort.
func codexThinkingLevels(p catalog.Provider, id string) []string {
	if m, ok := codexModel(p, id); ok && len(m.ThinkingLevels) > 0 {
		return m.ThinkingLevels
	}
	switch {
	case strings.Contains(id, "gpt-5.6-sol"), strings.Contains(id, "gpt-5.6-terra"):
		return append(slices.Clone(codexGPT56Levels), "ultra")
	case strings.Contains(id, "gpt-6"), strings.Contains(id, "gpt-5.6-luna"):
		return codexGPT56Levels
	}
	return nil
}

// codexEffort mirrors normalizeReasoningEffort; "" means "leave it out".
func codexEffort(p catalog.Provider, model, value string) string {
	levels := codexThinkingLevels(p, model)
	switch {
	case value == codexPersistentLevel:
		if slices.Contains(levels, value) {
			return codexPersistentEffort
		}
		return ""
	case slices.Contains(levels, value):
		return value
	case codexIsLite(p, model) && (value == "none" || value == "minimal"):
		return "low"
	case value == "ultra" && slices.Contains(levels, "max"):
		return "max"
	case value == "max" || value == "ultra":
		return "xhigh"
	}
	return value
}

func hasWebSearch(tools any) bool {
	list, _ := tools.([]any)
	for _, t := range list {
		if tsMap(t)["type"] == "web_search" {
			return true
		}
	}
	return false
}

// normalizeCodexTools flattens Chat-Completions tools into the Responses shape
// and drops the ones Codex does not know.
func normalizeCodexTools(body map[string]any) {
	tools, ok := body["tools"].([]any)
	if !ok {
		return
	}
	valid := map[string]bool{}
	kept := []any{}
	for _, x := range tools {
		tool := tsMap(x)
		if tool == nil {
			continue
		}
		typ, _ := tool["type"].(string)
		name, named := tool["name"].(string)
		fn := tsMap(tool["function"])
		if typ == "namespace" {
			for _, s := range tsSlice(tool["tools"]) {
				st := tsMap(s)
				if n := truncRunes(strings.TrimSpace(tsString(st["name"])), 128); n != "" {
					valid[n] = true
				}
				if isObject(st["parameters"]) {
					st["parameters"] = StripCodexUnsupportedPatterns(st["parameters"])
				}
			}
			kept = append(kept, tool)
			continue
		}
		if typ != "function" {
			if typ == "custom" || (typ != "" && isEmptyJS(tool["function"]) && !named && codexHostedTools[typ]) {
				kept = append(kept, tool)
			}
			continue
		}
		if !named {
			name, _ = fn["name"].(string)
		}
		if name = strings.TrimSpace(name); name == "" {
			continue
		}
		desc, ok := tool["description"].(string)
		if !ok {
			desc, _ = fn["description"].(string)
		}
		params := tsMap(tool["parameters"])
		if params == nil {
			params = tsMap(fn["parameters"])
		}
		if params == nil {
			params = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out := map[string]any{"type": "function", "name": truncRunes(name, 128), "parameters": StripCodexUnsupportedPatterns(params)}
		if desc != "" {
			out["description"] = desc
		}
		strict, ok := tool["strict"].(bool)
		if !ok {
			strict, ok = fn["strict"].(bool)
		}
		if ok {
			out["strict"] = strict
		}
		valid[name] = true
		kept = append(kept, out)
	}
	body["tools"] = kept
	if tc := tsMap(body["tool_choice"]); tc != nil && tc["type"] == "function" {
		if n := strings.TrimSpace(tsString(tc["name"])); n == "" || !valid[n] {
			delete(body, "tool_choice")
		}
	}
}

func codexTextInput(text string) []any {
	return []any{map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": text}}}}
}

// moveLiteTools moves tools carried by a Lite input prefix back to body.tools:
// hosted search only runs on regular Responses. It reports whether a prefix
// was converted.
func moveLiteTools(body map[string]any) bool {
	key := func(x any) string {
		t := tsMap(x)
		return tsString(t["type"]) + ":" + firstNonEmptyStr(tsString(t["name"]), tsString(tsMap(t["function"])["name"]))
	}
	input, _ := body["input"].([]any)
	tools := slices.Clone(tsSlice(body["tools"]))
	seen := map[string]bool{}
	for _, t := range tools {
		seen[key(t)] = true
	}
	kept := make([]any, 0, len(input))
	converted := false
	for _, x := range input {
		item := tsMap(x)
		if item["type"] != "additional_tools" {
			kept = append(kept, x)
			continue
		}
		converted = true
		for _, t := range tsSlice(item["tools"]) {
			if k := key(t); !seen[k] {
				seen[k] = true
				tools = append(tools, t)
			}
		}
	}
	if tools == nil {
		tools = []any{}
	}
	body["tools"], body["input"] = tools, kept
	return converted
}

func codexNeedsRegular(body map[string]any) bool {
	if hasWebSearch(body["tools"]) {
		return true
	}
	for _, x := range tsSlice(body["input"]) {
		if item := tsMap(x); item["type"] == "additional_tools" && hasWebSearch(item["tools"]) {
			return true
		}
	}
	return false
}

// transformCodexRequest mirrors CodexExecutor.transformRequest. body is owned
// by the call.
func transformCodexRequest(call port.UpstreamCall, body map[string]any, scope *ThinkingScope) codexRequest {
	p := call.Provider
	req := codexRequest{body: body, compact: tsBool(call.ClientBody["_compact"])}
	delete(body, "_compact")
	if body["prompt_cache_key"] == nil && call.ClientBody["prompt_cache_key"] != nil {
		body["prompt_cache_key"] = call.ClientBody["prompt_cache_key"]
	}
	// resolveCacheSessionId: client session → assistant-text hash → workspace → connection.
	req.sessionID = ResolveSessionID(call.ClientHeaders, body, call.ConnectionID, psdString(call, "workspaceId"), "codex")

	switch in := body["input"].(type) {
	case string:
		if strings.TrimSpace(in) == "" {
			in = "..."
		}
		body["input"] = PrepareReasoningInput(codexTextInput(in), scope, body)
	case []any:
		if len(in) == 0 {
			in = codexTextInput("...")
		}
		body["input"] = PrepareReasoningInput(in, scope, body)
	}
	if r := tsMap(body["reasoning"]); r != nil {
		for _, k := range []string{"encrypted_content", "signature", "thoughtSignature"} {
			delete(r, k)
		}
	}
	model := firstNonEmptyStr(tsString(body["model"]), call.Model)
	if m, ok := codexModel(p, model); ok && m.Upstream != "" {
		model = m.Upstream
	}
	auto := body["_autoCodexWebSearch"] == true
	delete(body, "_autoCodexWebSearch")
	if auto && !hasWebSearch(body["tools"]) {
		body["tools"] = append(slices.Clone(tsSlice(body["tools"])), map[string]any{"type": "web_search"})
	}
	convertedPrefix := false
	if codexIsLite(p, model) && isArray(body["input"]) && codexNeedsRegular(body) {
		convertedPrefix = moveLiteTools(body)
	}
	req.lite = codexIsLite(p, model) && !hasWebSearch(body["tools"])

	if in, ok := body["input"].([]any); isEmptyJS(body["input"]) || ok && len(in) == 0 {
		body["input"] = codexTextInput("...")
	}
	if in, ok := body["input"].([]any); ok {
		kept := make([]any, 0, len(in))
		for _, x := range in {
			if s, ok := x.(string); ok && codexServerID.MatchString(s) {
				continue
			}
			if item := tsMap(x); item != nil {
				// role=system → developer keeps prompts in the cacheable prefix.
				if item["role"] == "system" && (isEmptyJS(item["type"]) || item["type"] == "message") {
					item["role"] = "developer"
				}
				// Server-generated ids cannot be resolved with store=false.
				if item["type"] == "item_reference" {
					continue
				}
				if id, ok := item["id"].(string); ok && codexServerID.MatchString(id) &&
					!(req.lite && item["role"] == "developer" && strings.HasPrefix(id, "msg_")) {
					delete(item, "id")
				}
			}
			kept = append(kept, x)
		}
		body["input"] = kept
	}
	normalizeCodexTools(body)
	body["stream"], body["store"] = true, false

	instructions, _ := body["instructions"].(string)
	blank := strings.TrimSpace(instructions) == ""
	if !req.lite && !convertedPrefix && blank {
		body["instructions"] = CodexDefaultInstructions
	}
	if isEmptyJS(body["prompt_cache_key"]) && req.sessionID != "" {
		body["prompt_cache_key"] = req.sessionID
	}

	if req.lite {
		// Codex 0.155 carries tools and instructions as input prefix items.
		in, ok := body["input"].([]any)
		if !ok {
			in = []any{body["input"]}
		}
		if !slices.ContainsFunc(in, func(x any) bool { return tsMap(x)["type"] == "additional_tools" }) {
			if blank {
				instructions = CodexDefaultInstructions
			}
			tools, ok := body["tools"].([]any)
			if !ok {
				tools = []any{}
			}
			in = append([]any{
				map[string]any{"type": "additional_tools", "role": "developer", "tools": tools},
				map[string]any{"type": "message", "role": "developer", "content": []any{map[string]any{"type": "input_text", "text": instructions}}},
			}, in...)
		}
		body["input"], body["instructions"], body["tools"], body["parallel_tool_calls"] = in, "", nil, false
		if isEmptyJS(body["tool_choice"]) {
			body["tool_choice"] = "auto"
		}
	} else {
		delete(body, "parallel_tool_calls")
	}

	suffix := ""
	for _, level := range codexSuffixLevels {
		if strings.HasSuffix(model, "-"+level) {
			suffix, model = level, strings.Replace(model, "-"+level, "", 1)
			break
		}
	}
	body["model"] = model

	// explicit reasoning.effort > reasoning_effort > model suffix > default
	reasoning := tsMap(body["reasoning"])
	effort := tsString(reasoning["effort"])
	if reasoning == nil {
		def := "low"
		if req.lite {
			def = "medium"
		}
		reasoning = map[string]any{}
		effort = firstNonEmptyStr(tsString(body["reasoning_effort"]), firstNonEmptyStr(suffix, def))
	}
	if effort = codexEffort(p, model, effort); effort != "" {
		reasoning["effort"] = effort
	} else {
		delete(reasoning, "effort")
	}
	if !req.lite && isEmptyJS(reasoning["summary"]) {
		reasoning["summary"] = "auto"
	}
	if req.lite {
		reasoning["context"] = "all_turns"
	}
	body["reasoning"] = reasoning
	if effort != "" && effort != "none" {
		include := slices.Clone(tsSlice(body["include"]))
		if !slices.Contains(include, any(encryptedReasoning)) {
			include = append(include, encryptedReasoning)
		}
		body["include"] = include
	}

	if body["service_tier"] == "fast" {
		body["service_tier"] = "priority"
	}
	if body["service_tier"] != "priority" {
		delete(body, "service_tier")
	}
	for k := range body {
		if !codexAllowlist[k] {
			delete(body, k)
		}
	}
	return req
}

// inlineCodexImages turns image_url parts into input_image data URIs: the
// Codex backend does not fetch remote images.
func inlineCodexImages(ctx context.Context, body map[string]any) {
	var wg sync.WaitGroup
	for _, x := range tsSlice(body["input"]) {
		parts, _ := tsMap(x)["content"].([]any)
		for i, c := range parts {
			part := tsMap(c)
			if part["type"] != "image_url" {
				continue
			}
			img := tsMap(part["image_url"])
			u, ok := part["image_url"].(string)
			if !ok {
				u, _ = img["url"].(string)
			}
			if u == "" {
				continue
			}
			detail := firstNonEmptyStr(tsString(img["detail"]), "auto")
			wg.Add(1)
			go func() {
				defer wg.Done()
				if !strings.HasPrefix(u, "data:") {
					u = firstNonEmptyStr(fetchImageDataURI(ctx, u, codexImageTimeout), u)
				}
				parts[i] = map[string]any{"type": "input_image", "image_url": u, "detail": detail}
			}()
		}
	}
	wg.Wait()
}

func codexScope(call port.UpstreamCall) *ThinkingScope {
	p := psd(call)
	return ReasoningScope(ThinkingScopeInput{
		Provider: call.Provider.ID, Model: call.Model, ConnectionID: call.ConnectionID, APIKey: call.ClientKey,
		Headers: call.ClientHeaders, Body: call.ClientBody, SourceFormat: call.SourceFormat, TargetFormat: shared.FormatOpenAIResponses,
		AccountChanged: call.AccountChanged, WorkspaceID: tsString(p["workspaceId"]),
		ChatGPTAccountID: tsString(p["chatgptAccountId"]), AccountID: tsString(p["accountId"]),
		ProjectID: tsString(p["projectId"]),
	})
}

// codexError mirrors codexSseErrorResponse.
func codexError(status int, message string) *port.UpstreamResponse {
	typ, code := "invalid_request_error", "upstream_error"
	if status >= 500 {
		typ = "server_error"
	}
	if message == invalidReasoning {
		code = invalidReasoning
	} else if status == http.StatusServiceUnavailable {
		code = "service_unavailable"
	}
	b, _ := json.Marshal(map[string]any{"error": map[string]any{"message": message, "type": typ, "code": code}})
	return &port.UpstreamResponse{Status: status, ContentType: "application/json", Body: io.NopCloser(bytes.NewReader(b))}
}

func (e *HTTPExecutor) executeCodex(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	if call.Action == port.ActionListModels {
		return e.listModels(ctx, call)
	}
	var base map[string]any
	if err := json.Unmarshal(call.Body, &base); err != nil {
		return errorResponse(http.StatusBadRequest, "invalid request body"), nil
	}
	inlineCodexImages(ctx, base)
	raw, err := json.Marshal(base)
	if err != nil {
		return nil, err
	}
	if call.ClientBody == nil {
		call.ClientBody = base
	}
	scope := codexScope(call)
	retry := defaultRetry[http.StatusServiceUnavailable]
	single := call.AvailableAccounts == 1
	recovered := false
	for attempt := 0; ; {
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			return nil, err
		}
		used := scope
		if recovered {
			c := *scope
			c.Replay, c.AllowHistory = false, false
			used = &c
		}
		req := transformCodexRequest(call, body, used)
		resp, err := e.sendCodex(ctx, call, req)
		if err != nil {
			return nil, err
		}
		peek := peekCodex(resp, e.now)
		if peek.stalled {
			return codexError(http.StatusGatewayTimeout, port.ErrUpstreamStalled.Error()), nil
		}
		if resp.Status >= 400 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			resp.Body = io.NopCloser(bytes.NewReader(b))
			var v map[string]any
			_ = json.Unmarshal(b, &v)
			switch resp.Status {
			case http.StatusTooManyRequests:
				resp.ResetsAt = codexResetsAt(tsMap(v["error"]), e.now())
			case http.StatusBadRequest:
				if rejectedReasoningError(firstAny(v["error"], v)) {
					peek.matched = invalidReasoning
				}
			}
		}
		if peek.matched == invalidReasoning {
			input := tsSlice(req.body["input"])
			encrypted := slices.ContainsFunc(input, func(x any) bool {
				it := tsMap(x)
				return it["type"] == "reasoning" && !isEmptyJS(it["encrypted_content"])
			})
			if !recovered && scope.Policy.Recovery == "retry" && !req.compact && ctx.Err() == nil && encrypted {
				RejectReasoningInput(input, scope)
				recovered = true
				continue
			}
			return codexError(http.StatusBadRequest, invalidReasoning), nil
		}
		if peek.matched == "" {
			if !req.compact {
				resp = CaptureReasoning(resp, scope)
				if resp.Status < 300 && resp.ContentType == "" {
					resp.ContentType = "text/event-stream"
				}
			}
			return resp, nil
		}
		// An overload fails over at once unless this is the last account left.
		if peek.startupOverload && !single || peek.accountFallback || attempt >= retry.attempts {
			return codexError(http.StatusServiceUnavailable, firstNonEmptyStr(peek.message, codexCapacityMessage)), nil
		}
		attempt++
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(retry.delay):
		}
	}
}

func (e *HTTPExecutor) sendCodex(ctx context.Context, call port.UpstreamCall, r codexRequest) (*port.UpstreamResponse, error) {
	raw, err := json.Marshal(r.body)
	if err != nil {
		return nil, err
	}
	u := call.Provider.BaseURL
	if r.compact {
		u += "/compact"
	}
	account := firstNonEmptyStr(psdString(call, "workspaceId"), firstNonEmptyStr(psdString(call, "chatgptAccountId"), psdString(call, "accountId")))
	resp, err := e.sendWithRetry(ctx, call, defaultRetry, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		h := req.Header
		h.Set("Content-Type", "application/json")
		for k, v := range call.Provider.Headers {
			h.Set(k, v)
		}
		if call.Secret != "" {
			h.Set("Authorization", "Bearer "+call.Secret)
		}
		h.Set("Accept", "text/event-stream")
		if r.lite {
			h.Set("x-openai-internal-codex-responses-lite", "true")
		}
		h.Set("session_id", firstNonEmptyStr(r.sessionID, firstNonEmptyStr(call.ConnectionID, "default")))
		if h.Get("originator") == "" {
			h.Set("originator", "codex_cli_rs")
		}
		// Binds the request to its ChatGPT account when several are configured.
		if account != "" && h.Get("ChatGPT-Account-ID") == "" {
			h.Set("ChatGPT-Account-ID", account)
		}
		return req, nil
	})
	if err != nil {
		return nil, err
	}
	out := upstreamResponse(resp)
	if !call.Stream && !strings.Contains(out.ContentType, "application/json") {
		out.Body = &idleReader{ReadCloser: out.Body, wait: responsesIdleTimeout()}
	}
	return out, nil
}

// codexResetsAt reads the exact reset of a usage_limit_reached error.
func codexResetsAt(e map[string]any, now time.Time) time.Time {
	if e["type"] != "usage_limit_reached" {
		return time.Time{}
	}
	if s, _ := e["resets_at"].(float64); s > 0 {
		if t := time.UnixMilli(int64(s * 1000)); t.After(now) {
			return t
		}
	}
	if s, _ := e["resets_in_seconds"].(float64); s > 0 {
		return now.Add(time.Duration(s * float64(time.Second)))
	}
	return time.Time{}
}
