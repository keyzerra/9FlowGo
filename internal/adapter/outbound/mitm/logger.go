package mitm

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/andybalholm/brotli"
)

// Port of 9router src/mitm/logger.js. The proxy process logs to stdout and
// stderr; the manager forwards both to the gateway log.

func logf(format string, a ...any) {
	fmt.Fprintf(os.Stdout, "[%s] [MITM] %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, a...))
}

func errf(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "[%s] ❌ [MITM] %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, a...))
}

// Requests whose traffic is not dumped (telemetry, polling, empty).
var dumpBlacklist = []string{"recordCodeAssistMetrics", "recordTrajectoryAnalytics", "fetchAdminControls", "listExperiments", "fetchUserInfo"}

var (
	emptyBodyRe = regexp.MustCompile(`^\s*(\{\s*\}|\[\s*\]|null)?\s*$`)
	slugRe      = regexp.MustCompile(`[^a-zA-Z0-9]`)
)

// dumps writes request and response files for debugging. It is nil unless the
// proxy runs with NODE_ENV=development; the files hold credentials.
type dumps struct{ dir string }

func newDumps(dir string) *dumps {
	// Clear old files on every start to bound disk use.
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		_ = os.RemoveAll(filepath.Join(dir, e.Name()))
	}
	if os.Getenv("NODE_ENV") != "development" || os.MkdirAll(dir, 0o700) != nil {
		return nil
	}
	return &dumps{dir}
}

func (d *dumps) file(r *http.Request, tag, ext string) string {
	if d == nil {
		return ""
	}
	for _, p := range dumpBlacklist {
		if strings.Contains(r.RequestURI, p) {
			return ""
		}
	}
	slug := slugRe.ReplaceAllString(r.Host+r.RequestURI, "_")
	ts := strings.NewReplacer(":", "-", ".", "-").Replace(time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
	return filepath.Join(d.dir, ts+"_"+tag+"_"+slug[:min(80, len(slug))]+ext)
}

func headerObject(h http.Header) *object {
	o := obj()
	for k, vs := range h {
		o.set(strings.ToLower(k), strings.Join(vs, ", "))
	}
	return o
}

func (d *dumps) request(r *http.Request, body []byte) {
	f := d.file(r, "raw", ".req.json")
	if f == "" {
		return
	}
	v, err := parseJSON(body)
	if err != nil || v == nil {
		v = string(body)
	}
	_ = os.WriteFile(f, stringify(obj("method", r.Method, "url", r.RequestURI, "host", r.Host, "headers", headerObject(r.Header), "body", v)), 0o600)
}

// response returns a dumper, nil when dumping is off (a nil dumper is a no-op).
func (d *dumps) response(r *http.Request, tag string) *dumper {
	f := d.file(r, tag, ".res.txt")
	if f == "" {
		return nil
	}
	return &dumper{file: f, header: http.Header{}}
}

type dumper struct {
	file   string
	status int
	header http.Header
	buf    bytes.Buffer
}

func (d *dumper) head(status int, h http.Header) {
	if d != nil {
		d.status, d.header = status, h.Clone()
	}
}

func (d *dumper) write(b []byte) {
	if d != nil {
		d.buf.Write(b)
	}
}

func (d *dumper) end() {
	if d == nil {
		return
	}
	text := decodeBody(d.buf.Bytes(), d.header.Get("Content-Encoding"))
	if emptyBodyRe.Match(text) {
		return
	}
	d.header.Del("Content-Encoding")
	_ = os.WriteFile(d.file, fmt.Appendf(nil, "STATUS: %d\nHEADERS: %s\n---BODY---\n%s", d.status, stringify(headerObject(d.header)), text), 0o600)
}

func decodeBody(b []byte, enc string) []byte {
	var r io.Reader
	var err error
	switch enc = strings.ToLower(enc); {
	case strings.Contains(enc, "gzip"):
		r, err = gzip.NewReader(bytes.NewReader(b))
	case strings.Contains(enc, "br"):
		r = brotli.NewReader(bytes.NewReader(b))
	case strings.Contains(enc, "deflate"):
		r, err = zlib.NewReader(bytes.NewReader(b))
	default:
		return b
	}
	if err != nil {
		return b
	}
	out, err := io.ReadAll(r)
	if err != nil {
		return b
	}
	return out
}
