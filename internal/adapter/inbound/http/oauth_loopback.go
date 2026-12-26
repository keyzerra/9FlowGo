package http

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"sync"
	"syscall"
	"time"
)

// Some first-party OAuth clients only accept their CLI's own redirect URI on a
// fixed loopback port. Port of startCodexProxy / startXaiProxy / ... in
// 9router src/lib/oauth/utils/server.js: a short-lived listener on 127.0.0.1
// that finishes the login.

const loopbackTimeout = 5 * time.Minute

type loopbackLogin struct {
	addr     string
	redirect string
	paths    []string
	// raw passes the whole callback query as the code: Zed's callback carries
	// user_id and access_token, and no state.
	raw bool
}

var loopbackLogins = map[string]loopbackLogin{
	"codex":   {addr: "127.0.0.1:1455", redirect: "http://localhost:1455/auth/callback", paths: []string{"/callback", "/auth/callback"}},
	"chatgpt": {addr: "127.0.0.1:1456", redirect: "http://127.0.0.1:1456/auth/callback", paths: []string{"/callback", "/auth/callback"}},
	"xai":     {addr: "127.0.0.1:56121", redirect: "http://127.0.0.1:56121/callback", paths: []string{"/callback"}},
	"zed":     {addr: "127.0.0.1:58443", redirect: "http://127.0.0.1:58443/", paths: []string{"/"}, raw: true},
}

type loopbackServers struct {
	mu   sync.Mutex
	open map[string]*http.Server
}

// startLoopback listens for provider's callback until one login finishes or
// the timeout passes. state is the login just started. It returns "" or why
// the listener is not running.
func (s *Server) startLoopback(provider, state string) string {
	l := loopbackLogins[provider]
	s.loopback.mu.Lock()
	defer s.loopback.mu.Unlock()
	if old := s.loopback.open[provider]; old != nil {
		old.Close()
		delete(s.loopback.open, provider)
	}
	ln, err := net.Listen("tcp", l.addr)
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			return "port_busy"
		}
		return err.Error()
	}
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second}
	stop := func() {
		s.loopback.mu.Lock()
		if s.loopback.open[provider] == srv {
			delete(s.loopback.open, provider)
		}
		s.loopback.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
	timer := time.AfterFunc(loopbackTimeout, stop)
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || !slices.Contains(l.paths, r.URL.Path) || l.raw && q.Get("access_token") == "" {
			http.NotFound(w, r)
			return
		}
		if l.raw {
			raw := r.URL.RawQuery
			q = map[string][]string{"state": {state}, "code": {"?" + raw}}
			r = r.Clone(r.Context())
			r.URL.RawQuery = q.Encode()
		}
		s.oauthCallback(w, r)
		timer.Stop()
		go stop()
	})
	if s.loopback.open == nil {
		s.loopback.open = map[string]*http.Server{}
	}
	s.loopback.open[provider] = srv
	go func() { _ = srv.Serve(ln) }()
	return ""
}
