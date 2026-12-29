package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

// firstEventWait bounds how long an answer is held for its first event.
const firstEventWait = 15 * time.Second

// firstEventError finds an error an upstream reports as the first event of a
// stream it began with status 200, as LiteLLM does for a refused request.
// Passed on it would count as an empty success: nothing tries another account,
// and most clients just ask again. The reader replays all of s.
func firstEventError(s io.ReadCloser) (*failure, io.ReadCloser) {
	r := &replayReader{src: s, ch: make(chan chunk, 16), stop: make(chan struct{})}
	go r.pump()
	timer := time.NewTimer(firstEventWait)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			return nil, r
		case c, ok := <-r.ch:
			if !ok {
				f, _ := eventError(append(bytes.Clone(r.head.Bytes()), '\n'))
				r.done = true
				return f, r
			}
			if c.err != nil {
				r.pushFront(c)
				return nil, r
			}
			r.head.Write(c.b)
			if f, seen := eventError(r.head.Bytes()); seen || r.head.Len() > 1<<20 {
				return f, r
			}
		}
	}
}

// eventError reads the first complete data line; seen tells there was one.
func eventError(b []byte) (f *failure, seen bool) {
	for {
		line, rest, ok := bytes.Cut(b, []byte("\n"))
		if !ok {
			return nil, false
		}
		b = rest
		data, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:"))
		if !ok {
			continue
		}
		var v map[string]any
		if json.Unmarshal(data, &v) != nil || v["error"] == nil || v["choices"] != nil {
			return nil, true
		}
		return &failure{status: eventStatus(v), message: extractErrorMessage(data)}, true
	}
}

// eventStatus is the status the error names, or one that fits its kind.
func eventStatus(v map[string]any) int {
	e := asMap(v["error"])
	for _, c := range []any{e["code"], e["status"], v["status"]} {
		if n, ok := c.(float64); ok && n >= 400 && n < 600 {
			return int(n)
		}
	}
	kind := strings.ToLower(asString(e["code"]) + " " + asString(e["type"]) + " " + asString(e["status"]))
	for _, k := range []struct {
		has    string
		status int
	}{{"429", 429}, {"rate_limit", 429}, {"ratelimit", 429}, {"resource_exhausted", 429}, {"overloaded", 503},
		{"401", 401}, {"authentication", 401}, {"badrequest", 400}, {"invalid_request", 400}, {"content_filter", 400}, {"400", 400}} {
		if strings.Contains(kind, k.has) {
			return k.status
		}
	}
	return http.StatusBadGateway
}
