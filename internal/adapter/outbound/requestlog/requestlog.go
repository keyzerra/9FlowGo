// Package requestlog writes per-request debug files (from 9router
// open-sse/utils/requestLogger.js, enabled with ENABLE_REQUEST_LOGS=true).
// Each request gets a folder {src}_{dst}_{model}_{timestamp} under Dir with
// 1_req_client.json, 2_req_source.json, 3_req_openai.json, 4_req_target.json, 5_res_provider.{json,txt},
// 7_res_client.{json,txt} and 6_error.json. Request headers are never
// written; reasoning signatures and encrypted reasoning are redacted.
// Only the newest Keep sessions are kept.
package requestlog

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Logger creates sessions.
type Logger struct {
	Dir  string
	Keep int // sessions kept (default 200)
	Now  func() time.Time

	mu sync.Mutex
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// Start implements port.RequestLog.
func (l *Logger) Start(src, dst shared.Format, model string) port.RequestLogSession {
	now := time.Now()
	if l.Now != nil {
		now = l.Now()
	}
	name := fmt.Sprintf("%s_%s_%s_%s", src, dst, unsafeName.ReplaceAllString(firstNonEmpty(model, "unknown"), "-"),
		now.Format("20060102_150405.000"))
	name = strings.ReplaceAll(name, ".", "_")
	dir := filepath.Join(l.Dir, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil
	}
	l.prune()
	return &session{dir: dir, now: now}
}

func (l *Logger) prune() {
	l.mu.Lock()
	defer l.mu.Unlock()
	keep := l.Keep
	if keep <= 0 {
		keep = 200
	}
	entries, err := os.ReadDir(l.Dir)
	if err != nil || len(entries) <= keep {
		return
	}
	type d struct {
		name string
		mod  time.Time
	}
	var ds []d
	for _, e := range entries {
		if info, err := e.Info(); err == nil && e.IsDir() {
			ds = append(ds, d{e.Name(), info.ModTime()})
		}
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i].mod.Before(ds[j].mod) })
	for i := 0; i < len(ds)-keep; i++ {
		_ = os.RemoveAll(filepath.Join(l.Dir, ds[i].name))
	}
}

type session struct {
	dir string
	now time.Time
}

// redactKeys are reasoning fields that must not land on disk.
var redactKeys = map[string]bool{"signature": true, "thought_signature": true, "thoughtSignature": true,
	"encrypted_content": true, "redacted_thinking": true}

func redact(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			if redactKeys[k] {
				out[k] = "[redacted]"
				continue
			}
			if k == "data" && t["type"] == "redacted_thinking" {
				out[k] = "[redacted]"
				continue
			}
			out[k] = redact(x)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = redact(x)
		}
		return out
	}
	return v
}

func (s *session) writeJSON(name string, v map[string]any) {
	v["timestamp"] = time.Now().UTC().Format(time.RFC3339Nano)
	b, err := json.MarshalIndent(redact(v), "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(s.dir, name), b, 0o600)
}

func parse(b []byte) any {
	var v any
	if json.Unmarshal(b, &v) == nil {
		return v
	}
	return string(b)
}

func (s *session) Client(endpoint string, body map[string]any) {
	s.writeJSON("1_req_client.json", map[string]any{"endpoint": endpoint, "body": body})
	s.writeJSON("2_req_source.json", map[string]any{"body": body})
}

func (s *session) OpenAI(body map[string]any) {
	s.writeJSON("3_req_openai.json", map[string]any{"body": body})
}

func (s *session) Target(provider string, body []byte) {
	s.writeJSON("4_req_target.json", map[string]any{"provider": provider, "body": parse(body)})
}

func (s *session) Provider(status int, body []byte) {
	s.writeJSON("5_res_provider.json", map[string]any{"status": status, "body": parse(body)})
}

func (s *session) Converted(body []byte) {
	s.writeJSON("7_res_client.json", map[string]any{"body": parse(body)})
}

func (s *session) Error(msg string) {
	s.writeJSON("6_error.json", map[string]any{"error": msg})
}

func (s *session) ProviderStream(r io.ReadCloser) io.ReadCloser {
	return s.tee(r, "5_res_provider.txt")
}

func (s *session) ConvertedStream(r io.ReadCloser) io.ReadCloser {
	return s.tee(r, "7_res_client.txt")
}

// tee copies an SSE stream to a file, line by line, redacting JSON data
// lines and dropping over-long ones.
func (s *session) tee(r io.ReadCloser, name string) io.ReadCloser {
	f, err := os.OpenFile(filepath.Join(s.dir, name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return r
	}
	return &teeReader{r: r, f: f}
}

type teeReader struct {
	r       io.ReadCloser
	f       *os.File
	pending []byte
	once    sync.Once
}

const maxLine = 256 << 10

func (t *teeReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if n > 0 {
		t.pending = append(t.pending, p[:n]...)
		for {
			i := bytes.IndexByte(t.pending, '\n')
			if i < 0 {
				if len(t.pending) > maxLine {
					t.pending = t.pending[:0]
				}
				break
			}
			t.writeLine(t.pending[:i])
			t.pending = t.pending[i+1:]
		}
	}
	return n, err
}

func (t *teeReader) writeLine(line []byte) {
	text := strings.TrimSpace(string(line))
	w := bufio.NewWriter(t.f)
	switch {
	case len(line) > maxLine:
	case text == "" || strings.HasPrefix(text, "event:") || text == "data: [DONE]":
		w.WriteString(text + "\n")
	case strings.HasPrefix(text, "data:"):
		var v any
		if json.Unmarshal([]byte(strings.TrimSpace(text[5:])), &v) == nil {
			b, _ := json.Marshal(redact(v))
			w.WriteString("data: " + string(b) + "\n")
		} else {
			w.WriteString("data: [omitted]\n")
		}
	}
	w.Flush()
}

func (t *teeReader) Close() error {
	t.once.Do(func() { t.f.Close() })
	return t.r.Close()
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
