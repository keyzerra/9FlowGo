// Package clitools writes the router's base URL, API key and models into the
// config files of local coding CLIs (Claude Code, Codex, OpenCode, Droid,
// Crush), reports their status and resets them. Only the keys the router
// owns are touched; everything else in the user's file is preserved.
package clitools

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	// ProviderKey is the provider id written into tool configs. Configs with
	// the original's "9router" are translated on reading (legacy.go).
	ProviderKey = "9flowgo"
	// DisplayName is what the tools show for it.
	DisplayName = "9FlowGo"
	// PlaceholderKey stands in for an API key when there is none.
	PlaceholderKey = "sk_9flowgo"
)

// Params is what the dashboard sends when applying a tool config.
type Params struct {
	BaseURL       string            `json:"baseUrl"`
	APIKey        string            `json:"apiKey"`
	Model         string            `json:"model"`
	Models        []string          `json:"models"`
	SubagentModel string            `json:"subagentModel"`
	ModelMap      map[string]string `json:"modelMap"`      // claude: opus/sonnet/haiku/fable → model
	AgentModels   map[string]string `json:"agentModels"`   // openclaw: agent id → model
	ContextWindow int               `json:"contextWindow"` // grok-build
	// Active is the default model where a tool lists several: nil means the
	// first one, "" none.
	Active *string `json:"-"`
	// KeyDefaulted: the caller sent no key, APIKey is the router's first one.
	KeyDefaulted bool `json:"-"`
	// PiModels are the page's model entries for Pi, with their capabilities.
	PiModels []*object `json:"-"`
	// MCPServers are Cowork managed MCP servers (remote, custom, and the
	// local stdio bridge entries filled in by the HTTP layer).
	MCPServers []MCPServer `json:"mcpServers,omitempty"`
	// Aux are Hermes auxiliary roles (role → model). STTModel wires its
	// speech-to-text: nil leaves it alone, "" removes our wiring.
	Aux      map[string]string `json:"-"`
	STTModel *string           `json:"-"`
	// Subagents are Grok Build's models by subagent type; nil leaves them alone.
	Subagents map[string]ModelChoice `json:"-"`
	// Levels lists a model's reasoning levels (set by Service).
	Levels func(model string) []string `json:"-"`
}

// MCPServer is one Cowork managed MCP server entry.
type MCPServer struct {
	Name      string            `json:"name"`
	URL       string            `json:"url"`
	Transport string            `json:"transport,omitempty"`
	OAuth     bool              `json:"oauth,omitempty"`
	ToolNames []string          `json:"toolNames,omitempty"`
	Custom    bool              `json:"custom,omitempty"`
	Headers   map[string]string `json:"-"` // set only by the server (bridge token)
}

// Status is the safe summary returned to the dashboard (never the raw file,
// which can hold unrelated secrets).
type Status struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Installed  bool     `json:"installed"`
	ConfigPath string   `json:"configPath"`
	Configured bool     `json:"has9Router"`
	BaseURL    string   `json:"baseUrl,omitempty"`
	Models     []string `json:"models,omitempty"`
	MCPServers []string `json:"mcpServers,omitempty"`
	Model      string   `json:"activeModel,omitempty"`
	KeyHint    string   `json:"apiKey,omitempty"` // masked
	Error      string   `json:"error,omitempty"`
	Note       string   `json:"note,omitempty"`
	// Agents lists OpenClaw agents with their per-agent model.
	Agents []AgentStatus `json:"agents,omitempty"`
}

// tool transforms one CLI's config file.
type tool struct {
	id, name, binary string
	path             func(env Env) string
	status           func(b []byte, st *Status) error
	apply            func(b []byte, p Params) ([]byte, error)
	reset            func(b []byte) ([]byte, error)
	// side files written with the main one (e.g. a separate secrets file).
	side []sideFile
	note string
	// removeEmpty deletes the file when a reset leaves nothing (or just empty)
	// in it, so the tool no longer counts as installed.
	removeEmpty bool
	empty       string
	// ownKey: a key is written only when the caller sends one.
	ownKey bool
	dead   []deadFile
}

// sideFile is a second config file a tool needs. optional files are skipped
// (not an error) when they cannot be written, like the original's
// best-effort VS Code settings.
type sideFile struct {
	path func(env Env) string
	// oldPath is where the file was under the 9router name.
	oldPath func(env Env) string
	// pathFrom, when set, derives the path from the main file's content
	// (the new content on apply).
	pathFrom func(env Env, main []byte) string
	status   func(b []byte, st *Status)
	apply    func(b []byte, p Params) ([]byte, error)
	reset    func(b []byte) ([]byte, error)
	optional bool
	// inDir: only when the file's directory exists already.
	inDir bool
}

// Env is the environment paths are resolved against.
type Env struct {
	Home          string
	XDGConfigHome string
	GOOS          string // runtime.GOOS; "" means linux
	AppData       string // %APPDATA% (windows)
	LocalAppData  string // %LOCALAPPDATA% (windows)
	// HermesRoot is $HERMES_HOME ("" = where Hermes is by default).
	HermesRoot string
	// HermesHome selects a Hermes profile directory ("" = hermesRoot).
	HermesHome string
}

func (e Env) hermesHome() string {
	if e.HermesHome != "" {
		return e.HermesHome
	}
	return e.hermesRoot()
}

// hermesRoot is the default profile, which holds the others (hermes_constants.py).
func (e Env) hermesRoot() string {
	if filepath.IsAbs(e.HermesRoot) {
		if up := filepath.Dir(e.HermesRoot); filepath.Base(up) == "profiles" {
			return filepath.Dir(up)
		}
		return e.HermesRoot
	}
	if e.GOOS == "windows" {
		return filepath.Join(firstNonEmpty(e.LocalAppData, filepath.Join(e.Home, "AppData", "Local")), "hermes")
	}
	return filepath.Join(e.Home, ".hermes")
}

// vscodeUser is the VS Code "User" settings directory.
func (e Env) vscodeUser() string {
	switch e.GOOS {
	case "windows":
		return filepath.Join(firstNonEmpty(e.AppData, filepath.Join(e.Home, "AppData", "Roaming")), "Code", "User")
	case "darwin":
		return filepath.Join(e.Home, "Library", "Application Support", "Code", "User")
	}
	return filepath.Join(e.config(), "Code", "User")
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func (e Env) config() string {
	if e.XDGConfigHome != "" {
		return e.XDGConfigHome
	}
	return filepath.Join(e.Home, ".config")
}

func withV1(base string) string {
	base = strings.TrimRight(base, "/")
	if strings.HasSuffix(base, "/v1") {
		return base
	}
	return base + "/v1"
}

// localURL matches the addresses the original takes for itself.
var localURL = regexp.MustCompile(`localhost|127\.0\.0\.1|0\.0\.0\.0`)

func ownURL(u string) bool {
	return strings.Contains(u, "localhost") || strings.Contains(u, "127.0.0.1") || strings.Contains(u, "9router")
}

// anyProviderOn reports a provider entry whose base URL (under key) has port.
func anyProviderOn(o *object, key, port string) bool {
	if pr := o.child("providers", false); pr != nil {
		for _, v := range pr.vals {
			if e, ok := v.(*object); ok && strings.Contains(e.str(key), port) {
				return true
			}
		}
	}
	return false
}

// KeyHint is how a Status shows the key s.
func KeyHint(s string) string { return mask(s) }

func mask(s string) string {
	if s == "" {
		return ""
	}
	if len(s) <= 8 {
		return "****"
	}
	return s[:4] + "…" + s[len(s)-4:]
}

func models(p Params) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range append(append([]string{}, p.Models...), p.Model) {
		m = strings.TrimSpace(m)
		if m != "" && !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	return out
}

var tools = []tool{claudeTool, tomlTool(codexTool), opencodeTool, droidTool, crushTool,
	clineTool, kiloTool, openclawTool, hermesTool, coworkTool, tomlTool(deepseekTool), tomlTool(jcodeTool), tomlTool(grokTool),
	piTool, ompTool, tomlTool(forgeTool), smeltTool, tomlTool(codewhaleTool), copilotTool}

// ---------------- Claude Code: ~/.claude/settings.json ----------------

var claudeModelEnv = map[string]string{
	"opus":   "ANTHROPIC_DEFAULT_OPUS_MODEL",
	"sonnet": "ANTHROPIC_DEFAULT_SONNET_MODEL",
	"haiku":  "ANTHROPIC_DEFAULT_HAIKU_MODEL",
	"fable":  "ANTHROPIC_DEFAULT_FABLE_MODEL",
}

var claudeResetKeys = []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_DEFAULT_OPUS_MODEL",
	"ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_DEFAULT_FABLE_MODEL",
	"API_TIMEOUT_MS", "CLAUDE_CODE_AUTO_COMPACT_WINDOW"}

var claudeTool = tool{
	id: "claude", name: "Claude Code", binary: "claude",
	path: func(e Env) string { return filepath.Join(e.Home, ".claude", "settings.json") },
	status: func(b []byte, st *Status) error {
		o, err := parseObject(b)
		if err != nil {
			return err
		}
		if env := o.child("env", false); env != nil {
			st.BaseURL = env.str("ANTHROPIC_BASE_URL")
			st.KeyHint = mask(env.str("ANTHROPIC_AUTH_TOKEN"))
			for _, k := range []string{"opus", "sonnet", "haiku", "fable"} {
				if m := env.str(claudeModelEnv[k]); m != "" {
					st.Models = append(st.Models, k+"="+m)
				}
			}
		}
		st.Configured = st.BaseURL != ""
		return nil
	},
	apply: func(b []byte, p Params) ([]byte, error) {
		o, err := parseObject(b)
		if err != nil {
			return nil, err
		}
		o.set("hasCompletedOnboarding", true)
		env := o.child("env", true)
		env.set("ANTHROPIC_BASE_URL", withV1(p.BaseURL))
		if p.APIKey != "" {
			env.set("ANTHROPIC_AUTH_TOKEN", p.APIKey)
		}
		for alias, m := range p.ModelMap {
			key, ok := claudeModelEnv[alias]
			if !ok {
				return nil, fmt.Errorf("unknown Claude model alias %q (use opus, sonnet, haiku, fable)", alias)
			}
			if m = strings.TrimSpace(m); m != "" {
				env.set(key, m)
			} else {
				env.del(key)
			}
		}
		return encode(o), nil
	},
	reset: func(b []byte) ([]byte, error) {
		o, err := parseObject(b)
		if err != nil {
			return nil, err
		}
		if env := o.child("env", false); env != nil {
			setCompactModel(o, "")
			for _, k := range claudeResetKeys {
				env.del(k)
			}
			if env.len() == 0 {
				o.del("env")
			}
		}
		return encode(o), nil
	},
}

// ---------------- OpenCode: ~/.config/opencode/opencode.json ----------------

var opencodeTool = tool{
	id: "opencode", name: "OpenCode", binary: "opencode",
	path: func(e Env) string { return filepath.Join(e.config(), "opencode", "opencode.json") },
	status: func(b []byte, st *Status) error {
		o, err := parseObject(b)
		if err != nil {
			return err
		}
		if prov := o.child("provider", false); prov != nil {
			if r := prov.child(ProviderKey, false); r != nil {
				st.Configured = true
				if opts := r.child("options", false); opts != nil {
					st.BaseURL, st.KeyHint = opts.str("baseURL"), mask(opts.str("apiKey"))
				}
				if ms := r.child("models", false); ms != nil {
					st.Models = append(st.Models, ms.keys...)
				}
			}
		}
		st.Model = strings.TrimPrefix(o.str("model"), ProviderKey+"/")
		return nil
	},
	apply: func(b []byte, p Params) ([]byte, error) {
		o, err := parseObject(b)
		if err != nil {
			return nil, err
		}
		ms := models(p)
		if len(ms) == 0 {
			return nil, fmt.Errorf("at least one model is required")
		}
		setOpencodeProvider(o, p)
		switch {
		case p.Active == nil:
			o.set("model", ProviderKey+"/"+ms[0])
		case *p.Active == "":
			o.set("model", "")
		default:
			o.set("model", ProviderKey+"/"+*p.Active)
		}
		ex := newObject()
		ex.set("description", "Fast explorer subagent for codebase exploration")
		ex.set("mode", "subagent")
		ex.set("model", ProviderKey+"/"+firstNonEmpty(p.SubagentModel, ms[0]))
		o.child("agent", true).set("explorer", ex)
		return encode(o), nil
	},
	reset: func(b []byte) ([]byte, error) {
		o, err := parseObject(b)
		if err != nil {
			return nil, err
		}
		if prov := o.child("provider", false); prov != nil {
			prov.del(ProviderKey)
			if prov.len() == 0 {
				o.del("provider")
			}
		}
		if strings.HasPrefix(o.str("model"), ProviderKey+"/") {
			o.del("model")
		}
		dropExplorer(o)
		return encode(o), nil
	},
}

// setOpencodeProvider writes the provider into a config of OpenCode or Kilo.
func setOpencodeProvider(o *object, p Params) {
	r := o.child("provider", true).child(ProviderKey, true)
	if _, ok := r.get("npm"); !ok {
		r.set("npm", "@ai-sdk/openai-compatible")
	}
	opts := r.child("options", true)
	opts.set("baseURL", withV1(p.BaseURL))
	opts.set("apiKey", p.APIKey)
	mm := r.child("models", true)
	for _, m := range models(p) {
		e := mm.child(m, true)
		e.set("name", m)
		// OpenCode refuses image attachments for a model without this.
		mod := newObject()
		mod.set("input", []any{"text", "image"})
		mod.set("output", []any{"text"})
		e.set("modalities", mod)
		if _, ok := e.get("variants"); !ok && p.Levels != nil {
			if levels := p.Levels(m); len(levels) > 0 {
				vs := e.child("variants", true)
				for _, l := range levels {
					vs.child(l, true).set("reasoningEffort", l)
				}
			}
		}
	}
}

// dropExplorer removes the OpenCode subagent that uses this router.
func dropExplorer(o *object) {
	ag := o.child("agent", false)
	if ag == nil {
		return
	}
	if ex := ag.child("explorer", false); ex != nil && strings.HasPrefix(ex.str("model"), ProviderKey+"/") {
		ag.del("explorer")
		delEmpty(o, "agent")
	}
}

// ---------------- Factory Droid: ~/.factory/settings.json ----------------

const droidIDPrefix = "custom:" + DisplayName

func droidFilter(o *object) []any {
	arr, _ := o.vals["customModels"].([]any)
	out := []any{}
	for _, e := range arr {
		if m, ok := e.(*object); ok && strings.HasPrefix(m.str("id"), droidIDPrefix) {
			continue
		}
		out = append(out, e)
	}
	return out
}

var droidTool = tool{
	id: "droid", name: "Factory Droid", binary: "droid",
	path: func(e Env) string { return filepath.Join(e.Home, ".factory", "settings.json") },
	status: func(b []byte, st *Status) error {
		o, err := parseObject(b)
		if err != nil {
			return err
		}
		arr, _ := o.vals["customModels"].([]any)
		for _, e := range arr {
			if m, ok := e.(*object); ok && strings.HasPrefix(m.str("id"), droidIDPrefix) {
				st.Configured = true
				st.Models = append(st.Models, m.str("model"))
				st.BaseURL, st.KeyHint = m.str("baseUrl"), mask(m.str("apiKey"))
			}
		}
		return nil
	},
	apply: func(b []byte, p Params) ([]byte, error) {
		o, err := parseObject(b)
		if err != nil {
			return nil, err
		}
		ms := models(p)
		if len(ms) == 0 {
			return nil, fmt.Errorf("at least one model is required")
		}
		entries := droidFilter(o) // the user's own models keep their place
		for i, m := range ms {
			e := newObject()
			e.set("model", m)
			e.set("id", fmt.Sprintf("%s-%d", droidIDPrefix, i))
			e.set("index", i)
			e.set("baseUrl", withV1(p.BaseURL))
			e.set("apiKey", p.APIKey)
			e.set("displayName", m)
			e.set("maxOutputTokens", 131072)
			e.set("noImageSupport", false)
			e.set("provider", "openai")
			entries = append(entries, e)
		}
		// The default moves to the front, counted over the whole list as the
		// original does; "" means none.
		if p.Active == nil || *p.Active != "" {
			at := 0
			if p.Active != nil {
				at = max(0, slices.Index(ms, *p.Active))
			}
			first := entries[at]
			entries = append([]any{first}, slices.Delete(slices.Clone(entries), at, at+1)...)
			for i, e := range entries {
				if m, ok := e.(*object); ok {
					m.set("index", i)
				}
			}
		}
		o.set("customModels", entries)
		return encode(o), nil
	},
	reset: func(b []byte) ([]byte, error) {
		o, err := parseObject(b)
		if err != nil {
			return nil, err
		}
		if _, ok := o.get("customModels"); ok {
			if rest := droidFilter(o); len(rest) > 0 {
				o.set("customModels", rest)
			} else {
				o.del("customModels")
			}
		}
		return encode(o), nil
	},
}

// ---------------- Crush: $XDG_CONFIG_HOME/crush/crush.json ----------------

var crushTool = tool{
	id: "crush", name: "Crush", binary: "crush",
	path: func(e Env) string { return filepath.Join(e.config(), "crush", "crush.json") },
	status: func(b []byte, st *Status) error {
		o, err := parseObject(b)
		if err != nil {
			return err
		}
		st.Configured = anyProviderOn(o, "base_url", "20128")
		if prov := o.child("providers", false); prov != nil {
			if r := prov.child(ProviderKey, false); r != nil {
				st.Configured = st.Configured || r.str("base_url") != ""
				st.BaseURL, st.KeyHint = r.str("base_url"), mask(r.str("api_key"))
				arr, _ := r.vals["models"].([]any)
				for _, e := range arr {
					if m, ok := e.(*object); ok {
						st.Models = append(st.Models, m.str("id"))
					}
				}
			}
		}
		return nil
	},
	apply: func(b []byte, p Params) ([]byte, error) {
		o, err := parseObject(b)
		if err != nil {
			return nil, err
		}
		ms := models(p)
		if len(ms) == 0 {
			ms = []string{"provider/model-id"}
		}
		r := newObject()
		r.set("type", "openai-compat")
		r.set("base_url", withV1(p.BaseURL))
		r.set("api_key", p.APIKey)
		var list []any
		for _, m := range ms {
			e := newObject()
			e.set("id", m)
			e.set("name", m)
			e.set("context_window", 128000)
			list = append(list, e)
		}
		r.set("models", list)
		o.child("providers", true).set(ProviderKey, r)
		return encode(o), nil
	},
	reset: func(b []byte) ([]byte, error) {
		o, err := parseObject(b)
		if err != nil {
			return nil, err
		}
		if prov := o.child("providers", false); prov != nil {
			prov.del(ProviderKey)
			if prov.len() == 0 {
				o.del("providers")
			}
		}
		return encode(o), nil
	},
}
