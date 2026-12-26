package mitm

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/settings"
)

const jsPasswordVector = "070707070707070707070707:9af1738247387c9c49466a710ff65f43:b3bbad74d5"

// fakeUpstream records passthrough requests.
type fakeUpstream struct {
	req  *http.Request
	body string
}

func (f *fakeUpstream) RoundTrip(r *http.Request) (*http.Response, error) {
	b, _ := io.ReadAll(r.Body)
	f.req, f.body = r, string(b)
	return &http.Response{StatusCode: 207, Header: http.Header{"X-Up": {"1"}, "Connection": {"close"}, "Content-Encoding": {"gzip"}},
		Body: io.NopCloser(strings.NewReader("raw"))}, nil
}

func TestServer(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: "+string(b)+"\n\n")
	}))
	defer gateway.Close()
	dir := Dir(t.TempDir())
	s, err := newServer(dir, gateway.URL, "k")
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir.rootKey()); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("CA key mode %v", fi.Mode())
	}
	up := &fakeUpstream{}
	s.transport = up
	if err := dir.writeAliases(obj("antigravity", obj("gemini-3.8-flash-medium", "p/m"), "copilot", obj("gpt-5", "p/g"))); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(nil)
	srv.Config = s.httpServer()
	srv.TLS = srv.Config.TLSConfig
	srv.StartTLS()
	defer srv.Close()
	pool := x509.NewCertPool()
	ca, _ := os.ReadFile(dir.rootCert())
	pool.AppendCertsFromPEM(ca)

	do := func(host, path, body string, h map[string]string) (int, string, http.Header) {
		t.Helper()
		up.req = nil
		cl := &http.Client{Transport: &http.Transport{ForceAttemptHTTP2: true, DisableCompression: true, TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: host}}}
		req, _ := http.NewRequest("POST", srv.URL+path, strings.NewReader(body))
		req.Host = host
		for k, v := range h {
			req.Header.Set(k, v)
		}
		resp, err := cl.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.ProtoMajor != 1 {
			t.Errorf("protocol %s, want HTTP/1.1", resp.Proto)
		}
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b), resp.Header
	}
	const ag = "cloudcode-pa.googleapis.com"
	const gen = "/v1internal:streamGenerateContent?alt=sse"

	if _, b, _ := do(ag, gen, `{"model":"gemini-default","request":{}}`, nil); b != "data: {\"model\":\"p/m\",\"request\":{}}\n\n" || up.req != nil {
		t.Errorf("mapped request: %q", b)
	}
	if _, b, _ := do("api.individual.githubcopilot.com", "/chat/completions", `{"model":"gpt-5"}`, nil); !strings.Contains(b, `"p/g"`) {
		t.Errorf("copilot: %q", b)
	}
	if code, _, _ := do("api2.cursor.sh", "/RunSSE", "x", nil); code != 501 {
		t.Errorf("cursor status %d", code)
	}
	if _, b, _ := do(ag, healthPath, "", nil); !strings.HasPrefix(b, `{"ok":true,"pid":`) {
		t.Errorf("health %q", b)
	}

	// Generation requests that pass through go to the daily host with the
	// current IDE version; tab completion is never mapped.
	code, b, h := do(ag, gen, `{"model":"tab_flash_lite_preview","metadata":{"ideVersion":"1"}}`, map[string]string{"User-Agent": "antigravity/1 x", "Authorization": "Bearer u"})
	if code != 207 || b != "raw" || h.Get("X-Up") != "1" || h.Get("Content-Encoding") != "gzip" || up.req == nil {
		t.Fatalf("passthrough: %d %q %v", code, b, h)
	}
	if up.req.URL.String() != "https://daily-"+ag+gen || !strings.Contains(up.body, `"ideVersion":"`+AntigravityIDEVersion+`"`) ||
		up.req.Header.Get("User-Agent") != "antigravity/"+AntigravityIDEVersion+" x" || up.req.Header.Get("Authorization") != "Bearer u" {
		t.Errorf("upstream request %s %s %v", up.req.URL, up.body, up.req.Header)
	}
	if do(ag, "/v1internal:loadCodeAssist", "{ }", nil); up.req.URL.Host != ag || up.body != "{ }" {
		t.Errorf("non-generation request changed: %s %s", up.req.URL, up.body)
	}
	if do(ag, gen, `{"model":"gemini-default"}`, map[string]string{"x-request-source": "local"}); up.req == nil {
		t.Error("the gateway's own request was intercepted")
	}
	if do("example.com", "/x", "", nil); up.req == nil || up.req.URL.Host != "example.com" {
		t.Error("unknown host not passed through")
	}
}

func TestRootCA(t *testing.T) {
	dir := Dir(t.TempDir())
	if err := dir.generateRootCA(); err != nil {
		t.Fatal(err)
	}
	first := fingerprint(dir.rootCert())
	if err := dir.generateRootCA(); err != nil || fingerprint(dir.rootCert()) != first {
		t.Error("a valid CA was replaced")
	}
	c, _ := readCert(dir.rootCert())
	if c.Subject.CommonName != rootCACN || !c.IsCA || c.NotAfter.Year()-c.NotBefore.Year() != 10 || len(c.SubjectKeyId) == 0 {
		t.Errorf("CA %+v", c.Subject)
	}
	root, _ := dir.loadRootCA()
	leaf, err := leafCert("q.us-east-1.amazonaws.com", root)
	if err != nil {
		t.Fatal(err)
	}
	lc, _ := x509.ParseCertificate(leaf.Certificate[0])
	pool := x509.NewCertPool()
	pool.AddCert(c)
	for _, n := range []string{"q.us-east-1.amazonaws.com", "x.q.us-east-1.amazonaws.com"} {
		if _, err := lc.Verify(x509.VerifyOptions{Roots: pool, DNSName: n}); err != nil {
			t.Error(err)
		}
	}
}

type memSettings struct{ s settings.Settings }

func (m *memSettings) Get(context.Context) (settings.Settings, error)    { return m.s, nil }
func (m *memSettings) Save(_ context.Context, s settings.Settings) error { m.s = s; return nil }

type memAliases map[string]json.RawMessage

func (m memAliases) MITMAliases(context.Context) (map[string]json.RawMessage, error) { return m, nil }
func (m memAliases) SetMITMAliases(_ context.Context, t string, v json.RawMessage) error {
	m[t] = v
	return nil
}

func testManager(t *testing.T) (*Manager, *memSettings) {
	st := &memSettings{settings.Default()}
	m := NewManager(t.TempDir(), "machine", st, memAliases{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	m.sys.goos = "linux"
	m.sys.hostsFile = filepath.Join(t.TempDir(), "hosts")
	return m, st
}

func TestPasswordFormat(t *testing.T) {
	m, st := testManager(t)
	st.s.MITMSudoEncrypted = jsPasswordVector // written by the original
	if p := m.SavedPassword(context.Background()); p != "päss" {
		t.Errorf("decrypted %q", p)
	}
	if p := m.decrypt(m.encrypt("x y")); p != "x y" {
		t.Errorf("round trip %q", p)
	}
	if m.decrypt("a:b") != "" || m.decrypt(strings.Replace(jsPasswordVector, "07", "08", 1)) != "" {
		t.Error("bad data decrypted")
	}
	if b, _ := json.Marshal(st.s.Public()); strings.Contains(string(b), "mitmSudoEncrypted") {
		t.Error("Public leaks the password")
	}
}

func TestHostsFile(t *testing.T) {
	m, st := testManager(t)
	ctx := context.Background()
	var pw []string
	// Run the real shell command, without sudo.
	m.sys.sudoAvailable = func() bool { return false }
	direct := m.sys.runSudo
	m.sys.run = func(c, p string) (string, error) {
		pw = append(pw, p)
		if strings.Contains(c, "resolvectl") {
			return "", nil
		}
		return direct(c, p)
	}
	const orig = "127.0.0.1 localhost\n# it's 100% \"mine\" \\n $HOME\n\n\n"
	write := func(s string) { _ = os.WriteFile(m.sys.hostsFile, []byte(s), 0o644) }
	read := func() string { b, _ := os.ReadFile(m.sys.hostsFile); return string(b) }
	write(orig)
	base := strings.TrimRight(orig, "\n") + "\n"

	if err := m.SetDNS(ctx, "kiro", true, ""); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Errorf("enable without server: %v", err)
	}
	if err := m.sys.setDNS("antigravity", true, "pw"); err != nil {
		t.Fatal(err)
	}
	want := base + "127.0.0.1 daily-cloudcode-pa.googleapis.com\n127.0.0.1 cloudcode-pa.googleapis.com\n"
	if read() != want || pw[0] != "pw" {
		t.Errorf("hosts:\n%s\nwant:\n%s", read(), want)
	}
	if st := m.sys.dnsStatus(); !st["antigravity"] || st["kiro"] || st["copilot"] || st["cursor"] {
		t.Errorf("status %v", st)
	}
	_ = m.sys.setDNS("kiro", true, "")
	if err := m.SetDNS(ctx, "antigravity", false, ""); err != nil || m.sys.dnsStatus()["antigravity"] || !m.sys.dnsStatus()["kiro"] {
		t.Errorf("disable: %v\n%s", err, read())
	}
	if on, ok := st.s.DNSToolEnabled["antigravity"]; on || !ok {
		t.Error("state not saved")
	}
	m.Cleanup()
	if read() != base {
		t.Errorf("after cleanup:\n%q\nwant\n%q", read(), base)
	}
	if err := m.sys.setDNS("nope", true, ""); err == nil {
		t.Error("unknown tool accepted")
	}
	m.sys.run = func(string, string) (string, error) { return "", errors.New("sudo: 1 incorrect password attempt") }
	if err := m.sys.setDNS("copilot", true, "x"); err == nil || err.Error() != "Wrong sudo password" {
		t.Errorf("wrong password: %v", err)
	}
	m.sys.hostsFile += ".missing"
	if err := m.sys.setDNS("copilot", true, "x"); err == nil {
		t.Error("an unreadable hosts file must not be replaced")
	}
}

func TestWrongPasswordStopsStart(t *testing.T) {
	m, st := testManager(t)
	st.s.MITMSudoEncrypted = m.encrypt("old")
	m.sys.checkPassword = func(string) error { return errWrongPassword }
	m.sys.run = func(string, string) (string, error) { t.Error("command run after a wrong password"); return "", nil }
	if _, err := m.Start(context.Background(), "k", "old", false); !errors.Is(err, errWrongPassword) {
		t.Errorf("err %v", err)
	}
	if st.s.MITMSudoEncrypted != "" || st.s.MITMEnabled {
		t.Error("rejected password kept")
	}
}

func TestAliases(t *testing.T) {
	m, _ := testManager(t)
	ctx := context.Background()
	got, err := m.SetAliases(ctx, "kiro", json.RawMessage(`{"z":" p/z ","a":"","n":null,"b":"p/b"}`))
	if err != nil || string(got) != `{"z":"p/z","b":"p/b"}` {
		t.Errorf("%s %v", got, err)
	}
	if o := m.dir.readAliases("kiro"); o == nil || strings.Join(o.keys, ",") != "z,b" {
		t.Errorf("cache file %+v", o)
	}
	if v, _ := m.Aliases(ctx, "copilot"); string(v) != "{}" {
		t.Errorf("unset tool: %s", v)
	}
	if _, err := m.SetAliases(ctx, "kiro", json.RawMessage(`{"z":1}`)); err == nil {
		t.Error("non-string mapping accepted")
	}
}

func TestSavedPIDIgnoresOtherProcesses(t *testing.T) {
	m, _ := testManager(t)
	_ = m.dir.ensure()
	_ = os.WriteFile(m.dir.pidFile(), []byte("1"), 0o600)
	if m.savedPID() != 0 || exists(m.dir.pidFile()) {
		t.Error("PID 1 taken for the proxy")
	}
	_ = os.WriteFile(m.dir.pidFile(), []byte(strings.TrimSpace(" "+itoa(os.Getpid()))), 0o600)
	if m.savedPID() != 0 {
		t.Error("a recycled PID was accepted")
	}
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }
