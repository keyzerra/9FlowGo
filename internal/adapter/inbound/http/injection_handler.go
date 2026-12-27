package http

import (
	"net/http"

	"github.com/keyzerra/9FlowGo/internal/domain/injection"
)

// registerInjections serves the Prompt Injection page (9FlowGo only, 9router
// has none). Its test sends its questions to /api/dashboard/chat/completions.
func (s *Server) registerInjections(mux *http.ServeMux) {
	list := func(w http.ResponseWriter, r *http.Request, status int, saved *injection.Injection) {
		all, err := s.Injections.List(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		out := map[string]any{"injections": all}
		if saved != nil {
			out["saved"] = saved
		}
		writeJSON(w, status, out)
	}
	save := func(w http.ResponseWriter, r *http.Request) {
		in := injection.Injection{Enabled: true}
		if err := decode(r, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON body"})
			return
		}
		status := http.StatusCreated
		if in.ID = r.PathValue("id"); in.ID != "" {
			status = http.StatusOK
		}
		saved, err := s.Injections.Save(r.Context(), in)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		list(w, r, status, &saved)
	}
	mux.HandleFunc("GET /api/injections", func(w http.ResponseWriter, r *http.Request) { list(w, r, http.StatusOK, nil) })
	mux.HandleFunc("POST /api/injections", save)
	mux.HandleFunc("PUT /api/injections/{id}", save)
	mux.HandleFunc("DELETE /api/injections/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Injections.Delete(r.Context(), r.PathValue("id")); err != nil {
			writeDomainError(w, err)
			return
		}
		list(w, r, http.StatusOK, nil)
	})
}
