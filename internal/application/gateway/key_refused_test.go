package gateway

import "testing"

// Replies the providers really give to a wrong key (recorded 2026-12-26).
func TestKeyRefused(t *testing.T) {
	for _, c := range []struct {
		status int
		body   string
		want   bool
	}{
		{401, ``, true},
		{403, ``, true},
		{400, `{"error":{"code":400,"message":"API key not valid. Please pass a valid API key."}}`, true},
		{400, `{"code":"invalid-argument","error":"Incorrect API key provided. You can obtain an API key from https://console.x.ai."}`, true},
		{422, `{"error":{"code":"SUBSCRIPTION_TOKEN_INVALID","status":422}}`, true},
		{422, `{"detail":"Invalid API key format"}`, true},
		{200, `{"code":401,"msg":"Unauthorized"}`, true},
		{200, `{"code":200,"data":4010}`, false},
		{400, `{"error":{"message":"messages must not be empty"}}`, false},
		{429, `{"error":{"message":"Invalid API key"}}`, false},
		{503, `Invalid API key`, false},
	} {
		if got := keyRefused(c.status, []byte(c.body)); got != c.want {
			t.Errorf("keyRefused(%d, %s) = %v", c.status, c.body, got)
		}
	}
}

func TestClipKeepsTheStart(t *testing.T) {
	if got := clip("malformed response", 9); got != "malformed…" {
		t.Fatal(got)
	}
}
