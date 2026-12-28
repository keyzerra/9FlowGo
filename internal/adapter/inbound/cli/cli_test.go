package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/configfs"
	"github.com/keyzerra/9FlowGo/internal/application/clitools"
)

func TestParseTools(t *testing.T) {
	if ids, _ := parseTools(""); len(ids) != 1 || ids[0] != "claude" {
		t.Fatalf("default: %v", ids)
	}
	if ids, err := parseTools("Claude, codex"); err != nil || len(ids) != 2 {
		t.Fatalf("list: %v %v", ids, err)
	}
	if _, err := parseTools("nope"); err == nil {
		t.Fatal("unknown tool rejected")
	}
}

func TestNewClient(t *testing.T) {
	c, err := NewClient("http://h:20128/v1/", "")
	if err != nil || c.Base != "http://h:20128" {
		t.Fatalf("base: %q %v", c.Base, err)
	}
	for _, bad := range []string{"ftp://h", "http://u:p@h", "h:1"} {
		if _, err := NewClient(bad, ""); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestMask(t *testing.T) {
	if m := mask("sk-1234567890abcdef"); strings.Contains(m, "567890") {
		t.Fatalf("key not masked: %s", m)
	}
}

func TestConnectNeedsServer(t *testing.T) {
	var out bytes.Buffer
	if err := Connect([]string{"--tools", "claude"}, nil, &out); err == nil {
		t.Fatal("missing server URL is an error")
	}
}

// --model reaches every tool, Claude Code's four tiers included.
func TestConnectSetsTheModel(t *testing.T) {
	home := t.TempDir()
	svc := &clitools.Service{Env: clitools.Env{Home: home, XDGConfigHome: filepath.Join(home, ".config"), GOOS: "linux"}, Files: configfs.Files{}}
	var out bytes.Buffer
	if err := Connect([]string{"http://127.0.0.1:20128", "--api-key", "sk-abcdefghijkl", "--tools", "all", "--model", "p/chosen"}, svc, &out); err != nil {
		t.Fatal(err, out.String())
	}
	out.Reset()
	if err := Show([]string{"claude"}, svc, &out); err != nil || strings.Count(out.String(), "p/chosen") != 4 {
		t.Errorf("%v\n%s", err, out.String())
	}
	for _, st := range svc.All() {
		if st.ID == "omp" {
			continue // Oh My Pi lists the gateway's models itself
		}
		if b, _ := os.ReadFile(st.ConfigPath); st.Model == "" && len(st.Models) == 0 && !strings.Contains(string(b), "p/chosen") {
			t.Errorf("%s has no model: %+v", st.ID, st)
		}
	}
}
