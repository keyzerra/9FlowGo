package oauth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// builtin login helper: a built-in provider (operator has no OAuth config) must
// resolve config from builtinOAuthByID and complete a code or device exchange.
func TestBuiltinLoginFlow(t *testing.T) {
	var tokenCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/device/code" {
			json.NewEncoder(w).Encode(map[string]any{
				"device_code": "abc", "user_code": "123456",
				"verification_uri": "https://example/verify", "expires_in": 60, "interval": 2,
			})
			return
		}
		if r.URL.Path == "/copilot" {
			json.NewEncoder(w).Encode(map[string]any{"token": "CFT", "expires_at": "2030-01-01"})
			return
		}
		if r.URL.Path == "/user" {
			json.NewEncoder(w).Encode(map[string]any{"login": "octo", "name": "Octo Cat", "email": "octo@example.com"})
			return
		}
		tokenCalls++
		json.NewEncoder(w).Encode(map[string]any{
			"access_token": "AT", "refresh_token": "RT", "expires_in": 3600,
		})
	}))
	defer srv.Close()

	// Point builtin claude URLs at the stub.
	claude := builtinOAuthByID["claude"]
	claude.authorizeUrl = srv.URL + "/auth"
	claude.tokenUrl = srv.URL + "/token"
	builtinOAuthByID["claude"] = claude
	github := builtinOAuthByID["github"]
	github.deviceCodeUrl = srv.URL + "/device/code"
	github.tokenUrl = srv.URL + "/token"
	github.copilotTokenUrl = srv.URL + "/copilot"
	github.userInfoUrl = srv.URL + "/user"
	builtinOAuthByID["github"] = github

	c := New()
	c.HTTP = srv.Client()

	p := catalog.Provider{ID: "claude", OAuth: nil}

	u, err := c.AuthorizeURL(p, "http://cb", "st", "challenge")
	if err != nil {
		t.Fatalf("AuthorizeURL: %v", err)
	}
	if want := srv.URL + "/auth?client_id=9d1c250a-e61b-44d9-88ed-5944d1962f5e&code=true&code_challenge=challenge&code_challenge_method=S256&redirect_uri=http%3A%2F%2Fcb&response_type=code&scope=org%3Acreate_api_key+user%3Aprofile+user%3Ainference&state=st"; u != want {
		t.Fatalf("builtinAuthorizeURL mismatch:\n got %s\n want %s", u, want)
	}

	toks, err := c.ExchangeCode(context.Background(), p, "AUTH#ST", "http://cb", "verifier", "st")
	if err != nil {
		t.Fatalf("ExchangeCode: %v", err)
	}
	if toks.Tokens.AccessToken != "AT" || toks.Tokens.RefreshToken != "RT" {
		t.Fatalf("ExchangeCode tokens mismatch: %+v", toks)
	}
	if toks.Tokens.ExpiresAt == nil {
		t.Fatal("ExchangeCode: expected ExpiresAt set")
	}
	if tokenCalls != 1 {
		t.Fatalf("expected 1 token call, got %d", tokenCalls)
	}

	// Device flow on a built-in provider.
	dev, err := c.StartDevice(context.Background(), catalog.Provider{ID: "github"})
	if err != nil {
		t.Fatalf("StartDevice: %v", err)
	}
	if dev.DeviceCode != "abc" || dev.UserCode != "123456" {
		t.Fatalf("StartDevice mismatch: %+v", dev)
	}
	dt, err := c.PollDevice(context.Background(), catalog.Provider{ID: "github"}, "abc", nil)
	if err != nil {
		t.Fatalf("PollDevice: %v", err)
	}
	if dt.Tokens.AccessToken != "AT" {
		t.Fatalf("PollDevice token mismatch: %+v", dt)
	}
	if dt.PSD["githubLogin"] != "octo" || dt.Email != "octo@example.com" || dt.PSD["copilotToken"] != "CFT" {
		t.Fatalf("github postExchange mismatch: %+v", dt)
	}
}

// codex mapTokens must decode the id_token and extract email + ChatGPT account
// info into providerSpecificData, mirroring extractCodexAccountInfo.
func TestCodexMapTokens(t *testing.T) {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256"}`))
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"me@example.com","https://api.openai.com/auth":{"chatgpt_account_id":"acc123","chatgpt_plan_type":"pro"}}`))
	idToken := header + "." + claims + ".sig"

	l := port.OAuthLogin{Tokens: connection.Tokens{AccessToken: "AT"}}
	mapCodeTokens("codex", &l, idToken)
	if l.Email != "me@example.com" {
		t.Fatalf("codex email: got %q", l.Email)
	}
	if l.PSD["chatgptAccountId"] != "acc123" || l.PSD["chatgptPlanType"] != "pro" {
		t.Fatalf("codex psd: %+v", l.PSD)
	}

	// No id_token → no email/psd.
	l2 := port.OAuthLogin{Tokens: connection.Tokens{AccessToken: "AT"}}
	mapCodeTokens("codex", &l2, "")
	if l2.Email != "" || l2.PSD != nil {
		t.Fatalf("codex with empty id_token: %+v", l2)
	}

	// xai: email from id_token + idToken kept in psd.
	xe := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"x@x.ai"}`))
	xt := header + "." + xe + ".sig"
	xl := port.OAuthLogin{Tokens: connection.Tokens{AccessToken: "X"}}
	mapCodeTokens("xai", &xl, xt)
	if xl.Email != "x@x.ai" || xl.PSD["idToken"] != xt {
		t.Fatalf("xai map: %+v", xl)
	}
}

// extractEmailFromAccessToken / decodeXaiIDTokenEmail must tolerate garbage.
func TestJWTDecodeTolerant(t *testing.T) {
	if email := decodeXaiIDTokenEmail("not.a.jwt"); email != "" {
		t.Fatalf("got %q from malformed token", email)
	}
	if _, err := decodeJwtPayload("ab.c.d"); err == nil {
		t.Fatal("malformed base64 must error")
	}
}

// opencode-go device flow uses a JSON body and enriches with user/org.
func TestOpencodeDeviceFlow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/device/code":
			json.NewEncoder(w).Encode(map[string]any{
				"device_code": "dc", "user_code": "UC",
				"verification_uri": "/console/device", "expires_in": 600, "interval": 3,
			})
		case "/token":
			json.NewEncoder(w).Encode(map[string]any{
				"access_token": "AT", "refresh_token": "RT", "expires_in": 3600,
			})
		case "/api/user":
			json.NewEncoder(w).Encode(map[string]any{"id": "acct1", "email": "u@opencode.ai"})
		case "/api/orgs":
			json.NewEncoder(w).Encode([]map[string]any{{"id": "org2", "name": "zeta"}, {"id": "org1", "name": "alpha"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oc := builtinOAuthByID["opencode-go"]
	oc.server = srv.URL
	oc.deviceCodeUrl = srv.URL + "/device/code"
	oc.tokenUrl = srv.URL + "/token"
	builtinOAuthByID["opencode-go"] = oc

	c := New()
	c.HTTP = srv.Client()

	dev, err := c.StartDevice(context.Background(), catalog.Provider{ID: "opencode-go"})
	if err != nil {
		t.Fatal(err)
	}
	if dev.VerificationURI != srv.URL+"/console/device" || dev.Interval != 3*time.Second {
		t.Fatalf("opencode StartDevice resolve: %+v", dev)
	}
	l, err := c.PollDevice(context.Background(), catalog.Provider{ID: "opencode-go"}, "dc", nil)
	if err != nil {
		t.Fatal(err)
	}
	if l.Tokens.AccessToken != "AT" || l.Email != "u@opencode.ai" {
		t.Fatalf("opencode poll: %+v", l)
	}
	// orgs sorted by name → alpha (org1).
	if l.PSD["orgId"] != "org1" || l.PSD["orgName"] != "alpha" || l.PSD["server"] != srv.URL {
		t.Fatalf("opencode psd: %+v", l.PSD)
	}
}

// kimi device flow sends X-Msh-* headers and keeps the same device id across
// StartDevice → PollDevice.
func TestKimiDeviceFlow(t *testing.T) {
	var startDeviceID, pollDeviceID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		devID := r.Header.Get("X-Msh-Device-Id")
		if r.URL.Path == "/device" {
			startDeviceID = devID
			if r.Header.Get("X-Msh-Platform") != "9router" {
				t.Errorf("missing X-Msh-Platform")
			}
			json.NewEncoder(w).Encode(map[string]any{
				"device_code": "dc", "user_code": "UC", "verification_uri": "https://v",
				"expires_in": 60, "interval": 2,
			})
			return
		}
		pollDeviceID = devID
		json.NewEncoder(w).Encode(map[string]any{
			"access_token": "AT", "refresh_token": "RT", "expires_in": 3600,
		})
	}))
	defer srv.Close()

	k := builtinOAuthByID["kimi"]
	k.deviceCodeUrl = srv.URL + "/device"
	k.tokenUrl = srv.URL + "/token"
	builtinOAuthByID["kimi"] = k

	c := New()
	c.HTTP = srv.Client()
	d, err := c.StartDevice(context.Background(), catalog.Provider{ID: "kimi"})
	if err != nil {
		t.Fatal(err)
	}
	if d.VerificationURIComplete != "https://www.kimi.com/code/authorize_device?user_code=UC" {
		t.Fatalf("kimi verification_uri_complete: %q", d.VerificationURIComplete)
	}
	if startDeviceID == "" {
		t.Fatal("kimi StartDevice did not send X-Msh-Device-Id")
	}
	l, err := c.PollDevice(context.Background(), catalog.Provider{ID: "kimi"}, "dc", d.Internal)
	if err != nil {
		t.Fatal(err)
	}
	if l.Tokens.AccessToken != "AT" || l.PSD["deviceId"] != startDeviceID {
		t.Fatalf("kimi poll: %+v", l)
	}
	if pollDeviceID != startDeviceID {
		t.Fatalf("kimi device id drift: start=%q poll=%q", startDeviceID, pollDeviceID)
	}
	if l.PSD["authMethod"] != "device_code" {
		t.Fatalf("kimi psd authMethod: %+v", l.PSD)
	}
}

// grok-cli device flow sends referrer + official UA and maps id_token email.
func TestGrokCLIDeviceFlow(t *testing.T) {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256"}`))
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"grok@x.ai"}`))
	idToken := header + "." + claims + ".sig"
	var sawReferrer, sawUA bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("User-Agent"), "grok-pager/1.0.44") {
			sawUA = true
		}
		if r.URL.Path == "/device" {
			r.ParseForm()
			if r.Form.Get("referrer") == "grok-build" {
				sawReferrer = true
			}
			json.NewEncoder(w).Encode(map[string]any{
				"device_code": "dc", "user_code": "UC", "verification_uri": "https://v",
				"expires_in": 60, "interval": 2,
			})
			return
		}
		if r.URL.Path == "/user" {
			json.NewEncoder(w).Encode(map[string]any{"email": "derived@x.ai", "userId": "u1", "firstName": "Grok"})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"access_token": "AT", "refresh_token": "RT", "expires_in": 3600, "id_token": idToken,
		})
	}))
	defer srv.Close()

	g := builtinOAuthByID["grok-cli"]
	g.deviceCodeUrl = srv.URL + "/device"
	g.tokenUrl = srv.URL + "/token"
	g.userInfoUrl = srv.URL + "/user"
	builtinOAuthByID["grok-cli"] = g

	c := New()
	c.HTTP = srv.Client()
	d, err := c.StartDevice(context.Background(), catalog.Provider{ID: "grok-cli"})
	if err != nil {
		t.Fatal(err)
	}
	if !sawReferrer || !sawUA {
		t.Fatalf("grok start headers: referrer=%v ua=%v", sawReferrer, sawUA)
	}
	l, err := c.PollDevice(context.Background(), catalog.Provider{ID: "grok-cli"}, "dc", d.Internal)
	if err != nil {
		t.Fatal(err)
	}
	if l.Tokens.AccessToken != "AT" {
		t.Fatalf("grok token: %+v", l.Tokens)
	}
	if l.Email != "grok@x.ai" || l.PSD["email"] != "grok@x.ai" {
		t.Fatalf("grok email: %q psd=%+v", l.Email, l.PSD)
	}
	if l.PSD["idToken"] != idToken {
		t.Fatalf("grok idToken psd: %+v", l.PSD)
	}
	if l.PSD["userId"] != "u1" {
		t.Fatalf("grok user profile: %+v", l.PSD)
	}
}

// nous device flow mints the agent key post-exchange (apiKey + base URL).
func TestNousDeviceFlow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agent-key" {
			if r.Header.Get("Authorization") != "Bearer AT" {
				t.Errorf("missing agent-key Bearer auth")
			}
			json.NewEncoder(w).Encode(map[string]any{
				"api_key": "AK", "key_id": "kid1", "expires_at": "2030-01-01",
			})
			return
		}
		if r.URL.Path == "/device" {
			json.NewEncoder(w).Encode(map[string]any{
				"device_code": "dc", "user_code": "UC", "verification_uri": "https://v", "expires_in": 60, "interval": 2,
			})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"access_token": "AT", "refresh_token": "RT", "expires_in": 3600,
		})
	}))
	defer srv.Close()

	n := builtinOAuthByID["nous"]
	n.deviceCodeUrl = srv.URL + "/device"
	n.tokenUrl = srv.URL + "/token"
	n.agentKeyUrl = srv.URL + "/agent-key"
	builtinOAuthByID["nous"] = n

	c := New()
	c.HTTP = srv.Client()
	if _, err := c.StartDevice(context.Background(), catalog.Provider{ID: "nous"}); err != nil {
		t.Fatal(err)
	}
	l, err := c.PollDevice(context.Background(), catalog.Provider{ID: "nous"}, "dc", nil)
	if err != nil {
		t.Fatal(err)
	}
	if l.APIKey != "AK" {
		t.Fatalf("nous apiKey: %q", l.APIKey)
	}
	if l.PSD["agentKeyId"] != "kid1" || l.PSD["inferenceBaseUrl"] != "https://inference-api.nousresearch.com/v1" {
		t.Fatalf("nous psd: %+v", l.PSD)
	}
}

// muse device flow mints the Model API key and uses it as the credential.
func TestMuseDeviceFlow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/device" {
			if r.Header.Get("x-api-version") != "1.0.0" {
				t.Errorf("missing x-api-version")
			}
			json.NewEncoder(w).Encode(map[string]any{
				"device_code": "dc", "user_code": "UC", "verification_uri": "https://v", "expires_in": 60, "interval": 2,
			})
			return
		}
		if strings.Contains(r.URL.Path, "/key") {
			json.NewEncoder(w).Encode(map[string]any{
				"api_key": "MUSE_KEY", "user_email": "A@Meta.com ", "subs_tier_name": "pro",
			})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"access_token": "MT", "refresh_token": "MR", "expires_in": 3600,
		})
	}))
	defer srv.Close()

	m := builtinOAuthByID["muse"]
	m.deviceCodeUrl = srv.URL + "/device"
	m.tokenUrl = srv.URL + "/token"
	builtinOAuthByID["muse"] = m

	// Replace the hardcoded mint URL with the stub via a fresh client whose
	// transport rewrites the host: simplest is to patch the package-level const
	// through a rewrite — we can't, so set HTTP to the stub and use a custom
	// transport remapping api.meta.ai → stub.
	c := New()
	c.HTTP = &http.Client{Transport: rewriteTransport{target: srv.URL}}
	if _, err := c.StartDevice(context.Background(), catalog.Provider{ID: "muse"}); err != nil {
		t.Fatal(err)
	}
	l, err := c.PollDevice(context.Background(), catalog.Provider{ID: "muse"}, "dc", nil)
	if err != nil {
		t.Fatal(err)
	}
	if l.Tokens.AccessToken != "MUSE_KEY" {
		t.Fatalf("muse credential: %q", l.Tokens.AccessToken)
	}
	if l.Email != "a@meta.com" {
		t.Fatalf("muse email: %q", l.Email)
	}
	if l.PSD["oauthAccessToken"] != "MT" {
		t.Fatalf("muse psd oauthAccessToken: %+v", l.PSD)
	}
}

type rewriteTransport struct{ target string }

func (rt rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	u := *req.URL
	u.Host = strings.TrimPrefix(rt.target, "http://")
	u.Scheme = "http"
	r2 := req.Clone(req.Context())
	r2.URL = &u
	return http.DefaultTransport.RoundTrip(r2)
}

// cline exchange decodes the base64-wrapped code into tokens (no HTTP).
func TestClineDecodeExchange(t *testing.T) {
	tok := `{"accessToken":"AT","refreshToken":"RT","email":"a@b.c","firstName":"F","lastName":"L","expiresAt":"2030-01-01T00:00:00Z"}`
	code := base64.RawURLEncoding.EncodeToString([]byte(tok))
	c := New()
	l, err := c.clineExchangeCode(context.Background(), builtinOAuth{tokenUrl: "http://x"}, code, "http://cb")
	if err != nil {
		t.Fatal(err)
	}
	if l.Tokens.AccessToken != "AT" || l.RefreshToken != "RT" || l.Email != "a@b.c" {
		t.Fatalf("cline decode: %+v", l)
	}
	if l.PSD["firstName"] != "F" || l.PSD["lastName"] != "L" {
		t.Fatalf("cline psd: %+v", l.PSD)
	}
	if l.ExpiresAt == nil || !l.ExpiresAt.Equal(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("cline expiresAt: %+v", l.ExpiresAt)
	}

	// Non-base64-ish code falls back to the exchange endpoint.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"accessToken": "EAT", "refreshToken": "ERT", "expiresAt": "2031-01-01T00:00:00Z",
				"userInfo": map[string]any{"email": "e@x.com", "firstName": "E"},
			},
		})
	}))
	defer srv.Close()
	c2 := New()
	c2.HTTP = srv.Client()
	fallback, err := c2.clineExchangeCode(context.Background(), builtinOAuth{tokenUrl: srv.URL + "/token"}, "not-base64!!!", "http://cb")
	if err != nil {
		t.Fatal(err)
	}
	if fallback.Tokens.AccessToken != "EAT" || fallback.Email != "e@x.com" || fallback.PSD["firstName"] != "E" {
		t.Fatalf("cline fallback: %+v", fallback)
	}
}

// cline authorize URL matches source (client_type/callback_url/redirect_uri).
func TestClineAuthorizeURL(t *testing.T) {
	c := New()
	u, err := c.AuthorizeURL(catalog.Provider{ID: "cline"}, "https://cb", "st", "ch")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Path != "/api/v1/auth/authorize" {
		t.Fatalf("cline authorize path: %s", parsed.Path)
	}
	got := parsed.Query()
	if got.Get("client_type") != "extension" || got.Get("callback_url") != "https://cb" || got.Get("redirect_uri") != "https://cb" {
		t.Fatalf("cline authorize params: %s", u)
	}
	if got.Get("client_id") != "" {
		t.Fatalf("cline must not include client_id: %s", u)
	}
}

// gemini-cli postExchange reads user info email + project id.
func TestGeminiPostExchange(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/userinfo") {
			json.NewEncoder(w).Encode(map[string]any{"email": "g@g.com"})
			return
		}
		if strings.Contains(r.URL.Path, "loadCodeAssist") {
			json.NewEncoder(w).Encode(map[string]any{
				"cloudaicompanionProject": map[string]any{"id": "PROJ1"},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	g := builtinOAuthByID["gemini-cli"]
	g.userInfoUrl = srv.URL + "/userinfo"
	builtinOAuthByID["gemini-cli"] = g
	// Patch loadCodeAssist URL via transport: reuse rewriteTransport but map to
	// a known host; the endpoint is https cloudcode-pa.googleapis.com.
	c := New()
	c.HTTP = &http.Client{Transport: cloudcodeTransport{srvURL: srv.URL}}
	l, err := c.mapGeminiLogin(context.Background(), g, port.OAuthLogin{Tokens: connection.Tokens{AccessToken: "AT"}})
	if err != nil {
		t.Fatal(err)
	}
	if l.Email != "g@g.com" || l.ProjectID != "PROJ1" {
		t.Fatalf("gemini postExchange: email=%q project=%q", l.Email, l.ProjectID)
	}
}

type cloudcodeTransport struct{ srvURL string }

func (ct cloudcodeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	u := *req.URL
	u.Host = strings.TrimPrefix(ct.srvURL, "http://")
	u.Scheme = "http"
	r2 := req.Clone(req.Context())
	r2.URL = &u
	return http.DefaultTransport.RoundTrip(r2)
}

// minimax device flow: PKCE challenge at start, user_code-based poll, pending map.
func TestMinimaxDeviceFlow(t *testing.T) {
	var sawChallenge, sawVerifier bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		switch r.URL.Path {
		case "/code":
			if r.Form.Get("code_challenge") == "" || r.Form.Get("code_challenge_method") != "S256" {
				t.Errorf("minimax start missing PKCE")
			}
			sawChallenge = true
			// No device_code → poll-by-user variant
			json.NewEncoder(w).Encode(map[string]any{
				"user_code": "UC", "verification_uri_complete": "https://mm.ai/v/UC",
				"expires_in": 600, "interval": 2000,
			})
		case "/token":
			if r.Form.Get("user_code") == "UC" && r.Form.Get("code_verifier") != "" {
				sawVerifier = true
			}
			json.NewEncoder(w).Encode(map[string]any{"status": "pending"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mm := builtinOAuthByID["minimax-code"]
	mm.deviceUrl = srv.URL + "/code"
	mm.tokenUrl = srv.URL + "/token"
	builtinOAuthByID["minimax-code"] = mm

	c := New()
	c.HTTP = srv.Client()
	d, err := c.StartDevice(context.Background(), catalog.Provider{ID: "minimax-code"})
	if err != nil {
		t.Fatal(err)
	}
	if !sawChallenge {
		t.Fatal("minimax start did not send code_challenge")
	}
	if d.DeviceCode != "UC" {
		t.Fatalf("minimax device code: %+v", d)
	}
	if d.Interval != 2*time.Second {
		t.Fatalf("minimax interval (2000ms → 2s): %v", d.Interval)
	}
	piu, _ := d.Internal["minimaxPollByUser"].(bool)
	if !piu {
		t.Fatal("minimax pollByUser not set")
	}
	if _, err := c.PollDevice(context.Background(), catalog.Provider{ID: "minimax-code"}, "UC", d.Internal); !errors.Is(err, port.ErrAuthorizationPending) {
		t.Fatalf("minimax pending: %v", err)
	}
	if !sawVerifier {
		t.Fatal("minimax poll did not send code_verifier")
	}
}

// glm polling flow: init → poll ready → derive coding-plan API key.
func TestGLMDeviceFlow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/init":
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{
				"flow_id": "f1", "authorize_url": "https://z.ai/auth", "poll_interval_sec": 2, "expires_at": time.Now().Add(time.Hour).UnixMilli(),
			}})
		case r.URL.Path == "/poll/f1":
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{
				"status": "ready", "token": "JWT", "user": map[string]any{"email": "g@g.com", "name": "GLM User"},
				"zai": map[string]any{"access_token": "ZAI_AT"}, "refresh_token": "ZAI_RT",
			}})
		case r.URL.Path == "/zlogin":
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"access_token": "BIZ"}})
		case strings.Contains(r.URL.Path, "/getCustomerInfo"):
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"organizations": []any{
				map[string]any{"organizationId": "o1", "organizationName": "默认机构", "projects": []any{
					map[string]any{"projectId": "p1", "projectName": "默认项目", "projectType": "1"},
				}},
			}}})
		case strings.Contains(r.URL.Path, "/copy/"):
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"secretKey": "SEC1"}})
		case strings.Contains(r.URL.Path, "/api_keys"):
			if r.Method == http.MethodPost {
				json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"apiKey": "AK1"}})
			} else {
				json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	g := builtinOAuthByID["glm"]
	g.cliInitUrl = srv.URL + "/init"
	g.cliPollUrl = srv.URL + "/poll"
	g.businessLoginUrl = srv.URL + "/zlogin"
	g.apiBaseUrl = srv.URL
	builtinOAuthByID["glm"] = g

	c := New()
	c.HTTP = srv.Client()
	d, err := c.StartDevice(context.Background(), catalog.Provider{ID: "glm"})
	if err != nil {
		t.Fatal(err)
	}
	if d.DeviceCode != "f1" || d.VerificationURI != "https://z.ai/auth" || d.Interval != 2*time.Second {
		t.Fatalf("glm start: %+v", d)
	}
	l, err := c.PollDevice(context.Background(), catalog.Provider{ID: "glm"}, "f1", d.Internal)
	if err != nil {
		t.Fatal(err)
	}
	if l.Tokens.AccessToken != "AK1.SEC1" {
		t.Fatalf("glm plan key: %q", l.Tokens.AccessToken)
	}
	if l.Email != "g@g.com" || l.DisplayName != "GLM User" {
		t.Fatalf("glm user: %+v", l)
	}
	if l.PSD["authMethod"] != "cli_poll" || l.PSD["zaiRefreshToken"] != "ZAI_RT" || l.PSD["zaiBusinessToken"] != "BIZ" {
		t.Fatalf("glm psd: %+v", l.PSD)
	}
}

// kilocode device flow: initiate → poll approved → fetch org id.
func TestKiloCodeDeviceFlow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/codes":
			json.NewEncoder(w).Encode(map[string]any{"code": "KC", "verificationUrl": "https://kilo.ai/auth", "expiresIn": 300})
		case r.Method == http.MethodGet && r.URL.Path == "/codes/KC":
			json.NewEncoder(w).Encode(map[string]any{"status": "approved", "token": "KT", "userEmail": "k@kilo.ai"})
		case r.URL.Path == "/api/profile":
			json.NewEncoder(w).Encode(map[string]any{"organizations": []any{map[string]any{"id": "org9"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	k := builtinOAuthByID["kilocode"]
	k.initiateUrl = srv.URL + "/codes"
	k.apiBaseUrl = srv.URL
	builtinOAuthByID["kilocode"] = k

	c := New()
	c.HTTP = srv.Client()
	d, err := c.StartDevice(context.Background(), catalog.Provider{ID: "kilocode"})
	if err != nil {
		t.Fatal(err)
	}
	if d.DeviceCode != "KC" || d.UserCode != "KC" {
		t.Fatalf("kilocode start: %+v", d)
	}
	l, err := c.PollDevice(context.Background(), catalog.Provider{ID: "kilocode"}, "KC", nil)
	if err != nil {
		t.Fatal(err)
	}
	if l.Tokens.AccessToken != "KT" || l.Email != "k@kilo.ai" || l.PSD["orgId"] != "org9" {
		t.Fatalf("kilocode poll: %+v", l)
	}
}

// windsurf: authorize URL + paste-token sk-ws- mode + browser callback RegisterUser
// + postExchange identity. Mirrors source windsurf.js.
func TestWindsurfFlow(t *testing.T) {
	c := New()
	u, err := c.AuthorizeURL(catalog.Provider{ID: "windsurf"}, "https://cb", "st", "ch")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(u, "/windsurf/signin?") || !strings.Contains(u, "response_type=token") ||
		!strings.Contains(u, "workflow=onboarding") || !strings.Contains(u, "redirect_parameters_type=query") {
		t.Fatalf("windsurf authorize: %s", u)
	}
	if !strings.Contains(u, "client_id=3GUryQ7ldAeKEuD2obYnppsnmj58eP5u") {
		t.Fatalf("windsurf authorize client: %s", u)
	}

	// sk-ws- paste mode (no HTTP).
	l, err := c.ExchangeCode(context.Background(), catalog.Provider{ID: "windsurf"}, "sk-ws-abc", "https://cb", "v", "st")
	if err != nil {
		t.Fatal(err)
	}
	if l.Tokens.AccessToken != "sk-ws-abc" || l.PSD["authMethod"] != "imported" {
		t.Fatalf("windsurf paste: %+v", l)
	}

	// Callback mode → RegisterUser → GetOneTimeAuthToken → GetCurrentUser.
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/exa.seat_management_pb.SeatManagementService/RegisterUser":
			json.NewEncoder(w).Encode(map[string]any{"apiKey": "WSKEY", "apiServerUrl": srv.URL, "name": "W"})
		case "/exa.seat_management_pb.SeatManagementService/GetOneTimeAuthToken":
			if body["firebaseIdToken"] != "FIRE" {
				http.Error(w, "bad token", 400)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"authToken": "AT1"})
		case "/exa.seat_management_pb.SeatManagementService/GetCurrentUser":
			json.NewEncoder(w).Encode(map[string]any{"user": map[string]any{"email": "w@wsf.com", "name": "Winds"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ws := builtinOAuthByID["windsurf"]
	ws.registerApiBaseUrl = srv.URL
	ws.registerPath = "/exa.seat_management_pb.SeatManagementService/RegisterUser"
	ws.oneTimeAuthPath = "/exa.seat_management_pb.SeatManagementService/GetOneTimeAuthToken"
	ws.currentUserPath = "/exa.seat_management_pb.SeatManagementService/GetCurrentUser"
	ws.defaultApiServerUrl = srv.URL
	builtinOAuthByID["windsurf"] = ws

	c2 := New()
	c2.HTTP = srv.Client()
	cb := srv.URL + "/exa.seat_management_pb.SeatManagementService/RegisterUser?access_token=FIRE&state=st"
	l2, err := c2.ExchangeCode(context.Background(), catalog.Provider{ID: "windsurf"}, cb, "https://cb", "v", "st")
	if err != nil {
		t.Fatal(err)
	}
	if l2.Tokens.AccessToken != "WSKEY" {
		t.Fatalf("windsurf oauth access: %q", l2.Tokens.AccessToken)
	}
	if l2.Email != "w@wsf.com" || l2.DisplayName != "Winds" {
		t.Fatalf("windsurf identity: email=%q name=%q", l2.Email, l2.DisplayName)
	}
	if l2.PSD["authMethod"] != "oauth" || l2.PSD["firebaseIdToken"] != "FIRE" {
		t.Fatalf("windsurf psd: %+v", l2.PSD)
	}
}

// chatgpt: dynamic-client authorize (nonce stored, issued id retained) → code
// exchange with issued client id → JWKS RS256 id_token verify. Mirrors
// chatgpt.js + server.js retain.
func TestChatGPTFlow(t *testing.T) {
	// Build an RSA key and its JWKS entry.
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	nB64 := base64.RawURLEncoding.EncodeToString(key.N.Bytes())
	eB64 := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())
	jwksJSON := `{"keys":[{"kty":"RSA","kid":"k1","use":"sig","alg":"RS256","n":"` + nB64 + `","e":"` + eB64 + `"}]}`
	var mintNonce string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/accounts/oauth/token":
			var form map[string]string
			r.ParseForm()
			form = map[string]string{}
			for k, v := range r.Form {
				form[k] = v[0]
			}
			if form["client_id"] != "oaiapp_xyz123" || form["resource"] != "https://api.openai.com/v1" {
				http.Error(w, "bad client", 400)
				return
			}
			// Mint verified id_token.
			header := `{"alg":"RS256","kid":"k1","typ":"JWT"}`
			payload := fmt.Sprintf(`{"iss":"https://auth.openai.com","aud":"oaiapp_xyz123","sub":"u1","email":"c@gpt.ai","exp":%d,"iat":%d,"nonce":"%s"}`, time.Now().Unix()+3600, time.Now().Unix(), mintNonce)
			h := base64.RawURLEncoding.EncodeToString([]byte(header))
			p := base64.RawURLEncoding.EncodeToString([]byte(payload))
			signing := h + "." + p
			sum := sha256.Sum256([]byte(signing))
			sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
			s := base64.RawURLEncoding.EncodeToString(sig)
			json.NewEncoder(w).Encode(map[string]any{
				"access_token": "AT", "refresh_token": "RT", "expires_in": 3600,
				"scope":    "openid profile email offline_access resource.invoke chatgpt.tokens.use.direct",
				"id_token": signing + "." + s,
			})
		case "/.well-known/jwks.json":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, jwksJSON)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Retain issued id (as the callback relay would), then authorize.
	rememberChatGptClientId("oaiapp_xyz123")

	c := New()
	c.HTTP = &http.Client{Transport: allToServerTransport{srv.URL}}
	u, err := c.AuthorizeURL(catalog.Provider{ID: "chatgpt"}, "http://cb", "st1", "ch1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(u, "client_id=oaiapp_xyz123") || !strings.Contains(u, "resource=https%3A%2F%2Fapi.openai.com%2Fv1") ||
		!strings.Contains(u, "nonce=") {
		t.Fatalf("chatgpt authorize: %s", u)
	}
	parsedU, _ := url.Parse(u)
	nonce := parsedU.Query().Get("nonce")
	mintNonce = nonce // Exchange must reuse the retained issued id + nonce from the state.
	l, err := c.ExchangeCode(context.Background(), catalog.Provider{ID: "chatgpt"}, "CODE", "http://cb", "verifier1", "st1")
	if err != nil {
		t.Fatal(err)
	}
	if l.Tokens.AccessToken != "AT" || l.RefreshToken != "RT" {
		t.Fatalf("chatgpt tokens: %+v", l)
	}
	if l.Email != "c@gpt.ai" {
		t.Fatalf("chatgpt email: %q", l.Email)
	}
	if l.PSD["clientId"] != "oaiapp_xyz123" || l.PSD["issuer"] != "https://auth.openai.com" || l.PSD["subject"] != "u1" {
		t.Fatalf("chatgpt psd: %+v", l.PSD)
	}
}

// allToServerTransport rewrites every request host/scheme to a stub server.
type allToServerTransport struct{ target string }

func (rt allToServerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	u := *req.URL
	u.Host = strings.TrimPrefix(rt.target, "http://")
	u.Scheme = "http"
	r2 := req.Clone(req.Context())
	r2.URL = &u
	return http.DefaultTransport.RoundTrip(r2)
}

// qoder custom device flow: PKCE+nonce+machine_id in the verification URL,
// poll returns dt-... token, then userinfo.
func TestQoderDeviceFlow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/poll" {
			json.NewEncoder(w).Encode(map[string]any{
				"status": "ok", "token": "dt-abc", "refresh_token": "qrt",
				"expires_in": 30 * 24 * 3600, "user_id": "u9",
			})
			return
		}
		if r.URL.Path == "/userinfo" {
			json.NewEncoder(w).Encode(map[string]any{"email": "q@coder.dev", "name": "Qoder User", "organization_id": "org1"})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	g := builtinOAuthByID["qoder"]
	g.deviceTokenUrl = srv.URL + "/poll"
	g.userInfoUrl = srv.URL + "/userinfo"
	g.loginUrl = "https://qoder.com/device/selectAccounts"
	builtinOAuthByID["qoder"] = g

	c := New()
	c.HTTP = srv.Client()
	d, err := c.StartDevice(context.Background(), catalog.Provider{ID: "qoder"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(d.VerificationURIComplete, "challenge=") || !strings.Contains(d.VerificationURIComplete, "nonce=") {
		t.Fatalf("qoder identity url missing pkce/nonce: %s", d.VerificationURIComplete)
	}
	l, err := c.PollDevice(context.Background(), catalog.Provider{ID: "qoder"}, d.DeviceCode, d.Internal)
	if err != nil {
		t.Fatal(err)
	}
	if l.Tokens.AccessToken != "dt-abc" || l.Tokens.RefreshToken != "qrt" {
		t.Fatalf("qoder tokens: %+v", l.Tokens)
	}
	if l.Email != "q@coder.dev" || l.DisplayName != "Qoder User" {
		t.Fatalf("qoder identity: email=%q name=%q", l.Email, l.DisplayName)
	}
	if l.PSD["organizationId"] != "org1" || l.PSD["machineId"] == "" {
		t.Fatalf("qoder psd: %+v", l.PSD)
	}
}

// opendesign device flow: device-auth → token (runtime key) → control key + workspace.
func TestOpendesignDeviceFlow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/cli/device-authorizations") && r.Method == "POST":
			json.NewEncoder(w).Encode(map[string]any{
				"deviceId": "dev1", "deviceSecret": "sec1", "activationUrl": "https://od.app/activate", "pollIntervalSeconds": 2, "expiresAt": time.Now().Add(time.Hour).Format(time.RFC3339),
			})
		case strings.HasSuffix(r.URL.Path, "/cli/device-authorizations/dev1/token"):
			json.NewEncoder(w).Encode(map[string]any{
				"status": "approved", "runtimeKey": "sk-amr-x", "controlKey": "vela_ctrl_y", "user": `{"email":"d@od.ai"}`,
			})
		case strings.HasSuffix(r.URL.Path, "/workspaces/current"):
			json.NewEncoder(w).Encode(map[string]any{"activeWorkspaceId": "ws1"})
		default:
			json.NewEncoder(w).Encode(map[string]any{})
		}
	}))
	defer srv.Close()

	g := builtinOAuthByID["opendesign"]
	g.apiBaseUrl = srv.URL
	builtinOAuthByID["opendesign"] = g

	c := New()
	c.HTTP = srv.Client()
	d, err := c.StartDevice(context.Background(), catalog.Provider{ID: "opendesign"})
	if err != nil {
		t.Fatal(err)
	}
	if d.DeviceCode != "dev1" || d.VerificationURI != "https://od.app/activate" {
		t.Fatalf("opendesign start: %+v", d)
	}
	l, err := c.PollDevice(context.Background(), catalog.Provider{ID: "opendesign"}, "dev1", d.Internal)
	if err != nil {
		t.Fatal(err)
	}
	if l.Tokens.AccessToken != "sk-amr-x" || l.Email != "d@od.ai" {
		t.Fatalf("opendesign tokens/identity: %+v", l)
	}
	if l.PSD["opendesignControlKey"] != "vela_ctrl_y" || l.PSD["opendesignWorkspaceId"] != "ws1" {
		t.Fatalf("opendesign psd: %+v", l.PSD)
	}
}

// codebuddy device flow: state → authUrl, GET poll until code 0.
func TestCodebuddyDeviceFlow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/state") {
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"state": "st1", "authUrl": "https://cb.auth?code=st1"}})
			return
		}
		if strings.Contains(r.URL.Path, "/token") {
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"accessToken": "CB_AT", "refreshToken": "CB_RT", "expiresIn": 86400}})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	g := builtinOAuthByID["codebuddy-cn"]
	g.stateUrl = srv.URL + "/state"
	g.tokenUrl = srv.URL + "/token"
	g.userAgent = "CLI/2.63.2 CodeBuddy/2.63.2"
	g.platform = "CLI"
	builtinOAuthByID["codebuddy-cn"] = g

	c := New()
	c.HTTP = srv.Client()
	d, err := c.StartDevice(context.Background(), catalog.Provider{ID: "codebuddy-cn"})
	if err != nil {
		t.Fatal(err)
	}
	if d.DeviceCode != "st1" || d.VerificationURI != "https://cb.auth?code=st1" {
		t.Fatalf("codebuddy start: %+v", d)
	}
	l, err := c.PollDevice(context.Background(), catalog.Provider{ID: "codebuddy-cn"}, "st1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if l.Tokens.AccessToken != "CB_AT" || l.Tokens.RefreshToken != "CB_RT" {
		t.Fatalf("codebuddy tokens: %+v", l.Tokens)
	}
}

// kiro device flow: client registration → device auth → poll token.
func TestKiroDeviceFlow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/client/register"):
			json.NewEncoder(w).Encode(map[string]any{"clientId": "c-1", "clientSecret": "cs-1"})
		case strings.HasSuffix(r.URL.Path, "/device_authorization"):
			json.NewEncoder(w).Encode(map[string]any{"deviceCode": "dc-1", "userCode": "UC", "verificationUri": "https://aws/v", "verificationUriComplete": "https://aws/vc", "expiresIn": 600, "interval": 5})
		case strings.HasSuffix(r.URL.Path, "/token"):
			at := "eyJhbGciOiJub25lIn0.eyJlbWFpbCI6ImtAa2lyby5kZXYifQ."
			json.NewEncoder(w).Encode(map[string]any{"accessToken": at, "refreshToken": "kr-1", "expiresIn": 3600, "profileArn": "arn:aws:iam::1:role/x"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	g := builtinOAuthByID["kiro"]
	// region is hardcoded us-east-1; server URL overrides via ssrf-safe rewrite:
	// we replace the oidc.us-east-1 host by rewriting the provider to hit srv.
	builtinOAuthByID["kiro"] = g

	c := New()
	// Rewrite oidc.<region>.amazonaws.com -> srv so the AWS hosts hit the stub.
	inner := &http.Transport{}
	c.HTTP = &http.Client{Transport: hostRewriteTransport{inner, srv.URL}}
	d, err := c.StartDevice(context.Background(), catalog.Provider{ID: "kiro"})
	if err != nil {
		t.Fatal(err)
	}
	if d.DeviceCode != "dc-1" || d.UserCode != "UC" {
		t.Fatalf("kiro start: %+v", d)
	}
	l, err := c.PollDevice(context.Background(), catalog.Provider{ID: "kiro"}, "dc-1", d.Internal)
	if err != nil {
		t.Fatal(err)
	}
	if l.Tokens.AccessToken == "" || l.Email != "k@kiro.dev" {
		t.Fatalf("kiro tokens/identity: %+v", l)
	}
	if l.PSD["profileArn"] == "" || l.PSD["authMethod"] != "builder-id" {
		t.Fatalf("kiro psd: %+v", l.PSD)
	}
}

// hostRewriteTransport rewrites any host to the target stub URL (used to pin
// kiro's region-routed AWS endpoints to a local test server).
type hostRewriteTransport struct {
	inner  http.RoundTripper
	target string
}

func (h hostRewriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r.URL.Host = strings.TrimPrefix(h.target, "http://")
	r.URL.Scheme = "http"
	return h.inner.RoundTrip(r)
}

// trae paste-token mode: a bare Cloud-IDE-JWT is used without an exchange hop.
func TestTraePasteToken(t *testing.T) {
	g := builtinOAuthByID["trae"]
	g.userAgent = "Trae/1.0.0 antigravity-cockpit-tools"
	g.tokenLifetimeDays = 14
	g.defaultAppVersion = "3.5.54"
	builtinOAuthByID["trae"] = g

	c := New()
	l, err := c.ExchangeCode(context.Background(), catalog.Provider{ID: "trae"}, "Cloud-IDE-JWT abc.def.ghi", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if l.Tokens.AccessToken != "abc.def.ghi" {
		t.Fatalf("trae paste: %q", l.Tokens.AccessToken)
	}
	if l.PSD["authMethod"] != "imported" || l.PSD["scope"] != "marscode-us" {
		t.Fatalf("trae paste psd: %+v", l.PSD)
	}
}

// antigravity exchange: Google token exchange + userinfo identity + project.
func TestAntigravityExchange(t *testing.T) {
	scope := "https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/aicode https://www.googleapis.com/auth/userinfo.email"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/token"):
			json.NewEncoder(w).Encode(map[string]any{"access_token": "GAT", "refresh_token": "GRT", "expires_in": 3600, "scope": scope})
		case strings.HasSuffix(r.URL.Path, "/userinfo"):
			json.NewEncoder(w).Encode(map[string]any{"id": "123", "email": "a@google.com", "verified_email": true})
		case strings.Contains(r.URL.Path, "loadCodeAssist"):
			json.NewEncoder(w).Encode(map[string]any{"cloudaicompanionProject": "proj-12345", "paidTier": map[string]any{"id": "pro"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	g := builtinOAuthByID["antigravity"]
	g.tokenUrl = srv.URL + "/token"
	g.userInfoUrl = srv.URL + "/userinfo"
	g.loadCodeAssistEndpoint = srv.URL + "/v1internal:loadCodeAssist"
	g.clientSecret = "S"
	builtinOAuthByID["antigravity"] = g

	c := New()
	c.HTTP = srv.Client()
	l, err := c.ExchangeCode(context.Background(), catalog.Provider{ID: "antigravity"}, "code1", "http://cb", "verifier123456789012345678901234567890123456789012345678901234567890", "st")
	if err != nil {
		// PKCE-less generic path may reject verifier; fall back to empty verifier.
		l, err = c.ExchangeCode(context.Background(), catalog.Provider{ID: "antigravity"}, "code1", "http://cb", "", "st")
		if err != nil {
			t.Fatal(err)
		}
	}
	if l.Tokens.AccessToken != "GAT" || l.Email != "a@google.com" {
		t.Fatalf("antigravity: %+v", l)
	}
	if l.PSD["antigravityAccountBinding"] == "" || l.PSD["aicodeScopeGranted"] != true {
		t.Fatalf("antigravity psd: %+v", l.PSD)
	}
	if l.ProjectID != "proj-12345" {
		t.Fatalf("antigravity project: %q", l.ProjectID)
	}
}

// google-ai-plan exchange: DPoP proof header + OIDC nonce verify + quota scope.
func TestGoogleAIPlanExchange(t *testing.T) {
	var gotDpop string
	quotaScope := "openid email profile https://www.googleapis.com/auth/generative-language.peruserquota"
	tokenPath := "/token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == tokenPath && r.Method == "POST":
			gotDpop = r.Header.Get("DPoP")
			r.ParseForm()
			if r.PostFormValue("grant_type") == "refresh_token" {
				json.NewEncoder(w).Encode(map[string]any{"access_token": "RAT", "expires_in": 3600})
				return
			}
			id := makeGoogleAIPlanIDToken(t, "https://accounts.google.com", "gapclient", "gapnonce", "gapsub")
			json.NewEncoder(w).Encode(map[string]any{"access_token": "GAT2", "refresh_token": "GRT2", "expires_in": 3600, "scope": quotaScope, "id_token": id})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	g := builtinOAuthByID["google-ai-plan"]
	g.tokenUrl = srv.URL + tokenPath
	g.clientId = "gapclient"
	g.clientSecret = "S"
	builtinOAuthByID["google-ai-plan"] = g

	c := New()
	c.HTTP = srv.Client()
	c.gapSet("gst", "gapnonce")
	l, err := c.ExchangeCode(context.Background(), catalog.Provider{ID: "google-ai-plan"}, "code", "http://cb", "verifier123456789012345678901234567890123456789012345678901234567890", "gst")
	if err != nil {
		t.Fatal(err)
	}
	if l.Tokens.AccessToken != "GAT2" || l.Email != "gap@user.com" {
		t.Fatalf("gap tokens/identity: %+v", l)
	}
	if gotDpop == "" {
		t.Fatal("gap missing dpop proof")
	}
	parts := strings.Split(gotDpop, ".")
	if len(parts) != 3 {
		t.Fatalf("gap dpop proof not a JWT: %s", gotDpop)
	}
	headB, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatal(err)
	}
	var hdr struct {
		Typ string `json:"typ"`
		Alg string `json:"alg"`
	}
	if json.Unmarshal(headB, &hdr) != nil || hdr.Typ != "dpop+jwt" || hdr.Alg != "ES256" {
		t.Fatalf("gap dpop header: %s", string(headB))
	}
	if jwk, ok := l.PSD["dpopJwk"].(map[string]any); !ok || jwk["kty"] != "EC" || jwk["d"] == "" {
		t.Fatalf("gap psd dpopJwk: %+v", l.PSD["dpopJwk"])
	}
}

func makeGoogleAIPlanIDToken(t *testing.T, iss, aud, nonce, sub string) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	payload, _ := json.Marshal(map[string]any{"iss": iss, "aud": aud, "exp": time.Now().Add(time.Hour).Unix(), "nonce": nonce, "sub": sub, "email": "gap@user.com"})
	return header + "." + base64.RawURLEncoding.EncodeToString(payload) + "."
}
