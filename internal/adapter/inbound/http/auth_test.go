package http_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type authClient struct {
	t    *testing.T
	base string
	c    *http.Client
}

func newAuthClient(t *testing.T, base string) *authClient {
	jar, _ := cookiejar.New(nil)
	return &authClient{t: t, base: base, c: &http.Client{Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (a *authClient) do(method, path string, body any, hdr map[string]string) (int, map[string]any, http.Header) {
	a.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = strings.NewReader(string(b))
	}
	req, _ := http.NewRequest(method, a.base+path, r)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := a.c.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out, resp.Header
}

func TestDashboardPasswordLogin(t *testing.T) {
	h := newHarness(t)
	a := newAuthClient(t, h.srv.URL)

	if code, _, _ := a.do("GET", "/api/settings", nil, nil); code != 401 {
		t.Fatalf("no session must be 401, got %d", code)
	}
	st := func() map[string]any { _, m, _ := a.do("GET", "/api/auth/status", nil, nil); return m }
	if s := st(); s["usingDefaultPassword"] != true || s["authenticated"] != false {
		t.Fatalf("status %v", s)
	}
	// Default password from a remote client (tunnel header): refused, no cookie.
	remote := map[string]string{"Cf-Connecting-Ip": "203.0.113.9"}
	code, body, hd := a.do("POST", "/api/auth/login", map[string]any{"password": "123456"}, remote)
	if code != 403 || hd.Get("Set-Cookie") != "" || !strings.Contains(body["error"].(string), "Default password") {
		t.Fatalf("remote default login: %d %v %q", code, body, hd.Get("Set-Cookie"))
	}
	// Local default login works and sets an HttpOnly cookie.
	code, _, hd = a.do("POST", "/api/auth/login", map[string]any{"password": "123456"}, nil)
	if code != 200 || !strings.Contains(hd.Get("Set-Cookie"), "HttpOnly") || !strings.Contains(hd.Get("Set-Cookie"), "SameSite=Lax") {
		t.Fatalf("local login: %d %q", code, hd.Get("Set-Cookie"))
	}
	if code, _, _ := a.do("GET", "/api/settings", nil, nil); code != 200 {
		t.Fatalf("session must authorize the API, got %d", code)
	}
	// Cross-origin state change with the cookie is refused.
	if code, _, _ := a.do("PUT", "/api/settings", map[string]any{"requireApiKey": false}, map[string]string{"Origin": "https://evil.example"}); code != 401 {
		t.Fatalf("cross-origin write must be refused, got %d", code)
	}
	// Change password: an empty and a wrong current one rejected; success revokes old sessions.
	other := newAuthClient(t, h.srv.URL)
	other.do("POST", "/api/auth/login", map[string]any{"password": "123456"}, nil)
	if code, _, _ := a.do("POST", "/api/auth/password", map[string]any{"currentPassword": "123456", "newPassword": ""}, nil); code != 400 {
		t.Fatalf("empty password: %d", code)
	}
	if code, _, _ := a.do("POST", "/api/auth/password", map[string]any{"currentPassword": "nope", "newPassword": "a-long-password"}, nil); code != 403 {
		t.Fatalf("wrong current: %d", code)
	}
	if code, _, _ := a.do("POST", "/api/auth/password", map[string]any{"currentPassword": "123456", "newPassword": "a-long-password"}, nil); code != 200 {
		t.Fatalf("change: %d", code)
	}
	if code, _, _ := a.do("GET", "/api/settings", nil, nil); code != 200 {
		t.Fatal("the changing session gets a fresh cookie")
	}
	if code, _, _ := other.do("GET", "/api/settings", nil, nil); code != 401 {
		t.Fatal("other sessions must be revoked after a password change")
	}
	// The new password now works remotely; the default no longer does.
	if code, _, _ := other.do("POST", "/api/auth/login", map[string]any{"password": "123456"}, nil); code != 401 {
		t.Fatal("old password must fail")
	}
	if code, _, _ := other.do("POST", "/api/auth/login", map[string]any{"password": "a-long-password"}, remote); code != 200 {
		t.Fatal("new password must work remotely")
	}
	// Logout clears the cookie.
	a.do("POST", "/api/auth/logout", nil, nil)
	if code, _, _ := a.do("GET", "/api/settings", nil, nil); code != 401 {
		t.Fatal("logout must end the session")
	}
	// ADMIN_TOKEN bearer still works.
	h.mustAdmin("GET", "/api/settings", nil, 200)
	// Auth config never returns the client secret.
	h.mustAdmin("PUT", "/api/auth/config", map[string]any{"issuerUrl": "ftp://idp.example", "clientId": "x"}, 400)
	m := h.mustAdmin("PUT", "/api/auth/config", map[string]any{"issuerUrl": "https://idp.example", "clientId": "x", "clientSecret": "s3cret"}, 200)
	if b, _ := json.Marshal(m); strings.Contains(string(b), "s3cret") || m["hasClientSecret"] != true {
		t.Fatalf("secret leaked: %s", b)
	}
}

func TestDashboardLoginLockout(t *testing.T) {
	h := newHarness(t)
	a := newAuthClient(t, h.srv.URL)
	ip := map[string]string{"X-Forwarded-For": "198.51.100.7"}
	for i := 0; i < 4; i++ {
		if code, _, _ := a.do("POST", "/api/auth/login", map[string]any{"password": "bad"}, ip); code != 401 {
			t.Fatalf("attempt %d: %d", i, code)
		}
	}
	code, body, hd := a.do("POST", "/api/auth/login", map[string]any{"password": "bad"}, ip)
	if code != 429 || hd.Get("Retry-After") != "30" {
		t.Fatalf("fifth failure must lock: %d %v %q", code, body, hd.Get("Retry-After"))
	}
	if code, _, _ := a.do("POST", "/api/auth/login", map[string]any{"password": "123456"}, ip); code != 429 {
		t.Fatal("a locked IP must be refused even with the right password")
	}
	// Another (forwarded, hence remote) IP is not locked: it reaches the
	// password check, which refuses the default password remotely (403).
	if code, _, _ := a.do("POST", "/api/auth/login", map[string]any{"password": "123456"}, map[string]string{"X-Forwarded-For": "198.51.100.8"}); code != 403 {
		t.Fatalf("other IPs are unaffected, got %d", code)
	}
	if code, _, _ := a.do("POST", "/api/auth/login", map[string]any{"password": "123456"}, nil); code != 200 {
		t.Fatal("local login is unaffected")
	}
}

// ---- fake OpenID provider ----

type fakeIdP struct {
	srv          *httptest.Server
	key          *rsa.PrivateKey
	lastVerifier string
	challenge    string
	nonce        string
	email        string
	tamper       bool
}

func newFakeIdP(t *testing.T) *fakeIdP {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIdP{key: key, email: "alice@example.com"}
	mux := http.NewServeMux()
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	b64 := base64.RawURLEncoding
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": f.srv.URL, "authorization_endpoint": f.srv.URL + "/authorize",
			"token_endpoint": f.srv.URL + "/token", "jwks_uri": f.srv.URL + "/jwks"})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]any{"kty": "RSA", "kid": "k1", "use": "sig",
			"n": b64.EncodeToString(key.N.Bytes()), "e": b64.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("client_secret") == "wrong-secret" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":"invalid_client","error_description":"Client authentication failed"}`))
			return
		}
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if r.Form.Get("code") != "good-code" || b64.EncodeToString(sum[:]) != f.challenge || r.Form.Get("client_id") != "cid" {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		hdr := b64.EncodeToString([]byte(`{"alg":"RS256","kid":"k1"}`))
		claims, _ := json.Marshal(map[string]any{"iss": f.srv.URL, "aud": "cid", "sub": "u1", "email": f.email, "email_verified": true,
			"nonce": f.nonce, "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix()})
		msg := hdr + "." + b64.EncodeToString(claims)
		d := sha256.Sum256([]byte(msg))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, key, 5 /* crypto.SHA256 */, d[:])
		if f.tamper {
			sig[0] ^= 1
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id_token": msg + "." + b64.EncodeToString(sig), "access_token": "x"})
	})
	return f
}

// authorize simulates the user approving at the IdP: returns the callback URL.
func (f *fakeIdP) authorize(t *testing.T, loc string) string {
	u, err := url.Parse(loc)
	if err != nil || !strings.HasPrefix(loc, f.srv.URL+"/authorize") {
		t.Fatalf("unexpected authorize URL %q", loc)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("client_id") != "cid" {
		t.Fatalf("missing PKCE: %v", q)
	}
	f.challenge, f.nonce = q.Get("code_challenge"), q.Get("nonce")
	return q.Get("redirect_uri") + "?code=good-code&state=" + url.QueryEscape(q.Get("state"))
}

func TestDashboardOIDCLogin(t *testing.T) {
	h := newHarness(t)
	idp := newFakeIdP(t)
	h.mustAdmin("PUT", "/api/auth/config", map[string]any{"mode": "both", "issuerUrl": idp.srv.URL, "clientId": "cid",
		"allowedEmails": "@example.com"}, 200)

	login := func(a *authClient) (int, string) {
		req, _ := http.NewRequest("GET", h.srv.URL+"/api/auth/oidc/login", nil)
		resp, err := a.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		cb := idp.authorize(t, resp.Header.Get("Location"))
		req, _ = http.NewRequest("GET", cb, nil)
		resp, err = a.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode, resp.Header.Get("Location")
	}

	a := newAuthClient(t, h.srv.URL)
	if code, loc := login(a); code != 302 || loc != "/" {
		t.Fatalf("callback: %d %q", code, loc)
	}
	_, st, _ := a.do("GET", "/api/auth/status", nil, nil)
	if st["authenticated"] != true || st["user"].(map[string]any)["email"] != "alice@example.com" {
		t.Fatalf("status %v", st)
	}

	// Login CSRF: a callback without the browser's state cookie is refused.
	b := newAuthClient(t, h.srv.URL)
	req, _ := http.NewRequest("GET", h.srv.URL+"/api/auth/oidc/login", nil)
	resp, _ := b.c.Do(req)
	resp.Body.Close()
	cb := idp.authorize(t, resp.Header.Get("Location"))
	c := newAuthClient(t, h.srv.URL) // victim browser without the state cookie
	req, _ = http.NewRequest("GET", cb, nil)
	resp, _ = c.c.Do(req)
	resp.Body.Close()
	if !isLoginError(resp.Header.Get("Location")) {
		t.Fatalf("state mismatch must fail, got %q", resp.Header.Get("Location"))
	}

	// Bad signature and disallowed email are refused.
	idp.tamper = true
	if _, loc := login(newAuthClient(t, h.srv.URL)); !isLoginError(loc) {
		t.Fatalf("tampered id_token accepted: %q", loc)
	}
	idp.tamper, idp.email = false, "mallory@other.example"
	if _, loc := login(newAuthClient(t, h.srv.URL)); !strings.Contains(loc, "not+allowed") {
		t.Fatalf("disallowed email accepted: %q", loc)
	}
	// OIDC-only disables password login.
	h.mustAdmin("PUT", "/api/auth/config", map[string]any{"mode": "oidc"}, 200)
	if code, _, _ := newAuthClient(t, h.srv.URL).do("POST", "/api/auth/login", map[string]any{"password": "123456"}, nil); code != 403 {
		t.Fatalf("password login must be disabled in oidc mode, got %d", code)
	}
}

// isLoginError: login failures go back to the dashboard's login page.
func isLoginError(loc string) bool { return strings.HasPrefix(loc, "/login/?error=") }
