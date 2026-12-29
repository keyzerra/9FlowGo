package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/useragent"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// Port of 9router open-sse/executors/opencode.js — the OpenCode Free lane.
// Requests go to /inference/v1/{chat/completions|responses|messages} with the
// official client identity, a stable per-identity session id and the tool
// fingerprint gate. Overload 429s are retried with backoff.

func init() { customExecutors[catalog.ExecutorOpenCode] = (*HTTPExecutor).executeOpenCode }

const (
	openCodeUA          = "opencode/latest/2.0.26/cli"
	openCodeClient      = "cli"
	openCodeMaxAttempts = 8
	openCodeBaseMS      = 800
	openCodeMaxMS       = 4000
)

var (
	openCodeOverloadRE = regexp.MustCompile(`(?i)overloaded`)
	openCodeSuffixRE   = regexp.MustCompile(`\([^()]+\)\s*$`)
	openCodeSessMu     sync.Mutex
	openCodeStable     = map[string]string{}
)

func openCodeBaseModel(model string) string {
	return strings.TrimSpace(openCodeSuffixRE.ReplaceAllString(model, ""))
}

func openCodeIsResponses(model string) bool {
	base := openCodeBaseModel(model)
	return strings.HasPrefix(base, "muse-") || base == "muse-spark-1.2-contributor-free" || base == "muse-spark-1.3-contributor-free" ||
		strings.HasPrefix(base, "muse-")
}

func openCodeIsMessages(model string) bool {
	return openCodeBaseModel(model) == "union-alpha"
}

func openCodeResolveSession(call port.UpstreamCall, body map[string]any) string {
	hdr := strings.ToLower(headerValue(call.ClientHeaders, "x-opencode-session"))
	if hdr != "" && len(hdr) <= 256 && OpenCodeSessionRE.MatchString(hdr) {
		return hdr
	}
	key := "opencode:default"
	if call.ConnectionID != "" {
		key = "opencode:conn:" + call.ConnectionID
	} else if call.ClientKey != "" {
		key = "opencode:auth:" + digest([]any{call.ClientKey})
	}
	openCodeSessMu.Lock()
	defer openCodeSessMu.Unlock()
	if s, ok := openCodeStable[key]; ok {
		return s
	}
	s := GenerateOpenCodeSessionID(time.Now())
	openCodeStable[key] = s
	return s
}

func (e *HTTPExecutor) executeOpenCode(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	var body map[string]any
	if json.Unmarshal(call.Body, &body) != nil || body == nil {
		return errorResponse(http.StatusBadRequest, "invalid request body"), nil
	}
	model := call.Model
	if model == "" {
		model = jsString(body["model"])
	}
	if jsString(body["model"]) == "" && model != "" {
		body["model"] = model
	}
	body["stream"] = true
	if openCodeIsResponses(model) {
		body["store"] = false
		normalizeOpenCodeResponsesTools(body)
		sanitizeOpenCodeResponsesItems(body)
		ApplyFingerprintTools(body, true, false)
	} else {
		if jsString(body["reasoning_effort"]) == "auto" {
			delete(body, "reasoning_effort")
		}
		ApplyFingerprintTools(body, false, openCodeIsMessages(model))
	}
	session := openCodeResolveSession(call, body)
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	base := strings.TrimRight(call.Provider.BaseURL, "/")
	var url string
	switch {
	case openCodeIsResponses(model):
		url = base + "/inference/v1/responses"
	case openCodeIsMessages(model):
		url = base + "/inference/v1/messages"
	default:
		url = base + "/inference/v1/chat/completions"
	}

	var resp *http.Response
	for attempt := 1; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer public")
		ua := headerValue(call.ClientHeaders, "user-agent")
		if openCodeValidUA(ua) {
			req.Header.Set("User-Agent", ua)
		} else {
			req.Header.Set("User-Agent", openCodeUA)
		}
		client := headerValue(call.ClientHeaders, "x-opencode-client")
		if client == "" {
			client = openCodeClient
		}
		req.Header.Set("x-opencode-client", client)
		req.Header.Set("x-opencode-session", session)
		req.Header.Set("x-opencode-session-id", session)
		req.Header.Set("x-session-affinity", session)
		req.Header.Set("x-session-id", session)
		project := headerValue(call.ClientHeaders, "x-opencode-project")
		if project == "" {
			project = "global"
		}
		req.Header.Set("x-opencode-project", project)
		if call.Stream {
			req.Header.Set("Accept", "text/event-stream")
		} else {
			req.Header.Set("Accept", "*/*")
		}
		if strings.HasSuffix(url, "/messages") {
			req.Header.Set("anthropic-version", AnthropicVersion)
		}
		resp, err = e.sendOpenCodeTLS(ctx, call, req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != 429 && resp.StatusCode != 403 {
			break
		}
		peerText := ""
		if resp.StatusCode == 429 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			resp.Body = io.NopCloser(bytes.NewReader(b))
			peerText = string(b)
		}
		if resp.StatusCode == 403 || !openCodeOverloadRE.MatchString(peerText) || attempt >= openCodeMaxAttempts {
			if resp.StatusCode == 403 || !openCodeOverloadRE.MatchString(peerText) {
				openCodeForgetSession(session)
			}
			break
		}
		resp.Body.Close()
		wait := openCodeBaseMS * attempt
		if wait > openCodeMaxMS {
			wait = openCodeMaxMS
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(wait) * time.Millisecond):
		}
	}
	if resp.StatusCode >= 400 && !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		// fall through: upstream error body is returned as-is
	}
	return upstreamResponse(resp), nil
}

// sendOpenCodeTLS sends the free-lane request through the impersonating TLS
// client (opencodeTlsClient.js: the free gate keys on the ClientHello, so a
// native Go handshake is refused). Falls back to the normal route on a proxy
// error, and honours the call's proxy route.
func (e *HTTPExecutor) sendOpenCodeTLS(ctx context.Context, call port.UpstreamCall, req *http.Request) (*http.Response, error) {
	client, proxied, err := e.tlsOrRouteClient(call, req)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil && proxied && call.Proxy.MayGoDirect() && isProxyError(err) && req.GetBody != nil {
		if body, berr := req.GetBody(); berr == nil {
			retry := req.Clone(ctx)
			retry.Body = body
			resp, err = e.Client.Do(retry)
		}
	}
	if err != nil && proxied {
		return nil, proxyFailure(err, call.Proxy)
	}
	return resp, err
}

func openCodeForgetSession(session string) {
	if session == "" {
		return
	}
	openCodeSessMu.Lock()
	defer openCodeSessMu.Unlock()
	for k, v := range openCodeStable {
		if v == session {
			delete(openCodeStable, k)
		}
	}
}

var openCodeUARe = regexp.MustCompile(`(?i)^opencode/[a-z0-9-]+/(\d+)\.\d+\.\d+/[a-z0-9-]+$`)

func openCodeValidUA(ua string) bool {
	m := openCodeUARe.FindStringSubmatch(ua)
	if len(m) != 2 {
		return false
	}
	var major int
	_, err := fmt.Sscanf(m[1], "%d", &major)
	return err == nil && major >= 2
}

func normalizeOpenCodeResponsesTools(body map[string]any) {
	tools, ok := body["tools"].([]any)
	if !ok {
		return
	}
	valid := map[string]bool{}
	out := make([]any, 0, len(tools))
	for _, item := range tools {
		tool, ok := item.(map[string]any)
		if !ok {
			continue
		}
		fn, _ := tool["function"].(map[string]any)
		name := strings.TrimSpace(jsString(tool["name"]))
		if name == "" && fn != nil {
			name = strings.TrimSpace(jsString(fn["name"]))
		}
		if name == "" {
			continue
		}
		desc := jsString(tool["description"])
		if desc == "" && fn != nil {
			desc = jsString(fn["description"])
		}
		params, _ := tool["parameters"].(map[string]any)
		if params == nil && fn != nil {
			params, _ = fn["parameters"].(map[string]any)
		}
		if params == nil {
			params = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		if params["type"] == "object" && params["properties"] == nil {
			params["properties"] = map[string]any{}
		}
		nt := map[string]any{"type": "function", "name": name, "parameters": params}
		if len(name) > 128 {
			nt["name"] = name[:128]
		}
		if desc != "" {
			nt["description"] = desc
		}
		valid[jsString(nt["name"])] = true
		out = append(out, nt)
	}
	body["tools"] = out
	if tc, ok := body["tool_choice"].(map[string]any); ok && tc["type"] == "function" {
		name := strings.TrimSpace(jsString(tc["name"]))
		if name == "" || !valid[name] {
			delete(body, "tool_choice")
		}
	}
}

func sanitizeOpenCodeResponsesItems(body map[string]any) {
	input, ok := body["input"].([]any)
	if !ok {
		return
	}
	out := make([]any, 0, len(input))
	for _, raw := range input {
		item, ok := raw.(map[string]any)
		if !ok {
			out = append(out, raw)
			continue
		}
		typ := jsString(item["type"])
		if typ == "reasoning" {
			continue
		}
		delete(item, "encrypted_content")
		delete(item, "reasoning_encrypted_content")
		if typ == "function_call" {
			name := strings.TrimSpace(jsString(item["name"]))
			if name == "" {
				continue
			}
			if len(name) > 128 {
				name = name[:128]
			}
			item["name"] = name
		}
		out = append(out, item)
	}
	body["input"] = out
}

// OpenCodeFreeModels lists what OpenCode gives away now. The names change every
// few weeks, and a request for one that is gone fails.
func OpenCodeFreeModels(ctx context.Context) ([]map[string]any, error) {
	return openCodeFreeModels(ctx, "https://opencode.ai/zen/v1/models")
}

func openCodeFreeModels(ctx context.Context, url string) ([]map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-opencode-client", "desktop")
	resp, err := (&http.Client{Transport: useragent.Wrap(nil)}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var v struct{ Data []map[string]any }
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("OpenCode answered HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&v); err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, m := range v.Data {
		id := jsString(m["id"])
		if id != "deepseek-v4-flash-free" && (strings.HasSuffix(id, "-free") || id == "big-pickle") {
			out = append(out, map[string]any{"id": id, "name": m["name"]})
		}
	}
	return out, nil
}
