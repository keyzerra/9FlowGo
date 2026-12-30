package http

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"reflect"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/dashauth"
	"github.com/keyzerra/9FlowGo/internal/domain/auth"
	"github.com/keyzerra/9FlowGo/internal/domain/settings"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// /api/settings in the shape of 9router src/app/api/settings/route.js, for the
// original dashboard (web-ui/). 9FlowGo keeps the dashboard login settings
// apart (dashauth, /api/auth/config); the original UI reads and writes them
// here as flat fields (authMode, ssoType, oidc*, saml*, newPassword), so they
// are merged into the response and split out of a PATCH.

// settingsResponse is the settings plus the fields the original UI expects.
func (s *Server) settingsResponse(r *http.Request, st settings.Settings) (map[string]any, error) {
	raw, err := json.Marshal(st.Public())
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	// The Token Saver page reads customPromptConfig.presets as a list: never
	// send null for it (an unset config, or one without presets).
	if c := st.CustomPromptConfig; (c == nil || len(c.Presets) == 0) && st.CustomPrompt != "" {
		// A prompt saved before presets existed shows as one named Default.
		out["customPromptConfig"] = map[string]any{"active": "Default",
			"presets": []any{map[string]any{"name": "Default", "system": st.CustomPrompt, "pairs": []any{}}}}
	} else if c != nil {
		out["customPrompt"] = ""
		for _, p := range c.Presets {
			if p.Name == c.Active {
				out["customPrompt"] = p.System
			}
		}
	}
	cpc, _ := out["customPromptConfig"].(map[string]any)
	if cpc == nil {
		cpc = map[string]any{"active": ""}
	}
	if _, ok := cpc["presets"].([]any); !ok {
		cpc["presets"] = []any{}
	}
	out["customPromptConfig"] = cpc

	// Dashboard-only settings sit at the top level, over the original defaults.
	delete(out, "uiExtra")
	ids, err := s.providerIDs(r.Context())
	if err != nil {
		return nil, err
	}
	for _, key := range providerKeyedSettings {
		m, _ := out[key].(map[string]any)
		ui := make(map[string]any, len(m))
		for id, v := range m {
			ui[ids.uiProvider(id)] = v
		}
		out[key] = ui
	}
	if out["dnsToolEnabled"] == nil {
		out["dnsToolEnabled"] = map[string]any{}
	}
	pools, _ := out["capacityAdapter"].(map[string]any)
	if pools == nil {
		pools = map[string]any{}
	}
	for _, c := range []string{"vision", "pdf", "audioInput", "videoInput"} {
		if pools[c] == nil {
			pools[c] = map[string]any{"enabled": c == "vision" || c == "audioInput", "roundRobin": false, "models": []any{}}
		}
	}
	out["capacityAdapter"] = pools
	for k, v := range st.UIExtra {
		if _, ok := out[k]; !ok {
			out[k] = v
		}
	}

	extra := map[string]any{
		"quotaVisibility":     map[string]any{},
		"pxpipeAutoInstall":   true,
		"enableObservability": false, "observabilityMaxRecords": 1000, "observabilityBatchSize": 20,
		"observabilityFlushIntervalMs": 5000, "observabilityMaxJsonSize": 5,
		"requireLogin": !s.loginOff(r),
		"databasePath": s.DatabasePath,
		// Request logs and the translator console are always on in 9FlowGo.
		"enableRequestLogs": true,
		"enableTranslator":  true,
		"cloudEnabled":      false,
		"tunnelEnabled":     false, "tunnelUrl": "", "tunnelProvider": "cloudflare",
		"tailscaleEnabled": false, "tailscaleUrl": "",
	}
	if s.Tunnel != nil {
		for _, t := range s.Tunnel.Status() {
			switch t.Provider {
			case "cloudflare":
				extra["tunnelEnabled"], extra["tunnelUrl"] = t.Enabled, t.URL
			case "tailscale":
				extra["tailscaleEnabled"], extra["tailscaleUrl"] = t.Enabled, t.URL
			}
		}
	}
	if s.Combos != nil {
		cs, err := s.Combos.List(r.Context())
		if err != nil {
			return nil, err
		}
		extra["comboStrategies"] = comboStrategies(cs)
	}
	if s.Auth != nil {
		cfg, err := s.Auth.Config(r.Context())
		if err != nil {
			return nil, err
		}
		for k, v := range authSettingsFields(cfg) {
			extra[k] = v
		}
	}
	for k, v := range extra {
		if _, ok := out[k]; !ok {
			out[k] = v
		}
	}
	return out, nil
}

// providerKeyedSettings are maps by provider id; custom nodes go by a
// different id in the dashboard (see providerIDs).
var providerKeyedSettings = []string{"providerStrategies", "providerThinking", "providerOverrides"}

// maxUIExtra bounds the dashboard-only settings kept in the settings row.
const maxUIExtra = 256 << 10

// settingsKeys are the JSON names of settings.Settings.
var settingsKeys = func() map[string]bool {
	out := map[string]bool{}
	t := reflect.TypeOf(settings.Settings{})
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		out[name] = true
	}
	delete(out, "uiExtra")
	return out
}()

// readOnlySettings are computed for the response; the dashboard may echo them.
var readOnlySettings = map[string]bool{"uiExtra": true, "enableRequestLogs": true, "enableTranslator": true, "cloudEnabled": true,
	"tunnelEnabled": true, "tunnelUrl": true, "tunnelProvider": true, "tailscaleEnabled": true, "tailscaleUrl": true,
	"hasPassword": true, "databasePath": true, "oidcConfigured": true, "samlConfigured": true}

// applySettings decodes a PATCH body over st: known fields into the struct
// (maps are replaced, not merged, as in 9router), the rest into UIExtra.
func (s *Server) applySettings(r *http.Request, st *settings.Settings, body map[string]json.RawMessage) error {
	ids, err := s.providerIDs(r.Context())
	if err != nil {
		return err
	}
	for _, key := range providerKeyedSettings {
		raw, ok := body[key]
		if !ok {
			continue
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			return errors.Join(shared.ErrInvalid, errors.New(key+" must be an object"))
		}
		goMap := make(map[string]json.RawMessage, len(m))
		for id, v := range m {
			if goID, err := ids.goProvider(id); err == nil { // else a deleted node
				goMap[goID] = v
			}
		}
		body[key], _ = json.Marshal(goMap)
	}
	extra := maps.Clone(st.UIExtra)
	if extra == nil {
		extra = map[string]json.RawMessage{}
	}
	known, size := map[string]json.RawMessage{}, 0
	for k, v := range body {
		switch {
		case readOnlySettings[k]:
		case settingsKeys[k]:
			known[k] = v
		default:
			extra[k] = v
		}
	}
	for k, v := range extra {
		size += len(k) + len(v)
	}
	if size > maxUIExtra {
		return badRequest("settings are too large")
	}
	st.UIExtra = extra
	for k, clear := range map[string]func(){
		"customPromptConfig": func() { st.CustomPromptConfig = nil },
		"providerStrategies": func() { st.ProviderStrategies = nil },
		"providerThinking":   func() { st.ProviderThinking = nil },
		"providerOverrides":  func() { st.ProviderOverrides = nil },
		"capacityAdapter":    func() { st.CapacityAdapter = nil },
		"dnsToolEnabled":     func() { st.DNSToolEnabled = nil },
		"claudeAutoPing":     func() { st.ClaudeAutoPing = nil },
		"codexAutoPing":      func() { st.CodexAutoPing = nil },
	} {
		if _, ok := known[k]; ok {
			clear()
		}
	}
	legacyPrompt, hasLegacy := known["customPrompt"]
	delete(known, "customPrompt")
	raw, _ := json.Marshal(known)
	if err := json.Unmarshal(raw, st); err != nil {
		return errors.Join(shared.ErrInvalid, err)
	}
	if _, ok := known["customPromptConfig"]; ok {
		st.CustomPrompt = ""
	} else if hasLegacy {
		var text string
		if json.Unmarshal(legacyPrompt, &text) != nil {
			return badRequest("Invalid custom prompt settings")
		}
		st.SetCustomPrompt(text)
	}
	return nil
}

// checkPromptConfig validates the presets of a PATCH; the message goes to the
// preset editor.
func checkPromptConfig(raw json.RawMessage) string {
	var c struct {
		Active  *string `json:"active"`
		Presets []struct {
			Name   string                 `json:"name"`
			System *string                `json:"system"`
			Pairs  *[]settings.PromptPair `json:"pairs"`
		} `json:"presets"`
	}
	if json.Unmarshal(raw, &c) != nil || c.Active == nil || c.Presets == nil {
		return "Invalid prompt presets"
	}
	config := settings.PromptConfig{Active: *c.Active}
	for _, p := range c.Presets {
		if p.System == nil || p.Pairs == nil {
			return "Invalid prompt preset"
		}
		config.Presets = append(config.Presets, settings.PromptPreset{Name: p.Name, System: *p.System, Pairs: *p.Pairs})
	}
	if err := config.Validate(); err != nil {
		return err.Error()
	}
	return ""
}

// authSettingsFields maps the dashboard auth config to 9router's settings keys.
func authSettingsFields(c dashauth.PublicConfig) map[string]any {
	oidcConfigured := c.OIDC.IssuerURL != "" && c.OIDC.ClientID != "" && c.HasClientSecret
	samlConfigured := c.SAML.EntryPoint != "" && c.SAML.IdPCert != ""
	return map[string]any{
		"authMode": string(c.Mode), "ssoType": c.SSOType, "hasPassword": c.HasPassword, "apiKeyLogin": c.KeyLogin,
		"oidcIssuerUrl": c.OIDC.IssuerURL, "oidcClientId": c.OIDC.ClientID,
		"oidcScopes":         firstNonEmptyStr(c.OIDC.Scopes, "openid profile email"),
		"oidcLoginLabel":     firstNonEmptyStr(c.OIDC.LoginLabel, "Sign in with OIDC"),
		"oidcConfigured":     oidcConfigured,
		"samlEntryPoint":     c.SAML.EntryPoint,
		"samlIssuer":         firstNonEmptyStr(c.SAML.SPEntityID, auth.DefaultSPEntityID),
		"samlCert":           c.SAML.IdPCert,
		"samlLoginLabel":     firstNonEmptyStr(c.SAML.LoginLabel, "Sign in with SAML SSO"),
		"samlAttributeEmail": firstNonEmptyStr(c.SAML.AttributeEmail, "email"),
		"samlAttributeName":  firstNonEmptyStr(c.SAML.AttributeName, "name"),
		"samlConfigured":     samlConfigured,
	}
}

// authInputFrom takes the 9router auth keys out of a settings PATCH body.
// It reports whether any were present.
func authInputFrom(body map[string]json.RawMessage) (dashauth.ConfigInput, bool, error) {
	var in dashauth.ConfigInput
	var saml dashauth.SAMLInput
	found, samlFound := false, false
	str := func(key string) (*string, error) {
		v, ok := body[key]
		if !ok {
			return nil, nil
		}
		delete(body, key)
		found = true
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return nil, errors.Join(shared.ErrInvalid, errors.New(key+" must be a string"))
		}
		return &s, nil
	}
	var err error
	take := func(dst **string, key string) {
		if err != nil {
			return
		}
		*dst, err = str(key)
	}
	var mode *string
	take(&mode, "authMode")
	take(&in.SSOType, "ssoType")
	take(&in.IssuerURL, "oidcIssuerUrl")
	take(&in.ClientID, "oidcClientId")
	take(&in.Scopes, "oidcScopes")
	take(&in.LoginLabel, "oidcLoginLabel")
	var secret *string
	take(&secret, "oidcClientSecret")
	before := found
	found = false
	take(&saml.EntryPoint, "samlEntryPoint")
	take(&saml.SPEntityID, "samlIssuer")
	take(&saml.IdPCert, "samlCert")
	take(&saml.LoginLabel, "samlLoginLabel")
	take(&saml.AttributeEmail, "samlAttributeEmail")
	take(&saml.AttributeName, "samlAttributeName")
	samlFound, found = found, before || found
	if err != nil {
		return in, false, err
	}
	// 9router drops an empty secret ("keep the stored one").
	if secret != nil && strings.TrimSpace(*secret) != "" {
		in.ClientSecret = secret
	}
	if samlFound {
		in.SAML = &saml
	}
	if v, ok := body["requireLogin"]; ok {
		delete(body, "requireLogin")
		off := string(v) == "false"
		in.LoginOff, found = &off, true
	}
	if v, ok := body["apiKeyLogin"]; ok {
		delete(body, "apiKeyLogin")
		on := string(v) == "true"
		in.KeyLogin, found = &on, true
	}
	if mode != nil {
		m := auth.Mode(*mode)
		in.Mode = &m
	}
	return in, found, nil
}

// patchSettings applies a 9router-style PATCH /api/settings body.
func (s *Server) patchSettings(w http.ResponseWriter, r *http.Request) {
	var body map[string]json.RawMessage
	if err := decode(r, &body); err != nil || body == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON body"})
		return
	}
	if raw, ok := body["customPromptConfig"]; ok {
		if msg := checkPromptConfig(raw); msg != "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": msg})
			return
		}
	}
	for key, dst := range map[string]any{"customPromptEnabled": new(bool), "customPrompt": new(string)} {
		if raw, ok := body[key]; ok && (string(raw) == "null" || json.Unmarshal(raw, dst) != nil) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid custom prompt settings"})
			return
		}
	}
	s.settingsMu.Lock() // the body is in: a slow client holds up nobody
	defer s.settingsMu.Unlock()
	// Never assigned from a request (9router PROTECTED_SETTING_KEYS).
	delete(body, "password")
	delete(body, "mitmSudoEncrypted")

	current, hasCurrent := body["currentPassword"]
	next, hasNext := body["newPassword"]
	delete(body, "currentPassword")
	delete(body, "newPassword")

	comboStrats, hasComboStrats := body["comboStrategies"]
	delete(body, "comboStrategies")
	_, hasStrategy := body["comboStrategy"]
	_, hasSticky := body["comboStickyRoundRobinLimit"]

	authIn, authFound, err := authInputFrom(body)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if (authFound || hasNext) && s.Auth == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "dashboard login is not configured"})
		return
	}

	if hasNext {
		var cur, nw string
		if hasCurrent {
			_ = json.Unmarshal(current, &cur)
		}
		if json.Unmarshal(next, &nw) != nil || nw == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "New password is required"})
			return
		}
		token, err := s.Auth.ChangePassword(r.Context(), cur, nw)
		if err != nil {
			if errors.Is(err, shared.ErrForbidden) {
				writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Invalid current password"})
				return
			}
			writeDomainError(w, err)
			return
		}
		s.setSession(w, r, token)
	}
	if authFound {
		if _, err := s.Auth.UpdateConfig(r.Context(), authIn); err != nil {
			writeDomainError(w, err)
			return
		}
	}

	if hasComboStrats && s.Combos != nil {
		if err := s.applyComboStrategies(r, comboStrats); err != nil {
			writeDomainError(w, err)
			return
		}
	}

	st, err := s.Settings.Get(r.Context())
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if len(body) > 0 {
		protected := st.MITMSudoEncrypted
		if err := s.applySettings(r, &st, body); err != nil {
			writeDomainError(w, err)
			return
		}
		st.MITMSudoEncrypted = protected
		if st, err = s.Settings.Replace(r.Context(), st); err != nil {
			writeDomainError(w, err)
			return
		}
	}
	if s.Combos != nil && (hasComboStrats || hasStrategy || hasSticky) {
		s.Combos.ResetRotation() // every combo starts over, as in the original
	}
	s.writeSettings(w, r, st)
}

func (s *Server) writeSettings(w http.ResponseWriter, r *http.Request, st settings.Settings) {
	out, err := s.settingsResponse(r, st)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}
