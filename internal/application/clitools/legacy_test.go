package clitools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var toLegacy = strings.NewReplacer("9flowgo", "9router", "9FlowGo", "9Router", "9FLOWGO", "9ROUTER")

// tree reads every file under dir, by relative path.
func tree(t *testing.T, dir string) map[string]string {
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		out[rel] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func noLegacy(t *testing.T, when string, files map[string]string) {
	for p, s := range files {
		if strings.Contains(strings.ToLower(p+s), "9router") {
			t.Errorf("%s left 9router in %s:\n%s", when, p, s)
		}
	}
}

// A config made under the 9router name reads the same, moves to the new name
// on Apply, and is cleaned by Reset.
func TestLegacyConfigs(t *testing.T) {
	ctx := context.Background()
	for _, tl := range tools {
		switch tl.id {
		case "cowork", // names no provider
			"forge", "smelt", "codewhale": // see TestDeadFilesGo
			continue
		}
		t.Run(tl.id, func(t *testing.T) {
			p := func() Params {
				return Params{BaseURL: "http://127.0.0.1:20128", APIKey: "sk-1234567890", Model: "up/m", Models: []string{"up/m", "up/n"},
					Subagents: map[string]ModelChoice{"explore": {Model: "up/s"}}}
			}
			now := newBox(t, nil)
			want, err := now.s.Apply(ctx, tl.id, p())
			if err != nil {
				t.Fatal(err)
			}
			current, old := tree(t, now.s.Env.Home), map[string]string{}
			noLegacy(t, "a new config", current)
			for f, s := range current {
				old[toLegacy.Replace(f)] = toLegacy.Replace(s)
			}
			b := newBox(t, old)
			got, _ := b.s.Status(tl.id)
			if got.Configured != want.Configured || got.BaseURL != want.BaseURL || got.Model != want.Model || got.KeyHint != want.KeyHint || strings.Join(got.Models, " ") != strings.Join(want.Models, " ") {
				t.Fatalf("status of the old config:\n got %+v\nwant %+v", got, want)
			}
			if _, err := b.s.Apply(ctx, tl.id, p()); err != nil {
				t.Fatal(err)
			}
			moved := tree(t, b.s.Env.Home)
			noLegacy(t, "Apply", moved)
			if len(moved) != len(current) {
				t.Errorf("files: %d, want %d", len(moved), len(current))
			}
			for f, s := range current {
				if moved[f] != s {
					t.Errorf("%s after Apply:\n%s\nwant:\n%s", f, moved[f], s)
				}
			}
			r := newBox(t, old)
			if st, err := r.s.Reset(tl.id); err != nil || st.Configured {
				t.Fatalf("reset: %+v %v", st, err)
			}
			noLegacy(t, "Reset", tree(t, r.s.Env.Home))
		})
	}
}

// What names the provider elsewhere follows it; other text stays.
func TestLegacyReferences(t *testing.T) {
	ctx := context.Background()
	p := Params{BaseURL: "http://127.0.0.1:20128", APIKey: "sk-1", Model: "a/b"}
	b := newBox(t, map[string]string{
		".codex/config.toml":             "model_provider = \"9router\"\n\n[model_providers.9router]\nname = \"9Router\"\n\n[profiles.own]\nmodel_provider = \"9router\"\n",
		".codex/work.config.toml":        "# codex -p work\nmodel = \"a/b\"\nmodel_provider = \"9router\"\n",
		".config/opencode/opencode.json": `{"instructions":["9router/README.md"],"mcp":{"9router":{"url":"x"}},"provider":{"9router":{"npm":"mine","models":{"a/b":{}}}},"agent":{"own":{"model":"9router/a/b"}}}`,
		".pi/agent/models.json":          `{"providers":{"9router":{"baseUrl":"http://127.0.0.1:20128/v1"}}}`,
		".pi/agent/settings.json":        `{"defaultProvider":"9router","theme":"dark"}`,
		".omp/agent/models.yml":          "providers:\n  9router:\n    baseUrl: x\n",
		".omp/agent/config.yml":          "modelRoles:\n  default: 9router/a/b\n",
		".claude/settings.json":          `{"_9routerCompactRestore":{"hints":"0"},"env":{"ANTHROPIC_CUSTOM_HEADERS":"x-9router-compact-model: a/cheap"}}`,
	})
	if pr, _ := b.s.SaveCodexProfile("early", "a/b"); pr.Name == "" || !strings.Contains(b.file(".codex/early.config.toml"), `"9router"`) {
		t.Fatal("a profile must use the provider config.toml has")
	}
	if own := b.s.OwnCodexProfiles(); len(own) != 2 {
		t.Fatalf("own profiles: %v", own)
	}
	for _, id := range []string{"codex", "opencode", "pi", "omp"} {
		if _, err := b.s.Apply(ctx, id, p); err != nil {
			t.Fatal(id, err)
		}
	}
	b.has(".codex/config.toml", "!9router", "[profiles.own]\nmodel_provider = \"9flowgo\"")
	b.has(".codex/work.config.toml", `model_provider = "9flowgo"`)
	b.has(".codex/early.config.toml", `model_provider = "9flowgo"`)
	b.has(".config/opencode/opencode.json", "9router/README.md", `"9router": {`, `"npm": "mine"`, `"model": "9flowgo/a/b"`, `!"9router/a/b"`)
	b.has(".pi/agent/settings.json", `"defaultProvider": "9flowgo"`, `"theme": "dark"`)
	b.has(".omp/agent/config.yml", "default: 9flowgo/a/b")
	if st, _ := b.s.DashboardStatus("claude"); st["compactModel"] != "a/cheap" {
		t.Fatalf("compact model: %v", st["compactModel"])
	}
	if _, err := b.s.Reset("claude"); err != nil {
		t.Fatal(err)
	}
	b.has(".claude/settings.json", "!9router", "!9flowgo", "!a/cheap")
}

// A 9Router in use next to this app keeps its own entry.
func TestLegacyBesideCurrent(t *testing.T) {
	path := ".codex/config.toml"
	old := "[model_providers.9router]\nname = \"9Router\"\nbase_url = \"http://127.0.0.1:20128/v1\""
	b := newBox(t, map[string]string{path: "model_provider = \"9flowgo\"\n\n" + old + "\n\n[model_providers.9flowgo]\nname = \"9FlowGo\"\n",
		".codex/his.config.toml": "model_provider = \"9router\"\n"})
	if _, err := b.s.Apply(context.Background(), "codex", Params{BaseURL: "http://127.0.0.1:20129", Model: "a/b"}); err != nil {
		t.Fatal(err)
	}
	b.has(path, old, "http://127.0.0.1:20129/v1")
	b.has(".codex/his.config.toml", `"9router"`)
	if _, err := b.s.Reset("codex"); err != nil {
		t.Fatal(err)
	}
	b.has(path, old, "!9flowgo")
}
