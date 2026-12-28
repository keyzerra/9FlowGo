package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/settings"
)

// registerMITM ports 9router api/cli-tools/antigravity-mitm: status, start,
// stop, per-tool DNS, certificate trust and model mappings. The routes run
// commands as administrator, so they answer this machine only.
func (s *Server) registerMITM(mux *http.ServeMux) {
	const path = "/api/cli-tools/antigravity-mitm"
	fail := func(w http.ResponseWriter, status int, msg string) {
		writeJSON(w, status, map[string]any{"error": msg})
	}

	mux.HandleFunc("GET "+path, s.localOnly(func(w http.ResponseWriter, r *http.Request) {
		m := s.MITM
		st := m.Status(r.Context())
		cfg, err := s.Settings.Get(r.Context())
		if err != nil {
			fail(w, http.StatusInternalServerError, "Failed to get MITM status")
			return
		}
		cached := m.CachedPassword() != "" || m.SavedPassword(r.Context()) != ""
		var pid any
		if st.PID != 0 {
			pid = st.PID
		}
		base := strings.TrimSpace(cfg.MITMRouterBaseURL)
		if base == "" || base == settings.Default().MITMRouterBaseURL { // nobody chose it
			base = "http://localhost:" + strconv.Itoa(s.LocalPort)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"running": st.Running, "pid": pid, "certExists": st.CertExists, "certTrusted": st.CertTrusted,
			"dnsStatus": st.DNSStatus, "hasCachedPassword": cached, "isWin": m.IsWindows(),
			"needsSudoPassword": !m.IsWindows() && !cached && m.NeedsSudoPassword(), "isAdmin": m.IsAdmin(),
			"mitmRouterBaseUrl": base,
		})
	}))

	// begin finds the sudo password and answers the request when it is
	// missing (400) or when Windows needs an elevated process (403).
	begin := func(w http.ResponseWriter, r *http.Request, given string, privileged bool) (string, bool) {
		m := s.MITM
		pwd := firstStr(firstStr(given, m.CachedPassword()), m.SavedPassword(r.Context()))
		if m.IsWindows() {
			if privileged && !m.IsAdmin() {
				fail(w, http.StatusForbidden, "Administrator required — restart 9FlowGo as Administrator")
				return "", false
			}
			return pwd, true
		}
		if pwd == "" && m.NeedsSudoPassword() {
			fail(w, http.StatusBadRequest, "Missing sudoPassword")
			return "", false
		}
		return pwd, true
	}
	remember := func(pwd string) {
		if !s.MITM.IsWindows() && pwd != "" {
			s.MITM.SetCachedPassword(pwd)
		}
	}

	mux.HandleFunc("POST "+path, s.localOnly(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			APIKey string `json:"apiKey"`
			// APIKeyID picks a stored key: unlike 9router, the dashboard
			// never receives full keys.
			APIKeyID          string  `json:"apiKeyId"`
			SudoPassword      string  `json:"sudoPassword"`
			MITMRouterBaseURL *string `json:"mitmRouterBaseUrl"`
			ForceKillPort443  bool    `json:"forceKillPort443"`
		}
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		// Installing the CA and the hosts entries must finish even when the
		// browser disconnects.
		ctx := context.WithoutCancel(r.Context())
		if in.APIKey == "" && in.APIKeyID != "" {
			ks, err := s.Keys.List(ctx)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			for _, k := range ks {
				if k.ID == in.APIKeyID {
					in.APIKey = k.Key
				}
			}
		}
		if in.APIKey == "" {
			fail(w, http.StatusBadRequest, "Missing apiKey")
			return
		}
		pwd, ok := begin(w, r, in.SudoPassword, true)
		if !ok {
			return
		}
		if in.MITMRouterBaseURL != nil {
			base, err := normalizeMITMBase(*in.MITMRouterBaseURL)
			if err != nil {
				fail(w, http.StatusBadRequest, err.Error())
				return
			}
			st, err := s.Settings.Get(ctx)
			if err == nil {
				st.MITMRouterBaseURL = base
				_, err = s.Settings.Replace(ctx, st)
			}
			if err != nil {
				writeDomainError(w, err)
				return
			}
		}
		pid, err := s.MITM.Start(ctx, in.APIKey, pwd, in.ForceKillPort443)
		var busy *port.MITMPortBusyError
		if errors.As(err, &busy) {
			remember(in.SudoPassword) // verified by Start
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "code": "PORT_443_BUSY", "portOwner": busy.Owner})
			return
		}
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		remember(pwd)
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "running": true, "pid": pid})
	}))

	mux.HandleFunc("DELETE "+path, s.localOnly(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			SudoPassword string `json:"sudoPassword"`
		}
		_ = decode(r, &in) // the body is optional
		pwd, ok := begin(w, r, in.SudoPassword, false)
		if !ok {
			return
		}
		if err := s.MITM.Stop(context.WithoutCancel(r.Context()), pwd); err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		remember(in.SudoPassword)
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "running": false})
	}))

	mux.HandleFunc("PATCH "+path, s.localOnly(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Tool         string `json:"tool"`
			Action       string `json:"action"`
			SudoPassword string `json:"sudoPassword"`
		}
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		// trust-cert has no tool; the original rejects its own button here.
		if in.Action == "" || (in.Tool == "" && in.Action != "trust-cert") {
			fail(w, http.StatusBadRequest, "tool and action required")
			return
		}
		pwd, ok := begin(w, r, in.SudoPassword, true)
		if !ok {
			return
		}
		ctx := context.WithoutCancel(r.Context())
		var err error
		switch in.Action {
		case "enable", "disable":
			err = s.MITM.SetDNS(ctx, in.Tool, in.Action == "enable", pwd)
		case "trust-cert":
			err = s.MITM.TrustCert(ctx, pwd)
		default:
			fail(w, http.StatusBadRequest, "action must be enable, disable, or trust-cert")
			return
		}
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		remember(in.SudoPassword)
		st := s.MITM.Status(ctx)
		if in.Action == "trust-cert" {
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "certTrusted": st.CertTrusted})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "dnsStatus": st.DNSStatus})
	}))

	mux.HandleFunc("GET "+path+"/alias", s.localOnly(func(w http.ResponseWriter, r *http.Request) {
		var aliases any
		var err error
		if tool := r.URL.Query().Get("tool"); tool != "" {
			aliases, err = s.MITM.Aliases(r.Context(), tool)
		} else {
			aliases, err = s.MITM.AllAliases(r.Context())
		}
		if err != nil {
			fail(w, http.StatusInternalServerError, "Failed to fetch aliases")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"aliases": aliases})
	}))

	mux.HandleFunc("PUT "+path+"/alias", s.localOnly(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Tool     string          `json:"tool"`
			Mappings json.RawMessage `json:"mappings"`
		}
		if err := decode(r, &in); err != nil {
			writeDomainError(w, err)
			return
		}
		if in.Tool == "" || !strings.HasPrefix(string(in.Mappings), "{") {
			fail(w, http.StatusBadRequest, "tool and mappings required")
			return
		}
		if !s.MITM.Status(r.Context()).DNSStatus[in.Tool] {
			fail(w, http.StatusForbidden, "DNS must be enabled for "+in.Tool+" before editing model mappings")
			return
		}
		saved, err := s.MITM.SetAliases(r.Context(), in.Tool, in.Mappings)
		if err != nil {
			fail(w, http.StatusInternalServerError, "Failed to save aliases")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "aliases": saved})
	}))
}

func normalizeMITMBase(in string) (string, error) {
	t := strings.TrimRight(strings.TrimSpace(in), "/")
	if t == "" {
		return settings.Default().MITMRouterBaseURL, nil
	}
	u, err := url.Parse(t)
	if err != nil || u.Scheme == "" {
		return "", errors.New("Invalid MITM router URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("MITM router URL must use http or https")
	}
	if u.Host == "" {
		return "", errors.New("Invalid MITM router URL")
	}
	return t, nil
}
