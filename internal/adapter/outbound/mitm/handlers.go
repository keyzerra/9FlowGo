package mitm

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"strings"
)

// Port of 9router src/mitm/handlers/{base,antigravity,copilot,cursor}.js.

// stripHeaders are client headers not sent to the gateway. Accept-Encoding is
// added so the Go client keeps decompressing responses, as fetch does.
var stripHeaders = map[string]bool{"Host": true, "Content-Length": true, "Connection": true, "Transfer-Encoding": true,
	"Content-Type": true, "Authorization": true, "Accept-Encoding": true}

// router sends converted requests to the gateway.
type router struct {
	base   string
	apiKey string
	client *http.Client
}

func newRouter(base, apiKey string) *router {
	base = strings.TrimRight(jsTrim(base), "/")
	if base == "" {
		base = DefaultRouterBase
	}
	return &router{base: base, apiKey: apiKey, client: &http.Client{Transport: &http.Transport{}}}
}

func (rt *router) post(ctx context.Context, body []byte, path string, client http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rt.base+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, vs := range client {
		if !stripHeaders[k] {
			req.Header[k] = vs
		}
	}
	req.Header.Set("Content-Type", "application/json")
	if rt.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+rt.apiKey)
	}
	return rt.client.Do(req)
}

// writer tracks whether the response has started (res.headersSent).
type writer struct {
	http.ResponseWriter
	started bool
}

func (w *writer) WriteHeader(code int) { w.started = true; w.ResponseWriter.WriteHeader(code) }

func (w *writer) Write(b []byte) (int, error) { w.started = true; return w.ResponseWriter.Write(b) }

func (w *writer) flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// fail ends the response with a JSON error; once the stream has started only
// the body is appended, as in the original.
func (w *writer) fail(status int, e *object) {
	if !w.started {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
	}
	_, _ = w.Write(stringify(obj("error", e)))
}

func mitmError(msg string) *object { return obj("message", msg, "type", "mitm_error") }

// copyBody streams r to the client, flushing every chunk.
func copyBody(w *writer, r io.Reader, d *dumper) error {
	buf := make([]byte, 32<<10)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			d.write(buf[:n])
			if _, werr := w.Write(buf[:n]); werr != nil {
				return nil // client went away
			}
			w.flush()
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// pipeSSE relays the gateway response (status and body).
func pipeSSE(w *writer, resp *http.Response, d *dumper) error {
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/json"
	}
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	if strings.Contains(ct, "text/event-stream") {
		h.Set("X-Accel-Buffering", "no")
	}
	w.WriteHeader(resp.StatusCode)
	w.flush()
	d.head(resp.StatusCode, resp.Header)
	if err := copyBody(w, resp.Body, d); err != nil {
		return err
	}
	d.end()
	return nil
}

// interceptAntigravity forwards the Gemini envelope unchanged except for the
// model; the gateway recognizes it and answers in the same format.
func (s *server) interceptAntigravity(w *writer, r *http.Request, body []byte, model string) {
	d := s.dumps.response(r, "intercept-antigravity")
	err := func() error {
		v, err := parseJSON(body)
		if err != nil {
			return err
		}
		if o, ok := v.(*object); ok && truthy(o.vals["model"]) {
			o.set("model", model)
		}
		resp, err := s.router.post(r.Context(), stringify(v), "/v1/chat/completions", r.Header)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		return pipeSSE(w, resp, d)
	}()
	if err == nil {
		return
	}
	errf("[antigravity] %v", err)
	d.write([]byte("\n[ERROR] " + err.Error() + "\n"))
	d.end()
	if !strings.Contains(r.RequestURI, ":streamGenerateContent") {
		w.fail(http.StatusInternalServerError, mitmError(err.Error()))
		return
	}
	// The SDK hangs on a stream without an error event.
	if !w.started {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
	}
	_, _ = w.Write([]byte("data: " + string(stringify(obj("error", obj("message", err.Error())))) + "\r\n\r\n"))
}

func copilotPath(url string) string {
	switch {
	case strings.Contains(url, "/chat/completions"):
		return "/v1/chat/completions"
	case strings.Contains(url, "/v1/messages"):
		return "/v1/messages"
	case strings.Contains(url, "/responses"):
		return "/v1/responses"
	}
	return "/v1/chat/completions"
}

// interceptCopilot replaces the model and uses the matching gateway endpoint.
func (s *server) interceptCopilot(w *writer, r *http.Request, body []byte, model string) {
	err := func() error {
		v, err := parseJSON(body)
		if err != nil {
			return err
		}
		if o, ok := v.(*object); ok {
			o.set("model", model)
		}
		resp, err := s.router.post(r.Context(), stringify(v), copilotPath(r.RequestURI), r.Header)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		return pipeSSE(w, resp, nil)
	}()
	if err != nil {
		errf("[copilot] %v", err)
		w.fail(http.StatusInternalServerError, mitmError(err.Error()))
	}
}

// interceptCursor is not implemented in the original either.
func interceptCursor(w *writer) {
	w.fail(http.StatusNotImplemented, obj("message", "Cursor MITM support is coming soon.", "type", "not_implemented"))
}

// pipeEventStream converts the gateway's SSE chunks with fn and writes the
// binary frames. fn(nil) flushes at the end; chunks it rejects are skipped.
func pipeEventStream(w *writer, resp *http.Response, fn func(chunk any) ([][]byte, error)) error {
	h := w.Header()
	h.Set("Content-Type", "application/vnd.amazon.eventstream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	w.flush()
	debug := os.Getenv("DEBUG_MITM") != ""
	emit := func(chunk any) {
		frames, err := fn(chunk)
		if err != nil || len(frames) == 0 {
			return
		}
		for _, f := range frames {
			if debug {
				logf("[write binary frame] (%dB) first 20B: %v", len(f), f[:min(20, len(f))])
			}
			_, _ = w.Write(f)
		}
		w.flush()
	}
	br := bufio.NewReaderSize(resp.Body, 64<<10)
	for {
		line, err := br.ReadString('\n')
		if err == io.EOF {
			break // an unterminated last line is dropped, as in the original
		}
		if err != nil {
			return err
		}
		data, ok := strings.CutPrefix(jsTrim(line), "data:")
		if data = jsTrim(data); !ok || data == "[DONE]" {
			continue
		}
		if debug {
			logf("[SSE in] %s", data[:min(200, len(data))])
		}
		if v, err := parseJSON([]byte(data)); err == nil {
			emit(v)
		}
	}
	emit(nil)
	return nil
}
