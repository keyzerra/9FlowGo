package http

import (
	"errors"
	"net/http"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// registerFreepi serves the ad panel of the Freepi provider page.
func (s *Server) registerFreepi(mux *http.ServeMux) {
	fail := func(w http.ResponseWriter, err error) {
		if errors.Is(err, shared.ErrNotFound) || errors.Is(err, shared.ErrInvalid) {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
	}
	// Asked by the page while it is visible: which accounts need an ad now.
	mux.HandleFunc("GET /api/freepi/waiting", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"accounts": s.Chat.FreepiWaiting()})
	})
	mux.HandleFunc("GET /api/freepi/{id}/ad", func(w http.ResponseWriter, r *http.Request) {
		ad, err := s.Chat.FreepiAd(r.Context(), r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ad": ad})
	})
	mux.HandleFunc("POST /api/freepi/{id}/ad/seen", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ID string `json:"id"`
		}
		if err := decode(r, &in); err != nil || in.ID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Missing ad id"})
			return
		}
		if err := s.Chat.FreepiAdSeen(r.Context(), r.PathValue("id"), in.ID); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	})
}
