package http_test

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/adapter/inbound/cli"
	"github.com/keyzerra/9FlowGo/internal/application/clitools"
)

// The terminal menus read the same answers as the dashboard. This runs them
// against the real server, so a changed shape shows here.
func TestTerminalMenu(t *testing.T) {
	h := newHarness(t)
	var uninstall func() (bool, error)
	var ended error
	run := func(answers ...string) string {
		t.Helper()
		out := &bytes.Buffer{}
		c, err := cli.NewClient(h.srv.URL, admin)
		if err != nil {
			t.Fatal(err)
		}
		ui := cli.NewPlainUI(strings.NewReader(strings.Join(answers, "\n")+"\n"), out)
		if err := c.SignIn(ui, ""); err != nil {
			t.Fatal(err)
		}
		opened := func(u string) error { fmt.Fprintln(out, "OPEN", u); return nil }
		if ended = cli.Menu(ui, c, &clitools.Service{}, nil, "exit", opened, uninstall); ended != nil && uninstall == nil {
			t.Fatalf("%v\n%s", ended, out)
		}
		return out.String()
	}
	has := func(out string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("no %q in:\n%s", w, out)
			}
		}
	}
	get := func(path string) string { return fmt.Sprint(h.mustAdmin("GET", path, nil, 200)) }

	// 2: API keys, 1: create
	has(run("2", "1", "laptop-menu", "0", "0"), "Key created", "laptop-menu")
	has(get("/api/keys"), "laptop-menu")

	// 5: settings; 2: require an API key
	before := h.mustAdmin("GET", "/api/settings", nil, 200)["requireApiKey"]
	run("5", "2", "0", "0")
	if after := h.mustAdmin("GET", "/api/settings", nil, 200)["requireApiKey"]; after == before {
		t.Errorf("requireApiKey stayed %v", after)
	}

	// 3: combos, created over the API, renamed and deleted in the menu
	h.mustAdmin("POST", "/api/combos", map[string]any{"name": "menu-one", "models": []string{"openai/gpt-5-mini"}}, 201)
	has(run("3", "2", "1", "menu-two", "0", "0", "0"), "menu-one", "gpt-5-mini", "menu-two")
	run("3", "2", "4", "n", "4", "y", "0", "0")
	if strings.Contains(get("/api/combos"), "menu-two") {
		t.Error("combo not deleted")
	}

	// 1: providers, 2: custom, 1: add; then its key is asked for and tested
	has(run("1", "2", "1", "1", "Menu Node", "menunode", h.srv.URL+"/nowhere/v1", "sk-test", "Work", "0", "0", "0"), "Provider added", "Added")
	has(get("/api/provider-nodes"), "menunode")
	has(run("1", "0", "0"), "Menu Node / Work")

	// The last row of the settings takes 9FlowGo away, on this computer only.
	if out := run("5", "0", "0"); strings.Contains(out, "Uninstall") {
		t.Error("offered for another computer")
	}
	calls := 0
	uninstall = func() (bool, error) { calls++; return calls == 2, nil }
	out := run("5", "8", "8", "0", "0")
	has(out, "8) Uninstall 9FlowGo")
	if calls != 2 {
		t.Errorf("called %d times", calls)
	}
	var gone *cli.Gone
	if !errors.As(ended, &gone) {
		t.Errorf("the menu ended with %v", ended)
	}
}
