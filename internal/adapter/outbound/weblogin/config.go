// Port of 9router open-sse/services/webLoginConfig.js.
package weblogin

import (
	"encoding/json"
	"strconv"
	"strings"
)

// TokenSource describes how a credential token is found in the login session.
type TokenSource struct {
	Type           string // "cookie" | "localStorage"
	Name           string
	Optional       bool
	ValidateCookie func(string) bool
	ValidateToken  func(string) bool
}

// LoginConfig is one provider's login-capture config.
type LoginConfig struct {
	LoginURL       string
	CookieDomain   string
	TokenSources   []TokenSource
	CredentialFrom string
	ValidateToken  func(string) bool
	ValidateCookie func(string) bool
}

func deepseekValidateToken(value string) bool {
	v := strings.TrimSpace(value)
	if v == "" {
		return false
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(v), &parsed); err == nil {
		if tok, ok := parsed["value"].(string); ok {
			v = tok
		}
	}
	return len(v) >= 20
}

// WebLoginConfigs mirrors WEB_LOGIN_CONFIGS.
var WebLoginConfigs = map[string]LoginConfig{
	"grok-web": {
		LoginURL: "https://grok.com/", CookieDomain: ".grok.com",
		TokenSources: []TokenSource{{Type: "cookie", Name: "sso"}},
	},
	"chatgpt-web": {
		LoginURL: "https://chatgpt.com/", CookieDomain: ".chatgpt.com",
		TokenSources: []TokenSource{{Type: "cookie", Name: "__Secure-next-auth.session-token"}},
	},
	"gemini-web": {
		LoginURL: "https://gemini.google.com/", CookieDomain: ".google.com",
		TokenSources: []TokenSource{
			{Type: "cookie", Name: "__Secure-1PSID"},
			{Type: "cookie", Name: "__Secure-1PSIDTS", Optional: true},
		},
	},
	"muse-web": {
		LoginURL: "https://muse.ai/", CookieDomain: ".muse.ai",
		TokenSources: []TokenSource{
			{Type: "cookie", Name: "hatch_sess"},
			{Type: "cookie", Name: "hatch_gw", Optional: true},
			{Type: "cookie", Name: "hatch_vml", Optional: true},
			{Type: "cookie", Name: "hatch_native_auth_device", Optional: true},
		},
	},
	"deepseek-web": {
		LoginURL: "https://chat.deepseek.com/sign_in", CookieDomain: ".deepseek.com",
		TokenSources:   []TokenSource{{Type: "localStorage", Name: "userToken"}},
		CredentialFrom: "localStorageValue",
		ValidateToken:  deepseekValidateToken,
	},
	"uc-web": {
		LoginURL: "https://uncensored.com/", CookieDomain: ".uncensored.com",
		TokenSources: []TokenSource{
			{Type: "cookie", Name: "__client"},
			{Type: "cookie", Name: "__client_uat", ValidateCookie: func(v string) bool {
				n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
				return err == nil && n > 0
			}},
		},
	},
}

// GetWebLoginConfig mirrors getWebLoginConfig.
func GetWebLoginConfig(providerID string) (LoginConfig, bool) {
	cfg, ok := WebLoginConfigs[providerID]
	return cfg, ok
}

// ListWebLoginProviders mirrors listWebLoginProviders.
func ListWebLoginProviders() []string {
	return []string{"grok-web", "chatgpt-web", "gemini-web", "muse-web", "deepseek-web", "uc-web"}
}
