package oauth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Port of 9router/open-sse/services/tokenRefresh.js refreshVertexToken +
// parseVertexSaJson + vertexRefreshHandler.

const googleTokenURL = "https://oauth2.googleapis.com/token"

type serviceAccountJSON struct {
	Type         string `json:"type"`
	ClientEmail  string `json:"client_email"`
	PrivateKey   string `json:"private_key"`
	ProjectID    string `json:"project_id"`
	TokenURI     string `json:"token_uri"`
}

func parseVertexSaJSON(apiKey string) *serviceAccountJSON {
	if apiKey == "" {
		return nil
	}
	var sa serviceAccountJSON
	if json.Unmarshal([]byte(apiKey), &sa) != nil {
		return nil
	}
	if sa.Type != "service_account" || sa.ClientEmail == "" || sa.PrivateKey == "" || sa.ProjectID == "" {
		return nil
	}
	return &sa
}

type vertexCacheEntry struct {
	token     string
	expiresAt time.Time
}

var (
	vertexCacheMu sync.Mutex
	vertexCache   = map[string]vertexCacheEntry{}
)

func (h refreshHTTP) refreshVertexToken(ctx context.Context, creds CredentialOps) *RefreshResult {
	sa := parseVertexSaJSON(creds.APIKey)
	if sa == nil {
		return nil
	}

	now := h.now()

	vertexCacheMu.Lock()
	cached, ok := vertexCache[sa.ClientEmail]
	vertexCacheMu.Unlock()
	if ok && cached.expiresAt.Sub(now) > 5*time.Minute {
		return &RefreshResult{Creds: CredentialOps{
			AccessToken:  cached.token,
			ExpiresAt:    cached.expiresAt,
			HasExpiresAt: true,
		}}
	}

	assertion, err := mintVertexJWT(sa, now)
	if err != nil {
		h.errorf("vertex", "JWT mint error: %v", err)
		return nil
	}

	tokenEndpoint := googleTokenURL
	if sa.TokenURI != "" {
		tokenEndpoint = sa.TokenURI
	}

	form := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {assertion},
	}
	var tokens map[string]any
	status, err := h.postForm(ctx, tokenEndpoint, form, &tokens, nil)
	if err != nil || status >= 400 {
		h.errorf("vertex", "token mint failed (status %d): %v", status, err)
		return nil
	}

	accessToken := strToken(tokens["access_token"])
	if accessToken == "" {
		h.errorf("vertex", "token response missing access_token")
		return nil
	}

	expiresIn := int64(3600)
	if v, ok := numToken(tokens["expires_in"]); ok && v > 0 {
		expiresIn = v
	}
	expiresAt := now.Add(time.Duration(expiresIn) * time.Second)

	vertexCacheMu.Lock()
	vertexCache[sa.ClientEmail] = vertexCacheEntry{token: accessToken, expiresAt: expiresAt}
	vertexCacheMu.Unlock()

	return &RefreshResult{Creds: CredentialOps{
		AccessToken:  accessToken,
		ExpiresAt:    expiresAt,
		HasExpiresAt: true,
		ExpiresIn:    expiresIn,
	}}
}

func mintVertexJWT(sa *serviceAccountJSON, now time.Time) (string, error) {
	key, err := parseRSAPrivateKey(sa.PrivateKey)
	if err != nil {
		return "", fmt.Errorf("parse private key: %w", err)
	}

	nowUnix := now.Unix()
	header := map[string]string{"alg": "RS256", "typ": "JWT"}
	claims := map[string]any{
		"iss":   sa.ClientEmail,
		"aud":   googleTokenURL,
		"iat":   nowUnix,
		"exp":   nowUnix + 3600,
		"scope": "https://www.googleapis.com/auth/cloud-platform",
	}

	hb, _ := json.Marshal(header)
	cb, _ := json.Marshal(claims)
	unsigned := base64URLEncode(hb) + "." + base64URLEncode(cb)

	hash := sha256.Sum256([]byte(unsigned))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
	if err != nil {
		return "", fmt.Errorf("sign: %w", err)
	}

	return unsigned + "." + base64URLEncode(sig), nil
}

func parseRSAPrivateKey(pemStr string) (*rsa.PrivateKey, error) {
	pemStr = strings.ReplaceAll(pemStr, "\\n", "\n")
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil {
		return nil, fmt.Errorf("no PEM block found")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		k, err2 := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err2 != nil {
			return nil, fmt.Errorf("parse key: %w (pkcs1: %w)", err, err2)
		}
		return k, nil
	}
	rsaKey, ok := key.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("key is not RSA")
	}
	return rsaKey, nil
}

func base64URLEncode(data []byte) string {
	return base64.RawURLEncoding.EncodeToString(data)
}
