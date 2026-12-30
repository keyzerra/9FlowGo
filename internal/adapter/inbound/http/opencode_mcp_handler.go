package http

import (
	"net/http"

	"github.com/keyzerra/9FlowGo/internal/application/clitools"
)

// registerOpenCodeMCP serves the MCP list on the OpenCode page (9FlowGo only).
// A local MCP server is a program that OpenCode starts, so all of it is for the
// computer 9FlowGo runs on.
func (s *Server) registerOpenCodeMCP(mux *http.ServeMux) {
	const path = "/api/cli-tools/opencode-mcp"
	reply := func(w http.ResponseWriter, err error) {
		var list []clitools.OpenCodeMCP
		if err == nil {
			list, err = s.CLITools.OpenCodeMCPs()
		}
		if err != nil {
			writeCLIError(w, "opencode", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"servers": list})
	}
	change := func(fn func(r *http.Request) error) http.HandlerFunc {
		return s.localOnly(func(w http.ResponseWriter, r *http.Request) {
			s.openCodeMu.Lock()
			defer s.openCodeMu.Unlock()
			reply(w, fn(r))
		})
	}
	mux.HandleFunc("GET "+path, s.localOnly(func(w http.ResponseWriter, r *http.Request) { reply(w, nil) }))
	mux.HandleFunc("POST "+path, change(func(r *http.Request) error {
		var in clitools.OpenCodeMCPInput
		if err := decode(r, &in); err != nil {
			return err
		}
		return s.CLITools.AddOpenCodeMCP(in)
	}))
	mux.HandleFunc("PATCH "+path+"/{name}", change(func(r *http.Request) error {
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		return s.CLITools.SetOpenCodeMCP(r.PathValue("name"), in.Enabled)
	}))
	mux.HandleFunc("DELETE "+path+"/{name}", change(func(r *http.Request) error {
		return s.CLITools.RemoveOpenCodeMCP(r.PathValue("name"))
	}))
}
