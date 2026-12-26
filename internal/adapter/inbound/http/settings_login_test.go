package http_test

import "testing"

func TestSettingsPageLogin(t *testing.T) {
	h := newHarness(t)
	a := newAuthClient(t, h.srv.URL)
	want := func(code int, method, path string, body any, hdr map[string]string) map[string]any {
		t.Helper()
		got, m, _ := a.do(method, path, body, hdr)
		if got != code {
			t.Fatalf("%s %s %v: %d, want %d (%v)", method, path, body, got, code, m)
		}
		return m
	}
	patch := func(code int, body map[string]any) map[string]any {
		return want(code, "PATCH", "/api/settings", body, nil)
	}
	want(200, "POST", "/api/auth/login", map[string]any{"password": "123456"}, nil)

	// The page has no "current password" field until one is set, and any length will do.
	patch(401, map[string]any{"currentPassword": "x", "newPassword": "abc"})
	patch(200, map[string]any{"currentPassword": "", "newPassword": "abc"})
	if m := patch(400, map[string]any{"newPassword": "def"}); m["error"] != "Current password required" {
		t.Fatalf("no current password: %v", m)
	}
	// The default may be chosen again; it still opens nothing from elsewhere.
	patch(200, map[string]any{"currentPassword": "abc", "newPassword": "123456"})
	want(200, "POST", "/api/auth/login", map[string]any{"password": "123456"}, nil)
	want(403, "POST", "/api/auth/login", map[string]any{"password": "123456"}, map[string]string{"X-Forwarded-For": "203.0.113.9"})
	patch(200, map[string]any{"currentPassword": "123456", "newPassword": "rahasia"})

	// The proxy is switched on before its address can be typed.
	if m := patch(200, map[string]any{"outboundProxyEnabled": true}); m["outboundProxyEnabled"] != true {
		t.Fatalf("proxy: %v", m)
	}
	patch(200, map[string]any{"outboundProxyEnabled": false})

	// The login method and its kind come back as saved, and nobody is signed out.
	m := patch(200, map[string]any{"authMode": "sso", "ssoType": "saml", "samlEntryPoint": "http://idp.lan/sso", "samlCert": "MIIC"})
	if m["authMode"] != "sso" || m["ssoType"] != "saml" || m["samlCert"] != "MIIC" {
		t.Fatalf("saml: %v", m)
	}
	want(403, "POST", "/api/auth/login", map[string]any{"password": "rahasia"}, nil)
	patch(200, map[string]any{"authMode": "password"})
	want(400, "POST", "/api/auth/saml/test", map[string]any{"samlEntryPoint": "https://idp/sso", "samlCert": ""}, nil)

	// Export with the header the page sends.
	want(401, "GET", "/api/settings/database", nil, map[string]string{"x-9r-password": "salah"})
	want(200, "GET", "/api/settings/database", nil, map[string]string{"x-9r-password": "rahasia"})

	// Require login off: open to visitors, except for the riskiest routes.
	if m := patch(200, map[string]any{"requireLogin": false}); m["requireLogin"] != false {
		t.Fatalf("requireLogin: %v", m)
	}
	a = newAuthClient(t, h.srv.URL)
	want(200, "GET", "/api/settings", nil, nil)
	if m := want(200, "GET", "/api/auth/status", nil, nil); m["requireLogin"] != false || m["authenticated"] != false {
		t.Fatalf("status: %v", m)
	}
	want(401, "GET", "/api/settings/database", nil, map[string]string{"x-9r-password": "rahasia"})
	want(401, "POST", "/api/version/shutdown", nil, nil)
	want(401, "PATCH", "/api/settings", map[string]any{"rtkEnabled": false}, map[string]string{"Origin": "https://evil.test"})
	want(401, "PATCH", "/api/settings", map[string]any{"rtkEnabled": false}, map[string]string{"Origin": h.srv.URL, "Sec-Fetch-Site": "cross-site"})
	patch(200, map[string]any{"requireLogin": true})
	want(401, "GET", "/api/settings", nil, nil)
}
