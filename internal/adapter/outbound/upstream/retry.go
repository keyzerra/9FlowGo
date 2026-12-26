package upstream

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// retryEntry mirrors one RETRY_CONFIG entry of open-sse/config/runtimeConfig.js.
type retryEntry struct {
	attempts int
	delay    time.Duration
}

// defaultRetry is DEFAULT_RETRY_CONFIG (BaseExecutor.execute).
var defaultRetry = map[int]retryEntry{
	429: {0, 0},
	502: {3, 3000 * time.Millisecond},
	503: {3, 2000 * time.Millisecond},
	504: {2, 3000 * time.Millisecond},
}

// mergeRetry overlays a provider's retry config on the defaults.
func mergeRetry(over map[int]retryEntry) map[int]retryEntry {
	out := map[int]retryEntry{}
	for k, v := range defaultRetry {
		out[k] = v
	}
	for k, v := range over {
		out[k] = v
	}
	return out
}

// sendWithRetry sends the request built by build, retrying the statuses in
// cfg after their delay (BaseExecutor.execute tryRetry).
func (e *HTTPExecutor) sendWithRetry(ctx context.Context, call port.UpstreamCall, cfg map[int]retryEntry,
	build func() (*http.Request, error)) (*http.Response, error) {
	tries := map[int]int{}
	for {
		req, err := build()
		if err != nil {
			return nil, err
		}
		resp, err := e.send(ctx, call, req)
		if err != nil {
			return nil, err
		}
		r, ok := cfg[resp.StatusCode]
		if !ok || r.attempts <= 0 || tries[resp.StatusCode] >= r.attempts {
			return resp, nil
		}
		tries[resp.StatusCode]++
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(r.delay):
		}
	}
}
