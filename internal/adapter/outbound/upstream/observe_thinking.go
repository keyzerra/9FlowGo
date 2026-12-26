package upstream

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// ObserveThinking lets collect watch an upstream body (SSE or a JSON response)
// while the caller streams it onward. Mirrors observeThinking in
// thoughtSignatureStore.js: one reader, no tee, the original bytes reach the
// client as they arrive. JSON bodies yield a single event (isJSON=true); SSE
// bodies yield one event per data line with typ = event.type || event name.
// collect returns false to stop observing.
func ObserveThinking(resp *port.UpstreamResponse, collect func(ev map[string]any, isJSON bool, typ string) bool) *port.UpstreamResponse {
	if resp == nil || resp.Body == nil || resp.Status < 200 || resp.Status > 299 {
		return resp
	}
	isJSON := strings.Contains(resp.ContentType, "application/json")
	if resp.ContentType != "" && !isJSON && !strings.Contains(resp.ContentType, "text/event-stream") {
		return resp
	}
	resp.Body = &thinkingObserver{src: resp.Body, collect: collect, json: isJSON}
	return resp
}

type thinkingObserver struct {
	src     io.ReadCloser
	collect func(ev map[string]any, isJSON bool, typ string) bool // nil once done
	json    bool
	pending []byte
	event   string
	size    int
}

func (o *thinkingObserver) Close() error { return o.src.Close() }

func (o *thinkingObserver) Read(p []byte) (int, error) {
	n, err := o.src.Read(p)
	if n > 0 && o.collect != nil {
		o.feed(p[:n], false)
	}
	if err == io.EOF && o.collect != nil {
		o.feed(nil, true)
		o.stop()
	}
	return n, err
}

func (o *thinkingObserver) stop() { o.collect, o.pending = nil, nil }

func (o *thinkingObserver) feed(chunk []byte, last bool) {
	o.pending = append(o.pending, chunk...)
	if o.json {
		if len(o.pending) > maxFrameChars {
			o.stop()
		} else if last {
			var ev map[string]any
			if json.Unmarshal(o.pending, &ev) == nil && ev != nil {
				o.collect(ev, true, "")
			}
		}
		return
	}
	for {
		i := bytes.IndexByte(o.pending, '\n')
		if i < 0 {
			break
		}
		line := string(o.pending[:i])
		o.pending = o.pending[i+1:]
		if !o.line(line) {
			o.stop()
			return
		}
	}
	if last && len(o.pending) > 0 {
		o.line(string(o.pending))
		return
	}
	if len(o.pending) > maxFrameChars {
		o.stop()
	}
}

// line handles one SSE line; false stops the observation.
func (o *thinkingObserver) line(line string) bool {
	o.size += len(line)
	if len(line) > maxFrameChars || o.size > maxStreamChars {
		return false
	}
	if strings.HasPrefix(line, "event:") {
		o.event = strings.TrimSpace(line[len("event:"):])
		return true
	}
	if !strings.HasPrefix(line, "data:") {
		return true
	}
	payload := strings.TrimSpace(line[len("data:"):])
	if payload == "" {
		return true
	}
	if payload == "[DONE]" {
		return o.collect(map[string]any{"done": true}, false, o.event)
	}
	var ev map[string]any
	if json.Unmarshal([]byte(payload), &ev) != nil || ev == nil {
		return false
	}
	typ := tsString(ev["type"])
	if !isEmptyJS(ev["error"]) || typ == "error" || o.event == "error" {
		return false
	}
	if typ == "" {
		typ = o.event
	}
	o.event = ""
	return o.collect(ev, false, typ)
}

func isObject(v any) bool {
	_, ok := v.(map[string]any)
	return ok
}

func isArray(v any) bool {
	_, ok := v.([]any)
	return ok
}
