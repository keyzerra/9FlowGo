package http

import (
	"net/http"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/dashauth"
	"github.com/keyzerra/9FlowGo/internal/domain/access"
)

// The portal: what the holder of an API key sees after signing in with it
// (9FlowGo only). It has a cookie of its own and these routes only. Nothing
// here takes a key id from the request; it is always the one of the session.

const portalCookie = "portal_token"

func (s *Server) portalKey(r *http.Request) (*access.APIKey, bool) {
	if s.Auth == nil {
		return nil, false
	}
	c, err := r.Cookie(portalCookie)
	if err != nil || c.Value == "" {
		return nil, false
	}
	k, ok := s.Auth.VerifyKey(r.Context(), c.Value)
	if !ok || k.ID == "" || !s.sameOrigin(r) {
		return nil, false
	}
	return k, true
}

// isPortalPage: the portal's pages and their payloads.
func isPortalPage(p string) bool { return p == "/portal" || strings.HasPrefix(p, "/portal/") }

func (s *Server) registerPortal(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/auth/key", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !s.sameOrigin(r) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "cross-origin login refused"})
			return
		}
		var in struct {
			Key string `json:"apiKey"`
		}
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		token, err := s.Auth.KeyLogin(r.Context(), ClientIP(r), strings.TrimSpace(in.Key))
		if err != nil {
			writeSignInError(w, err)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: portalCookie, Value: token, Path: "/", HttpOnly: true,
			Secure: s.secureCookie(r), SameSite: http.SameSiteLaxMode, MaxAge: int(dashauth.SessionTTL.Seconds())})
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	})
	mux.HandleFunc("POST /api/portal/logout", func(w http.ResponseWriter, r *http.Request) {
		if s.sameOrigin(r) {
			clearCookie(w, portalCookie, "/")
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	})

	get := func(path string, h func(w http.ResponseWriter, r *http.Request, k *access.APIKey)) {
		mux.HandleFunc("GET /api/portal/"+path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			k, ok := s.portalKey(r)
			if !ok {
				writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
				return
			}
			h(w, r, k)
		})
	}
	get("key", func(w http.ResponseWriter, r *http.Request, k *access.APIKey) {
		writeJSON(w, http.StatusOK, map[string]any{"name": k.Name, "hint": portalKeyHint(k.Key), "createdAt": k.CreatedAt,
			"expiresAt": k.ExpiresAt, "restricted": k.Restricted, "limitStatus": s.keyLimitStatus(r.Context(), k)})
	})
	// The key in full, only when the holder asks to see or copy it.
	get("secret", func(w http.ResponseWriter, _ *http.Request, k *access.APIKey) {
		writeJSON(w, http.StatusOK, map[string]any{"key": k.Key})
	})
	get("usage", func(w http.ResponseWriter, r *http.Request, k *access.APIKey) {
		v, err := s.Usage.KeyReport(r.Context(), k.ID, firstNonEmptyStr(r.URL.Query().Get("period"), "7d"))
		respondValue(w, http.StatusOK, v, err, same)
	})
	get("models", func(w http.ResponseWriter, r *http.Request, k *access.APIKey) {
		models, err := s.Models.List(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		visible, out := s.Chat.ModelFilter(r.Context(), k.Key), []map[string]any{}
		for _, m := range models {
			if !visible(m) {
				continue
			}
			e := map[string]any{"id": m.ID, "combo": m.OwnedBy == "combo", "context": nil}
			if m.Caps != nil {
				e["context"] = m.Caps["contextWindow"]
			}
			out = append(out, e)
		}
		writeJSON(w, http.StatusOK, map[string]any{"models": out})
	})
}

// portalKeyHint shows enough of a key to recognise it.
func portalKeyHint(key string) string {
	if len(key) < 16 {
		return "****"
	}
	return key[:6] + "…" + key[len(key)-4:]
}
