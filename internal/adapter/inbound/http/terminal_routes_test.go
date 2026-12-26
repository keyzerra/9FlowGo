//go:build !windows

package http_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestTerminal(t *testing.T) {
	h := newHarness(t)
	t.Cleanup(h.app.Terminal.CloseAll)
	resp, b := h.do("POST", "/api/terminal", admin, map[string]any{"cols": 80, "rows": 24})
	var info struct{ ID string }
	if json.Unmarshal(b, &info); resp.StatusCode != http.StatusCreated || info.ID == "" {
		t.Fatalf("open = %d %s", resp.StatusCode, b)
	}
	path := "/api/terminal/" + info.ID
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dial := func(hdr map[string]string) (*websocket.Conn, int) {
		o := &websocket.DialOptions{HTTPHeader: http.Header{}}
		for k, v := range hdr {
			o.HTTPHeader.Set(k, v)
		}
		c, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(h.srv.URL, "http")+path+"/ws", o)
		if err != nil && resp == nil {
			t.Fatal(err)
		}
		return c, resp.StatusCode
	}
	bearer := "Bearer " + admin
	for name, tc := range map[string]struct {
		hdr  map[string]string
		want int
	}{
		"signed out":           {nil, 401},
		"another site":         {map[string]string{"Authorization": bearer, "Origin": "https://evil.example"}, 403},
		"another port":         {map[string]string{"Authorization": bearer, "Origin": "http://127.0.0.1:1"}, 403},
		"proxy, signed out":    {map[string]string{"X-Forwarded-For": "203.0.113.9"}, 401},
		"proxy, another site":  {map[string]string{"Authorization": bearer, "X-Forwarded-Host": "router.example.com", "Origin": "https://evil.example"}, 403},
		"tunnel, signed out":   {map[string]string{"Cf-Connecting-Ip": "203.0.113.9"}, 401},
		"tunnel, another site": {map[string]string{"Authorization": bearer, "Cf-Connecting-Ip": "203.0.113.9", "Origin": "https://evil.example"}, 403},
	} {
		if _, got := dial(tc.hdr); got != tc.want {
			t.Errorf("%s = %d, want %d", name, got, tc.want)
		}
	}

	c, _ := dial(map[string]string{"Authorization": bearer, "Origin": h.srv.URL})
	if c == nil {
		t.Fatal("no connection")
	}
	defer c.CloseNow()
	if _, b, _ := c.Read(ctx); string(b) != `{"cols":80,"rows":24,"type":"size"}` {
		t.Errorf("first message %s", b)
	}
	// Wait for the prompt: while it starts, the shell reads the window size and sets
	// it again, which can undo a resize in between.
	var out, texts string
	for !strings.ContainsAny(out, "$#%") {
		kind, b, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("no prompt: %v after %q", err, out)
		}
		if kind == websocket.MessageBinary {
			out += string(b)
		} else {
			texts += string(b)
		}
	}
	_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"resize","cols":91,"rows":17}`))
	_ = c.Write(ctx, websocket.MessageBinary, []byte("stty size; exit 4\n"))
	for {
		kind, b, err := c.Read(ctx)
		if err != nil {
			break
		}
		if kind == websocket.MessageBinary {
			out += string(b)
		} else {
			texts += string(b)
		}
	}
	if !strings.Contains(out, "17 91") || texts != `{"type":"live"}{"code":4,"type":"exit"}` {
		t.Errorf("output %q, events %s", out, texts)
	}
	if resp, _ := h.do("DELETE", path, admin, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("closing an ended shell = %d", resp.StatusCode)
	}
}

// A signed-in user reaches the terminal from any network, but not through a
// tunnel that may not open the dashboard.
func TestTerminalFromOtherNetworks(t *testing.T) {
	h := newHarness(t)
	t.Cleanup(h.app.Terminal.CloseAll)
	call := func(peer, token string, hdr map[string]string) int {
		r := httptest.NewRequest("GET", "/api/terminal", nil)
		r.RemoteAddr = peer
		r.Header.Set("Authorization", "Bearer "+token)
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.app.Handler().ServeHTTP(w, r)
		return w.Code
	}
	cf := map[string]string{"Cf-Connecting-Ip": "203.0.113.9", "X-Forwarded-For": "203.0.113.9"}
	h.mustAdmin("PATCH", "/api/settings", map[string]any{"tunnelDashboardAccess": true}, 200)
	for name, tc := range map[string]struct {
		peer string
		hdr  map[string]string
	}{"tunnel": {"127.0.0.1:5000", cf}, "network device": {"192.168.1.7:5000", nil},
		"reverse proxy": {"127.0.0.1:5000", map[string]string{"X-Forwarded-For": "203.0.113.9"}}} {
		if got := call(tc.peer, admin, tc.hdr); got != 200 {
			t.Errorf("%s = %d", name, got)
		}
		if got := call(tc.peer, "wrong", tc.hdr); got != 401 {
			t.Errorf("%s, signed out = %d", name, got)
		}
	}
	info, err := h.app.Terminal.Open(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// The browser's page is on the public host: a tunnel passes it on as Host,
	// some reverse proxies only as X-Forwarded-Host.
	for name, o := range map[string]*websocket.DialOptions{
		"tunnel": {Host: "tun.example.com", HTTPHeader: http.Header{"Cf-Connecting-Ip": {"203.0.113.9"}}},
		"proxy":  {HTTPHeader: http.Header{"X-Forwarded-Host": {"tun.example.com"}}},
	} {
		o.HTTPHeader.Set("Authorization", "Bearer "+admin)
		o.HTTPHeader.Set("Origin", "https://tun.example.com")
		c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(h.srv.URL, "http")+"/api/terminal/"+info.ID+"/ws", o)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		c.CloseNow()
	}
	h.mustAdmin("PATCH", "/api/settings", map[string]any{"tunnelDashboardAccess": false}, 200)
	if got := call("127.0.0.1:5000", admin, cf); got != 403 {
		t.Errorf("tunnel without dashboard access = %d", got)
	}
}

// Turning the login off must not open a shell to everyone on the machine.
func TestTerminalNeedsSessionWithLoginOff(t *testing.T) {
	h := newHarness(t)
	if resp, b := h.do("PATCH", "/api/settings", admin, map[string]any{"requireLogin": false}); resp.StatusCode != 200 {
		t.Fatalf("settings = %d %s", resp.StatusCode, b)
	}
	if resp, _ := h.do("GET", "/api/combos", "", nil); resp.StatusCode != 200 {
		t.Fatalf("login is still on: %d", resp.StatusCode)
	}
	for _, m := range []string{"GET", "POST"} {
		if resp, _ := h.do(m, "/api/terminal", "", map[string]any{}); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s without a session = %d", m, resp.StatusCode)
		}
	}
}
