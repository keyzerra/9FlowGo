package upstream

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"runtime"
	"strconv"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// Port of 9router open-sse/executors/gemini-cli.js (Cloud Code Assist,
// format "gemini-cli": the Gemini payload wrapped in {project, model, request}
// and every reply wrapped in {response}).

const (
	geminiCLIVersion   = "0.34.0"
	geminiCLIAPIClient = "google-genai-sdk/1.41.0 gl-node/v22.19.0"
)

func init() { customExecutors[catalog.ExecutorGeminiCLI] = (*HTTPExecutor).executeGeminiCLI }

// geminiCLIArch maps GOARCH to the Node arch names Gemini CLI reports.
func geminiCLIArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x64"
	case "386":
		return "x86"
	}
	return runtime.GOARCH
}

func geminiCLIPlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// geminiCLIUserAgent mirrors geminiCLIUserAgent in config/appConstants.js.
func geminiCLIUserAgent(model string) string {
	if model == "" {
		model = "unknown"
	}
	return fmt.Sprintf("GeminiCLI/%s/%s (%s; %s; terminal)", geminiCLIVersion, model, geminiCLIPlatform(), geminiCLIArch())
}

// wrapCloudCode mirrors transformRequest: {project, model, request: body},
// unless the body is already wrapped.
func wrapCloudCode(body map[string]any, model, project string) map[string]any {
	if _, ok := body["request"].(map[string]any); ok { // already wrapped (translator page)
		body["model"] = model
		return body
	}
	if project == "" {
		project, _ = body["project"].(string)
	}
	var p any
	if project != "" {
		p = project
	}
	return map[string]any{"project": p, "model": model, "request": body}
}

func (e *HTTPExecutor) executeGeminiCLI(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	var body map[string]any
	if err := json.Unmarshal(call.Body, &body); err != nil {
		return errorResponse(http.StatusBadRequest, "invalid request body"), nil
	}
	delete(body, "model")
	delete(body, "stream")
	wrapped := wrapCloudCode(body, call.Model, e.cloudCodeProject(ctx, call))
	// Google's own client identifies every request this way.
	if wrapped["userAgent"] == nil {
		wrapped["userAgent"], wrapped["requestId"] = "gemini-cli", "agent-"+randomUUID()
	}
	if inner, ok := wrapped["request"].(map[string]any); ok && inner["sessionId"] == nil {
		inner["sessionId"] = "-" + strconv.FormatInt(rand.Int64N(9e16), 10)
	}
	if inner, ok := wrapped["request"].(map[string]any); ok && inner["tools"] != nil {
		// The Code Assist client always asks for validated calls.
		tc := asMapAny(asMapAny(inner["toolConfig"])["functionCallingConfig"])
		if mode := jsString(tc["mode"]); mode == "" || mode == "AUTO" {
			inner["toolConfig"] = map[string]any{"functionCallingConfig": map[string]any{"mode": "VALIDATED"}}
		}
	}
	raw, err := json.Marshal(wrapped)
	if err != nil {
		return nil, err
	}
	action := "generateContent"
	if call.Stream {
		action = "streamGenerateContent?alt=sse"
	}
	url := strings.TrimRight(call.Provider.BaseURL, "/") + ":" + action
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+call.Secret)
	req.Header.Set("User-Agent", geminiCLIUserAgent(call.Model))
	req.Header.Set("X-Goog-Api-Client", geminiCLIAPIClient)
	if call.Stream {
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return nil, err
	}
	out := upstreamResponse(resp)
	if out.Status >= 400 {
		if out.Status == http.StatusTooManyRequests {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if d := googleRetryDelay(b); d != "" {
				out.RetryAfter = d
			}
			out.Body = io.NopCloser(bytes.NewReader(b))
		}
		return out, nil
	}
	if strings.Contains(out.ContentType, "text/event-stream") {
		out.Body = mapSSEData(out.Body, unwrapCloudCodeChunk)
		return out, nil
	}
	b, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return nil, err
	}
	out.Body = io.NopCloser(bytes.NewReader(unwrapCloudCodeChunk(b)))
	return out, nil
}

// googleRetryDelay reads RetryInfo.retryDelay from a Google API error body.
func googleRetryDelay(b []byte) string {
	var v struct {
		Error struct {
			Details []map[string]any `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal(b, &v) != nil {
		return ""
	}
	for _, d := range v.Error.Details {
		if d["@type"] == "type.googleapis.com/google.rpc.RetryInfo" {
			if s, _ := d["retryDelay"].(string); s != "" {
				return s
			}
		}
	}
	return ""
}

// unwrapCloudCodeChunk returns chunk.response when present (gemini-cli and
// antigravity replies), else the chunk unchanged.
func unwrapCloudCodeChunk(b []byte) []byte {
	var v map[string]any
	if json.Unmarshal(b, &v) != nil {
		return b
	}
	r, ok := v["response"].(map[string]any)
	if !ok {
		return b
	}
	out, err := json.Marshal(r)
	if err != nil {
		return b
	}
	return out
}

// mapSSEData rewrites every SSE data payload with fn (other lines are kept).
func mapSSEData(upstream io.ReadCloser, fn func([]byte) []byte) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() {
		defer upstream.Close()
		sc := bufio.NewScanner(upstream)
		sc.Buffer(make([]byte, 64<<10), 16<<20)
		for sc.Scan() {
			line := sc.Bytes()
			var out []byte
			if bytes.HasPrefix(line, []byte("data:")) {
				payload := bytes.TrimSpace(line[5:])
				if len(payload) > 0 && payload[0] == '{' {
					out = append([]byte("data: "), fn(payload)...)
				} else {
					out = line
				}
			} else {
				out = line
			}
			if _, err := pw.Write(append(out, '\n')); err != nil {
				return
			}
		}
		pw.CloseWithError(sc.Err())
	}()
	return pr
}
