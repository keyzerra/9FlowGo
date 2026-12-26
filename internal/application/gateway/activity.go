package gateway

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// errorHighlight is how long a failed provider stays marked on the dashboard
// (ERROR_HIGHLIGHT_MS in 9router).
const errorHighlight = 10 * time.Second

// Call names a group of equal upstream calls.
type Call struct{ Provider, Model, ConnectionID string }

// Activity tracks the upstream calls in flight, for the live parts of the
// Usage page.
type Activity struct {
	mu       sync.Mutex
	inFlight map[Call]int
	failed   string
	failedAt time.Time
	subs     map[chan struct{}]struct{}
}

func newActivity() *Activity {
	return &Activity{inFlight: map[Call]int{}, subs: map[chan struct{}]struct{}{}}
}

// Snapshot returns the active provider ids (sorted) and the provider whose
// call failed in the last seconds, if any.
func (a *Activity) Snapshot() (active []string, failed string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	active = make([]string, 0, len(a.inFlight))
	for c := range a.inFlight {
		active = append(active, c.Provider)
	}
	slices.Sort(active)
	active = slices.Compact(active)
	if time.Since(a.failedAt) < errorHighlight {
		failed = a.failed
	}
	return active, failed
}

// Calls returns how many calls of each group are in flight.
func (a *Activity) Calls() map[Call]int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return maps.Clone(a.inFlight)
}

// recorded signals a new usage record.
func (a *Activity) recorded() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.notifyLocked()
}

// Subscribe returns a channel signalled on every change and its cancel func.
func (a *Activity) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	a.mu.Lock()
	a.subs[ch] = struct{}{}
	a.mu.Unlock()
	return ch, func() {
		a.mu.Lock()
		delete(a.subs, ch)
		a.mu.Unlock()
	}
}

func (a *Activity) notifyLocked() {
	for ch := range a.subs {
		select {
		case ch <- struct{}{}:
		default: // a signal is already waiting
		}
	}
}

func (a *Activity) begin(c Call) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.inFlight[c]++
	a.notifyLocked()
}

func (a *Activity) end(c Call, failed bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inFlight[c]--; a.inFlight[c] <= 0 {
		delete(a.inFlight, c)
	}
	if failed {
		a.failed, a.failedAt = c.Provider, time.Now()
	} else if a.failed == c.Provider {
		a.failed = ""
	}
	a.notifyLocked()
}

// trackedExecutor reports every upstream call to an Activity. A call lasts
// until its response body is closed or fully read.
type trackedExecutor struct {
	next port.UpstreamExecutor
	act  *Activity
}

func (t trackedExecutor) Execute(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	id := Call{Provider: call.Provider.ID, Model: call.Model, ConnectionID: call.ConnectionID}
	t.act.begin(id)
	resp, err := t.next.Execute(ctx, call)
	if err != nil || resp == nil {
		// A client that hung up is not a provider failure.
		t.act.end(id, err != nil && ctx.Err() == nil)
		return resp, err
	}
	failed := resp.Status >= 400
	if resp.Body == nil {
		t.act.end(id, failed)
		return resp, nil
	}
	resp.Body = &trackedBody{ReadCloser: resp.Body, done: func() { t.act.end(id, failed) }}
	return resp, nil
}

// Do passes on a request the gateway built itself (credential checks).
func (t trackedExecutor) Do(call port.UpstreamCall, req *http.Request) (*http.Response, error) {
	next, ok := t.next.(interface {
		Do(call port.UpstreamCall, req *http.Request) (*http.Response, error)
	})
	if !ok {
		return nil, errors.New("this executor cannot send requests of the gateway")
	}
	return next.Do(call, req)
}

type trackedBody struct {
	io.ReadCloser
	once sync.Once
	done func()
}

func (b *trackedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		b.once.Do(b.done)
	}
	return n, err
}

func (b *trackedBody) Close() error {
	b.once.Do(b.done)
	return b.ReadCloser.Close()
}
