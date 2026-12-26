package upstream

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	builtin "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Port of 9router open-sse/shared/clineAuth.js and clineEnvelope.js.

func isClineProvider(id string) bool { return id == "cline" || id == "clinepass" }

// applyClineHeaders adds the Cline client identity headers.
func applyClineHeaders(req *http.Request, call port.UpstreamCall) {
	if !isClineProvider(call.Provider.ID) {
		return
	}
	for k, v := range builtin.BuildClineHeaders(call.Secret) {
		req.Header.Set(k, v)
	}
	if call.Secret != "" {
		// The original's chat requests carry the token without the prefix.
		req.Header.Set("Authorization", "Bearer "+call.Secret)
	}
}

// unwrapClineEnvelope unwraps {"success":true,"data":{...}} for non-stream
// chat completions. Error envelopes pass through untouched.
func unwrapClineEnvelope(b []byte) []byte {
	var m map[string]any
	if json.Unmarshal(b, &m) != nil || m == nil {
		return b
	}
	if success, _ := m["success"].(bool); !success {
		return b
	}
	data, ok := m["data"].(map[string]any)
	if !ok {
		return b
	}
	out, err := json.Marshal(data)
	if err != nil {
		return b
	}
	return out
}

func maybeUnwrapCline(resp *port.UpstreamResponse, call port.UpstreamCall) {
	if resp == nil || call.Stream || resp.Status < 200 || resp.Status >= 300 || !isClineProvider(call.Provider.ID) {
		return
	}
	if ct := resp.ContentType; ct != "" && !bytes.HasPrefix([]byte(ct), []byte("application/json")) {
		return
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return
	}
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(unwrapClineEnvelope(b)))
}
