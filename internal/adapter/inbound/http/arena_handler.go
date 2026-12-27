package http

import (
	"net/http"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/arena"
)

// registerArena serves the Battle Model Arena page (9FlowGo only, 9router has
// none). The answers themselves come from /api/dashboard/chat/completions.
func (s *Server) registerArena(mux *http.ServeMux) {
	board := func(w http.ResponseWriter, r *http.Request, extra map[string]any) {
		b, err := s.Arena.Board(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		out := map[string]any{"standings": b.Standings, "battles": b.Battles, "total": b.Total}
		for k, v := range extra {
			out[k] = v
		}
		writeJSON(w, http.StatusOK, out)
	}
	mux.HandleFunc("GET /api/arena", func(w http.ResponseWriter, r *http.Request) { board(w, r, nil) })

	// The models a random opponent is drawn from: every usable chat model,
	// without combos and aliases, which stand for other models.
	mux.HandleFunc("GET /api/arena/models", func(w http.ResponseWriter, r *http.Request) {
		models, err := s.Models.List(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		ids := []string{}
		for _, m := range models {
			if strings.Contains(m.ID, "/") {
				ids = append(ids, m.ID)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"models": ids})
	})

	mux.HandleFunc("POST /api/arena", func(w http.ResponseWriter, r *http.Request) {
		var in arena.Battle
		if err := decode(r, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON body"})
			return
		}
		saved, err := s.Arena.Vote(r.Context(), in)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		board(w, r, map[string]any{"battle": saved})
	})
	remove := func(w http.ResponseWriter, r *http.Request) {
		if err := s.Arena.Delete(r.Context(), r.PathValue("id")); err != nil {
			writeDomainError(w, err)
			return
		}
		board(w, r, nil)
	}
	mux.HandleFunc("DELETE /api/arena", remove)
	mux.HandleFunc("DELETE /api/arena/{id}", remove)

	// Benchmark tab: the page runs the tasks and checks the answers, and the
	// results are kept here.
	benchmarks := func(w http.ResponseWriter, r *http.Request) {
		list, err := s.Arena.Benchmarks(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"benchmarks": list})
	}
	mux.HandleFunc("GET /api/arena/benchmarks", benchmarks)
	mux.HandleFunc("POST /api/arena/benchmarks", func(w http.ResponseWriter, r *http.Request) {
		var in arena.Benchmark
		if err := decode(r, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON body"})
			return
		}
		if err := s.Arena.SaveBenchmark(r.Context(), in); err != nil {
			writeDomainError(w, err)
			return
		}
		benchmarks(w, r)
	})
	mux.HandleFunc("DELETE /api/arena/benchmarks", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Arena.ClearBenchmarks(r.Context()); err != nil {
			writeDomainError(w, err)
			return
		}
		benchmarks(w, r)
	})
}
