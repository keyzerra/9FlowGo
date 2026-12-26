package upstream

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// Port of 9router open-sse/executors/grok-cli.js and config/grokCli.js —
// OpenAI Responses API on cli-chat-proxy.grok.com with the official CLI's
// x-grok-* session headers.

const (
	GrokCLIVersion          = "1.0.44"
	GrokCLIModel            = "grok-build"
	GrokCLIBaseURL          = "https://cli-chat-proxy.grok.com/v1"
	GrokCLIClientIdentifier = "grok-shell"
	GrokCLIUserAgent        = "grok-shell/" + GrokCLIVersion + " (linux; x86_64)"
	grokCLITurnStoreMax     = 5000
)

func init() { customExecutors[catalog.ExecutorGrokCLI] = (*HTTPExecutor).executeGrokCLI }

var (
	grokServerIDPattern = regexp.MustCompile(`^(rs|fc|resp|msg)_`)
	grokNativeItemID    = regexp.MustCompile(`(?i)^(?:rs|msg|fc)_[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	grokReasoningModel  = regexp.MustCompile(`^grok-4\.5(?:$|-)`)
	grokHostedTools     = map[string]bool{"web_search": true, "x_search": true, "web_search_preview": true, "file_search": true,
		"image_generation": true, "code_interpreter": true, "mcp": true, "local_shell": true}
	grokAllowlist = map[string]bool{"model": true, "input": true, "instructions": true, "tools": true, "tool_choice": true,
		"stream": true, "store": true, "reasoning": true, "include": true, "temperature": true, "top_p": true,
		"max_output_tokens": true, "parallel_tool_calls": true, "text": true, "metadata": true, "prompt_cache_key": true}
	grokEffortLevels = []string{"low", "medium", "high", "xhigh"}
	grokRetry        = mergeRetry(map[int]retryEntry{429: {2, 2000 * time.Millisecond}, 502: {2, 1500 * time.Millisecond}, 503: {2, 1500 * time.Millisecond}})
)

// SupportsGrokCLIReasoningEffort mirrors supportsGrokCliReasoningEffort.
func SupportsGrokCLIReasoningEffort(model string) bool { return grokReasoningModel.MatchString(model) }

// grokTurnStore keeps the per-session last turn index (monotonic headers).
var grokTurnStore = struct {
	sync.Mutex
	*lruStore
}{lruStore: newLRU(grokCLITurnStoreMax)}

// CountGrokCLIUserTurns mirrors countGrokCliUserTurns.
func CountGrokCLIUserTurns(input any) int {
	arr, ok := input.([]any)
	if !ok {
		return 1
	}
	n := 0
	for _, x := range arr {
		it, _ := x.(map[string]any)
		if it == nil {
			continue
		}
		t, _ := it["type"].(string)
		if it["role"] == "user" && (t == "" || t == "message") {
			n++
		}
	}
	if n < 1 {
		return 1
	}
	return n
}

// ResolveGrokCLITurnIdx mirrors resolveGrokCliTurnIdx: never decreases for a
// session; a new request advances past the previous turn.
func ResolveGrokCLITurnIdx(sessionID string, input any, newRequest bool) int {
	from := CountGrokCLIUserTurns(input)
	if sessionID == "" {
		return from
	}
	grokTurnStore.Lock()
	defer grokTurnStore.Unlock()
	prev := 0
	if v, ok := grokTurnStore.get(sessionID, false); ok {
		prev, _ = strconv.Atoi(v)
	}
	turn := from
	if prev > 0 {
		next := prev
		if newRequest {
			next++
		}
		if next > turn {
			turn = next
		}
	}
	grokTurnStore.set(sessionID, strconv.Itoa(turn))
	return turn
}

// NormalizeGrokCLIEffort mirrors normalizeGrokCliEffort.
func NormalizeGrokCLIEffort(v any) string {
	s, _ := v.(string)
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "max" {
		return "xhigh"
	}
	for _, l := range grokEffortLevels {
		if s == l {
			return s
		}
	}
	return "high"
}

func grokStringifyOutput(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func firstAny(vs ...any) any {
	for _, v := range vs {
		if !isEmptyJS(v) {
			return v
		}
	}
	return nil
}

func normalizeGrokCLIInputItem(x any) any {
	item, ok := x.(map[string]any)
	if !ok {
		return x
	}
	clean := shallowCopy(item)
	delete(clean, "internal_chat_message_metadata_passthrough")
	id, _ := item["id"].(string)
	switch item["type"] {
	case "reasoning":
		if _, ok := item["encrypted_content"].(string); !grokNativeItemID.MatchString(id) || !ok {
			return nil
		}
		return clean
	case "custom_tool_call":
		callID := firstAny(item["call_id"], item["id"])
		name, _ := item["name"].(string)
		name = strings.TrimSpace(name)
		if callID == nil || name == "" {
			return nil
		}
		in := item["input"]
		if in == nil {
			in = item["arguments"]
		}
		args, _ := json.Marshal(map[string]any{"input": grokStringifyOutput(in)})
		return map[string]any{"type": "function_call", "call_id": callID, "name": name, "arguments": string(args)}
	case "custom_tool_call_output", "function_call_output":
		callID := firstAny(item["call_id"], item["id"])
		if callID == nil {
			return nil
		}
		return map[string]any{"type": "function_call_output", "call_id": callID, "output": grokStringifyOutput(item["output"])}
	case "function_call":
		callID := firstAny(item["call_id"], item["id"])
		name, _ := item["name"].(string)
		name = strings.TrimSpace(name)
		if callID == nil || name == "" {
			return nil
		}
		out := map[string]any{"type": "function_call", "call_id": callID, "name": name}
		if grokNativeItemID.MatchString(id) {
			out["id"] = id
		}
		if s, ok := item["arguments"].(string); ok {
			out["arguments"] = s
		} else {
			a := item["arguments"]
			if a == nil {
				a = map[string]any{}
			}
			b, _ := json.Marshal(a)
			out["arguments"] = string(b)
		}
		if st, ok := item["status"].(string); ok {
			out["status"] = st
		}
		return out
	}
	return clean
}

// NormalizeGrokCLIInput mirrors normalizeGrokCliInput: drop orphan outputs.
func NormalizeGrokCLIInput(body map[string]any) {
	arr, ok := body["input"].([]any)
	if !ok {
		return
	}
	var norm []any
	callIDs := map[any]bool{}
	for _, x := range arr {
		n := normalizeGrokCLIInputItem(x)
		if n == nil {
			continue
		}
		norm = append(norm, n)
		if m, ok := n.(map[string]any); ok && m["type"] == "function_call" && !isEmptyJS(m["call_id"]) {
			callIDs[m["call_id"]] = true
		}
	}
	out := []any{}
	for _, n := range norm {
		if m, ok := n.(map[string]any); ok && m["type"] == "function_call_output" && !callIDs[m["call_id"]] {
			continue
		}
		out = append(out, n)
	}
	body["input"] = out
}

func grokStripStoredItemReferences(body map[string]any) {
	arr, ok := body["input"].([]any)
	if !ok {
		return
	}
	out := []any{}
	for _, x := range arr {
		if s, ok := x.(string); ok && grokServerIDPattern.MatchString(s) {
			continue
		}
		if m, ok := x.(map[string]any); ok {
			if m["type"] == "item_reference" {
				continue
			}
			if id, ok := m["id"].(string); ok && grokServerIDPattern.MatchString(id) && !grokNativeItemID.MatchString(id) {
				delete(m, "id")
			}
		}
		out = append(out, x)
	}
	body["input"] = out
}

func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// normalizeGrokCLITools mirrors normalizeGrokCliTools: flat Responses
// function tools; hosted tools pass through.
func normalizeGrokCLITools(body map[string]any) {
	tools, _ := body["tools"].([]any)
	if len(tools) == 0 {
		delete(body, "tools")
		delete(body, "tool_choice")
		return
	}
	valid := map[string]bool{}
	hosted := map[string]bool{}
	var kept []any
	for _, x := range tools {
		tool, ok := x.(map[string]any)
		if !ok {
			continue
		}
		typ, _ := tool["type"].(string)
		_, hasName := tool["name"].(string)
		if typ != "function" {
			if grokHostedTools[typ] {
				hosted[typ] = true
				kept = append(kept, tool)
				continue
			}
			if !(typ == "" && tool["function"] != nil) && !(typ == "" || hasName) {
				continue
			}
		}
		fn, _ := tool["function"].(map[string]any)
		name := ""
		if s, ok := tool["name"].(string); ok {
			name = s
		} else if s, ok := fn["name"].(string); ok {
			name = s
		}
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		desc := ""
		if s, ok := tool["description"].(string); ok {
			desc = s
		} else if s, ok := fn["description"].(string); ok {
			desc = s
		}
		var params any
		if typ == "custom" {
			params = map[string]any{"type": "object", "properties": map[string]any{"input": map[string]any{"type": "string"}}, "required": []any{"input"}}
		} else if p, ok := tool["parameters"].(map[string]any); ok {
			params = p
		} else if p, ok := fn["parameters"].(map[string]any); ok {
			params = p
		} else {
			params = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		nt := map[string]any{"type": "function", "name": truncRunes(name, 128), "parameters": params}
		if desc != "" {
			nt["description"] = desc
		}
		valid[nt["name"].(string)] = true
		kept = append(kept, nt)
	}
	if len(kept) == 0 {
		delete(body, "tools")
		delete(body, "tool_choice")
		return
	}
	body["tools"] = kept
	if tc, ok := body["tool_choice"].(map[string]any); ok {
		ct, _ := tc["type"].(string)
		if ct == "function" || ct == "custom" {
			raw := tc["name"]
			if raw == nil {
				raw = asMapAny(tc["function"])["name"]
			}
			name, _ := raw.(string)
			name = truncRunes(strings.TrimSpace(name), 128)
			if name == "" || !valid[name] {
				delete(body, "tool_choice")
			} else {
				body["tool_choice"] = map[string]any{"type": "function", "name": name}
			}
		} else if !hosted[ct] {
			delete(body, "tool_choice")
		}
	}
}

func asMapAny(v any) map[string]any { m, _ := v.(map[string]any); return m }

func grokEffortFromModel(model string) string {
	for _, l := range grokEffortLevels {
		if strings.HasSuffix(model, "-"+l) {
			return l
		}
	}
	return ""
}

// grokUpstreamModel resolves registry upstreamModelId (grok-4.5-high → grok-4.5).
func grokUpstreamModel(p catalog.Provider, id string) string {
	if m, ok := p.Model(id); ok && m.Upstream != "" {
		return m.Upstream
	}
	return id
}

// TransformGrokCLIRequest mirrors GrokCliExecutor.transformRequest. It
// returns the session id and turn index used for the x-grok-* headers.
func TransformGrokCLIRequest(p catalog.Provider, model string, body map[string]any, call port.UpstreamCall) (string, int) {
	sessionBody := map[string]any{"prompt_cache_key": body["prompt_cache_key"], "session_id": body["session_id"],
		"conversation_id": body["conversation_id"], "metadata": body["metadata"]}
	sessionID := ResolveSessionID(call.ClientHeaders, sessionBody, call.ConnectionID, psdString(call, "workspaceId"), "grok-cli")

	switch in := body["input"].(type) {
	case string:
		text := in
		if strings.TrimSpace(in) == "" {
			text = "..."
		}
		body["input"] = []any{map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": text}}}}
	case []any:
		if len(in) == 0 {
			body["input"] = []any{map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "..."}}}}
		}
	}
	if arr, ok := body["input"].([]any); !ok || len(arr) == 0 {
		if msgs, ok := body["messages"].([]any); ok && len(msgs) > 0 {
			var in []any
			for _, x := range msgs {
				m, _ := x.(map[string]any)
				role, _ := m["role"].(string)
				if role == "" {
					role = "user"
				}
				content, ok := m["content"].(string)
				if !ok {
					c := m["content"]
					if c == nil {
						c = ""
					}
					b, _ := json.Marshal(c)
					content = string(b)
				}
				in = append(in, map[string]any{"type": "message", "role": role, "content": content})
			}
			body["input"] = in
			delete(body, "messages")
		} else {
			body["input"] = []any{map[string]any{"type": "message", "role": "user", "content": "..."}}
		}
	}
	NormalizeGrokCLIInput(body)
	grokStripStoredItemReferences(body)
	normalizeGrokCLITools(body)
	turn := ResolveGrokCLITurnIdx(sessionID, body["input"], true)

	body["stream"] = true
	body["store"] = false

	orig, _ := body["model"].(string)
	if orig == "" {
		orig = model
	}
	effort := grokEffortFromModel(orig)
	resolved := orig
	if effort != "" {
		resolved = strings.TrimSuffix(resolved, "-"+effort)
	}
	if up := grokUpstreamModel(p, resolved); up != resolved {
		resolved = up
	} else if resolved == orig {
		resolved = grokUpstreamModel(p, resolved)
	}
	body["model"] = resolved

	supports := SupportsGrokCLIReasoningEffort(resolved)
	var effortIn any = effort
	if effort == "" {
		effortIn = nil
	}
	if r, ok := body["reasoning"].(map[string]any); !ok || r == nil {
		r = map[string]any{"summary": "concise"}
		if supports {
			r["effort"] = NormalizeGrokCLIEffort(firstAny(body["reasoning_effort"], effortIn))
		}
		body["reasoning"] = r
	} else {
		r = shallowCopy(r)
		if supports {
			r["effort"] = NormalizeGrokCLIEffort(firstAny(r["effort"], body["reasoning_effort"], effortIn))
		} else {
			delete(r, "effort")
		}
		if isEmptyJS(r["summary"]) {
			r["summary"] = "concise"
		}
		body["reasoning"] = r
	}
	delete(body, "reasoning_effort")
	if r, _ := body["reasoning"].(map[string]any); r != nil && r["effort"] != "none" {
		inc, _ := body["include"].([]any)
		has := false
		for _, x := range inc {
			if x == "reasoning.encrypted_content" {
				has = true
			}
		}
		if !has {
			inc = append(inc, "reasoning.encrypted_content")
		}
		body["include"] = inc
	}
	for k := range body {
		if !grokAllowlist[k] {
			delete(body, k)
		}
	}
	return sessionID, turn
}

var grokAgentID struct {
	once sync.Once
	id   string
}

// grokCLIAgentID mirrors the lazily derived per-process agent id.
func (e *HTTPExecutor) grokCLIAgentID() string {
	grokAgentID.once.Do(func() {
		if e.DataDir == "" {
			grokAgentID.id = copilotRequestID()
			return
		}
		mid := ConsistentMachineID(e.DataDir, "grok-cli-agent")
		sum := sha256.Sum256([]byte(mid)) // the machine id is too short for a UUID
		h := hex.EncodeToString(sum[:])
		grokAgentID.id = strings.Join([]string{h[0:8], h[8:12], "5" + h[13:16], "a" + h[17:20], h[20:32]}, "-")
	})
	return grokAgentID.id
}

func (e *HTTPExecutor) executeGrokCLI(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	var body map[string]any
	if err := json.Unmarshal(call.Body, &body); err != nil {
		return errorResponse(http.StatusBadRequest, "invalid request body"), nil
	}
	sessionID, turn := TransformGrokCLIRequest(call.Provider, call.Model, body, call)
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	agent := firstNonEmptyStr(psdString(call, "deviceId"), psdString(call, "agentId"))
	if agent == "" {
		agent = e.grokCLIAgentID()
	}
	if sessionID == "" {
		sessionID = firstNonEmptyStr(call.ConnectionID, copilotRequestID())
	}
	reqID := copilotRequestID()
	model, _ := body["model"].(string)
	email := psdString(call, "email")
	userID := firstNonEmptyStr(psdString(call, "userId"), psdString(call, "providerUserId"))
	resp, err := e.sendWithRetry(ctx, call, grokRetry, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, call.Provider.BaseURL, bytes.NewReader(raw))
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
		h.Set("x-grok-client-identifier", GrokCLIClientIdentifier)
		h.Set("x-grok-client-version", GrokCLIVersion)
		h.Set("x-grok-session-id", sessionID)
		h.Set("x-grok-conv-id", sessionID)
		h.Set("x-grok-req-id", reqID)
		h.Set("x-grok-turn-idx", strconv.Itoa(turn))
		h.Set("x-grok-agent-id", agent)
		if model != "" {
			h.Set("x-grok-model-override", model)
		}
		if email != "" {
			h.Set("x-email", email)
		}
		if userID != "" {
			h.Set("x-userid", userID)
		}
		return req, nil
	})
	if err != nil {
		return nil, err
	}
	out := upstreamResponse(resp)
	if out.Status == http.StatusPaymentRequired {
		// 402 personal-team-blocked:spending-limit → {status, message, code}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var v map[string]any
		if json.Unmarshal(b, &v) == nil {
			msg := firstAny(v["error"], v["message"])
			s, ok := msg.(string)
			if !ok {
				s = string(b)
			}
			e := map[string]any{"message": s}
			if c, ok := v["code"].(string); ok && c != "" {
				e["code"] = c
			}
			b, _ = json.Marshal(map[string]any{"error": e})
		}
		out.Body = io.NopCloser(bytes.NewReader(b))
		return out, nil
	}
	if out.Status < 300 && out.ContentType == "" {
		out.ContentType = "text/event-stream"
	}
	return out, nil
}
