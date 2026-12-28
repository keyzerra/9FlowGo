package http

import (
	"errors"
	"net/http"

	"github.com/keyzerra/9FlowGo/internal/application/odysseus"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// registerOdysseus: the Odysseus card of the CLI Tools page. Every answer that
// changes something carries the new status.
func (s *Server) registerOdysseus(mux *http.ServeMux) {
	svc := s.Odysseus
	if svc == nil {
		return
	}
	reply := func(w http.ResponseWriter, r *http.Request, err error) {
		var st odysseus.Status
		if err == nil {
			st, err = svc.Status(r.Context())
			if !s.isLocal(r) {
				st.Local = nil
			}
		}
		switch {
		case err == nil:
			writeJSON(w, http.StatusOK, st)
		case errors.Is(err, odysseus.ErrCode):
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "needsCode": true})
		// Not 401: the dashboard takes that for its own session.
		case errors.Is(err, odysseus.ErrSignIn), errors.Is(err, odysseus.ErrForbidden):
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "needsSignIn": true})
		case errors.Is(err, shared.ErrConflict):
			writeJSON(w, http.StatusConflict, map[string]any{"error": oauthMessage(err)})
		case errors.Is(err, odysseus.ErrUnreachable):
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		default:
			writeCLIError(w, "odysseus", err)
		}
	}
	const settings, connection = "/api/cli-tools/odysseus-settings", "/api/cli-tools/odysseus-connection"
	// Installing runs programs on this computer, so only from this computer.
	mux.HandleFunc("POST /api/cli-tools/odysseus-local", s.localOnly(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Action, Username, Password string
			Data                       bool // uninstall: the chats and the account too
		}
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		switch in.Action {
		case "install":
			reply(w, r, svc.Install(in.Username, in.Password))
		case "update":
			reply(w, r, svc.Update())
		case "start":
			reply(w, r, svc.Start(r.Context()))
		case "stop":
			reply(w, r, svc.Stop(r.Context()))
		case "uninstall":
			reply(w, r, svc.Uninstall(r.Context(), in.Data))
		default:
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "action must be install, update, start, stop or uninstall"})
		}
	}))
	mux.HandleFunc("GET /api/cli-tools/odysseus-local", s.localOnly(func(w http.ResponseWriter, r *http.Request) {
		if svc.Local != nil && r.URL.Query().Has("latest") {
			v, err := svc.Local.Latest(r.Context())
			if err != nil {
				writeJSON(w, http.StatusBadGateway, map[string]any{"error": oauthMessage(err)})
				return
			}
			writeJSON(w, http.StatusOK, v)
			return
		}
		data := []odysseus.Folder{} // what "uninstall" with "data" removes
		if svc.Local != nil {
			data = svc.Local.UserData()
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": data})
	}))
	mux.HandleFunc("GET "+settings, func(w http.ResponseWriter, r *http.Request) { reply(w, r, nil) })
	mux.HandleFunc("POST "+settings, func(w http.ResponseWriter, r *http.Request) {
		var in odysseus.ApplyInput
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		reply(w, r, svc.Apply(r.Context(), in))
	})
	mux.HandleFunc("DELETE "+settings, func(w http.ResponseWriter, r *http.Request) { reply(w, r, svc.Reset(r.Context())) })
	mux.HandleFunc("POST "+connection, func(w http.ResponseWriter, r *http.Request) {
		var in odysseus.ConnectInput
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		reply(w, r, svc.Connect(r.Context(), in))
	})
	mux.HandleFunc("DELETE "+connection, func(w http.ResponseWriter, r *http.Request) { reply(w, r, svc.Disconnect(r.Context())) })
}
