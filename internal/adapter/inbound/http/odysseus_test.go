package http_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	adapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/odysseus"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/clock"
	"github.com/keyzerra/9FlowGo/internal/application/odysseus"
)

// fakeOdysseus answers like routes/model_routes.py and routes/auth_routes.py.
type fakeOdysseus struct {
	authOff, totp, member, blind bool

	session   string
	endpoints []map[string]any
	defaults  map[string]any
	keys      map[string]string
}

func (f *fakeOdysseus) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	send := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	ck, _ := r.Cookie("odysseus_session")
	in := f.authOff || ck != nil && f.session != "" && ck.Value == f.session
	switch r.URL.Path {
	case "/api/auth/status":
		send(200, map[string]any{"configured": true, "authenticated": in, "signup_enabled": false})
		return
	case "/api/auth/login":
		var b struct{ Username, Password, Totp_code string }
		_ = json.NewDecoder(r.Body).Decode(&b)
		switch {
		case b.Username != "admin" || b.Password != "correct horse":
			send(401, map[string]any{"detail": "Invalid credentials"})
		case f.totp && b.Totp_code == "":
			send(200, map[string]any{"ok": false, "requires_totp": true})
		default:
			f.session = "session-1"
			http.SetCookie(w, &http.Cookie{Name: "odysseus_session", Value: f.session})
			send(200, map[string]any{"ok": true})
		}
		return
	case "/api/auth/logout":
		f.session = ""
		send(200, map[string]any{"ok": true})
		return
	}
	if !in {
		send(401, map[string]any{"detail": "Not authenticated"})
		return
	}
	if f.member {
		send(403, map[string]any{"detail": "Admin only"})
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/model-endpoints/")
	switch {
	case r.URL.Path == "/api/auth/settings" && r.Method == "GET":
		send(200, f.defaults)
	case r.URL.Path == "/api/auth/settings":
		_ = json.NewDecoder(r.Body).Decode(&f.defaults)
		send(200, f.defaults)
	case id == "test":
		if f.blind {
			send(200, map[string]any{"models": []string{}, "ping_error": "refused"})
			return
		}
		send(200, map[string]any{"models": []string{"cc/a", "cc/b"}, "ping_error": nil})
	case r.URL.Path == "/api/model-endpoints" && r.Method == "GET":
		send(200, f.endpoints)
	case r.URL.Path == "/api/model-endpoints":
		f.endpoints = append(f.endpoints, map[string]any{"id": "new", "name": r.FormValue("name"), "base_url": strings.Replace(r.FormValue("base_url"), "127.0.0.1", "host.docker.internal", 1), "is_enabled": true})
		f.keys["new"] = r.FormValue("api_key")
		send(200, map[string]any{"id": "new"})
	case strings.HasSuffix(id, "/models"):
		send(200, []any{})
	default:
		for i, e := range f.endpoints {
			if e["id"] != id {
				continue
			}
			if r.Method == "DELETE" {
				f.endpoints = append(f.endpoints[:i:i], f.endpoints[i+1:]...)
				f.defaults = map[string]any{}
			} else {
				var b map[string]any
				_ = json.NewDecoder(r.Body).Decode(&b)
				if u, ok := b["base_url"]; ok {
					e["base_url"] = u
				}
				f.keys[id], _ = b["api_key"].(string)
			}
			send(200, e)
			return
		}
		send(404, map[string]any{"detail": "Endpoint not found"})
	}
}

func TestOdysseusCard(t *testing.T) {
	newFake := func() *fakeOdysseus {
		return &fakeOdysseus{keys: map[string]string{}, defaults: map[string]any{"default_endpoint_id": "old", "default_model": "llama"},
			endpoints: []map[string]any{{"id": "old", "name": "Ollama", "base_url": "http://localhost:11434/v1", "is_enabled": true}}}
	}
	setup := func(t *testing.T, f *fakeOdysseus) (call func(method, path, body string) (int, map[string]any), url, file string) {
		up := httptest.NewServer(f)
		t.Cleanup(up.Close)
		file = filepath.Join(t.TempDir(), "odysseus-session")
		h := newHarness(t)
		h.app.Odysseus = &odysseus.Service{Remote: adapter.New(), Clock: clock.System{}, Store: adapter.FileStore{Path: file, Secret: []byte("s")}}
		srv := httptest.NewServer(h.app.Handler())
		t.Cleanup(srv.Close)
		return func(method, path, body string) (int, map[string]any) {
			t.Helper()
			req, _ := http.NewRequest(method, srv.URL+"/api/cli-tools/odysseus-"+path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+admin)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var out map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&out)
			return resp.StatusCode, out
		}, up.URL, file
	}
	login := func(url, password, code string) string {
		b, _ := json.Marshal(map[string]string{"url": url, "username": "admin", "password": password, "code": code})
		return string(b)
	}
	const apply = `{"baseUrl":"http://127.0.0.1:20128/v1","apiKey":"sk-1","model":"cc/a"}`

	t.Run("connect, apply, apply again, reset", func(t *testing.T) {
		f := newFake()
		call, url, file := setup(t, f)
		if code, out := call("POST", "settings", apply); code != 409 || out["needsSignIn"] != true {
			t.Fatalf("apply before connect: %d %v", code, out)
		}
		if code, _ := call("POST", "connection", login(url, "wrong", "")); code != 400 {
			t.Fatalf("wrong password: %d", code)
		}
		if code, out := call("POST", "connection", login(url, "correct horse", "")); code != 200 || out["connected"] != true || out["has9Router"] != false {
			t.Fatalf("connect: %d %v", code, out)
		}
		raw, _ := os.ReadFile(file)
		if fi, _ := os.Stat(file); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 || strings.Contains(string(raw), "session-1") || strings.Contains(string(raw), "correct horse") {
			t.Fatal("the session file is readable")
		}
		if code, out := call("POST", "settings", apply); code != 200 || out["has9Router"] != true || out["activeModel"] != "cc/a" {
			t.Fatalf("apply: %d %v", code, out)
		}
		if code, _ := call("POST", "settings", strings.NewReplacer("sk-1", "sk-2", "cc/a", "cc/b").Replace(apply)); code != 200 || len(f.endpoints) != 2 || f.keys["new"] != "sk-2" {
			t.Fatalf("apply again: %d %v %v", code, f.endpoints, f.keys)
		}
		if got := f.endpoints[1]["base_url"]; got != "http://host.docker.internal:20128/v1" {
			t.Fatalf("Docker's name for this computer was replaced: %v", got)
		}
		if code, out := call("DELETE", "settings", ""); code != 200 || out["has9Router"] != false || len(f.endpoints) != 1 || f.defaults["default_model"] != "llama" {
			t.Fatalf("reset: %d %v %v", code, out, f.defaults)
		}
		f.session = "other" // expired
		if _, out := call("GET", "settings", ""); out["connected"] != false || out["running"] != true {
			t.Fatalf("expired: %v", out)
		}
	})
	t.Run("an address Odysseus cannot reach changes nothing", func(t *testing.T) {
		f := newFake()
		f.blind = true
		call, url, _ := setup(t, f)
		call("POST", "connection", login(url, "correct horse", ""))
		if code, out := call("POST", "settings", apply); code != 400 || !strings.Contains(out["error"].(string), "Docker") {
			t.Fatalf("%d %v", code, out)
		}
		if len(f.endpoints) != 1 || f.defaults["default_model"] != "llama" {
			t.Fatal("something changed")
		}
	})
	t.Run("two-factor code", func(t *testing.T) {
		f := newFake()
		f.totp = true
		call, url, _ := setup(t, f)
		if code, out := call("POST", "connection", login(url, "correct horse", "")); code != 409 || out["needsCode"] != true {
			t.Fatalf("%d %v", code, out)
		}
		if code, _ := call("POST", "connection", login(url, "correct horse", "123456")); code != 200 {
			t.Fatal(code)
		}
	})
	t.Run("an account that is not an admin", func(t *testing.T) {
		f := newFake()
		f.member = true
		call, url, file := setup(t, f)
		if code, _ := call("POST", "connection", login(url, "correct horse", "")); code != 409 || f.session != "" {
			t.Fatalf("%d, session left open: %q", code, f.session)
		}
		if _, err := os.Stat(file); err == nil {
			t.Fatal("a session was kept")
		}
	})
	t.Run("login turned off in Odysseus", func(t *testing.T) {
		f := newFake()
		f.authOff = true
		call, url, _ := setup(t, f)
		if code, out := call("POST", "connection", `{"url":"`+url+`"}`); code != 200 || out["connected"] != true {
			t.Fatalf("%d %v", code, out)
		}
	})
	t.Run("something else at the address", func(t *testing.T) {
		call, _, _ := setup(t, newFake())
		other := httptest.NewServer(http.NotFoundHandler())
		defer other.Close()
		if code, _ := call("POST", "connection", login(other.URL, "correct horse", "")); code != 502 {
			t.Fatal(code)
		}
	})
}
