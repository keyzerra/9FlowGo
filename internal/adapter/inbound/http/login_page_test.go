package http_test

import (
	"net/http"
	"testing"

	httpadapter "github.com/keyzerra/9FlowGo/internal/adapter/inbound/http"
)

func TestLoginFromElsewhere(t *testing.T) {
	h := newHarness(t)
	a := newAuthClient(t, h.srv.URL)
	login := func(password string, hdr map[string]string) (int, map[string]any) {
		code, m, _ := a.do("POST", "/api/auth/login", map[string]any{"password": password}, hdr)
		return code, m
	}
	// The page tells the default password apart from a wrong one.
	if code, m := login("123456", map[string]string{"X-Forwarded-For": "203.0.113.5"}); code != 403 || m["mustChangePassword"] != true {
		t.Fatalf("default password from elsewhere: %d %v", code, m)
	}
	// A tunnel offers no login while it may not show the dashboard.
	h.mustAdmin("PATCH", "/api/settings", map[string]any{"tunnelDashboardAccess": false}, 200)
	if code, m := login("123456", map[string]string{"Cf-Connecting-Ip": "203.0.113.5"}); code != 403 || m["error"] != "Dashboard access via tunnel is disabled" {
		t.Fatalf("login over a closed tunnel: %d %v", code, m)
	}
	// Failures behind a proxy that names the client lock out only that client.
	for i := 0; i < 5; i++ {
		login("salah", map[string]string{"X-Real-Ip": "203.0.113.6"})
	}
	if code, m := login("123456", map[string]string{"X-Real-Ip": "203.0.113.6"}); code != 429 || m["resetHint"] == nil {
		t.Fatalf("lockout: %d %v", code, m)
	}
	if code, m := login("123456", nil); code != 200 {
		t.Fatalf("this machine was locked out too: %d %v", code, m)
	}
}

func TestClientIP(t *testing.T) {
	for _, c := range []struct{ peer, forwarded, real, want string }{
		{"127.0.0.1:1", "", "", "127.0.0.1"},
		{"127.0.0.1:1", "", "203.0.113.1", "203.0.113.1"},
		{"127.0.0.1:1", "1.1.1.1, 203.0.113.2", "9.9.9.9", "203.0.113.2"}, // what the proxy added, not the client
		{"198.51.100.1:1", "203.0.113.3", "203.0.113.3", "198.51.100.1"},
	} {
		r := &http.Request{RemoteAddr: c.peer, Header: http.Header{}}
		if c.forwarded != "" {
			r.Header.Set("X-Forwarded-For", c.forwarded)
		}
		if c.real != "" {
			r.Header.Set("X-Real-Ip", c.real)
		}
		if got := httpadapter.ClientIP(r); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
}
