package http

import (
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/dashauth"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

const (
	sessionCookie   = "auth_token"
	stateCookie     = "oidc_state"
	samlStateCookie = "saml_state"
)

// publicOrigin is PUBLIC_URL, or the address the browser used. The headers of
// a reverse proxy count wherever it runs: a caller who makes them up only
// sends themself elsewhere.
func (s *Server) publicOrigin(r *http.Request) string {
	if s.PublicURL != "" {
		return strings.TrimRight(s.PublicURL, "/")
	}
	return s.scheme(r) + "://" + firstNonEmptyStr(r.Header.Get("X-Forwarded-Host"), r.Host)
}

func (s *Server) scheme(r *http.Request) string {
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return "https"
	}
	return "http"
}

func (s *Server) secureCookie(r *http.Request) bool {
	return s.CookieSecure || s.scheme(r) == "https" || strings.HasPrefix(s.PublicURL, "https://")
}

func (s *Server) setSession(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: token, Path: "/", HttpOnly: true,
		Secure: s.secureCookie(r), SameSite: http.SameSiteLaxMode, MaxAge: int(dashauth.SessionTTL.Seconds())})
}

func clearCookie(w http.ResponseWriter, name, path string) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: path, HttpOnly: true, MaxAge: -1, SameSite: http.SameSiteLaxMode})
}

// loginOff reports whether the dashboard is open to everyone who can reach it
// (Require login switched off).
func (s *Server) loginOff(r *http.Request) bool {
	if s.Auth == nil {
		return false
	}
	c, err := s.Auth.Config(r.Context())
	return err == nil && c.LoginOff
}

// alwaysSignedIn are the routes that need a session even then.
func alwaysSignedIn(p string) bool {
	for _, pre := range []string{"/api/shutdown", "/api/settings/database", "/api/version/shutdown", "/api/version/update",
		"/api/oauth/cursor/auto-import", "/api/oauth/kiro/auto-import", "/api/oauth/zed/auto-import",
		"/api/terminal", "/api/oauth/minimax-code/lease", "/api/oauth/minimax-code-global/lease"} {
		if strings.HasPrefix(p, pre) {
			return true
		}
	}
	return false
}

// session returns the verified session of r, if any.
func (s *Server) session(r *http.Request) (*dashauth.Claims, bool) {
	if s.Auth == nil {
		return nil, false
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil, false
	}
	return s.Auth.Verify(r.Context(), c.Value)
}

// sameOrigin rejects cross-site state-changing requests authenticated by
// cookie (SameSite=Lax already blocks most; this covers same-site origins).
func (s *Server) sameOrigin(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	// The browser's own word first: a reverse proxy may have changed Host.
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		return site == "same-origin" || site == "none"
	}
	if o := r.Header.Get("Origin"); o != "" {
		u, err := url.Parse(o)
		return err == nil && (strings.EqualFold(u.Host, r.Host) || strings.EqualFold(u.Host, r.Header.Get("X-Forwarded-Host")))
	}
	return true // non-browser client (no Origin): cookies are not sent cross-site anyway
}

// authorized accepts the static ADMIN_TOKEN (automation) or a session cookie.
func (s *Server) authorized(r *http.Request) bool {
	if s.AdminToken != "" {
		if got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok &&
			subtle.ConstantTimeCompare([]byte(got), []byte(s.AdminToken)) == 1 {
			return true
		}
	}
	if _, ok := s.session(r); ok {
		return s.sameOrigin(r)
	}
	return !alwaysSignedIn(r.URL.Path) && s.loginOff(r) && s.sameOrigin(r)
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.authorized(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		next(w, r)
	}
}

func (s *Server) registerAuth(mux *http.ServeMux) {
	noStore := func(w http.ResponseWriter) { w.Header().Set("Cache-Control", "no-store") }

	mux.HandleFunc("GET /api/auth/status", func(w http.ResponseWriter, r *http.Request) {
		noStore(w)
		st, err := s.Auth.Status(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		out := map[string]any{"authenticated": false, "passwordEnabled": st.PasswordEnabled,
			"oidcEnabled": st.OIDCEnabled, "oidcLoginLabel": st.OIDCLabel, "usingDefaultPassword": st.DefaultPassword,
			"samlEnabled": st.SAMLEnabled, "samlLoginLabel": st.SAMLLabel,
			"local": s.isLocal(r)}
		// Fields of 9router's /api/auth/status, read by the original dashboard.
		out["requireLogin"] = !s.loginOff(r)
		if cfg, err := s.Auth.Config(r.Context()); err == nil {
			f := authSettingsFields(cfg)
			for _, k := range []string{"authMode", "ssoType", "hasPassword", "oidcConfigured", "samlConfigured", "apiKeyLogin"} {
				out[k] = f[k]
			}
			out["oidcLoginLabel"], out["samlLoginLabel"] = f["oidcLoginLabel"], f["samlLoginLabel"]
		}
		out["displayName"], out["loginMethod"] = "Password user", "Password"
		for _, k := range []string{"oidcName", "oidcEmail", "samlName", "samlEmail"} {
			out[k] = nil
		}
		out["oidcLogin"], out["samlLogin"] = false, false
		if c, ok := s.session(r); ok {
			out["authenticated"] = true
			out["user"] = map[string]any{"method": c.Method, "email": c.Email, "name": c.Name}
			switch c.Method {
			case "oidc", "saml":
				p := c.Method
				out[p+"Login"] = true
				out[p+"Name"], out[p+"Email"] = nilIfEmpty(c.Name), nilIfEmpty(c.Email)
				out["loginMethod"] = strings.ToUpper(p)
				out["displayName"] = firstNonEmptyStr(c.Name, c.Email, strings.ToUpper(p)+" user")
			}
		}
		writeJSON(w, http.StatusOK, out)
	})

	mux.HandleFunc("POST /api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		noStore(w)
		if !s.sameOrigin(r) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "cross-origin login refused"})
			return
		}
		var in struct {
			Password string `json:"password"`
		}
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		if s.isTunnelRequest(r) {
			if st, err := s.Settings.Get(r.Context()); err != nil || !st.TunnelDashboardAccess {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "Dashboard access via tunnel is disabled"})
				return
			}
		}
		token, err := s.Auth.Login(r.Context(), ClientIP(r), s.isLocal(r), in.Password)
		if err != nil {
			writeSignInError(w, err)
			return
		}
		s.setSession(w, r, token)
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "mustChangePassword": false})
	})

	mux.HandleFunc("POST /api/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		noStore(w)
		clearCookie(w, sessionCookie, "/")
		clearCookie(w, stateCookie, "/api/auth/oidc")
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	})

	mux.HandleFunc("POST /api/auth/password", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		noStore(w)
		var in struct {
			Current string `json:"currentPassword"`
			New     string `json:"newPassword"`
		}
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		token, err := s.Auth.ChangePassword(r.Context(), in.Current, in.New)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		s.setSession(w, r, token)
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	}))

	mux.HandleFunc("GET /api/auth/config", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		noStore(w)
		c, err := s.Auth.Config(r.Context())
		respondValue(w, http.StatusOK, c, err, func(c dashauth.PublicConfig) dashauth.PublicConfig { return c })
	}))
	mux.HandleFunc("PUT /api/auth/config", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		noStore(w)
		var in dashauth.ConfigInput
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		c, err := s.Auth.UpdateConfig(r.Context(), in)
		respondValue(w, http.StatusOK, c, err, func(c dashauth.PublicConfig) dashauth.PublicConfig { return c })
	}))

	// Configuration tests and password reset (from 9router
	// src/app/api/auth/{oidc/test,saml/test,reset-password}).
	mux.HandleFunc("POST /api/auth/oidc/test", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		var in dashauth.OIDCTestInput
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		res, err := s.Auth.TestOIDC(r.Context(), in, s.publicOrigin(r)+"/api/auth/oidc/callback")
		if err != nil && !errors.Is(err, shared.ErrInvalid) {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	}))
	mux.HandleFunc("POST /api/auth/saml/test", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		var in dashauth.SAMLTestInput
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		o := s.publicOrigin(r)
		res, err := s.Auth.TestSAML(r.Context(), in, o+"/api/auth/saml/acs", o+"/api/auth/saml/metadata")
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	}))
	mux.HandleFunc("POST /api/auth/reset-password", s.requireAuth(s.localOnly(func(w http.ResponseWriter, r *http.Request) {
		if err := s.Auth.ResetPassword(r.Context()); err != nil {
			writeDomainError(w, err)
			return
		}
		s.Logger.Warn("dashboard password reset", "ip", ClientIP(r))
		clearCookie(w, sessionCookie, "/")
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	})))

	oidcStart := func(w http.ResponseWriter, r *http.Request) {
		noStore(w)
		authURL, state, err := s.Auth.OIDCStart(r.Context(), s.publicOrigin(r)+"/api/auth/oidc/callback")
		if err != nil {
			loginRedirect(w, r, loginProblem(err))
			return
		}
		http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: state, Path: "/api/auth/oidc", HttpOnly: true,
			Secure: s.secureCookie(r), SameSite: http.SameSiteLaxMode, MaxAge: 600})
		http.Redirect(w, r, authURL, http.StatusFound)
	}
	// /start is the original 9router path; /login is kept for existing links.
	mux.HandleFunc("GET /api/auth/oidc/start", oidcStart)
	mux.HandleFunc("GET /api/auth/oidc/login", oidcStart)

	mux.HandleFunc("GET /api/auth/oidc/callback", func(w http.ResponseWriter, r *http.Request) {
		noStore(w)
		clearCookie(w, stateCookie, "/api/auth/oidc")
		q := r.URL.Query()
		if e := q.Get("error"); e != "" {
			loginRedirect(w, r, firstNonEmptyStr(q.Get("error_description"), e))
			return
		}
		cookieState := ""
		if c, err := r.Cookie(stateCookie); err == nil {
			cookieState = c.Value
		}
		token, err := s.Auth.OIDCCallback(r.Context(), cookieState, q.Get("state"), q.Get("code"))
		if err != nil {
			loginRedirect(w, r, loginProblem(err))
			return
		}
		s.setSession(w, r, token)
		http.Redirect(w, r, "/", http.StatusFound)
	})

	acs := func(r *http.Request) string { return s.publicOrigin(r) + "/api/auth/saml/acs" }
	samlStart := func(w http.ResponseWriter, r *http.Request) {
		noStore(w)
		u, id, err := s.Auth.SAMLStart(r.Context(), acs(r))
		if err != nil {
			loginRedirect(w, r, loginProblem(err))
			return
		}
		// The IdP returns with a cross-site POST, which SameSite=Lax cookies
		// do not survive; the cookie only holds the request id, is scoped to
		// /api/auth/saml and is single use.
		c := &http.Cookie{Name: samlStateCookie, Value: id, Path: "/api/auth/saml", HttpOnly: true, MaxAge: 600,
			Secure: s.secureCookie(r), SameSite: http.SameSiteLaxMode}
		if c.Secure || isLoopbackName(r.Host) {
			c.Secure, c.SameSite = true, http.SameSiteNoneMode
		}
		http.SetCookie(w, c)
		http.Redirect(w, r, u, http.StatusFound)
	}
	mux.HandleFunc("GET /api/auth/saml/start", samlStart)
	mux.HandleFunc("GET /api/auth/saml/login", samlStart)
	// The assertion consumer service is a cross-site form POST from the IdP,
	// so it is exempt from the same-origin check; the signed response and
	// the single-use request id bound to this browser authenticate it.
	mux.HandleFunc("POST /api/auth/saml/acs", func(w http.ResponseWriter, r *http.Request) {
		noStore(w)
		http.SetCookie(w, &http.Cookie{Name: samlStateCookie, Value: "", Path: "/api/auth/saml", HttpOnly: true,
			MaxAge: -1, Secure: s.secureCookie(r) || isLoopbackName(r.Host), SameSite: http.SameSiteNoneMode})
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		if err := r.ParseForm(); err != nil {
			loginRedirect(w, r, "invalid SAML post")
			return
		}
		id := ""
		if c, err := r.Cookie(samlStateCookie); err == nil {
			id = c.Value
		}
		token, err := s.Auth.SAMLCallback(r.Context(), ClientIP(r), id, r.PostForm.Get("SAMLResponse"), acs(r))
		if err != nil {
			loginRedirect(w, r, loginProblem(err))
			return
		}
		s.setSession(w, r, token)
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	mux.HandleFunc("GET /api/auth/saml/metadata", func(w http.ResponseWriter, r *http.Request) {
		b, err := s.Auth.SAMLMetadata(r.Context(), acs(r))
		if err != nil {
			writeDomainError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/samlmetadata+xml")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(b)
	})
}

// writeSignInError answers a refused sign-in.
func writeSignInError(w http.ResponseWriter, err error) {
	var le *dashauth.LoginError
	if errors.As(err, &le) {
		body := map[string]any{"error": le.Message}
		if le.RetryAfter > 0 {
			body["resetHint"] = dashauth.ResetHint
			secs := int(le.RetryAfter.Round(time.Second).Seconds())
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			body["retryAfter"] = secs
		}
		if le.Remaining > 0 {
			body["remainingBeforeLock"] = le.Remaining
		}
		if le.MustChange {
			body["success"], body["mustChangePassword"] = false, true
		}
		status := http.StatusUnauthorized
		switch {
		case le.RetryAfter > 0:
			status = http.StatusTooManyRequests
		case errors.Is(err, shared.ErrForbidden):
			status = http.StatusForbidden
		}
		writeJSON(w, status, body)
		return
	}
	writeDomainError(w, err)
}

func isLoopbackName(host string) bool {
	h := host
	if hh, _, err := net.SplitHostPort(host); err == nil {
		h = hh
	}
	h = strings.Trim(h, "[]")
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// loginProblem words a failed sign-in for the login page.
func loginProblem(err error) string {
	msg := err.Error()
	for _, kind := range []error{shared.ErrInvalid, shared.ErrForbidden, shared.ErrUnauthorized, shared.ErrUnavailable, shared.ErrTooManyRequests} {
		msg = strings.TrimPrefix(msg, kind.Error()+": ")
	}
	return msg
}

// loginRedirect sends the browser back to the dashboard with an error the
// SPA displays as text.
func loginRedirect(w http.ResponseWriter, r *http.Request, msg string) {
	if len(msg) > 300 {
		msg = msg[:300]
	}
	http.Redirect(w, r, "/login/?error="+url.QueryEscape(msg), http.StatusFound)
}

func nilIfEmpty(v string) any {
	if v == "" {
		return nil
	}
	return v
}
