package http

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/tunnel"
)

// tunnelHeaders are set by tunnel programs on proxied requests. Tunnel
// traffic reaches the gateway from 127.0.0.1, so loopback alone does not
// prove a request is local.
var tunnelHeaders = []string{"Cf-Connecting-Ip", "Cf-Ray", "Tailscale-Funnel-Request", "Tailscale-User-Login"}

// isTunnelRequest reports whether r arrived through a tunnel.
func (s *Server) isTunnelRequest(r *http.Request) bool {
	if s.Tunnel != nil && s.Tunnel.IsTunnelHost(r.Host) {
		return true
	}
	for _, h := range tunnelHeaders {
		if r.Header.Get(h) != "" {
			return true
		}
	}
	return false
}

// isLocal reports whether r comes from this machine: a direct loopback
// connection (not relayed by a tunnel or a reverse proxy) that was not made
// by a page of another site (9router dashboardGuard.js isLocalRequest).
func (s *Server) isLocal(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() || s.isTunnelRequest(r) || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-Ip") != "" {
		return false
	}
	if o := r.Header.Get("Origin"); o != "" {
		u, err := url.Parse(o)
		if err != nil {
			return false
		}
		if ip := net.ParseIP(u.Hostname()); !strings.EqualFold(u.Hostname(), "localhost") && (ip == nil || !ip.IsLoopback()) {
			return false
		}
	}
	return true
}

// isInferencePath: the public LLM API, under every prefix it is served at.
func isInferencePath(p string) bool {
	for _, pre := range []string{"/v1", "/v1beta", "/api/v1", "/api/v1beta", "/codex", "/responses"} {
		if p == pre || strings.HasPrefix(p, pre+"/") {
			return true
		}
	}
	return false
}

// remoteGate asks callers from other machines for a valid API key, whatever
// the "Require API key" setting says: that one is about this machine.
func (s *Server) remoteGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isInferencePath(r.URL.Path) && !s.isLocal(r) && !s.Chat.ValidKey(r.Context(), ExtractAPIKey(r)) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "API key required for remote API access"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// publicAPI are the management paths open without a session; a tunnel keeps
// them too (the dashboard pings /api/health through it).
func publicAPI(p string) bool {
	for _, pre := range []string{"/api/health", "/api/init", "/api/locale", "/api/auth/login", "/api/auth/logout", "/api/auth/status",
		"/api/auth/oidc", "/api/auth/saml", "/api/version", "/api/settings/require-login"} {
		if p == pre || strings.HasPrefix(p, pre+"/") {
			return true
		}
	}
	return false
}

// localOnly allows a request only from the machine itself.
func (s *Server) localOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.isLocal(r) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "Local only: this action is only available on the machine running the router"})
			return
		}
		next(w, r)
	}
}

// tunnelGuard blocks the dashboard and management API on tunnel hostnames
// unless tunnelDashboardAccess is on; the inference API stays reachable.
func (s *Server) tunnelGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		page := p == "/" || needsLogin(p) || isPortalPage(p)
		api := strings.HasPrefix(p, "/api/") && !isInferencePath(p) && !publicAPI(p)
		if (page || api) && s.isTunnelRequest(r) {
			st, err := s.Settings.Get(r.Context())
			if err != nil || !st.TunnelDashboardAccess {
				if page {
					http.Redirect(w, r, "/login", http.StatusTemporaryRedirect)
					return
				}
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "dashboard access via tunnel is disabled"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) registerTunnel(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/tunnel", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.Tunnel.Status())
	})
	check := s.localOnly(func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("provider")
		if name == "" {
			name = "tailscale"
		}
		out, err := s.Tunnel.Check(r.Context(), name)
		respondValue(w, http.StatusOK, out, err, func(m map[string]any) map[string]any { return m })
	})
	mux.HandleFunc("GET /api/tunnel/status", func(w http.ResponseWriter, r *http.Request) {
		// Original shape: { tunnel, tailscale, download }.
		running, percent := s.Tunnel.Download()
		out := map[string]any{"download": map[string]any{"downloading": running, "progress": percent}}
		for _, st := range s.Tunnel.Status() {
			switch st.Provider {
			case "cloudflare":
				out["tunnel"] = map[string]any{
					"enabled": st.Enabled && st.Running, "settingsEnabled": st.Enabled, "tunnelUrl": st.URL,
					"shortId": st.ShortID, "publicUrl": st.PublicURL, "running": st.Running,
				}
			case "tailscale":
				out["tailscale"] = map[string]any{
					"enabled": st.Enabled && st.Running, "settingsEnabled": st.Enabled, "tunnelUrl": st.URL,
					"running": st.Running, "loggedIn": st.Running,
				}
			}
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("GET /api/tunnel/{provider}/check", check)
	mux.HandleFunc("GET /api/tunnel/tailscale-check", check)
	// Exposing the machine is a local decision: enabling needs a local
	// request. A page that is closed meanwhile does not stop it.
	mux.HandleFunc("POST /api/tunnel/{provider}/enable", s.localOnly(func(w http.ResponseWriter, r *http.Request) {
		st, err := s.Tunnel.Enable(context.WithoutCancel(r.Context()), r.PathValue("provider"))
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, st)
	}))
	enable := func(name string) http.HandlerFunc {
		return s.localOnly(func(w http.ResponseWriter, r *http.Request) {
			st, err := s.Tunnel.Enable(context.WithoutCancel(r.Context()), name)
			if err != nil {
				tunnelError(w, err)
				return
			}
			switch {
			case st.AuthURL != "":
				writeJSON(w, http.StatusOK, map[string]any{"success": false, "needsLogin": true, "authUrl": st.AuthURL})
				return
			case st.EnableURL != "":
				writeJSON(w, http.StatusOK, map[string]any{"success": false, "funnelNotEnabled": true, "enableUrl": st.EnableURL})
				return
			}
			out := map[string]any{"success": true, "tunnelUrl": st.URL}
			if name == "cloudflare" {
				out["shortId"], out["publicUrl"] = st.ShortID, st.PublicURL
				select {
				case <-time.After(s.Tunnel.WarmUp):
				case <-r.Context().Done():
				}
			}
			writeJSON(w, http.StatusOK, out)
		})
	}
	mux.HandleFunc("POST /api/tunnel/enable", enable("cloudflare"))
	mux.HandleFunc("POST /api/tunnel/tailscale-enable", enable("tailscale"))
	// Installing software (and handling the sudo password) is local-only.
	install := s.localOnly(func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("provider")
		if name == "" {
			name = "tailscale"
		}
		var in struct {
			SudoPassword string `json:"sudoPassword"`
			Hostname     string `json:"hostname"`
		}
		if r.ContentLength != 0 {
			if err := decode(r, &in); err != nil {
				writeDomainError(w, err)
				return
			}
		}
		if in.SudoPassword == "" && s.MITM != nil {
			in.SudoPassword = s.MITM.SudoPassword(r.Context()) // given earlier for the MITM proxy
		}
		if name == "tailscale" && strings.TrimSpace(in.SudoPassword) == "" && needsSudo() {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Sudo password is required"})
			return
		}
		send := sseWriter(w)
		res, err := s.Tunnel.Install(r.Context(), name,
			tunnel.InstallOptions{SudoPassword: in.SudoPassword, Hostname: in.Hostname},
			func(msg string) { send("progress", map[string]string{"message": msg}) })
		in.SudoPassword = ""
		if err != nil {
			_, msg := errorStatus(err)
			send("error", map[string]string{"error": msg})
			return
		}
		send("done", map[string]any{"success": true, "authUrl": nullStr(res.AuthURL)})
	})
	mux.HandleFunc("POST /api/tunnel/{provider}/install", install)
	mux.HandleFunc("POST /api/tunnel/tailscale-install", install)
	mux.HandleFunc("POST /api/tunnel/{provider}/disable", s.localOnly(func(w http.ResponseWriter, r *http.Request) {
		st, err := s.Tunnel.Disable(context.WithoutCancel(r.Context()), r.PathValue("provider"))
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, st)
	}))
	disable := func(name string) http.HandlerFunc {
		return s.localOnly(func(w http.ResponseWriter, r *http.Request) {
			if _, err := s.Tunnel.Disable(context.WithoutCancel(r.Context()), name); err != nil {
				tunnelError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"success": true})
		})
	}
	mux.HandleFunc("POST /api/tunnel/disable", disable("cloudflare"))
	mux.HandleFunc("POST /api/tunnel/tailscale-disable", disable("tailscale"))
}

// tunnelError answers 500 with the program's own message, as the dashboard
// shows it.
func tunnelError(w http.ResponseWriter, err error) {
	_, msg := errorStatus(err)
	writeJSON(w, http.StatusInternalServerError, map[string]any{"error": msg})
}

// needsSudo: Homebrew and Windows install without the sudo password.
func needsSudo() bool {
	if runtime.GOOS != "darwin" {
		return runtime.GOOS != "windows"
	}
	_, err := exec.LookPath("brew")
	return err != nil
}

// sseWriter starts a server-sent-events response and returns a
// goroutine-safe function that writes one event.
func sseWriter(w http.ResponseWriter) func(event string, data any) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	fl, _ := w.(http.Flusher)
	var mu sync.Mutex
	return func(event string, data any) {
		mu.Lock()
		defer mu.Unlock()
		b, _ := json.Marshal(data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		if fl != nil {
			fl.Flush()
		}
	}
}
