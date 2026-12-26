package http

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/keyzerra/9FlowGo/internal/domain/auth"
)

func testUI() *webUI {
	f := []byte("x")
	return &webUI{files: fstest.MapFS{
		"index.html":                         {Data: f},
		"404.html":                           {Data: f},
		"dashboard/index.html":               {Data: f},
		"dashboard/providers/index.html":     {Data: f},
		"dashboard/providers/new/index.html": {Data: f},
		"dashboard/providers/__/index.html":  {Data: f},
		"dashboard/providers/__/index.txt":   {Data: f},
		"dashboard/providers/__/__next.dashboard.providers.$d$id.txt": {Data: f},
		"dashboard/media-providers/tts/__/index.html":                 {Data: f},
		"_next/static/chunks/a.js":                                    {Data: f},
	}}
}

func TestWebUIResolve(t *testing.T) {
	u := testUI()
	cases := []struct {
		path, want string
		dir, ok    bool
	}{
		{"/dashboard/", "dashboard/index.html", false, true},
		{"/dashboard", "dashboard/index.html", true, true},
		{"/dashboard/providers/new/", "dashboard/providers/new/index.html", false, true},
		{"/dashboard/providers/openai/", "dashboard/providers/__/index.html", false, true},
		{"/dashboard/providers/openai", "dashboard/providers/__/index.html", true, true},
		{"/dashboard/providers/openai/index.txt", "dashboard/providers/__/index.txt", false, true},
		{"/dashboard/providers/openai/__next.dashboard.providers.$d$id.txt", "dashboard/providers/__/__next.dashboard.providers.$d$id.txt", false, true},
		{"/dashboard/media-providers/tts/elevenlabs/", "dashboard/media-providers/tts/__/index.html", false, true},
		{"/_next/static/chunks/a.js", "_next/static/chunks/a.js", false, true},
		{"/_next/static/chunks/missing.js", "", false, false},
		{"/dashboard/providers/openai/missing.txt", "", false, false},
		{"/dashboard/nope/", "", false, false},
		{"/../../etc/passwd", "", false, false},
	}
	for _, c := range cases {
		got, dir, ok := u.resolve(c.path)
		if got != c.want || dir != c.dir || ok != c.ok {
			t.Errorf("resolve(%q) = %q,%v,%v; want %q,%v,%v", c.path, got, dir, ok, c.want, c.dir, c.ok)
		}
	}
}

func TestWebUICSPHashesInlineScripts(t *testing.T) {
	body := "self.__next_f.push([1])"
	html := []byte(`<script src="/_next/a.js"></script><script>` + body + `</script>`)
	sum := sha256.Sum256([]byte(body))
	want := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	csp := cspFor(html)
	if !strings.Contains(csp, want) {
		t.Fatalf("csp lacks the inline script hash: %s", csp)
	}
	for _, d := range strings.Split(csp, ";") {
		if strings.HasPrefix(strings.TrimSpace(d), "script-src") && strings.Contains(d, "unsafe-inline") {
			t.Fatalf("scripts must not be allowed inline: %s", csp)
		}
	}
}

func TestAuthInputFromSettingsPatch(t *testing.T) {
	var body map[string]json.RawMessage
	_ = json.Unmarshal([]byte(`{"authMode":"both","ssoType":"saml","oidcIssuerUrl":"https://idp","oidcClientSecret":"",
		"samlEntryPoint":"https://saml","samlCert":"CERT","comboStrategy":"fallback"}`), &body)
	in, found, err := authInputFrom(body)
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if in.Mode == nil || *in.Mode != auth.ModeBoth {
		t.Fatalf("mode = %v", in.Mode)
	}
	if in.IssuerURL == nil || *in.IssuerURL != "https://idp" {
		t.Fatalf("issuer = %v", in.IssuerURL)
	}
	if in.ClientSecret != nil {
		t.Fatal("an empty client secret keeps the stored one")
	}
	if in.SAML == nil || *in.SAML.EntryPoint != "https://saml" || *in.SAML.IdPCert != "CERT" {
		t.Fatalf("saml = %+v", in.SAML)
	}
	if _, ok := body["comboStrategy"]; !ok || len(body) != 1 {
		t.Fatalf("non-auth keys must stay in the body: %v", body)
	}
	in, _, err = authInputFrom(map[string]json.RawMessage{"authMode": json.RawMessage(`"saml"`), "ssoType": json.RawMessage(`"saml"`),
		"requireLogin": json.RawMessage(`false`), "oidcClientSecret": json.RawMessage(`" "`)})
	if err != nil || *in.Mode != "saml" || *in.SSOType != "saml" || in.LoginOff == nil || !*in.LoginOff || in.ClientSecret != nil {
		t.Fatalf("login settings: %+v %v", in, err)
	}
}
