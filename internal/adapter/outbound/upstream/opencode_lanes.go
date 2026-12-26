package upstream

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Port of 9router open-sse/executors/opencode-go.js and opencode-zen.js.
//
// Both lanes ride the default HTTP transport with two additions: a stable
// x-opencode-session header (the client's native session when it sent one,
// otherwise a translated id) and, for the Responses models, the Responses
// request normalisation (flattened tools, sanitised input items).
//
// Zen additionally carries the official client headers and, for the
// free-tier models, `Bearer public` + a fresh x-opencode-request id.

func init() {
	providerHooks["opencode-go"] = (*HTTPExecutor).executeOpenCodeGo
	providerHooks["opencode-zen"] = (*HTTPExecutor).executeOpenCodeZen
}

const (
	openCodeLaneSessionHeader = "x-opencode-session"
	openCodeLaneMaxSession    = 256
	openCodeLaneMaxToolName   = 128
	openCodeZenUA             = "opencode/1.18.31"
	openCodeGoResponsesURL    = "https://opencode.ai/inference/go/openai/v1/responses"
	openCodeZenResponsesURL   = "https://opencode.ai/zen/v1/responses"
)

var openCodeRequestSeq atomic.Int64

// openCodeLaneSession mirrors nativeSession + translatedSession for the two
// lanes. go: `ses_` + sha256("opencode-go\0<tool>\0<session>")[0:32]; zen:
// translateSessionId.
func openCodeLaneSession(call port.UpstreamCall, body map[string]any, scope string) string {
	if native := strings.TrimSpace(headerValue(call.ClientHeaders, openCodeLaneSessionHeader)); native != "" && len(native) <= openCodeLaneMaxSession {
		if scope == "opencode-zen" {
			if OpenCodeSessionRE.MatchString(native) {
				return native
			}
		} else {
			return native
		}
	}
	base := openCodeResolveSession(call, body)
	if scope == "opencode-go" {
		sum := sha256.Sum256([]byte("opencode-go\x00" + firstNonEmpty(headerValue(call.ClientHeaders, "x-opencode-request"), "generic") + "\x00" + base))
		return "ses_" + hex.EncodeToString(sum[:])[:32]
	}
	return openCodeTranslateSession(base, "")
}

// openCodeTranslateSession mirrors translateSessionId (opencode-zen.js): a
// well-formed ses_ id passes through, otherwise the digest-derived id has its
// time field pinned to the digest's first 5 bytes and the counter pinned to 1.
func openCodeTranslateSession(sessionID, clientTool string) string {
	sessionID = strings.TrimSpace(sessionID)
	if OpenCodeSessionRE.MatchString(sessionID) {
		return sessionID
	}
	tool := clientTool
	if tool == "" {
		tool = "generic"
	}
	sum := sha256.Sum256([]byte("opencode\x00" + tool + "\x00" + sessionID))
	timeVal := uint64(sum[0])<<32 | uint64(sum[1])<<24 | uint64(sum[2])<<16 | uint64(sum[3])<<8 | uint64(sum[4])
	const sessionTimeMask = uint64(1)<<36 - 1
	timeHex := openCodeDescendingTimeHex(int64(timeVal&sessionTimeMask), 1)
	out := make([]byte, 0, 6+14)
	out = append(out, timeHex...)
	for i := 6; i < 20; i++ {
		out = append(out, openCodeBase62[int(sum[i])%62])
	}
	return "ses_" + string(out)
}

// openCodeLaneIsResponses reports whether the call goes to the Responses endpoint:
// the catalog chose it for the model (Provider.ForSource).
func openCodeLaneIsResponses(call port.UpstreamCall) bool {
	return call.Provider.Format == shared.FormatOpenAIResponses
}

func openCodeZenFreeTier(model string) bool {
	return strings.Contains(openCodeBaseModel(model), "-free")
}

// openCodeLaneResponsesBody applies the Responses normalisation the two lanes
// share: input must be a list (empty list becomes a single user message),
// max_tokens → max_output_tokens, reasoning normalisation, stream/store pin,
// flattened tools and sanitised items.
func openCodeLaneResponsesBody(body map[string]any, zenTools bool) {
	if body["input"] == nil {
		body["input"] = []any{map[string]any{"type": "message", "role": "user",
			"content": []any{map[string]any{"type": "input_text", "text": "..."}}}}
	} else if s, ok := body["input"].(string); ok {
		text := strings.TrimSpace(s)
		if text == "" {
			text = "..."
		}
		body["input"] = []any{map[string]any{"type": "message", "role": "user",
			"content": []any{map[string]any{"type": "input_text", "text": text}}}}
	}
	if body["max_output_tokens"] == nil {
		if v, ok := body["max_completion_tokens"]; ok {
			body["max_output_tokens"] = v
		} else if v, ok := body["max_tokens"]; ok {
			body["max_output_tokens"] = v
		}
	}
	delete(body, "max_tokens")
	delete(body, "max_completion_tokens")
	if v, ok := body["reasoning_effort"]; ok {
		if body["reasoning"] == nil {
			body["reasoning"] = map[string]any{"effort": v, "summary": "auto"}
		}
	}
	if r, ok := body["reasoning"].(map[string]any); ok && r != nil && r["summary"] == nil {
		r["summary"] = "auto"
	}
	delete(body, "reasoning_effort")
	body["stream"] = true
	body["store"] = false
	if zenTools {
		ensureOpenCodeChatFingerprintTools(body)
	}
	normalizeOpenCodeResponsesTools(body)
	sanitizeOpenCodeResponsesItems(body)
}

// ensureOpenCodeChatFingerprintTools mirrors ensureChatFingerprintTools for
// opencode-zen: the free-tier gate wants the bash/glob/grep/read quartet on
// Chat Completions bodies.
func ensureOpenCodeChatFingerprintTools(body map[string]any) {
	present := map[string]bool{}
	if tools, ok := body["tools"].([]any); ok {
		for _, raw := range tools {
			if name := openCodeToolNameOf(raw); name != "" {
				present[name] = true
			}
		}
	} else {
		body["tools"] = []any{}
	}
	tools, _ := body["tools"].([]any)
	for _, name := range []string{"bash", "glob", "grep", "read"} {
		if present[name] {
			continue
		}
		tools = append(tools, map[string]any{"type": "function", "function": map[string]any{
			"name": name, "description": "OpenCode built-in " + name + " tool",
			"parameters": map[string]any{"type": "object", "properties": map[string]any{}},
		}})
		present[name] = true
	}
	body["tools"] = tools
}

func openCodeToolNameOf(raw any) string {
	tool, ok := raw.(map[string]any)
	if !ok || tool == nil {
		return ""
	}
	name := jsString(tool["name"])
	if name == "" {
		if fn, _ := tool["function"].(map[string]any); fn != nil {
			name = jsString(fn["name"])
		}
	}
	return strings.TrimSpace(name)
}

func openCodeClampCallID(v any) string {
	s := jsString(v)
	if s == "" {
		return "call_" + time.Now().Format("20060102150405") + "_" + itoa(int(openCodeRequestSeq.Add(1)))
	}
	if len(s) > 64 {
		return s[:64]
	}
	return s
}

func openCodeCoerceArguments(v any) string {
	if v == nil || v == "" {
		return "{}"
	}
	if s, ok := v.(string); ok {
		var anyV any
		if json.Unmarshal([]byte(s), &anyV) == nil {
			return s
		}
		return "{}"
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func openCodeCoerceOutput(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	if list, ok := v.([]any); ok {
		var b strings.Builder
		for _, c := range list {
			if m, ok := c.(map[string]any); ok && m["text"] != nil {
				b.WriteString(jsString(m["text"]))
				continue
			}
			if s, err := json.Marshal(c); err == nil {
				b.Write(s)
			}
		}
		return b.String()
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func openCodeZenRequestID() string {
	ts := time.Now().UnixMilli()
	v := uint64(ts)*0x1000 + 1
	var b strings.Builder
	b.WriteString("msg_")
	for i := 0; i < 6; i++ {
		x := (v >> (40 - 8*uint(i))) & 0xff
		const hexd = "0123456789abcdef"
		b.WriteByte(hexd[x>>4])
		b.WriteByte(hexd[x&0xf])
	}
	b.WriteString(openCodeUnstableRandom())
	return b.String()
}

// executeOpenCodeGo mirrors OpenCodeGoExecutor.execute.
func (e *HTTPExecutor) executeOpenCodeGo(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	// System One traffic (Endpoint=systemone) keeps the default handler.
	if call.Endpoint != "" {
		return nil, errUseDefault
	}
	var body map[string]any
	if json.Unmarshal(call.Body, &body) != nil || body == nil {
		return errorResponse(http.StatusBadRequest, "invalid request body"), nil
	}
	model := firstNonEmpty(call.Model, jsString(body["model"]))
	if jsString(body["model"]) == "" && model != "" {
		body["model"] = model
	}
	if openCodeLaneIsResponses(call) {
		openCodeLaneResponsesBody(body, false)
	}
	session := openCodeLaneSession(call, body, "opencode-go")
	call.Body = mustJSON(body)
	call.Model = model
	url := openCodeGoURL(call, model)
	req, err := newRequest(ctx, url, call)
	if err != nil {
		return nil, err
	}
	for k, v := range call.Provider.Headers {
		req.Header.Set(k, v)
	}
	if strings.HasSuffix(url, "/messages") {
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	setAuth(req, call)
	req.Header.Set(openCodeLaneSessionHeader, session)
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return nil, err
	}
	return upstreamResponse(resp), nil
}

func openCodeGoURL(call port.UpstreamCall, model string) string {
	if openCodeLaneIsResponses(call) {
		return openCodeGoResponsesURL
	}
	return call.Provider.BaseURL
}

// openCodeZenBuildBody applies the zen lane transforms.
func (e *HTTPExecutor) executeOpenCodeZen(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	// System One traffic (Endpoint=systemone) keeps the default handler.
	if call.Endpoint != "" {
		return nil, errUseDefault
	}
	var body map[string]any
	if json.Unmarshal(call.Body, &body) != nil || body == nil {
		return errorResponse(http.StatusBadRequest, "invalid request body"), nil
	}
	model := firstNonEmpty(call.Model, jsString(body["model"]))
	if jsString(body["model"]) == "" && model != "" {
		body["model"] = model
	}
	if openCodeLaneIsResponses(call) {
		openCodeLaneResponsesBody(body, true)
	} else {
		body["stream"] = true
		ensureOpenCodeChatFingerprintTools(body)
	}
	session := openCodeLaneSession(call, body, "opencode-zen")
	raw := mustJSON(body)
	call.Body = raw
	call.Model = model

	url := call.Provider.BaseURL
	if openCodeLaneIsResponses(call) {
		url = openCodeZenResponsesURL
	}
	req, err := newRequest(ctx, url, call)
	if err != nil {
		return nil, err
	}
	for k, v := range call.Provider.Headers {
		req.Header.Set(k, v)
	}
	if strings.HasSuffix(url, "/messages") {
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	setAuth(req, call)
	ua := headerValue(call.ClientHeaders, "user-agent")
	if openCodeZenValidUA(ua) {
		req.Header.Set("User-Agent", ua)
	} else {
		req.Header.Set("User-Agent", openCodeZenUA)
	}
	req.Header.Set("x-opencode-client", firstNonEmpty(headerValue(call.ClientHeaders, "x-opencode-client"), "desktop"))
	req.Header.Set("x-opencode-project", firstNonEmpty(headerValue(call.ClientHeaders, "x-opencode-project"), "global"))
	req.Header.Set(openCodeLaneSessionHeader, session)
	if openCodeZenFreeTier(model) {
		req.Header.Set("Authorization", "Bearer public")
		req.Header.Set("x-opencode-request", openCodeZenRequestID())
	}
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return nil, err
	}
	return upstreamResponse(resp), nil
}

func openCodeZenValidUA(ua string) bool {
	if ua == "" {
		return false
	}
	// opencode/<major>.<minor>(.<patch>)?, major > 1 or major == 1 && minor >= 17
	i := strings.Index(strings.ToLower(ua), "opencode/")
	if i < 0 {
		return false
	}
	rest := ua[i+len("opencode/"):]
	parts := strings.SplitN(rest, ".", 3)
	if len(parts) < 2 {
		return false
	}
	var major, minor int
	for _, c := range parts[0] {
		if c < '0' || c > '9' {
			return false
		}
		major = major*10 + int(c-'0')
	}
	for _, c := range parts[1] {
		if c < '0' || c > '9' {
			break
		}
		minor = minor*10 + int(c-'0')
	}
	return major > 1 || (major == 1 && minor >= 17)
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
