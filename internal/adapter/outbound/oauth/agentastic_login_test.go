package oauth

import (
	"strings"
	"testing"
)

func TestAgentasticAuthCode(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		// The page hands the terminal a code of its own; only the last part
		// is what the token endpoint accepts.
		{"agentastic:state43chars_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx:uuid-1234", "uuid-1234"},
		{"uuid-1234", "uuid-1234"},
		// A callback URL carries the code as a query parameter.
		{"http://127.0.0.1:51234/callback?state=abc&code=uuid-5678", "uuid-5678"},
		{"", ""},
	} {
		if got := agentasticAuthCode(tc.in); got != tc.want {
			t.Errorf("agentasticAuthCode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestAgentasticAuthorizeURL(t *testing.T) {
	u := agentasticAuthorizeURL("https://www.agentastic.com/signup",
		"http://127.0.0.1:51234/callback", "state-1", "challenge-1")
	if u == "" {
		t.Fatal("no URL built")
	}
	for _, want := range []string{"agentastic.com/signup", "agent_callback=", "agent_challenge=challenge-1", "agent_flow=3"} {
		if !strings.Contains(u, want) {
			t.Errorf("%q is missing from %q", want, u)
		}
	}
	// The callback is encoded whole, so its own state arrives percent-encoded.
	if !strings.Contains(u, "state%3Dstate-1") {
		t.Errorf("the state did not ride along in the callback: %q", u)
	}
}
