package upstream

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
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// GoogleTokenURL is the only token endpoint service-account JWTs are sent to.
// The token_uri inside a key file is ignored on purpose: an edited key file
// must not be able to make the gateway POST signed assertions elsewhere.
const GoogleTokenURL = "https://oauth2.googleapis.com/token"

const cloudPlatformScope = "https://www.googleapis.com/auth/cloud-platform"

type serviceAccount struct {
	Type         string `json:"type"`
	ProjectID    string `json:"project_id"`
	PrivateKeyID string `json:"private_key_id"`
	PrivateKey   string `json:"private_key"`
	ClientEmail  string `json:"client_email"`
}

// vertexTokens caches service-account access tokens.
type vertexTokens struct {
	client *http.Client
	now    func() time.Time
	mu     sync.Mutex
	cache  map[string]cachedToken // key: sha256(key file)
}

type cachedToken struct {
	token string
	until time.Time
}

func newVertexTokens(c *http.Client, now func() time.Time) *vertexTokens {
	return &vertexTokens{client: c, now: now, cache: map[string]cachedToken{}}
}

func (e *HTTPExecutor) vertexRequest(ctx context.Context, call port.UpstreamCall) (*http.Request, error) {
	location := call.Options["location"]
	if location == "" {
		location = "global"
	}
	if !validRegion(location) && location != "global" {
		return nil, configErr("invalid Vertex location %q", location)
	}
	host := "aiplatform.googleapis.com"
	if location != "global" {
		host = location + "-aiplatform.googleapis.com"
	}
	model := url.PathEscape(call.Model)
	verb := ":generateContent"
	if call.Stream {
		verb = ":streamGenerateContent?alt=sse"
	}
	if call.Provider.Format == shared.FormatOpenAI {
		return e.vertexPartnerRequest(ctx, call)
	}
	if call.Provider.Format != shared.FormatGemini {
		return nil, configErr("vertex provider must use the gemini format")
	}
	call.Body = withoutCallIDs(call.Body)

	secret := strings.TrimSpace(call.Secret)
	if !strings.HasPrefix(secret, "{") || call.Bearer {
		// Express mode: API key (or an OAuth access token), no project in the path.
		u := "https://aiplatform.googleapis.com/v1/publishers/google/models/" + model + verb
		if project := call.Options["project"]; project != "" && !strings.ContainsAny(project, "/?#") {
			u = fmt.Sprintf("https://%s/v1/projects/%s/locations/%s/publishers/google/models/%s%s", host, url.PathEscape(project), location, model, verb)
		}
		req, err := newRequest(ctx, u, call)
		if err != nil {
			return nil, err
		}
		if call.Bearer {
			req.Header.Set("Authorization", "Bearer "+secret)
		} else {
			req.Header.Set("x-goog-api-key", secret)
		}
		return req, nil
	}

	var sa serviceAccount
	if err := json.Unmarshal([]byte(secret), &sa); err != nil || sa.ClientEmail == "" || sa.PrivateKey == "" {
		return nil, configErr("vertex secret is neither an API key nor a service-account JSON key")
	}
	project := call.Options["project"]
	if project == "" {
		project = sa.ProjectID
	}
	if project == "" || strings.ContainsAny(project, "/?#") {
		return nil, configErr("vertex connection needs option 'project'")
	}
	token, err := e.vertex.token(ctx, secret, sa)
	if err != nil {
		return nil, err
	}
	u := fmt.Sprintf("https://%s/v1/projects/%s/locations/%s/publishers/google/models/%s%s",
		host, url.PathEscape(project), location, model, verb)
	req, err := newRequest(ctx, u, call)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return req, nil
}

func (v *vertexTokens) token(ctx context.Context, keyFile string, sa serviceAccount) (string, error) {
	sum := sha256.Sum256([]byte(keyFile))
	key := string(sum[:])
	now := v.now()
	v.mu.Lock()
	if t, ok := v.cache[key]; ok && now.Before(t.until) {
		v.mu.Unlock()
		return t.token, nil
	}
	v.mu.Unlock()

	assertion, err := signServiceAccountJWT(sa, now)
	if err != nil {
		return "", configErr("service account key: %v", err)
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {assertion}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, GoogleTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := clientFrom(ctx, v.client).Do(req)
	if err != nil {
		return "", fmt.Errorf("vertex token: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var tr struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	_ = json.Unmarshal(b, &tr)
	if resp.StatusCode >= 400 || tr.AccessToken == "" {
		return "", configErr("vertex token exchange failed (%d): %s %s", resp.StatusCode, tr.Error, tr.Description)
	}
	if tr.ExpiresIn <= 0 {
		tr.ExpiresIn = 3600
	}
	v.mu.Lock()
	v.cache[key] = cachedToken{token: tr.AccessToken, until: now.Add(time.Duration(tr.ExpiresIn)*time.Second - 5*time.Minute)}
	v.mu.Unlock()
	return tr.AccessToken, nil
}

// signServiceAccountJWT builds the RS256 assertion for the jwt-bearer grant.
func signServiceAccountJWT(sa serviceAccount, now time.Time) (string, error) {
	block, _ := pem.Decode([]byte(sa.PrivateKey))
	if block == nil {
		return "", errors.New("private_key is not PEM")
	}
	var rk *rsa.PrivateKey
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		var ok bool
		if rk, ok = k.(*rsa.PrivateKey); !ok {
			return "", errors.New("private_key is not RSA")
		}
	} else if k, err2 := x509.ParsePKCS1PrivateKey(block.Bytes); err2 == nil {
		rk = k
	} else {
		return "", err
	}
	enc := base64.RawURLEncoding
	header := map[string]string{"alg": "RS256", "typ": "JWT"}
	if sa.PrivateKeyID != "" {
		header["kid"] = sa.PrivateKeyID
	}
	h, _ := json.Marshal(header)
	c, _ := json.Marshal(map[string]any{
		"iss": sa.ClientEmail, "scope": cloudPlatformScope, "aud": GoogleTokenURL,
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	})
	signing := enc.EncodeToString(h) + "." + enc.EncodeToString(c)
	digest := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, rk, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return signing + "." + enc.EncodeToString(sig), nil
}

// vertexPartnerRequest calls Vertex partner models (DeepSeek, Qwen, GLM, ...)
// through the OpenAI-compatible MaaS endpoint. It needs a project: from a
// service-account key, or the 'project' option with an OAuth access token.
func (e *HTTPExecutor) vertexPartnerRequest(ctx context.Context, call port.UpstreamCall) (*http.Request, error) {
	secret := strings.TrimSpace(call.Secret)
	project := call.Options["project"]
	token := secret
	if strings.HasPrefix(secret, "{") && !call.Bearer {
		var sa serviceAccount
		if err := json.Unmarshal([]byte(secret), &sa); err != nil || sa.ClientEmail == "" || sa.PrivateKey == "" {
			return nil, configErr("vertex-partner secret must be a service-account JSON key or an OAuth access token")
		}
		if project == "" {
			project = sa.ProjectID
		}
		t, err := e.vertex.token(ctx, secret, sa)
		if err != nil {
			return nil, err
		}
		token = t
	}
	if project == "" || strings.ContainsAny(project, "/?#") {
		return nil, configErr("vertex-partner connection needs option 'project'")
	}
	path := "chat/completions"
	if call.Endpoint != "" {
		path = call.Endpoint
	}
	u := fmt.Sprintf("https://aiplatform.googleapis.com/v1/projects/%s/locations/global/endpoints/openapi/%s", url.PathEscape(project), path)
	req, err := newRequest(ctx, u, call)
	if err != nil {
		return nil, err
	}
	if token == secret && !call.Bearer {
		req.Header.Set("x-goog-api-key", secret)
	} else {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req, nil
}

// withoutCallIDs drops the ids of function calls and results: Vertex refuses them.
func withoutCallIDs(raw []byte) []byte {
	var body map[string]any
	if json.Unmarshal(raw, &body) != nil {
		return raw
	}
	found := false
	for _, c := range tsSlice(body["contents"]) {
		for _, p := range tsSlice(asMapAny(c)["parts"]) {
			for _, k := range []string{"functionCall", "functionResponse"} {
				if f := asMapAny(asMapAny(p)[k]); f != nil {
					delete(f, "id")
					found = true
				}
			}
		}
	}
	if !found {
		return raw
	}
	return marshalRaw(body)
}
