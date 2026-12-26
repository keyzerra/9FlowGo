package oauth

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAntigravityExchangeOutcomes(t *testing.T) {
	antigravityPollEvery = time.Millisecond
	const user = `{"id":"123","email":"a@b.co","verified_email":true}`
	for name, c := range map[string]struct {
		user, load, onboard, op string
		project, err            string
	}{
		"paid":        {user: user, load: `{"cloudaicompanionProject":"my-project-1","paidTier":{"id":"g1-pro"}}`, project: "my-project-1"},
		"free":        {user: user, load: `{"cloudaicompanionProject":{"id":"projects/my-project-1"},"currentTier":{"id":"free-tier"}}`, project: "my-project-1"},
		"onboard":     {user: user, load: `{"allowedTiers":[{"id":"free-tier","isDefault":true}]}`, onboard: `{"name":"operations/x1","done":false}`, op: `{"done":true,"response":{"cloudaicompanionProject":{"id":"new-project-9"}}}`, project: "new-project-9"},
		"unverified":  {user: `{"id":"123","email":"a@b.co","verified_email":false}`, err: "verified Google account"},
		"ineligible":  {user: user, load: `{"currentTier":{"id":"free-tier"},"ineligibleTiers":[{"tierId":"free-tier","reasonCode":"RESTRICTED_AGE"}]}`, err: "did not confirm Antigravity access"},
		"local":       {user: user, load: `{"cloudaicompanionProject":"default-cli-project"}`, err: "valid Google Cloud project"},
		"bad op name": {user: user, load: `{"currentTier":{"id":"free-tier"}}`, onboard: `{"name":"../../evil","done":false}`, err: "valid Google Cloud project"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/token":
					if r.Header.Get("Authorization") != "" || r.FormValue("code_verifier") != "v" {
						t.Errorf("token request %v %v", r.Header, r.Form)
					}
					io.WriteString(w, `{"access_token":"at","refresh_token":"rt","expires_in":3599,"scope":"x https://www.googleapis.com/auth/aicode"}`)
				case r.URL.Path == "/user":
					io.WriteString(w, c.user)
				case strings.HasSuffix(r.URL.Path, ":loadCodeAssist"):
					io.WriteString(w, c.load)
				case strings.HasSuffix(r.URL.Path, ":onboardUser"):
					io.WriteString(w, c.onboard)
				case r.URL.Path == "/v1internal/operations/x1":
					io.WriteString(w, c.op)
				default:
					t.Errorf("unexpected %s", r.URL)
				}
			}))
			defer srv.Close()
			b := builtinOAuth{tokenUrl: srv.URL + "/token", userInfoUrl: srv.URL + "/user", apiVersion: "v1internal",
				loadCodeAssistEndpoint: srv.URL + "/v1internal:loadCodeAssist", onboardUserEndpoint: srv.URL + "/v1internal:onboardUser"}
			cl := &Client{HTTP: srv.Client(), Now: time.Now}
			l, err := cl.antigravityExchange(context.Background(), b, "code", "http://localhost/cb", "v")
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if err != nil || l.ProjectID != c.project || l.Email != "a@b.co" || l.PSD["aicodeScopeGranted"] != true || l.ExpiresAt == nil {
				t.Fatalf("%+v %v", l, err)
			}
		})
	}
}
