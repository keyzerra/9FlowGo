// Port of 9router open-sse/executors/perplexity-web.js — Perplexity web SSE
// (cookie session token or OAuth access token). Streams OpenAI
// chat.completion.chunk events; re-encodes Perplexity's block SSE.
package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

const (
	pplxAPIVersion   = "2.18"
	pplxDefaultURL   = "https://www.perplexity.ai/rest/sse/perplexity_ask"
	pplxUserAgent    = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36"
	pplxSessionAge   = time.Hour
	pplxSessionLimit = 200
	pplxMaxQueryLen  = 96000
)

func init() { customExecutors[catalog.ExecutorPplxWeb] = (*HTTPExecutor).executePplxWeb }

var pplxModelMap = map[string][2]string{
	"pplx-auto":     {"concise", "pplx_pro"},
	"pplx-sonar":    {"copilot", "experimental"},
	"pplx-gpt":      {"copilot", "gpt54"},
	"pplx-gemini":   {"copilot", "gemini31pro_high"},
	"pplx-sonnet":   {"copilot", "claude46sonnet"},
	"pplx-opus":     {"copilot", "claude46opus"},
	"pplx-nemotron": {"copilot", "nv_nemotron_3_super"},
}

var pplxThinkingMap = map[string]string{
	"pplx-gpt":    "gpt54_thinking",
	"pplx-sonnet": "claude46sonnetthinking",
	"pplx-opus":   "claude46opusthinking",
}

var (
	pplxCitationRe    = regexp.MustCompile(`\[\d+\]`)
	pplxGrokTagRe     = regexp.MustCompile(`(?s)<grok:[^>]*>.*?</grok:[^>]*>`)
	pplxGrokSelfRe    = regexp.MustCompile(`<grok:[^>]*/>`)
	pplxXMLDeclRe     = regexp.MustCompile(`<\?xml[^?]*\?>`)
	pplxResponseTagRe = regexp.MustCompile(`(?i)</?response\b[^>]*>`)
	pplxMultiSpace    = regexp.MustCompile(` {2,}`)
	pplxMultiNL       = regexp.MustCompile(`\n{3,}`)
)

type pplxMsg struct {
	role    string
	content string
}

type pplxSession struct {
	backendUUID string
	ts          time.Time
}

var (
	pplxSessionMu    sync.Mutex
	pplxSessionCache = map[string]pplxSession{}
)

func pplxLen(s string) int { return len(utf16.Encode([]rune(s))) }

func pplxSlice(s string, from int) string {
	u := utf16.Encode([]rune(s))
	if from < 0 {
		from = 0
	}
	if from >= len(u) {
		return ""
	}
	return string(utf16.Decode(u[from:]))
}

func pplxSessionKey(history []pplxMsg) string {
	parts := make([]string, 0, len(history))
	for _, h := range history {
		parts = append(parts, h.role+":"+h.content)
	}
	joined := strings.Join(parts, "\n")
	var hash uint32 = 0x811c9dc5
	for _, u := range utf16.Encode([]rune(joined)) {
		hash ^= uint32(u)
		hash *= 0x01000193
	}
	return fmt.Sprintf("%08x", hash)
}

func pplxSessionLookup(history []pplxMsg) string {
	if len(history) == 0 {
		return ""
	}
	key := pplxSessionKey(history)
	pplxSessionMu.Lock()
	defer pplxSessionMu.Unlock()
	ent, ok := pplxSessionCache[key]
	if !ok {
		return ""
	}
	if time.Since(ent.ts) > pplxSessionAge {
		delete(pplxSessionCache, key)
		return ""
	}
	return ent.backendUUID
}

func pplxSessionStore(history []pplxMsg, currentMsg, responseText, backendUUID string) {
	if backendUUID == "" {
		return
	}
	full := make([]pplxMsg, 0, len(history)+2)
	full = append(full, history...)
	full = append(full, pplxMsg{"user", currentMsg}, pplxMsg{"assistant", responseText})
	key := pplxSessionKey(full)
	pplxSessionMu.Lock()
	defer pplxSessionMu.Unlock()
	pplxSessionCache[key] = pplxSession{backendUUID: backendUUID, ts: time.Now()}
	if len(pplxSessionCache) > pplxSessionLimit {
		oldestKey := ""
		var oldestTs time.Time
		first := true
		for k, v := range pplxSessionCache {
			if first || v.ts.Before(oldestTs) {
				oldestTs = v.ts
				oldestKey = k
				first = false
			}
		}
		if oldestKey != "" {
			delete(pplxSessionCache, oldestKey)
		}
	}
}

func pplxCleanResponse(text string, strip bool) string {
	t := text
	t = pplxXMLDeclRe.ReplaceAllString(t, "")
	t = pplxCitationRe.ReplaceAllString(t, "")
	t = pplxGrokTagRe.ReplaceAllString(t, "")
	t = pplxGrokSelfRe.ReplaceAllString(t, "")
	t = pplxResponseTagRe.ReplaceAllString(t, "")
	if strip {
		t = pplxMultiSpace.ReplaceAllString(t, " ")
		t = pplxMultiNL.ReplaceAllString(t, "\n\n")
		t = strings.TrimSpace(t)
	}
	return t
}

func pplxParseMessages(messages []any) (string, []pplxMsg, string) {
	systemMsg := ""
	var history []pplxMsg
	for _, x := range messages {
		msg := obj(x)
		if msg == nil {
			continue
		}
		role := str(msg, "role")
		if role == "" {
			role = "user"
		}
		if role == "developer" {
			role = "system"
		}
		content := ""
		switch c := msg["content"].(type) {
		case string:
			content = c
		case []any:
			var parts []string
			for _, p := range c {
				pm := obj(p)
				if pm != nil && str(pm, "type") == "text" {
					parts = append(parts, str(pm, "text"))
				}
			}
			content = strings.Join(parts, " ")
		}
		if strings.TrimSpace(content) == "" {
			continue
		}
		if role == "system" {
			systemMsg += content + "\n"
		} else if role == "user" || role == "assistant" {
			history = append(history, pplxMsg{role, content})
		}
	}
	currentMsg := ""
	if len(history) > 0 && history[len(history)-1].role == "user" {
		currentMsg = history[len(history)-1].content
		history = history[:len(history)-1]
	}
	return systemMsg, history, currentMsg
}

func pplxBuildRequestBody(query, mode, modelPref, followUpUUID string) map[string]any {
	tz := "UTC"
	if l := time.Local.String(); l != "" && l != "Local" {
		tz = l
	}
	var last any
	if followUpUUID != "" {
		last = followUpUUID
	}
	return map[string]any{
		"query_str": query,
		"params": map[string]any{
			"query_str":             query,
			"search_focus":          "internet",
			"mode":                  mode,
			"model_preference":      modelPref,
			"sources":               []any{"web"},
			"attachments":           []any{},
			"frontend_uuid":         randomUUID(),
			"frontend_context_uuid": randomUUID(),
			"version":               pplxAPIVersion,
			"language":              "en-US",
			"timezone":              tz,
			"search_recency_filter": nil,
			"is_incognito":          true,
			"use_schematized_api":   true,
			"last_backend_uuid":     last,
		},
	}
}

func pplxFormatToolsHint(tools any) string {
	list := arr(tools)
	if len(list) == 0 {
		return ""
	}
	lines := make([]string, 0, len(list))
	for _, x := range list {
		tm := obj(x)
		var fn map[string]any
		if tm != nil {
			if f := obj(tm["function"]); f != nil {
				fn = f
			} else {
				fn = tm
			}
		} else {
			fn = map[string]any{}
		}
		name := str(fn, "name")
		if name == "" {
			name = "unnamed"
		}
		desc := str(fn, "description")
		if i := strings.IndexByte(desc, '\n'); i >= 0 {
			desc = desc[:i]
		}
		if r := []rune(desc); len(r) > 200 {
			desc = string(r[:200])
		}
		lines = append(lines, "- "+name+": "+desc)
	}
	return "Available tools (reference only, cannot invoke):\n" + strings.Join(lines, "\n")
}

func pplxBuildQuery(systemMsg string, history []pplxMsg, currentMsg, followUpUUID string, tools any) string {
	if followUpUUID != "" {
		return currentMsg
	}
	out := map[string]any{}
	var instr []string
	if s := strings.TrimSpace(systemMsg); s != "" {
		instr = append(instr, s)
	}
	if hint := pplxFormatToolsHint(tools); hint != "" {
		instr = append(instr, hint)
	}
	instr = append(instr, "You have built-in web search. Answer questions directly using search results.")
	out["instructions"] = instr
	if len(history) > 0 {
		h := make([]any, 0, len(history))
		for _, m := range history {
			h = append(h, map[string]any{"role": m.role, "content": m.content})
		}
		out["history"] = h
	}
	if currentMsg != "" {
		out["query"] = currentMsg
	} else if len(history) == 0 {
		out["query"] = ""
	}
	b, _ := json.Marshal(out)
	s := string(b)
	if len(s) > pplxMaxQueryLen {
		s = s[len(s)-pplxMaxQueryLen:]
	}
	return s
}

type pplxChunk struct {
	err         string
	thinking    string
	delta       string
	answer      string
	backendUUID string
	done        bool
}

func pplxTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0
	}
	return true
}

var errPplxStop = errors.New("pplx stop")

// pplxExtractContent walks Perplexity's SSE blocks and reports chunks to on.
// Returning false from on stops reading (consumer break).
func pplxExtractContent(stream io.Reader, on func(pplxChunk) bool) error {
	fullAnswer := ""
	backendUUID := ""
	seenLen := 0
	seenThinking := map[string]bool{}
	halt := false
	aborted := false

	emit := func(c pplxChunk) bool {
		if !on(c) {
			halt = true
			aborted = true
			return false
		}
		return true
	}

	err := readSSEEvents(stream, func(ev port.SSEEvent) error {
		if halt {
			return errPplxStop
		}
		if ev.Event == "end_of_stream" {
			return errPplxStop
		}
		data := strings.TrimSpace(ev.Data)
		if data == "" {
			return nil
		}
		if data == "[DONE]" {
			return errPplxStop
		}
		var event map[string]any
		if json.Unmarshal([]byte(data), &event) != nil {
			return nil
		}
		ecode := jsString(event["error_code"])
		emsg := jsString(event["error_message"])
		if ecode != "" || emsg != "" {
			msg := emsg
			if msg == "" {
				msg = "Perplexity error: " + ecode
			}
			emit(pplxChunk{err: msg, done: true})
			aborted = true
			return errPplxStop
		}
		if bu := str(event, "backend_uuid"); bu != "" {
			backendUUID = bu
		}

		blocks := arr(event["blocks"])
		for _, b := range blocks {
			block := obj(b)
			if block == nil {
				continue
			}
			usage := str(block, "intended_usage")
			planBlock := obj(block["plan_block"])

			if usage == "pro_search_steps" && planBlock != nil {
				for _, st := range arr(planBlock["steps"]) {
					step := obj(st)
					if step == nil {
						continue
					}
					switch str(step, "step_type") {
					case "SEARCH_WEB":
						sw := obj(step["search_web_content"])
						if sw != nil {
							for _, q := range arr(sw["queries"]) {
								qr := ""
								if qm := obj(q); qm != nil {
									qr = str(qm, "query")
								} else {
									qr = jsString(q)
								}
								if qr != "" && !seenThinking[qr] {
									seenThinking[qr] = true
									if !emit(pplxChunk{thinking: "Searching: " + qr, backendUUID: backendUUID}) {
										return errPplxStop
									}
								}
							}
						}
					case "READ_RESULTS":
						rr := obj(step["read_results_content"])
						if rr != nil {
							urls := arr(rr["urls"])
							if len(urls) > 3 {
								urls = urls[:3]
							}
							for _, u := range urls {
								us := jsString(u)
								if us != "" && !seenThinking[us] {
									seenThinking[us] = true
									if !emit(pplxChunk{thinking: "Reading: " + us, backendUUID: backendUUID}) {
										return errPplxStop
									}
								}
							}
						}
					}
				}
			}

			if usage == "plan" && planBlock != nil {
				for _, g := range arr(planBlock["goals"]) {
					desc := ""
					if gm := obj(g); gm != nil {
						desc = str(gm, "description")
					}
					if desc != "" && !seenThinking[desc] {
						seenThinking[desc] = true
						if !emit(pplxChunk{thinking: desc, backendUUID: backendUUID}) {
							return errPplxStop
						}
					}
				}
			}

			if !strings.Contains(usage, "markdown") {
				continue
			}
			mb := obj(block["markdown_block"])
			if mb == nil {
				continue
			}
			chunks := arr(mb["chunks"])
			if len(chunks) == 0 {
				continue
			}
			var cb strings.Builder
			for _, c := range chunks {
				cb.WriteString(jsString(c))
			}
			chunkText := cb.String()
			if str(mb, "progress") == "DONE" {
				fullAnswer = chunkText
			} else {
				cumulative := fullAnswer + chunkText
				if pplxLen(cumulative) > seenLen {
					delta := pplxSlice(cumulative, seenLen)
					fullAnswer = cumulative
					seenLen = pplxLen(cumulative)
					if !emit(pplxChunk{delta: delta, answer: fullAnswer, backendUUID: backendUUID}) {
						return errPplxStop
					}
				}
			}
		}

		if len(blocks) == 0 {
			if ts, ok := event["text"].(string); ok && ts != "" {
				t := strings.TrimSpace(ts)
				if pplxLen(t) > seenLen {
					delta := pplxSlice(t, seenLen)
					fullAnswer = t
					seenLen = pplxLen(t)
					if !emit(pplxChunk{delta: delta, answer: fullAnswer, backendUUID: backendUUID}) {
						return errPplxStop
					}
				}
			}
		}

		if pplxTruthy(event["final"]) || str(event, "status") == "COMPLETED" {
			halt = true
			return errPplxStop
		}
		return nil
	})
	if err != nil && !errors.Is(err, errPplxStop) {
		return err
	}
	if !aborted {
		on(pplxChunk{delta: "", answer: fullAnswer, backendUUID: backendUUID, done: true})
	}
	return nil
}

func pplxErrorResponse(status int, message, typ, code string) *port.UpstreamResponse {
	e := map[string]any{"message": message, "type": typ}
	if code != "" {
		e["code"] = code
	}
	b, _ := json.Marshal(map[string]any{"error": e})
	return &port.UpstreamResponse{Status: status, ContentType: "application/json", Body: io.NopCloser(bytes.NewReader(b))}
}

func (e *HTTPExecutor) executePplxWeb(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	var body map[string]any
	if err := json.Unmarshal(call.Body, &body); err != nil {
		return pplxErrorResponse(http.StatusBadRequest, "invalid request body", "invalid_request", ""), nil
	}
	messages := arr(body["messages"])
	if len(messages) == 0 {
		return pplxErrorResponse(http.StatusBadRequest, "Missing or empty messages array", "invalid_request", ""), nil
	}

	thinking := false
	if b, ok := body["thinking"].(bool); ok && b {
		thinking = true
	}
	if v, ok := body["reasoning_effort"]; ok && v != nil {
		if s, isStr := v.(string); !isStr || s != "none" {
			thinking = true
		}
	}

	model := call.Model
	pplxMode := ""
	modelPref := ""
	if thinking {
		if mp, ok := pplxThinkingMap[model]; ok {
			pplxMode = "copilot"
			modelPref = mp
		}
	}
	if pplxMode == "" {
		if mm, ok := pplxModelMap[model]; ok {
			pplxMode = mm[0]
			modelPref = mm[1]
		} else {
			pplxMode = "copilot"
			modelPref = model
		}
	}

	systemMsg, history, currentMsg := pplxParseMessages(messages)
	followUpUUID := pplxSessionLookup(history)
	query := pplxBuildQuery(systemMsg, history, currentMsg, followUpUUID, body["tools"])
	if strings.TrimSpace(query) == "" {
		return pplxErrorResponse(http.StatusBadRequest, "Empty query after processing", "invalid_request", ""), nil
	}
	pplxBody := pplxBuildRequestBody(query, pplxMode, modelPref, followUpUUID)

	endpoint := strings.TrimRight(call.Provider.BaseURL, "/")
	if endpoint == "" {
		endpoint = pplxDefaultURL
	}
	raw, _ := json.Marshal(pplxBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return pplxErrorResponse(http.StatusBadRequest, err.Error(), "invalid_request", ""), nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Origin", "https://www.perplexity.ai")
	req.Header.Set("Referer", "https://www.perplexity.ai/")
	req.Header.Set("User-Agent", pplxUserAgent)
	req.Header.Set("X-App-ApiClient", "default")
	req.Header.Set("X-App-ApiVersion", pplxAPIVersion)
	if call.Bearer {
		if call.Secret != "" {
			req.Header.Set("Authorization", "Bearer "+call.Secret)
		}
	} else if call.Secret != "" {
		req.Header.Set("Cookie", "__Secure-next-auth.session-token="+call.Secret)
	}

	resp, err := e.send(ctx, call, req)
	if err != nil {
		return pplxErrorResponse(http.StatusBadGateway, "Perplexity connection failed: "+err.Error(), "upstream_error", ""), nil
	}
	if resp.StatusCode/100 != 2 {
		status := resp.StatusCode
		errMsg := fmt.Sprintf("Perplexity returned HTTP %d", status)
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			errMsg = "Perplexity auth failed — session cookie may be expired. Re-paste your __Secure-next-auth.session-token."
		} else if status == http.StatusTooManyRequests {
			errMsg = "Perplexity rate limited. Wait a moment and retry."
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return pplxErrorResponse(status, errMsg, "upstream_error", fmt.Sprintf("HTTP_%d", status)), nil
	}
	if resp.Body == nil {
		return pplxErrorResponse(http.StatusBadGateway, "Perplexity returned empty response body", "upstream_error", ""), nil
	}

	cid := "chatcmpl-pplx-" + randomUUID()[:12]
	created := nowSec()

	if call.Stream {
		pr, pw := io.Pipe()
		go func() {
			defer resp.Body.Close()
			defer pw.Close()
			writeChunk := func(delta map[string]any, finish any) {
				c := map[string]any{
					"id": cid, "object": "chat.completion.chunk", "created": created, "model": model,
					"system_fingerprint": nil,
					"choices":            []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish, "logprobs": nil}},
				}
				b, _ := json.Marshal(c)
				_, _ = pw.Write(append(append([]byte("data: "), b...), '\n', '\n'))
			}
			writeChunk(map[string]any{"role": "assistant"}, nil)
			fullAnswer := ""
			respBackendUUID := ""
			err := pplxExtractContent(resp.Body, func(c pplxChunk) bool {
				if c.backendUUID != "" {
					respBackendUUID = c.backendUUID
				}
				if c.err != "" {
					writeChunk(map[string]any{"content": "[Error: " + c.err + "]"}, nil)
					return false
				}
				if c.thinking != "" {
					writeChunk(map[string]any{"reasoning_content": c.thinking + "\n"}, nil)
					return true
				}
				if c.done {
					if c.answer != "" {
						fullAnswer = c.answer
					}
					return false
				}
				if c.delta != "" {
					if dt := pplxCleanResponse(c.delta, false); dt != "" {
						writeChunk(map[string]any{"content": dt}, nil)
					}
				}
				if c.answer != "" {
					fullAnswer = c.answer
				}
				return true
			})
			if err != nil {
				writeChunk(map[string]any{"content": "[Stream error: " + err.Error() + "]"}, "stop")
			} else {
				writeChunk(map[string]any{}, "stop")
			}
			_, _ = pw.Write([]byte("data: [DONE]\n\n"))
			pplxSessionStore(history, currentMsg, pplxCleanResponse(fullAnswer, true), respBackendUUID)
		}()
		return &port.UpstreamResponse{Status: http.StatusOK, ContentType: "text/event-stream", Body: pr}, nil
	}

	defer resp.Body.Close()
	fullAnswer := ""
	respBackendUUID := ""
	var thinkingParts []string
	errMsg := ""
	err = pplxExtractContent(resp.Body, func(c pplxChunk) bool {
		if c.backendUUID != "" {
			respBackendUUID = c.backendUUID
		}
		if c.err != "" {
			errMsg = c.err
			return false
		}
		if c.thinking != "" {
			thinkingParts = append(thinkingParts, c.thinking)
			return true
		}
		if c.done {
			if c.answer != "" {
				fullAnswer = c.answer
			}
			return false
		}
		if c.answer != "" {
			fullAnswer = c.answer
		}
		return true
	})
	if err != nil {
		return pplxErrorResponse(http.StatusBadGateway, "Perplexity stream error: "+err.Error(), "upstream_error", ""), nil
	}
	if errMsg != "" {
		return pplxErrorResponse(http.StatusBadGateway, errMsg, "upstream_error", "PPLX_ERROR"), nil
	}

	fullAnswer = pplxCleanResponse(fullAnswer, true)
	pplxSessionStore(history, currentMsg, fullAnswer, respBackendUUID)

	msg := map[string]any{"role": "assistant", "content": fullAnswer}
	if len(thinkingParts) > 0 {
		msg["reasoning_content"] = strings.Join(thinkingParts, "\n")
	}
	promptTokens := (pplxLen(currentMsg) + 3) / 4
	completionTokens := (pplxLen(fullAnswer) + 3) / 4

	return jsonResult(map[string]any{
		"id": cid, "object": "chat.completion", "created": created, "model": model,
		"system_fingerprint": nil,
		"choices": []any{map[string]any{
			"index": 0, "message": msg, "finish_reason": "stop", "logprobs": nil,
		}},
		"usage": map[string]any{
			"prompt_tokens": promptTokens, "completion_tokens": completionTokens,
			"total_tokens": promptTokens + completionTokens,
		},
	})
}
