package http

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/clitools"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// /api/cli-tools/{tool}-settings in the shape of the original dashboard
// (9router src/app/api/cli-tools). The {tool} routes keep 9FlowGo's own shape.

func writeCLIError(w http.ResponseWriter, name string, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, shared.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, shared.ErrInvalid):
		status = http.StatusBadRequest
	}
	if clitools.ErrorObject(name) {
		writeJSON(w, status, map[string]any{"error": map[string]any{"message": oauthMessage(err)}})
		return
	}
	writeJSON(w, status, map[string]any{"error": oauthMessage(err)})
}

// coworkAllowed: as in the original, a signed-in admin may set up the tools
// from any device, but Cowork's files hold keys that stay on this machine.
func (s *Server) coworkAllowed(w http.ResponseWriter, r *http.Request) bool {
	if s.isLocal(r) {
		return true
	}
	writeJSON(w, http.StatusForbidden, map[string]any{"error": "Local only: open the dashboard on the machine that runs the router"})
	return false
}

// cliCompat answers r when tool is a dashboard "{name}-settings" route.
func (s *Server) cliCompat(w http.ResponseWriter, r *http.Request) bool {
	name, ok := strings.CutSuffix(r.PathValue("tool"), "-settings")
	if !ok || !clitools.DashboardTool(name) {
		return false
	}
	if name == "cowork" && !s.coworkAllowed(w, r) {
		return true
	}
	if name == "opencode" && r.Method != http.MethodGet {
		s.openCodeMu.Lock()
		defer s.openCodeMu.Unlock()
	}
	svc := s.CLITools
	pick := func(profile string) bool {
		if name != "hermes" || profile == "" || profile == "default" {
			return true
		}
		ps, err := svc.ForHermesProfile(profile)
		if err != nil {
			writeCLIError(w, name, err)
			return false
		}
		svc = ps
		return true
	}
	profile := r.URL.Query().Get("profile")
	reply := func(v map[string]any, err error) {
		if err != nil {
			writeCLIError(w, name, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
	}

	switch r.Method {
	case http.MethodGet:
		if pick(profile) {
			reply(svc.DashboardStatus(name))
		}
	case http.MethodPost:
		var in clitools.DashboardInput
		if err := decode(r, &in); err != nil {
			writeCLIError(w, name, fmt.Errorf("%w: Invalid JSON body", shared.ErrInvalid))
			return true
		}
		if !pick(firstNonEmptyStr(in.Profile, profile)) {
			return true
		}
		if name == "cowork" && in.Plugins == nil { // [] means none
			in.Plugins = clitools.DefaultPlugins()
		}
		p := clitools.Params{MCPServers: append([]clitools.MCPServer{}, in.Plugins...)}
		if len(in.LocalPlugins) > 0 {
			if err := s.expandLocalPlugins(&p, in.LocalPlugins); err != nil {
				writeCLIError(w, name, fmt.Errorf("%w: %v", shared.ErrInvalid, err))
				return true
			}
		}
		for _, c := range in.CustomPlugins {
			c.Custom, c.OAuth, c.ToolNames = true, false, nil
			p.MCPServers = append(p.MCPServers, c)
		}
		reply(svc.DashboardApply(r.Context(), name, in, p.MCPServers))
	case http.MethodDelete:
		var in struct {
			Profile string `json:"profile"`
		}
		_ = decode(r, &in) // the body is optional
		if pick(firstNonEmptyStr(in.Profile, profile)) {
			reply(svc.DashboardReset(name, r.URL.Query().Get("model")))
		}
	}
	return true
}

func (s *Server) registerCLIToolsCompat(mux *http.ServeMux) {
	s.registerOpenCodeMCP(mux)
	mux.HandleFunc("PATCH /api/cli-tools/opencode-settings", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Clear any `json:"clearActiveModel"`
		}
		if err := decode(r, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON body"})
			return
		}
		s.openCodeMu.Lock()
		defer s.openCodeMu.Unlock()
		out, err := s.CLITools.ClearOpenCodeModel(in.Clear == true)
		if err != nil {
			writeCLIError(w, "opencode", err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("GET /api/cli-tools/all-statuses", func(w http.ResponseWriter, r *http.Request) {
		out := map[string]any{"devin": clitools.DevinDetect(s.CLITools.Env)}
		for _, name := range clitools.DashboardTools() {
			st, err := s.CLITools.DashboardStatus(name)
			if err != nil {
				out[name] = nil
				continue
			}
			if name == "cowork" && !s.isLocal(r) {
				delete(st, "config") // it holds the key; the list only needs the state
			}
			out[name] = st
		}
		if s.Odysseus != nil {
			if st, err := s.Odysseus.Status(r.Context()); err == nil {
				st.Local = nil // the card asks for it itself
				out["odysseus"] = st
			}
		}
		writeJSON(w, http.StatusOK, out)
	})
}
