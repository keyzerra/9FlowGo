package doctor

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/clitools"
	"github.com/keyzerra/9FlowGo/internal/domain/access"
	"github.com/keyzerra/9FlowGo/internal/domain/combo"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

var now = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

const goodKey = "sk-good-0123456789"

// healthy is an installation without any problem.
func healthy() Facts {
	return Facts{
		Now: now, Version: "1.0.0", DataDir: "/d", Base: "http://127.0.0.1:20128", Running: true, RunningVersion: "1.0.0", NeedKey: true,
		Connections: []*connection.Connection{{Provider: "claude", Name: "rina@example.dev", AuthType: connection.AuthOAuth, Active: true, Status: connection.StatusActive}},
		Combos:      []*combo.Combo{{Name: "main", Models: []string{"claude/a"}}},
		Keys:        []*access.APIKey{{Key: goodKey, Active: true}},
		Serves: func(m string) (string, bool, bool) {
			p, _, _ := strings.Cut(m, "/")
			return p, p == "claude", p != "odd"
		},
		Tools:   []clitools.Status{tool("http://localhost:20128/v1")},
		Answers: map[string]bool{},
	}
}

func tool(base string) clitools.Status {
	return clitools.Status{ID: "codex", Name: "Codex", Configured: true, BaseURL: base, KeyHint: clitools.KeyHint(goodKey), Model: "claude/a"}
}

func TestHealthy(t *testing.T) {
	for _, f := range Examine(healthy()) {
		if f.Level != OK || f.Fix != "" {
			t.Errorf("%+v", f)
		}
	}
}

func TestFindings(t *testing.T) {
	past, soon := now.Add(-time.Hour), now.Add(2*time.Hour)
	for name, c := range map[string]struct {
		change func(*Facts)
		level  Level
		text   string
	}{
		"update":          {func(f *Facts) { f.Latest = "1.1.0" }, Note, "Version 1.1.0 is available"},
		"no internet":     {func(f *Facts) { f.LatestErr = errors.New("no such host") }, Warning, "no such host"},
		"two programs":    {func(f *Facts) { f.OtherProgram = "/usr/bin/9flow-go" }, Warning, "another copy"},
		"never started":   {func(f *Facts) { f.DataMissing, f.Running = true, false }, Note, "has not been started"},
		"read-only data":  {func(f *Facts) { f.DataErr = errors.New("permission denied") }, Problem, "cannot be written to"},
		"damaged":         {func(f *Facts) { f.DBErr = errors.New("damaged") }, Problem, "cannot be read"},
		"another version": {func(f *Facts) { f.DBOld = errors.New("no such column") }, Note, "another version"},
		"open data":       {func(f *Facts) { f.DataOpen = true }, Warning, "can read your API keys"},
		"old one runs":    {func(f *Facts) { f.RunningVersion = "v0.9.0" }, Warning, "as version v0.9.0"},
		"port taken":      {func(f *Facts) { f.Running, f.PortTaken = false, true }, Problem, "Another program"},
		"first password":  {func(f *Facts) { f.DefaultPassword = true }, Note, "first password"},
		"open to all":     {func(f *Facts) { f.DefaultPassword, f.Public = true, true }, Problem, "Other computers"},
		"no account":      {func(f *Facts) { f.Connections = nil }, Warning, "No provider is connected"},
		"refused": {func(f *Facts) {
			f.Connections[0].Status, f.Connections[0].LastErrorStatus = connection.StatusError, 401
		}, Problem, "refused by its provider (HTTP 401)"},
		"expired sign-in":    {func(f *Facts) { f.Connections[0].ExpiresAt = &past }, Problem, "sign-in has expired"},
		"limit":              {func(f *Facts) { f.Connections[0].Locks = map[string]time.Time{connection.AllModels: soon} }, Note, "used again at 14:00"},
		"failed test":        {func(f *Facts) { f.Connections[0].Status = connection.StatusError }, Warning, "failed its last test"},
		"none ready":         {func(f *Facts) { f.Connections[0].Status = connection.StatusError }, Problem, "None of your 1 account is ready"},
		"dead combo":         {func(f *Facts) { f.Combos[0].Models = []string{"gone/x"} }, Problem, "main cannot answer"},
		"weak combo":         {func(f *Facts) { f.Combos[0].Models = []string{"claude/a", "gone/x"} }, Warning, "main skips gone/x"},
		"other port":         {func(f *Facts) { f.Tools[0].BaseURL = "http://127.0.0.1:9999/v1" }, Problem, "looks for 9FlowGo at http://127.0.0.1:9999"},
		"server is away":     {func(f *Facts) { f.Tools[0].BaseURL = "https://r.example/v1"; f.Answers["https://r.example"] = false }, Problem, "does not answer"},
		"unknown key":        {func(f *Facts) { f.Tools[0].KeyHint = clitools.KeyHint("sk-gone-9999999999") }, Problem, "unknown, switched off or expired"},
		"expired key":        {func(f *Facts) { f.Keys[0].ExpiresAt = &past }, Problem, "unknown, switched off or expired"},
		"model of no one":    {func(f *Facts) { f.Tools[0].Model = "gone/x" }, Warning, "there is no account"},
		"broken settings":    {func(f *Facts) { f.Tools[0].Error = "config file is not valid" }, Problem, "not valid"},
		"proxy does not run": {func(f *Facts) { f.Redirected = []string{"kiro"} }, Problem, "kiro cannot reach its servers"},
	} {
		t.Run(name, func(t *testing.T) {
			f := healthy()
			c.change(&f)
			found := Examine(f)
			for _, x := range found {
				if x.Level == c.level && strings.Contains(x.Text, c.text) {
					if c.level != Note && x.Fix == "" {
						t.Errorf("no advice for %q", x.Text)
					}
					return
				}
			}
			t.Errorf("no %s with %q in %+v", c.level, c.text, found)
		})
	}
}

// Things that look odd and are fine.
func TestNoFalseAlarm(t *testing.T) {
	past := now.Add(-time.Hour)
	for name, change := range map[string]func(*Facts){
		"inactive account": func(f *Facts) {
			f.Connections = append(f.Connections, &connection.Connection{Provider: "x", LastErrorStatus: 401})
		},
		"renewable sign-in":   func(f *Facts) { f.Connections[0].ExpiresAt, f.Connections[0].RefreshToken = &past, "r" },
		"limit is over":       func(f *Facts) { f.Connections[0].Locks = map[string]time.Time{connection.AllModels: past} },
		"unclear model":       func(f *Facts) { f.Combos[0].Models = []string{"odd/x"} },
		"vendor's model name": func(f *Facts) { f.Tools[0].Model = "opus" },
		"no key is needed":    func(f *Facts) { f.NeedKey, f.Keys = false, nil },
		"9FlowGo elsewhere":   func(f *Facts) { f.Tools[0] = tool("https://r.example/v1"); f.Answers["https://r.example"] = true },
		"tool is not set up":  func(f *Facts) { f.Tools[0].Configured, f.Tools[0].BaseURL = false, "" },
		"proxy runs":          func(f *Facts) { f.Redirected, f.ProxyAnswers = []string{"kiro"}, true },
		"version unknown":     func(f *Facts) { f.RunningVersion = "" },
	} {
		f := healthy()
		change(&f)
		if w := Worst(Examine(f)); w != OK {
			t.Errorf("%s: %s: %+v", name, w, Examine(f))
		}
	}
}

// The report is made to be shown to others.
func TestNothingPrivate(t *testing.T) {
	f := healthy()
	f.Connections[0].Status, f.Connections[0].AccessToken = connection.StatusError, "secret-token"
	f.Connections[0].LastError = "bad key secret-token"
	f.Tools[0].KeyHint = "sk-x…zzzz"
	for _, x := range Examine(f) {
		for _, private := range []string{"rina@", "secret-token", goodKey, "zzzz"} {
			if strings.Contains(x.Text+x.Fix, private) {
				t.Errorf("%q shows %q", x.Text, private)
			}
		}
	}
	if got := hideEmail("Work rina@example.dev"); got != "Work r***@example.dev" {
		t.Error(got)
	}
}
