package http

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	oauthadapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/oauth"
	"github.com/keyzerra/9FlowGo/internal/application/management"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// Credential imports that need no official OAuth client (from 9router
// src/app/api/oauth/gitlab/pat and src/app/api/oauth/xiaomi-mimo/{api-key,
// auto-import}). Validation goes to fixed upstream URLs only; keys are never
// returned to the browser.

// ImportEndpoints are the upstream URLs the imports validate against
// (overridable in tests).
type ImportEndpoints struct {
	GitLabUser    string
	MimoModels    string
	MimoAuthFiles []string
	IFlowAPIKey   string
	ZedUser       string
	ZedIDE        func() oauthadapter.ZedIDECredentials
	Client        *http.Client
}

func (s *Server) importEndpoints() ImportEndpoints {
	e := s.Imports
	if e.GitLabUser == "" {
		e.GitLabUser = "https://gitlab.com/api/v4/user"
	}
	if e.MimoModels == "" {
		e.MimoModels = "https://api.xiaomimimo.com/v1/models"
	}
	if e.ZedUser == "" {
		e.ZedUser = "https://cloud.zed.dev/client/users/me"
	}
	if e.ZedIDE == nil {
		e.ZedIDE = oauthadapter.ReadZedIDECredentials
	}
	if e.IFlowAPIKey == "" {
		e.IFlowAPIKey = "https://platform.iflow.cn/api/openapi/apikey"
	}
	if e.MimoAuthFiles == nil {
		e.MimoAuthFiles = mimoAuthFiles()
	}
	if e.Client == nil {
		e.Client = publicHTTP
	}
	return e
}

// mimoAuthFiles are where MiMoCode / MiMo Desktop keep auth.json.
func mimoAuthFiles() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	paths := []string{filepath.Join(home, ".local", "share", "mimocode", "auth.json")}
	switch runtime.GOOS {
	case "windows":
		app := os.Getenv("APPDATA")
		if app == "" {
			app = filepath.Join(home, "AppData", "Roaming")
		}
		paths = append(paths, filepath.Join(app, "Xiaomi MiMo", "auth.json"))
	case "darwin":
		paths = append(paths, filepath.Join(home, "Library", "Application Support", "mimocode", "auth.json"))
	}
	return paths
}

func keyHint(k string) string {
	if len(k) <= 8 {
		return "…"
	}
	return k[:3] + "…" + k[len(k)-4:]
}

func connSummary(id, provider, name string) map[string]any {
	return map[string]any{"id": id, "provider": provider, "name": name}
}

// mimoLocalKey reads the MiMo API key from the local auth.json.
func mimoLocalKey(paths []string) (key, uid, path string, err error) {
	for _, p := range paths {
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			continue
		}
		var auth struct {
			Xiaomi struct {
				Key      string `json:"key"`
				Metadata struct {
					UID string `json:"uid"`
				} `json:"metadata"`
			} `json:"xiaomi"`
		}
		if json.Unmarshal(b, &auth) != nil {
			return "", "", p, fmt.Errorf("auth.json is not valid JSON; sign in to Xiaomi MiMo again")
		}
		k := strings.TrimSpace(auth.Xiaomi.Key)
		if k == "" {
			return "", "", p, fmt.Errorf("no Xiaomi credentials in auth.json; sign in to Xiaomi MiMo")
		}
		if !strings.HasPrefix(k, "sk-") {
			return "", "", p, fmt.Errorf("the Xiaomi key is not an API key (expected sk- prefix)")
		}
		return k, auth.Xiaomi.Metadata.UID, p, nil
	}
	return "", "", "", fmt.Errorf("Xiaomi MiMo auth file not found (checked: %s)", strings.Join(paths, ", "))
}

// importMimoKey validates and stores (or updates) a MiMo API key.
func (s *Server) importMimoKey(ctx context.Context, key, uid string) (map[string]any, error) {
	e := s.importEndpoints()
	validated, modelCount := false, 0
	vctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(vctx, http.MethodGet, e.MimoModels, nil)
	req.Header.Set("Authorization", "Bearer "+key)
	if resp, err := e.Client.Do(req); err == nil {
		var body struct {
			Data []json.RawMessage `json:"data"`
		}
		if resp.StatusCode/100 == 2 && json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&body) == nil {
			validated, modelCount = true, len(body.Data)
		}
		resp.Body.Close()
	}
	name := "Xiaomi MiMo"
	if uid != "" {
		name = "Xiaomi " + uid
	}
	conns, err := s.Connections.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range conns {
		if c.Provider == "xiaomi-mimo" && (c.APIKey == key || (uid != "" && c.Name == name)) {
			up, err := s.Connections.Update(ctx, c.ID, management.UpdateConnectionInput{APIKey: &key})
			if err != nil {
				return nil, err
			}
			return map[string]any{"success": true, "validated": validated, "modelCount": modelCount, "updated": true,
				"connection": connSummary(up.ID, up.Provider, up.Name)}, nil
		}
	}
	c, err := s.Connections.Create(ctx, management.CreateConnectionInput{Provider: "xiaomi-mimo", Name: name, APIKey: key})
	if err != nil {
		return nil, err
	}
	return map[string]any{"success": true, "validated": validated, "modelCount": modelCount,
		"connection": connSummary(c.ID, c.Provider, c.Name)}, nil
}

// importMimoSession stores a session-only Xiaomi MiMo login: the passToken is
// kept in providerSpecificData (authMethod=session) and there is no API key.
func (s *Server) importMimoSession(ctx context.Context, pass, uid, userID, cUserID, region string) (map[string]any, error) {
	name := "Xiaomi MiMo"
	if uid != "" {
		name = "Xiaomi " + uid + " (Session)"
	}
	psd, _ := json.Marshal(map[string]any{
		"uid": nullStr(uid), "baseUrl": "https://api.xiaomimimo.com/v1", "authMethod": "session",
		"provider": "Session Login", "region": region, "mimoPassToken": pass,
		"mimoUserId": nullStr(userID), "mimoCUserId": nullStr(cUserID),
	})
	opts := map[string]string{connection.OAuthPSDOptionsKey: string(psd)}
	if existing, err := s.MimoSessionExisting(ctx, userID, region); err == nil && existing != nil {
		if _, err := s.Connections.Update(ctx, existing.ID, management.UpdateConnectionInput{Options: opts}); err != nil {
			return nil, err
		}
		return map[string]any{"success": true, "updated": true, "connection": connSummary(existing.ID, existing.Provider, existing.Name)}, nil
	}
	c, err := s.Connections.Create(ctx, management.CreateConnectionInput{Provider: "xiaomi-mimo", Name: name,
		AuthType: connection.AuthOAuth, Options: opts})
	if err != nil {
		return nil, err
	}
	return map[string]any{"success": true, "connection": connSummary(c.ID, c.Provider, c.Name)}, nil
}

// MimoSessionExisting finds a session connection with the same account and
// region (the original's dedup rule).
func (s *Server) MimoSessionExisting(ctx context.Context, userID, region string) (*connection.Connection, error) {
	if userID == "" {
		return nil, nil
	}
	conns, err := s.Connections.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range conns {
		if c.Provider != "xiaomi-mimo" || c.Options == nil {
			continue
		}
		var psd map[string]any
		if json.Unmarshal([]byte(c.Options[connection.OAuthPSDOptionsKey]), &psd) != nil {
			continue
		}
		if strField(psd, "mimoUserId") == userID && strField(psd, "region", "cn") == firstStr(region, "cn") && strField(psd, "authMethod") == "session" {
			return c, nil
		}
	}
	return nil, nil
}

func (s *Server) registerOAuthImports(mux *http.ServeMux) {
	if s.Connections == nil {
		return
	}
	s.registerMoreOAuthImports(mux)
	mux.HandleFunc("POST /api/oauth/gitlab/pat", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Token   string `json:"token"`
			BaseURL string `json:"baseUrl"`
		}
		if err := decode(r, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid request body"})
			return
		}
		tok := strings.TrimSpace(in.Token)
		if tok == "" || strings.ContainsAny(tok, "\r\n") {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Personal Access Token is required"})
			return
		}
		if b := strings.TrimRight(strings.TrimSpace(in.BaseURL), "/"); b != "" && b != "https://gitlab.com" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "only gitlab.com is supported"})
			return
		}
		e := s.importEndpoints()
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, e.GitLabUser, nil)
		req.Header.Set("Private-Token", tok)
		req.Header.Set("Accept", "application/json")
		resp, err := e.Client.Do(req)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "GitLab is unreachable"})
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": fmt.Sprintf("GitLab token verification failed (HTTP %d)", resp.StatusCode)})
			return
		}
		var user struct {
			Username    string `json:"username"`
			Name        string `json:"name"`
			Email       string `json:"email"`
			PublicEmail string `json:"public_email"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&user)
		name := firstStr(user.Name, firstStr(user.Username, firstStr(user.Email, firstStr(user.PublicEmail, "GitLab"))))
		c, err := s.Connections.Create(r.Context(), management.CreateConnectionInput{Provider: "gitlab", Name: name, APIKey: tok})
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "connection": connSummary(c.ID, c.Provider, c.Name)})
	})

	mux.HandleFunc("POST /api/oauth/xiaomi-mimo/api-key", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			APIKey        string `json:"apiKey"`
			UID           string `json:"uid"`
			MimoPassToken string `json:"mimoPassToken"`
			MimoUserID    string `json:"mimoUserId"`
			MimoCUserID   string `json:"mimoCUserId"`
			Region        string `json:"region"`
			BaseURL       string `json:"baseUrl"`
		}
		if err := decode(r, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid request body"})
			return
		}
		key := strings.TrimSpace(in.APIKey)
		pass := strings.TrimSpace(in.MimoPassToken)
		if key == "" && pass == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "API key is required"})
			return
		}
		if key != "" && (!strings.HasPrefix(key, "sk-") || strings.ContainsAny(key, "\r\n ")) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid key format — expected sk- prefix"})
			return
		}
		if key == "" {
			// Session-only login: the passToken is the credential, stored in PSD.
			out, err := s.importMimoSession(r.Context(), pass, strings.TrimSpace(in.UID), strings.TrimSpace(in.MimoUserID), strings.TrimSpace(in.MimoCUserID), firstStr(strings.TrimSpace(in.Region), "cn"))
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, out)
			return
		}
		out, err := s.importMimoKey(r.Context(), key, strings.TrimSpace(in.UID))
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	})

	// Auto-import reads the server machine's files: local requests only.
	mux.HandleFunc("GET /api/oauth/xiaomi-mimo/auto-import", s.localOnly(func(w http.ResponseWriter, r *http.Request) {
		key, uid, path, err := mimoLocalKey(s.importEndpoints().MimoAuthFiles)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"found": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"found": true, "uid": uid, "keyHint": keyHint(key), "source": path})
	}))
	mux.HandleFunc("POST /api/oauth/xiaomi-mimo/auto-import", s.localOnly(func(w http.ResponseWriter, r *http.Request) {
		key, uid, _, err := mimoLocalKey(s.importEndpoints().MimoAuthFiles)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"found": false, "error": err.Error()})
			return
		}
		out, err := s.importMimoKey(r.Context(), key, uid)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}))
}
