package gateway

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

func TestNoImagePlanTrustsTheTokenFirst(t *testing.T) {
	token := func(plan string) string {
		return "h." + base64.RawURLEncoding.EncodeToString([]byte(`{"https://api.openai.com/auth":{"chatgpt_plan_type":"`+plan+`"}}`)) + ".s"
	}
	for _, c := range []struct {
		token, stored string
		refused       bool
	}{{token("free"), "plus", true}, {token("plus"), "free", false}, {"opaque", "free", true}, {"opaque", "", false}} {
		got := noImagePlan(&connection.Connection{AccessToken: c.token, Options: map[string]string{"chatgptPlanType": c.stored}})
		if (got != "") != c.refused {
			t.Errorf("token %.20s stored %q: %q", c.token, c.stored, got)
		}
	}
}

func TestCheckPublicURL(t *testing.T) {
	for raw, want := range map[string]string{"": "Missing required field: url", "nope": "Invalid URL format",
		"http://localhost./x": "Blocked URL: internal host", "http://a.internal": "Blocked URL: internal host",
		"http://169.254.169.254/latest": "Blocked URL: internal host", "http://[::ffff:7f00:1]/": "Blocked URL: internal host",
		"http://[64:ff9b::7f00:1]/": "Blocked URL: internal host", "http://[::1]/": "Blocked URL: internal host",
		"https://8.8.8.8/": "", "https://[2606:4700::1]/": ""} {
		err := CheckPublicURL(context.Background(), raw)
		var ge *Error
		switch {
		case want == "" && err != nil:
			t.Errorf("%s refused: %v", raw, err)
		case want != "" && (!errors.As(err, &ge) || ge.Message != want):
			t.Errorf("%s: %v, want %q", raw, err, want)
		}
	}
}
