package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ── Kiro ─────────────────────────────────────────────────────────────────────
// Three paths: external_idp (Microsoft), AWS (idc/builder-id), social. Mirrors
// refreshKiroToken in providers.js.

const (
	kiroIDEVers    = "1.4.154"
	kiroSDKVers    = "1.0.0"
	kiroAgentOS    = "windows"
	kiroAgentOSV   = "10.0.26200"
	kiroNodeV      = "22.21.1"
	kiroRuntimeSDK = "codewhispererruntime"
	kiroStreamSDK  = "codewhispererstreaming"
)

// kiroIdentityHeaders mirrors buildKiroIdentityHeaders: the Kiro IDE /
// Amazon-Q User-Agent pair. machineId is a sha256 of the account's most stable
// identifier.
func kiroIdentityHeaders(creds CredentialOps) map[string]any {
	seed := psdString(creds.ProviderSpecificData, "clientId")
	if seed == "" {
		seed = creds.RefreshToken
	}
	if seed == "" {
		seed = psdString(creds.ProviderSpecificData, "profileArn")
	}
	if seed == "" {
		seed = creds.APIKey
	}
	if seed == "" {
		seed = creds.AccessToken
	}
	if seed == "" {
		seed = "kiro-anonymous"
	}
	sum := sha256.Sum256([]byte(seed))
	machineID := hex.EncodeToString(sum[:])
	identity := "KiroIDE-" + kiroIDEVers + "-" + machineID
	return map[string]any{
		"User-Agent": "aws-sdk-js/" + kiroSDKVers + " ua/2.1 os/" + kiroAgentOS + "#" + kiroAgentOSV +
			" lang/js md/nodejs#" + kiroNodeV + " api/" + kiroRuntimeSDK + "#" + kiroSDKVers +
			" m/N,E " + identity,
		"x-amz-user-agent": "aws-sdk-js/" + kiroSDKVers + " " + identity,
	}
}

// normalizeMicrosoftTokenEndpoint validates the token endpoint host.
func normalizeMicrosoftTokenEndpoint(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "login.microsoftonline.com", "login.microsoft.com", "login.windows.net":
	default:
		return "", false
	}
	return u.String(), true
}

func kiroScope(psd map[string]any) string {
	if v, ok := psd["scope"].(string); ok {
		return strings.TrimSpace(v)
	}
	if v, ok := psd["scopes"].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func (h refreshHTTP) refreshKiroToken(ctx context.Context, creds CredentialOps) *RefreshResult {
	refreshToken := creds.RefreshToken
	if refreshToken == "" {
		return nil
	}
	psd := creds.ProviderSpecificData
	key := "kiro:" + refreshToken
	return h.dedup.Do(key, func() *RefreshResult {
		authMethod := psdString(psd, "authMethod")

		if authMethod == "external_idp" {
			clientID := psdString(psd, "clientId")
			endpoint, ok := normalizeMicrosoftTokenEndpoint(psdString(psd, "tokenEndpoint"))
			scope := kiroScope(psd)
			if clientID == "" || !ok || scope == "" || refreshToken == "" {
				return nil
			}
			form := url.Values{
				"grant_type":    {"refresh_token"},
				"client_id":     {clientID},
				"refresh_token": {refreshToken},
				"scope":         {scope},
			}
			var tokens map[string]any
			status, err := h.postForm(ctx, endpoint, form, &tokens, nil)
			if err != nil || status >= 400 {
				return nil
			}
			res := resultFromTokenMap(tokens, refreshToken)
			if res == nil {
				return nil
			}
			psdOut := map[string]any{}
			for k, v := range psd {
				psdOut[k] = v
			}
			psdOut["authMethod"] = "external_idp"
			psdOut["clientId"] = clientID
			psdOut["tokenEndpoint"] = endpoint
			psdOut["scope"] = scope
			res.Creds.ProviderSpecificData = psdOut
			return res
		}

		clientID := psdString(psd, "clientId")
		clientSecret := psdString(psd, "clientSecret")
		region := psdString(psd, "region")

		if clientID != "" && clientSecret != "" {
			// AWS (idc/builder-id) path.
			isIDC := authMethod == "idc"
			endpoint := "https://oidc.us-east-1.amazonaws.com/token"
			if isIDC && region != "" {
				endpoint = "https://oidc." + region + ".amazonaws.com/token"
			}
			var tokens map[string]any
			status, err := h.postJSON(ctx, endpoint, map[string]any{
				"clientId":     clientID,
				"clientSecret": clientSecret,
				"refreshToken": refreshToken,
				"grantType":    "refresh_token",
			}, &tokens, nil)
			if err != nil || status >= 400 {
				return nil
			}
			access := strToken(tokens["accessToken"])
			if access == "" {
				return nil
			}
			res := &RefreshResult{Creds: CredentialOps{AccessToken: access}}
			refresh := strToken(tokens["refreshToken"])
			if refresh == "" {
				refresh = refreshToken
			}
			res.Creds.RefreshToken = refresh
			if e, ok := numToken(tokens["expiresIn"]); ok {
				res.Creds.ExpiresIn = e
				res.Creds.ExpiresAt = h.now().Add(time.Duration(e) * time.Second)
				res.Creds.HasExpiresAt = true
			}
			// Resolve profileArn if not present.
			if psdString(psd, "profileArn") == "" {
				arn := kiroFetchProfileArn(ctx, h, access)
				if arn != "" {
					res.Creds.ProviderSpecificData = map[string]any{"profileArn": arn}
				}
			}
			return res
		}

		// Social path. JS calls buildKiroIdentityHeaders({ refreshToken }) — the
		// seed is the refresh token alone, not the stored providerSpecificData.
		usrHeader := map[string]string{}
		for k, v := range kiroIdentityHeaders(CredentialOps{RefreshToken: refreshToken}) {
			if s, ok := v.(string); ok {
				usrHeader[k] = s
			}
		}
		cfg := builtinOAuthByID["kiro"]
		var tokens map[string]any
		status, err := h.postJSON(ctx, cfg.refreshURL(), map[string]any{"refreshToken": refreshToken}, &tokens, usrHeader)
		if err != nil || status >= 400 {
			return nil
		}
		access := strToken(tokens["accessToken"])
		if access == "" {
			return nil
		}
		res := &RefreshResult{Creds: CredentialOps{AccessToken: access}}
		refresh := strToken(tokens["refreshToken"])
		if refresh == "" {
			refresh = refreshToken
		}
		res.Creds.RefreshToken = refresh
		if e, ok := numToken(tokens["expiresIn"]); ok {
			res.Creds.ExpiresIn = e
			res.Creds.ExpiresAt = h.now().Add(time.Duration(e) * time.Second)
			res.Creds.HasExpiresAt = true
		}
		if psdString(psd, "profileArn") == "" {
			arn := kiroFetchProfileArn(ctx, h, access)
			if arn != "" {
				res.Creds.ProviderSpecificData = map[string]any{"profileArn": arn}
			}
		}
		return res
	}, h.now)
}

// kiroFetchProfileArn calls ListAvailableProfiles to resolve the profile ARN.
func kiroFetchProfileArn(ctx context.Context, h refreshHTTP, accessToken string) string {
	if accessToken == "" {
		return ""
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://codewhisperer.us-east-1.amazonaws.com/ListAvailableProfiles", strings.NewReader(`{"maxResults":10}`))
	if err != nil {
		return ""
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+accessToken)
	idHdr := kiroIdentityHeaders(CredentialOps{AccessToken: accessToken})
	for k, v := range idHdr {
		if s, ok := v.(string); ok {
			req.Header.Set(k, s)
		}
	}
	resp, err := h.http.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return ""
	}
	var data struct {
		Profiles []struct {
			ARN string `json:"arn"`
		} `json:"profiles"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&data)
	for _, p := range data.Profiles {
		a := strings.TrimSpace(p.ARN)
		if a != "" {
			return a
		}
	}
	return ""
}
