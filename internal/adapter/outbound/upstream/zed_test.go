package upstream

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"net/url"
	"testing"
)

func TestZedRSARoundTrip(t *testing.T) {
	auth, err := CreateZedNativeAuthData("", 0, "sys-1")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(auth.AuthURL)
	if u.Query().Get("native_app_port") != "58443" || u.Query().Get("system_id") != "sys-1" {
		t.Fatalf("bad url %s", auth.AuthURL)
	}
	der, _ := base64.URLEncoding.DecodeString(u.Query().Get("native_app_public_key"))
	pub, err := x509.ParsePKCS1PublicKey(der)
	if err != nil {
		t.Fatal(err)
	}
	ct, _ := rsa.EncryptOAEP(sha256.New(), rand.Reader, pub, []byte("zed-plain-token-123456"), nil)
	cb := "http://127.0.0.1:58443/?user_id=42&access_token=" + base64.RawURLEncoding.EncodeToString(ct)
	uid, enc, err := ParseZedCallbackPayload(cb)
	if err != nil || uid != "42" {
		t.Fatalf("parse: %v %q", err, uid)
	}
	tok, err := DecryptZedAccessToken(enc, auth.PrivateKeyVerifier)
	if err != nil || tok != "zed-plain-token-123456" {
		t.Fatalf("decrypt: %v %q", err, tok)
	}
	if normalizeZedProvider(nil, "claude-x") != zedAnthropic || normalizeZedProvider("open_ai", "") != zedOpenAI {
		t.Fatal("provider normalization")
	}
}
