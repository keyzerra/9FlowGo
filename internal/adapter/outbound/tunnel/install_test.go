package tunnel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"

	apptunnel "github.com/keyzerra/9FlowGo/internal/application/tunnel"
)

func fakeRelease(t *testing.T, binary []byte, digest string) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			json.NewEncoder(w).Encode(map[string]any{"tag_name": "2025.1.0", "assets": []any{
				map[string]string{"name": "cloudflared-linux-amd64", "browser_download_url": srv.URL + "/dl", "digest": digest},
			}})
		case "/dl":
			w.Write(binary)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCloudflaredInstallerVerifiesChecksum(t *testing.T) {
	bin := []byte("#!/bin/sh\necho cloudflared\n")
	sum := sha256.Sum256(bin)
	good := "sha256:" + hex.EncodeToString(sum[:])
	for name, tc := range map[string]struct {
		digest string
		ok     bool
	}{"good": {good, true}, "mismatch": {"sha256:" + strings.Repeat("0", 64), false}, "missing": {"", false}} {
		t.Run(name, func(t *testing.T) {
			srv := fakeRelease(t, bin, tc.digest)
			dir := t.TempDir()
			in := &CloudflaredInstaller{Dir: dir, ReleaseAPI: srv.URL + "/latest", GOOS: "linux", Arch: "amd64", AllowedHosts: []string{"127.0.0.1"}}
			res, err := in.Install(context.Background(), apptunnel.InstallOptions{}, func(string) {})
			_, statErr := os.Stat(in.Path())
			if tc.ok {
				if err != nil || res.Path != in.Path() || statErr != nil {
					t.Fatalf("install: %v %v", err, statErr)
				}
				if st, _ := os.Stat(in.Path()); runtime.GOOS != "windows" && st.Mode().Perm()&0o100 == 0 {
					t.Fatal("binary must be executable")
				}
				return
			}
			if err == nil || statErr == nil {
				t.Fatalf("unverified binary must be refused (err=%v)", err)
			}
		})
	}
}

type call struct {
	name  string
	args  []string
	stdin string
}

func TestTailscaleInstallerLinux(t *testing.T) {
	script := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("echo install\n")) }))
	defer script.Close()
	var mu sync.Mutex
	var calls []call
	run := func(ctx context.Context, name string, args []string, stdin string, line func(string)) error {
		mu.Lock()
		calls = append(calls, call{name, args, stdin})
		mu.Unlock()
		line("installing…")
		return nil
	}
	in := &TailscaleInstaller{GOOS: "linux", Run: run, ScriptURL: script.URL + "/install.sh", TempDir: t.TempDir(),
		LookPath: func(n string) (string, error) { return "/usr/bin/" + n, nil }, Driver: fakeLogin{}}
	var progress []string
	res, err := in.Install(context.Background(), apptunnel.InstallOptions{SudoPassword: "hunter2-secret", Hostname: "box"},
		func(m string) { progress = append(progress, m) })
	if err != nil || res.AuthURL != "https://login.tailscale.com/a/abc123" {
		t.Fatalf("install: %+v %v", res, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 1 || calls[0].name != "sudo" || calls[0].args[0] != "-S" || calls[0].stdin != "hunter2-secret\n" {
		t.Fatalf("calls: %+v", calls)
	}
	for _, c := range calls {
		if strings.Contains(strings.Join(c.args, " "), "hunter2") {
			t.Fatal("password must never be on the command line")
		}
	}
	for _, p := range progress {
		if strings.Contains(p, "hunter2") {
			t.Fatal("password must never be reported")
		}
	}
	if _, err := in.Install(context.Background(), apptunnel.InstallOptions{}, func(string) {}); err == nil {
		t.Fatal("linux install without a password must fail")
	}
	bad := &TailscaleInstaller{GOOS: "linux", ScriptURL: script.URL + "/x", TempDir: t.TempDir(),
		Run: func(ctx context.Context, name string, args []string, stdin string, line func(string)) error {
			line("Sorry, try again.")
			return errors.New("exit status 1")
		}}
	if _, err := bad.Install(context.Background(), apptunnel.InstallOptions{SudoPassword: "x"}, func(string) {}); err == nil || err.Error() != "Wrong sudo password" {
		t.Fatalf("wrong password: %v", err)
	}
}

func TestRegistryClient(t *testing.T) {
	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tunnel/register" {
			w.WriteHeader(404)
			return
		}
		json.NewDecoder(r.Body).Decode(&got)
	}))
	defer srv.Close()
	r := &RegistryClient{BaseURL: srv.URL}
	pub, err := r.Register(context.Background(), "abc12345", "https://x.trycloudflare.com")
	if err != nil || pub != "https://rabc12345.127.0.0.1" || got["shortId"] != "abc12345" || got["tunnelUrl"] != "https://x.trycloudflare.com" {
		t.Fatalf("%q %v %v", pub, err, got)
	}
}

type fakeLogin struct{}

func (fakeLogin) StartDaemon(_ context.Context, pw string) error {
	if pw != "hunter2-secret" {
		return errors.New("no password")
	}
	return nil
}
func (fakeLogin) Login(context.Context, string) (string, error) {
	return "https://login.tailscale.com/a/abc123", nil
}
