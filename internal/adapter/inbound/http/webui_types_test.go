package http

import (
	"io/fs"
	"mime"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"
)

// A program on Windows can change the types in the registry, which is where the
// mime package looks. The dashboard must not depend on it.
func TestFileTypesDoNotDependOnTheComputer(t *testing.T) {
	was := mime.TypeByExtension(".svg")
	if err := mime.AddExtensionType(".svg", "text/plain"); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mime.AddExtensionType(".svg", was) }()
	if !originalUI.built() {
		t.Skip("the dashboard is not built")
	}
	rec := httptest.NewRecorder()
	originalUI.serveFile(rec, httptest.NewRequest("GET", "/favicon.svg", nil), "favicon.svg", http.StatusOK)
	if got := rec.Header().Get("Content-Type"); got != "image/svg+xml" {
		t.Errorf("favicon.svg is sent as %q", got)
	}
	_ = fs.WalkDir(originalUI.files, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.HasSuffix(p, ".md") && webTypes[path.Ext(p)] == "" {
			t.Errorf("%s has no type in webTypes", p)
		}
		return nil
	})
}
