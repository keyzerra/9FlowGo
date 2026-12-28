package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/configfs"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/toolbox"
	"github.com/keyzerra/9FlowGo/internal/application/clitools"
)

// toolsHome has Crush as 9FlowGo installs it, with settings that use 9FlowGo.
func toolsHome(t *testing.T) (*toolbox.Manager, *clitools.Service, string) {
	t.Helper()
	t.Setenv("FLOWGO_NO_ANIMATION", "1")
	t.Setenv("PATH", t.TempDir())
	t.Setenv("LOCALAPPDATA", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "HERMES_HOME"} {
		t.Setenv(k, "")
	}
	box := toolbox.New(home, filepath.Join(home, "data", "tools"))
	dir := filepath.Join(box.Root, "apps", "crush")
	config := filepath.Join(home, ".config", "crush")
	for _, d := range []string{dir, config} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for file, text := range map[string]string{
		filepath.Join(dir, ".9flow-go.json"): `{"version":"1.2.3","bins":["crush"]}`,
		filepath.Join(config, "note.txt"):    "mine",
	} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	svc := &clitools.Service{Env: clitools.Env{Home: home, GOOS: runtime.GOOS}, Files: configfs.Files{}}
	return box, svc, filepath.Join(config, "note.txt")
}

func TestToolsCommand(t *testing.T) {
	box, svc, mine := toolsHome(t)
	run := func(in string, canAsk bool, args ...string) (string, error) {
		var out bytes.Buffer
		err := Tools(args, box, svc, strings.NewReader(in), &out, canAsk)
		return out.String(), err
	}
	out, err := run("", false, "list")
	if err != nil || !strings.Contains(out, "installed by 9FlowGo  1.2.3") || !strings.Contains(out, "not installed") {
		t.Errorf("list: %v\n%s", err, out)
	}
	for _, bad := range [][]string{{"install"}, {"remove"}, {"install", "nothing"}, {"explode"}, {"list", "--data"}, {"remove", "crush", "--dta"}, {"remove", "crush", "--data"}} {
		if out, err := run("", false, bad...); err == nil {
			t.Errorf("%v accepted: %s", bad, out)
		}
	}
	if out, err := run("n\n", true, "remove", "crush", "--data"); err != nil || !strings.Contains(out, "Nothing was changed") || !box.Tool("crush").Managed {
		t.Errorf("a no was not heard: %v\n%s", err, out)
	}
	if out, err := run("", false, "remove", "Crush"); err != nil || box.Tool("crush").Installed {
		t.Errorf("remove: %v\n%s", err, out)
	}
	if _, err := os.Stat(mine); err != nil {
		t.Error("remove took the user's settings:", err)
	}
	if out, err := run("", false, "remove", "crush"); err != nil || !strings.Contains(out, "not installed") {
		t.Errorf("remove again: %v\n%s", err, out)
	}
}

func TestToolsCommandDeletesData(t *testing.T) {
	box, svc, mine := toolsHome(t)
	var out bytes.Buffer
	if err := Tools([]string{"--yes", "remove", "crush", "--data"}, box, svc, strings.NewReader(""), &out, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mine); err == nil {
		t.Error("the data is still there")
	}
}

// From the menu: the first tool, Uninstall, only the program, yes.
func TestToolsMenu(t *testing.T) {
	const down, enter, esc = "\x1b[B", "\r", "\x1b"
	box, svc, mine := toolsHome(t)
	ui, out := keys(enter, down, enter, enter, "y", enter, enter, esc, esc, esc)
	if err := ToolsMenu(ui, box, svc, "exit"); err != nil {
		t.Fatal(err)
	}
	if box.Tool("crush").Installed {
		t.Errorf("still there:\n%s", out)
	}
	if _, err := os.Stat(mine); err != nil {
		t.Error("the user's settings are gone:", err)
	}
}
