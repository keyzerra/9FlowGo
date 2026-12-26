// Port of 9router open-sse/executors/grok-web.js — Grok Web (grok.com
// subscription cookie). Chat via the Cloudflare-gated conversations/new NDJSON
// endpoint through a Chrome-like utls client, plus Imagine image/video media.
package upstream

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/andybalholm/brotli"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

const (
	grokChatAPI    = "https://grok.com/rest/app-chat/conversations/new"
	grokAcceptEnc  = "gzip, deflate, br" // zstdCompat.js fallback (Go stdlib has no zstd decoder)
	grokImageTO    = 170000 * time.Millisecond
	grokVideoTO    = 300000 * time.Millisecond
	grokChatTO     = 120000 * time.Millisecond
	grokImageDLTO  = 60000 * time.Millisecond
	grokVideoDLTO  = 120000 * time.Millisecond
	grokVideoRes   = "480p"
	grokAssetHost  = "https://assets.grok.com/"
	grokParentRead = 64 << 20
)

func init() { customExecutors[catalog.ExecutorGrokWeb] = (*HTTPExecutor).executeGrokWeb }

type grokModelInfo struct {
	grokModel  string
	modelMode  string
	isThinking bool
}

var grokModelMap = map[string]grokModelInfo{
	"grok-3":            {"grok-4-1-thinking-1129", "MODEL_MODE_FAST", false},
	"grok-3-mini":       {"grok-4-1-thinking-1129", "MODEL_MODE_GROK_4_1_MINI_THINKING", true},
	"grok-3-thinking":   {"grok-4-1-thinking-1129", "MODEL_MODE_GROK_4_1_THINKING", true},
	"grok-4":            {"grok-4-1-thinking-1129", "MODEL_MODE_FAST", false},
	"grok-4-mini":       {"grok-4-1-thinking-1129", "MODEL_MODE_GROK_4_1_MINI_THINKING", true},
	"grok-4-thinking":   {"grok-4-1-thinking-1129", "MODEL_MODE_GROK_4_1_THINKING", true},
	"grok-4-heavy":      {"grok-4-1-thinking-1129", "MODEL_MODE_EXPERT", true},
	"grok-4.1-mini":     {"grok-4-1-thinking-1129", "MODEL_MODE_GROK_4_1_MINI_THINKING", true},
	"grok-4.1-fast":     {"grok-4-1-thinking-1129", "MODEL_MODE_FAST", false},
	"grok-4.1-expert":   {"grok-4-1-thinking-1129", "MODEL_MODE_EXPERT", true},
	"grok-4.1-thinking": {"grok-4-1-thinking-1129", "MODEL_MODE_GROK_4_1_THINKING", true},
	"grok-4.2":          {"grok-4-1-thinking-1129", "MODEL_MODE_GROK_420", false},
	"grok-4.20":         {"grok-4-1-thinking-1129", "MODEL_MODE_GROK_420", false},
	"grok-4.20-beta":    {"grok-4-1-thinking-1129", "MODEL_MODE_GROK_420", false},
}

var grokAspectRe = regexp.MustCompile(`^\d{1,2}:\d{1,2}$`)
var grokToolCallMarkupRe = regexp.MustCompile(`(?s)<tool_call>.*?</tool_call>`)

// grokTLSClientFor builds the Chrome-TLS client used for every grok.com call.
// Tests replace it with a recorder-backed client.
var grokTLSClientFor = func(route *port.ProxyRoute) *http.Client {
	return newGrokUTLSClient(route)
}

func newGrokUTLSClient(route *port.ProxyRoute) *http.Client {
	proxyFn := http.ProxyFromEnvironment
	if route != nil && route.URL != "" && !route.Relay {
		if u, err := url.Parse(route.URL); err == nil && u.Scheme != "" && u.Host != "" {
			proxyFn = http.ProxyURL(u)
		}
	}
	tr := &http.Transport{
		MaxIdleConns:       8,
		IdleConnTimeout:    90 * time.Second,
		Proxy:              proxyFn,
		ForceAttemptHTTP2:  false,
		DisableCompression: true,
	}
	tr.DialTLSContext = utlsDialer(GrokTLSConfig())
	return &http.Client{Transport: tr}
}

type grokFetchResult struct {
	status int
	body   []byte
}

func grokDecodeBody(resp *http.Response, raw []byte) []byte {
	if len(raw) == 0 {
		return raw
	}
	switch strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding"))) {
	case "gzip":
		if zr, err := gzip.NewReader(bytes.NewReader(raw)); err == nil {
			defer zr.Close()
			if b, err := io.ReadAll(zr); err == nil {
				return b
			}
		}
	case "deflate":
		if zr, err := zlib.NewReader(bytes.NewReader(raw)); err == nil {
			defer zr.Close()
			if b, err := io.ReadAll(zr); err == nil {
				return b
			}
		}
	case "br":
		if b, err := io.ReadAll(brotli.NewReader(bytes.NewReader(raw))); err == nil {
			return b
		}
	}
	return raw
}

// grokTLSFetch mirrors grokTlsClient.js grokTlsFetch: buffered response body,
// redirects followed, bounded by timeoutMs.
func grokTLSFetch(ctx context.Context, client *http.Client, method, target string, headers map[string]string, body []byte, timeout time.Duration) (*grokFetchResult, error) {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, target, rdr)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, grokParentRead+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > grokParentRead {
		return nil, fmt.Errorf("grok response body exceeds %d bytes", grokParentRead)
	}
	return &grokFetchResult{status: resp.StatusCode, body: grokDecodeBody(resp, raw)}, nil
}

// buildGrokVideoPayload mirrors buildGrokVideoPayload.
func buildGrokVideoPayload(prompt, size string, duration any) map[string]any {
	aspect := "16:9"
	if grokAspectRe.MatchString(size) {
		aspect = size
	}
	dur := 6.0
	if f, ok := duration.(float64); ok && f > 0 {
		dur = f
	} else if s, ok := duration.(string); ok {
		var f float64
		if _, err := fmt.Sscan(strings.TrimSpace(s), &f); err == nil && f > 0 {
			dur = f
		}
	}
	return map[string]any{
		"modelName":            "imagine-video-gen",
		"message":              prompt + " --mode=custom",
		"enableImageStreaming": true,
		"enableSideBySide":     true,
		"sendFinalMetadata":    true,
		"responseMetadata":     map[string]any{"experiments": []any{}, "modelConfigOverride": map[string]any{"modelMap": map[string]any{}}},
		"mediaGenInput": map[string]any{
			"textToVideo": map[string]any{
				"prompt":         prompt,
				"aspectRatio":    aspect,
				"duration":       dur,
				"resolutionName": grokVideoRes,
			},
		},
		"kind": "CONVERSATION_KIND_IMAGINE",
	}
}

var grokMP4Re = regexp.MustCompile(`(?i)\.mp4(\?|#|$)`)

// findGrokVideoUrl deep-scans the NDJSON reply for the finished video asset
// (grok-web.js findGrokVideoUrl).
func findGrokVideoUrl(text string) string {
	var found []string
	var visit func(value any)
	visit = func(value any) {
		if len(found) > 8 {
			return
		}
		switch v := value.(type) {
		case string:
			if grokMP4Re.MatchString(v) {
				found = append(found, v)
				return
			}
			trimmed := strings.TrimSpace(v)
			if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
				var parsed any
				if json.Unmarshal([]byte(trimmed), &parsed) == nil {
					visit(parsed)
				}
			}
		case []any:
			for _, x := range v {
				visit(x)
			}
		case map[string]any:
			for _, x := range v {
				visit(x)
			}
		}
	}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "{") {
			continue
		}
		var parsed any
		if json.Unmarshal([]byte(trimmed), &parsed) == nil {
			visit(parsed)
		}
	}
	if len(found) == 0 {
		return ""
	}
	return found[len(found)-1]
}

func grokRandomString(length int, alphanumeric bool) string {
	chars := "abcdefghijklmnopqrstuvwxyz"
	if alphanumeric {
		chars = "abcdefghijklmnopqrstuvwxyz0123456789"
	}
	var b strings.Builder
	for i := 0; i < length; i++ {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(chars))))
		idx := 0
		if err == nil {
			idx = int(n.Int64())
		}
		b.WriteByte(chars[idx])
	}
	return b.String()
}

func grokGenerateStatsigID() string {
	msg := fmt.Sprintf("x1:TypeError: Cannot read properties of undefined (reading '%s')", grokRandomString(10, false))
	if n, err := rand.Int(rand.Reader, big.NewInt(2)); err == nil && n.Int64() == 0 {
		msg = fmt.Sprintf("x1:TypeError: Cannot read properties of null (reading 'children[\"%s\"]')", grokRandomString(5, true))
	}
	return base64.StdEncoding.EncodeToString([]byte(msg))
}

func grokRandomHex(nbytes int) string {
	b := make([]byte, nbytes)
	if _, err := rand.Read(b); err != nil {
		return strings.Repeat("0", nbytes*2)
	}
	return hex.EncodeToString(b)
}

// grokParseOpenAIMessages mirrors parseOpenAIMessages.
func grokParseOpenAIMessages(messages []any) string {
	type msgPart struct{ role, text string }
	var extracted []msgPart
	for _, x := range messages {
		msg := obj(x)
		role := "user"
		if msg != nil {
			if r, ok := msg["role"].(string); ok && r != "" {
				role = r
			}
		}
		if role == "developer" {
			role = "system"
		}
		content := ""
		if msg != nil {
			switch c := msg["content"].(type) {
			case string:
				content = c
			case []any:
				var parts []string
				for _, p := range c {
					pm := obj(p)
					if pm != nil && str(pm, "type") == "text" {
						t := str(pm, "text")
						if t != "" {
							parts = append(parts, t)
						}
					}
				}
				content = strings.Join(parts, " ")
			}
		}
		if strings.TrimSpace(content) == "" {
			continue
		}
		extracted = append(extracted, msgPart{role, content})
	}
	lastUserIdx := -1
	for i := len(extracted) - 1; i >= 0; i-- {
		if extracted[i].role == "user" {
			lastUserIdx = i
			break
		}
	}
	parts := make([]string, 0, len(extracted))
	for i, e := range extracted {
		if i == lastUserIdx {
			parts = append(parts, e.text)
		} else {
			parts = append(parts, e.role+": "+e.text)
		}
	}
	return strings.Join(parts, "\n\n")
}

type grokStreamChunk struct {
	err         string
	thinking    string
	delta       string
	fullMessage string
	toolCard    any
	toolCardID  any
	fingerprint string
	responseID  string
	done        bool
}

// grokExtractContent mirrors extractContent: walks the NDJSON reply and
// reports chunks to on. Returning false from on stops reading.
func grokExtractContent(text string, isThinking bool, on func(grokStreamChunk) bool) {
	fingerprint := ""
	responseID := ""
	thinkOpened := false

	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var event map[string]any
		if json.Unmarshal([]byte(line), &event) != nil || event == nil {
			continue
		}
		if errVal, ok := event["error"]; ok && jsTruthyVal(errVal) {
			msg := ""
			if em := obj(errVal); em != nil {
				msg = str(em, "message")
				if msg == "" {
					msg = "Grok error: " + jsString(em["code"])
				}
			} else {
				msg = "Grok error: " + jsString(errVal)
			}
			on(grokStreamChunk{err: msg, done: true})
			return
		}
		resp := obj(obj(obj(event["result"])["response"]))
		if resp == nil {
			continue
		}
		if fp := str(obj(resp["llmInfo"]), "modelHash"); fp != "" && fingerprint == "" {
			fingerprint = fp
		}
		if rid := str(resp, "responseId"); rid != "" {
			responseID = rid
		}
		if jsTruthyVal(resp["toolUsageCard"]) {
			if !on(grokStreamChunk{toolCard: resp["toolUsageCard"], toolCardID: resp["toolUsageCardId"], fingerprint: fingerprint, responseID: responseID}) {
				return
			}
			continue
		}
		if mr := obj(resp["modelResponse"]); mr != nil {
			if thinkOpened && isThinking {
				if msg := str(mr, "message"); msg != "" {
					if !on(grokStreamChunk{thinking: msg}) {
						return
					}
				}
				thinkOpened = false
			}
			if msg := str(mr, "message"); msg != "" {
				if !on(grokStreamChunk{fullMessage: msg, fingerprint: fingerprint, responseID: responseID}) {
					return
				}
			}
			if fp := str(obj(obj(mr["metadata"])["llm_info"]), "modelHash"); fp != "" {
				fingerprint = fp
			}
			continue
		}
		if tok, exists := resp["token"]; exists && tok != nil {
			if !on(grokStreamChunk{delta: jsString(tok), fingerprint: fingerprint, responseID: responseID}) {
				return
			}
		}
	}
	on(grokStreamChunk{done: true, fingerprint: fingerprint, responseID: responseID})
}

func grokSSEFrame(payload map[string]any) string {
	b, _ := json.Marshal(payload)
	return "data: " + string(b) + "\n\n"
}

func grokChunkPayload(cid string, created int64, model string, fp string, delta map[string]any, finish any) map[string]any {
	var fpVal any
	if fp != "" {
		fpVal = fp
	}
	return map[string]any{
		"id": cid, "object": "chat.completion.chunk", "created": created, "model": model,
		"system_fingerprint": fpVal,
		"choices": []any{map[string]any{
			"index": 0, "delta": delta, "finish_reason": finish, "logprobs": nil,
		}},
	}
}

// grokBuildStreamingResponse mirrors buildStreamingResponse: NDJSON events →
// OpenAI chat.completion.chunk SSE with the client-tool bridge.
func grokBuildStreamingResponse(text, model, cid string, created int64, isThinking bool, reg *grokToolRegistry) []byte {
	var out bytes.Buffer
	writeChunk := func(fp string, delta map[string]any, finish any) {
		out.WriteString(grokSSEFrame(grokChunkPayload(cid, created, model, fp, delta, finish)))
	}

	writeChunk("", map[string]any{"role": "assistant"}, nil)

	fp := ""
	pending := ""
	holding := false
	var toolCalls []map[string]any

	grokExtractContent(text, isThinking, func(chunk grokStreamChunk) bool {
		if chunk.fingerprint != "" {
			fp = chunk.fingerprint
		}
		if chunk.err != "" {
			writeChunk(fp, map[string]any{"content": "[Error: " + chunk.err + "]"}, nil)
			return false
		}
		if chunk.thinking != "" {
			writeChunk(fp, map[string]any{"reasoning_content": chunk.thinking}, nil)
			return true
		}
		if chunk.toolCard != nil && reg != nil {
			if call := grokMapNativeToolCard(chunk.toolCard, chunk.toolCardID, reg); call != nil {
				toolCalls = append(toolCalls, call)
			}
			return true
		}
		if chunk.done {
			return false
		}
		if chunk.delta != "" {
			if reg != nil && reg.Enabled {
				pending += chunk.delta
				if grokHasOpenToolCallMarkup(pending) {
					holding = true
					return true
				}
				if holding {
					return true
				}
				runes := []rune(pending)
				keep := 12
				if len(runes) < keep {
					keep = len(runes)
				}
				flush := string(runes[:len(runes)-keep])
				if flush != "" {
					writeChunk(fp, map[string]any{"content": flush}, nil)
				}
				pending = string(runes[len(runes)-keep:])
			} else {
				writeChunk(fp, map[string]any{"content": chunk.delta}, nil)
			}
		}
		if chunk.fullMessage != "" && reg != nil && reg.Enabled {
			pending = chunk.fullMessage
		}
		return true
	})

	var markupCalls []any
	if reg != nil && reg.Enabled {
		markupCalls = grokParseClientToolCallMarkup(pending, reg)
	}
	var calls []map[string]any
	if len(markupCalls) > 0 {
		calls = make([]map[string]any, 0, len(markupCalls))
		for _, c := range markupCalls {
			if cm := obj(c); cm != nil {
				calls = append(calls, cm)
			}
		}
	} else if len(toolCalls) > 0 {
		calls = toolCalls
	}

	if len(calls) > 0 {
		for i, call := range calls {
			merged := make(map[string]any, len(call)+1)
			merged["index"] = i
			for k, v := range call {
				merged[k] = v
			}
			writeChunk(fp, map[string]any{"tool_calls": []any{merged}}, nil)
		}
		writeChunk(fp, map[string]any{}, "tool_calls")
	} else {
		if pending != "" {
			writeChunk(fp, map[string]any{"content": pending}, nil)
		}
		writeChunk(fp, map[string]any{}, "stop")
	}
	out.WriteString("data: [DONE]\n\n")
	return out.Bytes()
}

// grokBuildNonStreamingResponse mirrors buildNonStreamingResponse.
func grokBuildNonStreamingResponse(text, model, cid string, created int64, isThinking bool, reg *grokToolRegistry) (*port.UpstreamResponse, error) {
	fullContent := ""
	fingerprint := ""
	var thinkingParts []string
	var toolCalls []map[string]any

	var errMsg string
	grokExtractContent(text, isThinking, func(chunk grokStreamChunk) bool {
		if chunk.fingerprint != "" {
			fingerprint = chunk.fingerprint
		}
		if chunk.err != "" {
			errMsg = chunk.err
			return false
		}
		if chunk.thinking != "" {
			thinkingParts = append(thinkingParts, chunk.thinking)
			return true
		}
		if chunk.toolCard != nil && reg != nil {
			if call := grokMapNativeToolCard(chunk.toolCard, chunk.toolCardID, reg); call != nil {
				toolCalls = append(toolCalls, call)
			}
			return true
		}
		if chunk.done {
			return false
		}
		if chunk.fullMessage != "" {
			fullContent = chunk.fullMessage
		} else if chunk.delta != "" {
			fullContent += chunk.delta
		}
		return true
	})
	if errMsg != "" {
		return grokErrorResponse(http.StatusBadGateway, errMsg, "upstream_error", "GROK_ERROR"), nil
	}

	msg := map[string]any{"role": "assistant", "content": fullContent}
	if len(thinkingParts) > 0 {
		msg["reasoning_content"] = strings.Join(thinkingParts, "\n")
	}

	var markupCalls []any
	if reg != nil && reg.Enabled {
		markupCalls = grokParseClientToolCallMarkup(fullContent, reg)
	}
	var calls []map[string]any
	if len(markupCalls) > 0 {
		calls = make([]map[string]any, 0, len(markupCalls))
		for _, c := range markupCalls {
			if cm := obj(c); cm != nil {
				calls = append(calls, cm)
			}
		}
	} else if len(toolCalls) > 0 {
		calls = toolCalls
	}
	finishReason := "stop"
	if len(calls) > 0 {
		msg["content"] = strings.TrimSpace(grokToolCallMarkupRe.ReplaceAllString(fullContent, ""))
		msg["tool_calls"] = calls
		finishReason = "tool_calls"
	}

	promptTokens := (pplxLen(fullContent) + 3) / 4
	completionTokens := (pplxLen(fullContent) + 3) / 4
	var fpVal any
	if fingerprint != "" {
		fpVal = fingerprint
	}
	return jsonResult(map[string]any{
		"id": cid, "object": "chat.completion", "created": created, "model": model,
		"system_fingerprint": fpVal,
		"choices": []any{map[string]any{
			"index": 0, "message": msg, "finish_reason": finishReason, "logprobs": nil,
		}},
		"usage": map[string]any{
			"prompt_tokens": promptTokens, "completion_tokens": completionTokens,
			"total_tokens": promptTokens + completionTokens,
		},
	})
}

func grokErrorResponse(status int, message, typ, code string) *port.UpstreamResponse {
	e := map[string]any{"message": message, "type": typ}
	if code != "" {
		e["code"] = code
	}
	b, _ := json.Marshal(map[string]any{"error": e})
	return &port.UpstreamResponse{Status: status, ContentType: "application/json", Body: io.NopCloser(bytes.NewReader(b))}
}

func (e *HTTPExecutor) executeGrokWeb(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	var body map[string]any
	if err := json.Unmarshal(call.Body, &body); err != nil {
		return grokErrorResponse(http.StatusBadRequest, "invalid request body", "invalid_request", ""), nil
	}
	messages := arr(body["messages"])
	if len(messages) == 0 {
		return grokErrorResponse(http.StatusBadRequest, "Missing or empty messages array", "invalid_request", ""), nil
	}

	info, ok := grokModelMap[call.Model]
	if !ok {
		info = grokModelMap["grok-4.1-fast"]
	}

	reg := grokBuildToolRegistry(body)
	var message string
	if reg.Enabled {
		message = grokBuildMessage(messages, reg, body["tool_choice"])
	} else {
		message = grokParseOpenAIMessages(messages)
	}
	if strings.TrimSpace(message) == "" {
		return grokErrorResponse(http.StatusBadRequest, "Empty query after processing", "invalid_request", ""), nil
	}

	grokPayload := map[string]any{
		"temporary": true, "modelName": info.grokModel, "modelMode": info.modelMode, "message": message,
		"fileAttachments": []any{}, "imageAttachments": []any{},
		"disableSearch": false, "enableImageGeneration": false, "returnImageBytes": false,
		"returnRawGrokInXaiRequest": false, "enableImageStreaming": false, "imageGenerationCount": 0,
		"forceConcise": false, "toolOverrides": map[string]any{}, "enableSideBySide": true, "sendFinalMetadata": true,
		"isReasoning": false, "disableTextFollowUps": false, "disableMemory": true,
		"forceSideBySide": false, "isAsyncChat": false, "disableSelfHarmShortCircuit": false,
		"deviceEnvInfo": map[string]any{
			"darkModeEnabled": false, "devicePixelRatio": 2,
			"screenWidth": 2056, "screenHeight": 1329, "viewportWidth": 2056, "viewportHeight": 1083,
		},
	}

	traceID := grokRandomHex(16)
	spanID := grokRandomHex(8)
	headers := map[string]string{
		"Accept":             "*/*",
		"Accept-Encoding":    grokAcceptEnc,
		"Accept-Language":    "en-US,en;q=0.9",
		"Baggage":            "sentry-environment=production,sentry-release=d6add6fb0460641fd482d767a335ef72b9b6abb8,sentry-public_key=b311e0f2690c81f25e2c4cf6d4f7ce1c",
		"Cache-Control":      "no-cache",
		"Content-Type":       "application/json",
		"Origin":             "https://grok.com",
		"Pragma":             "no-cache",
		"Referer":            "https://grok.com/",
		"Sec-Ch-Ua":          `"Chromium";v="146", "Not(A:Brand";v="24"`,
		"Sec-Ch-Ua-Mobile":   "?0",
		"Sec-Ch-Ua-Platform": `"macOS"`,
		"Sec-Fetch-Dest":     "empty",
		"Sec-Fetch-Mode":     "cors",
		"Sec-Fetch-Site":     "same-origin",
		"User-Agent":         GrokTLSUserAgent,
		"x-statsig-id":       grokGenerateStatsigID(),
		"Browser-Id":         randomUUID(),
		"x-xai-request-id":   randomUUID(),
		"traceparent":        "00-" + traceID + "-" + spanID + "-00",
	}
	if call.Secret != "" {
		if cookieHeader := buildGrokCookieHeader(call.Secret); cookieHeader != "" {
			headers["Cookie"] = cookieHeader
		}
	}

	rawPayload, _ := json.Marshal(grokPayload)
	res, err := grokTLSFetch(ctx, grokTLSClientFor(call.Proxy), http.MethodPost, grokChatAPI, headers, rawPayload, grokChatTO)
	if err != nil {
		return grokErrorResponse(http.StatusBadGateway, "Grok connection failed: "+err.Error(), "upstream_error", ""), nil
	}
	if res.status < 200 || res.status >= 300 {
		status := res.status
		bodyText := string(res.body)
		errMsg := fmt.Sprintf("Grok returned HTTP %d", status)
		if IsCloudflareChallenge(bodyText) {
			errMsg = "Grok returned a Cloudflare challenge — cf_clearance in the pasted Cookie header no longer matches this machine. Re-copy the full Cookie header from a logged-in grok.com browser on this machine."
		} else if status == http.StatusUnauthorized || status == http.StatusForbidden {
			errMsg = "Grok auth failed — SSO cookie may be expired. Re-paste your sso cookie value from grok.com."
		} else if status == http.StatusTooManyRequests {
			errMsg = "Grok rate limited. Wait a moment and retry, or rotate cookies."
		}
		return grokErrorResponse(status, errMsg, "upstream_error", fmt.Sprintf("HTTP_%d", status)), nil
	}

	cid := "chatcmpl-grok-" + randomUUID()[:12]
	created := nowSec()
	text := string(res.body)

	if call.Stream {
		sse := grokBuildStreamingResponse(text, call.Model, cid, created, info.isThinking, reg)
		return &port.UpstreamResponse{Status: http.StatusOK, ContentType: "text/event-stream", Body: io.NopCloser(bytes.NewReader(sse))}, nil
	}
	return grokBuildNonStreamingResponse(text, call.Model, cid, created, info.isThinking, reg)
}

// ── Media (Imagine image/video) ─────────────────────────────────────────────

func (r *mediaReq) grokMediaHeaders(cookieHeader, requestID, accept string) map[string]string {
	return map[string]string{
		"Content-Type":       "application/json",
		"Accept":             accept,
		"User-Agent":         GrokTLSUserAgent,
		"Sec-Ch-Ua":          `"Chromium";v="146", "Not(A:Brand";v="24"`,
		"Sec-Ch-Ua-Mobile":   "?0",
		"Sec-Ch-Ua-Platform": `"macOS"`,
		"Origin":             "https://grok.com",
		"Referer":            "https://grok.com/",
		"Browser-Id":         requestID,
		"x-xai-request-id":   requestID,
		"x-statsig-id":       grokGenerateStatsigID(),
		"Cookie":             cookieHeader,
	}
}

func (r *mediaReq) grokDownload(ctx context.Context, client *http.Client, target, cookieHeader string, timeout time.Duration) ([]byte, error) {
	headers := map[string]string{
		"User-Agent": GrokTLSUserAgent,
		"Referer":    "https://grok.com/",
		"Cookie":     cookieHeader,
	}
	res, err := grokTLSFetch(ctx, client, http.MethodGet, target, headers, nil, timeout)
	if err != nil {
		return nil, err
	}
	if res.status < 200 || res.status >= 300 {
		return nil, fmt.Errorf("HTTP %d", res.status)
	}
	return res.body, nil
}

func grokImagePayload(prompt, size string) map[string]any {
	message := "Generate an image: " + prompt
	if size != "" {
		message = "Generate an image (" + size + "): " + prompt
	}
	return map[string]any{
		"temporary":       true,
		"modelName":       "grok-4-1-thinking-1129",
		"modelMode":       "MODEL_MODE_FAST",
		"message":         message,
		"fileAttachments": []any{}, "imageAttachments": []any{},
		"disableSearch":               false,
		"enableImageGeneration":       true,
		"returnImageBytes":            false,
		"returnRawGrokInXaiRequest":   false,
		"enableImageStreaming":        true,
		"imageGenerationCount":        1,
		"forceConcise":                false,
		"toolOverrides":               map[string]any{},
		"enableSideBySide":            true,
		"sendFinalMetadata":           true,
		"isReasoning":                 false,
		"disableTextFollowUps":        false,
		"disableMemory":               true,
		"forceSideBySide":             false,
		"isAsyncChat":                 false,
		"disableSelfHarmShortCircuit": false,
		"deviceEnvInfo": map[string]any{
			"darkModeEnabled": false, "devicePixelRatio": 2,
			"screenWidth": 2056, "screenHeight": 1329, "viewportWidth": 2056, "viewportHeight": 1083,
		},
	}
}

// grokImage generates Imagine images via conversations/new. The finished image
// arrives as a cardAttachment.jsonData image_chunk with progress >= 100.
func (r *mediaReq) grokImage(ctx context.Context) (*port.UpstreamResponse, error) {
	prompt := str(r.body, "prompt")
	if strings.TrimSpace(prompt) == "" {
		return nil, badRequest("prompt is required for media generation")
	}
	iterations := 1
	if n, ok := num(r.body, "n"); ok && n >= 1 {
		iterations = int(n)
	}
	if iterations < 1 {
		iterations = 1
	}
	if iterations > 4 {
		iterations = 4
	}
	cookieHeader := buildGrokCookieHeader(r.call.Secret)
	if cookieHeader == "" {
		return nil, badRequest("Grok Web requires the grok.com Cookie header (sso) pasted into the connection")
	}
	client := grokTLSClientFor(r.call.Proxy)
	size := str(r.body, "size")
	payload, _ := json.Marshal(grokImagePayload(prompt, size))

	var media []map[string]any
	for i := 0; i < iterations; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		requestID := randomUUID()
		headers := r.grokMediaHeaders(cookieHeader, requestID, "text/event-stream")
		res, err := grokTLSFetch(ctx, client, http.MethodPost, grokChatAPI, headers, payload, grokImageTO)
		if err != nil {
			return nil, err
		}
		text := string(res.body)
		if res.status < 200 || res.status >= 300 || IsCloudflareChallenge(text) {
			if IsCloudflareChallenge(text) {
				return nil, fmt.Errorf("Grok returned a Cloudflare challenge — re-copy the full Cookie header (with cf_clearance) from a logged-in grok.com browser on this machine")
			}
			return nil, fmt.Errorf("grok image request failed: HTTP %d %s", res.status, truncateStr200(text))
		}
		var finalChunk map[string]any
		for _, line := range strings.Split(text, "\n") {
			if !strings.HasPrefix(strings.TrimSpace(line), "{") {
				continue
			}
			var outer map[string]any
			if json.Unmarshal([]byte(line), &outer) != nil {
				continue
			}
			card := str(obj(obj(obj(outer["result"])["response"])["cardAttachment"]), "jsonData")
			if card == "" {
				continue
			}
			var inner map[string]any
			if json.Unmarshal([]byte(card), &inner) != nil {
				continue
			}
			chunk := obj(inner["image_chunk"])
			if chunk == nil {
				continue
			}
			progress, _ := num(chunk, "progress")
			if progress >= 100 && str(chunk, "imageUrl") != "" {
				finalChunk = chunk
			}
		}
		if finalChunk == nil {
			return nil, fmt.Errorf("grok returned no completed image chunk — prompt may have been moderated or image generation is unavailable for this account")
		}
		buf, err := r.grokDownload(ctx, client, grokAssetHost+str(finalChunk, "imageUrl"), cookieHeader, grokImageDLTO)
		if err != nil {
			return nil, fmt.Errorf("image download failed: %w", err)
		}
		mime := str(finalChunk, "mimeType")
		if mime == "" {
			mime = "image/jpeg"
		}
		media = append(media, map[string]any{"b64": base64.StdEncoding.EncodeToString(buf), "mime": mime})
	}
	return executorImageResult(media)
}

// grokVideo generates one Imagine video (quota ~1/day, never looped).
func (r *mediaReq) grokVideo(ctx context.Context) (*port.UpstreamResponse, error) {
	prompt := str(r.body, "prompt")
	if strings.TrimSpace(prompt) == "" {
		return nil, badRequest("prompt is required for media generation")
	}
	cookieHeader := buildGrokCookieHeader(r.call.Secret)
	if cookieHeader == "" {
		return nil, badRequest("Grok Web requires the grok.com Cookie header (sso) pasted into the connection")
	}
	client := grokTLSClientFor(r.call.Proxy)
	var duration any
	if d, ok := r.body["duration"]; ok && d != nil {
		duration = d
	} else if d, ok := r.body["seconds"]; ok && d != nil {
		duration = d
	}
	payload, _ := json.Marshal(buildGrokVideoPayload(prompt, str(r.body, "size"), duration))
	requestID := randomUUID()
	headers := r.grokMediaHeaders(cookieHeader, requestID, "text/event-stream")
	res, err := grokTLSFetch(ctx, client, http.MethodPost, grokChatAPI, headers, payload, grokVideoTO)
	if err != nil {
		return nil, err
	}
	text := string(res.body)
	if res.status < 200 || res.status >= 300 || IsCloudflareChallenge(text) {
		if IsCloudflareChallenge(text) {
			return nil, fmt.Errorf("Grok returned a Cloudflare challenge — re-copy the full Cookie header (with cf_clearance) from a logged-in grok.com browser on this machine")
		}
		return nil, fmt.Errorf("grok video request failed: HTTP %d %s", res.status, truncateStr200(text))
	}
	videoURL := findGrokVideoUrl(text)
	if videoURL == "" {
		return nil, fmt.Errorf("grok returned no video asset — quota may be exhausted (1 video/day) or the prompt was moderated")
	}
	target := videoURL
	if !strings.HasPrefix(videoURL, "http") {
		target = grokAssetHost + videoURL
	}
	buf, err := r.grokDownload(ctx, client, target, cookieHeader, grokVideoDLTO)
	if err != nil {
		return nil, fmt.Errorf("video download failed: %w", err)
	}
	return executorVideoResult("grok-web", str(r.body, "model"), base64.StdEncoding.EncodeToString(buf), "video/mp4")
}

func truncateStr200(s string) string {
	if len(s) > 200 {
		return s[:200]
	}
	return s
}
