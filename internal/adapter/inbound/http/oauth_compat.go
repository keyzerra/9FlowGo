package http

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/oauthflow"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// The login actions of 9router src/app/api/oauth/[provider]/[action]/route.js,
// for the original dashboard: authorize, start-proxy, register-session,
// poll-status, stop-proxy, exchange, device-code, poll, ide-status, manual-code.
//
// 9router hands the PKCE verifier and the device code to the page and gets them
// back. 9FlowGo keeps them on the server: the page receives the login state
// (as codeVerifier) or the flow id (as device_code) in their place.

// compatLoopbacks are the callback listeners the original page asks for with
// start-proxy. An empty addr port means any free port.
var compatLoopbacks = map[string]loopbackLogin{
	"codex":          loopbackLogins["codex"],
	"chatgpt":        loopbackLogins["chatgpt"],
	"xai":            loopbackLogins["xai"],
	"zed":            {addr: "127.0.0.1:58443", paths: []string{"/", "/callback"}, raw: true},
	"trae":           {addr: "127.0.0.1:0", paths: []string{"/callback", "/auth/callback"}, raw: true},
	"windsurf":       {addr: "127.0.0.1:0", paths: []string{"/windsurf-auth-callback"}, raw: true},
	"google-ai-plan": {addr: "127.0.0.1:0", paths: []string{"/oauth2callback", "/callback"}},
	"agentastic":     {addr: "127.0.0.1:0", paths: []string{"/callback"}},
}

type oauthSession struct {
	provider, reconnect, status string // status: pending, done, error
	connectionID, email, err    string
	at                          time.Time
}

type oauthLoop struct {
	srv   *http.Server
	state string // login the next raw callback belongs to
	url   string
	port  int
}

type oauthSessions struct {
	mu    sync.Mutex
	byID  map[string]*oauthSession
	loops map[string]*oauthLoop
}

func (o *oauthSessions) register(state, provider, reconnect string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.byID == nil {
		o.byID = map[string]*oauthSession{}
	}
	for k, v := range o.byID {
		if time.Since(v.at) > 20*time.Minute {
			delete(o.byID, k)
		}
	}
	o.byID[state] = &oauthSession{provider: provider, reconnect: reconnect, status: "pending", at: time.Now()}
	if l := o.loops[provider]; l != nil {
		l.state = state
	}
}

func (o *oauthSessions) get(state string) (oauthSession, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	s, ok := o.byID[state]
	if !ok {
		return oauthSession{}, false
	}
	return *s, true
}

func (o *oauthSessions) finish(state string, c *connection.Connection, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	s := o.byID[state]
	if s == nil {
		return
	}
	if err != nil {
		s.status, s.err = "error", oauthMessage(err)
		return
	}
	s.status, s.connectionID, s.email = "done", c.ID, c.Options["email"]
}

func (o *oauthSessions) stop(provider string) {
	o.mu.Lock()
	l := o.loops[provider]
	delete(o.loops, provider)
	o.mu.Unlock()
	if l != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = l.srv.Shutdown(ctx)
	}
}

// oauthMessage drops the error-class prefix, which means nothing to a user.
func oauthMessage(err error) string {
	msg := err.Error()
	for _, e := range []error{shared.ErrInvalid, shared.ErrNotFound, shared.ErrConflict} {
		msg = strings.TrimPrefix(msg, e.Error()+": ")
	}
	return msg
}

// startCompatLoop opens provider's callback listener (replacing an old one).
func (s *Server) startCompatLoop(provider string) (*oauthLoop, string) {
	cfg := compatLoopbacks[provider]
	s.oauthLogins.stop(provider)
	ln, err := net.Listen("tcp", cfg.addr)
	if err != nil && provider == "zed" { // any port works; 58443 is only preferred
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			return nil, "port_busy"
		}
		return nil, err.Error()
	}
	l := &oauthLoop{port: ln.Addr().(*net.TCPAddr).Port}
	l.url = firstNonEmptyStr(cfg.redirect, "http://127.0.0.1:"+strconv.Itoa(l.port)+cfg.paths[0])
	stop := func() {
		s.oauthLogins.mu.Lock()
		current := s.oauthLogins.loops[provider] == l
		s.oauthLogins.mu.Unlock()
		if current {
			s.oauthLogins.stop(provider)
		}
	}
	timer := time.AfterFunc(2*loopbackTimeout, stop)
	l.srv = &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || !slices.Contains(cfg.paths, r.URL.Path) || r.URL.RawQuery == "" {
			http.NotFound(w, r)
			return
		}
		s.oauthLogins.mu.Lock()
		state := l.state
		s.oauthLogins.mu.Unlock()
		code := "?" + r.URL.RawQuery
		if !cfg.raw {
			state = q.Get("state")
			if provider != "chatgpt" { // needs client_id from the query too
				code = q.Get("code")
			}
		}
		var c *connection.Connection
		var err error
		if e := q.Get("error"); e != "" {
			err = errors.New(firstNonEmptyStr(q.Get("error_description"), e))
		} else {
			c, err = s.finishLogin(r.Context(), state, code, "")
		}
		s.oauthLogins.finish(state, c, err)
		s.renderCallback(w, c, err)
		timer.Stop()
		go stop()
	})}
	s.oauthLogins.mu.Lock()
	if s.oauthLogins.loops == nil {
		s.oauthLogins.loops = map[string]*oauthLoop{}
	}
	s.oauthLogins.loops[provider] = l
	s.oauthLogins.mu.Unlock()
	go func() { _ = l.srv.Serve(ln) }()
	return l, ""
}

func (s *Server) renderCallback(w http.ResponseWriter, c *connection.Connection, err error) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	data := map[string]string{}
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		data["Error"] = oauthMessage(err)
	} else {
		data["Name"], data["Provider"] = c.DisplayName(), c.Provider
	}
	_ = callbackPage.Execute(w, data)
}

// finishLogin exchanges the code of a pending login, into the connection the
// login was registered to reconnect, if any.
func (s *Server) finishLogin(ctx context.Context, state, code, reconnect string) (*connection.Connection, error) {
	if reconnect == "" {
		if sess, ok := s.oauthLogins.get(state); ok {
			reconnect = sess.reconnect
		}
	}
	return s.OAuth.Callback(oauthflow.WithReconnect(context.WithoutCancel(ctx), reconnect), state, code)
}

func loginConnection(c *connection.Connection) map[string]any {
	return map[string]any{"success": true, "connection": map[string]any{"id": c.ID, "provider": c.Provider,
		"email": nullStr(c.Options["email"]), "displayName": nullStr(c.Options["displayName"])}}
}

func writeLoginError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, oauthflow.ErrReconnectNotFound):
		status = http.StatusNotFound
	case errors.Is(err, shared.ErrInvalid):
		status = http.StatusBadRequest
	}
	writeJSON(w, status, map[string]any{"error": oauthMessage(err)})
}

// ideInstalled ports detectIdeInstalled for the paste-token providers.
func ideInstalled(id string) (bool, any) {
	name := map[string]string{"trae": "Trae", "windsurf": "Windsurf"}[id]
	var paths []string
	switch runtime.GOOS {
	case "darwin":
		paths = []string{"/Applications/" + name + ".app"}
	case "windows":
		paths = []string{os.Getenv("LOCALAPPDATA") + `\Programs\` + name + `\` + name + ".exe", os.Getenv("ProgramFiles") + `\` + name + `\` + name + ".exe"}
	default:
		paths = []string{"/usr/bin/" + id, "/usr/local/bin/" + id, "/opt/" + id, "/opt/" + name}
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return true, p
		}
	}
	if _, err := exec.LookPath(id); err == nil {
		return true, id
	}
	return false, nil
}

// callbackPathOf is the path the provider's sign-in returns to.
func callbackPathOf(provider string) string {
	if l, ok := compatLoopbacks[provider]; ok {
		return l.paths[0]
	}
	return ""
}

func (s *Server) oauthCompatGet(w http.ResponseWriter, r *http.Request) {
	provider, q := r.PathValue("provider"), r.URL.Query()
	fail := func(msg string) { writeJSON(w, http.StatusBadRequest, map[string]any{"error": msg}) }
	_, hasLoop := compatLoopbacks[provider]

	switch r.PathValue("action") {
	case "authorize":
		redirect := firstNonEmptyStr(q.Get("redirect_uri"), "http://localhost:8080/callback")
		if u, err := url.Parse(redirect); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			fail("redirect_uri must be an http(s) URL")
			return
		}
		authURL, state, err := s.OAuth.StartLogin(oauthflow.WithOptions(r.Context(), map[string]string{"baseUrl": q.Get("baseUrl"),
			"clientId": q.Get("clientId"), "clientSecret": q.Get("clientSecret")}), provider, "", redirect)
		if err != nil {
			writeLoginError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"authUrl": authURL, "state": state, "codeVerifier": state,
			"redirectUri": redirect, "flowType": "authorization_code", "callbackPath": firstNonEmptyStr(callbackPathOf(provider), "/callback")})
	case "start-proxy":
		if !hasLoop {
			fail("Proxy only supported for codex/xai/chatgpt/trae/windsurf/zed/google-ai-plan/agentastic")
			return
		}
		l, reason := s.startCompatLoop(provider)
		if l == nil {
			writeJSON(w, http.StatusOK, map[string]any{"success": false, "reason": reason, "serverSide": false})
			return
		}
		state := q.Get("state")
		if state != "" {
			s.oauthLogins.register(state, provider, q.Get("reconnect_connection_id"))
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "port": l.port, "callbackUrl": l.url, "serverSide": state != ""})
	case "poll-status":
		state := q.Get("state")
		if state == "" {
			fail("Missing state")
			return
		}
		sess, ok := s.oauthLogins.get(state)
		if !ok || sess.provider != provider {
			writeJSON(w, http.StatusOK, map[string]any{"status": "unknown"})
			return
		}
		out := map[string]any{"status": sess.status}
		if sess.status == "done" {
			out["connectionId"], out["email"] = sess.connectionID, nullStr(sess.email)
		}
		if sess.status == "error" {
			out["error"] = sess.err
		}
		writeJSON(w, http.StatusOK, out)
	case "stop-proxy":
		if !hasLoop {
			fail("Proxy only supported for codex/xai/chatgpt/trae/windsurf/zed/google-ai-plan")
			return
		}
		s.oauthLogins.stop(provider)
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	case "ide-status":
		if provider != "trae" && provider != "windsurf" {
			fail("ide-status only supported for trae/windsurf")
			return
		}
		ok, path := ideInstalled(provider)
		writeJSON(w, http.StatusOK, map[string]any{"installed": ok, "path": path})
	case "device-code":
		d, err := s.OAuth.StartDevice(oauthflow.WithOptions(r.Context(), map[string]string{"startUrl": q.Get("start_url"),
			"region": q.Get("region"), "authMethod": q.Get("auth_method")}), provider, "")
		if err != nil {
			writeLoginError(w, err)
			return
		}
		out := map[string]any{"device_code": d.FlowID, "user_code": d.UserCode, "verification_uri": d.VerificationURI,
			"expires_in": int(d.ExpiresIn.Seconds()), "interval": max(1, int(d.Interval.Seconds())), "codeVerifier": d.FlowID}
		if d.VerificationURIComplete != "" {
			out["verification_uri_complete"] = d.VerificationURIComplete
		}
		writeJSON(w, http.StatusOK, out)
	default:
		fail("Unknown action")
	}
}

func (s *Server) oauthCompatPost(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	fail := func(msg string) { writeJSON(w, http.StatusBadRequest, map[string]any{"error": msg}) }
	var in struct {
		Code         string `json:"code"`
		State        string `json:"state"`
		CodeVerifier string `json:"codeVerifier"`
		DeviceCode   string `json:"deviceCode"`
		Reconnect    string `json:"reconnectConnectionId"`
		Meta         struct {
			ClientID string `json:"clientId"`
		} `json:"meta"`
	}
	if err := decode(r, &in); err != nil {
		fail("Invalid or empty request body")
		return
	}
	code := strings.TrimSpace(in.Code)

	switch r.PathValue("action") {
	case "register-session":
		state := firstNonEmptyStr(r.URL.Query().Get("state"), in.State)
		if state == "" {
			fail("Missing state")
			return
		}
		if _, ok := compatLoopbacks[provider]; !ok {
			fail("register-session only supported for providers with a local callback")
			return
		}
		s.oauthLogins.register(state, provider, in.Reconnect)
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	case "poll":
		if in.DeviceCode == "" {
			fail("Missing device code")
			return
		}
		status, c, err := s.OAuth.PollDevice(oauthflow.WithReconnect(r.Context(), in.Reconnect), in.DeviceCode)
		switch {
		case errors.Is(err, oauthflow.ErrReconnectNotFound):
			writeLoginError(w, err)
		case err != nil:
			// The login is over either way: the page must stop polling.
			writeJSON(w, http.StatusOK, map[string]any{"success": false, "error": oauthMessage(err),
				"errorDescription": oauthMessage(err), "pending": false, "fatal": true})
		case status != oauthflow.StatusComplete:
			pending := map[string]any{"success": false, "error": "authorization_pending", "pending": true}
			if secs := s.OAuth.DeviceInterval(in.DeviceCode); secs > 0 {
				pending["interval"] = secs
			}
			writeJSON(w, http.StatusOK, pending)
		default:
			writeJSON(w, http.StatusOK, loginConnection(c))
		}
	case "exchange", "manual-code":
		if code == "" {
			fail("Missing required fields")
			return
		}
		state := firstNonEmptyStr(in.State, in.CodeVerifier)
		if provider == "chatgpt" && !strings.HasPrefix(code, "eyJ") {
			code = "?" + url.Values{"code": {code}, "client_id": {in.Meta.ClientID}}.Encode()
		}
		// The listener may have finished this login already.
		if sess, ok := s.oauthLogins.get(state); ok && sess.status == "done" {
			writeJSON(w, http.StatusOK, map[string]any{"success": true,
				"connection": map[string]any{"id": sess.connectionID, "provider": provider, "email": nullStr(sess.email)}})
			return
		}
		var c *connection.Connection
		var err error
		switch {
		case strings.HasPrefix(code, "eyJ") && strings.Contains(code, ".") && (provider == "codex" || provider == "chatgpt"):
			c, err = s.importAccessToken(r.Context(), provider, code)
		case (provider == "trae" || provider == "windsurf") && in.State == "":
			c, err = s.OAuth.Exchange(r.Context(), provider, code)
		default:
			c, err = s.finishLogin(r.Context(), state, code, in.Reconnect)
		}
		if err != nil {
			writeLoginError(w, err)
			return
		}
		s.oauthLogins.finish(state, c, nil)
		writeJSON(w, http.StatusOK, loginConnection(c))
	default:
		fail("Unknown action")
	}
}

// importAccessToken stores a pasted ChatGPT website access token.
func (s *Server) importAccessToken(ctx context.Context, provider, token string) (*connection.Connection, error) {
	email, accountID, planType := codexJWTClaims(token)
	psd := map[string]any{"authMethod": "access_token"}
	if accountID != "" {
		psd["chatgptAccountId"] = accountID
	}
	if planType != "" {
		psd["chatgptPlanType"] = planType
	}
	return s.OAuth.Import(ctx, provider, email, port.OAuthLogin{Tokens: connection.Tokens{AccessToken: token}, Email: email, PSD: psd})
}

func (s *Server) registerOAuthCompat(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/oauth/{provider}/{action}", s.oauthCompatGet)
	mux.HandleFunc("POST /api/oauth/{provider}/{action}", s.oauthCompatPost)
}
