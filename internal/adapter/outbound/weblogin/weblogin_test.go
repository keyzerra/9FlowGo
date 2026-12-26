package weblogin

import (
	"testing"
)

func TestCookieNormalization(t *testing.T) {
	got, err := NormalizeCookieHeaderInput("Bearer cookie:a=b; c=d")
	if err != nil || got != "a=b; c=d" {
		t.Fatalf("strip prefix: %q %v", got, err)
	}
	got, err = NormalizeCookieHeaderInput(`[{"name":"sso","value":"v1"},{"name":"cf","value":"v2"}]`)
	if err != nil || got != "sso=v1; cf=v2" {
		t.Fatalf("json cookies: %q %v", got, err)
	}
	if _, err := NormalizeCookieHeaderInput(`[{"name":"sso"}]`); err == nil {
		t.Fatal("expected missing value error")
	}
	if got := NormalizeSessionCookieHeader("abc", "__Secure-next-auth.session-token"); got != "__Secure-next-auth.session-token=abc" {
		t.Fatalf("bare session cookie: %q", got)
	}
	if got := ExtractCookieValue("sso=xyz; other=1", "sso"); got != "xyz" {
		t.Fatalf("extract: %q", got)
	}
	if got := BuildGrokCookieHeader("sso=xyz; cf_clearance=cf1"); got != "sso=xyz; cf_clearance=cf1" {
		t.Fatalf("grok header: %q", got)
	}
	if got := NormalizeGeminiValidationCookie("SID=1"); got != "" {
		t.Fatalf("expected empty for missing 1PSID, got %q", got)
	}
	if got := NormalizeGeminiValidationCookie("__Secure-1PSID=abc"); got != "__Secure-1PSID=abc" {
		t.Fatalf("gemini validation cookie: %q", got)
	}
	if got := NormalizeGeminiCookieInput("abc", ""); got != "__Secure-1PSID=abc" {
		t.Fatalf("gemini bare cookie: %q", got)
	}
}

func TestWebLoginConfigAndSession(t *testing.T) {
	if _, ok := GetWebLoginConfig("chatgpt-web"); !ok {
		t.Fatal("chatgpt-web must be configured")
	}
	if _, ok := GetWebLoginConfig("nope"); ok {
		t.Fatal("unknown provider must not be configured")
	}
	list := ListWebLoginProviders()
	if len(list) != 6 {
		t.Fatalf("providers: %v", list)
	}
	if got := SanitizeProfileName("my profile!!"); got != "my-profile--" {
		t.Fatalf("sanitize: %q", got)
	}
	if got := SanitizeProfileName(""); got != "default" {
		t.Fatalf("sanitize empty: %q", got)
	}
	for _, id := range list {
		sess, err := StartWebLogin(id, "test-profile")
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if sess.Status != "error" || sess.Error != MissingBrowserMessage() {
			t.Fatalf("%s: status=%q error=%q", id, sess.Status, sess.Error)
		}
		if got := GetWebLoginStatus(id); got == nil || got.Status != "error" {
			t.Fatalf("%s: status not stored", id)
		}
	}
	if CancelWebLogin("chatgpt-web") {
		t.Fatal("error session cannot be cancelled")
	}
	if _, err := StartWebLogin("nope", "x"); err == nil {
		t.Fatal("unknown provider must error")
	}
}

func TestBrowserHelpers(t *testing.T) {
	if !IsMissingBrowserExecutable("Executable doesn't exist at ...") {
		t.Fatal("expected missing executable")
	}
	if !IsMissingDisplay("headed browser without DISPLAY") {
		t.Fatal("expected missing display")
	}
	if FormatBytes(0) != "0 B" || FormatBytes(2048) != "2.0 KB" {
		t.Fatalf("format bytes: %q %q", FormatBytes(0), FormatBytes(2048))
	}
	if HasWebIdentityProbe("gemini-web") != true || HasWebIdentityProbe("nope") != false {
		t.Fatal("identity probe registry")
	}
}
