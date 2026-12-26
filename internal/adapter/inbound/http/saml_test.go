package http_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"encoding/xml"
	"html"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	crewsaml "github.com/crewjam/saml"
)

func selfSigned(t *testing.T) (*rsa.PrivateKey, *x509.Certificate) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test idp"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return key, cert
}

type fixedSession struct{ email string }

func (f *fixedSession) GetSession(w http.ResponseWriter, r *http.Request, req *crewsaml.IdpAuthnRequest) *crewsaml.Session {
	return &crewsaml.Session{ID: "s1", CreateTime: time.Now(), ExpireTime: time.Now().Add(time.Hour), Index: "1",
		NameID: f.email, UserEmail: f.email, UserCommonName: "Ada Lovelace"}
}

type spFromURL struct{ url string }

func (s spFromURL) GetServiceProvider(r *http.Request, id string) (*crewsaml.EntityDescriptor, error) {
	resp, err := http.Get(s.url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var ed crewsaml.EntityDescriptor
	return &ed, xml.Unmarshal(b, &ed)
}

var samlFormRe = regexp.MustCompile(`name="SAMLResponse" value="([^"]+)"`)

func noRedirect() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func cookieFrom(resp *http.Response, name string) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestSAMLLogin(t *testing.T) {
	h := newHarness(t)
	key, cert := selfSigned(t)
	sess := &fixedSession{email: "ada@example.com"}
	idpSrv := httptest.NewUnstartedServer(nil)
	idpURL, _ := url.Parse("http://" + idpSrv.Listener.Addr().String())
	mdURL, _ := url.Parse(idpURL.String() + "/metadata")
	ssoURL, _ := url.Parse(idpURL.String() + "/sso")
	idp := &crewsaml.IdentityProvider{Key: key, Certificate: cert, MetadataURL: *mdURL, SSOURL: *ssoURL,
		SessionProvider: sess, ServiceProviderProvider: spFromURL{h.srv.URL + "/api/auth/saml/metadata"}}
	idpSrv.Config.Handler = idp.Handler()
	idpSrv.Start()
	defer idpSrv.Close()
	md, _ := xml.Marshal(idp.Metadata())

	// SP metadata is public and names our ACS.
	resp, body := h.do("GET", "/api/auth/saml/metadata", "", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(body), "/api/auth/saml/acs") {
		t.Fatalf("metadata: %d %s", resp.StatusCode, body)
	}
	// Not configured yet: login redirects back with an error.
	resp, _ = noRedirect().Get(h.srv.URL + "/api/auth/saml/login")
	if !isLoginError(resp.Header.Get("Location")) {
		t.Fatalf("unconfigured: %v", resp.Header)
	}
	cfg := h.mustAdmin("PUT", "/api/auth/config", map[string]any{"mode": "both",
		"saml": map[string]any{"idpMetadataXml": string(md), "allowedEmails": "@example.com"}}, 200)
	if s := cfg["saml"].(map[string]any); s["idpEntityId"] != idpURL.String()+"/metadata" || !strings.Contains(s["idpCert"].(string), "BEGIN CERTIFICATE") {
		t.Fatalf("config from metadata: %v", s)
	}

	// flow runs login -> IdP -> returns the SAMLResponse and the state cookie.
	flow := func() (string, *http.Cookie) {
		t.Helper()
		resp, err := noRedirect().Get(h.srv.URL + "/api/auth/saml/login")
		if err != nil || resp.StatusCode != http.StatusFound {
			t.Fatalf("login: %v %v", err, resp)
		}
		state := cookieFrom(resp, "saml_state")
		if state == nil || !state.HttpOnly {
			t.Fatal("saml_state cookie missing")
		}
		idpResp, err := http.Get(resp.Header.Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(idpResp.Body)
		idpResp.Body.Close()
		m := samlFormRe.FindSubmatch(b)
		if m == nil {
			t.Fatalf("idp form: %s", b)
		}
		return html.UnescapeString(string(m[1])), state
	}
	ipN := 0
	post := func(samlResp string, state *http.Cookie) *http.Response {
		t.Helper()
		ipN++
		req, _ := http.NewRequest("POST", h.srv.URL+"/api/auth/saml/acs", strings.NewReader(url.Values{"SAMLResponse": {samlResp}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", idpURL.String())                          // cross-site POST from the IdP
		req.Header.Set("X-Forwarded-For", "198.51.100."+strconv.Itoa(ipN)) // one client per case (no lockout)
		if state != nil {
			req.AddCookie(state)
		}
		resp, err := noRedirect().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}

	samlResp, state := flow()
	resp = post(samlResp, state)
	session := cookieFrom(resp, "auth_token")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" || session == nil {
		t.Fatalf("acs: %d %v", resp.StatusCode, resp.Header)
	}
	req, _ := http.NewRequest("GET", h.srv.URL+"/api/auth/status", nil)
	req.AddCookie(session)
	st, _ := http.DefaultClient.Do(req)
	b, _ := io.ReadAll(st.Body)
	st.Body.Close()
	if !strings.Contains(string(b), `"method":"saml"`) || !strings.Contains(string(b), "ada@example.com") || !strings.Contains(string(b), `"samlEnabled":true`) {
		t.Fatalf("status: %s", b)
	}

	refused := func(name string, resp *http.Response, reason string) {
		t.Helper()
		loc, _ := url.QueryUnescape(resp.Header.Get("Location"))
		if cookieFrom(resp, "auth_token") != nil || !strings.Contains(loc, reason) {
			t.Fatalf("%s: want refusal %q, got %q", name, reason, loc)
		}
	}
	// Replaying the same response (same state cookie) is refused.
	refused("replay", post(samlResp, state), "already been used")
	// Started at the IdP, or the browser kept the cookie: accepted, once.
	samlResp, _ = flow()
	if resp := post(samlResp, nil); cookieFrom(resp, "auth_token") == nil {
		t.Fatalf("no state cookie: %v", resp.Header)
	}
	refused("replay without state", post(samlResp, nil), "already been used")
	// The settings page has no field for the IdP's entity id.
	h.mustAdmin("PUT", "/api/auth/config", map[string]any{"saml": map[string]any{"idpEntityId": ""}}, 200)
	samlResp, state = flow()
	if resp := post(samlResp, state); cookieFrom(resp, "auth_token") == nil {
		t.Fatalf("without an entity id: %v", resp.Header)
	}
	// A response answering another browser's request is refused.
	samlA, _ := flow()
	_, stateB := flow()
	refused("other request", post(samlA, stateB), "InResponseTo")
	// Email outside the allow-list.
	sess.email = "eve@evil.test"
	samlResp, state = flow()
	refused("allow-list", post(samlResp, state), "not allowed")
	sess.email = "ada@example.com"
	// Tampered response: change the signed email inside the XML.
	samlResp, state = flow()
	raw, _ := base64.StdEncoding.DecodeString(samlResp)
	tampered := base64.StdEncoding.EncodeToString([]byte(strings.ReplaceAll(string(raw), "ada@example.com", "eve@example.com")))
	refused("tampered", post(tampered, state), "ignature")
	// Signed by a key other than the configured certificate.
	_, other := selfSigned(t)
	h.mustAdmin("PUT", "/api/auth/config", map[string]any{"saml": map[string]any{
		"idpCert": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: other.Raw}))}}, 200)
	samlResp, state = flow()
	refused("other key", post(samlResp, state), "ignature")
	// Changing the login method signs nobody out.
	h.mustAdmin("PUT", "/api/auth/config", map[string]any{"mode": "password"}, 200)
	req, _ = http.NewRequest("GET", h.srv.URL+"/api/settings", nil)
	req.AddCookie(session)
	if r, _ := http.DefaultClient.Do(req); r.StatusCode != 200 {
		t.Fatalf("session after the change: %d", r.StatusCode)
	}
}
