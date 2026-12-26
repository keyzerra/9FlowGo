// Port of 9router open-sse/executors/gemini-web.js + gemini-web/capabilities.js.
// HTTP-only port: request validation, prompt flattening, cookie resolution and
// the capability guards are ported; the browser automation path (Playwright DOM
// chat and image generation) is replaced by the source's missing-browser 503.
package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

const (
	geminiWebURL        = "https://gemini.google.com/app"
	geminiWebDefaultMod = "gemini-2.5-pro"
)

const geminiWebBrowserMsg = "Gemini Web needs a Chrome/Chromium binary. Install Google Chrome, set NINEROUTER_BROWSER_BIN " +
	"or CHROME_PATH to an existing Chrome, or run `npx playwright-core install chromium`."

const geminiWebUnsupportedControlCode = "unsupported_control_for_provider"

func init() { customExecutors[catalog.ExecutorGeminiWeb] = (*HTTPExecutor).executeGeminiWeb }

// webPlainErrResponse mirrors errorResponse(status, error) returning {"error": <value>}.
func webPlainErrResponse(status int, payload any) *port.UpstreamResponse {
	b, _ := json.Marshal(map[string]any{"error": payload})
	return &port.UpstreamResponse{Status: status, ContentType: "application/json", Body: io.NopCloser(bytes.NewReader(b))}
}

// geminiCookiePairsFromJSON mirrors cookiePairsFromJson.
func geminiCookiePairsFromJSON(raw string) []string {
	if !strings.HasPrefix(raw, "{") {
		return nil
	}
	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil
	}
	m, ok := parsed.(map[string]any)
	if !ok {
		return nil
	}
	cookies := m
	if inner, ok := m["cookies"].(map[string]any); ok {
		cookies = inner
	}
	var pairs []string
	for name, v := range cookies {
		s, ok := v.(string)
		if !ok || strings.TrimSpace(s) == "" {
			continue
		}
		pairs = append(pairs, name+"="+strings.TrimSpace(s))
	}
	return pairs
}

// normalizeGeminiCookieInput mirrors normalizeGeminiCookieInput.
func normalizeGeminiCookieInput(raw, cookieName string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if pairs := geminiCookiePairsFromJSON(trimmed); len(pairs) > 0 {
		return strings.Join(pairs, "; ")
	}
	if strings.Contains(trimmed, "=") {
		return trimmed
	}
	return cookieName + "=" + trimmed
}

func geminiCredString(call port.UpstreamCall, key string) string {
	if v := strings.TrimSpace(psdString(call, key)); v != "" {
		return v
	}
	return ""
}

// resolveGeminiWebCookie mirrors resolveGeminiWebCookie.
func resolveGeminiWebCookie(call port.UpstreamCall) string {
	if direct := strings.TrimSpace(call.Secret); direct != "" {
		return normalizeGeminiCookieInput(direct, "__Secure-1PSID")
	}
	if cookie := geminiCredString(call, "cookie"); cookie != "" {
		return normalizeGeminiCookieInput(cookie, "__Secure-1PSID")
	}
	psid := geminiCredString(call, "__Secure-1PSID")
	psidts := geminiCredString(call, "__Secure-1PSIDTS")
	var parts []string
	if psid != "" {
		parts = append(parts, normalizeGeminiCookieInput(psid, "__Secure-1PSID"))
	}
	if psidts != "" {
		parts = append(parts, normalizeGeminiCookieInput(psidts, "__Secure-1PSIDTS"))
	}
	return strings.Join(parts, "; ")
}

// geminiWebNormalizeControl mirrors normalizeString.
func geminiWebNormalizeControl(v any) (string, bool) {
	s, ok := v.(string)
	if !ok {
		return "", false
	}
	s = strings.ToLower(strings.TrimSpace(s))
	return s, s != ""
}

func geminiIsForcingToolChoice(toolChoice any) bool {
	if s, ok := geminiWebNormalizeControl(toolChoice); ok {
		return s == "required" || s == "any"
	}
	if m, ok := toolChoice.(map[string]any); ok {
		if t, ok := geminiWebNormalizeControl(m["type"]); ok {
			return t == "function" || t == "tool" || t == "any"
		}
	}
	return false
}

func geminiRequestsThinkingBudget(effort any) bool {
	s, ok := geminiWebNormalizeControl(effort)
	if !ok {
		return false
	}
	return s != "none" && s != "minimal"
}

type geminiControlViolation struct {
	param   string
	message string
}

func checkGeminiWebUnsupportedControls(body map[string]any) *geminiControlViolation {
	if body == nil {
		return nil
	}
	if geminiRequestsThinkingBudget(body["reasoning_effort"]) {
		return &geminiControlViolation{
			param: "reasoning_effort",
			message: `Model provider "gemini-web" does not support "reasoning_effort". It drives the ` +
				"gemini.google.com web UI through a typed prompt and has no thinking-budget control " +
				`to set, so any effort above "minimal" would be silently ignored. Remove ` +
				`"reasoning_effort" (or send "none"/"minimal") or route to a reasoning-capable model.`,
		}
	}
	if geminiIsForcingToolChoice(body["tool_choice"]) {
		return &geminiControlViolation{
			param: "tool_choice",
			message: `Model provider "gemini-web" cannot guarantee a forced tool call. Its tool support is ` +
				"prompt-emulated — the model is asked to emit a tool block and may answer with prose " +
				`instead — so "tool_choice" values that require one ("required", "any", or a named ` +
				`function) cannot be honored. Use "auto" to keep best-effort tool calling, or route to ` +
				"a model with native function calling.",
		}
	}
	return nil
}

// geminiMessageContent returns string content or "".
func geminiMessageContent(m map[string]any) string {
	s, _ := m["content"].(string)
	return s
}

// geminiWebBuildPrompt mirrors buildGeminiPrompt.
func geminiWebBuildPrompt(messages []any) string {
	var textMessages []map[string]any
	for _, x := range messages {
		m := obj(x)
		if m == nil {
			continue
		}
		c := geminiMessageContent(m)
		if strings.TrimSpace(c) == "" {
			continue
		}
		textMessages = append(textMessages, m)
	}
	lastUserIdx := -1
	lastUserContent := ""
	for i, m := range textMessages {
		if str(m, "role") == "user" {
			lastUserIdx = i
			lastUserContent = geminiMessageContent(m)
		}
	}
	var prior []string
	for i, m := range textMessages {
		if i >= lastUserIdx {
			break
		}
		role := str(m, "role")
		if role == "user" || role == "assistant" {
			prior = append(prior, role+"\x00"+geminiMessageContent(m))
		}
	}
	var sysParts []string
	for _, m := range textMessages {
		if str(m, "role") == "system" {
			sysParts = append(sysParts, geminiMessageContent(m))
		}
	}
	systemText := strings.Join(sysParts, "\n\n")
	if len(prior) == 0 && systemText == "" {
		return lastUserContent
	}
	if len(prior) == 0 {
		return "System:\n" + systemText + "\n\n" + lastUserContent
	}
	history := make([]string, 0, len(prior))
	for _, p := range prior {
		role, content, _ := strings.Cut(p, "\x00")
		if role == "assistant" {
			history = append(history, "Assistant: "+content)
		} else {
			history = append(history, "User: "+content)
		}
	}
	var parts []string
	if systemText != "" {
		parts = append(parts, "System:\n"+systemText)
	}
	parts = append(parts, "Previous conversation:\n"+strings.Join(history, "\n\n"))
	parts = append(parts, "Current user message:\n"+lastUserContent)
	return strings.Join(parts, "\n\n")
}

// geminiWebBuildToolPrompt mirrors buildGeminiToolPrompt.
func geminiWebBuildToolPrompt(effective []any) string {
	var sysParts []string
	lastUserIdx := -1
	for i, x := range effective {
		m := obj(x)
		if m == nil {
			continue
		}
		if str(m, "role") == "user" {
			lastUserIdx = i
		}
		if str(m, "role") == "system" {
			if s, ok := m["content"].(string); ok {
				sysParts = append(sysParts, s)
			}
		}
	}
	toolPrompt := strings.Join(sysParts, "\n\n")
	userText := ""
	if lastUserIdx >= 0 {
		if m := obj(effective[lastUserIdx]); m != nil {
			userText, _ = m["content"].(string)
		}
	}
	var prior []string
	for i, x := range effective {
		if i == lastUserIdx {
			continue
		}
		m := obj(x)
		if m == nil {
			continue
		}
		role := str(m, "role")
		if s, ok := m["content"].(string); ok && strings.TrimSpace(s) != "" {
			switch role {
			case "user":
				prior = append(prior, "User: "+s)
			case "assistant":
				prior = append(prior, "Assistant: "+s)
			case "tool":
				id := str(m, "tool_call_id")
				if id != "" {
					prior = append(prior, "Tool result ["+id+"]: "+s)
				} else {
					prior = append(prior, "Tool result: "+s)
				}
			}
		}
		if calls, ok := m["tool_calls"].([]any); ok {
			for _, c := range calls {
				cm := obj(c)
				if cm == nil {
					continue
				}
				fn := obj(cm["function"])
				name := "tool"
				args := "{}"
				if fn != nil {
					if n, ok := fn["name"].(string); ok {
						name = n
					}
					if a, ok := fn["arguments"].(string); ok {
						args = a
					}
				}
				idPart := ""
				if id, ok := cm["id"].(string); ok {
					idPart = " [" + id + "]"
				}
				prior = append(prior, "Assistant requested tool"+idPart+": "+name+"("+args+")")
			}
		}
	}
	if len(prior) == 0 {
		if toolPrompt != "" {
			return toolPrompt + "\n\n" + userText
		}
		return userText
	}
	var parts []string
	if toolPrompt != "" {
		parts = append(parts, toolPrompt)
	}
	parts = append(parts, "Previous conversation:\n"+strings.Join(prior, "\n\n"))
	parts = append(parts, "Current user message:\n"+userText)
	return strings.Join(parts, "\n\n")
}

// executeGeminiWeb port: validation + guards then the missing-browser 503.
func (e *HTTPExecutor) executeGeminiWeb(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	var body map[string]any
	if err := json.Unmarshal(call.Body, &body); err != nil {
		return webPlainErrResponse(http.StatusBadRequest, "Invalid JSON body"), nil
	}
	if body == nil {
		body = map[string]any{}
	}

	tools := body["tools"]
	if tools != nil {
		if list, ok := tools.([]any); !ok || len(list) > 0 {
			return webPlainErrResponse(http.StatusBadRequest, "Gemini Web does not support OpenAI function tools"), nil
		}
	}
	functions := body["functions"]
	if functions != nil {
		if list, ok := functions.([]any); !ok || len(list) > 0 {
			return webPlainErrResponse(http.StatusBadRequest, "Gemini Web does not support legacy function tools"), nil
		}
	}
	if v := checkGeminiWebUnsupportedControls(body); v != nil {
		return webPlainErrResponse(http.StatusBadRequest, map[string]any{
			"message": v.message,
			"type":    "invalid_request_error",
			"code":    geminiWebUnsupportedControlCode,
		}), nil
	}

	cookie := resolveGeminiWebCookie(call)
	if cookie == "" {
		return webPlainErrResponse(http.StatusUnauthorized, "Missing Gemini cookies"), nil
	}

	messages := arr(body["messages"])
	prompt := geminiWebBuildPrompt(messages)
	hasUser := false
	for _, x := range messages {
		m := obj(x)
		if m == nil {
			continue
		}
		if str(m, "role") == "user" {
			if c := geminiMessageContent(m); strings.TrimSpace(c) != "" {
				hasUser = true
				break
			}
		}
	}
	if prompt == "" || !hasUser {
		return webPlainErrResponse(http.StatusBadRequest, "No user message found"), nil
	}

	// Browser automation path (launchChromiumWithFallback) is unavailable in an
	// HTTP-only build: return the same missing-browser 503 the source emits.
	return webPlainErrResponse(http.StatusServiceUnavailable, geminiWebBrowserMsg), nil
}

// geminiWebImage is the media adapter for gemini-web: generateMedia requires a
// browser, so after the cookie check it returns the same 503.
func (r *mediaReq) geminiWebImage(ctx context.Context) (*port.UpstreamResponse, error) {
	cookie := resolveGeminiWebCookie(r.call)
	if cookie == "" {
		return nil, &upstreamErr{status: http.StatusInternalServerError, msg: "Missing Gemini cookies"}
	}
	return nil, &upstreamErr{status: http.StatusServiceUnavailable, msg: geminiWebBrowserMsg}
}
