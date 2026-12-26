// Port of 9router open-sse/executors/chatgpt-web.js — ChatGPT Web (chatgpt.com
// session). Plain-HTTP chat over the first-party transport: /api/auth/session →
// Sentinel (chat-requirements/prepare + chat-requirements) → /backend-api/f/conversation
// SSE → poll /backend-api/conversation/{id} until is_complete. Tools ride the
// shared <tool> prompt contract (translator/webTools.js). Image generation uses
// the picture_v2 pipeline (chatgpt_web_image.go). Turnstile or any missing
// browser falls back to a 503 identical to the source.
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
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

const (
	cgptWebURL           = "https://chatgpt.com"
	cgptSessionURL       = cgptWebURL + "/api/auth/session"
	cgptPrepareURL       = cgptWebURL + "/backend-api/f/conversation/prepare"
	cgptConversationURL  = cgptWebURL + "/backend-api/f/conversation"
	cgptConvDocURL       = cgptWebURL + "/backend-api/conversation/"
	cgptSSEDeadlineMS    = 120000
	cgptSSERequestMS     = 135000
	cgptPollIntervalMS   = 1500
	cgptPollTimeoutMS    = 180000
	cgptMaxSSEBytes      = 16 << 20
	cgptPrepareTimeoutMS = 60000
	cgptPollFetchMS      = 30000
)

// cgptDefaultUserAgent mirrors DEFAULT_USER_AGENT.
const cgptDefaultUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/149.0.0.0 Safari/537.36"

var cgptSessionTokenRe = regexp.MustCompile(`^__Secure-next-auth\.session-token(?:\.\d+)?$`)
var cgptConversationIDRe = regexp.MustCompile(`"conversation_id"\s*:\s*"([0-9a-f-]{36})"`)

var cgptBrowserRequiredMsg = "ChatGPT Web requires a Chrome/Chromium browser (headed). Install Google Chrome " +
	"on the host (or set CHATGPT_WEB_CHROME_PATH), and run `npx playwright-core install chromium`."

func init() { customExecutors[catalog.ExecutorChatGptWeb] = (*HTTPExecutor).executeChatGptWeb }

// cgptBrowserRequired is the response returned whenever the source would jump
// to the browser path (Turnstile enforcement, malformed storage state, …).
func cgptBrowserRequired() *port.UpstreamResponse {
	return cgptErrorResponse(http.StatusServiceUnavailable, cgptBrowserRequiredMsg)
}

func cgptErrorResponse(status int, message string) *port.UpstreamResponse {
	b, _ := json.Marshal(map[string]any{"error": map[string]any{"message": message}})
	return &port.UpstreamResponse{Status: status, ContentType: "application/json", Body: io.NopCloser(bytes.NewReader(b))}
}

// cgptErr carries an HTTP status for a ChatGPT error.
func cgptErr(status int, msg string) error { return &upstreamErr{status: status, msg: msg} }

func cgptStatusOf(err error) int {
	if ue, ok := err.(*upstreamErr); ok && ue.status > 0 {
		return ue.status
	}
	msg := err.Error()
	switch {
	case regexp.MustCompile(`(?i)storage state|credentials|connection ID`).MatchString(msg):
		return http.StatusUnauthorized
	case regexp.MustCompile(`(?i)\b429\b|\brate[-_ ]?limit(?:ed)?\b|\bquota\s+(?:exhausted|reached|exceeded)\b`).MatchString(msg):
		return http.StatusTooManyRequests
	case regexp.MustCompile(`(?i)request|messages|prompt|model|tools|text content|reasoning effort`).MatchString(msg):
		return http.StatusBadRequest
	default:
		return http.StatusBadGateway
	}
}

// cgptReadCookieHeader mirrors readStorageState + cookieHeader: returns the
// Cookie header value for the pasted credential.
func cgptReadCookieHeader(secret string) (string, error) {
	raw := cookieStripInputPrefix(secret)
	if raw == "" {
		return "", fmt.Errorf("ChatGPT Web Cookie header is empty")
	}
	if strings.HasPrefix(raw, "[") || strings.HasPrefix(raw, "{") {
		header, _, err := cookieParseJSONToHeader(raw)
		if err != nil || header == "" {
			return "", fmt.Errorf("ChatGPT Web browser storage state JSON is invalid")
		}
		return header, nil
	}
	if !strings.Contains(raw, "=") {
		return "__Secure-next-auth.session-token=" + raw, nil
	}
	parts := strings.Split(raw, ";")
	var pairs []string
	found := false
	for _, p := range parts {
		p = strings.TrimSpace(p)
		idx := strings.Index(p, "=")
		if idx <= 0 {
			return "", fmt.Errorf("ChatGPT Web Cookie header contains an invalid cookie")
		}
		name := strings.TrimSpace(p[:idx])
		value := p[idx+1:]
		if cgptSessionTokenRe.MatchString(name) {
			found = true
		}
		if cookieAttributeNames[strings.ToLower(name)] {
			continue
		}
		pairs = append(pairs, name+"="+value)
	}
	if !found {
		return "", fmt.Errorf("ChatGPT Web Cookie header is missing __Secure-next-auth.session-token")
	}
	return strings.Join(pairs, "; "), nil
}

func cgptUserAgent(call port.UpstreamCall) string {
	if ua := strings.TrimSpace(psdString(call, "customUserAgent")); ua != "" {
		return ua
	}
	return cgptDefaultUserAgent
}

// cgptFetchAccessToken mirrors fetchAccessToken: /api/auth/session → accessToken.
func (e *HTTPExecutor) cgptFetchAccessToken(ctx context.Context, call port.UpstreamCall, cookie, userAgent string) (string, error) {
	if cookie == "" {
		return "", cgptErr(http.StatusUnauthorized, "ChatGPT session is not signed in")
	}
	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(cgptPrepareTimeoutMS)*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, cgptSessionURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cookie", cookie)
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		status := resp.StatusCode
		if status == http.StatusForbidden {
			status = http.StatusUnauthorized
		}
		return "", cgptErr(status, fmt.Sprintf("ChatGPT session unavailable (HTTP %d)", resp.StatusCode))
	}
	var body map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 3<<20)).Decode(&body); err != nil {
		return "", cgptErr(http.StatusBadGateway, "ChatGPT session returned invalid JSON")
	}
	tok, _ := body["accessToken"].(string)
	if tok == "" {
		return "", cgptErr(http.StatusUnauthorized, "ChatGPT session is not signed in")
	}
	return tok, nil
}

// cgptSentinelPost does one sentinel POST returning the decoded JSON.
func (e *HTTPExecutor) cgptSentinelPost(ctx context.Context, call port.UpstreamCall, url, accessToken, userAgent string, hdr map[string]string) (map[string]any, error) {
	body := []byte("{}")
	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(cgptPrepareTimeoutMS)*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("User-Agent", userAgent)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 3<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, cgptErr(resp.StatusCode, fmt.Sprintf("ChatGPT %s failed (HTTP %d) %s", resp.Request.URL.Path, resp.StatusCode, truncateStr200(string(respBody))))
	}
	var out map[string]any
	if err := json.Unmarshal(respBody, &out); err != nil {
		return nil, cgptErr(http.StatusBadGateway, fmt.Sprintf("ChatGPT %s returned invalid JSON", resp.Request.URL.Path))
	}
	return out, nil
}

// cgptFetchSentinelHeaders mirrors fetchSentinelHeaders.
func (e *HTTPExecutor) cgptFetchSentinelHeaders(ctx context.Context, call port.UpstreamCall, accessToken, userAgent string) (map[string]string, error) {
	prepared, err := e.cgptSentinelPost(ctx, call, cgptWebURL+"/backend-api/sentinel/chat-requirements/prepare", accessToken, userAgent, map[string]string{
		sentinelHeaders["prepare"]: buildSentinelPrepareToken(userAgent),
	})
	if err != nil {
		return nil, err
	}
	prepareToken, _ := prepared["prepare_token"].(string)
	if prepareToken == "" {
		return nil, cgptErr(http.StatusBadGateway, "ChatGPT sentinel prepare returned no prepare_token")
	}
	requirements, err := e.cgptSentinelPost(ctx, call, cgptWebURL+"/backend-api/sentinel/chat-requirements", accessToken, userAgent, map[string]string{
		sentinelHeaders["prepare"]: prepareToken,
	})
	if err != nil {
		return nil, err
	}
	tokens := map[string]string{}
	if tok, _ := requirements["token"].(string); tok != "" {
		tokens[sentinelHeaders["requirements"]] = tok
	}
	pow := obj(requirements["proofofwork"])
	if pow != nil && jsTruthyVal(pow["required"]) {
		seed, _ := pow["seed"].(string)
		difficulty := jsString(pow["difficulty"])
		proof, err := solveSentinelProofOfWork(seed, difficulty, userAgent)
		if err != nil {
			return nil, cgptErr(http.StatusBadGateway, err.Error())
		}
		tokens[sentinelHeaders["proof"]] = proof
	}
	return tokens, nil
}

// cgptSendConversationJSON mirrors fetchWithTimeout for prepare/conversation.
func (e *HTTPExecutor) cgptPostJSON(ctx context.Context, call port.UpstreamCall, url, accessToken, userAgent, cookie string, sentinel, extra map[string]string, body []byte, accept string, timeoutMS int) (*http.Response, error) {
	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMS)*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", accept)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("User-Agent", userAgent)
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	for k, v := range sentinel {
		req.Header.Set(k, v)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// cgptBuildPrompt mirrors flattenMessages + withToolOrder.
func cgptBuildPrompt(hasTools bool, messages []any) string {
	var systemLines, lines []string
	for _, x := range messages {
		msg := obj(x)
		if msg == nil {
			continue
		}
		role, _ := msg["role"].(string)
		if role == "" {
			role = "user"
		}
		var parts []string
		switch c := msg["content"].(type) {
		case string:
			if strings.TrimSpace(c) != "" {
				parts = append(parts, c)
			}
		case []any:
			for _, p := range c {
				switch pt := p.(type) {
				case string:
					parts = append(parts, pt)
				case map[string]any:
					if t, ok := pt["text"].(string); ok {
						parts = append(parts, t)
					}
				}
			}
		}
		if calls, ok := msg["tool_calls"].([]any); ok {
			for _, c := range calls {
				cm := obj(c)
				if cm == nil {
					continue
				}
				fn := obj(cm["function"])
				if fn == nil {
					continue
				}
				name, _ := fn["name"].(string)
				if name == "" {
					continue
				}
				rawArgs := fn["arguments"]
				args := ""
				if s, ok := rawArgs.(string); ok {
					args = s
				} else if rawArgs != nil {
					b, _ := json.Marshal(rawArgs)
					args = string(b)
				} else {
					args = "{}"
				}
				if args == "" {
					args = "{}"
				}
				parts = append(parts, "<tool>{\"name\": "+jsStringToJSON(name)+", \"arguments\": "+args+"}</tool>")
			}
		}
		text := strings.TrimSpace(strings.Join(parts, "\n"))
		if text == "" {
			continue
		}
		switch role {
		case "system", "developer":
			systemLines = append(systemLines, text)
		case "tool":
			tid, _ := msg["tool_call_id"].(string)
			if tid != "" {
				lines = append(lines, "Tool result ("+tid+"): "+text)
			} else {
				lines = append(lines, "Tool result: "+text)
			}
		case "assistant":
			lines = append(lines, "Assistant: "+text)
		default:
			lines = append(lines, text)
		}
	}
	prompt := strings.Join(append(append([]string{}, systemLines...), lines...), "\n\n")
	if !hasTools {
		return prompt
	}
	for _, m := range messages {
		if r, _ := obj(m)["role"].(string); strings.EqualFold(r, "tool") {
			return prompt
		}
	}
	const lead = "Use the client tools provided below. Do not answer with prose when a tool is needed."
	const order = "Respond with ONLY <tool> blocks, one per line. No prose, no code fences, no explanation before or after the blocks."
	return lead + "\n\n" + prompt + "\n\n" + order
}

func jsStringToJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// cgptReadSSE reads an SSE body up to limit bytes and deadline.
func cgptReadSSE(body io.Reader, limit int) string {
	b, _ := io.ReadAll(io.LimitReader(body, int64(limit)))
	if len(b) > limit {
		b = b[:limit]
	}
	return string(b)
}

// cgptFinishedAssistantText mirrors finishedAssistantText on the conversation
// document. Returns (text, errorText, complete).
func cgptFinishedAssistantText(document map[string]any) (string, string, bool) {
	mapping := obj(document["mapping"])
	if mapping == nil {
		return "", "", false
	}
	text := ""
	errorText := ""
	complete := false
	for _, node := range mapping {
		nm := obj(node)
		if nm == nil {
			continue
		}
		message := obj(nm["message"])
		if message == nil {
			continue
		}
		role, _ := obj(message["author"])["role"].(string)
		if !strings.EqualFold(role, "assistant") {
			continue
		}
		meta := obj(message["metadata"])
		if meta != nil && meta["is_complete"] == true {
			complete = true
		}
		content := obj(message["content"])
		if content != nil && str(content, "content_type") == "text" {
			parts, _ := content["parts"].([]any)
			for _, p := range parts {
				if s, ok := p.(string); ok {
					text += s
				}
			}
		}
		if meta != nil && jsTruthyVal(meta["is_error"]) {
			parts, _ := content["parts"].([]any)
			joined := ""
			for _, p := range parts {
				if s, ok := p.(string); ok {
					joined += s
				}
			}
			if joined != "" {
				errorText = joined
			}
		}
	}
	return text, errorText, complete
}

// cgptTurnResult is the outcome of one chat turn over HTTP.
type cgptTurnResult struct {
	text           string
	hasTools       bool
	requestedTools []any
	nonce          string
}

// cgptRunHttpTurn mirrors runChatGptWebHttpTurn.
func (e *HTTPExecutor) cgptRunHttpTurn(ctx context.Context, call port.UpstreamCall, accessToken, cookie, userAgent string, body map[string]any) (*cgptTurnResult, error) {
	messages := arr(body["messages"])
	if len(messages) == 0 {
		return nil, cgptErr(http.StatusBadRequest, "ChatGPT Web requires messages")
	}
	nonce := ""
	if len(arr(body["tools"])) > 0 {
		nonce = translator.NewWebToolNonce()
	}
	hasTools, requestedTools, effective := translator.PrepareToolMessages(body, messages, nonce)
	prompt := cgptBuildPrompt(hasTools, effective)
	if strings.TrimSpace(prompt) == "" {
		return nil, cgptErr(http.StatusBadRequest, "ChatGPT Web requires non-empty text")
	}

	sentinel, err := e.cgptFetchSentinelHeaders(ctx, call, accessToken, userAgent)
	if err != nil {
		return nil, err
	}

	prepBody, _ := json.Marshal(map[string]any{
		"action":               "next",
		"parent_message_id":    randomUUID(),
		"model":                "auto",
		"client_prepare_state": "success",
		"timezone_offset_min":  0,
		"timezone":             "UTC",
		"conversation_mode":    map[string]any{"kind": "primary_assistant"},
		"partial_query": map[string]any{
			"id":      randomUUID(),
			"author":  map[string]any{"role": "user"},
			"content": map[string]any{"content_type": "text", "parts": []any{prompt}},
		},
		"supports_buffering":     true,
		"supported_encodings":    []any{"v1"},
		"client_contextual_info": map[string]any{"app_name": "chatgpt.com"},
	})
	prepResp, err := e.cgptPostJSON(ctx, call, cgptPrepareURL, accessToken, userAgent, cookie, sentinel, nil, prepBody, "application/json", cgptPrepareTimeoutMS)
	if err != nil {
		return nil, err
	}
	prepDetail, _ := io.ReadAll(io.LimitReader(prepResp.Body, 4096))
	prepResp.Body.Close()
	if prepResp.StatusCode < 200 || prepResp.StatusCode >= 300 {
		detail := string(prepDetail)
		if len(detail) > 200 {
			detail = detail[:200]
		}
		return nil, cgptErr(prepResp.StatusCode, fmt.Sprintf("ChatGPT prepare failed (HTTP %d) %s", prepResp.StatusCode, detail))
	}
	conduitToken := ""
	var prepJSON map[string]any
	if json.Unmarshal(prepDetail, &prepJSON) == nil {
		conduitToken, _ = prepJSON["conduit_token"].(string)
	}

	convBody, _ := json.Marshal(map[string]any{
		"action": "next",
		"messages": []any{map[string]any{
			"id":          randomUUID(),
			"author":      map[string]any{"role": "user"},
			"create_time": float64(time.Now().UnixMilli()) / 1000,
			"content":     map[string]any{"content_type": "text", "parts": []any{prompt}},
			"metadata":    map[string]any{"serialization_metadata": map[string]any{"custom_symbol_offsets": []any{}}},
		}},
		"parent_message_id":        randomUUID(),
		"model":                    "auto",
		"client_prepare_state":     "sent",
		"timezone_offset_min":      0,
		"timezone":                 "UTC",
		"conversation_mode":        map[string]any{"kind": "primary_assistant"},
		"enable_message_followups": true,
		"supports_buffering":       true,
		"supported_encodings":      []any{"v1"},
		"client_contextual_info":   map[string]any{"app_name": "chatgpt.com"},
		"force_parallel_switch":    "auto",
	})
	convResp, err := e.cgptPostJSON(ctx, call, cgptConversationURL, accessToken, userAgent, cookie, sentinel, map[string]string{
		"X-Conduit-Token":     conduitToken,
		"X-Oai-Turn-Trace-Id": randomUUID(),
	}, convBody, "text/event-stream", cgptSSERequestMS)
	if err != nil {
		return nil, err
	}
	defer convResp.Body.Close()
	if convResp.StatusCode < 200 || convResp.StatusCode >= 300 {
		return nil, cgptErr(convResp.StatusCode, fmt.Sprintf("ChatGPT conversation failed (HTTP %d)", convResp.StatusCode))
	}
	sseText := cgptReadSSE(convResp.Body, cgptMaxSSEBytes)
	conversationID := ""
	if m := cgptConversationIDRe.FindStringSubmatch(sseText); m != nil {
		conversationID = m[1]
	}
	if conversationID == "" {
		return nil, cgptErr(http.StatusBadGateway, "ChatGPT conversation produced no conversation id")
	}

	started := time.Now()
	for time.Since(started) <= time.Duration(cgptPollTimeoutMS)*time.Millisecond {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		reqCtx, cancel := context.WithTimeout(ctx, time.Duration(cgptPollFetchMS)*time.Millisecond)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, cgptConvDocURL+conversationID, nil)
		if err == nil {
			req.Header.Set("Authorization", "Bearer "+accessToken)
			req.Header.Set("User-Agent", userAgent)
			req.Header.Set("Accept", "application/json")
			if cookie != "" {
				req.Header.Set("Cookie", cookie)
			}
			resp, err := e.send(ctx, call, req)
			if err == nil {
				if resp.StatusCode == http.StatusOK {
					var doc map[string]any
					decErr := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&doc)
					resp.Body.Close()
					cancel()
					if decErr == nil {
						text, errorText, complete := cgptFinishedAssistantText(doc)
						if complete {
							if strings.TrimSpace(text) == "" && errorText != "" {
								et := errorText
								if len(et) > 200 {
									et = et[:200]
								}
								return nil, cgptErr(http.StatusBadRequest, "ChatGPT refused the turn: "+et)
							}
							return &cgptTurnResult{text: text, hasTools: hasTools, requestedTools: requestedTools, nonce: nonce}, nil
						}
					}
				} else {
					resp.Body.Close()
					cancel()
				}
			} else {
				cancel()
			}
		} else {
			cancel()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(cgptPollIntervalMS) * time.Millisecond):
		}
	}
	return nil, cgptErr(http.StatusGatewayTimeout, "ChatGPT chat turn timed out")
}

// cgptChunk builds one SSE chunk payload.
func cgptChunk(id string, created int64, model string, delta map[string]any, finish any) map[string]any {
	return map[string]any{
		"id":                 id,
		"object":             "chat.completion.chunk",
		"created":            created,
		"model":              model,
		"system_fingerprint": nil,
		"choices": []any{map[string]any{
			"index": 0, "delta": delta, "finish_reason": finish, "logprobs": nil,
		}},
	}
}

func cgptSSEFrame(payload map[string]any) string {
	b, _ := json.Marshal(payload)
	return "data: " + string(b) + "\n\n"
}

// cgptBuildOpenAIResponse mirrors buildChatGptWebOpenAiResponse.
func cgptBuildOpenAIResponse(model, text string, stream bool) *port.UpstreamResponse {
	id := "chatcmpl-" + randomUUID()
	created := nowSec()
	if !stream {
		out := map[string]any{
			"id":      id,
			"object":  "chat.completion",
			"created": created,
			"model":   model,
			"choices": []any{map[string]any{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": text},
				"finish_reason": "stop",
			}},
		}
		b, _ := json.Marshal(out)
		return &port.UpstreamResponse{Status: http.StatusOK, ContentType: "application/json", Body: io.NopCloser(bytes.NewReader(b))}
	}
	var sb strings.Builder
	sb.WriteString(cgptSSEFrame(cgptChunk(id, created, model, map[string]any{"role": "assistant"}, nil)))
	sb.WriteString(cgptSSEFrame(cgptChunk(id, created, model, map[string]any{"content": text}, nil)))
	sb.WriteString(cgptSSEFrame(cgptChunk(id, created, model, map[string]any{}, "stop")))
	sb.WriteString("data: [DONE]\n\n")
	return &port.UpstreamResponse{Status: http.StatusOK, ContentType: "text/event-stream; charset=utf-8", Body: io.NopCloser(strings.NewReader(sb.String()))}
}

// cgptToolModeResponse mirrors buildToolModeResponse: parse <tool> blocks out of
// the buffered completion and rewrite as JSON or replay SSE.
func cgptToolModeResponse(text string, requestedTools []any, nonce string, stream bool, model string) *port.UpstreamResponse {
	content, toolCalls, finishReason := translator.BuildToolAwareResult(text, requestedTools, "call", nonce)
	if len(toolCalls) > 0 {
		if !stream {
			out := map[string]any{
				"id":      "chatcmpl-" + randomUUID(),
				"object":  "chat.completion",
				"created": nowSec(),
				"model":   model,
				"choices": []any{map[string]any{
					"index":         0,
					"message":       map[string]any{"role": "assistant", "content": nil, "tool_calls": toolCalls},
					"finish_reason": finishReason,
				}},
			}
			b, _ := json.Marshal(out)
			return &port.UpstreamResponse{Status: http.StatusOK, ContentType: "application/json", Body: io.NopCloser(bytes.NewReader(b))}
		}
		// SSE replay (toolCompletionToSseStream).
		var sb strings.Builder
		cid := "chatcmpl-" + randomUUID()
		created := nowSec()
		sb.WriteString(cgptSSEFrame(cgptChunk(cid, created, model, map[string]any{"role": "assistant"}, nil)))
		for i, call := range toolCalls {
			merged := make(map[string]any, len(call)+1)
			for k, v := range call {
				merged[k] = v
			}
			merged["index"] = i
			sb.WriteString(cgptSSEFrame(cgptChunk(cid, created, model, map[string]any{"tool_calls": []any{merged}}, nil)))
		}
		sb.WriteString(cgptSSEFrame(cgptChunk(cid, created, model, map[string]any{}, finishReason)))
		sb.WriteString("data: [DONE]\n\n")
		return &port.UpstreamResponse{Status: http.StatusOK, ContentType: "text/event-stream", Body: io.NopCloser(strings.NewReader(sb.String()))}
	}
	// No tool calls: rewrite content.
	if !stream {
		out := map[string]any{
			"id":      "chatcmpl-" + randomUUID(),
			"object":  "chat.completion",
			"created": nowSec(),
			"model":   model,
			"choices": []any{map[string]any{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": content},
				"finish_reason": "stop",
			}},
		}
		b, _ := json.Marshal(out)
		return &port.UpstreamResponse{Status: http.StatusOK, ContentType: "application/json", Body: io.NopCloser(bytes.NewReader(b))}
	}
	var sb strings.Builder
	cid := "chatcmpl-" + randomUUID()
	created := nowSec()
	sb.WriteString(cgptSSEFrame(cgptChunk(cid, created, model, map[string]any{"role": "assistant"}, nil)))
	sb.WriteString(cgptSSEFrame(cgptChunk(cid, created, model, map[string]any{"content": content}, "stop")))
	sb.WriteString("data: [DONE]\n\n")
	return &port.UpstreamResponse{Status: http.StatusOK, ContentType: "text/event-stream", Body: io.NopCloser(strings.NewReader(sb.String()))}
}

// executeChatGptWeb is the custom executor for chatgpt-web chat.
func (e *HTTPExecutor) executeChatGptWeb(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	var body map[string]any
	if err := json.Unmarshal(call.Body, &body); err != nil {
		return cgptErrorResponse(http.StatusBadRequest, "invalid request body"), nil
	}
	rawCookie := firstNonEmpty(psdString(call, "storageState"), call.Secret)
	cookie, err := cgptReadCookieHeader(rawCookie)
	if err != nil {
		// Source: readStorageState throws → #executeHttp returns null → browser
		// path → 503 (no Chrome on host).
		return cgptBrowserRequired(), nil
	}
	userAgent := cgptUserAgent(call)

	accessToken, err := e.cgptFetchAccessToken(ctx, call, cookie, userAgent)
	if err != nil {
		return cgptErrorResponse(cgptStatusOf(err), err.Error()), nil
	}
	turn, err := e.cgptRunHttpTurn(ctx, call, accessToken, cookie, userAgent, body)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "turnstile") {
			return cgptBrowserRequired(), nil
		}
		return cgptErrorResponse(cgptStatusOf(err), err.Error()), nil
	}
	if !turn.hasTools {
		return cgptBuildOpenAIResponse(call.Model, turn.text, call.Stream), nil
	}
	return cgptToolModeResponse(turn.text, turn.requestedTools, turn.nonce, call.Stream, call.Model), nil
}
