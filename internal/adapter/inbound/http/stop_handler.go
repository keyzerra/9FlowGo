package http

import (
	"net/http"
	"time"
)

// stopLocally ends the program for a command of the user who runs it. They
// prove it with the word in a file only they can read (cmd/9flow-go/runfile.go),
// so that no password is needed. It is good for nothing else.
func (s *Server) stopLocally(w http.ResponseWriter, r *http.Request) {
	if s.StopWord == "" || s.Shutdown == nil || !s.isLocal(r) || !constantEq(r.Header.Get("X-9FlowGo-Stop"), s.StopWord) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden"})
		return
	}
	if s.MITM != nil {
		s.MITM.KillByPIDFile()
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
	time.AfterFunc(200*time.Millisecond, s.Shutdown)
}
