package upstream

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// Port of 9router open-sse/executors/trae.js — Trae SOLO remote agent API:
// POST {base}/chat_sessions, then GET .../events (SSE of plan_item thoughts).

const traeUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/149.0.0.0 Safari/537.36"

func init() { customExecutors[catalog.ExecutorTrae] = (*HTTPExecutor).executeTrae }

func traeStreamTimeout() time.Duration {
	if v, err := strconv.Atoi(os.Getenv("TRAE_STREAM_TIMEOUT_MS")); err == nil && v > 0 {
		return time.Duration(v) * time.Millisecond
	}
	return 300 * time.Second
}

func jsString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// traeFlattenQuery mirrors flattenQuery: one JSON-encoded text block.
func traeFlattenQuery(messages []any) string {
	var parts []string
	for _, x := range messages {
		m, _ := x.(map[string]any)
		content := ""
		switch c := m["content"].(type) {
		case string:
			content = c
		case []any:
			var b strings.Builder
			for _, p := range c {
				switch pp := p.(type) {
				case string:
					b.WriteString(pp)
				case map[string]any:
					b.WriteString(jsString(pp["text"]))
				}
			}
			content = b.String()
		}
		switch m["role"] {
		case "system":
			parts = append(parts, "[System]\n"+content)
		case "assistant":
			parts = append(parts, "[Assistant]\n"+content)
		default:
			parts = append(parts, content)
		}
	}
	b, _ := json.Marshal([]any{map[string]any{"type": "text", "data": map[string]any{"content": strings.Join(parts, "\n\n")}}})
	return string(b)
}

func psdOr(p map[string]any, key, def string) string {
	if s, _ := p[key].(string); s != "" {
		return s
	}
	return def
}

// traeResolveMode mirrors resolveMode.
func traeResolveMode(model string) (mode, strategy, modelName string) {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "work" || m == "auto-work" || m == "solo-work" {
		return "work", "auto", ""
	}
	if m == "" || m == "auto" {
		return "code", "auto", ""
	}
	return "code", "manual", model
}

// traeCommonParams mirrors commonParams (a JSON string inside initial_message).
func traeCommonParams(p map[string]any, mode string) string {
	region := psdOr(p, "region", "US-East")
	cp := map[string]any{
		"language": "en-us", "app_language": psdOr(p, "appLanguage", "en"), "quality": "stable",
		"app_version": psdOr(p, "appVersion", "1.0.0.1229"), "web_id": psdOr(p, "webId", ""),
		"user_identity": psdOr(p, "userIdentity", "Free"), "is_freshman": "0",
		"biz_user_id": psdOr(p, "bizUserId", ""), "user_unique_id": psdOr(p, "userUniqueId", ""),
		"scope": psdOr(p, "scope", "marscode-us"), "tenant": psdOr(p, "tenant", "marscode"),
		"region": region, "aiRegion": psdOr(p, "aiRegion", region),
		"is_privacy_mode": 0, "privacy_mode": "off", "solo_chat_mode": mode,
	}
	b, _ := json.Marshal(cp)
	return string(b)
}

func traeHeaders(h http.Header, token string, p map[string]any, stream bool) {
	h.Set("Authorization", "Cloud-IDE-JWT "+token)
	h.Set("Content-Type", "application/json")
	h.Set("X-Trae-Client-Type", "web")
	h.Set("X-Preferenced-Language", psdOr(p, "appLanguage", "en"))
	h.Set("x-user-region", psdOr(p, "userRegion", "US"))
	h.Set("Referer", "https://solo.trae.ai/")
	h.Set("User-Agent", traeUA)
	if stream {
		h.Set("Accept", "text/event-stream")
	} else {
		h.Set("Accept", "application/json")
	}
}

type traeTurn struct {
	order    []string
	thoughts map[string]string
	sent     int
	usage    map[string]any
	errEvent map[string]any
}

// render mirrors renderNewText: cumulative thoughts per plan item, longest wins.
func (t *traeTurn) render(data map[string]any) string {
	pid := jsString(data["id"])
	if pid == "" || data["id"] == nil {
		return ""
	}
	if _, ok := t.thoughts[pid]; !ok {
		t.order = append(t.order, pid)
	}
	th, _ := data["thought"].(string)
	if len(th) >= len(t.thoughts[pid]) {
		t.thoughts[pid] = th
	}
	full := t.full()
	piece := ""
	if t.sent <= len(full) {
		piece = full[t.sent:]
	}
	t.sent = len(full)
	return piece
}

func (t *traeTurn) full() string {
	var b strings.Builder
	for _, id := range t.order {
		b.WriteString(t.thoughts[id])
	}
	return b.String()
}

func (t *traeTurn) usageObject() map[string]any {
	n := func(k string) any {
		if v, ok := t.usage[k].(float64); ok && v != 0 {
			return v
		}
		return 0
	}
	return map[string]any{"prompt_tokens": n("prompt_tokens"), "completion_tokens": n("completion_tokens"), "total_tokens": n("total_tokens")}
}

func traeAPIError(status int, msg string) *port.UpstreamResponse {
	b, _ := json.Marshal(map[string]any{"error": map[string]any{"message": msg, "type": "api_error", "code": ""}})
	return &port.UpstreamResponse{Status: status, ContentType: "application/json", Body: io.NopCloser(bytes.NewReader(b))}
}

func (e *HTTPExecutor) executeTrae(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	base := strings.TrimRight(call.Provider.BaseURL, "/")
	if base == "" {
		base = "https://core-normal.trae.ai/api/remote/v1"
	}
	var body map[string]any
	if err := json.Unmarshal(call.Body, &body); err != nil {
		return errorResponse(http.StatusBadRequest, "invalid request body"), nil
	}
	p := psd(call)
	msgs, _ := body["messages"].([]any)
	query := traeFlattenQuery(msgs)
	responseID := fmt.Sprintf("chatcmpl-trae-%d", time.Now().UnixMilli())
	created := time.Now().Unix()
	model := call.Model

	mode, strategy, modelName := traeResolveMode(model)
	create := map[string]any{
		"mode": mode, "environment_id": "default",
		"initial_message": map[string]any{
			"chat_session_id": "", "content": []any{}, "query": query, "model_name": modelName,
			"agent_type": "solo_agent_remote", "model_selection_strategy": strategy,
			"common_params": traeCommonParams(p, mode),
		},
		"env": "remote", "auto_create_project": false, "origin": "web",
	}
	raw, _ := json.Marshal(create)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/chat_sessions", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	traeHeaders(req.Header, call.Secret, p, call.Stream)
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return traeAPIError(http.StatusBadGateway, err.Error()), nil
	}
	text, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return traeAPIError(http.StatusBadGateway, fmt.Sprintf("[%d] %s", resp.StatusCode, text)), nil
	}
	var cs struct {
		Code *float64 `json:"code"`
		Data struct {
			ChatSessionID string `json:"chat_session_id"`
			MessageID     string `json:"message_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(text, &cs); err != nil {
		return traeAPIError(http.StatusBadGateway, err.Error()), nil
	}
	if cs.Code == nil || *cs.Code != 0 {
		return traeAPIError(http.StatusBadGateway, "Trae create_session: "+string(text)), nil
	}

	turn := &traeTurn{thoughts: map[string]string{}}
	events := func(ctx context.Context, onEvent func(ev string, data map[string]any) bool) error {
		ctx, cancel := context.WithTimeoutCause(ctx, traeStreamTimeout(), errors.New("trae stream timeout"))
		defer cancel()
		u := fmt.Sprintf("%s/chat_sessions/%s/events?reply_to_message_id=%s", base, cs.Data.ChatSessionID, url.QueryEscape(cs.Data.MessageID))
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return err
		}
		traeHeaders(req.Header, call.Secret, p, call.Stream)
		resp, err := e.send(ctx, call, req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			return fmt.Errorf("[%d] events stream failed", resp.StatusCode)
		}
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 64<<10), 16<<20)
		ev := ""
		for sc.Scan() {
			line := strings.TrimSuffix(sc.Text(), "\r")
			switch {
			case strings.HasPrefix(line, "event:"):
				ev = strings.TrimSpace(line[6:])
			case strings.HasPrefix(line, "data:"):
				payload := strings.TrimSpace(line[5:])
				var data map[string]any
				if json.Unmarshal([]byte(payload), &data) != nil || data == nil {
					data = map[string]any{"_raw": payload}
				}
				if onEvent(ev, data) {
					return nil
				}
			case line == "":
				ev = ""
			}
		}
		return sc.Err()
	}
	handle := func(emit func(string)) func(string, map[string]any) bool {
		return func(ev string, data map[string]any) bool {
			if ev == "error" {
				turn.errEvent = data
				return true
			}
			if ev == "token_usage" {
				turn.usage = data
			}
			if ev == "plan_item" {
				if piece := turn.render(data); piece != "" && emit != nil {
					emit(piece)
				}
			}
			return ev == "done"
		}
	}
	errText := func() string {
		return fmt.Sprintf("trae %s: %s", jsString(turn.errEvent["code"]), jsString(turn.errEvent["message"]))
	}

	if !call.Stream {
		if err := events(ctx, handle(nil)); err != nil {
			return traeAPIError(http.StatusBadGateway, err.Error()), nil
		}
		if turn.errEvent != nil {
			return traeAPIError(http.StatusBadGateway, errText()), nil
		}
		out := map[string]any{"id": responseID, "object": "chat.completion", "created": created, "model": model,
			"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": turn.full()}, "finish_reason": "stop"}}}
		if turn.usage != nil {
			out["usage"] = turn.usageObject()
		}
		return jsonResult(out)
	}

	pr, pw := io.Pipe()
	go func() {
		chunk := func(choices []any, extra map[string]any) {
			c := map[string]any{"id": responseID, "object": "chat.completion.chunk", "created": created, "model": model, "choices": choices}
			for k, v := range extra {
				c[k] = v
			}
			b, _ := json.Marshal(c)
			pw.Write(append(append([]byte("data: "), b...), '\n', '\n'))
		}
		chunk([]any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant"}, "finish_reason": nil}}, nil)
		err := events(ctx, handle(func(piece string) {
			chunk([]any{map[string]any{"index": 0, "delta": map[string]any{"content": piece}, "finish_reason": nil}}, nil)
		}))
		if err != nil {
			pw.CloseWithError(err)
			return
		}
		if turn.errEvent != nil {
			chunk([]any{}, map[string]any{"error": map[string]any{"message": errText(), "type": "api_error"}})
		} else {
			chunk([]any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}, nil)
			if turn.usage != nil {
				chunk([]any{}, map[string]any{"usage": turn.usageObject()})
			}
		}
		pw.Write([]byte("data: [DONE]\n\n"))
		pw.Close()
	}()
	return &port.UpstreamResponse{Status: http.StatusOK, ContentType: "text/event-stream", Body: pr}, nil
}
