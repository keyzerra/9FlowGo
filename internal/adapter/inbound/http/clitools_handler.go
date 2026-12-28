package http

import (
	"net/http"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/clitools"
)

func (s *Server) registerCLITools(mux *http.ServeMux) {
	svc := s.CLITools
	mux.HandleFunc("GET /api/cli-tools", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, svc.All())
	})
	s.registerCLIToolsCompat(mux)
	s.registerOdysseus(mux)
	s.registerToolbox(mux)
	mux.HandleFunc("GET /api/cli-tools/codex-profiles", func(w http.ResponseWriter, r *http.Request) {
		ps, err := svc.CodexProfiles()
		respondValue(w, http.StatusOK, ps, err, func(ps []clitools.CodexProfile) any { return map[string]any{"profiles": ps} })
	})
	mux.HandleFunc("POST /api/cli-tools/codex-profiles", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Name, Model string }
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		p, err := svc.SaveCodexProfile(in.Name, in.Model)
		if err != nil {
			writeCLIError(w, "codex", err)
			return
		}
		respondValue(w, http.StatusOK, p, err, func(p clitools.CodexProfile) any { return map[string]any{"success": true, "profile": p} })
	})
	mux.HandleFunc("DELETE /api/cli-tools/codex-profiles", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Name string }
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		if err := svc.DeleteCodexProfile(in.Name); err != nil {
			writeCLIError(w, "codex", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Profile " + strings.ToLower(strings.TrimSpace(in.Name)) + " deleted"})
	})
	mux.HandleFunc("GET /api/cli-tools/hermes-profiles", func(w http.ResponseWriter, r *http.Request) {
		ps, err := svc.HermesProfiles()
		respondValue(w, http.StatusOK, ps, err, func(ps []clitools.HermesProfile) any { return map[string]any{"profiles": ps} })
	})
	// forTool picks the Hermes profile from ?profile= (other tools ignore it).
	forTool := func(w http.ResponseWriter, r *http.Request) (*clitools.Service, bool) {
		if r.PathValue("tool") != "hermes" || r.URL.Query().Get("profile") == "" {
			return svc, true
		}
		ps, err := svc.ForHermesProfile(r.URL.Query().Get("profile"))
		if err != nil {
			writeDomainError(w, err)
			return nil, false
		}
		return ps, true
	}
	// devin-settings (guide-only tool): reports whether the local `devin`
	// binary is installed. Nothing is written; the CLI holds its own auth.
	mux.HandleFunc("GET /api/cli-tools/devin-settings", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, clitools.DevinDetect(svc.Env))
	})
	mux.HandleFunc("GET /api/cli-tools/{tool}", func(w http.ResponseWriter, r *http.Request) {
		if s.cliCompat(w, r) || r.PathValue("tool") == "cowork" && !s.coworkAllowed(w, r) {
			return
		}
		svc, ok := forTool(w, r)
		if !ok {
			return
		}
		st, err := svc.Status(r.PathValue("tool"))
		respondValue(w, http.StatusOK, st, err, func(s clitools.Status) clitools.Status { return s })
	})
	mux.HandleFunc("POST /api/cli-tools/{tool}", func(w http.ResponseWriter, r *http.Request) {
		if s.cliCompat(w, r) || r.PathValue("tool") == "cowork" && !s.coworkAllowed(w, r) {
			return
		}
		var in struct {
			clitools.Params
			LocalPlugins []string `json:"localPlugins"`
		}
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		svc, ok := forTool(w, r)
		if !ok {
			return
		}
		p := in.Params
		if len(in.LocalPlugins) > 0 {
			if err := s.expandLocalPlugins(&p, in.LocalPlugins); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		st, err := svc.Apply(r.Context(), r.PathValue("tool"), p)
		respondValue(w, http.StatusOK, st, err, func(s clitools.Status) clitools.Status { return s })
	})
	mux.HandleFunc("DELETE /api/cli-tools/{tool}", func(w http.ResponseWriter, r *http.Request) {
		if s.cliCompat(w, r) || r.PathValue("tool") == "cowork" && !s.coworkAllowed(w, r) {
			return
		}
		svc, ok := forTool(w, r)
		if !ok {
			return
		}
		st, err := svc.Reset(r.PathValue("tool"))
		respondValue(w, http.StatusOK, st, err, func(s clitools.Status) clitools.Status { return s })
	})
}
