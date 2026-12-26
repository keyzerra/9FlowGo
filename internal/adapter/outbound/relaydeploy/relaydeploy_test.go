package relaydeploy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

const secret = "0123456789abcdef0123456789abcdef-test"

func TestSourceEmbedsSecretSafely(t *testing.T) {
	for _, p := range []string{"vercel", "cloudflare", "deno", "netlify", "relay"} {
		src, err := Source(p, secret)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(src, `const SECRET = "`+secret+`";`) || strings.Contains(src, "__SECRET__") {
			t.Fatalf("%s: secret not embedded", p)
		}
	}
	if _, err := Source("vercel", "short"); err == nil {
		t.Fatal("short secret accepted")
	}
	src, _ := Source("relay", strings.Repeat("a", 32)+`"; evil(); "`)
	if strings.Contains(src, `"; evil(); "`) {
		t.Fatal("secret must be a JSON-escaped literal")
	}
}

// TestWorkerInNode runs the real worker source under Node and checks the
// auth, target validation and forwarding behaviour end to end.
func TestWorkerInNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	var mu sync.Mutex
	var seen http.Header
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = r.Header.Clone()
		mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Up", "1")
		_, _ = w.Write([]byte(r.Method + " " + r.URL.RequestURI() + " " + string(b)))
	}))
	defer up.Close()

	src, _ := Source("relay", secret)
	dir := t.TempDir()
	worker := filepath.Join(dir, "worker.mjs")
	os.WriteFile(worker, []byte(src), 0o600)
	cmd := exec.Command(node, "testdata/serve.mjs", worker)
	cmd.Env = append(os.Environ(), "NODE_TLS_REJECT_UNAUTHORIZED=0", "NODE_NO_WARNINGS=1")
	out, _ := cmd.StdoutPipe()
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	sc := bufio.NewScanner(out)
	port := ""
	deadline := time.Now().Add(10 * time.Second)
	for port == "" && time.Now().Before(deadline) && sc.Scan() {
		if after, ok := strings.CutPrefix(sc.Text(), "PORT "); ok {
			port = after
		}
	}
	if port == "" {
		t.Fatal("worker did not start")
	}
	relay := "http://127.0.0.1:" + port
	send := func(hdr map[string]string, body string) (*http.Response, string) {
		req, _ := http.NewRequest("POST", relay, strings.NewReader(body))
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b)
	}
	good := map[string]string{"X-Relay-Target": up.URL, "X-Relay-Path": "/v1/chat?x=1", "X-Relay-Auth": secret, "Authorization": "Bearer up-key",
		"X-Forwarded-For": "203.0.113.9", "Cf-Connecting-Ip": "203.0.113.9"}
	resp, body := send(good, "hello")
	if resp.StatusCode != 200 || body != "POST /v1/chat?x=1 hello" || resp.Header.Get("X-Up") != "1" {
		t.Fatalf("forward: %d %q", resp.StatusCode, body)
	}
	mu.Lock()
	if seen.Get("X-Relay-Auth") != "" || seen.Get("X-Relay-Target") != "" || seen.Get("X-Forwarded-For") != "" || seen.Get("Cf-Connecting-Ip") != "" || seen.Get("Authorization") != "Bearer up-key" {
		t.Fatalf("upstream headers: %v", seen)
	}
	mu.Unlock()
	for name, hdr := range map[string]map[string]string{
		"no secret":    {"X-Relay-Target": up.URL, "X-Relay-Path": "/"},
		"wrong secret": {"X-Relay-Target": up.URL, "X-Relay-Path": "/", "X-Relay-Auth": strings.Repeat("x", len(secret))},
		"ftp target":   {"X-Relay-Target": strings.Replace(up.URL, "https", "ftp", 1), "X-Relay-Path": "/", "X-Relay-Auth": secret},
		"bad path":     {"X-Relay-Target": up.URL, "X-Relay-Path": "//evil.com/", "X-Relay-Auth": secret},
		"target path":  {"X-Relay-Target": up.URL + "/x@evil.com", "X-Relay-Path": "/", "X-Relay-Auth": secret},
	} {
		resp, _ := send(hdr, "")
		if resp.StatusCode < 400 || resp.Header.Get("X-Relay-Error") == "" {
			t.Fatalf("%s: must be refused, got %d", name, resp.StatusCode)
		}
	}
}

type fakeAPI struct {
	t     *testing.T
	srv   *httptest.Server
	mu    sync.Mutex
	calls []string
}

func newFakeAPI(t *testing.T, h func(w http.ResponseWriter, r *http.Request, body []byte)) *fakeAPI {
	f := &fakeAPI{t: t}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		h(w, r, b)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func writeJSON(w http.ResponseWriter, v any) { json.NewEncoder(w).Encode(v) }

func TestDeployFlows(t *testing.T) {
	ctx := context.Background()
	fast := func(d *Deployer) *Deployer { d.PollInterval, d.PollTimeout = time.Millisecond, time.Second; return d }

	polls := 0
	vercel := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, b []byte) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/v13/deployments":
			if !strings.Contains(string(b), secret) || !strings.Contains(string(b), "api/relay.js") {
				t.Errorf("vercel body: %s", b)
			}
			writeJSON(w, map[string]string{"id": "dpl1", "projectId": "prj1"})
		case r.Method == "PATCH":
		case r.Method == "GET":
			polls++
			if polls < 2 {
				writeJSON(w, map[string]string{"readyState": "BUILDING"})
				return
			}
			writeJSON(w, map[string]string{"readyState": "READY", "url": "relay-x.vercel.app"})
		}
	})
	u, err := fast(&Deployer{VercelAPI: vercel.srv.URL}).Deploy(ctx, port.RelayDeployRequest{Platform: "vercel", Name: "relay-x", Secret: secret, Credentials: map[string]string{"token": "tok"}})
	if err != nil || u != "https://relay-x.vercel.app" {
		t.Fatalf("vercel: %q %v", u, err)
	}

	cf := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, b []byte) {
		switch {
		case r.Method == "PUT":
			if !strings.Contains(r.Header.Get("Content-Type"), "multipart/form-data") || !strings.Contains(string(b), `"main_module":"index.js"`) || !strings.Contains(string(b), secret) {
				t.Errorf("cloudflare upload: %s", b)
			}
		case r.Method == "GET":
			writeJSON(w, map[string]any{"result": map[string]string{"subdomain": "acme"}})
		}
	})
	u, err = fast(&Deployer{CloudflareAPI: cf.srv.URL}).Deploy(ctx, port.RelayDeployRequest{Platform: "cloudflare", Name: "relay-x", Secret: secret, Credentials: map[string]string{"token": "tok", "accountId": "acc"}})
	if err != nil || u != "https://relay-x.acme.workers.dev" {
		t.Fatalf("cloudflare: %q %v", u, err)
	}

	deno := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, b []byte) {
		switch {
		case r.URL.Path == "/apps":
			writeJSON(w, map[string]string{"id": "app1"})
		case strings.HasSuffix(r.URL.Path, "/deploy"):
			writeJSON(w, map[string]string{"id": "rev1", "status": "queued"})
		case strings.HasPrefix(r.URL.Path, "/revisions/"):
			writeJSON(w, map[string]string{"id": "rev1", "status": "succeeded"})
		}
	})
	u, err = fast(&Deployer{DenoAPI: deno.srv.URL}).Deploy(ctx, port.RelayDeployRequest{Platform: "deno", Name: "relay-x", Secret: secret, Credentials: map[string]string{"token": "tok", "orgDomain": "acme.deno.net"}})
	if err != nil || u != "https://relay-x.acme.deno.net" {
		t.Fatalf("deno: %q %v", u, err)
	}

	var uploaded []string
	netlify := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, b []byte) {
		switch {
		case r.URL.Path == "/sites":
			writeJSON(w, map[string]string{"id": "s1", "ssl_url": "https://relay-x.netlify.app"})
		case r.URL.Path == "/sites/s1/deploys":
			var req struct {
				Files     map[string]string `json:"files"`
				Functions map[string]string `json:"functions"`
			}
			json.Unmarshal(b, &req)
			writeJSON(w, map[string]any{"id": "d1", "required": []string{req.Files["/index.html"]}, "required_functions": []string{req.Functions["relay"]}})
		case r.Method == "PUT":
			uploaded = append(uploaded, r.URL.Path)
		case r.URL.Path == "/deploys/d1":
			writeJSON(w, map[string]string{"state": "ready"})
		}
	})
	u, err = fast(&Deployer{NetlifyAPI: netlify.srv.URL}).Deploy(ctx, port.RelayDeployRequest{Platform: "netlify", Name: "relay-x", Secret: secret, Credentials: map[string]string{"token": "tok"}})
	if err != nil || u != "https://relay-x.netlify.app/.netlify/functions/relay" || len(uploaded) != 2 {
		t.Fatalf("netlify: %q %v %v", u, err, uploaded)
	}

	// The platform's refusals keep their status and words.
	taken := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request, b []byte) {
		w.WriteHeader(map[string]int{"/apps": 409, "/sites": 422}[r.URL.Path])
	})
	for platform, d := range map[string]*Deployer{"deno": {DenoAPI: taken.srv.URL}, "netlify": {NetlifyAPI: taken.srv.URL}} {
		_, err := d.Deploy(ctx, port.RelayDeployRequest{Platform: platform, Name: "relay-x", Secret: secret, Credentials: map[string]string{"token": "tok", "orgDomain": "acme.deno.net"}})
		var re *port.RelayDeployError
		if !errors.As(err, &re) || re.Status != 409 || !strings.Contains(re.Message, `"relay-x"`) {
			t.Errorf("%s taken: %v", platform, err)
		}
	}

	// Errors never echo the token.
	_, err = (&Deployer{VercelAPI: vercel.srv.URL}).Deploy(ctx, port.RelayDeployRequest{Platform: "vercel", Name: "x", Secret: secret, Credentials: map[string]string{"token": "wrong-token-123"}})
	if err == nil || strings.Contains(err.Error(), "wrong-token-123") {
		t.Fatalf("bad token: %v", err)
	}
}
