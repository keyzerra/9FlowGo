package selfupdate

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func serve(t *testing.T, version string, bin []byte, sum string, sig []byte) string {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bin" {
			w.Write(bin)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"version": version, "assets": map[string]any{
			"test-plat": map[string]string{"url": srv.URL + "/bin", "sha256": sum, "signature": base64.StdEncoding.EncodeToString(sig)},
		}})
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/manifest.json"
}

func setup(t *testing.T) (string, *Updater) {
	exe := filepath.Join(t.TempDir(), "router")
	os.WriteFile(exe, []byte("old"), 0o755)
	return exe, &Updater{Executable: exe, Platform: "test-plat", AllowHTTPLoopback: true}
}

func TestApplyVerifiesAndReplaces(t *testing.T) {
	bin := []byte("new binary")
	s := sha256.Sum256(bin)
	sum := hex.EncodeToString(s[:])
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	sig := ed25519.Sign(priv, bin)
	ctx := context.Background()
	nop := func(string) {}

	exe, u := setup(t)
	u.ManifestURL = serve(t, "v1.2.0", bin, sum, nil)
	if v, err := u.Apply(ctx, "1.1.0", nop); err != nil || v != "v1.2.0" {
		t.Fatalf("%q %v", v, err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new binary" {
		t.Fatal("binary not replaced")
	}
	if st, _ := os.Stat(exe); runtime.GOOS != "windows" && st.Mode().Perm()&0o100 == 0 {
		t.Fatal("must stay executable")
	}

	cases := map[string]struct {
		version, sum string
		sig          []byte
		key          ed25519.PublicKey
		current      string
		wantErr      bool
	}{
		"not newer":    {"1.1.0", sum, nil, nil, "1.1.0", false},
		"bad checksum": {"2.0.0", hex.EncodeToString(make([]byte, 32)), nil, nil, "1.0.0", true},
		"no checksum":  {"2.0.0", "", nil, nil, "1.0.0", true},
		"unsigned":     {"2.0.0", sum, nil, pub, "1.0.0", true},
		"wrong sig":    {"2.0.0", sum, ed25519.Sign(priv, []byte("other")), pub, "1.0.0", true},
		"good sig":     {"2.0.0", sum, sig, pub, "1.0.0", false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			exe, u := setup(t)
			u.PublicKey = tc.key
			u.ManifestURL = serve(t, tc.version, bin, tc.sum, tc.sig)
			v, err := u.Apply(ctx, tc.current, nop)
			got, _ := os.ReadFile(exe)
			if tc.wantErr {
				if err == nil || string(got) != "old" {
					t.Fatalf("must refuse and keep the old binary: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if (v == "") != (string(got) == "old") {
				t.Fatalf("v=%q file=%q", v, got)
			}
		})
	}

	_, u = setup(t)
	u.AllowHTTPLoopback = false
	u.ManifestURL = serve(t, "9.0.0", bin, sum, nil)
	if _, err := u.Apply(ctx, "1.0.0", nop); err == nil {
		t.Fatal("plain http manifest must be refused")
	}
	if _, err := ParsePublicKey(base64.StdEncoding.EncodeToString(pub)); err != nil {
		t.Fatal(err)
	}
}

func TestApplyReportsDownloadProgress(t *testing.T) {
	bin := make([]byte, 1<<20)
	s := sha256.Sum256(bin)
	_, u := setup(t)
	u.ManifestURL = serve(t, "1.2.0", bin, hex.EncodeToString(s[:]), nil)
	u.HTTP = &http.Client{Transport: withLength{}} // httptest leaves the length out of a large answer
	var said []string
	if _, err := u.Apply(context.Background(), "1.1.0", func(m string) { said = append(said, m) }); err != nil {
		t.Fatal(err)
	}
	if n := len(said); n < 6 || n > 26 || !slices.Contains(said, "Downloading 1.2.0… 100%") {
		t.Errorf("progress = %q", said)
	}
}

type withLength struct{}

func (withLength) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil && r.URL.Path == "/bin" {
		resp.ContentLength = 1 << 20
	}
	return resp, err
}

// The compressed copy is preferred, but never trusted and never needed.
func TestApplyCompressed(t *testing.T) {
	bin := []byte("new binary")
	s := sha256.Sum256(bin)
	pack := func(b []byte) []byte {
		var out bytes.Buffer
		w := gzip.NewWriter(&out)
		w.Write(b)
		w.Close()
		return out.Bytes()
	}
	good := pack(bin)
	for name, c := range map[string]struct {
		packed []byte // nil: not there
		full   []byte
		asked  []string
		ok     bool
	}{
		"works":          {good, bin, []string{"/gz"}, true},
		"missing":        {nil, bin, []string{"/gz", "/bin"}, true},
		"not gzip":       {[]byte("oops"), bin, []string{"/gz", "/bin"}, true},
		"cut short":      {good[:len(good)-6], bin, []string{"/gz", "/bin"}, true},
		"other content":  {pack([]byte("evil")), bin, []string{"/gz", "/bin"}, true},
		"too large":      {pack(make([]byte, 1<<20)), bin, []string{"/gz", "/bin"}, true},
		"both are wrong": {pack([]byte("evil")), []byte("evil"), []string{"/gz", "/bin"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			var asked []string
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/gz":
					asked = append(asked, r.URL.Path)
					if c.packed == nil {
						http.NotFound(w, r)
						return
					}
					w.Write(c.packed)
				case "/bin":
					asked = append(asked, r.URL.Path)
					w.Write(c.full)
				default:
					json.NewEncoder(w).Encode(map[string]any{"version": "2.0.0", "assets": map[string]any{
						"test-plat": map[string]string{"url": srv.URL + "/bin", "gzip": srv.URL + "/gz", "sha256": hex.EncodeToString(s[:])}}})
				}
			}))
			defer srv.Close()
			exe, u := setup(t)
			u.ManifestURL, u.MaxSize = srv.URL, 1<<16
			_, err := u.Apply(context.Background(), "1.0.0", func(string) {})
			want := map[bool]string{true: "new binary", false: "old"}[c.ok]
			if got, _ := os.ReadFile(exe); (err == nil) != c.ok || string(got) != want || !slices.Equal(asked, c.asked) {
				t.Fatalf("%v, file %q, asked for %v", err, got, asked)
			}
		})
	}
}
