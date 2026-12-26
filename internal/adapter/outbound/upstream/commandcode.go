package upstream

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Port of 9router open-sse/executors/commandcode.js and
// services/commandcodeModels.js. The upstream always streams NDJSON and may
// answer 200 with an error event, so the start of the stream is inspected
// before the answer is passed on.

const (
	commandCodeRetries   = 2
	commandCodeModelsURL = "https://api.commandcode.ai/provider/v1/models?view=client"
	imagePrefetchTimeout = 15 * time.Second
)

// commandCodeRetryDelay is a variable for tests.
var commandCodeRetryDelay = time.Second

func init() {
	customExecutors[catalog.ExecutorCommandCode] = (*HTTPExecutor).executeCommandCode
}

func (e *HTTPExecutor) executeCommandCode(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	if call.Action == port.ActionListModels {
		return e.commandCodeModels(ctx, call, commandCodeModelsURL)
	}
	var body map[string]any
	if json.Unmarshal(call.Body, &body) != nil || body == nil {
		return errorResponse(http.StatusBadRequest, "invalid request body"), nil
	}
	inlineChatImages(ctx, body)
	client := call.ClientBody
	if client == nil {
		client = body
	}
	platform := runtime.GOOS
	if platform == "windows" {
		platform = "win32"
	}
	env := translator.CommandCodeEnv{
		ThreadID:   commandCodeSessionUUID(ResolveSessionID(call.ClientHeaders, client, call.ConnectionID, "", "commandcode")),
		WorkingDir: commandCodeWorkingDir, Date: e.now().UTC().Format(time.DateOnly), Platform: platform,
	}
	if call.SourceFormat == shared.FormatClaude {
		env.ClaudeClient = true
		if b, ok := asMapAny(client["thinking"])["budget_tokens"].(float64); ok {
			env.ThinkingBudget = int64(b)
		}
	}
	payload := body
	if asMapAny(body["params"]) == nil { // else already built (translator page)
		payload = translator.OpenAIToCommandCode(call.Model, body, env)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	for attempt := 0; ; attempt++ {
		resp, err := e.sendWithRetry(ctx, call, defaultRetry, func() (*http.Request, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, call.Provider.BaseURL, bytes.NewReader(raw))
			if err != nil {
				return nil, err
			}
			req.Header.Set("Content-Type", "application/json")
			for k, v := range call.Provider.Headers {
				req.Header.Set(k, v)
			}
			req.Header.Set("x-project-slug", commandCodeProjectSlug)
			req.Header.Set("x-session-id", env.ThreadID)
			if call.Secret != "" {
				req.Header.Set("Authorization", "Bearer "+call.Secret)
			}
			if call.Stream {
				req.Header.Set("Accept", "text/event-stream")
			}
			return req, nil
		})
		if err != nil {
			return nil, err
		}
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			return commandCodeHTTPError(resp), nil
		}
		out, err := commandCodeAnswer(resp, call.Model)
		if err != nil {
			return nil, err
		}
		if attempt < commandCodeRetries && slices.Contains([]int{502, 503, 504}, out.Status) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt+1) * commandCodeRetryDelay):
			}
			continue
		}
		return out, nil
	}
}

// inlineChatImages turns remote image URLs of a chat body into data URIs
// (prefetchRemoteImages); an image that cannot be fetched stays as it is.
func inlineChatImages(ctx context.Context, body map[string]any) {
	for _, m := range tsSlice(body["messages"]) {
		for _, p := range tsSlice(asMapAny(m)["content"]) {
			part := asMapAny(p)
			if part["type"] != "image_url" {
				continue
			}
			u, isString := part["image_url"].(string)
			if !isString {
				u, _ = asMapAny(part["image_url"])["url"].(string)
			}
			if uri := fetchImageDataURI(ctx, u, imagePrefetchTimeout); uri != "" {
				part["image_url"] = map[string]any{"url": uri}
			}
		}
	}
}

func commandCodeError(status int, msg, kind string) *port.UpstreamResponse {
	b, _ := json.Marshal(map[string]any{"error": map[string]any{"message": msg, "type": kind, "code": status}})
	return &port.UpstreamResponse{Status: status, ContentType: "application/json", Body: io.NopCloser(bytes.NewReader(b))}
}

// commandCodeHTTPError mirrors parseError: the body may name the real status.
func commandCodeHTTPError(resp *http.Response) *port.UpstreamResponse {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	var v map[string]any
	_ = json.Unmarshal(b, &v)
	inner := asMapAny(v["error"])
	if isEmptyJS(v["error"]) {
		inner = v
	}
	status := resp.StatusCode
	if n := statusOf(firstAny(inner["code"], inner["statusCode"])); n >= 400 && n <= 599 {
		status = n
	}
	msg := firstNonEmpty(jsString(inner["message"]), jsString(v["message"]), string(b), http.StatusText(resp.StatusCode))
	out := commandCodeError(status, msg, "upstream_error")
	out.RetryAfter = resp.Header.Get("Retry-After")
	return out
}

func statusOf(v any) int {
	switch n := v.(type) {
	case float64:
		if n == math.Trunc(n) {
			return int(n)
		}
	case string:
		i, _ := strconv.Atoi(strings.TrimSpace(n))
		return i
	}
	return 0
}

// commandCodeEventError mirrors parseCommandCodeError.
func commandCodeEventError(ev map[string]any) *port.UpstreamResponse {
	v := ev["error"]
	if v == nil {
		v = ev["message"]
	}
	status, kind, msg := 0, "server_error", ""
	switch x := v.(type) {
	case nil:
		msg = "unknown"
	case map[string]any:
		msg = firstNonEmpty(jsString(firstAny(x["message"], x["error"])), jsString(x))
		if status = statusOf(x["statusCode"]); status == 0 {
			status = statusOf(x["status"])
		}
		if t, _ := x["type"].(string); t != "" {
			kind = t
		}
	default:
		msg = jsString(v)
	}
	if n := statusOf(ev["statusCode"]); n != 0 {
		status = n
	}
	if status < 400 || status > 599 {
		status = http.StatusServiceUnavailable
		lower := strings.ToLower(msg)
		for _, r := range []struct {
			status int
			kind   string
			words  []string
		}{
			{429, "rate_limit_error", []string{"rate limit", "too many requests"}},
			{401, "authentication_error", []string{"unauthorized", "invalid api key", "authentication"}},
			{402, "billing_error", []string{"payment required", "billing"}},
			{403, "permission_error", []string{"quota", "forbidden", "permission"}},
			{404, "invalid_request_error", []string{"not found"}},
			{503, "server_error", []string{"unavailable", "overloaded", "server error"}},
		} {
			if slices.ContainsFunc(r.words, func(w string) bool { return strings.Contains(lower, w) }) {
				status, kind = r.status, r.kind
				break
			}
		}
	}
	return commandCodeError(status, "[CommandCode error: "+msg+"]", kind)
}

// commandCodeAnswer reads up to the first content event. An error before it
// becomes an HTTP error; otherwise the stream is replayed as OpenAI SSE.
func commandCodeAnswer(resp *http.Response, model string) (*port.UpstreamResponse, error) {
	r := bufio.NewReaderSize(resp.Body, 64<<10)
	var seen bytes.Buffer
	for {
		line, err := r.ReadString('\n')
		seen.WriteString(line)
		if err != nil && err != io.EOF {
			resp.Body.Close()
			return nil, err
		}
		text := strings.TrimSpace(line)
		ev := translator.CommandCodeEvent(text)
		if ev["type"] == "error" {
			resp.Body.Close()
			return commandCodeEventError(ev), nil
		}
		if err == io.EOF {
			break
		}
		if text == "" {
			continue
		}
		if data := strings.TrimSpace(strings.TrimPrefix(text, "data:")); data == "" || data == "[DONE]" {
			break
		}
		kind, _ := ev["type"].(string)
		if slices.Contains([]string{"text-delta", "reasoning-delta", "tool-input-start", "tool-call", "finish", "finish-step"}, kind) {
			break
		}
	}
	pr, pw := io.Pipe()
	go func() {
		defer resp.Body.Close()
		st := &translator.CommandCodeStream{Model: model}
		in := bufio.NewReaderSize(io.MultiReader(&seen, r), 64<<10)
		for {
			line, rerr := in.ReadString('\n')
			out, err := st.Line(line)
			if err == nil && len(out) > 0 {
				_, err = pw.Write(out)
			}
			if err == nil && rerr != nil && rerr != io.EOF {
				err = rerr
			}
			if err != nil {
				pw.CloseWithError(err)
				return
			}
			if rerr == io.EOF {
				_, _ = pw.Write([]byte("data: [DONE]\n\n"))
				pw.Close()
				return
			}
		}
	}()
	return &port.UpstreamResponse{Status: resp.StatusCode, ContentType: "text/event-stream", Body: pr}, nil
}

// commandCodeModels reads the public catalog the official CLI polls. On an
// error the gateway lists the static models.
func (e *HTTPExecutor) commandCodeModels(ctx context.Context, call port.UpstreamCall, endpoint string) (*port.UpstreamResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range call.Provider.Headers {
		req.Header.Set(k, v)
	}
	var data struct {
		Data []map[string]any `json:"data"`
	}
	out := []any{}
	if resp, err := e.send(ctx, call, req); err == nil {
		defer resp.Body.Close()
		if resp.StatusCode/100 == 2 {
			_ = json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&data)
		}
	}
	for _, m := range data.Data {
		id := jsString(m["id"])
		if id == "" || !isEmptyJS(m["hidden"]) {
			continue
		}
		display := asMapAny(m["display"])
		row := map[string]any{"id": id, "name": firstNonEmpty(jsString(display["label"]), jsString(m["name"]), id),
			"isVL": slices.Contains(tsSlice(m["inputModalities"]), any("image")), "isReasoning": len(tsSlice(m["reasoningEfforts"])) > 0}
		for k, v := range map[string]any{"description": display["description"], "context_length": m["context_length"], "maxOutputTokens": m["maxOutputTokens"]} {
			if v != nil {
				row[k] = v
			}
		}
		out = append(out, row)
	}
	if len(out) == 0 {
		return errorResponse(http.StatusBadGateway, "CommandCode model catalog is unavailable"), nil
	}
	return jsonResult(map[string]any{"data": out})
}
