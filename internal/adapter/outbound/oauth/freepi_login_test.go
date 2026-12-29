package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

func TestFreepiDeviceFlow(t *testing.T) {
	polls, consent := 0, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		reply := func(status int, v any) { w.WriteHeader(status); _ = json.NewEncoder(w).Encode(v) }
		switch r.URL.Path {
		case "/auth/github/device":
			reply(200, map[string]any{"session_id": "S1", "user_code": "AB-12", "verification_uri": "https://github.com/login/device", "interval": 5, "expires_in": 900, "poll_secret": "PS"})
		case "/auth/consent":
			consent, _ = in["consent_version"].(string)
			w.WriteHeader(204)
		case "/auth/token":
			if in["session_id"] != "S1" || in["poll_secret"] != "PS" {
				t.Errorf("poll body: %v", in)
			}
			switch polls++; polls {
			case 1:
				reply(200, map[string]any{"status": "pending"})
			case 2:
				reply(200, map[string]any{"status": "pending", "retry_after": 10})
			case 3:
				reply(403, map[string]any{"code": "denied", "message": "no"})
			default:
				reply(200, map[string]any{"token": "eyJ.T"})
			}
		case "/me":
			if r.Header.Get("Authorization") != "Bearer eyJ.T" {
				t.Errorf("me auth: %q", r.Header.Get("Authorization"))
			}
			reply(200, map[string]any{"handle": "budi", "email": "budi@contoh.dev"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := builtinOAuthByID["freepi"]
	b := old
	b.apiBaseUrl = srv.URL
	builtinOAuthByID["freepi"] = b
	defer func() { builtinOAuthByID["freepi"] = old }()

	c := New()
	c.HTTP = srv.Client()
	p := catalog.Provider{ID: "freepi"}
	d, err := c.StartDevice(context.Background(), p)
	if err != nil || d.UserCode != "AB-12" || d.VerificationURI != "https://github.com/login/device" || consent != freepiConsentVersion {
		t.Fatalf("start: %+v consent=%q err=%v", d, consent, err)
	}
	poll := func() (port.OAuthLogin, error) {
		return c.PollDevice(context.Background(), p, d.DeviceCode, d.Internal)
	}
	if _, err := poll(); !errors.Is(err, port.ErrAuthorizationPending) {
		t.Fatalf("pending: %v", err)
	}
	_, err = poll()
	var slow port.SlowDownError
	if !errors.Is(err, port.ErrSlowDown) || !errors.As(err, &slow) || slow.RetryAfter != 10*time.Second {
		t.Fatalf("slow down: %v (advertised %v)", err, slow.RetryAfter)
	}
	if _, err := poll(); err == nil || errors.Is(err, port.ErrAuthorizationPending) {
		t.Fatalf("denied: %v", err)
	}
	l, err := poll()
	if err != nil || l.AccessToken != "eyJ.T" || l.Email != "budi@contoh.dev" || l.DisplayName != "budi" {
		t.Fatalf("login: %+v %v", l, err)
	}
}
