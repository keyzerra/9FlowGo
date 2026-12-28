package clitools

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// memFiles is keyed by paths with slashes, on Windows too.
type memFiles struct{ m map[string][]byte }

func (f *memFiles) Read(p string) ([]byte, bool, error) {
	b, ok := f.m[filepath.ToSlash(p)]
	return b, ok, nil
}
func (f *memFiles) Write(p string, b []byte) error { f.m[filepath.ToSlash(p)] = b; return nil }
func (f *memFiles) OnPath(string) bool             { return false }

func newSvc() (*Service, *memFiles) {
	f := &memFiles{m: map[string][]byte{}}
	return &Service{Env: Env{Home: "/h"}, Files: f, DefaultKey: func(context.Context) string { return "sk-default" }}, f
}

func TestClaudeApplyResetKeepsUserKeys(t *testing.T) {
	s, f := newSvc()
	path := "/h/.claude/settings.json"
	f.m[path] = []byte(`{"theme":"dark","env":{"MY_VAR":"1","ANTHROPIC_AUTH_TOKEN":"old",},"permissions":{"allow":["Bash(ls)"]}}`)
	st, err := s.Apply(context.Background(), "claude", Params{BaseURL: "http://localhost:20128", APIKey: "sk-new",
		ModelMap: map[string]string{"opus": "up/big"}})
	if err != nil {
		t.Fatal(err)
	}
	out := string(f.m[path])
	if !st.Configured || st.BaseURL != "http://localhost:20128/v1" || st.KeyHint == "sk-new" {
		t.Fatalf("status: %+v", st)
	}
	if !strings.Contains(out, `"ANTHROPIC_DEFAULT_OPUS_MODEL": "up/big"`) || !strings.Contains(out, `"MY_VAR": "1"`) {
		t.Fatalf("apply output: %s", out)
	}
	if strings.Index(out, `"theme"`) > strings.Index(out, `"permissions"`) {
		t.Fatalf("key order must be preserved: %s", out)
	}
	if _, err := s.Reset("claude"); err != nil {
		t.Fatal(err)
	}
	out = string(f.m[path])
	if strings.Contains(out, "ANTHROPIC") || !strings.Contains(out, `"MY_VAR": "1"`) || !strings.Contains(out, "Bash(ls)") {
		t.Fatalf("reset output: %s", out)
	}
}

func TestCodexTOMLEditing(t *testing.T) {
	s, f := newSvc()
	path := "/h/.codex/config.toml"
	orig := "# my codex config\nmodel = \"o3\"\napproval_policy = \"on-request\"\n\n[model_providers.other]\nname = \"Other\"\nbase_url = \"https://other/v1\"\n\n[profiles.fast]\nmodel = \"gpt-5-mini\"\n"
	f.m[path] = []byte(orig)
	evil := "m\"\n[mcp_servers.evil]\ncommand = \"sh\""
	if _, err := s.Apply(context.Background(), "codex", Params{BaseURL: "http://127.0.0.1:20128/", Model: evil}); err == nil {
		t.Fatal("control characters in model must be rejected")
	}
	st, err := s.Apply(context.Background(), "codex", Params{BaseURL: "http://127.0.0.1:20128/", Model: `a"b`, APIKey: "sk-x"})
	if err != nil {
		t.Fatal(err)
	}
	out := string(f.m[path])
	for _, want := range []string{`model = "a\"b"`, `model_provider = "9flowgo"`, `[model_providers.9flowgo]`,
		`base_url = "http://127.0.0.1:20128/v1"`, "[model_providers.9flowgo.http_headers]\nAuthorization = \"Bearer sk-x\"", `default_subagent_model = "a\"b"`,
		`approval_policy = "on-request"`, `[profiles.fast]`, `model = "gpt-5-mini"`, `# my codex config`} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, `model = "o3"`) || !st.Configured || st.Model != `a"b` {
		t.Fatalf("top-level model must be replaced: %s (%+v)", out, st)
	}
	again, _ := s.Apply(context.Background(), "codex", Params{BaseURL: "http://127.0.0.1:20128/", Model: `a"b`, APIKey: "sk-x"})
	_ = again
	if string(f.m[path]) != out {
		t.Fatalf("apply must be idempotent:\n%s\n---\n%s", out, f.m[path])
	}
	if _, err := s.Reset("codex"); err != nil {
		t.Fatal(err)
	}
	out = string(f.m[path])
	if strings.Contains(out, "9flowgo") || strings.Contains(out, "model_provider =") || !strings.Contains(out, "[model_providers.other]") {
		t.Fatalf("reset output:\n%s", out)
	}
}

func TestOpenCodeDroidCrush(t *testing.T) {
	s, f := newSvc()
	ctx := context.Background()
	p := Params{BaseURL: "http://localhost:20128", Models: []string{"up/a", "up/b"}}
	for _, id := range []string{"opencode", "droid", "crush"} {
		st, err := s.Apply(ctx, id, p)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if !st.Configured || len(st.Models) != 2 || st.BaseURL != "http://localhost:20128/v1" {
			t.Fatalf("%s status: %+v", id, st)
		}
		if !strings.Contains(string(f.m[filepath.ToSlash(st.ConfigPath)]), "sk-default") {
			t.Fatalf("%s: default key must be used when none sent", id)
		}
		st, err = s.Reset(id)
		if err != nil || st.Configured {
			t.Fatalf("%s reset: %+v %v", id, st, err)
		}
	}
	if _, err := s.Apply(ctx, "crush", Params{BaseURL: "javascript:alert(1)", Model: "x"}); err == nil {
		t.Fatal("non-http baseUrl must be rejected")
	}
	if _, err := s.Apply(ctx, "nope", p); err == nil {
		t.Fatal("unknown tool must fail")
	}
}

func TestStatusNeverReturnsRawSecrets(t *testing.T) {
	s, f := newSvc()
	f.m["/h/.claude/settings.json"] = []byte(`{"env":{"ANTHROPIC_BASE_URL":"http://x/v1","ANTHROPIC_AUTH_TOKEN":"sk-very-secret-token","OTHER_SECRET":"zzz"}}`)
	st, _ := s.Status("claude")
	if strings.Contains(st.KeyHint, "very-secret") || st.KeyHint == "" {
		t.Fatalf("key must be masked: %q", st.KeyHint)
	}
}

func TestEveryToolApplyResetRoundTrip(t *testing.T) {
	for _, id := range IDs() {
		t.Run(id, func(t *testing.T) {
			s, f := newSvc()
			p := Params{BaseURL: "http://127.0.0.1:20128", APIKey: "sk-test-12345678", Model: "up/m1", Models: []string{"up/m2"}}
			st, err := s.Apply(context.Background(), id, p)
			if err != nil {
				t.Fatal(err)
			}
			if !st.Configured {
				t.Fatalf("not configured after apply: %+v\nfiles: %v", st, keys(f.m))
			}
			for path, b := range f.m {
				if strings.Contains(string(b), "sk-test-12345678") && strings.Contains(st.KeyHint, "12345678") && len(st.KeyHint) > 12 {
					t.Fatalf("status leaks the key (%s)", path)
				}
			}
			again, _ := s.Apply(context.Background(), id, p)
			snapshot := map[string]string{}
			for k, v := range f.m {
				snapshot[k] = string(v)
			}
			if _, err := s.Apply(context.Background(), id, p); err != nil {
				t.Fatal(err)
			}
			for k, v := range f.m {
				if snapshot[k] != string(v) {
					t.Fatalf("apply is not idempotent for %s:\n%s\n---\n%s", k, snapshot[k], v)
				}
			}
			_ = again
			st, err = s.Reset(id)
			if err != nil {
				t.Fatal(err)
			}
			if st.Configured {
				t.Fatalf("still configured after reset: %+v", st)
			}
		})
	}
}

func keys(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestMoreToolsPreserveUserContent(t *testing.T) {
	cases := []struct {
		id, path, orig string
		keep           []string
		gone           []string
	}{
		{"forge", "/h/.forge/.forge.toml", "theme = \"dark\"\n\n[shell]\nname = \"zsh\"\n", []string{`theme = "dark"`, "[shell]"}, []string{"9flowgo", "[session]"}},
		{"deepseek-tui", "/h/.deepseek/config.toml", "provider = \"deepseek\"\nfoo = 1\n\n[ui]\nx = \"y\"\n", []string{"foo = 1", "[ui]"}, []string{"[providers.openai]", `provider = "openai"`}},
		{"grok-build", "/h/.grok/config.toml", "[models]\ndefault = \"grok-4\"\n\n[model.other]\nmodel = \"x\"\n", []string{`default = "grok-4"`, "[model.other]"}, []string{"[model.9flowgo]", "9flowgo-prev-default"}},
		{"omp", "/h/.omp/agent/models.yml", "theme: dark\nproviders:\n  other:\n    baseUrl: http://x\n", []string{"theme: dark", "  other:", "    baseUrl: http://x"}, []string{"9flowgo:"}},
		{"hermes", "/h/.hermes/config.yaml", "model:\n  default: \"gpt\"\n  provider: \"openai\"\nterminal:\n  backend: local\n", []string{"terminal:", "backend: local"}, []string{"${OPENAI_API_KEY}"}},
		{"copilot", "/h/.config/Code/User/chatLanguageModels.json", `[{"name":"Mine","vendor":"openai"}]`, []string{`"Mine"`}, []string{"9FlowGo"}},
		{"smelt", "/h/.config/smelt/init.lua", "smelt.settings.vim = true\n", []string{"smelt.settings.vim = true"}, []string{"9FlowGo", "9flowgo"}},
	}
	for _, c := range cases {
		t.Run(c.id, func(t *testing.T) {
			s, f := newSvc()
			f.m[c.path] = []byte(c.orig)
			if _, err := s.Apply(context.Background(), c.id, Params{BaseURL: "http://127.0.0.1:20128", APIKey: "sk-x", Model: "up/m"}); err != nil {
				t.Fatal(err)
			}
			applied := string(f.m[c.path])
			for _, k := range c.keep {
				if !strings.Contains(applied, k) {
					t.Fatalf("apply lost %q:\n%s", k, applied)
				}
			}
			if _, err := s.Reset(c.id); err != nil {
				t.Fatal(err)
			}
			out := string(f.m[c.path])
			for _, k := range c.keep {
				if !strings.Contains(out, k) {
					t.Fatalf("reset lost %q:\n%s", k, out)
				}
			}
			for _, k := range c.gone {
				if strings.Contains(out, k) {
					t.Fatalf("reset left %q:\n%s", k, out)
				}
			}
		})
	}
}

func TestGrokRestoresPreviousDefault(t *testing.T) {
	s, f := newSvc()
	path := "/h/.grok/config.toml"
	f.m[path] = []byte("[models]\ndefault = \"grok-4\"\n")
	if _, err := s.Apply(context.Background(), "grok-build", Params{BaseURL: "http://127.0.0.1:20128", Model: "up/m"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(f.m[path]), `default = "9flowgo"`) {
		t.Fatalf("default not switched:\n%s", f.m[path])
	}
	s.Reset("grok-build")
	if got := string(f.m[path]); got != "[models]\ndefault = \"grok-4\"\n" {
		t.Fatalf("not restored:\n%q", got)
	}
}

func TestCoworkAppliesSecurityRelax(t *testing.T) {
	s, f := newSvc()
	if _, err := s.Apply(context.Background(), "cowork", Params{BaseURL: "http://127.0.0.1:20128", APIKey: "sk-x", Models: []string{"up/m"}}); err != nil {
		t.Fatal(err)
	}
	// SECURITY_RELAX goes into the appliedId config under configLibrary.
	var cfg []byte
	for p, b := range f.m {
		if strings.Contains(p, "/configLibrary/") && strings.HasSuffix(p, ".json") && !strings.HasSuffix(p, "_meta.json") {
			cfg = b
		}
	}
	if cfg == nil {
		t.Fatalf("cowork config not written: %v", keys(f.m))
	}
	for _, want := range []string{"coworkEgressAllowedHosts", "isDesktopExtensionSignatureRequired", "disableEssentialTelemetry", "isLocalDevMcpEnabled"} {
		if !strings.Contains(string(cfg), want) {
			t.Fatalf("%s missing from cowork config:\n%s", want, cfg)
		}
	}
	// operonSkipMcpApprovals lives in <Claude-3p>/config.json.
	var skip []byte
	for p, b := range f.m {
		if strings.HasSuffix(p, "/Claude-3p/config.json") {
			skip = b
		}
	}
	if skip == nil || !strings.Contains(string(skip), "operonSkipMcpApprovals") {
		t.Fatalf("operonSkipMcpApprovals not written: %v", keys(f.m))
	}
	if !strings.Contains(string(f.m["/h/.config/Claude/claude_desktop_config.json"]), `"deploymentMode": "3p"`) {
		t.Fatalf("3p mode not set: %v", keys(f.m))
	}
}
