package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/adapter/inbound/cli"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/configfs"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/sqlite"
	"github.com/keyzerra/9FlowGo/internal/application/clitools"
)

func TestWithoutMark(t *testing.T) {
	const line = "export PATH=\"/home/u/.local/bin:$PATH\"\n"
	for name, c := range map[string]struct {
		text, want string
		ok         bool
	}{
		"at the end":      {"alias a=b\n\n" + pathMark + "\n" + line, "alias a=b\n", true},
		"in the middle":   {"alias a=b\n\n" + pathMark + "\n" + line + "alias c=d\n", "alias a=b\nalias c=d\n", true},
		"alone":           {"\n" + pathMark + "\n" + line, "", true},
		"none":            {"alias a=b\n" + line, "alias a=b\n" + line, false},
		"another folder":  {pathMark + "\nexport PATH=\"/opt/x:$PATH\"\n", pathMark + "\nexport PATH=\"/opt/x:$PATH\"\n", false},
		"nothing follows": {"a\n" + pathMark, "a\n" + pathMark, false},
	} {
		if got, ok := withoutMark(c.text, "/home/u/.local/bin"); got != c.want || ok != c.ok {
			t.Errorf("%s: %q, %v", name, got, ok)
		}
	}
}

func TestOwnTools(t *testing.T) {
	all := []clitools.Status{
		{ID: "ours", Configured: true, BaseURL: "http://127.0.0.1:20128/v1"},
		{ID: "localhost", Configured: true, BaseURL: "http://localhost:20128"},
		{ID: "other port", Configured: true, BaseURL: "http://127.0.0.1:4000/v1"},
		{ID: "a server", Configured: true, BaseURL: "http://10.0.0.5:20128/v1"},
		{ID: "not set up", BaseURL: "http://127.0.0.1:20128/v1"},
		{ID: "no address", Configured: true},
	}
	own := ownTools(all, "20128")
	if len(own) != 2 || own[0].ID != "ours" || own[1].ID != "localhost" {
		t.Errorf("own = %v", own)
	}
}

func TestRunFile(t *testing.T) {
	dir := t.TempDir()
	a, err := newRunFile("127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := newRunFile("127.0.0.1:2")
	if a.Stop == b.Stop || len(a.Stop) != 64 {
		t.Error("the stop word is not random")
	}
	if err := a.write(dir); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(runPath(dir)); st.Mode().Perm()&0o077 != 0 && filepath.Separator == '/' {
		t.Errorf("others can read it: %v", st.Mode())
	}
	_ = b.write(dir)
	a.remove(dir) // must leave the file of the later run
	if now, ok := readRunFile(dir); !ok || now != b {
		t.Errorf("read %+v, %v", now, ok)
	}
	b.remove(dir)
	if _, ok := readRunFile(dir); ok {
		t.Error("not removed")
	}
}

// Only the folder 9FlowGo made for itself is deleted, never one from DATA_DIR.
func TestDataIsDeletedOnlyInItsOwnFolder(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "router.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	u := &uninstaller{dataDir: dir, defaultDir: "/elsewhere", yes: true, deleteData: true}
	if ok, err := u.askData(); ok || err == nil {
		t.Errorf("another folder: %v, %v", ok, err)
	}
	u.defaultDir = dir
	if ok, err := u.askData(); !ok || err != nil {
		t.Errorf("its own: %v, %v", ok, err)
	}
	u.deleteData = false
	if ok, _ := u.askData(); ok {
		t.Error("deleted without being asked to")
	}
}

// After a failure neither the data nor the program may go.
func TestWorkKeepsProgramAfterAFailure(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "9flow-go")
	if err := os.WriteFile(exe, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	u := &uninstaller{ui: cli.NewPlainUI(strings.NewReader(""), io.Discard), exe: exe}
	after := false
	err := u.work([]step{
		{"fails", func() error { return u.fail("no") }},
		{"goes on", func() error { after = true; return nil }},
		{"program", u.removeProgram},
	}, false)
	if !errors.Is(err, errLeft) || !after {
		t.Errorf("err = %v, went on = %v", err, after)
	}
	if _, err := os.Stat(exe); err != nil {
		t.Errorf("the program is gone: %v", err)
	}
	u = &uninstaller{ui: u.ui, exe: exe, stop: func() error { return errors.New("no answer") }}
	if err := u.work([]step{{"stop", u.stopProgram}, {"program", u.removeProgram}}, false); err == nil || u.gone {
		t.Errorf("err = %v, gone = %v", err, u.gone)
	}
	if _, err := os.Stat(exe); err != nil {
		t.Error("removed although it still runs")
	}
}

// Every tool the dashboard can set up is found and set free, with its profiles;
// what belongs to the user or to another server stays.
func TestEveryToolIsSetFree(t *testing.T) {
	home, ctx := t.TempDir(), context.Background()
	svc := &clitools.Service{Env: clitools.Env{Home: home, XDGConfigHome: filepath.Join(home, ".config"), GOOS: "linux"},
		Files: configfs.Files{}, OMPCredential: sqlite.UpsertOMPCredential}
	const here, elsewhere = "http://127.0.0.1:20128/v1", "http://10.0.0.5:20128/v1"
	params := func(base string) clitools.Params {
		return clitools.Params{BaseURL: base, APIKey: "sk-1234567890", Model: "up/m", Models: []string{"up/m"}}
	}
	for _, id := range clitools.IDs() {
		if _, err := svc.Apply(ctx, id, params(here)); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
	for name, base := range map[string]string{"work": here, "server": elsewhere} {
		dir := filepath.Join(home, ".hermes", "profiles", name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SOUL.md"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := svc.ForHermesProfile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Apply(ctx, "hermes", params(base)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"fast", "mine"} {
		if _, err := svc.SaveCodexProfile(name, "up/fast"); err != nil {
			t.Fatal(err)
		}
	}
	mine := filepath.Join(home, ".codex", "mine.config.toml")
	if err := os.WriteFile(mine, []byte("model = \"up/fast\"\napproval_policy = \"never\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	used := usedTools(svc, "20128")
	if want := len(clitools.IDs()) + 2; len(used) != want { // a Codex and a Hermes profile
		t.Errorf("%d found, want %d: %v", len(used), want, used)
	}
	for _, u := range used {
		if err := u.reset(); err != nil {
			t.Errorf("%s: %v", u.name, err)
		}
	}
	if left := usedTools(svc, "20128"); len(left) != 0 {
		t.Errorf("left: %v", left)
	}
	if _, err := os.Stat(mine); err != nil {
		t.Error("the user's own Codex profile is gone")
	}
	s, _ := svc.ForHermesProfile("server")
	if st, _ := s.Status("hermes"); !st.Configured {
		t.Error("the Hermes profile of another server was changed")
	}
}
