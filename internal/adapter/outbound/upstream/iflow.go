package upstream

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// Port of 9router open-sse/executors/iflow.js (HMAC-SHA256 signed requests).

func init() { customExecutors[catalog.ExecutorIFlow] = (*HTTPExecutor).executeIFlow }

// iflowSignature mirrors createIFlowSignature.
func iflowSignature(userAgent, sessionID string, timestamp int64, apiKey string) string {
	if apiKey == "" {
		return ""
	}
	m := hmac.New(sha256.New, []byte(apiKey))
	m.Write([]byte(userAgent + ":" + sessionID + ":" + strconv.FormatInt(timestamp, 10)))
	return hex.EncodeToString(m.Sum(nil))
}

func (e *HTTPExecutor) executeIFlow(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	body := call.Body
	if call.Stream {
		var m map[string]any
		if json.Unmarshal(body, &m) == nil && m["messages"] != nil && m["stream_options"] == nil {
			m["stream_options"] = map[string]any{"include_usage": true}
			if b, err := json.Marshal(m); err == nil {
				body = b
			}
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, call.Provider.BaseURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	sessionID := "session-" + copilotRequestID()
	ts := e.now().UnixMilli()
	ua := call.Provider.Headers["User-Agent"]
	if ua == "" {
		ua = "iFlow-Cli"
	}
	// apiKey (from the OAuth userinfo) is preferred, else the access token.
	apiKey := call.APIKey
	if apiKey == "" && !call.Bearer {
		apiKey = call.Secret
	}
	key := apiKey
	if key == "" {
		key = call.Secret
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range call.Provider.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("session-id", sessionID)
	req.Header.Set("x-iflow-timestamp", strconv.FormatInt(ts, 10))
	req.Header.Set("x-iflow-signature", iflowSignature(ua, sessionID, ts, key))
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	if call.Stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return nil, err
	}
	return upstreamResponse(resp), nil
}
