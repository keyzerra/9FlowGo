package http

import (
	"crypto/subtle"
	"net/http"
	"os"
	"time"
)

// registerShutdown ports 9router api/shutdown: a dev-only endpoint that stops
// the server when called with "Authorization: Bearer $SHUTDOWN_SECRET".
// It is refused in production (NODE_ENV or APP_ENV = production) and when no
// secret is configured.
func (s *Server) registerShutdown(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/shutdown", func(w http.ResponseWriter, r *http.Request) {
		if os.Getenv("NODE_ENV") == "production" || os.Getenv("APP_ENV") == "production" {
			writeJSON(w, http.StatusForbidden, map[string]any{"success": false, "message": "Not allowed in production"})
			return
		}
		secret := os.Getenv("SHUTDOWN_SECRET")
		got := r.Header.Get("Authorization")
		if secret == "" || s.Shutdown == nil || subtle.ConstantTimeCompare([]byte(got), []byte("Bearer "+secret)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"success": false, "message": "Unauthorized"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Shutting down..."})
		time.AfterFunc(500*time.Millisecond, s.Shutdown)
	})
}
