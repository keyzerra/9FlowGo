package clitools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// dirStore is Files on a temporary home directory.
type dirStore struct{ home string }

func (dirStore) Read(p string) ([]byte, bool, error) {
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	return b, err == nil, err
}
func (d dirStore) Write(p string, b []byte) error {
	if !strings.HasPrefix(p, d.home) {
		return errors.New("write outside the test home: " + p)
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	return os.WriteFile(p, b, 0o600)
}
func (dirStore) OnPath(string) bool    { return false }
func (dirStore) Remove(p string) error { return os.Remove(p) }
func (dirStore) List(dir string) (names []string, dirs map[string]bool, err error) {
	dirs = map[string]bool{}
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		names, dirs[e.Name()] = append(names, e.Name()), e.IsDir()
	}
	return names, dirs, nil
}

type box struct {
	t *testing.T
	s *Service
}

func newBox(t *testing.T, files map[string]string) box {
	home := t.TempDir()
	b := box{t, &Service{Env: Env{Home: home}, Files: dirStore{home}, DefaultKey: func(context.Context) string { return "sk-default" }}}
	for p, text := range files {
		if err := b.s.Files.Write(filepath.Join(home, p), []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	return b
}

func (b box) file(p string) string {
	raw, _ := os.ReadFile(filepath.Join(b.s.Env.Home, p))
	return string(raw)
}

// has checks that every text is (or with "!" is not) in the file.
func (b box) has(p string, want ...string) {
	b.t.Helper()
	text := b.file(p)
	for _, w := range want {
		no := strings.HasPrefix(w, "!")
		if strings.Contains(text, strings.TrimPrefix(w, "!")) == no {
			b.t.Errorf("%s: want %q in\n%s", p, w, text)
		}
	}
}

func (b box) post(tool, body string) (map[string]any, error) {
	b.t.Helper()
	var in DashboardInput
	if err := json.Unmarshal([]byte(body), &in); err != nil {
		b.t.Fatal(err)
	}
	var servers []MCPServer
	servers = append(servers, in.Plugins...)
	return b.s.DashboardApply(b.t.Context(), tool, in, servers)
}

func (b box) apply(tool, body string) map[string]any {
	b.t.Helper()
	out, err := b.post(tool, body)
	if err != nil {
		b.t.Fatalf("%s: %v", tool, err)
	}
	return out
}

func (b box) reset(tool, model string) map[string]any {
	b.t.Helper()
	out, err := b.s.DashboardReset(tool, model)
	if err != nil {
		b.t.Fatalf("%s: %v", tool, err)
	}
	return out
}

func TestCodexSubagentAndAuth(t *testing.T) {
	const path, auth = ".codex/config.toml", ".codex/auth.json"
	b := newBox(t, map[string]string{path: "[agents]\nmax_threads = 4\n\n[agents.subagent]\nmodel = \"old\"\n", auth: `{"OPENAI_API_KEY":"sk-mine"}`})
	b.apply("codex", `{"baseUrl":"http://x","apiKey":"sk-r","model":"a/b","subagentModel":"a/s"}`)
	b.has(path, `default_subagent_model = "a/s"`, "max_threads = 4", "![agents.subagent]", "[model_providers.9flowgo.http_headers]\nAuthorization = \"Bearer sk-r\"")
	b.reset("codex", "")
	b.has(path, "max_threads = 4", "!subagent", "!9flowgo")
	b.has(auth, "sk-mine") // the user's own key
	b.apply("codex", `{"baseUrl":"http://x","apiKey":"sk-r","model":"a/b"}`)
	_ = b.s.Files.Write(filepath.Join(b.s.Env.Home, auth), []byte(`{"OPENAI_API_KEY":"sk-r","auth_mode":"apikey"}`))
	b.reset("codex", "")
	if b.file(auth) != "" {
		t.Error("the router's key must leave auth.json")
	}
}

func TestOpenCodeModelsKeepOrder(t *testing.T) {
	const path = ".config/opencode/opencode.json"
	b := newBox(t, nil)
	b.apply("opencode", `{"baseUrl":"http://x","models":["a/1","b/2"],"activeModel":"b/2"}`)
	b.has(path, `"model": "9flowgo/b/2"`, `"model": "9flowgo/a/1"`, `"apiKey": "sk-default"`)
	st, _ := b.s.DashboardStatus("opencode")
	if ms := st["opencode"].(map[string]any)["models"].([]string); strings.Join(ms, " ") != "a/1 b/2" {
		t.Errorf("order %v", ms)
	}
	b.reset("opencode", "b/2")
	b.has(path, `"model": "9flowgo/a/1"`, "!explorer", "!b/2")
	if out, err := b.s.ClearOpenCodeModel(true); err != nil || out["success"] != true {
		t.Error(out, err)
	}
	b.has(path, `"model": ""`)
}

func TestHermesProfilesAndForeignBlocks(t *testing.T) {
	const cfg = ".hermes/config.yaml"
	b := newBox(t, map[string]string{cfg: "a: 1\n", ".hermes/.env": "OPENAI_API_KEY=mine\n",
		".hermes/profiles/dev/config.yaml": "model:\n  default: \"g\"\n  provider: \"openai\"\ndelegation:\n  model: \"d\"\n  provider: \"custom\"\n  base_url: \"https://t.example/v1\"\n"})
	if _, err := b.s.ForHermesProfile("nope"); !errors.Is(err, shared.ErrNotFound) {
		t.Errorf("a missing profile must not be made: %v", err)
	}
	b.apply("hermes", `{"baseUrl":"http://localhost:1","model":"a/b"}`)
	b.has(cfg, "model:\n  default: \"a/b\"", "a: 1")
	b.has(".hermes/.env", "OPENAI_API_KEY=mine") // no key was sent
	b.reset("hermes", "")
	b.has(cfg, "a: 1", "!custom")
	b.has(".hermes/.env", "OPENAI_API_KEY=mine")

	dev, err := b.s.ForHermesProfile("dev")
	if err != nil {
		t.Fatal(err)
	}
	out, err := dev.DashboardReset("hermes", "")
	if err != nil || at(out, "removed", "delegation") != true || at(out, "removed", "model") != false {
		t.Errorf("reset: %v %v", out, err)
	}
	b.has(".hermes/profiles/dev/config.yaml", `provider: "openai"`, "!delegation")

	fresh := newBox(t, nil)
	fresh.apply("hermes", `{"baseUrl":"http://x","audio":{"enabled":true,"model":"g/w"}}`)
	fresh.has(cfg, `model: "g/w"`, "!default:")
}

func TestPiModelEntries(t *testing.T) {
	const path = ".pi/models.json"
	b := newBox(t, map[string]string{path: `{"providers":{"9router":{"apiKey":"sk-keep","models":[{"id":"a","name":"My A","cost":{"input":1},"contextWindow":123}]}}}`})
	b.apply("pi", `{"baseUrl":"http://x","apiKey":"","models":[{"id":"a","name":"a","input":["text","video"],"thinkingLevelMap":{"off":"none","zz":"q","max":null}},"b",{"id":"c","maxTokens":-1}]}`)
	b.has(path, "sk-keep", `"name": "My A"`, `"contextWindow": 123`, `"cost"`, "!video", "!zz", `"max": null`, `"id": "b"`, "!-1")
	if b.file(".pi/agent/models.json") != "" {
		t.Error("the file in use must be edited, not a second one")
	}
	b.reset("pi", "")
	b.has(path, "!providers")
}

func TestResetRemovesFilesThatHeldOnlyOurs(t *testing.T) {
	for tool, path := range map[string]string{"forge": ".forge/.forge.toml", "codewhale": ".codewhale/config.toml", "smelt": ".config/smelt/init.lua", "omp": ".omp/agent/models.yml"} {
		b := newBox(t, nil)
		b.apply(tool, `{"baseUrl":"http://x","apiKey":"k"}`)
		if st, _ := b.s.DashboardStatus(tool); st["has9Router"] != true {
			t.Errorf("%s: %v", tool, st)
		}
		b.reset(tool, "")
		if st, _ := b.s.DashboardStatus(tool); st["installed"] != false {
			t.Errorf("%s still counts as installed: %v", tool, st)
		}
		if b.file(path) != "" {
			t.Errorf("%s stays", path)
		}
	}
}

func TestOnlyLocalEndpointsAreOurs(t *testing.T) {
	b := newBox(t, map[string]string{".cline/data/globalState.json": `{"actModeApiProvider":"openai","openAiBaseUrl":"https://api.openai.com"}`,
		".forge/.forge.toml": "[[providers]]\nid = \"mine\"\nurl = \"https://api.openai.com/v1/chat/completions\"\n"})
	for _, tool := range []string{"cline", "forge"} {
		if st, _ := b.s.DashboardStatus(tool); st["installed"] != true || st["has9Router"] != false {
			t.Errorf("%s: %v", tool, st)
		}
	}
	b.apply("jcode", `{"baseUrl":"http://x","apiKey":"k","models":["a/b"]}`)
	st, _ := b.s.DashboardStatus("jcode")
	if at(st, "config", "providers", ProviderKey, "default_model") != "a/b" { // the page selects it
		t.Errorf("jcode: %v", st)
	}
	if _, err := b.post("crush", `{}`); err == nil || !strings.Contains(err.Error(), "baseUrl is required") || !ErrorObject("crush") {
		t.Errorf("crush: %v", err)
	}
}

func TestCoworkKeepsDeploymentMode(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	const desktop = ".config/Claude/claude_desktop_config.json"
	b := newBox(t, map[string]string{desktop: `{"deploymentMode":"3p","mcpServers":{"browsermcp":{},"mine":{}}}`,
		".config/Claude/configLibrary/_meta.json": `{"appliedId":"` + id + `","entries":[]}`, ".config/Claude-3p/config.json": `{"q":1}`})
	out := b.apply("cowork", `{"baseUrl":"http://x/v1","apiKey":"k","models":["a/b"],"plugins":[{"name":"exa","url":"https://e.example/mcp","toolNames":["exa-find"]}]}`)
	if out["bootstrapped"] != false || at(out, "skipApprovals", "written") != 1 {
		t.Errorf("applied: %v", out)
	}
	const cfg = ".config/Claude-3p/configLibrary/" + id + ".json"
	b.has(cfg, `"inferenceGatewayBaseUrl": "http://x/v1"`, `"find": "allow"`, `"exa-find": "allow"`)
	b.has(".config/Claude-3p/config.json", `"exa": true`, `"q": 1`)
	b.has(desktop, "!browsermcp", "mine")
	b.reset("cowork", "")
	b.has(cfg, "!inference")
	b.has(desktop, `"deploymentMode": "3p"`) // the user's own choice of mode
}

func TestCodexProfilesListEveryFile(t *testing.T) {
	b := newBox(t, map[string]string{".codex/Zed.config.toml": "model = 'q/z'\n", ".codex/abc.config.toml": "model = \"m\"\n", ".codex/config.toml": ""})
	ps, err := b.s.CodexProfiles()
	if err != nil || len(ps) != 2 || ps[0].Name != "abc" || ps[1].Model != "q/z" {
		t.Errorf("%v %v", ps, err)
	}
}

func TestNoLimitsOnModelsAndServers(t *testing.T) {
	b := newBox(t, nil)
	var ids, servers []string
	for i := range 300 {
		ids = append(ids, fmt.Sprintf(`"p/m%d"`, i))
		servers = append(servers, fmt.Sprintf(`{"name":"s%d","url":"https://e.example/%d"}`, i, i))
	}
	b.apply("opencode", `{"baseUrl":"http://x","models":[`+strings.Join(ids, ",")+`]}`)
	b.has(".config/opencode/opencode.json", `"p/m299"`)
	out := b.apply("cowork", `{"baseUrl":"http://x","apiKey":"k","models":["a"],"plugins":[`+strings.Join(servers, ",")+`]}`)
	if at(out, "skipApprovals", "written") != 300 {
		t.Error(out)
	}
}

// An older version kept the router's key in auth.json only.
func TestCodexResetClearsOldLayoutKey(t *testing.T) {
	b := newBox(t, map[string]string{".codex/config.toml": "model = \"m\"\nmodel_provider = \"9router\"\n", ".codex/auth.json": `{"OPENAI_API_KEY":"sk-old"}`})
	b.reset("codex", "")
	if b.file(".codex/auth.json") != "" {
		t.Error("the old key must go")
	}
}
