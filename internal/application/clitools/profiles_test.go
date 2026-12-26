package clitools

import (
	"path/filepath"
	"strings"
	"testing"
)

// dirMem adds directory listing to memFiles (paths use "/").
type dirMem struct{ *memFiles }

func (d dirMem) List(dir string) ([]string, map[string]bool, error) {
	seen := map[string]bool{}
	dirs := map[string]bool{}
	var names []string
	for p := range d.m {
		rest, ok := strings.CutPrefix(p, filepath.ToSlash(dir)+"/")
		if !ok {
			continue
		}
		name, sub, isDir := strings.Cut(rest, "/")
		_ = sub
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
		if isDir {
			dirs[name] = true
		}
	}
	return names, dirs, nil
}

func (d dirMem) Remove(p string) error { delete(d.m, filepath.ToSlash(p)); return nil }

func TestCodexProfiles(t *testing.T) {
	s, f := newSvc()
	s.Files = dirMem{f}
	if _, err := s.SaveCodexProfile("config", "m"); err == nil {
		t.Fatal(`"config" is reserved`)
	}
	if _, err := s.SaveCodexProfile("bad name", "m"); err == nil {
		t.Fatal("spaces are rejected")
	}
	if _, err := s.SaveCodexProfile("fast", "x\"y"); err == nil {
		t.Fatal("quotes in the model are rejected")
	}
	p, err := s.SaveCodexProfile("Fast", "cc/claude-sonnet-5-6")
	if err != nil || p.Name != "fast" || p.Command != "codex -p fast" {
		t.Fatalf("save: %+v %v", p, err)
	}
	got := string(f.m["/h/.codex/fast.config.toml"])
	if !strings.Contains(got, `model = "cc/claude-sonnet-5-6"`) || !strings.Contains(got, `model_provider = "`+ProviderKey+`"`) {
		t.Fatalf("profile file: %s", got)
	}
	f.m["/h/.codex/config.toml"] = []byte("x")
	list, err := s.CodexProfiles()
	if err != nil || len(list) != 1 || list[0].Model != "cc/claude-sonnet-5-6" {
		t.Fatalf("list: %+v %v", list, err)
	}
	if err := s.DeleteCodexProfile("fast"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCodexProfile("fast"); err == nil {
		t.Fatal("deleting a missing profile is not found")
	}
}

func TestHermesProfiles(t *testing.T) {
	s, f := newSvc()
	s.Files = dirMem{f}
	f.m["/h/.hermes/profiles/work/SOUL.md"] = []byte("x")
	f.m["/h/.hermes/profiles/empty/notes.txt"] = []byte("x")
	ps, err := s.HermesProfiles()
	if err != nil || len(ps) != 2 || !ps[0].IsDefault || ps[1].Name != "work" {
		t.Fatalf("profiles: %+v %v", ps, err)
	}
	ws, err := s.ForHermesProfile("work")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := ws.Status("hermes")
	if st.ConfigPath != filepath.FromSlash("/h/.hermes/profiles/work/config.yaml") {
		t.Fatalf("profile config path: %s", st.ConfigPath)
	}
	if _, err := s.ForHermesProfile("../x"); err == nil {
		t.Fatal("path traversal rejected")
	}
}
