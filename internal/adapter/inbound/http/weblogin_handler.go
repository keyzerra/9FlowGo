package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/weblogin"
	"github.com/keyzerra/9FlowGo/internal/application/management"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// registerWebLogin ports 9router src/app/api/providers/web-login/route.js:
// interactive browser login for web-cookie providers. Without a browser the
// POST resolves to the source's missing-Chrome error state.
func (s *Server) registerWebLogin(mux *http.ServeMux) {
	if s.Connections == nil {
		return
	}

	mux.HandleFunc("GET /api/providers/web-login", func(w http.ResponseWriter, r *http.Request) {
		provider := r.URL.Query().Get("provider")
		if provider == "" {
			writeJSON(w, http.StatusOK, map[string]any{
				"providers": weblogin.ListWebLoginProviders(),
				"profiles":  weblogin.ListWebLoginProfiles(),
			})
			return
		}
		session := weblogin.GetWebLoginStatus(provider)
		if session == nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "No login session for this provider"})
			return
		}
		if session.Status == "success" && session.SavedConnectionID == "" {
			s.saveWebLoginConnection(r, provider, session)
		}
		var errVal any
		if session.Error != "" {
			errVal = session.Error
		}
		var connID any
		if session.SavedConnectionID != "" {
			connID = session.SavedConnectionID
		}
		var emailVal any
		if session.AccountEmail != "" {
			emailVal = session.AccountEmail
		}
		var preview any
		if session.Credential != "" {
			runes := []rune(session.Credential)
			if len(runes) > 10 {
				runes = runes[:10]
			}
			preview = string(runes) + "…"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"provider":          provider,
			"status":            session.Status,
			"profile":           nullableString(session.Profile),
			"error":             errVal,
			"connectionId":      connID,
			"email":             emailVal,
			"credentialPreview": preview,
		})
	})

	mux.HandleFunc("POST /api/providers/web-login", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Provider string `json:"provider"`
			Profile  string `json:"profile"`
		}
		if err := decode(r, &in); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to start login"})
			return
		}
		provider := strings.TrimSpace(in.Provider)
		profile := strings.TrimSpace(in.Profile)
		if profile == "" {
			profile = "default"
		}
		if _, ok := weblogin.GetWebLoginConfig(provider); !ok {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": `Web login not supported for "` + provider + `"`})
			return
		}
		session, err := weblogin.StartWebLogin(provider, profile)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{
			"provider": provider, "profile": session.Profile, "status": session.Status,
		})
	})

	mux.HandleFunc("DELETE /api/providers/web-login", func(w http.ResponseWriter, r *http.Request) {
		provider := r.URL.Query().Get("provider")
		if provider == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "provider is required"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"cancelled": weblogin.CancelWebLogin(provider)})
	})
}

func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// saveWebLoginConnection ports the "saved once on success" block of the GET
// handler: identity probe, find-or-update the web-login row, else create one.
func (s *Server) saveWebLoginConnection(r *http.Request, provider string, session *weblogin.Session) {
	ctx := r.Context()
	cfg, _ := weblogin.GetWebLoginConfig(provider)
	identity := weblogin.FetchWebIdentity(provider, session.Credential)
	if identity.Status == "invalid" {
		session.Status = "error"
		session.Error = identity.Error
		if session.Error == "" {
			session.Error = "The captured session was rejected"
		}
		return
	}
	providerName := provider
	if s.Catalog != nil {
		if p, ok := s.Catalog.Lookup(provider); ok && p.Name != "" {
			providerName = p.Name
		}
	}
	email := identity.Email
	name := email
	if name == "" {
		name = providerName
	}
	session.AccountEmail = email
	psd := map[string]any{"authMethod": "web-login"}
	if cfg.CredentialFrom == "localStorageValue" {
		psd["tokenSource"] = "localStorage"
	}
	if email != "" {
		psd["email"] = email
	}

	rows, err := s.Connections.List(ctx)
	if err != nil {
		session.Status = "error"
		session.Error = err.Error()
		return
	}
	var webLoginRows []*connection.Connection
	for _, c := range rows {
		if c.Provider != provider {
			continue
		}
		if psdOf(c)["authMethod"] == "web-login" {
			webLoginRows = append(webLoginRows, c)
		}
	}
	// Newest first (JS sorts by updatedAt desc).
	for i := 1; i < len(webLoginRows); i++ {
		for j := i; j > 0 && webLoginRows[j].UpdatedAt.After(webLoginRows[j-1].UpdatedAt); j-- {
			webLoginRows[j], webLoginRows[j-1] = webLoginRows[j-1], webLoginRows[j]
		}
	}
	var existing *connection.Connection
	if email != "" {
		for _, c := range webLoginRows {
			if e, _ := psdOf(c)["email"].(string); e == email {
				existing = c
				break
			}
		}
	} else if len(webLoginRows) == 1 {
		existing = webLoginRows[0]
	}

	if existing != nil {
		merged := psdOf(existing)
		for k, v := range psd {
			merged[k] = v
		}
		b, _ := json.Marshal(merged)
		cred := session.Credential
		updated, err := s.Connections.Update(ctx, existing.ID, management.UpdateConnectionInput{
			Name:    &name,
			APIKey:  &cred,
			Active:  boolPtr(true),
			Options: map[string]string{connection.OAuthPSDOptionsKey: string(b)},
		})
		if err != nil {
			session.Status = "error"
			session.Error = err.Error()
			return
		}
		session.SavedConnectionID = updated.ID
		for _, duplicate := range webLoginRows {
			if duplicate.ID == existing.ID {
				continue
			}
			if email == "" {
				continue
			}
			if e, _ := psdOf(duplicate)["email"].(string); e != email {
				continue
			}
			_ = s.Connections.Delete(ctx, duplicate.ID)
		}
	} else {
		b, _ := json.Marshal(psd)
		c, err := s.Connections.Create(ctx, management.CreateConnectionInput{
			Provider: provider,
			AuthType: connection.AuthCookie,
			Name:     name,
			APIKey:   session.Credential,
			Priority: 1,
			Options:  map[string]string{connection.OAuthPSDOptionsKey: string(b)},
		})
		if err != nil {
			session.Status = "error"
			if errors.Is(err, shared.ErrConflict) {
				session.Error = "A connection named \"" + name + "\" already exists — edit or delete it first"
			} else {
				session.Error = err.Error()
			}
			return
		}
		session.SavedConnectionID = c.ID
	}
	session.Credential = ""
}

func psdOf(c *connection.Connection) map[string]any {
	out := map[string]any{}
	if c == nil || c.Options == nil {
		return out
	}
	if raw := c.Options[connection.OAuthPSDOptionsKey]; raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func boolPtr(b bool) *bool { return &b }
