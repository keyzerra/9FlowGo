package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/terminal"
)

// terminalRecheck is how often an open terminal page must still be signed in.
const terminalRecheck = 15 * time.Second

// secretPoll is how often a shell is checked for a password prompt.
const secretPoll = 150 * time.Millisecond

// maxTerminalInput bounds one message from the page (a large paste).
const maxTerminalInput = 1 << 20

// registerTerminal serves the Terminal page (9FlowGo only, 9router has none).
// A shell can do anything the server's user can, so every route needs a session
// even when the login is off (alwaysSignedIn). With one it works from any
// network, as the user asked; other dashboard routes for this machine do not.
func (s *Server) registerTerminal(mux *http.ServeMux) {
	fail := func(w http.ResponseWriter, err error) {
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, terminal.ErrNotFound):
			code = http.StatusNotFound
		case errors.Is(err, terminal.ErrTooMany):
			code = http.StatusConflict
		case errors.Is(err, terminal.ErrUnsupported):
			code = http.StatusNotImplemented
		}
		writeJSON(w, code, map[string]any{"error": err.Error()})
	}
	mux.HandleFunc("GET /api/terminal", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{"sessions": s.Terminal.List(), "max": terminal.MaxSessions})
	})
	mux.HandleFunc("POST /api/terminal", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Cols, Rows int }
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
			return
		}
		info, err := s.Terminal.Open(in.Cols, in.Rows)
		if err != nil {
			fail(w, err)
			return
		}
		s.Logger.Info("terminal opened", "id", info.ID, "shell", info.Shell)
		writeJSON(w, http.StatusCreated, info)
	})
	mux.HandleFunc("DELETE /api/terminal/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Terminal.Close(r.PathValue("id")); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	})
	mux.HandleFunc("GET /api/terminal/{id}/ws", func(w http.ResponseWriter, r *http.Request) {
		sh, err := s.Terminal.Get(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		// Accept refuses a page of another origin, another port included.
		// A reverse proxy may have changed Host (see sameOrigin).
		opts := &websocket.AcceptOptions{}
		if h := r.Header.Get("X-Forwarded-Host"); h != "" {
			opts.OriginPatterns = []string{h}
		}
		c, err := websocket.Accept(w, r, opts)
		if err != nil {
			return
		}
		s.serveTerminal(c, r, sh)
	})
}

// serveTerminal connects a page to a shell. Binary messages are terminal bytes
// both ways; text messages are JSON: {type: resize} from the page, {type:
// size | live | secret | exit} to it. "secret" says whether a password is asked. "size" is the window the earlier output fits. Output before "live" was already shown once, so the page
// must not answer the terminal queries in it again.
func (s *Server) serveTerminal(c *websocket.Conn, r *http.Request, sh *terminal.Session) {
	defer c.CloseNow()
	c.SetReadLimit(maxTerminalInput)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	go func() { // the page
		defer cancel()
		for {
			kind, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			if kind == websocket.MessageBinary {
				if sh.Write(b) != nil {
					return
				}
				continue
			}
			var m struct {
				Type       string
				Cols, Rows int
			}
			if json.Unmarshal(b, &m) == nil && m.Type == "resize" {
				_ = sh.Resize(m.Cols, m.Rows)
			}
		}
	}()
	go func() { // signed out, password changed, or a dead connection
		t := time.NewTicker(terminalRecheck)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if !s.authorized(r) {
					_ = c.Close(websocket.StatusPolicyViolation, "signed out")
					cancel()
					return
				}
				pctx, done := context.WithTimeout(ctx, terminalRecheck)
				err := c.Ping(pctx)
				done()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()

	text := func(v map[string]any) error {
		b, _ := json.Marshal(v)
		return c.Write(ctx, websocket.MessageText, b)
	}
	go func() {
		t := time.NewTicker(secretPoll)
		defer t.Stop()
		for was := false; ; {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if now := sh.ReadsSecret(); now != was {
					was = now
					_ = text(map[string]any{"type": "secret", "on": now})
				}
			}
		}
	}()
	code, err := sh.Attach(ctx, func(old []byte) error {
		cols, rows := sh.Size()
		if err := text(map[string]any{"type": "size", "cols": cols, "rows": rows}); err != nil {
			return err
		}
		if len(old) > 0 {
			if err := c.Write(ctx, websocket.MessageBinary, old); err != nil {
				return err
			}
		}
		return text(map[string]any{"type": "live"})
	}, func(b []byte) error { return c.Write(ctx, websocket.MessageBinary, b) })
	switch {
	case err == nil:
		_ = text(map[string]any{"type": "exit", "code": code})
		_ = c.Close(websocket.StatusNormalClosure, "exited")
	case ctx.Err() == nil: // another page took over
		_ = c.Close(websocket.StatusGoingAway, "opened elsewhere")
	}
}
