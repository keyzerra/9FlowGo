package upstream

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// readSSEEvents parses a text/event-stream body and calls fn per event.
func readSSEEvents(r io.Reader, fn func(port.SSEEvent) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	var ev port.SSEEvent
	var data []string
	flush := func() error {
		if len(data) == 0 && ev.Event == "" {
			return nil
		}
		ev.Data = strings.Join(data, "\n")
		err := fn(ev)
		ev, data = port.SSEEvent{}, data[:0]
		return err
	}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if err := flush(); err != nil {
				return err
			}
		case strings.HasPrefix(line, ":"):
		case strings.HasPrefix(line, "event:"):
			ev.Event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return flush()
}

// convertSSE pipes an upstream SSE body through tr and returns the converted
// stream (the client format of tr). Closing the result closes upstream.
func convertSSE(upstream io.ReadCloser, tr port.StreamTranslator) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() {
		defer upstream.Close()
		var werr error
		err := readSSEEvents(upstream, func(ev port.SSEEvent) error {
			out, err := tr.Event(ev)
			if err != nil {
				return err
			}
			if len(out) > 0 {
				_, werr = pw.Write(out)
				return werr
			}
			return nil
		})
		if err == nil && werr == nil {
			if tail := tr.Finish(); len(tail) > 0 {
				_, werr = pw.Write(tail)
			}
		}
		if err != nil {
			pw.CloseWithError(err)
			return
		}
		pw.CloseWithError(werr)
	}()
	return pr
}

// psd decodes the connection's providerSpecificData blob from call options.
func psd(call port.UpstreamCall) map[string]any {
	raw := call.Options[connection.OAuthPSDOptionsKey]
	if raw == "" {
		return nil
	}
	var m map[string]any
	if json.Unmarshal([]byte(raw), &m) != nil {
		return nil
	}
	return m
}

// psdString reads a string member of providerSpecificData, falling back to a
// plain connection option of the same name.
func psdString(call port.UpstreamCall, key string) string {
	if v, ok := psd(call)[key].(string); ok && v != "" {
		return v
	}
	return call.Options[key]
}
