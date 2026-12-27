package http

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
)

// The original 9router dashboard (web-ui/, Next.js) exported as static files.
// `make webui` builds it and copies the export here; the repository only holds
// a placeholder, and then "/" answers with a short notice (dashboard.go).
//
//go:embed all:webui
var webuiEmbed embed.FS

// routePlaceholder is the value web-ui exports dynamic route segments with
// (generateStaticParams); any real id is answered with that page.
const routePlaceholder = "__"

type webUI struct {
	files fs.FS
	once  sync.Once
	csp   map[string]string // per HTML file: CSP with its inline script hashes
	sent  sync.Map          // per file: *webFile, made on the first request
}

// webFile is a file as it goes out: its ETag, and its gzip form when that is smaller.
type webFile struct {
	etag string
	gzip []byte
}

func (u *webUI) prepare(name, ctype string, b []byte) *webFile {
	if f, ok := u.sent.Load(name); ok {
		return f.(*webFile)
	}
	sum := sha256.Sum256(b)
	f := &webFile{etag: hex.EncodeToString(sum[:8])}
	kind, _, _ := strings.Cut(ctype, ";")
	text := strings.HasPrefix(kind, "text/") || strings.HasSuffix(kind, "javascript") || strings.HasSuffix(kind, "json") || strings.HasSuffix(kind, "xml")
	if text && len(b) > 1024 {
		var z bytes.Buffer
		w := gzip.NewWriter(&z)
		_, _ = w.Write(b)
		if w.Close() == nil && z.Len() < len(b) {
			f.gzip = z.Bytes()
		}
	}
	kept, _ := u.sent.LoadOrStore(name, f)
	return kept.(*webFile)
}

var originalUI = &webUI{files: mustSub(webuiEmbed, "webui")}

func mustSub(f fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(f, dir)
	if err != nil {
		panic(err)
	}
	return sub
}

// built reports whether the embedded export holds the dashboard (not the placeholder).
func (u *webUI) built() bool {
	_, err := fs.Stat(u.files, "dashboard/index.html")
	return err == nil
}

// External origins the original UI loads from: Monaco (translator page) is
// fetched from jsdelivr by @monaco-editor/react.
const webUIExternal = "https://cdn.jsdelivr.net"

// webUIReads is what the Change Log window fetches (GITHUB_CONFIG in
// web-ui/src/shared/constants/config.js).
const webUIReads = "https://raw.githubusercontent.com/keyzerra/9FlowGo/refs/heads/main/CHANGELOG.md"

var inlineScript = regexp.MustCompile(`(?s)<script\b([^>]*)>(.*?)</script>`)

// tunnelOrigins are the public addresses a tunnel can have: the Endpoint page
// pings them from the browser to tell whether the tunnel can be reached.
var tunnelOrigins = sync.OnceValue(func() string {
	out := "https://*.trycloudflare.com https://*.ts.net"
	if u, err := url.Parse(os.Getenv("TUNNEL_WORKER_URL")); err == nil && u.Scheme == "https" && u.Host != "" {
		out += " https://*." + u.Host
	}
	if u, err := url.Parse(os.Getenv("CLOUDFLARE_TUNNEL_URL")); err == nil && u.Scheme == "https" && u.Host != "" {
		out += " https://" + u.Host
	}
	return out
})

// cspFor builds the page's CSP: Next.js writes its bootstrap data as inline
// scripts, so each one is allowed by hash instead of 'unsafe-inline'.
func cspFor(html []byte) string {
	var hashes []string
	seen := map[string]bool{}
	for _, m := range inlineScript.FindAllSubmatch(html, -1) {
		if bytes.Contains(bytes.ToLower(m[1]), []byte("src=")) || len(m[2]) == 0 {
			continue
		}
		sum := sha256.Sum256(m[2])
		h := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
		if !seen[h] {
			seen[h] = true
			hashes = append(hashes, h)
		}
	}
	script := "script-src 'self' " + webUIExternal
	if len(hashes) > 0 {
		script += " " + strings.Join(hashes, " ")
	}
	return "default-src 'none'; " + script + "; " +
		"style-src 'self' 'unsafe-inline' " + webUIExternal + "; " +
		"font-src 'self' data: " + webUIExternal + "; " +
		"img-src 'self' data: blob: https:; media-src 'self' blob: data:; " +
		"connect-src 'self' " + webUIReads + " " + tunnelOrigins() + "; worker-src 'self' blob:; manifest-src 'self'; " +
		"frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
}

func (u *webUI) cspOf(name string) string {
	u.once.Do(func() {
		u.csp = map[string]string{}
		_ = fs.WalkDir(u.files, ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".html") {
				return nil
			}
			if b, err := fs.ReadFile(u.files, p); err == nil {
				u.csp[p] = cspFor(b)
			}
			return nil
		})
	})
	if c, ok := u.csp[name]; ok {
		return c
	}
	return cspFor(nil)
}

func (u *webUI) isDir(p string) bool {
	st, err := fs.Stat(u.files, p)
	return err == nil && st.IsDir()
}

func (u *webUI) isFile(p string) bool {
	st, err := fs.Stat(u.files, p)
	return err == nil && !st.IsDir()
}

// resolve maps a URL path to an exported file. A directory segment that does
// not exist falls back to the "__" placeholder exported for that dynamic route,
// so /dashboard/providers/openai/ is answered by dashboard/providers/__/.
// dir reports a directory without its trailing slash (to be redirected).
func (u *webUI) resolve(urlPath string) (name string, dir bool, ok bool) {
	clean := strings.Trim(path.Clean("/"+urlPath), "/")
	if clean == "" {
		return "index.html", false, true
	}
	segs := strings.Split(clean, "/")
	cur := ""
	for i, seg := range segs {
		next := path.Join(cur, seg)
		last := i == len(segs)-1
		switch {
		case last && u.isFile(next):
			return next, false, true
		case u.isDir(next):
			cur = next
		case !(last && isExportFile(seg)) && u.isDir(path.Join(cur, routePlaceholder)):
			cur = path.Join(cur, routePlaceholder)
		default:
			return "", false, false
		}
	}
	if u.isFile(path.Join(cur, "index.html")) {
		return path.Join(cur, "index.html"), !strings.HasSuffix(urlPath, "/"), true
	}
	return "", false, false
}

// isExportFile: names Next.js gives files inside a page folder (a missing one
// is a 404, not the placeholder page).
func isExportFile(seg string) bool {
	return strings.HasPrefix(seg, "__next.") || strings.HasSuffix(seg, ".txt") || strings.HasSuffix(seg, ".html")
}

// needsLogin: dashboard pages and their RSC payloads are for signed-in users.
func needsLogin(urlPath string) bool {
	return urlPath == "/dashboard" || strings.HasPrefix(urlPath, "/dashboard/")
}

func (s *Server) serveWebUI(w http.ResponseWriter, r *http.Request) {
	u := originalUI
	p := r.URL.Path
	if p == "/" {
		http.Redirect(w, r, "/dashboard/", http.StatusFound)
		return
	}
	if needsLogin(p) && !s.authorized(r) {
		to := "/login/"
		if _, ok := s.portalKey(r); ok { // signed in with an API key
			to = "/portal/"
		}
		http.Redirect(w, r, to, http.StatusFound)
		return
	}
	if isPortalPage(p) {
		if _, ok := s.portalKey(r); !ok {
			http.Redirect(w, r, "/login/?with=key", http.StatusFound)
			return
		}
	}
	if s.serveProviderImage(w, r) {
		return
	}
	name, dir, ok := u.resolve(p)
	if !ok {
		u.serveFile(w, r, "404.html", http.StatusNotFound)
		return
	}
	if dir {
		target := p + "/"
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
		return
	}
	u.serveFile(w, r, name, http.StatusOK)
}

func (u *webUI) serveFile(w http.ResponseWriter, r *http.Request, name string, status int) {
	b, err := fs.ReadFile(u.files, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	ctype := webTypes[path.Ext(name)]
	if ctype == "" {
		ctype = http.DetectContentType(b)
	}
	h.Set("Content-Type", ctype)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	if strings.HasPrefix(name, "_next/static/") {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "no-cache")
	}
	if strings.HasSuffix(name, ".html") {
		h.Set("Content-Security-Policy", u.cspOf(name))
		h.Set("X-Frame-Options", "DENY")
	}
	if status == http.StatusOK {
		f := u.prepare(name, ctype, b)
		tag := f.etag
		if f.gzip != nil {
			h.Add("Vary", "Accept-Encoding")
			// A range counts bytes of the plain file.
			if acceptsGzip(r) && r.Header.Get("Range") == "" {
				h.Set("Content-Encoding", "gzip")
				b, tag = f.gzip, tag+"-gz"
			}
		}
		h.Set("ETag", `"`+tag+`"`)
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(b))
		return
	}
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

// webTypes are the kinds of files in the export. Asking the mime package would
// ask the computer too: on Windows any program can change what the registry says
// about .svg or .css, and with nosniff a browser refuses a wrong type.
var webTypes = map[string]string{
	".css":         "text/css; charset=utf-8",
	".gif":         "image/gif",
	".html":        "text/html; charset=utf-8",
	".ico":         "image/x-icon",
	".jpg":         "image/jpeg",
	".js":          "text/javascript; charset=utf-8",
	".json":        "application/json",
	".png":         "image/png",
	".svg":         "image/svg+xml",
	".txt":         "text/x-component", // Next.js RSC payload
	".webmanifest": "application/manifest+json",
	".webp":        "image/webp",
	".woff2":       "font/woff2",
}

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		name, q, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(name), "gzip") {
			q = strings.ReplaceAll(q, " ", "")
			return q != "q=0" && !strings.HasPrefix(q, "q=0.000")
		}
	}
	return false
}
