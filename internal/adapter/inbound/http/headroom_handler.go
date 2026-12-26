package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/headroom"
	"github.com/keyzerra/9FlowGo/internal/application/gateway"
	"github.com/keyzerra/9FlowGo/internal/domain/settings"
)

// HeadroomManager runs a local Headroom proxy (headroom.Manager).
type HeadroomManager interface {
	Status(ctx context.Context, proxyURL string) map[string]any
	Start(port int, codeAware, kompress bool) (map[string]any, error)
	Stop() map[string]any
	Restart(port int, codeAware, kompress bool) (map[string]any, error)
	ExtrasStatus(ctx context.Context) map[string]any
	InstallExtras(ctx context.Context, extras []string) (map[string]any, error)
	UninstallExtras(ctx context.Context, extras []string) (map[string]any, error)
	LogTail(n int) string
}

func (s *Server) headroomURL(ctx context.Context) string {
	st, err := s.Settings.Get(ctx)
	if err == nil && strings.TrimSpace(st.HeadroomURL) != "" {
		return strings.TrimSpace(st.HeadroomURL)
	}
	return settings.DefaultHeadroomURL()
}

func headroomErr(w http.ResponseWriter, err error) {
	code := headroom.CodeOf(err)
	status := http.StatusInternalServerError
	switch code {
	case "NOT_INSTALLED", "NO_PYTHON", "INVALID_EXTRAS":
		status = http.StatusBadRequest
	}
	var c any
	if code != "" {
		c = code
	}
	writeJSON(w, status, map[string]any{"error": err.Error(), "code": c})
}

// registerHeadroom adds the Headroom process routes (from 9router
// src/app/api/headroom/*). Start, stop and the proxy are local-only,
// like the original.
func (s *Server) registerHeadroom(mux *http.ServeMux) {
	if s.Headroom == nil {
		return
	}
	h := s.Headroom
	opts := func(r *http.Request) (string, int, bool, bool, bool) {
		st, _ := s.Settings.Get(r.Context())
		u := s.headroomURL(r.Context())
		kompress := st.HeadroomKompress == nil || *st.HeadroomKompress
		return u, headroom.PortOf(u), st.HeadroomCodeAware, kompress, headroom.IsLoopbackURL(u)
	}
	mux.HandleFunc("GET /api/headroom/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, h.Status(r.Context(), s.headroomURL(r.Context())))
	})
	startLike := func(restart bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			_, port, code, kompress, local := opts(r)
			if !local {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "External Headroom proxies must be started outside 9FlowGo", "code": "EXTERNAL_PROXY"})
				return
			}
			var res map[string]any
			var err error
			if restart {
				res, err = h.Restart(port, code, kompress)
			} else {
				res, err = h.Start(port, code, kompress)
			}
			if err != nil {
				headroomErr(w, err)
				return
			}
			res["success"] = true
			writeJSON(w, http.StatusOK, res)
		}
	}
	mux.HandleFunc("POST /api/headroom/start", s.localOnly(startLike(false)))
	mux.HandleFunc("POST /api/headroom/restart", startLike(true))
	mux.HandleFunc("POST /api/headroom/stop", s.localOnly(func(w http.ResponseWriter, r *http.Request) {
		res := h.Stop()
		status := http.StatusOK
		if res["stopped"] != true {
			status = http.StatusConflict
		}
		writeJSON(w, status, res)
	}))
	mux.HandleFunc("GET /api/headroom/extras", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("log") == "1" {
			writeJSON(w, http.StatusOK, map[string]any{"log": h.LogTail(15)})
			return
		}
		writeJSON(w, http.StatusOK, h.ExtrasStatus(r.Context()))
	})
	extras := func(install bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				Extras []string `json:"extras"`
			}
			_ = decode(r, &in)
			var res map[string]any
			var err error
			if install {
				res, err = h.InstallExtras(r.Context(), in.Extras)
			} else {
				res, err = h.UninstallExtras(r.Context(), in.Extras)
			}
			if err != nil {
				headroomErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, res)
		}
	}
	mux.HandleFunc("POST /api/headroom/extras", extras(true))
	mux.HandleFunc("DELETE /api/headroom/extras", extras(false))
	mux.Handle("/api/headroom/proxy/", s.localOnly(s.headroomProxy))
}

var hopByHop = map[string]bool{"Connection": true, "Keep-Alive": true, "Proxy-Authenticate": true, "Proxy-Authorization": true,
	"Te": true, "Trailer": true, "Transfer-Encoding": true, "Upgrade": true}

var dashboardFetch = regexp.MustCompile(`fetch\('(/(?:stats|health|stats-history|transformations/feed))`)

// headroomProxy forwards /api/headroom/proxy/* to the Headroom URL so its
// dashboard can be embedded. 9FlowGo's own cookies and Authorization
// header are never forwarded, nor Accept-Encoding: the page is rewritten, so
// it has to arrive decoded.
func (s *Server) headroomProxy(w http.ResponseWriter, r *http.Request) {
	base, err := url.Parse(s.headroomURL(r.Context()))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Headroom URL must use http or https"})
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/headroom/proxy")
	if strings.Contains(rest, "..") {
		http.NotFound(w, r)
		return
	}
	target := *base
	target.Path, target.RawQuery = "/"+strings.TrimPrefix(rest, "/"), r.URL.RawQuery
	var body io.Reader
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, target.String(), body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	for k, vs := range r.Header {
		if hopByHop[http.CanonicalHeaderKey(k)] || strings.EqualFold(k, "Cookie") || strings.EqualFold(k, "Authorization") ||
			strings.EqualFold(k, "Host") || strings.EqualFold(k, "Accept-Encoding") || strings.EqualFold(k, MCPTokenHeader) {
			continue
		}
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "headroom proxy unreachable"})
		return
	}
	defer resp.Body.Close()
	for k, vs := range resp.Header {
		if hopByHop[k] || k == "Set-Cookie" {
			continue
		}
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	if strings.Trim(rest, "/") == "dashboard" && strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		w.Header().Del("Content-Length")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(dashboardFetch.ReplaceAll(b, []byte("fetch('/api/headroom/proxy$1")))
		return
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

// elevenLabsModels are offered without an account or when the live list fails
// (9router open-sse/config/ttsModels.js).
var elevenLabsModels = []map[string]string{
	{"id": "eleven_v4", "name": "Eleven v4 (Best quality)", "type": "tts"},
	{"id": "eleven_v4_turbo", "name": "Eleven v4 Turbo (Realtime)", "type": "tts"},
	{"id": "eleven_flash_v2_5", "name": "Flash v2.5 (Fastest, cheap)", "type": "tts"},
	{"id": "eleven_flash_v2", "name": "Flash v2 (English)", "type": "tts"},
	{"id": "eleven_multilingual_v2", "name": "Multilingual v2 (Stable)", "type": "tts"},
	{"id": "eleven_v3", "name": "Eleven v3 (Previous gen)", "type": "tts"},
}

// registerTTSAdmin adds the dashboard voice picker routes (from 9router
// src/app/api/media-providers/tts/*), served with the provider's first
// active account.
func (s *Server) registerTTSAdmin(mux *http.ServeMux) {
	serve := func(w http.ResponseWriter, r *http.Request, provider, action string) {
		res, err := s.Chat.AdminVoices(r.Context(), provider, r.URL.Query().Get("lang"), r.URL.Query().Get("voice_type"), action)
		if err != nil {
			status, msg := errorStatus(err)
			var ge *gateway.Error
			if errors.As(err, &ge) && ge.Upstream && ge.Status != http.StatusBadRequest {
				status = http.StatusBadGateway // the provider refused, not this route
			}
			writeJSON(w, status, map[string]any{"error": msg})
			return
		}
		defer res.Body.Close()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(res.Status)
		_, _ = io.Copy(w, res.Body)
	}
	mux.HandleFunc("GET /api/media-providers/tts/voices", func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Query().Get("provider")
		if p == "" {
			p = "edge-tts"
		}
		serve(w, r, p, "voices")
	})
	mux.HandleFunc("GET /api/media-providers/tts/{provider}/voices", func(w http.ResponseWriter, r *http.Request) {
		p := r.PathValue("provider")
		if p == "minimax" && r.URL.Query().Get("provider") == "minimax-cn" {
			p = "minimax-cn"
		}
		serve(w, r, p, "voices")
	})
	mux.HandleFunc("GET /api/media-providers/tts/elevenlabs/models", func(w http.ResponseWriter, r *http.Request) {
		res, err := s.Chat.AdminVoices(r.Context(), "elevenlabs", "", "", "tts-models")
		if err == nil {
			defer res.Body.Close()
			var live struct {
				Models []any `json:"models"`
			}
			if res.Status == http.StatusOK && json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&live) == nil && len(live.Models) > 0 {
				writeJSON(w, http.StatusOK, map[string]any{"models": live.Models, "source": "live"})
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"models": elevenLabsModels, "source": "static"})
	})
}
