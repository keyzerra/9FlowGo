package http

import (
	"net/http"
)

// notBuiltCSP: the placeholder page has no script and one inline style block.
const notBuiltCSP = "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

const notBuiltPage = `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>9FlowGo</title>
<style>body{font:15px/1.5 system-ui,sans-serif;background:#141414;color:#e5e5e5;display:grid;place-items:center;min-height:100vh;margin:0}
main{max-width:34rem;padding:2rem}code{background:#262626;padding:.1rem .35rem;border-radius:4px}h1{font-size:1.3rem}</style>
</head><body><main>
<h1>The dashboard is not built into this binary</h1>
<p>9FlowGo is running and its API works, but this binary was built without the dashboard.</p>
<p>Build it with <code>make build</code> (runs <code>make webui</code>, which needs Node.js), then restart the router.</p>
</main></body></html>`

// registerDashboard serves the original 9router dashboard, built into webui/
// by `make webui`. The page holds no data: every call goes to /api with the
// session cookie. A binary built without it answers every page with a short
// notice.
func (s *Server) registerDashboard(mux *http.ServeMux) {
	// Method-less catch-all: "GET /" would conflict with "/api/".
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}
		if originalUI.built() {
			s.serveWebUI(w, r)
			return
		}
		// Without the dashboard every page (/, /login/, /dashboard/...) gets the notice.
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", notBuiltCSP)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(notBuiltPage))
	})
}
