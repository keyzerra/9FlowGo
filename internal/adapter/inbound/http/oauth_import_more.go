package http

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	oauthadapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/oauth"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/upstream"
	"github.com/keyzerra/9FlowGo/internal/application/management"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// Credential import routes of Gelombang 2 (9router src/app/api/oauth/*).

func (s *Server) registerMoreOAuthImports(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/oauth/iflow/cookie", s.iflowCookieImport)
	if s.OAuth != nil {
		mux.HandleFunc("POST /api/oauth/grok-cli/bulk-import", s.grokCLIBulkImport)
		mux.HandleFunc("POST /api/oauth/zed/import", s.zedImport)
		mux.HandleFunc("POST /api/oauth/cursor/import", s.cursorImport)
		mux.HandleFunc("GET /api/oauth/cursor/import", s.cursorImportInfo)
		mux.HandleFunc("POST /api/oauth/codex/import-token", s.codexImportToken)
		mux.HandleFunc("POST /api/oauth/codex/bulk-import", s.codexBulkImport)
		mux.HandleFunc("POST /api/oauth/kiro/import", s.kiroImport)
		mux.HandleFunc("POST /api/oauth/kiro/api-key", s.kiroAPIKeyImport)
		mux.HandleFunc("POST /api/oauth/kiro/import-cli-proxy", s.kiroCLIProxyImport)
		mux.HandleFunc("GET /api/oauth/kiro/social-authorize", s.kiroSocialAuthorize)
		mux.HandleFunc("POST /api/oauth/kiro/social-exchange", s.kiroSocialExchange)
		mux.HandleFunc("POST /api/oauth/xiaomi-mimo/login/start", s.mimoLoginStart)
		mux.HandleFunc("GET /api/oauth/xiaomi-mimo/login/status", s.mimoLoginStatus)
		// The lease routes talk to a desktop app on this machine.
		for _, id := range []string{"minimax-code", "minimax-code-global"} {
			mux.HandleFunc("GET /api/oauth/"+id+"/lease-status", s.localOnly(miniMaxLeaseStatus))
			mux.HandleFunc("POST /api/oauth/"+id+"/lease-connect", s.localOnly(s.miniMaxLeaseConnect(id)))
		}
	}
	// Auto-import reads the server machine's keyring: local requests only.
	mux.HandleFunc("GET /api/oauth/zed/auto-import", s.localOnly(s.zedAutoImport))
	// Cursor auto-import reads the local IDE database: local requests only.
	mux.HandleFunc("GET /api/oauth/cursor/auto-import", s.localOnly(s.cursorAutoImport))
	mux.HandleFunc("GET /api/oauth/kiro/auto-import", s.localOnly(s.kiroAutoImport))
	mux.HandleFunc("GET /api/oauth/commandcode/auto-import", s.localOnly(s.commandCodeAutoImport))
}

// jwtPayload decodes a JWT payload (decodeJwtPayload); nil when malformed.
func jwtPayload(token string) map[string]any {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil
	}
	seg := strings.TrimRight(parts[1], "=")
	b, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		if b, err = base64.RawStdEncoding.DecodeString(seg); err != nil {
			return nil
		}
	}
	var v map[string]any
	if json.Unmarshal(b, &v) != nil {
		return nil
	}
	return v
}

// jwtEmail mirrors decodeXaiIdTokenEmail / extractEmailFromAccessToken:
// email || preferred_username || sub.
func jwtEmail(token string) string {
	p := jwtPayload(token)
	for _, k := range []string{"email", "preferred_username", "sub"} {
		if s, ok := p[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// importAccounts reads the bulk-import body: an array, {accounts:[...]} or
// one object.
func importAccounts(raw json.RawMessage) []any {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	switch x := v.(type) {
	case []any:
		return x
	case map[string]any:
		if a, ok := x["accounts"].([]any); ok {
			return a
		}
		return []any{x}
	}
	return nil
}

func strField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// grokCLIBulkImport mirrors POST /api/oauth/grok-cli/bulk-import.
func (s *Server) grokCLIBulkImport(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
	if err != nil || !json.Valid(raw) {
		msg := "Invalid JSON body"
		if err != nil {
			msg += ": " + err.Error()
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": msg})
		return
	}
	accounts := importAccounts(raw)
	if len(accounts) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "No accounts provided"})
		return
	}
	results := []any{}
	success, failed := 0, 0
	for i, x := range accounts {
		res, err := s.grokCLIImportOne(r.Context(), x)
		if err != nil {
			failed++
			results = append(results, map[string]any{"index": i, "ok": false, "error": err.Error()})
			continue
		}
		success++
		res["index"], res["ok"] = i, true
		results = append(results, res)
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": len(accounts), "success": success, "failed": failed, "results": results})
}

func (s *Server) grokCLIImportOne(ctx context.Context, x any) (map[string]any, error) {
	acc, ok := x.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("Item is not an object")
	}
	access := strField(acc, "access_token", "accessToken")
	if access == "" {
		return nil, fmt.Errorf("Missing access_token / accessToken")
	}
	refresh := strField(acc, "refresh_token", "refreshToken")
	idToken := strField(acc, "id_token", "idToken")
	email := strField(acc, "email")
	if email == "" {
		email = firstStr(jwtEmail(idToken), jwtEmail(access))
	}
	var exp *time.Time
	if s := strField(acc, "expires_at", "expiresAt"); s != "" {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			exp = &t
		}
	} else if f, ok := acc["expires_at"].(float64); ok && f > 0 {
		t := time.UnixMilli(int64(f))
		exp = &t
	} else if f, ok := acc["expiresAt"].(float64); ok && f > 0 {
		t := time.UnixMilli(int64(f))
		exp = &t
	}
	if exp == nil {
		in, ok := acc["expires_in"].(float64)
		if !ok {
			in, _ = acc["expiresIn"].(float64)
		}
		if in > 0 {
			t := time.Now().Add(time.Duration(in * float64(time.Second)))
			exp = &t
		}
	}
	psd := map[string]any{"authMethod": "device_code"}
	if idToken != "" {
		psd["idToken"] = idToken
	}
	if email != "" {
		psd["email"] = email
	}
	if extra, ok := acc["providerSpecificData"].(map[string]any); ok {
		for k, v := range extra {
			psd[k] = v
		}
	}
	name := strField(acc, "displayName", "name")
	c, err := s.OAuth.Import(ctx, "grok-cli", firstStr(name, email), port.OAuthLogin{
		Tokens: connection.Tokens{AccessToken: access, RefreshToken: refresh, ExpiresAt: exp},
		Email:  email, DisplayName: name, PSD: psd,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": c.ID, "email": email}, nil
}

// psdOption encodes providerSpecificData for CreateConnectionInput.Options.
func psdOption(psd map[string]any) map[string]string {
	b, err := json.Marshal(psd)
	if err != nil {
		return nil
	}
	return map[string]string{connection.OAuthPSDOptionsKey: string(b)}
}

const iflowBrowserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/91.0.4472.124 Safari/537.36"

var reBXAuth = regexp.MustCompile(`BXAuth=([^;]+)`)

// iflowCookieImport mirrors POST /api/oauth/iflow/cookie: read the platform
// API key name with the BXAuth cookie, rotate the key, store it.
func (s *Server) iflowCookieImport(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Cookie string `json:"cookie"`
	}
	if err := decode(r, &in); err != nil || in.Cookie == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Cookie is required"})
		return
	}
	cookie := strings.TrimSpace(in.Cookie)
	if !strings.Contains(cookie, "BXAuth=") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Cookie must contain BXAuth field"})
		return
	}
	if strings.ContainsAny(cookie, "\r\n") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Cookie must contain BXAuth field"})
		return
	}
	if !strings.HasSuffix(cookie, ";") {
		cookie += ";"
	}
	e := s.importEndpoints()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	type apiKeyResult struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Data    struct {
			Name       string `json:"name"`
			APIKey     string `json:"apiKey"`
			ExpireTime any    `json:"expireTime"`
		} `json:"data"`
	}
	call := func(method string, body []byte) (int, *apiKeyResult, string, error) {
		req, err := http.NewRequestWithContext(ctx, method, e.IFlowAPIKey, bytes.NewReader(body))
		if err != nil {
			return 0, nil, "", err
		}
		req.Header.Set("Cookie", cookie)
		req.Header.Set("Accept", "application/json, text/plain, */*")
		req.Header.Set("User-Agent", iflowBrowserUA)
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
		req.Header.Set("Connection", "keep-alive")
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "https://platform.iflow.cn")
			req.Header.Set("Referer", "https://platform.iflow.cn/")
		} else {
			req.Header.Set("Sec-Fetch-Dest", "empty")
			req.Header.Set("Sec-Fetch-Mode", "cors")
			req.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		resp, err := e.Client.Do(req)
		if err != nil {
			return 0, nil, "", err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if resp.StatusCode/100 != 2 {
			return resp.StatusCode, nil, string(b), nil
		}
		var out apiKeyResult
		if err := json.Unmarshal(b, &out); err != nil {
			return resp.StatusCode, nil, "", err
		}
		return resp.StatusCode, &out, "", nil
	}

	status, got, errText, err := call(http.MethodGet, nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if got == nil {
		writeJSON(w, status, map[string]any{"error": "Failed to fetch API key info: " + errText})
		return
	}
	if !got.Success {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "API key fetch failed: " + got.Message})
		return
	}
	if got.Data.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Missing name in API key info"})
		return
	}
	body, _ := json.Marshal(map[string]any{"name": got.Data.Name})
	status, ref, errText, err := call(http.MethodPost, body)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if ref == nil {
		writeJSON(w, status, map[string]any{"error": "Failed to refresh API key: " + errText})
		return
	}
	if !ref.Success {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "API key refresh failed: " + ref.Message})
		return
	}
	if ref.Data.APIKey == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Missing API key in response"})
		return
	}
	save := ""
	if m := reBXAuth.FindStringSubmatch(cookie); m != nil {
		save = "BXAuth=" + m[1] + ";"
	}
	name := firstStr(ref.Data.Name, got.Data.Name)
	c, err := s.Connections.Create(r.Context(), management.CreateConnectionInput{
		Provider: "iflow", Name: name, APIKey: ref.Data.APIKey,
		Options: psdOption(map[string]any{"cookie": save, "expireTime": ref.Data.ExpireTime}),
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	masked := ref.Data.APIKey
	if len(masked) > 10 {
		masked = masked[:10]
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "connection": map[string]any{
		"id": c.ID, "provider": c.Provider, "email": name, "apiKey": fmt.Sprintf("%s...", masked),
		"expireTime": ref.Data.ExpireTime,
	}})
}

// zedAutoImport mirrors GET /api/oauth/zed/auto-import.
func (s *Server) zedAutoImport(w http.ResponseWriter, r *http.Request) {
	res := s.importEndpoints().ZedIDE()
	if !res.Found {
		var cu any
		if res.CredentialsURL != "" {
			cu = res.CredentialsURL
		}
		writeJSON(w, http.StatusOK, map[string]any{"found": false, "error": firstStr(res.Error, "Zed IDE credentials not found"), "credentialsUrl": cu})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"found": true, "userId": res.UserID, "accessToken": res.AccessToken,
		"systemId": res.SystemID, "credentialsUrl": res.CredentialsURL})
}

// zedImport mirrors POST /api/oauth/zed/import: validate the session with
// GET /client/users/me, then store it.
func (s *Server) zedImport(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AccessToken any `json:"accessToken"`
		UserID      any `json:"userId"`
		SystemID    any `json:"systemId"`
	}
	if err := decode(r, &in); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	token, _ := in.AccessToken.(string)
	token = strings.TrimSpace(token)
	userID := ""
	if in.UserID != nil {
		userID = strings.TrimSpace(fmt.Sprint(in.UserID))
		if f, ok := in.UserID.(float64); ok {
			userID = strconv.FormatFloat(f, 'f', -1, 64)
		}
	}
	systemID, _ := in.SystemID.(string)
	systemID = strings.TrimSpace(systemID)
	if systemID == "" {
		systemID = randomID()
	}
	if token == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Access token is required"})
		return
	}
	if userID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "User id is required"})
		return
	}
	if strings.ContainsAny(token+userID+systemID, "\r\n") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Access token is required"})
		return
	}
	e := s.importEndpoints()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, e.ZedUser, nil)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", userID+" "+token)
	req.Header.Set("x-zed-system-id", systemID)
	resp, err := e.Client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": err.Error()})
		return
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	var user map[string]any
	_ = json.Unmarshal(b, &user)
	if resp.StatusCode/100 != 2 {
		msg := firstStr(strField(user, "message"), firstStr(strField(asObj(user["error"]), "message"), firstStr(strField(user, "error"), string(b))))
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": firstStr(msg, "Zed token validation failed")})
		return
	}
	org := upstream.ResolveZedOrganizationID("", user)
	email := strField(user, "email")
	display := firstStr(strField(user, "name"), firstStr(strField(user, "display_name"), firstStr(strField(user, "username"), "Zed "+userID)))
	c, err := s.OAuth.Import(r.Context(), "zed", display, port.OAuthLogin{
		Tokens: connection.Tokens{AccessToken: token}, Email: email, DisplayName: display,
		PSD: map[string]any{"authMethod": "imported", "userId": userID, "systemId": systemID, "organizationId": org},
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	var em any
	if email != "" {
		em = email
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "connection": map[string]any{
		"id": c.ID, "provider": c.Provider, "email": em, "displayName": display}})
}

// randomID returns a random UUID v4 (crypto.randomUUID).
func randomID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// miniMaxLeaseStatus mirrors GET /api/oauth/minimax-code/lease-status: is the
// desktop app installed, running and signed in? Leases nothing.
func miniMaxLeaseStatus(w http.ResponseWriter, r *http.Request) {
	dataDir := strings.TrimSpace(r.URL.Query().Get("data_dir"))
	if dataDir == "" {
		dataDir = upstream.MiniMaxDataDir("")
	}
	out, err := upstream.MiniMaxLeaseStatus(r.Context(), dataDir)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"found": false, "dataDir": dataDir, "error": upstream.LeaseErrorCode(err), "message": err.Error()})
		return
	}
	out["found"], out["dataDir"] = true, dataDir
	writeJSON(w, http.StatusOK, out)
}

// miniMaxLeaseConnect mirrors POST /api/oauth/minimax-code/lease-connect.
func (s *Server) miniMaxLeaseConnect(provider string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			DataDir string `json:"dataDir"`
		}
		if err := decode(r, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid or empty request body"})
			return
		}
		dataDir := strings.TrimSpace(in.DataDir)
		if dataDir == "" {
			dataDir = upstream.MiniMaxDataDir("")
		}
		// Prove that the desktop app can serve before storing anything.
		if err := upstream.CheckMiniMaxLease(r.Context(), dataDir); err != nil {
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "code": upstream.LeaseErrorCode(err)})
			return
		}
		name := "MiniMax Desktop (Lease)"
		if provider == "minimax-code-global" {
			name = "MiniMax Desktop (Lease, Global)"
		}
		c, reused, err := s.OAuth.ImportLease(r.Context(), provider, name, dataDir, upstream.MiniMaxDataDir)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		out := map[string]any{"success": true, "connection": map[string]any{"id": c.ID, "provider": c.Provider}}
		if reused {
			out["reused"] = true
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// ===================== Cursor import (src/app/api/oauth/cursor) =====================

// cursorImportInfo mirrors GET /api/oauth/cursor/import: the paste-token
// instructions the dashboard shows when the IDE database cannot be read.
func (s *Server) cursorImportInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"provider": "cursor",
		"method":   "import_token",
		"instructions": map[string]any{
			"title": "How to get your Cursor token",
			"steps": []string{
				"1. Open Cursor IDE and make sure you're logged in",
				"2. Find the state.vscdb file:",
				"   - Linux: ~/.config/Cursor/User/globalStorage/state.vscdb",
				"   - macOS: /Users/<user>/Library/Application Support/Cursor/User/globalStorage/state.vscdb",
				"   - Windows: %APPDATA%\\Cursor\\User\\globalStorage\\state.vscdb",
				"3. Open the database with SQLite browser or CLI:",
				"   sqlite3 state.vscdb \"SELECT value FROM itemTable WHERE key='cursorAuth/accessToken'\"",
				"4. Also get the machine ID:",
				"   sqlite3 state.vscdb \"SELECT value FROM itemTable WHERE key='storage.serviceMachineId'\"",
				"5. Paste both values in the form below",
			},
		},
		"requiredFields": []map[string]any{
			{"name": "accessToken", "label": "Access Token", "description": "From cursorAuth/accessToken in state.vscdb", "type": "textarea"},
			{"name": "machineId", "label": "Machine ID", "description": "From storage.serviceMachineId in state.vscdb", "type": "text"},
		},
	})
}

// cursorAutoImport mirrors GET /api/oauth/cursor/auto-import.
func (s *Server) cursorAutoImport(w http.ResponseWriter, r *http.Request) {
	res := oauthadapter.CursorAutoImport()
	if !res.Found {
		out := map[string]any{"found": false}
		if res.Error != "" {
			out["error"] = res.Error
		}
		if res.WindowsManual {
			out["windowsManual"] = true
			out["dbPath"] = res.DBPath
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	out := map[string]any{"found": true, "accessToken": res.AccessToken, "machineId": res.MachineID}
	if res.RefreshToken != "" {
		out["refreshToken"] = res.RefreshToken
	}
	if res.DpopJwk != nil {
		out["dpopJwk"] = res.DpopJwk
	}
	writeJSON(w, http.StatusOK, out)
}

// cursorImport mirrors POST /api/oauth/cursor/import: the pasted token is
// validated locally (Cursor has no plain HTTP validation endpoint) and stored.
func (s *Server) cursorImport(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AccessToken  any `json:"accessToken"`
		MachineID    any `json:"machineId"`
		RefreshToken any `json:"refreshToken"`
		DpopJwk      any `json:"dpopJwk"`
	}
	if err := decode(r, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid request body"})
		return
	}
	accessToken, _ := in.AccessToken.(string)
	machineID, _ := in.MachineID.(string)
	refreshToken, _ := in.RefreshToken.(string)
	accessToken, machineID = strings.TrimSpace(accessToken), strings.TrimSpace(machineID)
	if err := oauthadapter.CursorValidateImport(accessToken, machineID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	var dpop map[string]any
	if m, ok := in.DpopJwk.(map[string]any); ok {
		if m["kty"] == "EC" && m["crv"] == "P-256" {
			if _, ok := m["x"].(string); ok {
				if _, ok := m["y"].(string); ok {
					if _, ok := m["d"].(string); ok {
						dpop = m
					}
				}
			}
		}
		if dpop == nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Cursor DPoP key must be a P-256 private JWK"})
			return
		}
	}
	email, userID := oauthadapter.CursorExtractUserInfo(accessToken)
	name := firstStr(email, "Cursor")
	psd := map[string]any{"machineId": machineID, "authMethod": "imported", "provider": "Imported"}
	if userID != "" {
		psd["userId"] = userID
	}
	if dpop != nil {
		psd["dpopJwk"] = dpop
		psd["tokenType"] = "DPoP"
	}
	exp := time.Now().Add(24 * time.Hour)
	token := port.OAuthLogin{
		Tokens: connection.Tokens{AccessToken: accessToken, ExpiresAt: &exp},
		Email:  email, PSD: psd,
	}
	if strings.HasPrefix(refreshToken, "session_rt_") {
		token.RefreshToken = refreshToken
	}
	if s.OAuth == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "oauth service not configured"})
		return
	}
	c, err := s.OAuth.Import(r.Context(), "cursor", name, token)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	var em any
	if email != "" {
		em = email
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "connection": map[string]any{
		"id": c.ID, "provider": c.Provider, "email": em}})
}

// ===================== Codex import (src/app/api/oauth/codex) =====================

// codexJWTClaims reads the fields import-token / bulk-import backfill from a
// token that happens to be a JWT.
func codexJWTClaims(token string) (email, accountID, planType string) {
	p := jwtPayload(token)
	if p == nil {
		return "", "", ""
	}
	auth, _ := p["https://api.openai.com/auth"].(map[string]any)
	profile, _ := p["https://api.openai.com/profile"].(map[string]any)
	email = firstStr(strField(profile, "email"), strField(p, "email"), strField(p, "preferred_username"))
	if auth != nil {
		accountID = firstStr(strField(auth, "chatgpt_account_id"), strField(p, "account_id"))
		planType = firstStr(strField(auth, "chatgpt_plan_type"), strField(p, "plan_type"))
	}
	return email, accountID, planType
}

// codexImportToken mirrors POST /api/oauth/codex/import-token: a pasted ChatGPT
// access token stored as an access_token connection (no refresh flow).
func (s *Server) codexImportToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AccessToken string `json:"accessToken"`
		Name        string `json:"name"`
	}
	if err := decode(r, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid request body"})
		return
	}
	token := strings.TrimSpace(in.AccessToken)
	if token == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Access token is required"})
		return
	}
	email, accountID, planType := codexJWTClaims(token)
	psd := map[string]any{"authMethod": "access_token"}
	if accountID != "" {
		psd["chatgptAccountId"] = accountID
	}
	if planType != "" {
		psd["chatgptPlanType"] = planType
	}
	if p := jwtPayload(token); p != nil {
		if exp, ok := p["exp"].(float64); ok {
			psd["jwtExp"] = exp
		}
	}
	name := firstStr(in.Name, email, "ChatGPT Access Token")
	if s.OAuth == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "oauth service not configured"})
		return
	}
	c, err := s.OAuth.Import(r.Context(), "codex", name, port.OAuthLogin{
		Tokens: connection.Tokens{AccessToken: token}, Email: email, PSD: psd,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	conn := map[string]any{"id": c.ID, "provider": c.Provider, "email": nullStr(email), "name": name}
	conn["workspace"], conn["plan"] = nullStr(accountID), nullStr(planType)
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "connection": conn})
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// codexBulkImport mirrors POST /api/oauth/codex/bulk-import.
func (s *Server) codexBulkImport(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
	if err != nil || !json.Valid(raw) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON body"})
		return
	}
	accounts := importAccounts(raw)
	if len(accounts) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "No accounts provided"})
		return
	}
	if s.OAuth == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "oauth service not configured"})
		return
	}
	results := []any{}
	success, failed := 0, 0
	for i, x := range accounts {
		acc, ok := x.(map[string]any)
		if !ok {
			failed++
			results = append(results, map[string]any{"index": i, "ok": false, "error": "Item is not an object"})
			continue
		}
		access := strings.TrimSpace(strField(acc, "accessToken", "access_token"))
		if access == "" {
			failed++
			results = append(results, map[string]any{"index": i, "ok": false, "error": "Missing accessToken"})
			continue
		}
		psd := asObj(acc["providerSpecificData"])
		if psd == nil {
			psd = map[string]any{}
		}
		email := strField(acc, "email")
		if email == "" || strField(psd, "chatgptAccountId") == "" || strField(psd, "chatgptPlanType") == "" {
			jEmail, accID, plan := codexJWTClaims(firstStr(strField(acc, "idToken", "id_token"), access))
			if email == "" {
				email = jEmail
			}
			if strField(psd, "chatgptAccountId") == "" && accID != "" {
				psd["chatgptAccountId"] = accID
			}
			if strField(psd, "chatgptPlanType") == "" && plan != "" {
				psd["chatgptPlanType"] = plan
			}
		}
		expires := connection.Tokens{AccessToken: access, RefreshToken: strField(acc, "refreshToken", "refresh_token")}
		if exp := strField(acc, "expiresAt"); exp != "" {
			if t, err := time.Parse(time.RFC3339, exp); err == nil {
				expires.ExpiresAt = &t
			}
		} else if sec, ok := acc["expiresIn"].(float64); ok && sec > 0 {
			t := time.Now().Add(time.Duration(sec) * time.Second)
			expires.ExpiresAt = &t
		}
		name := firstStr(strField(acc, "name"), email, "ChatGPT Codex")
		c, err := s.OAuth.Import(r.Context(), "codex", name, port.OAuthLogin{
			Tokens: expires, Email: email, PSD: psd,
		})
		if err != nil {
			failed++
			results = append(results, map[string]any{"index": i, "ok": false, "error": err.Error()})
			continue
		}
		success++
		results = append(results, map[string]any{"index": i, "ok": true, "id": c.ID})
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": success, "failed": failed, "results": results})
}

// ===================== CommandCode auto-import =====================

// commandCodeAutoImport mirrors GET /api/oauth/commandcode/auto-import: reads
// ~/.commandcode/auth.json written by `commandcode login`.
func (s *Server) commandCodeAutoImport(w http.ResponseWriter, r *http.Request) {
	home, err := os.UserHomeDir()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"found": false, "error": "Command Code auth file not found."})
		return
	}
	paths := []string{filepath.Join(home, ".commandcode", "auth.json")}
	if runtime.GOOS == "windows" {
		app := os.Getenv("APPDATA")
		if app == "" {
			app = filepath.Join(home, "AppData", "Roaming")
		}
		paths = append(paths, filepath.Join(app, "commandcode", "auth.json"))
	}
	authPath := ""
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			authPath = p
			break
		}
	}
	if authPath == "" {
		writeJSON(w, http.StatusOK, map[string]any{"found": false,
			"error": "Command Code auth file not found. Checked:\n" + strings.Join(paths, "\n") + "\n\nRun 'commandcode login' in your terminal first."})
		return
	}
	raw, err := os.ReadFile(authPath)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"found": false, "error": err.Error()})
		return
	}
	var auth map[string]any
	if json.Unmarshal(raw, &auth) != nil {
		writeJSON(w, http.StatusOK, map[string]any{"found": false, "error": "auth.json is not valid JSON. Please run 'commandcode login' again."})
		return
	}
	apiKey := strings.TrimSpace(strField(auth, "apiKey"))
	if apiKey == "" {
		writeJSON(w, http.StatusOK, map[string]any{"found": false, "error": "No apiKey found in ~/.commandcode/auth.json. Please run 'commandcode login'."})
		return
	}
	found := map[string]any{"found": true, "apiKey": apiKey, "source": authPath}
	for _, k := range []string{"userId", "userName", "keyName", "authenticatedAt"} {
		if v, ok := auth[k]; ok && v != nil {
			found[k] = v
		} else {
			found[k] = nil
		}
	}
	writeJSON(w, http.StatusOK, found)
}

// ===================== Kiro import (src/app/api/oauth/kiro) =====================

// kiroRefreshThroughNode refreshes a Kiro token through the shared OAuth client.
func (s *Server) kiroRefreshThroughNode(ctx context.Context, refreshToken string, psd map[string]any) (port.OAuthLogin, error) {
	if s.Chat == nil || s.Chat.Resolver() == nil {
		return port.OAuthLogin{}, fmt.Errorf("provider resolver not available")
	}
	p, ok, err := s.Chat.Resolver().Provider(ctx, "kiro")
	if err != nil || !ok {
		return port.OAuthLogin{}, fmt.Errorf("kiro provider not found")
	}
	refresher, ok := s.OAuth.Client.(interface {
		RefreshConnection(ctx context.Context, p catalog.Provider, c *connection.Connection) (connection.Tokens, error)
	})
	if !ok {
		return port.OAuthLogin{}, fmt.Errorf("refresh not supported")
	}
	c, _ := connection.New("", "kiro", "Kiro", connection.AuthOAuth, 0, "", time.Now())
	c.RefreshToken = refreshToken
	if psd != nil {
		connection.SetPSD(c, psd)
	}
	t, err := refresher.RefreshConnection(ctx, p, c)
	if err != nil {
		return port.OAuthLogin{}, err
	}
	return port.OAuthLogin{Tokens: t}, nil
}

// kiroImport mirrors POST /api/oauth/kiro/import: a refresh token is exchanged
// for an access token (AWS OIDC for IDC, the social endpoint otherwise) and
// stored as an OAuth connection.
func (s *Server) kiroImport(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RefreshToken string `json:"refreshToken"`
		ClientID     string `json:"clientId"`
		ClientSecret string `json:"clientSecret"`
		Region       string `json:"region"`
		AuthMethod   string `json:"authMethod"`
		ProfileARN   string `json:"profileArn"`
	}
	if err := decode(r, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid request body"})
		return
	}
	refresh := strings.TrimSpace(in.RefreshToken)
	if refresh == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Refresh token is required"})
		return
	}
	if s.OAuth == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "oauth service not configured"})
		return
	}
	isIDC := in.ClientID != "" && in.ClientSecret != ""
	psd := map[string]any{}
	if isIDC {
		region := in.Region
		if region == "" {
			region = "us-east-1"
		}
		psd = map[string]any{"clientId": in.ClientID, "clientSecret": in.ClientSecret, "region": region, "authMethod": "idc"}
	}
	out, err := s.kiroRefreshThroughNode(r.Context(), refresh, psd)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	email := jwtEmail(out.AccessToken)
	authMethod, label := "imported", "Imported"
	if isIDC {
		authMethod, label = "idc", "Enterprise"
	}
	resolvedARN := firstStr(in.ProfileARN, strField(asObj(out.PSD), "profileArn"))
	finalPSD := map[string]any{"authMethod": authMethod, "provider": label}
	if resolvedARN != "" {
		finalPSD["profileArn"] = resolvedARN
	}
	if isIDC {
		finalPSD["clientId"], finalPSD["clientSecret"], finalPSD["region"] = in.ClientID, in.ClientSecret, firstStr(in.Region, "us-east-1")
	}
	refreshTok := out.RefreshToken
	if refreshTok == "" {
		refreshTok = refresh
	}
	if out.ExpiresAt == nil {
		exp := time.Now().Add(time.Hour)
		out.ExpiresAt = &exp
	}
	out.AccessToken, out.RefreshToken, out.PSD, out.Email = out.AccessToken, refreshTok, finalPSD, email
	c, err := s.OAuth.Import(r.Context(), "kiro", firstStr(email, "Kiro"), out)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "connection": map[string]any{
		"id": c.ID, "provider": c.Provider, "email": nullStr(email)}})
}

// kiroAPIKeyImport mirrors POST /api/oauth/kiro/api-key: the key is validated
// against the Amazon Q model catalog, then stored with authMethod=api_key.
func (s *Server) kiroAPIKeyImport(w http.ResponseWriter, r *http.Request) {
	var in struct {
		APIKey string `json:"apiKey"`
		Region string `json:"region"`
	}
	if err := decode(r, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid request body"})
		return
	}
	apiKey := strings.TrimSpace(in.APIKey)
	if apiKey == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "API key is required"})
		return
	}
	region := firstStr(in.Region, "us-east-1")
	if !validKiroRegion(region) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid region"})
		return
	}
	if err := validateKiroAPIKey(r.Context(), apiKey, region); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "API key validation failed"})
		return
	}
	email := jwtEmail(apiKey)
	if s.OAuth == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "oauth service not configured"})
		return
	}
	exp := time.Now().Add(365 * 24 * time.Hour)
	// API keys are long-lived bearer credentials (no refresh token).
	c, err := s.OAuth.Import(r.Context(), "kiro", firstStr(email, "Kiro API Key"), port.OAuthLogin{
		Tokens: connection.Tokens{AccessToken: apiKey, ExpiresAt: &exp},
		Email:  email,
		PSD:    map[string]any{"region": region, "authMethod": "api_key", "provider": "API Key"},
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "connection": map[string]any{
		"id": c.ID, "provider": c.Provider, "email": nullStr(email)}})
}

func validKiroRegion(region string) bool {
	if len(region) < 4 || len(region) > 32 {
		return false
	}
	for _, c := range region {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// validateKiroAPIKey calls ListAvailableModels on the Amazon Q surface the
// executor uses for inference.
func validateKiroAPIKey(ctx context.Context, apiKey, region string) error {
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	u := "https://q." + region + ".amazonaws.com/ListAvailableModels?origin=AI_EDITOR"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("TokenType", "API_KEY")
	req.Header.Set("x-amzn-kiro-agent-mode", "vibe")
	req.Header.Set("x-amzn-codewhisperer-optout", "true")
	req.Header.Set("User-Agent", "aws-sdk-js/1.0.0 ua/2.1 os/windows#10.0.26200 lang/js md/nodejs#22.21.1")
	resp, err := publicHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("Kiro API key rejected (HTTP %d)", resp.StatusCode)
	}
	return nil
}

// normalizeKiroExternalIdpAuth mirrors normalizeKiroExternalIdpAuth: a
// CLIProxyAPI auth JSON for a Microsoft external_idp Kiro account.
func normalizeKiroExternalIdpAuth(raw any) (port.OAuthLogin, error) {
	var input map[string]any
	switch v := raw.(type) {
	case string:
		if json.Unmarshal([]byte(v), &input) != nil {
			return port.OAuthLogin{}, fmt.Errorf("CLIProxyAPI auth JSON is invalid")
		}
	case map[string]any:
		input = v
	default:
		return port.OAuthLogin{}, fmt.Errorf("CLIProxyAPI auth JSON is required")
	}
	str := func(keys ...string) string { return strings.TrimSpace(strField(input, keys...)) }
	if am := str("auth_method", "authMethod"); am != "" && am != "external_idp" {
		return port.OAuthLogin{}, fmt.Errorf("Only external_idp Kiro auth is supported by this importer")
	}
	access, refresh := str("access_token", "accessToken"), str("refresh_token", "refreshToken")
	clientID := str("client_id", "clientId")
	endpoint := str("token_endpoint", "tokenEndpoint")
	profileARN, region := str("profile_arn", "profileArn"), firstStr(str("region"), "us-east-1")
	scope := ""
	if arr, ok := input["scopes"].([]any); ok {
		parts := make([]string, 0, len(arr))
		for _, s := range arr {
			if t, ok := s.(string); ok && strings.TrimSpace(t) != "" {
				parts = append(parts, strings.TrimSpace(t))
			}
		}
		scope = strings.Join(parts, " ")
	} else {
		scope = str("scope", "scopes")
	}
	if endpoint == "" {
		return port.OAuthLogin{}, fmt.Errorf("token_endpoint is required")
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme != "https" {
		return port.OAuthLogin{}, fmt.Errorf("token_endpoint must be a valid https URL")
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "login.microsoftonline.com" && host != "login.microsoft.com" && host != "login.windows.net" {
		return port.OAuthLogin{}, fmt.Errorf("token_endpoint must be a Microsoft login endpoint")
	}
	if access == "" {
		return port.OAuthLogin{}, fmt.Errorf("access_token is required")
	}
	if refresh == "" {
		return port.OAuthLogin{}, fmt.Errorf("refresh_token is required")
	}
	if clientID == "" {
		return port.OAuthLogin{}, fmt.Errorf("client_id is required")
	}
	if scope == "" {
		return port.OAuthLogin{}, fmt.Errorf("scopes is required")
	}
	if profileARN == "" {
		return port.OAuthLogin{}, fmt.Errorf("profile_arn is required")
	}
	email := str("email")
	if email == "" {
		claims := jwtPayload(access)
		email = firstStr(strField(claims, "email"), strField(claims, "preferred_username"), strField(claims, "upn"), strField(claims, "sub"))
	}
	var expiresAt time.Time
	if explicit := str("expired", "expires_at", "expiresAt"); explicit != "" {
		if t, err := time.Parse(time.RFC3339, explicit); err == nil {
			expiresAt = t
		}
	}
	if expiresAt.IsZero() {
		if sec, ok := input["expires_in"].(float64); ok && sec > 0 {
			expiresAt = time.Now().Add(time.Duration(sec) * time.Second)
		} else if sec, ok := input["expiresIn"].(float64); ok && sec > 0 {
			expiresAt = time.Now().Add(time.Duration(sec) * time.Second)
		} else if claims := jwtPayload(access); claims != nil {
			if exp, ok := claims["exp"].(float64); ok && exp > 0 {
				expiresAt = time.Unix(int64(exp), 0)
			} else {
				expiresAt = time.Now().Add(time.Hour)
			}
		} else {
			expiresAt = time.Now().Add(time.Hour)
		}
	}
	return port.OAuthLogin{
		Tokens: connection.Tokens{AccessToken: access, RefreshToken: refresh, ExpiresAt: &expiresAt},
		Email:  email,
		PSD: map[string]any{"profileArn": profileARN, "region": region, "authMethod": "external_idp",
			"provider": "CLIProxyAPI", "clientId": clientID, "tokenEndpoint": endpoint, "scope": scope},
	}, nil
}

// kiroCLIProxyImport mirrors POST /api/oauth/kiro/import-cli-proxy.
func (s *Server) kiroCLIProxyImport(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := decode(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "CLIProxyAPI import failed"})
		return
	}
	var rawAuth any = body
	for _, k := range []string{"cliProxyAuth", "auth", "json"} {
		if v, ok := body[k]; ok && v != nil {
			rawAuth = v
			break
		}
	}
	login, err := normalizeKiroExternalIdpAuth(rawAuth)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if s.OAuth == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "oauth service not configured"})
		return
	}
	c, err := s.OAuth.Import(r.Context(), "kiro", firstStr(login.Email, "Kiro"), login)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "connection": map[string]any{
		"id": c.ID, "provider": c.Provider, "email": nullStr(login.Email)}})
}

const kiroAuthService = "https://prod.us-east-1.auth.desktop.kiro.dev"

// pkcePair returns a random PKCE verifier and its S256 challenge.
func pkcePair() (string, string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	verifier := base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func kiroSocialRedirectURI() string { return "kiro://kiro.kiroAgent/authenticate-success" }

// kiroSocialAuthorize mirrors GET /api/oauth/kiro/social-authorize.
func (s *Server) kiroSocialAuthorize(w http.ResponseWriter, r *http.Request) {
	provider := r.URL.Query().Get("provider")
	if provider != "google" && provider != "github" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid provider. Use 'google' or 'github'"})
		return
	}
	idp := "Github"
	if provider == "google" {
		idp = "Google"
	}
	verifierBytes := make([]byte, 32)
	_, _ = rand.Read(verifierBytes)
	verifier := base64.RawURLEncoding.EncodeToString(verifierBytes)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	state := randomID()
	q := url.Values{}
	q.Set("idp", idp)
	q.Set("redirect_uri", kiroSocialRedirectURI())
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	q.Set("prompt", "select_account")
	writeJSON(w, http.StatusOK, map[string]any{
		"authUrl": kiroAuthService + "/login?" + q.Encode(), "state": state,
		"codeVerifier": verifier, "codeChallenge": challenge, "provider": provider,
	})
}

// kiroSocialExchange mirrors POST /api/oauth/kiro/social-exchange.
func (s *Server) kiroSocialExchange(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code         string `json:"code"`
		CodeVerifier string `json:"codeVerifier"`
		Provider     string `json:"provider"`
	}
	if err := decode(r, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid request body"})
		return
	}
	if in.Code == "" || in.CodeVerifier == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Missing required fields"})
		return
	}
	if in.Provider != "google" && in.Provider != "github" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid provider"})
		return
	}
	body, _ := json.Marshal(map[string]any{"code": in.Code, "code_verifier": in.CodeVerifier, "redirect_uri": kiroSocialRedirectURI()})
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, kiroAuthService+"/oauth/token", bytes.NewReader(body))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := publicHTTP.Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "Token exchange failed: " + string(raw)})
		return
	}
	var data map[string]any
	_ = json.Unmarshal(raw, &data)
	access, refresh := strField(data, "accessToken"), strField(data, "refreshToken")
	if access == "" {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "Token exchange returned no access token"})
		return
	}
	sec, ok := data["expiresIn"].(float64)
	if !ok || sec <= 0 {
		sec = 3600
	}
	exp := time.Now().Add(time.Duration(sec) * time.Second)
	email := jwtEmail(access)
	label := "Github"
	if in.Provider == "google" {
		label = "Google"
	}
	if s.OAuth == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "oauth service not configured"})
		return
	}
	c, err := s.OAuth.Import(r.Context(), "kiro", firstStr(email, "Kiro"), port.OAuthLogin{
		Tokens: connection.Tokens{AccessToken: access, RefreshToken: refresh, ExpiresAt: &exp},
		Email:  email,
		PSD:    map[string]any{"profileArn": strField(data, "profileArn"), "authMethod": in.Provider, "provider": label},
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "connection": map[string]any{
		"id": c.ID, "provider": c.Provider, "email": nullStr(email)}})
}

// kiroAutoImport mirrors GET /api/oauth/kiro/auto-import: extracts the refresh
// token from the AWS SSO cache and resolves the IDC client registration.
func (s *Server) kiroAutoImport(w http.ResponseWriter, r *http.Request) {
	home, _ := os.UserHomeDir()
	cachePath := filepath.Join(home, ".aws", "sso", "cache")
	entries, err := os.ReadDir(cachePath)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"found": false, "error": "AWS SSO cache not found. Please login to Kiro IDE first."})
		return
	}
	foundFile := ""
	var tokenData map[string]any
	readJSON := func(name string) map[string]any {
		b, err := os.ReadFile(filepath.Join(cachePath, name))
		if err != nil {
			return nil
		}
		var m map[string]any
		if json.Unmarshal(b, &m) != nil {
			return nil
		}
		return m
	}
	if data := readJSON("kiro-auth-token.json"); data != nil {
		if rt, _ := data["refreshToken"].(string); strings.HasPrefix(rt, "aorAAAAAG") {
			foundFile, tokenData = "kiro-auth-token.json", data
		}
	}
	if foundFile == "" {
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			data := readJSON(e.Name())
			if data == nil {
				continue
			}
			if rt, _ := data["refreshToken"].(string); strings.HasPrefix(rt, "aorAAAAAG") {
				foundFile, tokenData = e.Name(), data
				break
			}
		}
	}
	if foundFile == "" {
		writeJSON(w, http.StatusOK, map[string]any{"found": false, "error": "Kiro token not found in AWS SSO cache. Please login to Kiro IDE first."})
		return
	}
	clientID, clientSecret := "", ""
	if hash, _ := tokenData["clientIdHash"].(string); hash != "" {
		if c := readJSON(hash + ".json"); c != nil {
			clientID, clientSecret = strField(c, "clientId"), strField(c, "clientSecret")
		}
	}
	profileARN := ""
	appData := os.Getenv("APPDATA")
	profilePaths := []string{filepath.Join(home, ".config", "Kiro", "User", "globalStorage", "kiro.kiroagent", "profile.json")}
	if appData != "" {
		profilePaths = append([]string{filepath.Join(appData, "Kiro", "User", "globalStorage", "kiro.kiroagent", "profile.json")}, profilePaths...)
	}
	for _, p := range profilePaths {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var pd map[string]any
		if json.Unmarshal(b, &pd) == nil && strField(pd, "arn") != "" {
			re := regexp.MustCompile(`arn:aws:codewhisperer:[^:]+:`)
			profileARN = re.ReplaceAllString(strField(pd, "arn"), "arn:aws:codewhisperer:us-east-1:")
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"found": true, "refreshToken": tokenData["refreshToken"], "source": foundFile,
		"clientId": nilStr(clientID), "clientSecret": nilStr(clientSecret),
		"region": nilAny(tokenData["region"]), "authMethod": nilAny(tokenData["authMethod"]),
		"profileArn": nilStr(profileARN),
	})
}

func nilStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nilAny(v any) any { return v }
