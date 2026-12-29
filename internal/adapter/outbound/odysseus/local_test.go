package odysseus

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/clock"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/toolbox"
	app "github.com/keyzerra/9FlowGo/internal/application/odysseus"
)

func archive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(tw, body)
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestUnpackStaysInItsFolder(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "odysseus")
	if err := toolbox.Untar(bytes.NewReader(archive(t, map[string]string{"top/../../evil": "x"})), dir, true); err == nil {
		t.Error("a path outside the folder was accepted")
	}
	if exists(filepath.Join(root, "evil")) {
		t.Error("a file was written outside the folder")
	}
}

// A small stand-in: setup.py keeps the account, "uvicorn" answers like the real one.
var standIn = map[string]string{
	"odysseus-main/requirements.txt": "",
	"odysseus-main/app.py":           "",
	"odysseus-main/src/constants.py": "APP_VERSION = \"1.0\"\n",
	"odysseus-main/setup.py": `import json, os
os.makedirs("data", exist_ok=True)
if not os.path.exists("data/account.json"):
    json.dump([os.environ["ODYSSEUS_ADMIN_USER"], os.environ["ODYSSEUS_ADMIN_PASSWORD"]], open("data/account.json", "w"))`,
	"odysseus-main/uvicorn.py": `import json, os, sys
from http.server import BaseHTTPRequestHandler, HTTPServer
json.dump(dict(os.environ), open("env.json", "w"))
account = json.load(open("data/account.json"))
class H(BaseHTTPRequestHandler):
    def send(self, code, value, cookie=None):
        self.send_response(code)
        if cookie: self.send_header("Set-Cookie", cookie)
        self.end_headers()
        self.wfile.write(json.dumps(value).encode())
    def do_GET(self):
        if self.path == "/api/auth/status": return self.send(200, {"authenticated": False, "signup_enabled": False})
        self.send(200 if "odysseus_session=ok" in (self.headers.get("Cookie") or "") else 401, [])
    def do_POST(self):
        got = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)) or "{}")
        good = [got.get("username"), got.get("password")] == account
        self.send(200 if good else 401, {"ok": good}, "odysseus_session=ok" if good else None)
    def log_message(self, *a): pass
HTTPServer(("127.0.0.1", int(sys.argv[sys.argv.index("--port") + 1])), H).serve_forever()`,
}

func TestInstallStartStop(t *testing.T) {
	ctx := context.Background()
	if _, err := findPython(ctx); err != nil {
		t.Skip(err)
	}
	t.Setenv("API_KEY_SECRET", "router-secret")
	t.Setenv("PORT", "20128")
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(archive(t, standIn)) }))
	defer src.Close()
	home := t.TempDir()
	l := &Local{Home: home, Data: filepath.Join(home, "data"), Source: src.URL}
	svc := &app.Service{Remote: New(), Clock: clock.System{}, Local: l, Store: FileStore{Path: filepath.Join(home, "session"), Secret: []byte("s")}}
	defer l.Stop(ctx)

	if err := svc.Install("admin", "short"); err == nil {
		t.Fatal("a short password was accepted")
	}
	if err := svc.Install("Admin", "correct horse"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Install("admin", "correct horse"); err == nil {
		t.Error("a second installation was started")
	}
	var st app.Status
	for i := 0; ; i++ {
		var err error
		if st, err = svc.Status(ctx); err != nil {
			t.Fatal(err)
		}
		if !st.Local.Job.Running {
			break
		}
		if i > 600 {
			t.Fatalf("still at %+v", st.Local.Job)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if st.Local.Job.Error != "" || !st.Local.Installed || !st.Connected || st.User != "admin" {
		t.Fatalf("%+v %+v", st, st.Local)
	}
	env, _ := os.ReadFile(filepath.Join(l.Dir(), "env.json"))
	if strings.Contains(string(env), "router-secret") || strings.Contains(string(env), "20128") || strings.Contains(string(env), "correct horse") {
		t.Error("the server inherited secrets")
	}
	for _, f := range []string{"install.log", "server.log"} {
		if b, _ := os.ReadFile(l.data(f)); strings.Contains(string(b), "correct horse") {
			t.Errorf("%s holds the password", f)
		}
	}

	if err := svc.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ = svc.Status(ctx); st.Running || st.Connected || !st.Local.Installed {
		t.Fatalf("after stop: %+v", st)
	}
	if err := svc.Stop(ctx); err == nil {
		t.Error("stopped twice")
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ = svc.Status(ctx); !st.Connected {
		t.Fatalf("after start the sign-in is lost: %+v", st)
	}

	_ = os.MkdirAll(filepath.Join(l.Dir(), "data"), 0o755)
	_ = os.WriteFile(filepath.Join(l.Dir(), "data", "auth.json"), nil, 0o600)
	if err := svc.Uninstall(ctx, false); err != nil {
		t.Fatal(err)
	}
	if st, _ = svc.Status(ctx); st.Local.Installed || !st.Local.Kept || st.Connected || !l.free() {
		t.Fatalf("after uninstall: %+v %+v", st, st.Local)
	}
	if left, _ := os.ReadDir(l.Dir()); len(left) != 1 {
		t.Errorf("left behind: %v", left)
	}
}

func TestInstallLeavesAnotherFolderAlone(t *testing.T) {
	if _, err := findPython(context.Background()); err != nil {
		t.Skip(err)
	}
	home := t.TempDir()
	l := &Local{Home: home, Data: filepath.Join(home, "data"), Source: "http://127.0.0.1:1"}
	mine := filepath.Join(l.Dir(), "mine.txt")
	_ = os.MkdirAll(l.Dir(), 0o755)
	_ = os.WriteFile(mine, []byte("x"), 0o600)
	if err := l.Install(context.Background(), "admin", "correct horse", func(string) {}); err == nil || exists(l.mark()) || !exists(mine) {
		t.Fatalf("a folder with other files was used: %v", err)
	}
}

func newVersion(files map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range standIn {
		out[k] = v
	}
	for k, v := range files {
		out["odysseus-main/"+k] = v
	}
	return out
}

func waitJob(t *testing.T, svc *app.Service) app.Status {
	t.Helper()
	for range 600 {
		st, err := svc.Status(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !st.Local.Job.Running {
			return st
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("it does not end")
	return app.Status{}
}

func TestUpdate(t *testing.T) {
	ctx := context.Background()
	if _, err := findPython(ctx); err != nil {
		t.Skip(err)
	}
	served := standIn
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(archive(t, served)) }))
	defer src.Close()
	home := t.TempDir()
	l := &Local{Home: home, Data: filepath.Join(home, "data"), Source: src.URL}
	svc := &app.Service{Remote: New(), Clock: clock.System{}, Local: l, Store: FileStore{Path: filepath.Join(home, "session"), Secret: []byte("s")}}
	defer l.Stop(ctx)
	if err := svc.Install("admin", "correct horse"); err != nil {
		t.Fatal(err)
	}
	if st := waitJob(t, svc); !st.Connected || st.Local.Version != "1.0" {
		t.Fatalf("%+v %+v", st, st.Local)
	}
	db, up := filepath.Join(l.Dir(), "data", "app.db"), filepath.Join(l.Dir(), "data", "uploads", "mine.pdf")
	_ = os.MkdirAll(filepath.Dir(up), 0o755)
	_ = os.WriteFile(db, []byte("chats, structure 1"), 0o600)
	_ = os.WriteFile(up, []byte("mine"), 0o600)
	same := func(when, want string) {
		t.Helper()
		if b, _ := os.ReadFile(db); string(b) != want {
			t.Errorf("%s: the database is %q", when, b)
		}
		if b, _ := os.ReadFile(up); string(b) != "mine" {
			t.Errorf("%s: an upload is gone", when)
		}
		for _, p := range []string{l.former(), l.Dir() + ".new", l.mark()} {
			if exists(p) {
				t.Errorf("%s: %s is left", when, p)
			}
		}
	}

	// A version that changes the database and then does not run.
	served = newVersion(map[string]string{"src/constants.py": "APP_VERSION = \"1.5\"\n",
		"uvicorn.py": `open("data/app.db", "w").write("structure 2"); open("data/app.db-wal", "w").write("x"); raise SystemExit("broken")`})
	if err := svc.Update(); err != nil {
		t.Fatal(err)
	}
	if err := svc.Stop(ctx); err == nil {
		t.Error("stopped during an update")
	}
	st := waitJob(t, svc)
	if !strings.Contains(st.Local.Job.Error, "former version is back") || !st.Connected || st.Local.Version != "1.0" {
		t.Fatalf("a failed update: %+v %+v", st, st.Local)
	}
	same("after a failed update", "chats, structure 1")
	if exists(db + "-wal") {
		t.Error("a log of the newer database is left")
	}

	// A download that is something else changes nothing, not even for a moment.
	served = map[string]string{"x/README.md": "moved"}
	_ = svc.Update()
	if st = waitJob(t, svc); st.Local.Job.Error == "" || !st.Connected {
		t.Fatalf("a wrong download: %+v", st.Local)
	}
	same("after a wrong download", "chats, structure 1")

	served = newVersion(map[string]string{"src/constants.py": "APP_VERSION = '2.0'\n"})
	if err := svc.Update(); err != nil {
		t.Fatal(err)
	}
	if st = waitJob(t, svc); st.Local.Job.Error != "" || !st.Connected || st.Local.Version != "2.0" {
		t.Fatalf("%+v %+v", st, st.Local)
	}
	same("after the update", "chats, structure 1")
}

func TestRecover(t *testing.T) {
	put := func(p, s string) { _ = os.MkdirAll(filepath.Dir(p), 0o755); _ = os.WriteFile(p, []byte(s), 0o600) }
	read := func(l *Local, n string) string { b, _ := os.ReadFile(filepath.Join(l.Dir(), n)); return string(b) }
	for name, c := range map[string]struct {
		cut  func(l *Local)
		code string
	}{
		"before the data moved": {func(l *Local) {
			put(l.former()+"/app.py", "old")
			put(l.former()+"/data/app.db", "mine")
			put(l.Dir()+"/app.py", "new")
			put(l.Dir()+"/data/app.db", "empty")
			put(l.mark(), "0")
		}, "old"},
		"after the data moved": {func(l *Local) {
			put(l.former()+"/app.py", "old")
			put(l.former()+"/"+dataBefore+"/app.db", "mine")
			put(l.Dir()+"/app.py", "new")
			put(l.Dir()+"/data/app.db", "changed")
			put(l.mark(), "0")
		}, "old"},
		"between the two renames": {func(l *Local) { put(l.former()+"/app.py", "old"); put(l.former()+"/data/app.db", "mine") }, "old"},
		"while cleaning up": {func(l *Local) {
			put(l.former()+"/app.py", "old")
			put(l.Dir()+"/app.py", "new")
			put(l.Dir()+"/data/app.db", "mine")
		}, "new"},
	} {
		l := &Local{Home: t.TempDir()}
		c.cut(l)
		if err := l.Recover(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if read(l, "app.py") != c.code || read(l, "data/app.db") != "mine" || exists(l.former()) {
			t.Errorf("%s: %q %q", name, read(l, "app.py"), read(l, "data/app.db"))
		}
	}
}

func TestUpdateSparesTheUsersOwnChanges(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip(err)
	}
	l := &Local{Home: t.TempDir()}
	_ = os.MkdirAll(l.Dir(), 0o755)
	if out, err := exec.Command("git", "init", "-q", l.Dir()).CombinedOutput(); err != nil {
		t.Skip(string(out))
	}
	if err := l.ownChanges(context.Background()); err != nil {
		t.Errorf("unchanged: %v", err)
	}
	_ = os.WriteFile(filepath.Join(l.Dir(), "app.py"), []byte("mine"), 0o600)
	if err := l.ownChanges(context.Background()); err == nil {
		t.Error("the user's changes would be lost")
	}
}

func TestLatestKnowsTheCommit(t *testing.T) {
	a, b := strings.Repeat("a", 40), strings.Repeat("b", 40)
	newest := a
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/feed" {
			_, _ = io.WriteString(w, "<id>tag:github.com,2008:Grit::Commit/"+newest+"</id><id>tag:github.com,2008:Grit::Commit/"+strings.Repeat("c", 40)+"</id>")
			return
		}
		_, _ = w.Write(archive(t, standIn))
	}))
	defer src.Close()
	l := &Local{Home: t.TempDir(), Source: src.URL, Commits: src.URL + "/feed"}
	if _, err := l.Latest(context.Background()); err == nil {
		t.Error("compared without an installation")
	}
	if err := l.download(context.Background(), l.Dir()); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Dir(l.python()), 0o755)
	_ = os.WriteFile(l.python(), nil, 0o755)
	if v, err := l.Latest(context.Background()); err != nil || v.Newer || v.Current != "1.0 (aaaaaaa)" || v.Latest != v.Current {
		t.Errorf("%+v %v", v, err)
	}
	newest = b // the same version number, but another commit
	l.HTTP = &http.Client{Transport: onlyLocal{}}
	if v, err := l.Latest(context.Background()); err != nil || !v.Newer || v.Latest != "(bbbbbbb)" {
		t.Errorf("%+v %v", v, err)
	}
	src.Close()
	if _, err := l.Latest(context.Background()); err == nil {
		t.Error("no connection counts as up to date")
	}
}

// onlyLocal keeps the test off the internet.
type onlyLocal struct{}

func (onlyLocal) RoundTrip(r *http.Request) (*http.Response, error) {
	if !strings.HasPrefix(r.URL.Host, "127.0.0.1") {
		return nil, io.EOF
	}
	return http.DefaultTransport.RoundTrip(r)
}

// A Python that is too new is only taken when there is no other.
func TestPythonThatFits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script")
	}
	real, err := findPythonBelow(context.Background(), tooNew)
	if err != nil {
		t.Skip("no other Python here")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\ncase \"$2\" in *'< (3, 15)'*) exit 1 ;; esac\necho " + dir + "/python3\n"
	if err := os.WriteFile(filepath.Join(dir, "python3"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+filepath.Dir(real))
	if got, err := findPython(context.Background()); err != nil || strings.HasPrefix(got, dir) {
		t.Errorf("took %q, %v", got, err)
	}
	if got, err := findPythonBelow(context.Background(), 100); err != nil || got != dir+"/python3" {
		t.Errorf("the newer one was not found: %q, %v", got, err)
	}
}
