package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/useragent"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

var secretHeaders = map[string]bool{"authorization": true, "x-api-key": true, "x-goog-api-key": true, "api-key": true,
	"cookie": true, "proxy-authorization": true, "x-amz-security-token": true}

// dryRun describes a built request without sending it (translator console).
// Credentials are masked: the page saves what it shows to disk.
func dryRun(req *http.Request, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	redact := func(v string) string {
		for _, secret := range []string{call.Secret, call.APIKey, psdString(call, "copilotToken")} {
			if secret != "" {
				v = strings.ReplaceAll(v, secret, maskSecret(secret))
			}
		}
		return v
	}
	headers := map[string]string{}
	for k := range req.Header {
		v := req.Header.Get(k)
		if secretHeaders[strings.ToLower(k)] && v != "" {
			scheme, secret, ok := strings.Cut(v, " ")
			if !ok || strings.Contains(secret, " ") {
				scheme, secret = "", v
			} else {
				scheme += " "
			}
			headers[k] = scheme + maskSecret(secret)
			continue
		}
		headers[k] = redact(v)
	}
	var body any
	if req.GetBody != nil {
		if rc, err := req.GetBody(); err == nil {
			b, _ := io.ReadAll(io.LimitReader(rc, 32<<20))
			rc.Close()
			if json.Unmarshal(b, &body) != nil {
				body = redact(string(b))
			}
		}
	}
	return jsonResult(map[string]any{"url": redact(req.URL.String()), "headers": headers, "body": body})
}

// maskSecret keeps enough of a credential to tell which one it is.
func maskSecret(s string) string {
	if len(s) <= 20 {
		return "[redacted]"
	}
	return s[:6] + "..." + s[len(s)-4:]
}

// notPreviewed executors send something other than the readable request
// (binary or encoded bodies, a local process, a client of their own).
var notPreviewed = map[string]bool{catalog.ExecutorQoder: true, catalog.ExecutorCursor: true, catalog.ExecutorWindsurf: true,
	catalog.ExecutorDevinCLI: true, catalog.ExecutorGrokWeb: true, catalog.ExecutorGeminiWeb: true, catalog.ExecutorMuseWeb: true,
	catalog.ExecutorDeepSeekWeb: true, catalog.ExecutorChatGptWeb: true, catalog.ExecutorPplxWeb: true}

// previewRequest runs the provider's own executor up to the moment it sends
// the chat request, so the preview is what a real call sends. It returns nil
// when that request cannot be shown (the caller then describes the plain one).
func (e *HTTPExecutor) previewRequest(ctx context.Context, call port.UpstreamCall) *port.UpstreamResponse {
	run, custom := customExecutors[call.Provider.Executor]
	hook, hooked := providerHooks[call.Provider.ID]
	if notPreviewed[call.Provider.Executor] || !custom && !hooked {
		return nil
	}
	if !custom {
		run = hook
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	seen := &requestRecorder{cancel: cancel}
	p := NewHTTPExecutorWithClient(&http.Client{Transport: useragent.Wrap(seen)})
	p.Translator, p.DataDir, p.preview = e.Translator, e.DataDir, p.Client
	call.Action, call.Proxy = "", nil
	if resp, err := run(p, context.WithValue(ctx, clientKey{}, p.Client), call); err == nil && resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	if seen.req == nil {
		return nil
	}
	out, err := dryRun(seen.req, call)
	if err != nil {
		return nil
	}
	return out
}

var errPreview = errors.New("request preview: nothing is sent")

// requestRecorder keeps the first chat request and never sends anything.
type requestRecorder struct {
	mu     sync.Mutex
	req    *http.Request
	cancel context.CancelFunc
}

func (r *requestRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if req.Body == nil || r.req != nil {
		return nil, errPreview
	}
	raw, _ := io.ReadAll(io.LimitReader(req.Body, 32<<20))
	req.Body.Close()
	var body map[string]any
	if json.Unmarshal(raw, &body) != nil {
		return nil, errPreview
	}
	for _, k := range []string{"messages", "input", "contents", "request", "conversationState", "params"} { // not a token exchange
		if body[k] != nil {
			kept := req.Clone(context.Background())
			kept.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(raw)), nil }
			r.req = kept
			r.cancel()
			break
		}
	}
	return nil, errPreview
}
