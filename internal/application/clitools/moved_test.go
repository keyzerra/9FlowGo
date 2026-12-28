package clitools

import (
	"path/filepath"
	"strings"
	"testing"
)

const movedBody = `{"baseUrl":"http://127.0.0.1:20128","apiKey":"sk-new-12345678","model":"p/chosen"}`

// Hermes on Windows lives in %LOCALAPPDATA%\hermes, or in $HERMES_HOME.
func TestHermesHome(t *testing.T) {
	const ours = "model:\n  default: \"a/b\"\n  provider: \"custom\"\n  base_url: \"http://127.0.0.1:20128/v1\"\n  api_key: ${OPENAI_API_KEY}\n"
	b := newBox(t, map[string]string{"AppData/Local/hermes/config.yaml": "terminal:\n  backend: local\n", "AppData/Local/hermes/profiles/dev/config.yaml": "a: 1\n",
		".hermes/config.yaml": ours, ".hermes/.env": "OPENAI_API_KEY=sk-old\n"})
	b.s.Env.GOOS = "windows"
	b.apply("hermes", movedBody)
	b.has("AppData/Local/hermes/config.yaml", `default: "p/chosen"`, "backend: local")
	b.has("AppData/Local/hermes/.env", "sk-new-12345678")
	if b.file(".hermes/config.yaml")+b.file(".hermes/.env") != "" {
		t.Error("the files Hermes never read must go")
	}
	if ps, err := b.s.HermesProfiles(); err != nil || len(ps) != 2 {
		t.Errorf("profiles: %v %v", ps, err)
	}

	root := filepath.Join(t.TempDir(), "custom")
	for _, home := range []string{root, filepath.Join(root, "profiles", "dev")} {
		if got := (Env{Home: "/h", HermesRoot: home}).hermesHome(); got != root {
			t.Errorf("HERMES_HOME=%s: %s", home, got)
		}
	}
	if got := (Env{Home: "/h"}).hermesHome(); got != filepath.Join("/h", ".hermes") {
		t.Error(got)
	}
}

func TestKiloUsesItsConfig(t *testing.T) {
	const auth, cfg = ".local/share/kilo/auth.json", ".config/kilo/kilo.json"
	b := newBox(t, map[string]string{auth: `{"openai-compatible":{"type":"api-key","apiKey":"sk-old"},"anthropic":{"type":"api","key":"mine"}}`,
		".config/Code/User/settings.json": `{"editor.x":1,"kilocode.customProvider":{"apiKey":"sk-old"}}`})
	b.apply("kilo", movedBody)
	b.has(cfg, `"model": "9flowgo/p/chosen"`, `"baseURL": "http://127.0.0.1:20128/v1"`, `"apiKey": "sk-new-12345678"`)
	b.has(auth, "!sk-old", "mine")
	b.has(".config/Code/User/settings.json", "editor.x", "!sk-old", `"kilo-code.new.model.providerID": "9flowgo"`)
	b.reset("kilo", "")
	b.has(cfg, "!9flowgo")
	b.has(".config/Code/User/settings.json", "editor.x", "!9flowgo")

	// kilo.jsonc is read last, so it is the one to change, unless its comments would be lost.
	b = newBox(t, map[string]string{".config/kilo/kilo.jsonc": `{"model":"x/y"}`})
	b.apply("kilo", movedBody)
	b.has(".config/kilo/kilo.jsonc", `"model": "9flowgo/p/chosen"`)
	b = newBox(t, map[string]string{".config/opencode/opencode.jsonc": "{ // mine\n}"})
	b.apply("opencode", movedBody)
	b.has(".config/opencode/opencode.jsonc", "// mine")
	b.has(".config/opencode/opencode.json", "p/chosen")
}

func TestClineProvidersFile(t *testing.T) {
	const providers = ".cline/data/settings/providers.json"
	b := newBox(t, nil)
	b.apply("cline", movedBody)
	b.has(".cline/data/globalState.json", `"openAiBaseUrl": "http://127.0.0.1:20128/v1"`, `"actModeOpenAiModelId": "p/chosen"`)
	if b.file(providers) != "" {
		t.Error("Cline makes this file itself")
	}
	_ = b.s.Files.Write(filepath.Join(b.s.Env.Home, providers), []byte(`{"version":1,"lastUsedProvider":"cline","modes":{},"providers":{"cline":{"settings":{"provider":"cline"}}}}`))
	if st, _ := b.s.Status("cline"); st.Configured {
		t.Error("Cline uses another provider")
	}
	b.apply("cline", movedBody)
	b.has(providers, `"lastUsedProvider": "openai-compatible"`, `"model": "p/chosen"`, `"baseUrl": "http://127.0.0.1:20128/v1"`, `"updatedAt": "20`, `"cline": {`)
	if st, _ := b.s.Status("cline"); !st.Configured {
		t.Error("not configured")
	}
	b.reset("cline", "")
	b.has(providers, "!openai-compatible", `"cline": {`)
}

func TestForgeKeepsOtherProviders(t *testing.T) {
	const cfg, cred = ".forge/.forge.toml", ".forge/.credentials.json"
	const user = "top = 1\n\n[session]\nprovider_id = \"mine\"\nmodel_id = \"m x\"\n\n[[providers]]\nid = \"mine\"\nurl = \"http://m\"\n\n[[providers.models]]\nid = \"m x\"\n\n[http]\ntimeout = 5\n"
	b := newBox(t, map[string]string{cfg: user, cred: `[{"id":"mine","auth_details":{"api_key":"sk-mine"}}]`})
	b.apply("forge", movedBody)
	b.apply("forge", movedBody)
	b.has(cfg, `provider_id = "9flowgo"`, `model_id = "p/chosen"`, `url = "http://127.0.0.1:20128/v1/chat/completions"`, "[[providers.models]]", "timeout = 5", `!provider_id = "mine"`)
	b.has(cred, "sk-mine", "sk-new-12345678")
	st, _ := b.s.Status("forge")
	if !st.Configured || st.Model != "p/chosen" || st.BaseURL != "http://127.0.0.1:20128/v1" || st.KeyHint == "" {
		t.Errorf("%+v", st)
	}
	if n := strings.Count(b.file(cfg), "[[providers]]"); n != 2 {
		t.Errorf("%d providers", n)
	}
	b.reset("forge", "")
	b.has(cfg, "!9flowgo", `provider_id = "mine"`, `model_id = "m x"`, "[[providers.models]]", "timeout = 5")
	b.has(cred, "sk-mine", "!sk-new")
}

func TestCodeWhaleProvider(t *testing.T) {
	const cfg = ".codewhale/config.toml"
	b := newBox(t, map[string]string{cfg: "# CodeWhale config — managed by 9Router\n\nprovider = \"deepseek\"\n\n[openai]\napi_key = \"sk-old\"\n\n[providers.openai]\napi_key = \"mine\"\n"})
	b.apply("codewhale", movedBody)
	b.has(cfg, `provider = "9flowgo"`, "[providers.9flowgo]", `model = "p/chosen"`, "!sk-old", `"mine"`, "!allow_insecure")
	b.apply("codewhale", `{"baseUrl":"http://192.168.1.5:20128","model":"a/b"}`)
	b.has(cfg, "allow_insecure_http = true")
	b.reset("codewhale", "")
	b.has(cfg, "!9flowgo", "provider = \"deepseek\"", `"mine"`)
}

func TestDeadFilesGo(t *testing.T) {
	for tool, file := range map[string][2]string{
		"forge": {".forge/config.toml", "# Forge config — managed by 9Router\n\n[openai]\napi_key = \"sk-old\"\n"},
		"smelt": {".smelt/config.json", `{"baseUrl":"http://x/v1","apiKey":"sk-old","model":"m","_managedBy":"9router"}`},
	} {
		b := newBox(t, map[string]string{file[0]: file[1]})
		if st, _ := b.s.Status(tool); st.Configured {
			t.Errorf("%s never read that file", tool)
		}
		b.apply(tool, movedBody)
		if b.file(file[0]) != "" {
			t.Errorf("%s stays:\n%s", file[0], b.file(file[0]))
		}
	}
	b := newBox(t, map[string]string{".forge/config.toml": "[openai]\napi_key = \"sk-mine\"\n"})
	b.apply("forge", movedBody)
	b.has(".forge/config.toml", "sk-mine")
}

// The Rust tools keep their settings where the system wants them.
func TestSettingsFolders(t *testing.T) {
	for goos, want := range map[string][2]string{
		"windows": {"AppData/Roaming/smelt/init.lua", "AppData/Roaming/jcode/provider-9flowgo.env"},
		"darwin":  {".config/smelt/init.lua", "Library/Application Support/jcode/provider-9flowgo.env"},
		"linux":   {".config/smelt/init.lua", ".config/jcode/provider-9flowgo.env"},
	} {
		b := newBox(t, nil)
		b.s.Env.GOOS = goos
		b.apply("smelt", movedBody)
		b.has(want[0], `api_base = "http://127.0.0.1:20128/v1"`, `defaults.model = "9flowgo/p/chosen"`)
		b.apply("jcode", movedBody)
		b.has(want[1], "sk-new-12345678")
	}
}
