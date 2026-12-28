package clitools

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Tools that read their settings from elsewhere, or in another form, than the
// original writes them. There an Apply reported success and changed nothing.

// deadFile is a file the tool does not read, written by earlier versions. It
// may hold an API key, so what is ours in it goes.
type deadFile struct {
	path  func(e Env) string // "" when it does not apply here
	clean func(b []byte) []byte
}

func (s *Service) dropDead(t tool) {
	d, err := s.dirFiles()
	if err != nil {
		return
	}
	for _, f := range t.dead {
		path := f.path(s.Env)
		if path == "" {
			continue
		}
		b, ok, err := s.Files.Read(path)
		if err != nil || !ok {
			continue
		}
		switch out := f.clean(b); {
		case string(out) == string(b):
		case slices.Contains([]string{"", "{}"}, strings.TrimSpace(string(out))):
			_ = d.Remove(path)
		default:
			_ = s.Files.Write(path, out)
		}
	}
}

// deadJSON edits a JSON file; fn reports whether it changed something.
func deadJSON(fn func(o *object) bool) func(b []byte) []byte {
	return func(b []byte) []byte {
		if o, err := parseObject(b); err == nil && fn(o) {
			return encode(o)
		}
		return b
	}
}

// appConfig is the system's folder for the settings of programs, where the
// tools written in Rust keep theirs.
func (e Env) appConfig() string {
	switch e.GOOS {
	case "windows":
		return firstNonEmpty(e.AppData, filepath.Join(e.Home, "AppData", "Roaming"))
	case "darwin":
		return filepath.Join(e.Home, "Library", "Application Support")
	}
	return e.config()
}

// jsoncOr picks the config of OpenCode and Kilo, which read both name.json and
// name.jsonc, the second one last. One with comments is left alone: they would
// not survive.
func (s *Service) jsoncOr(path string) string {
	c, ok, _ := s.Files.Read(path + "c")
	if !ok {
		return path
	}
	if b, _, _ := s.Files.Read(path); strings.Contains(string(b), `"`+ProviderKey+`"`) || strings.Contains(string(b), `"`+legacyKey+`"`) {
		return path
	}
	if _, err := parseObject(c); err != nil {
		return path
	}
	return path + "c"
}

// ---------------- Kilo Code: ~/.config/kilo/kilo.json ----------------
// Kilo is built on OpenCode and has its config. auth.json, which the original
// writes, only takes entries of the types api, oauth and wellknown.

func kiloAuthPath(e Env) string { return filepath.Join(e.Home, ".local", "share", "kilo", "auth.json") }

var kiloTool = tool{
	id: "kilo", name: "Kilo Code", binary: "kilo",
	path:   func(e Env) string { return filepath.Join(e.config(), "kilo", "kilo.json") },
	status: opencodeTool.status,
	apply: jsonApply(func(o *object, p Params) error {
		if _, err := firstModel(p); err != nil {
			return err
		}
		setOpencodeProvider(o, p)
		o.set("model", ProviderKey+"/"+models(p)[0])
		return nil
	}),
	reset: opencodeTool.reset,
	side: []sideFile{{
		path:     func(e Env) string { return filepath.Join(e.vscodeUser(), "settings.json") },
		optional: true, inDir: true,
		apply: jsonApply(func(o *object, p Params) error {
			dropKiloVSCode(o)
			o.set("kilo-code.new.model.providerID", ProviderKey)
			o.set("kilo-code.new.model.modelID", models(p)[0])
			return nil
		}),
		reset: jsonEdit(func(o *object) error { dropKiloVSCode(o); return nil }),
	}},
	dead: []deadFile{{path: kiloAuthPath, clean: deadJSON(func(o *object) bool {
		e := o.child("openai-compatible", false)
		if e == nil || e.str("type") != "api-key" {
			return false
		}
		o.del("openai-compatible")
		return true
	})}},
}

func dropKiloVSCode(o *object) {
	o.del("kilocode.customProvider")
	o.del("kilocode.defaultModel")
	if o.str("kilo-code.new.model.providerID") == ProviderKey {
		o.del("kilo-code.new.model.providerID")
		o.del("kilo-code.new.model.modelID")
	}
}

// ---------------- Cline: ~/.cline/data/settings/providers.json ----------------
// Newer versions keep their providers here. They take over globalState.json
// and secrets.json only for a provider this file does not have.

const clineProvider = "openai-compatible"

var clineProviders = sideFile{
	path: func(e Env) string { return filepath.Join(e.Home, ".cline", "data", "settings", "providers.json") },
	status: func(b []byte, st *Status) {
		if o, err := parseObject(b); err == nil && o.str("lastUsedProvider") != clineProvider {
			st.Configured = false
		}
	},
	apply: func(b []byte, p Params) ([]byte, error) {
		if len(b) == 0 {
			return nil, nil // Cline makes it from the other two
		}
		return jsonApply(func(o *object, p Params) error {
			m, err := firstModel(p)
			if err != nil {
				return err
			}
			if _, ok := o.get("version"); !ok {
				o.set("version", 1)
			}
			o.set("lastUsedProvider", clineProvider)
			e := o.child("providers", true).child(clineProvider, true)
			set := e.child("settings", true)
			before := string(encode(set))
			set.set("provider", clineProvider)
			if p.APIKey != "" {
				set.set("apiKey", p.APIKey)
			}
			set.set("model", m)
			set.set("baseUrl", withV1(p.BaseURL))
			if string(encode(set)) != before || e.str("updatedAt") == "" {
				e.set("updatedAt", time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
			}
			e.set("tokenSource", "manual")
			return nil
		})(b, p)
	},
	reset: jsonEdit(func(o *object) error {
		if pr := o.child("providers", false); pr != nil {
			pr.del(clineProvider)
		}
		if o.str("lastUsedProvider") == clineProvider {
			o.del("lastUsedProvider")
		}
		return nil
	}),
}

// ---------------- ForgeCode: ~/.forge/.forge.toml + .credentials.json ----------------

const (
	forgeHeader = "# Forge config — managed by " + DisplayName
	forgePrev   = ProviderKey + "-prev-session"
)

func forgeDir(e Env) string { return filepath.Join(e.Home, ".forge") }

var (
	tomlAnyHeader = regexp.MustCompile(`^\s*\[\[?\s*([^\[\]]+?)\s*\]\]?\s*(#.*)?$`)
	forgeOwnID    = regexp.MustCompile(`(?m)^\s*id\s*=\s*["']` + ProviderKey + `["']`)
)

// forgeStrip takes our [[providers]] entry and the [session] out of the file
// and returns the session it had.
func forgeStrip(b []byte) (rest []byte, session map[string]string) {
	var parts [][]string
	var names []string
	cur := []string{}
	name := ""
	for _, l := range parseTOMLLines(b).lines {
		if m := tomlAnyHeader.FindStringSubmatch(l); m != nil {
			parts, names = append(parts, cur), append(names, name)
			cur, name = nil, normSection(m[1])
		}
		cur = append(cur, l)
	}
	parts, names = append(parts, cur), append(names, name)
	var kept [][]string
	ours := false // tables below our entry, such as [[providers.models]]
	for i, part := range parts {
		switch {
		case names[i] == "session":
			session, _ = tomlTable(joinTOML(part), "session")
			continue
		case names[i] == "providers":
			ours = forgeOwnID.MatchString(strings.Join(part, "\n"))
		case !strings.HasPrefix(names[i], "providers."):
			ours = false
		}
		if !ours {
			kept = append(kept, part)
		}
	}
	return joinTOML(kept...), session
}

var forgeTool = tool{
	id: "forge", name: "ForgeCode", binary: "forge", removeEmpty: true,
	path: func(e Env) string { return filepath.Join(forgeDir(e), ".forge.toml") },
	status: func(b []byte, st *Status) error {
		o, err := parseTOML(b)
		if err != nil {
			return err
		}
		list, _ := o.vals["providers"].([]any)
		for _, e := range list {
			if pr, ok := e.(*object); ok && pr.str("id") == ProviderKey {
				st.Configured, st.BaseURL = true, strings.TrimSuffix(pr.str("url"), "/chat/completions")
			}
		}
		if ses := o.child("session", false); st.Configured && ses != nil && ses.str("provider_id") == ProviderKey {
			st.Model = ses.str("model_id")
		}
		return nil
	},
	apply: func(b []byte, p Params) ([]byte, error) {
		m := firstNonEmpty(strings.TrimSpace(p.Model), "provider/model-id")
		out, ses := forgeStrip(b)
		if _, ok := tomlComment(out, forgePrev); !ok && ses["provider_id"] != "" && ses["provider_id"] != ProviderKey {
			out = tomlAddComment(out, forgePrev, ses["provider_id"]+" "+ses["model_id"])
		}
		base := withV1(p.BaseURL)
		return joinTOML(parseTOMLLines(out).lines, []string{
			"[session]", "provider_id = " + tomlString(ProviderKey), "model_id = " + tomlString(m), "",
			"[[providers]]", "id = " + tomlString(ProviderKey),
			"url = " + tomlString(base+"/chat/completions"), "models = " + tomlString(base+"/models"),
			`response_type = "OpenAI"`, `auth_methods = ["api_key"]`,
		}), nil
	},
	reset: func(b []byte) ([]byte, error) {
		out, ses := forgeStrip(b)
		prev, _ := tomlComment(out, forgePrev)
		out = tomlDropComment(out, forgePrev)
		id, model, _ := strings.Cut(prev, " ")
		if ses["provider_id"] != ProviderKey { // chosen in ForgeCode since
			id, model = ses["provider_id"], ses["model_id"]
		}
		if id == "" {
			return out, nil
		}
		return joinTOML(parseTOMLLines(out).lines, []string{"[session]", "provider_id = " + tomlString(id), "model_id = " + tomlString(model)}), nil
	},
	side: []sideFile{{
		path: func(e Env) string { return filepath.Join(forgeDir(e), ".credentials.json") },
		status: func(b []byte, st *Status) {
			for _, e := range forgeCredentials(b) {
				if o, ok := e.(*object); ok && o.str("id") == ProviderKey {
					if d := o.child("auth_details", false); d != nil {
						st.KeyHint = mask(d.str("api_key"))
					}
				}
			}
		},
		apply: func(b []byte, p Params) ([]byte, error) {
			if _, err := parseAny(b); err != nil {
				return nil, err
			}
			d, e := newObject(), newObject()
			// Without a credential ForgeCode takes the provider as not set up.
			d.set("api_key", firstNonEmpty(p.APIKey, PlaceholderKey))
			e.set("id", ProviderKey)
			e.set("auth_details", d)
			return encode(append(forgeOthers(b), e)), nil
		},
		reset: func(b []byte) ([]byte, error) {
			if _, err := parseAny(b); err != nil {
				return nil, err
			}
			return encode(forgeOthers(b)), nil
		},
	}},
	dead: []deadFile{{path: func(e Env) string { return filepath.Join(forgeDir(e), "config.toml") }, clean: dropManagedTOML(forgeHeader)}},
}

func forgeCredentials(b []byte) []any {
	v, _ := parseAny(b)
	arr, _ := v.([]any)
	return arr
}

func forgeOthers(b []byte) []any {
	return slices.DeleteFunc(append([]any{}, forgeCredentials(b)...), func(e any) bool {
		o, ok := e.(*object)
		return ok && o.str("id") == ProviderKey
	})
}

// dropManagedTOML removes the [openai] table earlier versions wrote under header.
func dropManagedTOML(header string) func(b []byte) []byte {
	return func(b []byte) []byte {
		text := strings.Replace(string(b), "config — managed by "+legacyName, "config — managed by "+DisplayName, 1)
		if !strings.Contains(text, header) {
			return b
		}
		text = strings.Replace(text, header+"\n\n", "", 1)
		text = strings.Replace(text, header+"\n", "", 1)
		return tomlDropTable([]byte(text), "openai", false)
	}
}

// ---------------- CodeWhale: ~/.codewhale/config.toml ----------------

const (
	codewhaleHeader = "# CodeWhale config — managed by " + DisplayName
	codewhalePrev   = ProviderKey + "-prev-provider"
)

var codewhaleTool = tool{
	id: "codewhale", name: "CodeWhale", binary: "codewhale", removeEmpty: true,
	path: func(e Env) string { return filepath.Join(e.Home, ".codewhale", "config.toml") },
	status: func(b []byte, st *Status) error {
		if top, _ := tomlTable(b, ""); top["provider"] != ProviderKey {
			return nil
		}
		if kv, ok := tomlTable(b, "providers."+ProviderKey); ok {
			st.Configured, st.BaseURL, st.Model, st.KeyHint = true, kv["base_url"], kv["model"], mask(kv["api_key"])
		}
		return nil
	},
	apply: func(b []byte, p Params) ([]byte, error) {
		m := firstNonEmpty(strings.TrimSpace(p.Model), "provider/model-id")
		out := dropManagedTOML(codewhaleHeader)(b)
		if _, ok := tomlComment(out, codewhalePrev); !ok {
			if top, _ := tomlTable(out, ""); top["provider"] != "" && top["provider"] != ProviderKey {
				out = tomlAddComment(out, codewhalePrev, top["provider"])
			}
		}
		out = tomlSetKey(out, "", "provider", ProviderKey)
		var extra []string
		if strings.HasPrefix(p.BaseURL, "http://") && !localURL.MatchString(p.BaseURL) {
			extra = append(extra, "allow_insecure_http = true") // refused otherwise
		}
		return tomlPutTable(out, "providers."+ProviderKey, [][2]string{{"kind", "openai-compatible"},
			{"base_url", withV1(p.BaseURL)}, {"api_key", firstNonEmpty(p.APIKey, PlaceholderKey)}, {"model", m}}, extra...), nil
	},
	reset: func(b []byte) ([]byte, error) {
		out := tomlDropTable(dropManagedTOML(codewhaleHeader)(b), "providers."+ProviderKey, false)
		prev, _ := tomlComment(out, codewhalePrev)
		out = tomlDropComment(out, codewhalePrev)
		if top, _ := tomlTable(out, ""); top["provider"] == ProviderKey {
			if prev != "" {
				return tomlSetKey(out, "", "provider", prev), nil
			}
			out = tomlDelKey(out, "", "provider")
		}
		return out, nil
	},
}

// ---------------- Smelt: init.lua in its config folder ----------------
// The config is a Lua program: ours is a block of its own at the end.

const (
	smeltBegin  = "-- " + DisplayName + " begin: written by Apply, removed by Reset"
	smeltEnd    = "-- " + DisplayName + " end"
	smeltKeyEnv = "SMELT_9FLOWGO_API_KEY"
)

var (
	smeltBlock = regexp.MustCompile(`(?s)\n?` + regexp.QuoteMeta(smeltBegin) + `.*?` + regexp.QuoteMeta(smeltEnd) + `\n?`)
	smeltBase  = regexp.MustCompile(`api_base = "([^"]*)"`)
	smeltModel = regexp.MustCompile(`name = "([^"]*)"`)
	smeltKey   = regexp.MustCompile(`setenv\("` + smeltKeyEnv + `", "([^"]*)"\)`)
)

// luaString quotes s; control characters are refused before this.
func luaString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

var smeltTool = tool{
	id: "smelt", name: "Smelt", binary: "smelt", removeEmpty: true,
	path: func(e Env) string {
		if e.XDGConfigHome == "" && e.GOOS == "windows" {
			return filepath.Join(e.appConfig(), "smelt", "init.lua")
		}
		return filepath.Join(e.config(), "smelt", "init.lua")
	},
	status: func(b []byte, st *Status) error {
		block := smeltBlock.Find(b)
		if block == nil {
			return nil
		}
		get := func(re *regexp.Regexp) string {
			if m := re.FindSubmatch(block); m != nil {
				return string(m[1])
			}
			return ""
		}
		st.Configured, st.BaseURL, st.Model, st.KeyHint = true, get(smeltBase), get(smeltModel), mask(get(smeltKey))
		return nil
	},
	apply: func(b []byte, p Params) ([]byte, error) {
		m := firstNonEmpty(strings.TrimSpace(p.Model), "provider/model-id")
		text := string(smeltBlock.ReplaceAll(b, nil))
		if text = strings.TrimRight(text, "\n"); text != "" {
			text += "\n\n"
		}
		return []byte(text + strings.Join([]string{smeltBegin,
			"smelt.os.setenv(" + luaString(smeltKeyEnv) + ", " + luaString(firstNonEmpty(p.APIKey, PlaceholderKey)) + ")",
			"smelt.provider.register(" + luaString(ProviderKey) + ", {",
			`  type = "openai-compatible",`,
			"  api_base = " + luaString(withV1(p.BaseURL)) + ",",
			"  api_key_env = " + luaString(smeltKeyEnv) + ",",
			"  models = { { name = " + luaString(m) + `, input_modalities = { "text", "image" } } },`,
			"})",
			"smelt.settings.defaults.model = " + luaString(ProviderKey+"/"+m),
			"smelt.settings.remember.model = false -- else the model used last wins",
			smeltEnd}, "\n") + "\n"), nil
	},
	reset: func(b []byte) ([]byte, error) { return smeltBlock.ReplaceAll(b, nil), nil },
	dead: []deadFile{{path: func(e Env) string { return filepath.Join(e.Home, ".smelt", "config.json") }, clean: deadJSON(func(o *object) bool {
		if by := o.str("_managedBy"); by != ProviderKey && by != legacyKey {
			return false
		}
		for _, k := range []string{"baseUrl", "apiKey", "model", "_managedBy"} {
			o.del(k)
		}
		return true
	})}},
}

// ---------------- Hermes on Windows ----------------

// oldHermes is where earlier versions wrote on Windows; Hermes itself is in
// %LOCALAPPDATA%\hermes there.
func oldHermes(file string) func(e Env) string {
	return func(e Env) string {
		old := filepath.Join(e.Home, ".hermes")
		if e.GOOS != "windows" || e.hermesRoot() == old {
			return ""
		}
		return filepath.Join(old, file)
	}
}

var hermesDead = []deadFile{
	{path: oldHermes("config.yaml"), clean: func(b []byte) []byte {
		if !strings.Contains(string(b), hermesKeyRef) {
			return b
		}
		out, _ := resetHermes(b)
		return out
	}},
	// Only when nothing but the key is in it: the rest would be the user's.
	{path: oldHermes(".env"), clean: func(b []byte) []byte {
		if out := envDel(b, hermesKeyEnv); len(out) == 0 {
			return out
		}
		return b
	}},
}
