package http

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/proxypool"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

type proxyPoolDTO struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	ProxyURL     string     `json:"proxyUrl"` // in full: the page edits it and skips known ones on import
	NoProxy      string     `json:"noProxy"`
	IsActive     bool       `json:"isActive"`
	StrictProxy  bool       `json:"strictProxy"`
	Type         string     `json:"type"`
	HasSecret    bool       `json:"hasRelaySecret,omitempty"`
	TestStatus   string     `json:"testStatus"`
	LastError    *string    `json:"lastError"`
	LastTestedAt *time.Time `json:"lastTestedAt"`
	CreatedAt    time.Time  `json:"createdAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`

	BoundConnectionCount *int `json:"boundConnectionCount,omitempty"`
}

func toProxyPoolDTO(p *proxypool.Pool) proxyPoolDTO {
	var lastError *string
	if p.LastError != "" {
		lastError = &p.LastError
	}
	return proxyPoolDTO{ID: p.ID, Name: p.Name, ProxyURL: p.ProxyURL, NoProxy: p.NoProxy,
		IsActive: p.Active, StrictProxy: p.Strict, Type: p.Type, HasSecret: p.RelaySecret != "", TestStatus: p.TestStatus, LastError: lastError,
		LastTestedAt: p.LastTestedAt, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
}

// proxyPoolBody holds the fields as sent: like the original, a value of the
// wrong type counts as empty (or false) instead of failing the request.
type proxyPoolBody map[string]any

func (b proxyPoolBody) text(k string, to *string) {
	if v, ok := b[k]; ok {
		s, _ := v.(string)
		*to = strings.TrimSpace(s)
	}
}

func (b proxyPoolBody) flag(k string, to *bool) {
	if v, ok := b[k]; ok {
		*to = v == true
	}
}

// merge applies the body over cur. A URL shown with a hidden password by an
// older client keeps the stored one.
func (b proxyPoolBody) merge(cur proxypool.Input) proxypool.Input {
	stored := cur.ProxyURL
	b.text("name", &cur.Name)
	b.text("proxyUrl", &cur.ProxyURL)
	if cur.ProxyURL != "" && cur.ProxyURL == proxypool.RedactURL(stored) {
		cur.ProxyURL = stored
	}
	b.text("noProxy", &cur.NoProxy)
	b.text("type", &cur.Type)
	b.flag("isActive", &cur.Active)
	b.flag("strictProxy", &cur.Strict)
	if s, _ := b["relaySecret"].(string); s != "" { // empty keeps the stored secret
		cur.RelaySecret = s
	}
	return cur
}

// wrapPool is the { proxyPool } envelope of the original API. The fields stay
// at the top level too, for 9FlowGo's own clients.
func wrapPool(p *proxypool.Pool) any {
	dto := toProxyPoolDTO(p)
	return struct {
		proxyPoolDTO
		ProxyPool proxyPoolDTO `json:"proxyPool"`
	}{dto, dto}
}

func (s *Server) registerProxyPools(mux *http.ServeMux) {
	svc := s.ProxyPools
	mux.HandleFunc("GET /api/proxy-pools", func(w http.ResponseWriter, r *http.Request) {
		ps, err := svc.List(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		q := r.URL.Query()
		activeFilter := -1
		switch q.Get("isActive") {
		case "true":
			activeFilter = 1
		case "false":
			activeFilter = 0
		}
		testStatus := q.Get("testStatus")
		includeUsage := q.Get("includeUsage") == "true"
		usage := map[string]int{}
		if includeUsage {
			if usage, err = svc.Bound(r.Context()); err != nil {
				writeDomainError(w, err)
				return
			}
		}
		out := make([]proxyPoolDTO, 0, len(ps))
		for _, p := range ps {
			if activeFilter >= 0 && (activeFilter == 1) != p.Active {
				continue
			}
			if testStatus != "" && p.TestStatus != testStatus {
				continue
			}
			dto := toProxyPoolDTO(p)
			if includeUsage {
				n := usage[p.ID]
				dto.BoundConnectionCount = &n
			}
			out = append(out, dto)
		}
		writeJSON(w, http.StatusOK, map[string]any{"proxyPools": out})
	})
	mux.HandleFunc("POST /api/proxy-pools", func(w http.ResponseWriter, r *http.Request) {
		var b proxyPoolBody
		if err := decode(r, &b); err != nil {
			writeDomainError(w, err)
			return
		}
		p, err := svc.Create(r.Context(), b.merge(proxypool.Input{Active: true}))
		respond(w, http.StatusCreated, p, err, wrapPool)
	})
	deploy := func(w http.ResponseWriter, r *http.Request, platform string) {
		w.Header().Set("Cache-Control", "no-store")
		var b struct {
			Name        string `json:"name"`
			ProjectName string `json:"projectName"`
			SiteName    string `json:"siteName"`
			Token       string `json:"token"`
			// Original field names, accepted for compatibility.
			VercelToken  string `json:"vercelToken"`
			APIToken     string `json:"apiToken"`
			DenoToken    string `json:"denoToken"`
			NetlifyToken string `json:"netlifyToken"`
			AccountID    string `json:"accountId"`
			OrgDomain    string `json:"orgDomain"`
		}
		if err := decode(r, &b); err != nil {
			writeDomainError(w, err)
			return
		}
		creds := map[string]string{
			"token":     strings.TrimSpace(firstNonEmptyStr(b.Token, b.VercelToken, b.APIToken, b.DenoToken, b.NetlifyToken)),
			"accountId": strings.TrimSpace(b.AccountID), "orgDomain": strings.TrimSpace(b.OrgDomain),
		}
		missing := ""
		switch {
		case platform == "cloudflare" && (creds["token"] == "" || creds["accountId"] == ""):
			missing = "Cloudflare Account ID and API Token are required"
		case platform == "deno" && creds["orgDomain"] == "":
			missing = "Organization domain is required"
		case creds["token"] == "":
			missing = map[string]string{"vercel": "Vercel", "deno": "Deno Deploy", "netlify": "Netlify"}[platform] + " API token is required"
		}
		if missing != "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": missing})
			return
		}
		p, err := svc.DeployRelay(r.Context(), platform, firstNonEmptyStr(b.Name, b.ProjectName, b.SiteName), creds)
		if err != nil {
			status, msg := http.StatusInternalServerError, firstNonEmptyStr(err.Error(), "Deploy failed")
			var re *port.RelayDeployError
			if errors.As(err, &re) {
				status = re.Status
			} else if errors.Is(err, shared.ErrInvalid) {
				status, msg = errorStatus(err)
			}
			writeJSON(w, status, map[string]any{"error": msg})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"proxyPool": toProxyPoolDTO(p), "deployUrl": p.ProxyURL})
	}
	for _, pl := range []string{"vercel", "cloudflare", "deno", "netlify"} {
		mux.HandleFunc("POST /api/proxy-pools/"+pl+"-deploy", func(w http.ResponseWriter, r *http.Request) { deploy(w, r, pl) })
	}
	mux.HandleFunc("GET /api/proxy-pools/relay-template", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		code, secret, err := svc.RelayTemplate(r.URL.Query().Get("platform"))
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"code": code, "relaySecret": secret,
			"note": "Deploy this code, then create a pool with type, proxyUrl (the deployed URL) and this relaySecret."})
	})
	// find answers 404 itself when there is no such pool.
	find := func(w http.ResponseWriter, r *http.Request) (*proxypool.Pool, bool) {
		p, err := svc.Get(r.Context(), r.PathValue("id"))
		if errors.Is(err, shared.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "Proxy pool not found"})
		} else if err != nil {
			writeDomainError(w, err)
		}
		return p, err == nil
	}
	mux.HandleFunc("GET /api/proxy-pools/{id}", func(w http.ResponseWriter, r *http.Request) {
		p, ok := find(w, r)
		if !ok {
			return
		}
		var err error
		respond(w, http.StatusOK, p, err, wrapPool)
	})
	mux.HandleFunc("PUT /api/proxy-pools/{id}", func(w http.ResponseWriter, r *http.Request) {
		cur, ok := find(w, r)
		if !ok {
			return
		}
		var b proxyPoolBody
		if err := decode(r, &b); err != nil {
			writeDomainError(w, err)
			return
		}
		in := b.merge(cur.Input())
		p, err := svc.Update(r.Context(), cur.ID, in)
		respond(w, http.StatusOK, p, err, wrapPool)
	})
	mux.HandleFunc("DELETE /api/proxy-pools/{id}", func(w http.ResponseWriter, r *http.Request) {
		p, ok := find(w, r)
		if !ok {
			return
		}
		id := p.ID
		bound, err := svc.Bound(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if n := bound[id]; n > 0 {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "Proxy pool is currently in use", "boundConnectionCount": n})
			return
		}
		if err := svc.Delete(r.Context(), id); err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	})
	mux.HandleFunc("POST /api/proxy-pools/{id}/test", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			TestURL   string `json:"testUrl"`
			TimeoutMs int    `json:"timeoutMs"`
		}
		if _, ok := find(w, r); !ok {
			return
		}
		if r.ContentLength != 0 {
			if err := decode(r, &b); err != nil {
				writeDomainError(w, err)
				return
			}
		}
		res, err := svc.Test(r.Context(), r.PathValue("id"), b.TestURL, time.Duration(b.TimeoutMs)*time.Millisecond)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         res.OK,
			"status":     res.Status,
			"statusText": nullStr(res.StatusText),
			"error":      nullStr(res.Error),
			"elapsedMs":  res.LatencyMs,
			"testedAt":   time.Now().UTC().Format(time.RFC3339Nano),
		})
	})
}

func firstNonEmptyStr(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
