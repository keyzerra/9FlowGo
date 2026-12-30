// Package http is the driving adapter: it maps HTTP requests to use cases.
package http

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/terminal"
	"github.com/keyzerra/9FlowGo/internal/application/arena"
	"github.com/keyzerra/9FlowGo/internal/application/clitools"
	"github.com/keyzerra/9FlowGo/internal/application/dashauth"
	"github.com/keyzerra/9FlowGo/internal/application/gateway"
	"github.com/keyzerra/9FlowGo/internal/application/injection"
	"github.com/keyzerra/9FlowGo/internal/application/management"
	"github.com/keyzerra/9FlowGo/internal/application/oauthflow"
	"github.com/keyzerra/9FlowGo/internal/application/odysseus"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/application/tunnel"
	"github.com/keyzerra/9FlowGo/internal/application/version"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// MaxBodyBytes caps request bodies (images in base64 can be large).
const MaxBodyBytes = 32 << 20

// Server holds the use cases the HTTP layer drives.
type Server struct {
	// Shutdown, when set together with SHUTDOWN_SECRET (and not in
	// production), lets POST /api/shutdown stop the process (dev tooling).
	Shutdown func()

	// settingsMu makes one settings change wait for another: each reads all
	// settings, changes some and stores all of them.
	settingsMu sync.Mutex
	// openCodeMu does the same for the config of OpenCode.
	openCodeMu sync.Mutex

	loopback    loopbackServers // fixed-port OAuth callback listeners
	oauthLogins oauthSessions   // logins started by the original dashboard

	Chat         *gateway.ChatService
	Models       *gateway.ModelsService
	Connections  *management.ConnectionService
	Combos       *management.ComboService
	Aliases      *management.AliasService
	Nodes        *management.NodeService
	Keys         *management.KeyService
	Settings     *management.SettingsService
	Usage        *management.UsageService
	ModelAdmin   *management.ModelService // optional: /api/models management
	Logs         LogConsole               // optional: dashboard console log
	MCP          MCPBridge                // optional: stdio MCP plugins over SSE
	MCPToken     string                   // bridge token for /api/mcp/* (Cowork)
	LocalPort    int                      // port for local bridge URLs
	Headroom     HeadroomManager          // optional: local Headroom proxy process
	Backup       DatabaseBackup           // optional: /api/settings/database
	DatabasePath string                   // shown on the settings page
	// Restore9router replaces the configuration with a 9router backup file.
	Restore9router func(ctx context.Context, payload map[string]any) (any, error)
	Pxpipe         Pxpipe          // optional: pxpipe monitor
	MITM           port.MITM       // optional: interception proxy for IDE tools
	Imports        ImportEndpoints // upstream URLs for credential imports (defaults when empty)
	// TranslatorDir holds the translator console's workspace files.
	TranslatorDir string
	CatalogSync   interface { // optional: models.dev sync
		Sync(ctx context.Context) (map[string]any, error)
		State() map[string]any
	}
	DefaultPrices func() any                   // optional: built-in prices for the price editor
	ProxyPools    *management.ProxyPoolService // optional
	CLITools      *clitools.Service            // optional
	Odysseus      *odysseus.Service            // optional
	Toolbox       Toolbox                      // optional: installs the coding tools
	Tunnel        *tunnel.Service              // optional
	Version       *version.Service             // optional
	Terminal      *terminal.Manager            // optional: shells of the Terminal page
	Arena         *arena.Service               // optional: votes of the Battle Model Arena page
	Injections    *injection.Service           // optional: the Prompt Injection page
	Auth          *dashauth.Service            // optional: dashboard login (password / OIDC)
	// CookieSecure forces the Secure flag on session cookies (AUTH_COOKIE_SECURE).
	CookieSecure bool
	Catalog      interface {
		ListJSON() any
		Lookup(string) (catalog.Provider, bool)
	}
	OAuth      *oauthflow.Service // optional
	PublicURL  string             // optional, for OAuth redirect URIs
	AdminToken string
	StopWord   string // ends the program, from this computer only (/api/local/stop)
	Logger     *slog.Logger
}

// Handler builds the full router.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "app": "9flow-go"}) // the command line looks for the name
	})

	// Inference API (also under /api/v1 like the Next.js rewrite).
	// "/v1/v1" serves clients configured with a base URL already ending in
	// /v1 (Claude Code appends /v1 itself), like the original's rewrite.
	for _, prefix := range []string{"/v1", "/api/v1", "/v1/v1"} {
		mux.HandleFunc("POST "+prefix+"/chat/completions", s.chatHandler(shared.FormatOpenAI))
		mux.HandleFunc("POST "+prefix+"/messages", s.chatHandler(shared.FormatClaude))
		mux.HandleFunc("POST "+prefix+"/responses", s.chatHandler(shared.FormatOpenAIResponses))
		mux.HandleFunc("POST "+prefix+"/messages/count_tokens", s.countTokens)
		mux.HandleFunc("POST "+prefix+"/embeddings", s.mediaJSON(gateway.EndpointEmbeddings))
		mux.HandleFunc("POST "+prefix+"/images/generations", s.mediaJSON(gateway.EndpointImages))
		mux.HandleFunc("POST "+prefix+"/audio/speech", s.mediaJSON(gateway.EndpointSpeech))
		mux.HandleFunc("POST "+prefix+"/systemone", s.mediaJSON(gateway.EndpointSystemOne))
		mux.HandleFunc("POST "+prefix+"/audio/transcriptions", s.transcriptions)
		mux.HandleFunc("GET "+prefix, s.listModels)
		mux.HandleFunc("GET "+prefix+"/models", s.listModels)
		mux.HandleFunc("GET "+prefix+"/models/info", s.modelInfo)
		mux.HandleFunc("GET "+prefix+"/models/{rest...}", s.modelByPath)
		mux.HandleFunc("POST "+prefix+"/videos/{action}", s.videoCreate)
		mux.HandleFunc("GET "+prefix+"/videos/{id}", s.videoGet)
		mux.HandleFunc("POST "+prefix+"/search", s.providerJSON(gateway.EndpointSearch))
		mux.HandleFunc("POST "+prefix+"/web/fetch", s.providerJSON(gateway.EndpointFetch))
		mux.HandleFunc("GET "+prefix+"/audio/voices", s.voices)
		mux.HandleFunc("POST "+prefix+"/responses/compact", s.chatHandlerWith(shared.FormatOpenAIResponses, compactPrepare))
		mux.HandleFunc("POST "+prefix+"/api/chat", s.ollamaChat)
	}
	// Codex-style aliases of the Responses endpoint (original rewrites).
	mux.HandleFunc("POST /responses", s.chatHandler(shared.FormatOpenAIResponses))
	mux.HandleFunc("POST /codex/{rest...}", s.chatHandler(shared.FormatOpenAIResponses))
	// Gemini-native clients.
	for _, prefix := range []string{"/v1beta", "/api/v1beta"} {
		mux.HandleFunc("GET "+prefix+"/models", s.geminiModels)
		mux.HandleFunc("POST "+prefix+"/models/{rest...}", s.chatHandlerWith(shared.FormatGemini, geminiPrepare))
	}

	mux.HandleFunc("GET /oauth/callback", s.oauthCallback)
	if s.Auth != nil {
		s.registerAuth(mux)
		s.registerPortal(mux)
	}
	s.registerDashboard(mux)
	s.registerShutdown(mux)

	// Management API.
	admin := http.NewServeMux()
	s.registerMCP(mux)
	s.registerSettingsPublic(mux)
	s.registerSettingsAdmin(admin)
	s.registerOAuthImports(admin)
	s.registerSkills(mux, admin)
	s.registerMCPAdmin(admin)
	s.registerHeadroom(admin)
	s.registerTTSAdmin(admin)
	s.registerModels(admin)
	s.registerTranslator(admin)
	s.registerManagement(admin)
	if s.Connections != nil {
		s.registerProvidersClient(admin)
		s.registerWebLogin(admin)
	}
	if s.ProxyPools != nil {
		s.registerProxyPools(admin)
	}
	if s.OAuth != nil {
		s.registerOAuth(admin)
		s.registerOAuthCompat(admin)
	}
	if s.CLITools != nil {
		s.registerCLITools(admin)
	}
	if s.MITM != nil {
		s.registerMITM(admin)
	}
	if s.Tunnel != nil {
		s.registerTunnel(admin)
	}
	if s.Arena != nil {
		s.registerArena(admin)
	}
	if s.Injections != nil {
		s.registerInjections(admin)
	}
	s.registerFreepi(admin)
	if s.Terminal != nil {
		s.registerTerminal(admin)
	}
	if s.Version != nil {
		admin.HandleFunc("GET /api/version", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, s.Version.Info(r.Context()))
		})
		// Whether the dashboard has yet to show what is new. Apart from the route
		// above, which may wait for the internet.
		admin.HandleFunc("GET /api/version/seen", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"justUpdated": s.Version.JustUpdated()})
		})
		admin.HandleFunc("POST /api/version/seen", func(w http.ResponseWriter, r *http.Request) {
			if err := s.Version.MarkSeen(); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"success": true})
		})
		// Replacing the binary is local-only, like other host changes.
		admin.HandleFunc("POST /api/version/update", s.localOnly(func(w http.ResponseWriter, r *http.Request) {
			send := sseWriter(w)
			v, err := s.Version.Update(r.Context(), r.URL.Query().Get("restart") != "0", func(m string) { send("progress", map[string]string{"message": m}) })
			if err != nil {
				send("error", map[string]string{"error": err.Error()})
				return
			}
			send("done", map[string]any{"success": true, "version": v, "updated": v != ""})
		}))
	}
	// 9router api/version/shutdown: stop the app so its binary
	// can be replaced by a manual update. The MITM proxy runs the same
	// binary and is ended first.
	admin.HandleFunc("POST /api/version/shutdown", func(w http.ResponseWriter, r *http.Request) {
		if s.Shutdown == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"success": false, "message": "shutdown is not available"})
			return
		}
		if s.MITM != nil { // release the binary
			s.MITM.KillByPIDFile()
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Shutting down for manual update..."})
		time.AfterFunc(500*time.Millisecond, s.Shutdown)
	})
	mux.HandleFunc("POST /api/local/stop", s.stopLocally)
	mux.Handle("/api/", s.requireAdmin(admin))

	return s.accessLog(s.mimoProxyMiddleware(s.tunnelGuard(s.remoteGate(mux))))
}

// requireAdmin protects the management API: the static ADMIN_TOKEN bearer
// (automation) or a dashboard session cookie.
func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.authorized(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) { r.status = code; r.ResponseWriter.WriteHeader(code) }

// Unwrap lets a websocket take over the connection.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		s.Logger.Debug("http", "method", r.Method, "path", r.URL.Path, "status", rec.status,
			"ip", ClientIP(r), "ms", time.Since(start).Milliseconds())
	})
}

// ClientIP returns the caller's IP from the TCP peer. X-Forwarded-For is trusted
// only when the peer is a loopback reverse proxy (same rule as custom-server.js),
// so a remote client cannot spoof its address.
func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if cand := net.ParseIP(strings.TrimSpace(parts[len(parts)-1])); cand != nil {
				return cand.String()
			}
		} else if cand := net.ParseIP(strings.TrimSpace(r.Header.Get("X-Real-Ip"))); cand != nil {
			return cand.String()
		}
	}
	return host
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, MaxBodyBytes))
	if err := dec.Decode(v); err != nil {
		return errors.Join(shared.ErrInvalid, err)
	}
	return nil
}

// writeDomainError maps domain errors to management API responses.
func writeDomainError(w http.ResponseWriter, err error) {
	status, msg := errorStatus(err)
	writeJSON(w, status, map[string]any{"error": msg})
}

// errorStatus maps a domain or gateway error to a status and message;
// unexpected errors become a bare "internal error".
func errorStatus(err error) (int, string) {
	var ge *gateway.Error
	if errors.As(err, &ge) {
		return ge.Status, ge.Message
	}
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, shared.ErrInvalid):
		status = http.StatusBadRequest
	case errors.Is(err, shared.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, shared.ErrConflict):
		status = http.StatusConflict
	case errors.Is(err, shared.ErrUnauthorized):
		status = http.StatusUnauthorized
	case errors.Is(err, shared.ErrForbidden):
		status = http.StatusForbidden
	case errors.Is(err, shared.ErrUnavailable):
		status = http.StatusBadGateway
	case errors.Is(err, shared.ErrTooManyRequests):
		status = http.StatusTooManyRequests
	}
	if status == http.StatusInternalServerError {
		return status, "internal error"
	}
	msg := err.Error()
	for _, kind := range []error{shared.ErrInvalid, shared.ErrNotFound, shared.ErrConflict, shared.ErrUnauthorized,
		shared.ErrForbidden, shared.ErrUnavailable, shared.ErrTooManyRequests} {
		// The status already says the kind; people read the rest.
		for _, sep := range []string{"\n", ": "} {
			if rest, ok := strings.CutPrefix(msg, kind.Error()+sep); ok && rest != "" {
				return status, rest
			}
		}
	}
	return status, msg
}
