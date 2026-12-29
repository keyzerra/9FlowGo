package http_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"
)

func TestAuthConfigTests(t *testing.T) {
	h := newHarness(t)
	idp := newFakeIdP(t)
	h.mustAdmin("POST", "/api/auth/oidc/test", map[string]any{}, 400) // nothing configured
	r := h.mustAdmin("POST", "/api/auth/oidc/test", map[string]any{"issuerUrl": idp.srv.URL, "clientId": "cid"}, 200)
	if r["ok"] != true || r["discoveryOk"] != true || r["clientSecretTested"] != false {
		t.Fatalf("no-secret test = %v", r)
	}
	r = h.mustAdmin("POST", "/api/auth/oidc/test", map[string]any{"issuerUrl": idp.srv.URL, "clientId": "cid", "clientSecret": "right-secret"}, 200)
	if r["ok"] != true || r["clientSecretValid"] != true {
		t.Fatalf("good secret = %v", r)
	}
	r = h.mustAdmin("POST", "/api/auth/oidc/test", map[string]any{"issuerUrl": idp.srv.URL, "clientId": "cid", "clientSecret": "wrong-secret"}, 200)
	if r["ok"] != false || r["clientSecretValid"] != false {
		t.Fatalf("bad secret = %v", r)
	}
	if _, b := h.do("POST", "/api/auth/oidc/test", admin, map[string]any{"issuerUrl": idp.srv.URL, "clientId": "cid", "clientSecret": "wrong-secret"}); strings.Contains(string(b), "wrong-secret") {
		t.Fatal("secret echoed")
	}
	if r, _ := h.do("POST", "/api/auth/oidc/test", "", map[string]any{"issuerUrl": idp.srv.URL, "clientId": "cid"}); r.StatusCode != 401 {
		t.Fatalf("unauthenticated oidc test: %d", r.StatusCode)
	}

	// SAML.
	h.mustAdmin("POST", "/api/auth/saml/test", map[string]any{"entryPoint": "https://idp.example/sso"}, 400)
	h.mustAdmin("POST", "/api/auth/saml/test", map[string]any{"entryPoint": "ftp://idp", "idpCert": "x"}, 400)
	h.mustAdmin("POST", "/api/auth/saml/test", map[string]any{"entryPoint": "https://idp.example/sso", "idpCert": "not a cert"}, 400)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "idp"}, NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour)}
	der, _ := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	cert := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	s := h.mustAdmin("POST", "/api/auth/saml/test", map[string]any{"entryPoint": "https://idp.example/sso", "idpCert": cert}, 200)
	if s["ok"] != true || !strings.HasSuffix(s["acsUrl"].(string), "/api/auth/saml/acs") {
		t.Fatalf("saml test = %v", s)
	}
}

// A session from before the password was ever changed must not come back when a
// reset leaves the first password again.
func TestResetEndsEarlierSessions(t *testing.T) {
	h := newHarness(t)
	first, second := newAuthClient(t, h.srv.URL), newAuthClient(t, h.srv.URL)
	login := func(a *authClient, password string) {
		t.Helper()
		if code, _, _ := a.do("POST", "/api/auth/login", map[string]any{"password": password}, nil); code != 200 {
			t.Fatalf("login: %d", code)
		}
	}
	gone := func(a *authClient, when string) {
		t.Helper()
		if code, _, _ := a.do("GET", "/api/settings", nil, nil); code != 401 {
			t.Errorf("a session is still open after %s: %d", when, code)
		}
	}
	login(first, "123456")
	h.mustAdmin("POST", "/api/auth/reset-password", nil, 200)
	gone(first, "a reset of the first password")
	login(first, "123456")
	login(second, "123456")
	if code, _, _ := second.do("POST", "/api/auth/password", map[string]any{"currentPassword": "123456", "newPassword": "a-long-password"}, nil); code != 200 {
		t.Fatalf("change password: %d", code)
	}
	h.mustAdmin("POST", "/api/auth/reset-password", nil, 200)
	gone(first, "a change and a reset")
	gone(second, "a reset")
}

func TestResetPassword(t *testing.T) {
	h := newHarness(t)
	a := newAuthClient(t, h.srv.URL)
	if code, _, _ := a.do("POST", "/api/auth/login", map[string]any{"password": "123456"}, nil); code != 200 {
		t.Fatalf("default login: %d", code)
	}
	if code, _, _ := a.do("POST", "/api/auth/password", map[string]any{"currentPassword": "123456", "newPassword": "a-long-password"}, nil); code != 200 {
		t.Fatalf("change password: %d", code)
	}
	if r, _ := h.do("POST", "/api/auth/reset-password", "", nil); r.StatusCode != 401 {
		t.Fatalf("unauthenticated reset: %d", r.StatusCode)
	}
	h.mustAdmin("POST", "/api/auth/reset-password", nil, 200)
	// Old sessions are revoked; the default password works again locally.
	if code, _, _ := a.do("GET", "/api/settings", nil, nil); code != 401 {
		t.Fatalf("old session survived reset: %d", code)
	}
	b := newAuthClient(t, h.srv.URL)
	if code, _, _ := b.do("POST", "/api/auth/login", map[string]any{"password": "123456"}, nil); code != 200 {
		t.Fatalf("default login after reset: %d", code)
	}
}
