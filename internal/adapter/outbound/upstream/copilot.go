package upstream

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Port of 9router open-sse/executors/github.js (GitHub Copilot) and
// services/copilotModels.js.

const (
	copilotVSCodeVersion = "1.110.0"
	copilotChatVersion   = "0.38.0"
	copilotUserAgent     = "GitHubCopilotChat/0.38.0"
	copilotAPIVersion    = "2025-04-01"
	copilotTokenURL      = "https://api.github.com/copilot_internal/v2/token"
	copilotResponsesURL  = "https://api.githubcopilot.com/responses"
	copilotMessagesURL   = "https://api.githubcopilot.com/v1/messages"
	copilotModelsURL     = "https://api.githubcopilot.com/models"
)

func init() { customExecutors[catalog.ExecutorCopilot] = (*HTTPExecutor).executeCopilot }

// copilotTokens caches Copilot API tokens exchanged from GitHub access tokens
// (refreshCopilotToken) and the models known to need /responses
// (knownCodexModels).
type copilotTokens struct {
	mu         sync.Mutex
	now        func() time.Time
	byGitHub   map[string]copilotToken
	codex      map[string]bool
	catalog    map[string]copilotCatalog
	exchangeMu sync.Mutex
}

type copilotToken struct {
	token     string
	expiresAt time.Time
}

type copilotCatalog struct {
	expiresAt time.Time
	models    []map[string]any
}

func newCopilotTokens(now func() time.Time) *copilotTokens {
	return &copilotTokens{now: now, byGitHub: map[string]copilotToken{}, codex: map[string]bool{}, catalog: map[string]copilotCatalog{}}
}

func (c *copilotTokens) knownCodex(model string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.codex[model]
}

func (c *copilotTokens) addCodex(model string) {
	c.mu.Lock()
	c.codex[model] = true
	c.mu.Unlock()
}

// parseCopilotExpiry accepts a Unix timestamp (seconds or ms) or an ISO string.
func parseCopilotExpiry(v any) time.Time {
	switch x := v.(type) {
	case float64:
		if x < 1e12 {
			return time.Unix(int64(x), 0)
		}
		return time.UnixMilli(int64(x))
	case string:
		if n, err := strconv.ParseFloat(x, 64); err == nil {
			return parseCopilotExpiry(n)
		}
		if t, err := time.Parse(time.RFC3339, x); err == nil {
			return t
		}
	}
	return time.Time{}
}

// copilotNeedsRefresh mirrors needsRefresh: no token, or < 5 minutes left.
func copilotNeedsRefresh(t copilotToken, now time.Time) bool {
	if t.token == "" {
		return true
	}
	return !t.expiresAt.IsZero() && t.expiresAt.Sub(now) < 5*time.Minute
}

// copilotTokenFor returns the bearer for the call: the stored copilotToken
// when still valid, else a freshly exchanged one, else the GitHub token
// (buildHeaders: credentials.copilotToken || credentials.accessToken).
func (e *HTTPExecutor) copilotTokenFor(ctx context.Context, call port.UpstreamCall) string {
	gh := call.Secret
	now := e.now()
	stored := copilotToken{token: psdString(call, "copilotToken")}
	if p := psd(call); p != nil {
		stored.expiresAt = parseCopilotExpiry(p["copilotTokenExpiresAt"])
	} else if v := call.Options["copilotTokenExpiresAt"]; v != "" {
		stored.expiresAt = parseCopilotExpiry(v)
	}
	if !copilotNeedsRefresh(stored, now) {
		return stored.token
	}
	c := e.copilot
	c.mu.Lock()
	cached := c.byGitHub[gh]
	c.mu.Unlock()
	if !copilotNeedsRefresh(cached, now) {
		return cached.token
	}
	if gh != "" {
		c.exchangeMu.Lock()
		defer c.exchangeMu.Unlock()
		c.mu.Lock()
		cached = c.byGitHub[gh]
		c.mu.Unlock()
		if !copilotNeedsRefresh(cached, now) {
			return cached.token
		}
		if t, ok := e.refreshCopilotToken(ctx, call, gh); ok {
			c.mu.Lock()
			c.byGitHub[gh] = t
			c.mu.Unlock()
			return t.token
		}
	}
	if stored.token != "" {
		return stored.token
	}
	return gh
}

// refreshCopilotToken exchanges a GitHub access token for a Copilot token.
func (e *HTTPExecutor) refreshCopilotToken(ctx context.Context, call port.UpstreamCall, gh string) (copilotToken, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, copilotTokenURL, nil)
	if err != nil {
		return copilotToken{}, false
	}
	req.Header.Set("Authorization", "token "+gh)
	req.Header.Set("User-Agent", copilotUserAgent)
	req.Header.Set("Editor-Version", "vscode/"+copilotVSCodeVersion)
	req.Header.Set("Editor-Plugin-Version", "copilot-chat/"+copilotChatVersion)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("x-github-api-version", copilotAPIVersion)
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return copilotToken{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return copilotToken{}, false
	}
	var data struct {
		Token     string `json:"token"`
		ExpiresAt any    `json:"expires_at"`
	}
	if json.NewDecoder(resp.Body).Decode(&data) != nil || data.Token == "" {
		return copilotToken{}, false
	}
	return copilotToken{token: data.Token, expiresAt: parseCopilotExpiry(data.ExpiresAt)}, true
}

func copilotRequestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// copilotHeaders mirrors GithubExecutor.buildHeaders.
func copilotHeaders(h http.Header, token string, stream bool) {
	h.Set("Authorization", "Bearer "+token)
	h.Set("Content-Type", "application/json")
	h.Set("copilot-integration-id", "vscode-chat")
	h.Set("editor-version", "vscode/"+copilotVSCodeVersion)
	h.Set("editor-plugin-version", "copilot-chat/"+copilotChatVersion)
	h.Set("user-agent", copilotUserAgent)
	h.Set("openai-intent", "conversation-panel")
	h.Set("x-github-api-version", copilotAPIVersion)
	h.Set("x-request-id", copilotRequestID())
	h.Set("x-vscode-user-agent-library-version", "electron-fetch")
	h.Set("X-Initiator", "user")
	h.Set("anthropic-version", AnthropicVersion)
	if stream {
		h.Set("Accept", "text/event-stream")
	} else {
		h.Set("Accept", "application/json")
	}
}

var (
	reCopilotClaude   = regexp.MustCompile(`(?i)claude`)
	reMaxCompletionTk = regexp.MustCompile(`(?i)gpt-[56]|o[134]-`)
)

// copilotSupportsResponses: /responses serves only OpenAI models (#1062).
func copilotSupportsResponses(model string) bool {
	m := strings.ToLower(model)
	return !(strings.Contains(m, "gemini") || strings.Contains(m, "claude"))
}

// sanitizeCopilotMessages mirrors sanitizeMessagesForChatCompletions: only
// text and image_url parts are accepted; other parts are serialized as text.
func sanitizeCopilotMessages(body map[string]any) {
	msgs, ok := body["messages"].([]any)
	if !ok {
		return
	}
	out := make([]any, len(msgs))
	for i, m := range msgs {
		msg, _ := m.(map[string]any)
		parts, isArr := msg["content"].([]any)
		if msg == nil || !isArr {
			out[i] = m
			continue
		}
		clean := []any{}
		for _, p := range parts {
			pm, _ := p.(map[string]any)
			if t := pm["type"]; t == "text" || t == "image_url" {
				if pm["text"] != "" || t == "image_url" {
					clean = append(clean, p)
				}
				continue
			}
			var text any = pm["text"]
			if isEmptyJS(text) {
				text = pm["content"]
			}
			if isEmptyJS(text) {
				b, _ := json.Marshal(p)
				text = string(b)
			}
			s, ok := text.(string)
			if !ok {
				b, _ := json.Marshal(text)
				s = string(b)
			}
			if s != "" {
				clean = append(clean, map[string]any{"type": "text", "text": s})
			}
		}
		nm := shallowCopy(msg)
		if len(clean) > 0 {
			nm["content"] = clean
		} else {
			nm["content"] = nil
		}
		out[i] = nm
	}
	body["messages"] = out
}

// isEmptyJS reports JS falsiness for the values a content part may carry.
func isEmptyJS(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case bool:
		return !x
	case float64:
		return x == 0
	}
	return false
}

// copilotTransform mirrors GithubExecutor.transformRequest.
func copilotTransform(model string, body map[string]any) {
	if reMaxCompletionTk.MatchString(model) {
		if v, ok := body["max_tokens"]; ok {
			body["max_completion_tokens"] = v
			delete(body, "max_tokens")
		}
	}
	if body["reasoning_effort"] == "none" {
		delete(body, "reasoning_effort")
	}
	StripUnsupportedParams("github", model, body)
}

func (e *HTTPExecutor) executeCopilot(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	if call.Action == port.ActionListModels {
		return e.copilotListModels(ctx, call)
	}
	var body map[string]any
	if err := json.Unmarshal(call.Body, &body); err != nil {
		return errorResponse(http.StatusBadRequest, "invalid request body"), nil
	}
	model := call.Model
	if model == "" {
		model, _ = body["model"].(string)
	}
	if reCopilotClaude.MatchString(model) {
		return e.copilotMessages(ctx, call, model, body)
	}
	if e.copilot.knownCodex(model) && copilotSupportsResponses(model) {
		return e.copilotResponses(ctx, call, model, body)
	}
	chat := shallowCopy(body)
	sanitizeCopilotMessages(chat)
	copilotTransform(model, chat)
	raw, err := json.Marshal(chat)
	if err != nil {
		return nil, err
	}
	resp, err := e.copilotPost(ctx, call, call.Provider.BaseURL, raw, call.Stream)
	if err != nil || resp.Status != http.StatusBadRequest || !copilotSupportsResponses(model) {
		return resp, err
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	s := string(b)
	if strings.Contains(s, "not accessible via the /chat/completions endpoint") || strings.Contains(s, "The requested model is not supported") {
		e.copilot.addCodex(model)
		return e.copilotResponses(ctx, call, model, body)
	}
	resp.Body = io.NopCloser(bytes.NewReader(b))
	return resp, nil
}

func (e *HTTPExecutor) copilotPost(ctx context.Context, call port.UpstreamCall, url string, body []byte, stream bool) (*port.UpstreamResponse, error) {
	token := e.copilotTokenFor(ctx, call)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	copilotHeaders(req.Header, token, stream)
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return nil, err
	}
	return upstreamResponse(resp), nil
}

func (e *HTTPExecutor) translatorOrErr() (port.Translator, *port.UpstreamResponse) {
	if e.Translator == nil {
		return nil, errorResponse(http.StatusInternalServerError, "executor has no translator")
	}
	return e.Translator, nil
}

// copilotResponses mirrors executeWithResponsesEndpoint: translate to the
// Responses API (always streamed) and convert the SSE back to OpenAI chunks.
func (e *HTTPExecutor) copilotResponses(ctx context.Context, call port.UpstreamCall, model string, body map[string]any) (*port.UpstreamResponse, error) {
	tr, bad := e.translatorOrErr()
	if bad != nil {
		return bad, nil
	}
	rb, err := tr.TranslateRequest(shared.FormatOpenAI, shared.FormatOpenAIResponses, model, shallowCopy(body), true)
	if err != nil {
		return errorResponse(http.StatusBadRequest, err.Error()), nil
	}
	rb["model"] = model
	rb["stream"] = true
	raw, err := json.Marshal(rb)
	if err != nil {
		return nil, err
	}
	resp, err := e.copilotPost(ctx, call, copilotResponsesURL, raw, call.Stream)
	if err != nil || resp.Status >= 300 {
		return resp, err
	}
	resp.Body = convertSSE(resp.Body, tr.NewStreamTranslator(shared.FormatOpenAIResponses, shared.FormatOpenAI, model))
	resp.ContentType = "text/event-stream"
	return resp, nil
}

// copilotMessages mirrors executeWithMessagesEndpoint: Claude models go to
// Copilot's Anthropic-native /v1/messages shim (always streamed upstream).
func (e *HTTPExecutor) copilotMessages(ctx context.Context, call port.UpstreamCall, model string, body map[string]any) (*port.UpstreamResponse, error) {
	tr, bad := e.translatorOrErr()
	if bad != nil {
		return bad, nil
	}
	cb, err := tr.TranslateRequest(shared.FormatOpenAI, shared.FormatClaude, model, shallowCopy(body), true)
	if err != nil {
		return errorResponse(http.StatusBadRequest, err.Error()), nil
	}
	delete(cb, "_toolNameMap")
	cb["model"] = model
	cb["stream"] = true
	raw, err := json.Marshal(cb)
	if err != nil {
		return nil, err
	}
	resp, err := e.copilotPost(ctx, call, copilotMessagesURL, raw, call.Stream)
	if err != nil || resp.Status >= 300 {
		return resp, err
	}
	resp.Body = convertSSE(resp.Body, tr.NewStreamTranslator(shared.FormatClaude, shared.FormatOpenAI, model))
	resp.ContentType = "text/event-stream"
	return resp, nil
}

// copilotListModels mirrors resolveCopilotModels: the live /models catalog,
// chat models allowed by policy only, cached 5 minutes per credential, with
// one token re-exchange on 401/403.
func (e *HTTPExecutor) copilotListModels(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	token := e.copilotTokenFor(ctx, call)
	if token == "" {
		return errorResponse(http.StatusUnauthorized, "No copilotToken/accessToken"), nil
	}
	c := e.copilot
	now := e.now()
	c.mu.Lock()
	cached, ok := c.catalog[token]
	c.mu.Unlock()
	if ok && cached.expiresAt.After(now) {
		return jsonResult(map[string]any{"data": cached.models})
	}
	raw, status, err := e.fetchCopilotCatalog(ctx, call, token)
	if err == nil && (status == http.StatusUnauthorized || status == http.StatusForbidden) && call.Secret != "" {
		t, ok := e.refreshCopilotToken(ctx, call, call.Secret)
		if !ok {
			return errorResponse(status, "Token refresh did not return a token"), nil
		}
		c.mu.Lock()
		c.byGitHub[call.Secret] = t
		c.mu.Unlock()
		token = t.token
		raw, status, err = e.fetchCopilotCatalog(ctx, call, token)
	}
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return errorResponse(status, fmt.Sprintf("Copilot /models returned %d", status)), nil
	}
	models := expandCopilotCatalog(raw)
	if len(models) > 0 {
		c.mu.Lock()
		c.catalog[token] = copilotCatalog{expiresAt: now.Add(5 * time.Minute), models: models}
		c.mu.Unlock()
	}
	return jsonResult(map[string]any{"data": models})
}

func (e *HTTPExecutor) fetchCopilotCatalog(ctx context.Context, call port.UpstreamCall, token string) ([]any, int, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, copilotModelsURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Copilot-Integration-Id", "vscode-chat")
	req.Header.Set("editor-version", "vscode/"+copilotVSCodeVersion)
	req.Header.Set("editor-plugin-version", "copilot-chat/"+copilotChatVersion)
	req.Header.Set("user-agent", copilotUserAgent)
	req.Header.Set("x-github-api-version", copilotAPIVersion)
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, resp.StatusCode, nil
	}
	var data struct {
		Data []any `json:"data"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&data)
	return data.Data, resp.StatusCode, nil
}

// expandCopilotCatalog keeps enabled chat models (expandCatalog).
func expandCopilotCatalog(raw []any) []map[string]any {
	seen := map[string]bool{}
	out := []map[string]any{}
	for _, x := range raw {
		m, _ := x.(map[string]any)
		if m == nil {
			continue
		}
		if caps, _ := m["capabilities"].(map[string]any); caps == nil || caps["type"] != "chat" {
			continue
		}
		if pol, ok := m["policy"].(map[string]any); ok && pol != nil && pol["state"] != "enabled" {
			continue
		}
		id, _ := m["id"].(string)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		name, _ := m["name"].(string)
		if name == "" {
			name = id
		}
		out = append(out, map[string]any{"id": id, "name": name})
	}
	return out
}
