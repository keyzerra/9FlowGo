package upstream

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	builtin "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// Port of 9router executors/codebuddy-cn.js, codebuddy-intl.js,
// utils/codebuddyStream.js and services/codebuddyModels.js.
//
// SECURITY: like the original, a system prompt that names a third-party
// coding agent (on CN also any prompt over 2000 characters) is replaced by a
// neutral one, because Tencent's filter rejects it. Instructions the client
// put there, safety rules included, do not reach the model.

const codeBuddyNeutral = "You are a helpful AI assistant that helps with software engineering tasks."

var (
	codeBuddyAgent = regexp.MustCompile(`(?i)you are claude code|claude.?code.+official.+cli|anthropic.+official.+cli|anxthxropic.+official.+cli|you are (?:cursor|windsurf|cline|aider|continue|copilot|cody)|you are an? (?:ai )?(?:coding |code )?agent|cc_entrypoint\s*=\s*(?:cli|vscode|jetbrains|gui)|claude.?code.+issues|give feedback.+claude.?code|you are .{0,30}(?:powerful )?ai agent|orchestration capabilities|OhMyOpenCode|<agent-identity>|<Role>|<Behavior_Instructions>`)
	codeBuddyLimit = regexp.MustCompile(`(?i)超出频率限制|frequency limit|限额`)
	codeBuddyReset = regexp.MustCompile(`(?i)(\d{4}-\d{2}-\d{2})\s+(\d{2}:\d{2}:\d{2})(?:\s*UTC\+?([0-9:]+))?`)

	codeBuddyWarming sync.Map // provider → refresh in flight
)

func init() { customExecutors[catalog.ExecutorCodeBuddy] = (*HTTPExecutor).executeCodeBuddy }

func codeBuddyConfigURL(call port.UpstreamCall) string {
	return strings.TrimSuffix(call.Provider.BaseURL, "/v2/chat/completions") + "/v3/config"
}

func (e *HTTPExecutor) executeCodeBuddy(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	if call.Action == port.ActionListModels {
		return e.codeBuddyModels(ctx, call)
	}
	var body map[string]any
	if json.Unmarshal(call.Body, &body) != nil || body == nil {
		return errorResponse(http.StatusBadRequest, "invalid request body"), nil
	}
	e.warmCodeBuddy(call)
	raw, err := json.Marshal(codeBuddyRequest(call.Provider.ID, call.Model, body))
	if err != nil {
		return nil, err
	}
	resp, err := e.sendWithRetry(ctx, call, defaultRetry, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, call.Provider.BaseURL, bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		codeBuddyHeaders(req, call)
		req.Header.Set("Content-Type", "application/json")
		if call.Stream {
			req.Header.Set("Accept", "text/event-stream")
		}
		// The channel check rejects requests without these ids (400 / 11128).
		id := copilotRequestID()
		req.Header.Set("X-Request-ID", id)
		req.Header.Set("X-Conversation-ID", copilotRequestID())
		req.Header.Set("X-Conversation-Request-ID", id)
		req.Header.Set("X-Conversation-Message-ID", id)
		return req, nil
	})
	if err != nil {
		return nil, err
	}
	out := upstreamResponse(resp)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return codeBuddyLimitError(out), nil
	}
	if strings.Contains(out.ContentType, "text/event-stream") {
		out.Body = codeBuddyStream(resp.Body, call.Provider.ID == builtin.CodeBuddyCN)
	}
	return out, nil
}

func codeBuddyHeaders(req *http.Request, call port.UpstreamCall) {
	for k, v := range call.Provider.Headers {
		req.Header.Set(k, v)
	}
	if call.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+call.Secret)
	}
}

func codeBuddyText(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		parts := make([]string, len(c))
		for i, b := range c {
			parts[i], _ = asMapAny(b)["text"].(string)
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// codeBuddyRequest mirrors both transformRequest functions.
func codeBuddyRequest(provider, model string, body map[string]any) map[string]any {
	out := shallowCopy(body)
	StripUnsupportedParams(provider, model, out)
	out["stream"] = true
	if m := agThinkingSuffix.ReplaceAllString(jsString(out["model"]), ""); m != "" {
		out["model"] = strings.TrimSpace(m)
	}
	codeBuddyEffort(provider, model, out)

	source, isList := out["messages"].([]any)
	if provider == builtin.CodeBuddyCN {
		if !isList {
			return out
		}
		messages := make([]any, len(source))
		for i, raw := range source {
			messages[i] = raw
			m := asMapAny(raw)
			if m["role"] != "system" {
				continue
			}
			text := codeBuddyText(m["content"])
			if len(utf16.Encode([]rune(text))) <= 2000 && !codeBuddyAgent.MatchString(text) {
				continue
			}
			c := shallowCopy(m)
			if _, ok := m["content"].(string); ok {
				c["content"] = codeBuddyNeutral
			} else {
				c["content"] = []any{map[string]any{"type": "text", "text": codeBuddyNeutral}}
			}
			messages[i] = c
		}
		out["messages"] = messages
		return out
	}

	// The international gateway wants one leading system prompt and user
	// content as typed blocks (else 11101 invalid request).
	var prompts []string
	rest := []any{}
	for _, raw := range source {
		m := asMapAny(raw)
		if m == nil {
			continue
		}
		if m["role"] == "system" || m["role"] == "developer" {
			text := codeBuddyText(m["content"])
			if codeBuddyAgent.MatchString(text) {
				text = codeBuddyNeutral
			}
			if text != "" {
				prompts = append(prompts, text)
			}
			continue
		}
		c := shallowCopy(m)
		if s, ok := m["content"].(string); ok && m["role"] == "user" {
			c["content"] = []any{map[string]any{"type": "text", "text": s}}
		}
		rest = append(rest, c)
	}
	system := strings.Join(prompts, "\n\n")
	if system == "" {
		system = "You are CodeBuddy Code."
	}
	out["messages"] = append([]any{map[string]any{"role": "system", "content": system}}, rest...)
	return out
}

// codeBuddyEffort applies the model's thinking metadata (applyThinking with
// the openai format) and the executor's reasoning_summary rule.
func codeBuddyEffort(provider, model string, body map[string]any) {
	info, known := builtin.CodeBuddyModelInfo(provider, model)
	effort, _ := body["reasoning_effort"].(string)
	effort = strings.ToLower(effort)
	switch {
	case known && !info.Reasoning:
		effort = ""
	case effort == "none" || effort == "off":
		effort = ""
		if known && !info.CanDisableThinking {
			effort = "minimal"
		}
	case effort == "ultra" || effort == "max":
		if !slices.Contains(info.Levels, effort) {
			if effort == "ultra" && slices.Contains(info.Levels, "max") {
				effort = "max"
			} else {
				effort = "xhigh"
			}
		}
	}
	delete(body, "reasoning_effort")
	delete(body, "reasoning")
	delete(body, "thinking")
	if effort != "" {
		body["reasoning_effort"], body["reasoning_summary"] = effort, "auto"
	}
}

// codeBuddyLimitError mirrors parseError: a frequency limit comes with an
// arbitrary status and names its reset time in the message.
func codeBuddyLimitError(resp *port.UpstreamResponse) *port.UpstreamResponse {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(b))
	var v map[string]any
	if json.Unmarshal(b, &v) != nil {
		return resp
	}
	msg := jsString(firstAny(v["msg"], v["message"], asMapAny(v["error"])["message"]))
	if v["code"] != 6004.0 && !codeBuddyLimit.MatchString(msg) {
		return resp
	}
	out := errorResponse(http.StatusTooManyRequests, firstNonEmpty(msg, "CodeBuddy frequency limit (6004)"))
	if m := codeBuddyReset.FindStringSubmatch(msg); m != nil {
		zone := m[3]
		switch {
		case zone == "":
			zone = "08:00"
		case !strings.Contains(zone, ":"):
			if len(zone) == 1 {
				zone = "0" + zone
			}
			zone += ":00"
		}
		out.ResetsAt, _ = time.Parse(time.RFC3339, m[1]+"T"+m[2]+"+"+zone)
	}
	return out
}

// codeBuddyStream drops the empty tool_calls arrays the gateway puts in every
// delta. On CN it also blanks finish_reason "" to null and adds the final
// chunk of choices that never got a finish_reason (normalizeCodeBuddyStream).
func codeBuddyStream(upstream io.ReadCloser, finish bool) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() {
		defer upstream.Close()
		var (
			order          []any // open choice indexes, oldest first
			open           = map[any]bool{}
			finished       = map[any]bool{}
			last, usage    map[string]any
			failed, closed bool
		)
		line := func(l string) string {
			text := strings.TrimSpace(l)
			if text == "event: error" {
				failed = true
			}
			data, ok := strings.CutPrefix(text, "data:")
			if !ok {
				return l
			}
			if data = strings.TrimSpace(data); data == "[DONE]" {
				closed = true
				if !finish || failed || len(order) == 0 {
					return "data: [DONE]\n\n"
				}
				choices := make([]any, len(order))
				for i, idx := range order {
					reason := "stop"
					if open[idx] {
						reason = "tool_calls"
					}
					choices[i] = map[string]any{"index": idx, "delta": map[string]any{}, "finish_reason": reason}
				}
				end := map[string]any{"object": "chat.completion.chunk", "choices": choices}
				for _, k := range []string{"id", "model", "created"} {
					if v, ok := last[k]; ok {
						end[k] = v
					}
				}
				if usage != nil {
					end["usage"] = usage
				}
				b, _ := json.Marshal(end)
				return "data: " + string(b) + "\n\ndata: [DONE]\n\n"
			}
			var chunk map[string]any
			if json.Unmarshal([]byte(data), &chunk) != nil {
				return l
			}
			if !isEmptyJS(chunk["error"]) || chunk["type"] == "error" {
				failed = true
			}
			if u := asMapAny(chunk["usage"]); u != nil {
				usage = u
			}
			changed := false
			for i, raw := range tsSlice(chunk["choices"]) {
				c := asMapAny(raw)
				if c == nil {
					continue
				}
				delta := asMapAny(c["delta"])
				calls, has := delta["tool_calls"].([]any)
				if has && len(calls) == 0 {
					delete(delta, "tool_calls")
					changed = true
				}
				if finish && c["finish_reason"] == "" {
					c["finish_reason"] = nil
					changed = true
				}
				idx := c["index"]
				if idx == nil {
					idx = float64(i)
				}
				if !isEmptyJS(c["finish_reason"]) {
					finished[idx] = true
					delete(open, idx)
					order = slices.DeleteFunc(order, func(o any) bool { return o == idx })
				} else if delta != nil && !finished[idx] {
					if _, seen := open[idx]; !seen {
						order = append(order, idx)
					}
					open[idx] = open[idx] || len(calls) > 0
					last = chunk
				}
			}
			if !changed {
				return l
			}
			b, _ := json.Marshal(chunk)
			return "data: " + string(b) + "\n"
		}
		in := bufio.NewReaderSize(upstream, 64<<10)
		for {
			l, rerr := in.ReadString('\n')
			if l != "" && !closed {
				if rerr == io.EOF {
					l += "\n"
				}
				if _, err := io.WriteString(pw, line(l)); err != nil {
					return
				}
			}
			if rerr != nil {
				if rerr == io.EOF {
					rerr = nil
				}
				pw.CloseWithError(rerr)
				return
			}
		}
	}()
	return pr
}

// fetchCodeBuddyConfig reads /v3/config and stores the live metadata. The
// gateway has already refreshed an expired token.
func (e *HTTPExecutor) fetchCodeBuddyConfig(ctx context.Context, call port.UpstreamCall) ([]catalog.Model, int, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, codeBuddyConfigURL(call), nil)
	if err != nil {
		return nil, 0, err
	}
	codeBuddyHeaders(req, call)
	req.Header.Set("Accept", "application/json")
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, resp.StatusCode, nil
	}
	var v struct {
		Models []json.RawMessage `json:"models"`
		Data   *struct {
			Models []json.RawMessage `json:"models"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&v); err != nil {
		return nil, 0, err
	}
	list := v.Models
	if v.Data != nil {
		list = v.Data.Models
	}
	var raws []builtin.CodeBuddyRaw
	for _, m := range list {
		var r builtin.CodeBuddyRaw
		if json.Unmarshal(m, &r) == nil {
			raws = append(raws, r)
		}
	}
	return builtin.SetCodeBuddyCatalog(call.Provider.ID, raws, e.now()), resp.StatusCode, nil
}

func (e *HTTPExecutor) codeBuddyModels(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	models, status, err := e.fetchCodeBuddyConfig(ctx, call)
	if err != nil || len(models) == 0 {
		if status < 400 {
			status = http.StatusBadGateway
		}
		return errorResponse(status, "Failed to fetch CodeBuddy models."), nil
	}
	out := make([]any, len(models))
	for i, m := range models {
		out[i] = map[string]any{"id": m.ID, "name": m.Name}
	}
	return jsonResult(map[string]any{"data": out})
}

// warmCodeBuddy refreshes aged model metadata in the background, with the
// account that is serving a chat.
func (e *HTTPExecutor) warmCodeBuddy(call port.UpstreamCall) {
	id := call.Provider.ID
	if call.Secret == "" || !builtin.CodeBuddyStale(id, e.now()) {
		return
	}
	last, _ := codeBuddyWarming.Load(id)
	if t, ok := last.(time.Time); ok && e.now().Sub(t) < builtin.CodeBuddyRefresh {
		return
	}
	codeBuddyWarming.Store(id, e.now())
	go func() {
		ctx := context.WithValue(context.Background(), clientKey{}, e.Client)
		if _, status, err := e.fetchCodeBuddyConfig(ctx, call); err != nil || status >= 400 {
			slog.Debug("codebuddy model metadata refresh failed", "provider", id, "status", status)
		}
	}()
}
