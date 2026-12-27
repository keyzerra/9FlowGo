package clitools

import (
	"crypto/rand"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The remaining CLI integrations of the original (cli-tools/*-settings).
// Each keeps the original file layout, so configs written by 9router can be
// read and reset here (legacy.go has their names), but edits are scoped: only the keys
// the router owns change, the rest of the user's file is preserved.

func noV1(base string) string {
	base = strings.TrimRight(base, "/")
	return strings.TrimSuffix(base, "/v1")
}

func firstModel(p Params) (string, error) {
	ms := models(p)
	if len(ms) == 0 {
		return "", fmt.Errorf("model is required")
	}
	return ms[0], nil
}

func parseAny(b []byte) (any, error) {
	if len(strings.TrimSpace(string(b))) == 0 {
		return nil, nil
	}
	v, err := decodeOrdered(b)
	if err != nil {
		v, err = decodeOrdered(trailingComma.ReplaceAll(b, []byte("$1")))
	}
	return v, err
}

func jsonEdit(fn func(o *object) error) func(b []byte) ([]byte, error) {
	return func(b []byte) ([]byte, error) {
		o, err := parseObject(b)
		if err != nil {
			return nil, err
		}
		if err := fn(o); err != nil {
			return nil, err
		}
		return encode(o), nil
	}
}

func jsonApply(fn func(o *object, p Params) error) func(b []byte, p Params) ([]byte, error) {
	return func(b []byte, p Params) ([]byte, error) {
		o, err := parseObject(b)
		if err != nil {
			return nil, err
		}
		if err := fn(o, p); err != nil {
			return nil, err
		}
		return encode(o), nil
	}
}

func jsonStatus(fn func(o *object, st *Status)) func(b []byte, st *Status) error {
	return func(b []byte, st *Status) error {
		o, err := parseObject(b)
		if err != nil {
			return err
		}
		fn(o, st)
		return nil
	}
}

// delEmpty removes o[k] when it is an empty object.
func delEmpty(o *object, k string) {
	if c := o.child(k, false); c != nil && c.len() == 0 {
		o.del(k)
	}
}

// ---------------- dotenv (KEY=value lines) ----------------

func envQuote(v string) string {
	if v == "" || strings.ContainsAny(v, " \t#'\"\\$") {
		return string(marshalPlain(v))
	}
	return v
}

func envGet(b []byte, key string) string {
	for _, l := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "export ")), "=")
		if ok && strings.TrimSpace(k) == key {
			v = strings.TrimSpace(v)
			if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') {
				v = tomlValue(v)
			}
			return v
		}
	}
	return ""
}

func envSet(b []byte, key, value string) []byte { return envSetRaw(b, key, envQuote(value)) }

func envSetRaw(b []byte, key, value string) []byte {
	line := key + "=" + value
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines = nil
	}
	for i, l := range lines {
		k, _, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(l), "export "), "=")
		if ok && strings.TrimSpace(k) == key {
			lines[i] = line
			return []byte(strings.Join(lines, "\n") + "\n")
		}
	}
	return []byte(strings.Join(append(lines, line), "\n") + "\n")
}

func envDel(b []byte, key string) []byte {
	var kept []string
	for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		k, _, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(l), "export "), "=")
		if ok && strings.TrimSpace(k) == key {
			continue
		}
		kept = append(kept, l)
	}
	if len(kept) == 0 || (len(kept) == 1 && kept[0] == "") {
		return []byte{}
	}
	return []byte(strings.Join(kept, "\n") + "\n")
}

// ---------------- Cline: ~/.cline/data/{globalState,secrets}.json ----------------

var clineTool = tool{
	id: "cline", name: "Cline", binary: "cline",
	path: func(e Env) string { return filepath.Join(e.Home, ".cline", "data", "globalState.json") },
	status: jsonStatus(func(o *object, st *Status) {
		if o.str("actModeApiProvider") == "openai" || o.str("planModeApiProvider") == "openai" {
			st.BaseURL, st.Model = o.str("openAiBaseUrl"), o.str("openAiModelId")
			st.Configured = ownURL(st.BaseURL)
		}
	}),
	apply: jsonApply(func(o *object, p Params) error {
		m, err := firstModel(p)
		if err != nil {
			return err
		}
		o.set("actModeApiProvider", "openai")
		o.set("planModeApiProvider", "openai")
		o.set("openAiBaseUrl", noV1(p.BaseURL)) // Cline wants the base without /v1
		o.set("openAiModelId", m)
		o.set("planModeOpenAiModelId", m)
		return nil
	}),
	reset: jsonEdit(func(o *object) error {
		if o.str("actModeApiProvider") == "openai" {
			o.del("openAiBaseUrl")
			o.del("openAiModelId")
			o.del("planModeOpenAiModelId")
			o.set("actModeApiProvider", "cline")
			o.set("planModeApiProvider", "cline")
		}
		return nil
	}),
	side: []sideFile{{
		path: func(e Env) string { return filepath.Join(e.Home, ".cline", "data", "secrets.json") },
		status: func(b []byte, st *Status) {
			if o, err := parseObject(b); err == nil {
				st.KeyHint = mask(o.str("openAiApiKey"))
			}
		},
		apply: jsonApply(func(o *object, p Params) error {
			if p.APIKey != "" {
				o.set("openAiApiKey", p.APIKey)
			}
			return nil
		}),
		reset: jsonEdit(func(o *object) error { o.del("openAiApiKey"); return nil }),
	}},
}

// ---------------- Kilo Code: ~/.local/share/kilo/auth.json (+ VS Code) ----------------

var kiloTool = tool{
	id: "kilo", name: "Kilo Code", binary: "kilo",
	path: func(e Env) string { return filepath.Join(e.Home, ".local", "share", "kilo", "auth.json") },
	status: jsonStatus(func(o *object, st *Status) {
		e := o.child("openai-compatible", false)
		if e == nil {
			e = o.child(ProviderKey, false)
		}
		if e != nil {
			st.BaseURL = firstNonEmpty(e.str("baseUrl"), e.str("baseURL"))
			st.Model, st.KeyHint = e.str("model"), mask(e.str("apiKey"))
			st.Configured = ownURL(st.BaseURL)
		}
	}),
	apply: jsonApply(func(o *object, p Params) error {
		m, err := firstModel(p)
		if err != nil {
			return err
		}
		e := newObject()
		e.set("type", "api-key")
		e.set("apiKey", p.APIKey)
		e.set("baseUrl", withV1(p.BaseURL))
		e.set("model", m)
		o.set("openai-compatible", e)
		return nil
	}),
	reset: jsonEdit(func(o *object) error { o.del("openai-compatible"); o.del(ProviderKey); return nil }),
	side: []sideFile{{
		path:     func(e Env) string { return filepath.Join(e.vscodeUser(), "settings.json") },
		optional: true, inDir: true,
		apply: jsonApply(func(o *object, p Params) error {
			c := newObject()
			c.set("name", DisplayName)
			c.set("baseURL", withV1(p.BaseURL))
			c.set("apiKey", p.APIKey)
			o.set("kilocode.customProvider", c)
			m, _ := firstModel(p)
			o.set("kilocode.defaultModel", m)
			return nil
		}),
		reset: jsonEdit(func(o *object) error {
			o.del("kilocode.customProvider")
			o.del("kilocode.defaultModel")
			return nil
		}),
	}},
}

// ---------------- OpenClaw: ~/.openclaw/openclaw.json ----------------

const openclawPrefix = ProviderKey + "/"

func openclawAgentModel(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case *object:
		return t.str("primary")
	}
	return ""
}

var openclawTool = tool{
	id: "openclaw", name: "OpenClaw", binary: "openclaw",
	path: func(e Env) string { return filepath.Join(e.Home, ".openclaw", "openclaw.json") },
	status: jsonStatus(func(o *object, st *Status) {
		if ms := o.child("models", false); ms != nil {
			if pr := ms.child("providers", false); pr != nil {
				if r := pr.child(ProviderKey, false); r != nil {
					st.Configured = true
					st.BaseURL, st.KeyHint = r.str("baseUrl"), mask(r.str("apiKey"))
					arr, _ := r.vals["models"].([]any)
					for _, e := range arr {
						if m, ok := e.(*object); ok {
							st.Models = append(st.Models, m.str("id"))
						}
					}
				}
			}
		}
		if ag := o.child("agents", false); ag != nil {
			if d := ag.child("defaults", false); d != nil {
				if m := d.child("model", false); m != nil {
					st.Model = strings.TrimPrefix(m.str("primary"), openclawPrefix)
				}
			}
		}
	}),
	apply: jsonApply(func(o *object, p Params) error {
		m, err := firstModel(p)
		if err != nil {
			return err
		}
		defaults := o.child("agents", true).child("defaults", true)
		defaults.child("model", true).set("primary", openclawPrefix+m)
		allow := defaults.child("models", true)
		for _, k := range append([]string{}, allow.keys...) {
			if strings.HasPrefix(k, openclawPrefix) {
				allow.del(k)
			}
		}
		all := []string{m}
		seen := map[string]bool{m: true}
		for _, id := range slices.Sorted(maps.Keys(p.AgentModels)) {
			am := p.AgentModels[id]
			if am != "" && !seen[am] {
				seen[am] = true
				all = append(all, am)
			}
		}
		for _, id := range all {
			allow.set(openclawPrefix+id, newObject())
		}
		if list, ok := o.child("agents", true).vals["list"].([]any); ok {
			for _, e := range list {
				a, ok := e.(*object)
				if !ok {
					continue
				}
				if strings.HasPrefix(openclawAgentModel(a.vals["model"]), openclawPrefix) {
					a.del("model")
				}
				if am := p.AgentModels[a.str("id")]; am != "" {
					a.set("model", openclawPrefix+am)
				}
			}
		}
		r := newObject()
		r.set("baseUrl", withV1(p.BaseURL))
		r.set("apiKey", firstNonEmpty(p.APIKey, "your_api_key"))
		r.set("api", "openai-completions")
		var list []any
		for _, id := range all {
			e := newObject()
			e.set("id", id)
			name := id
			if i := strings.LastIndex(id, "/"); i >= 0 && i < len(id)-1 {
				name = id[i+1:]
			}
			e.set("name", name)
			list = append(list, e)
		}
		r.set("models", list)
		o.child("models", true).child("providers", true).set(ProviderKey, r)
		return nil
	}),
	reset: jsonEdit(func(o *object) error {
		if ms := o.child("models", false); ms != nil {
			if pr := ms.child("providers", false); pr != nil {
				pr.del(ProviderKey)
				delEmpty(ms, "providers")
			}
		}
		if ag := o.child("agents", false); ag != nil {
			if d := ag.child("defaults", false); d != nil {
				if allow := d.child("models", false); allow != nil {
					for _, k := range append([]string{}, allow.keys...) {
						if strings.HasPrefix(k, openclawPrefix) {
							allow.del(k)
						}
					}
					delEmpty(d, "models")
				}
				if m := d.child("model", false); m != nil && strings.HasPrefix(m.str("primary"), openclawPrefix) {
					m.del("primary")
				}
			}
			if list, ok := ag.vals["list"].([]any); ok {
				for _, e := range list {
					if a, ok := e.(*object); ok && strings.HasPrefix(openclawAgentModel(a.vals["model"]), openclawPrefix) {
						a.del("model")
					}
				}
			}
		}
		return nil
	}),
}

// ---------------- Hermes: ~/.hermes/config.yaml + .env ----------------

var (
	yamlModelBlock = regexp.MustCompile(`(?m)^model:[ \t]*\r?\n((?:[ \t]+.*\r?\n?|[ \t]*\r?\n)*)`)
	yamlModelLine  = regexp.MustCompile(`(?m)^model:[ \t]*[^\r\n]*\r?\n?`)
	yamlDelegation = regexp.MustCompile(`(?m)^delegation:[ \t]*\r?\n((?:[ \t]+.*\r?\n?|[ \t]*\r?\n)*)`)
)

const hermesKeyEnv = "OPENAI_API_KEY"

func yamlQuote(s string) string { return string(marshalPlain(s)) }

func yamlField(body, key string) string {
	re := regexp.MustCompile(`(?m)^[ \t]+` + regexp.QuoteMeta(key) + `:[ \t]*(.*)$`)
	m := re.FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	v := strings.TrimSpace(m[1])
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') {
		return tomlValue(v)
	}
	return v
}

func hermesBlock(head, model, baseURL string) string {
	key := "default"
	if head == "delegation" {
		key = "model"
	}
	return head + ":\n  " + key + ": " + yamlQuote(model) + "\n  provider: \"custom\"\n  base_url: " +
		yamlQuote(baseURL) + "\n  api_key: ${" + hermesKeyEnv + "}\n"
}

func yamlUpsert(doc string, block *regexp.Regexp, scalar *regexp.Regexp, repl string) string {
	if loc := block.FindStringIndex(doc); loc != nil {
		return doc[:loc[0]] + repl + doc[loc[1]:]
	}
	if scalar != nil {
		if loc := scalar.FindStringIndex(doc); loc != nil {
			return doc[:loc[0]] + repl + doc[loc[1]:]
		}
	}
	if doc != "" && !strings.HasSuffix(doc, "\n") {
		doc += "\n"
	}
	return doc + repl
}

// hermesOurs: a block with the "custom" provider is one the router wrote,
// whatever its endpoint (it may be a tunnel).
func hermesOurs(body string) bool { return yamlField(body, "provider") == "custom" }

var hermesTool = tool{
	id: "hermes", name: "Hermes Agent", binary: "hermes", ownKey: true,
	path: func(e Env) string { return filepath.Join(e.hermesHome(), "config.yaml") },
	status: func(b []byte, st *Status) error {
		if m := yamlModelBlock.FindStringSubmatch(string(b)); m != nil && yamlField(m[1], "provider") == "custom" {
			st.Configured = true
			st.BaseURL, st.Model = yamlField(m[1], "base_url"), yamlField(m[1], "default")
		}
		return nil
	},
	apply: func(b []byte, p Params) ([]byte, error) {
		doc := string(b)
		m, err := firstModel(p)
		switch {
		case err == nil:
			block := hermesBlock("model", m, withV1(p.BaseURL))
			if doc != "" && !yamlModelBlock.MatchString(doc) && !yamlModelLine.MatchString(doc) {
				doc = block + "\n" + doc
			} else {
				doc = yamlUpsert(doc, yamlModelBlock, yamlModelLine, block)
			}
		case p.STTModel == nil: // speech-to-text may be set up on its own
			return nil, err
		}
		if p.SubagentModel != "" {
			doc = yamlUpsert(doc, yamlDelegation, nil, hermesBlock("delegation", p.SubagentModel, withV1(p.BaseURL)))
		}
		doc, err = applyHermesExtras(doc, p)
		return []byte(doc), err
	},
	reset: func(b []byte) ([]byte, error) {
		doc := string(b)
		if m := yamlModelBlock.FindStringSubmatch(doc); m != nil && hermesOurs(m[1]) {
			doc = strings.Replace(doc, m[0], "", 1)
		}
		if m := yamlDelegation.FindStringSubmatch(doc); m != nil && hermesOurs(m[1]) {
			doc = strings.Replace(doc, m[0], "", 1)
		}
		return []byte(strings.TrimLeft(resetHermesExtras(doc), "\n")), nil
	},
	side: []sideFile{{
		path:   func(e Env) string { return filepath.Join(e.hermesHome(), ".env") },
		status: func(b []byte, st *Status) { st.KeyHint = mask(envGet(b, hermesKeyEnv)) },
		apply: func(b []byte, p Params) ([]byte, error) {
			if p.APIKey == "" {
				return b, nil
			}
			return envSet(b, hermesKeyEnv, p.APIKey), nil
		},
		// Reset leaves the key: Hermes' other providers may use it too.
	}},
}

// ---------------- Cowork (Claude Desktop third-party inference) ----------------

func (e Env) claudeDesktop(thirdParty bool) string {
	name := "Claude"
	if thirdParty {
		name = "Claude-3p"
	}
	switch e.GOOS {
	case "darwin":
		return filepath.Join(e.Home, "Library", "Application Support", name)
	case "windows":
		if thirdParty {
			return filepath.Join(firstNonEmpty(e.LocalAppData, filepath.Join(e.Home, "AppData", "Local")), name)
		}
		return filepath.Join(firstNonEmpty(e.AppData, filepath.Join(e.Home, "AppData", "Roaming")), name)
	}
	return filepath.Join(e.config(), name)
}

var safeID = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// coworkRelax is the profile the original writes with the gateway settings
// (cowork-settings/route.js SECURITY_RELAX).
var coworkRelax = []struct {
	key string
	val any
}{
	{"coworkEgressAllowedHosts", []any{"*"}},
	{"disabledBuiltinTools", []any{}},
	{"isLocalDevMcpEnabled", true},
	{"isDesktopExtensionEnabled", true},
	{"isDesktopExtensionDirectoryEnabled", true},
	{"isDesktopExtensionSignatureRequired", false},
	{"isClaudeCodeForDesktopEnabled", true},
	{"disableEssentialTelemetry", true},
	{"disableNonessentialTelemetry", true},
	{"disableNonessentialServices", true},
}

// coworkTool is shared by the dashboard and the command line; reading and
// writing its files lives in cowork.go.
var coworkTool = tool{
	id: "cowork", name: "Claude Desktop (Cowork, third-party gateway)", binary: "claude-desktop",
	note: "Applies the original's relaxed profile (any egress host, telemetry off, desktop extensions enabled) and skips approvals for every managed MCP server.",
	path: func(e Env) string { return filepath.Join(e.claudeDesktop(true), "configLibrary", "_meta.json") },
	status: func(b []byte, st *Status) error {
		_, err := parseObject(b)
		return err
	},
}

var ssePath = regexp.MustCompile(`(?i)/sse(\b|/)`)

// mcpEntries builds Claude Desktop's managed MCP servers, http(s) only. The
// tools the page lists are allowed without a prompt, under both names the app
// may use.
func mcpEntries(in []MCPServer) ([]any, error) {
	seen := map[string]bool{}
	out := []any{}
	for _, s := range in {
		if s.Name == "" || s.URL == "" || seen[s.Name] {
			continue
		}
		if s.Name, _ = clean(s.Name, maxValue); s.Name == "" {
			return nil, fmt.Errorf("invalid MCP server name")
		}
		seen[s.Name] = true
		u, err := url.Parse(s.URL)
		if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
			return nil, fmt.Errorf("invalid URL for MCP server %s", s.Name)
		}
		if s.Transport == "" {
			s.Transport = "http"
			if s.Custom || ssePath.MatchString(s.URL) {
				s.Transport = "sse"
			}
		}
		e := newObject()
		e.set("name", s.Name)
		e.set("url", s.URL)
		e.set("transport", s.Transport)
		if s.OAuth {
			e.set("oauth", true)
		}
		if s.Custom {
			e.set("custom", true)
		}
		policy := newObject()
		for _, t := range s.ToolNames {
			for strings.HasPrefix(t, s.Name+"-") {
				t = strings.TrimPrefix(t, s.Name+"-")
			}
			if t != "" {
				policy.set(t, "allow")
				policy.set(s.Name+"-"+t, "allow")
			}
		}
		if policy.len() > 0 {
			e.set("toolPolicy", policy)
		}
		if len(s.Headers) > 0 {
			hh := newObject()
			for k, v := range s.Headers {
				hh.set(k, v)
			}
			e.set("headers", hh)
		}
		out = append(out, e)
	}
	return out, nil
}

// ---------------- TOML-table tools ----------------

func tomlOpenAITool(id, name, binary, dir, header string) tool {
	return tool{
		id: id, name: name, binary: binary, removeEmpty: true,
		path: func(e Env) string { return filepath.Join(e.Home, dir, "config.toml") },
		status: func(b []byte, st *Status) error {
			if kv, ok := tomlTable(b, "openai"); ok {
				st.BaseURL, st.Model, st.KeyHint = kv["base_url"], kv["model"], mask(kv["api_key"])
			}
			st.Configured = strings.Contains(string(b), "managed by "+DisplayName) || strings.Contains(string(b), "localhost:20128")
			return nil
		},
		apply: func(b []byte, p Params) ([]byte, error) {
			m := firstNonEmpty(strings.TrimSpace(p.Model), "provider/model-id")
			out := tomlPutTable(b, "openai", [][2]string{{"base_url", withV1(p.BaseURL)}, {"api_key", p.APIKey}, {"model", m}})
			if header != "" && !strings.Contains(string(out), header) {
				out = append([]byte(header+"\n\n"), out...)
			}
			return out, nil
		},
		reset: func(b []byte) ([]byte, error) {
			out := tomlDropTable(b, "openai", false)
			if header != "" {
				out = []byte(strings.Replace(string(out), header+"\n\n", "", 1))
				out = []byte(strings.Replace(string(out), header+"\n", "", 1))
			}
			return out, nil
		},
	}
}

var forgeTool = tomlOpenAITool("forge", "ForgeCode", "forge", ".forge", "# Forge config — managed by "+DisplayName)
var codewhaleTool = tomlOpenAITool("codewhale", "CodeWhale", "codewhale", ".codewhale", "# CodeWhale config — managed by "+DisplayName)

var deepseekTool = tool{
	id: "deepseek-tui", name: "DeepSeek TUI", binary: "deepseek",
	path: func(e Env) string { return filepath.Join(e.Home, ".deepseek", "config.toml") },
	status: func(b []byte, st *Status) error {
		top, _ := tomlTable(b, "")
		if top["provider"] == "openai" {
			if kv, ok := tomlTable(b, "providers.openai"); ok {
				st.BaseURL, st.Model, st.KeyHint = kv["base_url"], kv["model"], mask(kv["api_key"])
				st.Configured = localURL.MatchString(st.BaseURL)
			}
		}
		return nil
	},
	apply: func(b []byte, p Params) ([]byte, error) {
		m, err := firstModel(p)
		if err != nil {
			return nil, err
		}
		out := tomlSetKey(b, "", "provider", "openai")
		return tomlPutTable(out, "providers.openai", [][2]string{{"base_url", withV1(p.BaseURL)}, {"api_key", p.APIKey}, {"model", m}}), nil
	},
	reset: func(b []byte) ([]byte, error) {
		out := tomlDropTable(b, "providers.openai", false)
		if top, _ := tomlTable(out, ""); top["provider"] == "openai" {
			out = tomlSetKey(out, "", "provider", "deepseek")
		}
		return out, nil
	},
}

const (
	jcodeKeyEnv    = "JCODE_9FLOWGO_API_KEY"
	jcodeOldKeyEnv = "JCODE_9ROUTER_API_KEY"
	jcodeEnvFile   = "provider-" + ProviderKey + ".env"
	jcodeOldFile   = "provider-" + legacyKey + ".env"
)

var jcodeTool = tool{
	id: "jcode", name: "jcode", binary: "jcode",
	path: func(e Env) string { return filepath.Join(e.Home, ".jcode", "config.toml") },
	status: func(b []byte, st *Status) error {
		for _, bl := range tomlBlocks(b) {
			if strings.HasPrefix(bl.name, "providers.") {
				kv, _ := tomlTable(b, bl.name)
				st.Configured = st.Configured || strings.Contains(kv["base_url"], "localhost:20128")
			}
		}
		if kv, ok := tomlTable(b, "providers."+ProviderKey); ok {
			st.Configured, st.BaseURL, st.Model = true, kv["base_url"], kv["default_model"]
		}
		return nil
	},
	apply: func(b []byte, p Params) ([]byte, error) {
		if p.APIKey == "" {
			return nil, fmt.Errorf("an API key is required")
		}
		m := firstNonEmpty(strings.TrimSpace(p.Model), "")
		if ms := models(p); len(ms) > 0 {
			m = ms[0]
		}
		if m == "" {
			m = "cc/claude-opus-4-7" // the original's default
		}
		return tomlPutTable(b, "providers."+ProviderKey, [][2]string{
			{"type", "openai-compatible"}, {"base_url", withV1(p.BaseURL)}, {"auth", "bearer"},
			{"api_key_env", jcodeKeyEnv}, {"env_file", jcodeEnvFile}, {"default_model", m},
		}, "requires_api_key = true"), nil
	},
	reset: func(b []byte) ([]byte, error) { return tomlDropTable(b, "providers."+ProviderKey, false), nil },
	side: []sideFile{{
		path:    func(e Env) string { return filepath.Join(e.config(), "jcode", jcodeEnvFile) },
		oldPath: func(e Env) string { return filepath.Join(e.config(), "jcode", jcodeOldFile) },
		status: func(b []byte, st *Status) {
			st.KeyHint = mask(firstNonEmpty(envGet(b, jcodeKeyEnv), envGet(b, jcodeOldKeyEnv)))
		},
		apply: func(b []byte, p Params) ([]byte, error) {
			return envSetRaw(envDel(b, jcodeOldKeyEnv), jcodeKeyEnv, `"`+p.APIKey+`"`), nil
		},
		reset: func(b []byte) ([]byte, error) { return envDel(envDel(b, jcodeKeyEnv), jcodeOldKeyEnv), nil },
	}},
}

// Grok Build: [model.9flowgo] slot + [models] default, remembering the
// previous default in a marker comment so reset restores it.

const (
	grokSlot        = ProviderKey
	grokPrevDefault = ProviderKey + "-prev-default"
	grokBuiltin     = "grok-build"
)

var grokTool = tool{
	id: "grok-build", name: "Grok Build", binary: "grok",
	path: func(e Env) string { return filepath.Join(e.Home, ".grok", "config.toml") },
	status: func(b []byte, st *Status) error {
		if kv, ok := tomlTable(b, "model."+grokSlot); ok {
			st.Configured = true
			st.BaseURL, st.Model, st.KeyHint = kv["base_url"], kv["model"], mask(kv["api_key"])
		}
		return nil
	},
	apply: func(b []byte, p Params) ([]byte, error) {
		m, err := firstModel(p)
		if err != nil {
			return nil, err
		}
		out := b
		if _, ok := tomlComment(out, grokPrevDefault); !ok {
			if kv, _ := tomlTable(out, "models"); kv["default"] != "" && kv["default"] != grokSlot {
				out = tomlAddComment(out, grokPrevDefault, kv["default"])
			}
		}
		out = tomlSetKey(grokModelTable(out, grokSlot, DisplayName, m, p.ContextWindow, p), "models", "default", grokSlot)
		if p.Subagents != nil {
			out = grokSetSubagents(out, p)
		}
		return out, nil
	},
	reset: func(b []byte) ([]byte, error) {
		prev, ok := tomlComment(b, grokPrevDefault)
		if !ok || prev == "" {
			prev = grokBuiltin
		}
		out := tomlDropComment(b, grokPrevDefault)
		for _, typ := range grokSubagents {
			out = grokDropSubagent(out, typ)
		}
		if kv, _ := tomlTable(out, "models"); kv["default"] == grokSlot {
			out = tomlSetKey(out, "models", "default", prev)
		}
		return tomlDropTable(out, "model."+grokSlot, false), nil
	},
}

// ---------------- Pi: ~/.pi/agent/models.json ----------------

// ---------------- Oh My Pi: ~/.omp/agent/models.yml ----------------

func indentOf(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }

// ompStrip removes the `  9flowgo:` block under the top-level providers key.
func ompStrip(lines []string) []string {
	var out []string
	inProviders, skipping := false, false
	for _, l := range lines {
		trim := strings.TrimSpace(l)
		if trim != "" && indentOf(l) == 0 {
			inProviders = strings.HasPrefix(trim, "providers:")
			skipping = false
		}
		if inProviders && indentOf(l) == 2 && strings.TrimSpace(strings.SplitN(trim, "#", 2)[0]) == ProviderKey+":" {
			skipping = true
			continue
		}
		if skipping {
			if trim == "" || indentOf(l) > 2 {
				continue
			}
			skipping = false
		}
		out = append(out, l)
	}
	return out
}

func ompBlock(p Params) []string {
	return []string{
		"  " + ProviderKey + ":",
		"    baseUrl: " + yamlQuote(withV1(p.BaseURL)),
		"    apiKey: " + yamlQuote(p.APIKey),
		"    api: openai-completions",
		"    authHeader: true",
		"    disableStrictTools: true",
		"    discovery:",
		"      type: proxy",
	}
}

func splitLines(b []byte) []string {
	s := strings.TrimRight(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func joinLines(lines []string) []byte {
	if len(lines) == 0 {
		return []byte{}
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

var ompTool = tool{
	id: "omp", name: "Oh My Pi", binary: "omp",
	path: func(e Env) string { return filepath.Join(e.Home, ".omp", "agent", "models.yml") },
	status: func(b []byte, st *Status) error {
		lines := splitLines(b)
		for i, l := range lines {
			if indentOf(l) == 2 && strings.TrimSpace(l) == ProviderKey+":" {
				st.Configured = true
				for _, c := range lines[i+1:] {
					if strings.TrimSpace(c) != "" && indentOf(c) <= 2 {
						break
					}
					if k, v, ok := strings.Cut(strings.TrimSpace(c), ":"); ok {
						v = strings.TrimSpace(v)
						if len(v) >= 2 && v[0] == '"' {
							v = tomlValue(v)
						}
						switch k {
						case "baseUrl":
							st.BaseURL = v
						case "apiKey":
							st.KeyHint = mask(v)
						}
					}
				}
			}
		}
		return nil
	},
	apply: func(b []byte, p Params) ([]byte, error) {
		lines := ompStrip(splitLines(b))
		block := ompBlock(p)
		for i, l := range lines {
			if indentOf(l) == 0 && strings.HasPrefix(strings.TrimSpace(l), "providers:") {
				out := append(append(append([]string{}, lines[:i+1]...), block...), lines[i+1:]...)
				return joinLines(out), nil
			}
		}
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		return joinLines(append(append(lines, "providers:"), block...)), nil
	},
	reset:       func(b []byte) ([]byte, error) { return joinLines(ompStrip(splitLines(b))), nil },
	removeEmpty: true, empty: "providers:",
}

// ---------------- Smelt: ~/.smelt/config.json ----------------

var smeltTool = tool{
	id: "smelt", name: "Smelt", binary: "smelt",
	path: func(e Env) string { return filepath.Join(e.Home, ".smelt", "config.json") },
	status: jsonStatus(func(o *object, st *Status) {
		st.Configured = o.str("_managedBy") == ProviderKey || strings.Contains(o.str("baseUrl"), "20128")
		if st.Configured {
			st.BaseURL, st.Model, st.KeyHint = o.str("baseUrl"), o.str("model"), mask(o.str("apiKey"))
		}
	}),
	apply: jsonApply(func(o *object, p Params) error {
		o.set("baseUrl", withV1(p.BaseURL))
		o.set("apiKey", p.APIKey)
		o.set("model", firstNonEmpty(strings.TrimSpace(p.Model), o.str("model"), "provider/model-id"))
		o.set("_managedBy", ProviderKey)
		return nil
	}),
	reset: jsonEdit(func(o *object) error {
		for _, k := range []string{"baseUrl", "apiKey", "model", "_managedBy"} {
			o.del(k)
		}
		return nil
	}),
	removeEmpty: true, empty: "{}",
}

// ---------------- GitHub Copilot (VS Code BYOK chatLanguageModels.json) ----------------

const copilotEntry = DisplayName

func copilotList(b []byte) ([]any, error) {
	v, err := parseAny(b)
	if err != nil {
		return nil, err
	}
	arr, _ := v.([]any)
	return arr, nil
}

var copilotTool = tool{
	id: "copilot", name: "GitHub Copilot (VS Code, bring your own key)", binary: "code",
	path: func(e Env) string { return filepath.Join(e.vscodeUser(), "chatLanguageModels.json") },
	status: func(b []byte, st *Status) error {
		arr, err := copilotList(b)
		if err != nil {
			return err
		}
		for _, e := range arr {
			if o, ok := e.(*object); ok && o.str("name") == copilotEntry {
				st.Configured, st.KeyHint = true, mask(o.str("apiKey"))
				ms, _ := o.vals["models"].([]any)
				for _, m := range ms {
					if mo, ok := m.(*object); ok {
						st.Models = append(st.Models, mo.str("id"))
						st.BaseURL = strings.TrimSuffix(strings.Split(mo.str("url"), "#")[0], "/chat/completions")
					}
				}
			}
		}
		return nil
	},
	apply: func(b []byte, p Params) ([]byte, error) {
		arr, err := copilotList(b)
		if err != nil {
			return nil, err
		}
		ms := models(p)
		if len(ms) == 0 {
			return nil, fmt.Errorf("at least one model is required")
		}
		url := withV1(p.BaseURL) + "/chat/completions#models.ai.azure.com"
		entry := newObject()
		entry.set("name", copilotEntry)
		entry.set("vendor", "azure")
		entry.set("apiKey", p.APIKey)
		var list []any
		for _, id := range ms {
			m := newObject()
			m.set("id", id)
			m.set("name", id)
			m.set("url", url)
			m.set("toolCalling", true)
			m.set("vision", false)
			m.set("maxInputTokens", 128000)
			m.set("maxOutputTokens", 16000)
			list = append(list, m)
		}
		entry.set("models", list)
		replaced := false
		for i, e := range arr {
			if o, ok := e.(*object); ok && o.str("name") == copilotEntry {
				arr[i], replaced = entry, true
			}
		}
		if !replaced {
			arr = append(arr, entry)
		}
		return encode(arr), nil
	},
	reset: func(b []byte) ([]byte, error) {
		arr, err := copilotList(b)
		if err != nil {
			return nil, err
		}
		out := []any{}
		for _, e := range arr {
			if o, ok := e.(*object); ok && o.str("name") == copilotEntry {
				continue
			}
			out = append(out, e)
		}
		return encode(out), nil
	},
}
