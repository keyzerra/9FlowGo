package http

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// Dashboard files go out compressed and are not sent again while unchanged.
func TestDashboardFilesAreCompressedAndCached(t *testing.T) {
	script := strings.Repeat("console.log('flow');\n", 400)
	u := &webUI{files: fstest.MapFS{"_next/static/a.js": {Data: []byte(script)}, "logo.png": {Data: []byte("\x89PNG\r\n\x1a\n" + script)}, "small.txt": {Data: []byte("x")}}}
	get := func(name string, h map[string]string) *http.Response {
		r := httptest.NewRequest("GET", "/"+name, nil)
		for k, v := range h {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		u.serveFile(w, r, name, http.StatusOK)
		return w.Result()
	}
	gz := map[string]string{"Accept-Encoding": "br, gzip;q=0.8"}

	res := get("_next/static/a.js", gz)
	if res.Header.Get("Content-Encoding") != "gzip" || res.Header.Get("Vary") != "Accept-Encoding" {
		t.Fatalf("not compressed: %v", res.Header)
	}
	z, err := gzip.NewReader(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(z); string(b) != script {
		t.Error("the compressed file differs from the original")
	}
	tag := res.Header.Get("ETag")
	if again := get("_next/static/a.js", map[string]string{"Accept-Encoding": "gzip", "If-None-Match": tag}); again.StatusCode != http.StatusNotModified {
		t.Errorf("unchanged file: %d, want 304", again.StatusCode)
	}
	for _, h := range []map[string]string{nil, {"Accept-Encoding": "gzip;q=0"}} {
		plain := get("_next/static/a.js", h)
		if b, _ := io.ReadAll(plain.Body); string(b) != script || plain.Header.Get("Content-Encoding") != "" || plain.Header.Get("ETag") == tag {
			t.Errorf("plain answer for %v: %v", h, plain.Header)
		}
	}
	part := get("_next/static/a.js", map[string]string{"Accept-Encoding": "gzip", "Range": "bytes=0-6"})
	if b, _ := io.ReadAll(part.Body); part.StatusCode != http.StatusPartialContent || string(b) != "console" {
		t.Errorf("range: %d %q", part.StatusCode, b)
	}
	for _, name := range []string{"logo.png", "small.txt"} {
		if enc := get(name, gz).Header.Get("Content-Encoding"); enc != "" {
			t.Errorf("%s sent as %s", name, enc)
		}
	}
}
