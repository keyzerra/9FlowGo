package http

import (
	"html/template"
	"net/http"
	"net/url"
	"strings"
)

var callbackPage = template.Must(template.New("cb").Parse(`<!DOCTYPE html>
<html><head><meta charset="utf-8"><title>9FlowGo login</title>
<style>body{font-family:system-ui,sans-serif;max-width:32rem;margin:4rem auto;padding:0 1rem;color:#222}
.ok{color:#126b2f}.err{color:#a11}</style></head><body>
{{if .Error}}<h1 class="err">Login failed</h1><p>{{.Error}}</p>
{{else}}<h1 class="ok">Connected</h1><p>Connection <b>{{.Name}}</b> for provider <b>{{.Provider}}</b> was added. You can close this tab.</p>{{end}}
</body></html>`))

// oauthCallback is public (the provider redirects the browser here). It is
// protected by the single-use, short-lived state created by an admin call.
func (s *Server) oauthCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	q := r.URL.Query()
	data := map[string]string{}
	if e := q.Get("error"); e != "" {
		data["Error"] = "The provider returned: " + e + " " + q.Get("error_description")
		w.WriteHeader(http.StatusBadRequest)
		_ = callbackPage.Execute(w, data)
		return
	}
	if s.OAuth == nil {
		w.WriteHeader(http.StatusNotFound)
		data["Error"] = "OAuth is not configured"
		_ = callbackPage.Execute(w, data)
		return
	}
	c, err := s.OAuth.Callback(r.Context(), q.Get("state"), q.Get("code"))
	if err != nil {
		s.Logger.Warn("oauth callback failed", "err", err)
		w.WriteHeader(http.StatusBadRequest)
		data["Error"] = "The login could not be completed (expired or invalid state, or the provider rejected the code). Start again from the dashboard."
		_ = callbackPage.Execute(w, data)
		return
	}
	data["Name"], data["Provider"] = c.DisplayName(), c.Provider
	_ = callbackPage.Execute(w, data)
}

func (s *Server) registerOAuth(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/oauth/{provider}/authorize", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name        string `json:"name"`
			RedirectURI string `json:"redirectUri"`
		}
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		redirect := in.RedirectURI
		provider := r.PathValue("provider")
		loop, useLoopback := loopbackLogins[provider]
		useLoopback = useLoopback && redirect == ""
		if useLoopback {
			redirect = loop.redirect
		} else if redirect == "" {
			redirect = s.callbackURL(r)
		}
		if u, err := url.Parse(redirect); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "redirectUri must be an http(s) URL"})
			return
		}
		authURL, state, err := s.OAuth.StartLogin(r.Context(), provider, in.Name, redirect)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		out := map[string]any{"authUrl": authURL, "redirectUri": redirect}
		if useLoopback {
			if reason := s.startLoopback(provider, state); reason != "" {
				s.Logger.Warn("oauth loopback listener not started", "provider", provider, "reason", reason)
				out["loopbackError"] = reason
			}
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("POST /api/oauth/{provider}/device", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name string `json:"name"`
		}
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		d, err := s.OAuth.StartDevice(r.Context(), r.PathValue("provider"), in.Name)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"flowId": d.FlowID, "userCode": d.UserCode, "verificationUri": d.VerificationURI,
			"verificationUriComplete": d.VerificationURIComplete,
			"expiresIn":               int(d.ExpiresIn.Seconds()), "interval": int(d.Interval.Seconds()),
		})
	})
	mux.HandleFunc("POST /api/oauth/device/{flow}/poll", func(w http.ResponseWriter, r *http.Request) {
		status, c, err := s.OAuth.PollDevice(r.Context(), r.PathValue("flow"))
		if err != nil {
			writeDomainError(w, err)
			return
		}
		out := map[string]any{"status": status}
		if c != nil {
			out["connection"] = toConnectionDTO(c)
		}
		writeJSON(w, http.StatusOK, out)
	})
}

// callbackURL is PUBLIC_URL/oauth/callback, or derived from the admin request.
func (s *Server) callbackURL(r *http.Request) string {
	if s.PublicURL != "" {
		return strings.TrimRight(s.PublicURL, "/") + "/oauth/callback"
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/oauth/callback"
}
