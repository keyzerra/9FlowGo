package toolbox

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func tarball(t *testing.T, entries ...tar.Header) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range entries {
		body := []byte("x")
		if h.Typeflag == tar.TypeReg {
			h.Size, h.Mode = int64(len(body)), 0o755
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			_, _ = tw.Write(body)
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestUntarStaysInItsFolder(t *testing.T) {
	for name, entries := range map[string][]tar.Header{
		"path":          {{Name: "a/../../evil", Typeflag: tar.TypeReg}},
		"absolute link": {{Name: "a/l", Typeflag: tar.TypeSymlink, Linkname: "/etc"}},
		"link out":      {{Name: "a/l", Typeflag: tar.TypeSymlink, Linkname: "../../x"}},
	} {
		root := t.TempDir()
		if err := Untar(bytes.NewReader(tarball(t, entries...)), filepath.Join(root, "in"), false); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if exists(filepath.Join(root, "evil")) {
			t.Errorf("%s: wrote outside", name)
		}
	}
	// A file "through" a link lands beside it, never at its target.
	root := t.TempDir()
	_ = Untar(bytes.NewReader(tarball(t, tar.Header{Name: "l", Typeflag: tar.TypeSymlink, Linkname: "d"}, tar.Header{Name: "l/f", Typeflag: tar.TypeReg})), root, false)
	if exists(filepath.Join(root, "d", "f")) {
		t.Error("a file was written through a link")
	}
}

func TestDownloadChecksTheSum(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("program")) }))
	defer srv.Close()
	m := &Manager{HTTP: srv.Client()}
	file := filepath.Join(t.TempDir(), "f")
	for _, sum := range []string{"", strings.Repeat("0", 64)} {
		if err := m.download(context.Background(), "x", srv.URL, sum, file); err == nil || exists(file) {
			t.Errorf("sum %q: accepted", sum)
		}
	}
	h := sha256.Sum256([]byte("program"))
	if err := m.download(context.Background(), "x", srv.URL, hex.EncodeToString(h[:]), file); err != nil {
		t.Error(err)
	}
	if got := sumOf("aa  other\nbb *tool.zip\n", "tool.zip"); got != "bb" {
		t.Errorf("sumOf = %q", got)
	}
}

func testManager(t *testing.T) *Manager {
	t.Helper()
	home := filepath.Join(t.TempDir(), "it's 100% home")
	return &Manager{Home: home, Root: filepath.Join(home, "tools"), BinDir: filepath.Join(home, "bin"), GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, HTTP: http.DefaultClient}
}

func TestStarterPassesArguments(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("see check-tools.py")
	}
	m := testManager(t)
	target := filepath.Join(m.Root, "prog")
	_ = os.MkdirAll(m.Root, 0o755)
	_ = os.WriteFile(target, []byte("#!/bin/sh\nprintf '%s|' \"$V\" \"$@\"\n"), 0o755)
	if err := m.writeStarter("prog", target, spec{env: []string{"V=it's"}}); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(m.starter("prog"), "a b", "$HOME").CombinedOutput()
	if err != nil || string(out) != "it's|a b|$HOME|" {
		t.Fatalf("%q %v", out, err)
	}
}

func waitFor(t *testing.T, m *Manager, id string) Tool {
	t.Helper()
	for range 200 {
		if s := m.Tool(id); s.Job == nil || !s.Job.Running {
			return s
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("it does not end")
	return Tool{}
}

func TestOnlyOurOwnToolsAreRemoved(t *testing.T) {
	m := testManager(t)
	theirs := t.TempDir()
	name := "crush"
	if runtime.GOOS == "windows" {
		name = "crush.cmd"
	}
	_ = os.WriteFile(filepath.Join(theirs, name), []byte("#!/bin/sh\n"), 0o755)
	t.Setenv("PATH", theirs)
	if s := m.Tool("crush"); !s.Installed || s.Managed {
		t.Fatalf("%+v", s)
	}
	for _, action := range []string{"install", "update", "uninstall", "anything"} {
		if m.Run("crush", action, true) == nil {
			t.Errorf("%s of the user's own tool was accepted", action)
		}
	}
	for _, id := range []string{"cursor", "roo", "nothing"} {
		if m.Run(id, "install", false) == nil {
			t.Errorf("%s was accepted", id)
		}
	}

	// One of ours, beside a file of the user's in the same folder.
	t.Setenv("PATH", t.TempDir())
	_ = m.save(m.app("crush"), record{Version: "1.0", Bins: []string{"crush"}})
	if err := m.writeStarter("crush", filepath.Join(m.app("crush"), "crush"), specs["crush"]); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(m.BinDir, "mine")
	_ = os.WriteFile(mine, nil, 0o755)
	if err := m.Run("crush", "uninstall", false); err != nil {
		t.Fatal(err)
	}
	if s := waitFor(t, m, "crush"); s.Installed || s.Job != nil {
		t.Fatalf("%+v", s)
	}
	if exists(m.Root) || exists(m.starter("crush")) || !exists(mine) {
		t.Error("the wrong files were removed")
	}
}

func TestEverySourceHasACommand(t *testing.T) {
	for _, id := range IDs() {
		s := specs[id]
		if s.vscode == "" && len(s.bins) == 0 {
			t.Errorf("%s has no command", id)
		}
		for _, sys := range []string{"linux", "darwin", "windows"} {
			if s.npm != "" && nodeName(sys, "amd64") == "" || s.github != nil && s.github.asset(sys, "amd64") == "" || s.devin && devinTarget(sys, "amd64") == "" {
				t.Errorf("%s cannot be installed on %s", id, sys)
			}
		}
	}
}

func TestLeftoversSpareTheUsersFiles(t *testing.T) {
	m := testManager(t)
	t.Setenv("HERMES_HOME", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("PATH", t.TempDir())
	put := func(p string) string {
		at := filepath.Join(m.hermesHome(), filepath.FromSlash(p))
		_ = os.MkdirAll(filepath.Dir(at), 0o755)
		_ = os.WriteFile(at, nil, 0o600)
		return at
	}
	gone := []string{put("tools/node/x"), put("installs/a/x"), put("cache/uv/x"), put("cache/pnpm/x"), put(".disk_reserve")}
	stay := []string{put("config.yaml"), put(".env"), put("state.db"), put("cache/documents/mine.pdf"), put("skills/mine")}
	_ = m.save(m.app("hermes"), record{Version: "1.0"})
	if err := m.Run("hermes", "uninstall", false); err != nil {
		t.Fatal(err)
	}
	if s := waitFor(t, m, "hermes"); s.Installed || s.Job != nil {
		t.Fatalf("%+v", s)
	}
	for _, p := range gone {
		if exists(p) {
			t.Errorf("%s is still there", p)
		}
	}
	for _, p := range stay {
		if !exists(p) {
			t.Errorf("%s was removed", p)
		}
	}
}

func TestRemoveAll(t *testing.T) {
	m := testManager(t)
	_ = m.save(m.app("jcode"), record{Version: "1.0"})
	if err := m.writeStarter("jcode", filepath.Join(m.app("jcode"), "jcode"), specs["jcode"]); err != nil {
		t.Fatal(err)
	}
	if got := m.Starters(); len(got) != 1 || got[0] != "jcode" {
		t.Fatalf("%v", got)
	}
	if err := m.RemoveAll(); err != nil || exists(m.Root) || exists(m.starter("jcode")) {
		t.Fatalf("something is left: %v", err)
	}
}

func TestUninstallWithData(t *testing.T) {
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "APPDATA", "LOCALAPPDATA", "HERMES_HOME"} {
		t.Setenv(k, "")
	}
	t.Setenv("PATH", t.TempDir())
	m := testManager(t)
	put := func(p string) string {
		at := filepath.Join(m.Home, filepath.FromSlash(p))
		_ = os.MkdirAll(filepath.Dir(at), 0o755)
		_ = os.WriteFile(at, []byte("12345"), 0o600)
		return at
	}
	gone := []string{put(".config/crush/crush.json"), put(".local/share/crush/crush.db"), put(".local/share/crush/locked/f")}
	stay := []string{put(".config/other/x"), put("forge/mine.txt"), put("crush/mine.txt"), put(".forge/.forge.toml")}
	_ = os.Chmod(filepath.Dir(gone[2]), 0o500)
	// The user keeps a folder elsewhere and links to it.
	linked := put("dotfiles/crush/f")
	_ = os.MkdirAll(filepath.Join(m.Home, ".cache"), 0o755)
	if err := os.Symlink(filepath.Dir(linked), filepath.Join(m.Home, ".cache", "crush")); err != nil {
		t.Skip(err)
	}
	stay = append(stay, linked)

	if d := m.Data("crush"); len(d) != 3 || d[0].Size != 5 {
		t.Errorf("%+v", d)
	}
	_ = m.save(m.app("crush"), record{Version: "1.0"})
	if err := m.Run("crush", "uninstall", true); err != nil {
		t.Fatal(err)
	}
	if s := waitFor(t, m, "crush"); s.Installed || s.Job != nil {
		t.Fatalf("%+v %+v", s, s.Job)
	}
	for _, p := range gone {
		if exists(p) {
			t.Errorf("%s is still there", p)
		}
	}
	for _, p := range stay {
		if !exists(p) {
			t.Errorf("%s was removed", p)
		}
	}
	if d := m.Data("crush"); len(d) != 0 {
		t.Errorf("left: %+v", d)
	}
}

func TestDataNamesBelongToOneTool(t *testing.T) {
	owner := map[string]string{}
	for id, names := range userData {
		if s, ok := specs[id]; !ok || s.page != "" || s.retired {
			t.Errorf("%s cannot be uninstalled", id)
		}
		for _, n := range names {
			base, rest, ok := strings.Cut(n, ":")
			if ok && rest == "" && base != "hermes" || !ok && !strings.HasPrefix(n, ".") || strings.ContainsAny(rest+base, `/\\`) || strings.Contains(n, "..") {
				t.Errorf("%s: %q may be somebody else's", id, n)
			}
			if owner[n] != "" {
				t.Errorf("%q belongs to %s and %s", n, owner[n], id)
			}
			owner[n] = id
		}
	}
	t.Setenv("HERMES_HOME", t.TempDir())
	m := testManager(t)
	if d := m.Data("hermes"); len(d) != 0 {
		t.Errorf("a folder the user chose would be removed: %+v", d)
	}
}

// The page tells where a program goes before it is installed.
func TestFolderIsTold(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HERMES_HOME", "")
	home := t.TempDir()
	m := New(home, filepath.Join(home, "data", "tools"))
	if got := m.Tool("crush"); got.Folder != m.app("crush") || !got.InOurs {
		t.Errorf("crush: %q, in ours %v", got.Folder, got.InOurs)
	}
	if got := m.Tool("hermes"); got.Folder != m.hermesHome() || got.InOurs {
		t.Errorf("hermes: %q, in ours %v", got.Folder, got.InOurs)
	}
	if got := m.Tool("cursor"); got.Folder != "" {
		t.Errorf("cursor is not installed by us, but has the folder %q", got.Folder)
	}
}

// The dashboard and the terminal are two programs with a Manager each.
func TestOneAtATime(t *testing.T) {
	root := filepath.Join(t.TempDir(), "tools")
	a, b := New(t.TempDir(), root), New(t.TempDir(), root)
	unlock, err := a.lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := b.lock(ctx); err == nil {
		t.Fatal("both work at the same time")
	}
	unlock()
	if unlock, err = b.lock(context.Background()); err != nil {
		t.Fatal(err)
	}
	unlock()
}

func TestToolsHaveNames(t *testing.T) {
	for _, id := range IDs() {
		if Name(id) == "" {
			t.Errorf("%s has no name", id)
		}
	}
	for what, id := range map[string]string{"claude": "claude", "Claude Code": "claude", "grok": "grok-build", "cursor": "", "": ""} {
		if got := Find(what); got != id {
			t.Errorf("Find(%q) = %q, want %q", what, got, id)
		}
	}
}

func TestSweepsWhatWasCutOff(t *testing.T) {
	m := testManager(t)
	_ = m.save(m.app("crush"), record{Version: "1.0", Bins: []string{"crush"}})
	_ = m.save(m.app("smelt")+".new", record{Version: "1.0"})
	half := filepath.Join(m.Root, "download-smelt.tar.gz")
	_ = os.WriteFile(half, []byte("half"), 0o600)
	m.sweep()
	if exists(m.app("smelt")+".new") || exists(half) || !exists(m.app("crush")) {
		t.Error("the wrong files were removed")
	}
}

func TestDigestInAReleasePage(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	page := `<a href="/x/y/releases/download/v1/forge-linux"></a> sha256:` + a + ` <a href="/x/y/releases/download/v1/forge-linux.txt"></a>
<a href="/x/y/releases/download/v1/forge.exe"></a> sha256:` + b
	for name, want := range map[string]string{"forge-linux": a, "forge-linux.txt": "", "forge.exe": b, "forge": ""} {
		if got := digestIn(page, name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

// Continue publishes trial versions, which VS Code does not install.
func TestTrialExtensionsAreNoUpdate(t *testing.T) {
	answer := `{"results":[{"extensions":[{"versions":[
		{"version":"2.1.0","properties":[{"key":"Microsoft.VisualStudio.Code.PreRelease","value":"true"}]},
		{"version":"2.0.0","properties":[{"key":"Microsoft.VisualStudio.Code.Engine","value":"^1.70.0"}]}]}]}]}`
	if got, err := stableExtension(strings.NewReader(answer)); err != nil || got != "2.0.0" {
		t.Errorf("%q, %v", got, err)
	}
}
