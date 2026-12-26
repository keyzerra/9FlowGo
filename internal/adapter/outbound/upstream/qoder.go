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
	"slices"
	"strings"
	"time"

	builtin "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// Port of 9router open-sse/executors/qoder.js: OpenAI chat requests wrapped
// in Qoder's agent envelope, encoded, COSY-signed, and held open while the
// model is queued.

func init() { customExecutors[catalog.ExecutorQoder] = (*HTTPExecutor).executeQoder }

// qoderSleep waits d unless ctx ends first; tests replace it.
var qoderSleep = func(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func qoderError(status int, msg string, code any) *port.UpstreamResponse {
	e := map[string]any{"message": msg}
	if code != nil {
		e["code"] = code
	}
	return &port.UpstreamResponse{Status: status, ContentType: "application/json",
		Body: io.NopCloser(bytes.NewReader(marshalRaw(map[string]any{"error": e})))}
}

func (e *HTTPExecutor) executeQoder(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	if call.Action == port.ActionListModels {
		return e.qoderListModels(ctx, call)
	}
	var body map[string]any
	if json.Unmarshal(call.Body, &body) != nil || body == nil {
		return errorResponse(http.StatusBadRequest, "invalid request body"), nil
	}
	creds, err := e.qoderCredentials(ctx, call)
	switch {
	case err != nil:
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return qoderError(http.StatusUnauthorized, "qoder PAT exchange failed: "+err.Error(), nil), nil
	case creds.userID == "":
		return qoderError(http.StatusUnauthorized, "qoder credential is missing userId; reconnect the account", nil), nil
	case creds.token == "":
		return qoderError(http.StatusUnauthorized, "qoder credential is missing accessToken; reconnect the account", nil), nil
	}
	key := strings.TrimPrefix(call.Model, "qoder/")
	config := e.qoderCatalogOf(ctx, call, creds, false).config(key)
	if config == nil {
		config = e.qoderCatalogOf(ctx, call, creds, true).config(key)
	}
	if config == nil {
		config = builtin.QoderStaticModelConfig(key)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if config == nil {
		// A wrong model_config silently serves another model: refuse instead.
		return qoderError(http.StatusBadRequest, fmt.Sprintf("qoder: model_config for %q not yet known (run a model list fetch or check upstream connectivity)", key), nil), nil
	}
	up := &qoderUploader{cache: map[[32]byte]string{}, upload: func(ctx context.Context, data []byte, mime string) (string, error) {
		return e.qoderUpload(ctx, call, creds, data, mime)
	}}
	payload := qoderPayload(ctx, key, config, body, creds.userID, up, e.now())
	return e.sendQoder(ctx, call, creds.stable(), key, payload)
}

// qoderPayload is buildQoderRequestBody.
func qoderPayload(ctx context.Context, key string, config, body map[string]any, userID string, up *qoderUploader, now time.Time) map[string]any {
	incoming, _ := body["messages"].([]any)
	up.rewrite(ctx, incoming)
	messages, system := qoderMessages(incoming)
	tools, _ := body["tools"].([]any)
	if tools == nil {
		tools = []any{}
	}

	maxTokens := 32768.0
	if n, _ := qoderNum(config["max_output_tokens"]); n > 0 {
		maxTokens = n
	}
	for _, k := range []string{"max_tokens", "max_completion_tokens"} {
		if n, _ := body[k].(float64); n > 0 {
			maxTokens = min(maxTokens, n)
		}
	}
	last := ""
	for _, raw := range slices.Backward(messages) {
		if m := asMapAny(raw); m["role"] == "user" {
			last = qoderText(m["content"])
			break
		}
	}

	record := []string{"qoder-record", key}
	for _, raw := range messages {
		m := asMapAny(raw)
		if role, _ := m["role"].(string); role != "" {
			record = append(record, role)
		}
		switch c := m["content"].(type) {
		case string:
			if c != "" {
				record = append(record, c)
			}
		case []any:
			record = append(record, string(marshalRaw(c)))
		}
	}
	if body["tools"] != nil {
		record = append(record, string(marshalRaw(body["tools"])))
	}
	recordID := qoderHash(append(record, fmt.Sprintf("mt=%v", maxTokens))...)

	extra := map[string]any{
		"context":         []any{},
		"modelConfig":     map[string]any{"key": key, "is_reasoning": !isEmptyJS(config["is_reasoning"])},
		"originalContent": last,
	}
	params := map[string]any{"max_tokens": maxTokens}
	config["key"] = key
	if tier := qoderContextTier(config, system, messages, tools); tier > 0 {
		params["context_length"] = tier
		extra["ideModelConfigOverride"] = map[string]any{"max_input_tokens": tier}
		config["max_input_tokens"] = tier
	}
	return map[string]any{
		"request_id": copilotRequestID(), "request_set_id": recordID, "chat_record_id": recordID,
		"session_id": qoderHash("qoder-session", userID, key),
		"stream":     true, "chat_task": "FREE_INPUT", "is_reply": true, "is_retry": false, "source": 1, "version": "3",
		"session_type": "qodercli", "agent_id": "agent_common", "task_id": "common", "code_language": "", "chat_prompt": "",
		"image_urls": nil, "aliyun_user_type": "", "system": system, "messages": messages, "tools": tools, "parameters": params,
		"chat_context": map[string]any{"chatPrompt": "", "imageUrls": nil, "extra": extra, "features": []any{}, "text": last},
		"model_config": config,
		"business": map[string]any{"product": "cli", "version": "1.0.0", "type": "agent", "stage": "start",
			"id": copilotRequestID(), "name": qoderCut(last, 30), "begin_at": now.UnixMilli()},
	}
}

func qoderText(content any) string {
	list, ok := content.([]any)
	if !ok {
		return jsString(content)
	}
	var parts []string
	for _, b := range list {
		if s, ok := asMapAny(b)["text"].(string); ok {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n")
}

// qoderMessages hoists system messages, which Qoder rejects in the list, and
// flattens content without images to text.
func qoderMessages(in []any) (out []any, system string) {
	out = []any{}
	var systems []string
	for _, raw := range in {
		m := asMapAny(raw)
		if m == nil {
			continue
		}
		if m["role"] == "system" {
			if s := qoderText(m["content"]); s != "" {
				systems = append(systems, s)
			}
			continue
		}
		c := shallowCopy(m)
		c["content"] = qoderContent(m["content"])
		out = append(out, c)
	}
	return out, strings.Join(systems, "\n\n")
}

func qoderContent(content any) any {
	list, ok := content.([]any)
	if !ok {
		return jsString(content)
	}
	var blocks []any
	var texts []string
	text := func(s string) {
		if s == "" {
			return
		}
		if len(blocks) > 0 {
			blocks = append(blocks, qoderTextBlock(s))
		} else {
			texts = append(texts, s)
		}
	}
	for _, raw := range list {
		b := asMapAny(raw)
		u := ""
		if b["type"] == "image_url" {
			u = qoderImageURL(b)
		}
		source := asMapAny(b["source"])
		switch {
		case b == nil:
		case u != "":
			blocks = append(blocks, qoderImageBlock(u))
		case b["type"] == "image" && source != nil:
			if data, _ := source["data"].(string); source["type"] == "base64" && data != "" {
				u = "data:" + jsString(firstAny(source["media_type"], "image/png")) + ";base64," + data
			} else {
				u, _ = source["url"].(string)
			}
			if u != "" {
				blocks = append(blocks, qoderImageBlock(u))
			}
		case b["type"] == "file":
			f := asMapAny(b["file"])
			text(qoderStub(jsString(firstAny(f["filename"], f["name"], "file")), "", 0, qoderDocsNote))
		case b["type"] == "document":
			text(qoderStub(jsString(firstAny(b["title"], "document")), "", 0, qoderDocsNote))
		default:
			s, _ := b["text"].(string)
			text(s)
		}
	}
	if len(blocks) == 0 {
		return strings.Join(texts, "\n")
	}
	if len(texts) > 0 {
		blocks = append([]any{qoderTextBlock(strings.Join(texts, "\n"))}, blocks...)
	}
	return blocks
}

// qoderPost sends one freshly signed attempt: a reused signature is refused.
func (e *HTTPExecutor) qoderPost(ctx context.Context, call port.UpstreamCall, creds qoderCreds, key string, payload map[string]any) (*http.Response, error) {
	body := qoderEncode(marshalRaw(payload))
	u := creds.base() + qoderChatPath + "?FetchKeys=llm_model_result&AgentId=agent_common&Encode=1"
	ctx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err == nil {
		err = qoderSign(req.Header, body, body, u, creds, e.now())
	}
	if err != nil {
		cancel()
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("X-Model-Key", key)
	req.Header.Set("X-Model-Source", jsString(firstAny(asMapAny(payload["model_config"])["source"], "system")))
	if call.Proxy != nil {
		// Falling back to a direct connection would replay the signature.
		route := *call.Proxy
		route.NoReplay = true
		call.Proxy = &route
	}
	timer := time.AfterFunc(120*time.Second, cancel)
	resp, err := e.send(ctx, call, req)
	inTime := timer.Stop()
	if err != nil {
		cancel()
		if !inTime {
			err = errors.New("fetch connect timeout")
		}
		return nil, err
	}
	resp.Body = &cancelBody{ReadCloser: resp.Body, cancel: cancel}
	return resp, nil
}

// qoderQueueStatus polls the queue without taking a slot; nil when the
// endpoint is unusable.
func (e *HTTPExecutor) qoderQueueStatus(ctx context.Context, call port.UpstreamCall, creds qoderCreds, key string, q *qoderQueue, payload map[string]any) *qoderQueue {
	u := qoderQueueURL(creds.base(), jsString(payload["request_set_id"]), firstNonEmpty(q.modelKey, key), q.queueType)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil || qoderSign(req.Header, nil, nil, u, creds, e.now()) != nil {
		return nil
	}
	req.Header.Set("Accept", "application/json")
	// fetch() joins the poll's request id with the signature's.
	req.Header.Set("X-Request-Id", jsString(payload["request_id"])+", "+req.Header.Get("X-Request-Id"))
	req.Header.Set("X-Session-Id", jsString(payload["session_id"]))
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return nil
	}
	return parseQoderQueueStatus(string(b))
}

func (e *HTTPExecutor) sendQoder(ctx context.Context, call port.UpstreamCall, creds qoderCreds, key string, payload map[string]any) (*port.UpstreamResponse, error) {
	budget := time.Duration(envInt("QODER_MODEL_QUEUE_MAX_WAIT_MS", 600_000)) * time.Millisecond
	started := e.now()
	polling, readyReplayUsed := true, false
	for {
		resp, err := e.qoderPost(ctx, call, creds, key, payload)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode/100 != 2 {
			return upstreamResponse(resp), nil
		}
		r := bufio.NewReader(resp.Body)
		peek := peekQoder(r)
		if !peek.failed {
			out := upstreamResponse(resp)
			out.ContentType = "text/event-stream"
			out.Body = qoderStream(bufio.NewReader(io.MultiReader(strings.NewReader(peek.consumed), r)), resp.Body, call.Provider.ID+"/"+key)
			return out, nil
		}
		resp.Body.Close()
		q := parseQoderQueue(peek.message)
		if q == nil {
			status := http.StatusBadGateway
			if qoderBillingBlock(peek.message) {
				status = http.StatusForbidden
			} else if peek.status >= 400 && peek.status <= 599 {
				status = peek.status
			}
			return qoderError(status, peek.message, peek.status), nil
		}
		if waited := e.now().Sub(started); waited >= budget {
			return qoderError(http.StatusServiceUnavailable, fmt.Sprintf("qoder model %q is still queued after %.0fs (queueType=%s); retry shortly",
				key, waited.Seconds(), firstNonEmpty(q.queueType, "?")), "qoder_model_queued"), nil
		}
		delay := q.delay(false)
		if polling {
			st := e.qoderQueueStatus(ctx, call, creds, key, q, payload)
			switch {
			case st == nil:
				polling = false // timed replays from here on
			case *st.queued:
				delay = st.delay(true)
			case readyReplayUsed:
				polling = false // it said ready before and was wrong
			default:
				readyReplayUsed, delay = true, 0
			}
		}
		if err := qoderSleep(ctx, delay); err != nil {
			return nil, err
		}
	}
}
