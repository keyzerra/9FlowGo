package clitools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func apply(t *testing.T, s *Service, name, body string) map[string]any {
	t.Helper()
	var in DashboardInput
	if err := json.Unmarshal([]byte(body), &in); err != nil {
		t.Fatal(err)
	}
	out, err := s.DashboardApply(context.Background(), name, in, nil)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return out
}

func TestHermesRolesAndAudio(t *testing.T) {
	s, f := newSvc()
	const path = "/h/.hermes/config.yaml"
	const own = "# mine\nstt:\n  language: id\nauxiliary:\n  title:\n    model: keep\n"
	f.m[path] = []byte(own)
	apply(t, s, "hermes", `{"baseUrl":"http://localhost:1","selections":[{"role":"default","model":"a/b"},{"role":"vision","model":"a/v"}],"audio":{"enabled":true,"model":"o/w"}}`)
	set, configured, stt := hermesSettings(string(f.m[path]))
	aux := set["auxiliary"].(map[string]any)
	if !configured || !stt || at(aux, "vision", "model") != "a/v" || at(aux, "title", "model") != "keep" {
		t.Fatalf("applied:\n%s", f.m[path])
	}
	apply(t, s, "hermes", `{"baseUrl":"http://localhost:1","audio":{"enabled":false}}`)
	if doc := string(f.m[path]); !strings.Contains(doc, "language: id") || strings.Contains(doc, "o/w") || !strings.Contains(doc, `"a/b"`) {
		t.Fatalf("audio off:\n%s", doc)
	}
	if _, err := s.DashboardReset("hermes", ""); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(f.m[path])); got != strings.TrimSpace(own) {
		t.Fatalf("reset must give the user's file back:\n%s", got)
	}
}

func TestGrokSubagentsRestore(t *testing.T) {
	s, f := newSvc()
	const path = "/h/.grok/config.toml"
	f.m[path] = []byte("[models]\ndefault = \"mine\"\n\n[subagents.models]\nexplore = \"own\"\n")
	apply(t, s, "grok-build", `{"baseUrl":"http://localhost:1","apiKey":"sk-abcdefgh12345","model":"a/b","subagentModels":{"explore":{"model":"a/x"},"plan":"a/p"}}`)
	set := grokSettings(f.m[path])
	if at(set, "subagentModels", "explore", "model") != "a/x" || at(set, "subagentModels", "plan", "model") != "a/p" {
		t.Fatalf("applied:\n%s", f.m[path])
	}
	if raw, _ := json.Marshal(set); strings.Contains(string(raw), "sk-abcdefgh12345") {
		t.Fatal("the key must be masked")
	}
	if _, err := s.DashboardReset("grok-build", ""); err != nil {
		t.Fatal(err)
	}
	if doc := string(f.m[path]); !strings.Contains(doc, `explore = "own"`) || !strings.Contains(doc, `default = "mine"`) || strings.Contains(doc, "9flowgo") {
		t.Fatalf("reset:\n%s", doc)
	}
}

func TestClaudeCompactModel(t *testing.T) {
	s, f := newSvc()
	const path = "/h/.claude/settings.json"
	f.m[path] = []byte(`{"env":{"ANTHROPIC_CUSTOM_HEADERS":"x-a: b"},"precomputeCompactionEnabled":true}`)
	apply(t, s, "claude", `{"env":{"ANTHROPIC_BASE_URL":"http://localhost:1"},"compactModel":"a/cheap"}`)
	st, _ := s.DashboardStatus("claude")
	if st["compactModel"] != "a/cheap" || !strings.Contains(string(f.m[path]), `x-a: b\nx-9flowgo-compact-model: a/cheap`) {
		t.Fatalf("applied:\n%s", f.m[path])
	}
	apply(t, s, "claude", `{"env":{},"compactModel":""}`)
	if doc := string(f.m[path]); strings.Contains(doc, "compact") || !strings.Contains(doc, `"precomputeCompactionEnabled": true`) || strings.Contains(doc, "HINT") {
		t.Fatalf("off:\n%s", doc)
	}
	for m, want := range map[string]bool{"a/b": true, "a,b": false, "": false, " [1m]": false, "a\nb": false} {
		if ValidCompactModel(m) != want {
			t.Errorf("ValidCompactModel(%q) = %v", m, !want)
		}
	}
}
