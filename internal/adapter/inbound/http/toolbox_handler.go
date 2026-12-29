package http

import (
	"context"
	"net/http"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/toolbox"
)

// Toolbox installs, updates and removes the tools of the CLI Tools page.
type Toolbox interface {
	Tools() map[string]toolbox.Tool
	Tool(id string) toolbox.Tool
	Data(id string) []toolbox.Folder
	Latest(ctx context.Context, id string) (toolbox.Versions, error)
	Run(id, action string, data bool) error
}

// registerToolbox: only from this computer, because it runs programs on it.
func (s *Server) registerToolbox(mux *http.ServeMux) {
	const path = "/api/cli-tools/installer"
	mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		if s.Toolbox == nil || !s.isLocal(r) {
			writeJSON(w, http.StatusOK, map[string]any{"available": false, "tools": map[string]any{}})
			return
		}
		if id := r.URL.Query().Get("latest"); id != "" {
			v, err := s.Toolbox.Latest(r.Context(), id)
			if err != nil {
				writeJSON(w, http.StatusBadGateway, map[string]any{"error": oauthMessage(err)})
				return
			}
			writeJSON(w, http.StatusOK, v)
			return
		}
		if id := r.URL.Query().Get("data"); id != "" { // what "uninstall" with "data" removes
			writeJSON(w, http.StatusOK, map[string]any{"available": true, "data": s.Toolbox.Data(id)})
			return
		}
		if id := r.URL.Query().Get("tool"); id != "" {
			writeJSON(w, http.StatusOK, map[string]any{"available": true, "tools": map[string]any{id: s.Toolbox.Tool(id)}})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"available": true, "tools": s.Toolbox.Tools()})
	})
	mux.HandleFunc("POST "+path, s.localOnly(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Tool, Action string
			Data         bool // uninstall: the settings and conversations too
		}
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		if s.Toolbox == nil {
			writeJSON(w, http.StatusNotImplemented, map[string]any{"error": "Tools cannot be installed here"})
			return
		}
		if in.Action == "uninstall" && !in.Data {
			s.takeKeyOut(in.Tool)
		}
		if err := s.Toolbox.Run(in.Tool, in.Action, in.Data); err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"available": true, "tools": map[string]any{in.Tool: s.Toolbox.Tool(in.Tool)}})
	}))
}

// takeKeyOut removes our address and key from the settings of a tool that is
// about to go, as Reset does. Settings that another app reads too stay: that
// app may go on using 9FlowGo. It is no reason not to uninstall when it fails.
func (s *Server) takeKeyOut(id string) {
	t := s.Toolbox.Tool(id)
	if !t.Managed || t.SharedWith != "" || t.Job != nil && t.Job.Running || s.CLITools == nil {
		return
	}
	if err := s.CLITools.TakeOut(id); err != nil && s.Logger != nil {
		s.Logger.Warn("the settings of " + id + " still have 9FlowGo's key: " + err.Error())
	}
}
