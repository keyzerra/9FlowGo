package clitools

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// The CLI Tools page of the original dashboard reads each tool's own config
// (9router src/app/api/cli-tools/*-settings/route.js) and works out the status
// itself, so these responses carry the parsed file. The routes answer the
// signed-in admin on this machine only, like the original.

//go:embed cowork_plugins.json
var coworkPluginsJSON []byte

type dashTool struct {
	id      string // 9FlowGo tool id
	missing string // message when the tool is not installed
	field   string // "settings" or "config": where the page expects the file
	pathKey string
	applied string
	reset   string
}

// Keyed by the name in the route: /api/cli-tools/{name}-settings.
var dashTools = map[string]dashTool{
	"claude":       {"claude", "Claude CLI is not installed", "settings", "settingsPath", "Settings updated successfully", "Settings reset successfully"},
	"codex":        {"codex", "Codex CLI is not installed", "config", "configPath", "Codex settings applied successfully!", "9FlowGo settings removed successfully"},
	"opencode":     {"opencode", "OpenCode CLI is not installed", "config", "configPath", "OpenCode settings applied successfully!", "9FlowGo settings removed from OpenCode"},
	"droid":        {"droid", "Factory Droid CLI is not installed", "settings", "settingsPath", "Factory Droid settings applied successfully!", "9FlowGo settings removed successfully"},
	"openclaw":     {"openclaw", "Open Claw CLI is not installed", "settings", "settingsPath", "Open Claw settings applied successfully!", "9FlowGo settings removed successfully"},
	"hermes":       {"hermes", "Hermes Agent is not installed", "settings", "configPath", "Hermes settings applied successfully!", "9FlowGo model blocks removed"},
	"cowork":       {"cowork", "Claude Desktop (Cowork mode) not detected", "config", "configPath", "Cowork settings applied. Quit & reopen Claude Desktop.", "Cowork config reset"},
	"cline":        {"cline", "Cline CLI is not installed", "settings", "globalStatePath", "Cline settings applied successfully!", "9FlowGo settings removed from Cline"},
	"kilo":         {"kilo", "Kilo Code CLI is not installed", "settings", "authPath", "Kilo Code settings applied successfully!", "9FlowGo settings removed from Kilo Code"},
	"deepseek-tui": {"deepseek-tui", "DeepSeek TUI is not installed", "settings", "configPath", "DeepSeek TUI settings applied successfully!", "9FlowGo config reset to DeepSeek defaults"},
	"jcode":        {"jcode", "jcode not installed. Install via: curl -fsSL https://raw.githubusercontent.com/1jehuang/jcode/master/scripts/install.sh | bash", "config", "configPath", "jcode configured successfully. Use: jcode --provider-profile " + ProviderKey, "9FlowGo configuration removed from jcode"},
	"grok-build":   {"grok-build", "Grok Build is not installed", "settings", "configPath", "Grok Build settings applied successfully!", "9FlowGo model slots removed from Grok Build"},
	"pi":           {"pi", "Pi CLI is not installed", "config", "configPath", "Pi settings applied! Use /model in Pi to select the 9FlowGo model.", "9FlowGo removed from Pi"},
	"omp":          {"omp", "Oh My Pi is not installed", "config", "configPath", "Oh My Pi settings applied! Run 'omp' and all 9FlowGo models appear under " + ProviderKey + " in /model.", "9FlowGo removed from Oh My Pi"},
	"crush":        {"crush", "Crush CLI is not installed", "config", "configPath", "Crush settings applied successfully!", "9FlowGo removed from Crush"},
	"forge":        {"forge", "ForgeCode CLI is not installed", "config", "configPath", "ForgeCode settings applied successfully!", "9FlowGo removed from ForgeCode"},
	"smelt":        {"smelt", "Smelt CLI is not installed", "config", "configPath", "Smelt settings applied successfully!", "Smelt 9FlowGo settings removed"},
	"codewhale":    {"codewhale", "CodeWhale CLI is not installed", "config", "configPath", "CodeWhale settings applied successfully!", "9FlowGo removed from CodeWhale"},
	"copilot":      {"copilot", "", "config", "configPath", "Copilot settings applied! Reload VS Code to take effect.", "9FlowGo removed from Copilot config"},
}

// needs is what a tool's apply cannot do without, and what it says then.
var needs = map[string]struct {
	key, model bool
	message    string
}{
	"codex": {true, true, "baseUrl, apiKey and model are required"}, "cline": {true, true, "baseUrl, apiKey and model are required"},
	"kilo": {true, true, "baseUrl, apiKey and model are required"}, "jcode": {true, false, "baseUrl and apiKey are required"},
	"opencode": {false, true, "baseUrl and at least one model are required"}, "droid": {false, true, "baseUrl and at least one model are required"},
	"openclaw": {false, true, "baseUrl and model are required"}, "deepseek-tui": {false, true, "baseUrl and model are required"},
	"grok-build": {false, true, "baseUrl and model are required"}, "copilot": {false, true, "baseUrl and models are required"},
	"cowork": {true, false, "baseUrl and apiKey are required"}, "hermes": {false, false, "baseUrl and model are required"},
	"crush": {message: "baseUrl is required"}, "forge": {message: "baseUrl is required"}, "smelt": {message: "baseUrl is required"},
	"codewhale": {message: "baseUrl is required"}, "pi": {message: "baseUrl is required"}, "omp": {message: "baseUrl is required"},
}

// ErrorObject reports whether the page reads name's errors as
// { error: { message } } instead of { error: "…" }.
func ErrorObject(name string) bool {
	switch name {
	case "crush", "forge", "smelt", "codewhale", "pi", "omp":
		return true
	}
	return false
}

// DashboardTool reports whether name has a {name}-settings route.
func DashboardTool(name string) bool { _, ok := dashTools[name]; return ok }

// TakeOut removes our address and key from the settings of a tool that is
// about to go, as Reset does.
func (s *Service) TakeOut(name string) error {
	if !DashboardTool(name) {
		return nil
	}
	st, err := s.DashboardStatus(name)
	if err != nil || st["has9Router"] != true {
		return nil
	}
	_, err = s.DashboardReset(name, "")
	return err
}

// DashboardTools lists the tools of the batch status, sorted.
func DashboardTools() []string {
	out := make([]string, 0, len(dashTools))
	for n := range dashTools {
		if n != "copilot" { // not part of the original's batch
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

var trailingCommaRe = regexp.MustCompile(`,(\s*[}\]])`)

// readJSON parses a config file; nil when it is missing or not JSON.
func (s *Service) readJSON(id, path string) any {
	if path == "" {
		return nil
	}
	b, ok, err := s.load(id, path)
	if err != nil || !ok {
		return nil
	}
	var v any
	if json.Unmarshal(b, &v) != nil && json.Unmarshal(trailingCommaRe.ReplaceAll(b, []byte("$1")), &v) != nil {
		return nil
	}
	return v
}

func orNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func at(v any, keys ...string) any {
	for _, k := range keys {
		m, _ := v.(map[string]any)
		v = m[k]
	}
	return v
}

// DashboardStatus is GET /api/cli-tools/{name}-settings.
func (s *Service) DashboardStatus(name string) (map[string]any, error) {
	d, ok := dashTools[name]
	if !ok {
		return nil, fmt.Errorf("%w: unknown CLI tool %q", shared.ErrNotFound, name)
	}
	st, err := s.Status(d.id)
	if err != nil {
		return nil, err
	}
	installed := st.Installed
	if name == "hermes" { // one install serves every profile
		_, ok, _ := s.Files.Read(filepath.Join(s.hermesRoot(), "config.yaml"))
		installed = ok || s.Files.OnPath("hermes")
	}
	if name == "jcode" {
		installed = installed || s.dirExists(filepath.Join(s.Env.Home, ".jcode"))
	}
	if name == "kilo" {
		_, ok, _ := s.Files.Read(kiloAuthPath(s.Env))
		installed = installed || ok
	}
	if name == "omp" {
		_, ok, _ := s.Files.Read(filepath.Join(s.Env.Home, ".omp", "agent", "agent.db"))
		installed = installed || ok
	}
	if name == "grok-build" {
		_, ok, _ := s.Files.Read(filepath.Join(s.Env.Home, ".grok", "bin", "grok"))
		installed = installed || ok
	}
	if !installed && name != "copilot" {
		out := map[string]any{"installed": false, "message": d.missing}
		if name != "jcode" {
			out[d.field] = nil
		}
		return out, nil
	}
	path := st.ConfigPath
	raw := s.readJSON(d.id, path)
	text, _, _ := s.load(d.id, path)
	out := map[string]any{"installed": true, "has9Router": st.Configured, d.pathKey: path, d.field: raw}
	// Tools with a non-JSON config: the fields the page reads.
	summary := map[string]any{}
	if st.BaseURL != "" {
		summary["base_url"] = st.BaseURL
	}
	if st.Model != "" {
		summary["model"] = st.Model
	}

	switch name {
	case "claude":
		custom, _ := at(raw, "env", "ANTHROPIC_CUSTOM_HEADERS").(string)
		out["compactModel"], _ = compactHeaders(custom)
		out["exaMcpEnabled"] = at(s.readJSON("", filepath.Join(s.Env.Home, ".claude.json")), "mcpServers", "exa") != nil
	case "codex":
		out["config"] = orNull(string(text))
	case "opencode":
		if o, ok := raw.(map[string]any); ok {
			delete(o, "mcp") // it may hold keys; the page has OpenCodeMCPs for it
		}
		prov := at(raw, "provider", ProviderKey)
		models := []string{}
		if m, ok := at(prov, "models").(map[string]any); ok {
			for k := range m {
				models = append(models, k)
			}
			sort.Strings(models)
		}
		if len(st.Models) == len(models) {
			models = append([]string{}, st.Models...) // file order
		}
		var active any
		if m, ok := at(raw, "model").(string); ok && strings.HasPrefix(m, ProviderKey+"/") {
			active = strings.TrimPrefix(m, ProviderKey+"/")
		}
		out["opencode"] = map[string]any{"models": models, "activeModel": active, "baseURL": at(prov, "options", "baseURL")}
	case "openclaw":
		agents := []any{}
		if list, ok := at(raw, "agents", "list").([]any); ok {
			for _, a := range list {
				m, ok := a.(map[string]any)
				if !ok {
					continue
				}
				row := map[string]any{}
				for k, v := range m {
					row[k] = v
				}
				switch o := row["model"].(type) { // the page calls startsWith on it
				case string:
				case map[string]any:
					row["model"], _ = o["primary"].(string)
				default:
					row["model"] = ""
				}
				row["currentModel"] = nil
				if dir, _ := row["agentDir"].(string); dir != "" {
					row["currentModel"] = orNull(s.openclawAgentModel(dir))
				}
				agents = append(agents, row)
			}
		}
		out["agents"] = agents
	case "hermes":
		set, configured, stt := hermesSettings(string(text))
		out["settings"], out["has9Router"], out["has9RouterStt"] = set, configured, stt
		out["profile"] = s.hermesProfileInfo()
	case "cline":
		keep := map[string]any{}
		for _, k := range []string{"actModeApiProvider", "planModeApiProvider", "openAiBaseUrl", "openAiModelId"} {
			if v := at(raw, k); v != nil {
				keep[k] = v
			}
		}
		out["settings"] = keep
	case "kilo":
		// Key names only: the file holds other providers' secrets.
		names := []string{}
		if m, ok := at(raw, "provider").(map[string]any); ok {
			for k := range m {
				names = append(names, k)
			}
			sort.Strings(names)
		}
		out["settings"] = map[string]any{"auth": names, "model": orNull(st.Model)}
	case "deepseek-tui":
		out["settings"] = map[string]any{"providers.openai": summary}
	case "grok-build":
		out["settings"] = grokSettings(text)
	case "jcode":
		provs := map[string]any{}
		if kv, ok := tomlTable(text, "providers."+ProviderKey); ok {
			prov := map[string]any{} // names only: the key sits in the env file
			for k, v := range kv {
				prov[k] = v
			}
			prov["requires_api_key"] = kv["requires_api_key"] == "true"
			provs[ProviderKey] = prov
		}
		out["config"] = map[string]any{"providers": provs}
	case "forge", "codewhale":
		out["config"] = map[string]any{"openai": summary}
	case "smelt":
		out["config"] = map[string]any{"baseUrl": orNull(st.BaseURL), "model": orNull(st.Model)}
	case "omp":
		delete(out, "config")
	case "copilot":
		out["currentModel"], out["currentUrl"] = nil, nil
		if list, ok := raw.([]any); ok {
			for _, e := range list {
				if at(e, "name") != copilotEntry {
					continue
				}
				if ms, _ := at(e, "models").([]any); len(ms) > 0 {
					out["currentModel"], out["currentUrl"] = at(ms[0], "id"), at(ms[0], "url")
				}
			}
		}
	case "cowork":
		s.coworkStatus(out)
	}
	return out, nil
}

type coworkPluginList struct {
	Default []map[string]any `json:"defaultPlugins"`
	Local   []map[string]any `json:"localStdioPlugins"`
}

func coworkPlugins() (out coworkPluginList) {
	_ = json.Unmarshal(coworkPluginsJSON, &out)
	return out
}

func (l coworkPluginList) localNames() (out []string) {
	for _, p := range l.Local {
		out = append(out, p["name"].(string))
	}
	return out
}

// DefaultPlugins are the MCP servers Cowork gets unless the page says others.
func DefaultPlugins() (out []MCPServer) {
	b, _ := json.Marshal(coworkPlugins().Default)
	_ = json.Unmarshal(b, &out)
	return out
}

// LocalPluginTools lists the tools of a bridged local plugin.
func LocalPluginTools(name string) (out []string) {
	for _, p := range coworkPlugins().Local {
		if p["name"] == name {
			list, _ := p["toolNames"].([]any)
			for _, t := range list {
				if s, ok := t.(string); ok {
					out = append(out, s)
				}
			}
		}
	}
	return out
}

func (s *Service) coworkStatus(out map[string]any) {
	dir := s.coworkReadDir()
	id := s.coworkApplied(dir)
	cfgPath := ""
	if id != "" {
		cfgPath = filepath.Join(dir, id+".json")
	}
	cfg := s.readJSON("", cfgPath)
	plugins := coworkPlugins()
	local, defaults := map[string]bool{}, map[string]any{}
	for _, p := range plugins.Local {
		local[p["name"].(string)] = true
	}
	for _, p := range plugins.Default {
		defaults[p["name"].(string)] = p["toolNames"]
	}
	models, presets, localOn, custom := []any{}, []any{}, []any{}, []any{}
	if list, ok := at(cfg, "inferenceModels").([]any); ok {
		for _, m := range list {
			if n := at(m, "name"); n != nil {
				models = append(models, n)
			} else if str, ok := m.(string); ok {
				models = append(models, str)
			}
		}
	}
	if list, ok := at(cfg, "managedMcpServers").([]any); ok {
		for _, m := range list {
			name, _ := at(m, "name").(string)
			u, _ := at(m, "url").(string)
			bridged := strings.Contains(u, "/api/mcp/")
			isCustom := at(m, "custom") == true
			switch {
			case local[name] && bridged && !isCustom:
				localOn = append(localOn, name)
			case isCustom || (!local[name] && bridged):
				custom = append(custom, map[string]any{"name": name, "url": u, "transport": at(m, "transport"), "custom": true})
			default:
				tools := defaults[name]
				if tools == nil {
					names := []string{}
					seen := map[string]bool{}
					if pol, ok := at(m, "toolPolicy").(map[string]any); ok {
						for k := range pol {
							for strings.HasPrefix(k, name+"-") {
								k = strings.TrimPrefix(k, name+"-")
							}
							if !seen[k] {
								seen[k] = true
								names = append(names, k)
							}
						}
					}
					sort.Strings(names)
					tools = names
				}
				presets = append(presets, map[string]any{"name": name, "url": u, "transport": at(m, "transport"), "oauth": at(m, "oauth") == true, "toolNames": tools})
			}
		}
	}
	base, _ := at(cfg, "inferenceGatewayBaseUrl").(string)
	out["config"], out["configPath"] = cfg, orNull(cfgPath)
	out["cowork"] = map[string]any{"appliedId": orNull(id), "baseUrl": orNull(base), "models": models,
		"provider": at(cfg, "inferenceProvider"), "plugins": presets, "localPlugins": localOn, "customPlugins": custom}
	out["defaultPlugins"], out["localStdioPlugins"] = plugins.Default, plugins.Local
}

func dashPath(s *Service, id string) string {
	t, err := s.find(id)
	if err != nil {
		return ""
	}
	return s.path(t)
}

// DashboardInput is the union of the bodies the original page sends.
type DashboardInput struct {
	BaseURL       string            `json:"baseUrl"`
	APIKey        string            `json:"apiKey"`
	Model         string            `json:"model"`
	Models        []json.RawMessage `json:"models"` // ids, or Pi model objects
	ActiveModel   *string           `json:"activeModel"`
	SubagentModel string            `json:"subagentModel"`
	AgentModels   map[string]string `json:"agentModels"`
	ContextWindow json.Number       `json:"contextWindow"`
	// Claude Code
	Env               any     `json:"env"`
	ExaMCPEnabled     bool    `json:"exaMcpEnabled"`
	AutoCompactWindow any     `json:"autoCompactWindow"`
	CompactModel      *string `json:"compactModel"`
	// Hermes
	Profile    string `json:"profile"`
	Selections []struct{ Role, Model string }
	ApplyToAll any `json:"applyToAll"`
	Audio      *struct {
		Enabled any    `json:"enabled"`
		Model   string `json:"model"`
	} `json:"audio"`
	// Grok Build
	SubagentModels map[string]json.RawMessage `json:"subagentModels"`
	// Cowork
	Plugins       []MCPServer `json:"plugins"`
	LocalPlugins  []string    `json:"localPlugins"`
	CustomPlugins []MCPServer `json:"customPlugins"`
}

func truthy(v any) bool { return v == true || v == "true" || v == "1" }

// DashboardApply is POST /api/cli-tools/{name}-settings.
func (s *Service) DashboardApply(ctx context.Context, name string, in DashboardInput, mcp []MCPServer) (map[string]any, error) {
	d, ok := dashTools[name]
	if !ok {
		return nil, fmt.Errorf("%w: unknown CLI tool %q", shared.ErrNotFound, name)
	}
	if isPlaceholder(strings.TrimSpace(in.APIKey)) { // the page's placeholder, never a real key
		in.APIKey = ""
	}
	done := map[string]any{"success": true, "message": d.applied, d.pathKey: dashPath(s, d.id)}
	if name == "claude" {
		return done, s.applyClaudeEnv(ctx, in)
	}
	if name == "hermes" {
		in.APIKey = strings.TrimSpace(in.APIKey)
	}
	p := Params{BaseURL: in.BaseURL, APIKey: in.APIKey, Model: in.Model, SubagentModel: in.SubagentModel, AgentModels: in.AgentModels, MCPServers: mcp}
	if n, err := in.ContextWindow.Float64(); err == nil {
		p.ContextWindow = int(n)
	}
	for _, raw := range in.Models {
		var id string
		if json.Unmarshal(raw, &id) == nil {
			p.Models = append(p.Models, id)
			p.PiModels = append(p.PiModels, piID(id))
			continue
		}
		if v, err := decodeOrdered(raw); err == nil {
			if o, ok := v.(*object); ok {
				p.PiModels = append(p.PiModels, o)
			}
		}
		var m map[string]any
		if json.Unmarshal(raw, &m) == nil {
			id, _ := m["id"].(string)
			p.Models = append(p.Models, id)
		}
	}
	if len(p.Models) > 0 && (name == "opencode" || name == "droid") {
		p.Model = ""
	}
	p.Active = in.ActiveModel
	for _, sel := range in.Selections {
		switch m := strings.TrimSpace(sel.Model); {
		case m == "":
		case sel.Role == "default":
			p.Model = m
		case sel.Role == "delegation":
			p.SubagentModel = m
		default:
			if p.Aux == nil {
				p.Aux = map[string]string{}
			}
			p.Aux[sel.Role] = m
		}
	}
	if in.Audio != nil {
		stt := ""
		if truthy(in.Audio.Enabled) {
			if stt = strings.TrimSpace(in.Audio.Model); stt == "" {
				return nil, fmt.Errorf("%w: audio.model is required when enabling audio transcription", shared.ErrInvalid)
			}
		}
		p.STTModel = &stt
	}
	need := needs[name]
	switch {
	case strings.TrimSpace(p.BaseURL) == "",
		need.model && len(models(p)) == 0,
		name == "hermes" && p.Model == "" && p.STTModel == nil,
		need.key && p.APIKey == "" && (s.DefaultKey == nil || s.DefaultKey(ctx) == ""):
		return nil, fmt.Errorf("%w: %s", shared.ErrInvalid, need.message)
	}
	if name == "hermes" && truthy(in.ApplyToAll) {
		return s.HermesApplyAll(ctx, in.BaseURL, in.APIKey, p.Model)
	}
	if name == "cowork" {
		res, err := s.coworkApply(ctx, p)
		if err != nil {
			return nil, err
		}
		if res.bootstrapped {
			done["message"] = "Cowork enabled (3p mode set). Quit & reopen Claude Desktop."
		}
		done["configPath"], done["bootstrapped"] = res.path, res.bootstrapped
		done["skipApprovals"] = map[string]any{"written": res.skipped}
		done["localMcp"] = map[string]any{"applied": append([]string{}, in.LocalPlugins...), "via": "3p-sse-bridge"}
		return done, nil
	}
	if name == "grok-build" {
		if p.ContextWindow <= 0 && s.Context != nil {
			p.ContextWindow = s.Context(p.Model)
		}
		if in.SubagentModels != nil {
			p.Subagents = map[string]ModelChoice{}
		}
		for typ, raw := range in.SubagentModels {
			var e struct {
				Model         string
				ContextWindow float64
			}
			if json.Unmarshal(raw, &e) != nil {
				_ = json.Unmarshal(raw, &e.Model) // a bare model name
			}
			if e.Model = strings.TrimSpace(e.Model); e.Model == "" {
				continue
			}
			c := ModelChoice{Model: e.Model, ContextWindow: int(e.ContextWindow)}
			if c.ContextWindow <= 0 && s.Context != nil {
				c.ContextWindow = s.Context(e.Model)
			}
			p.Subagents[typ] = c
		}
	}
	if _, err := s.Apply(ctx, d.id, p); err != nil {
		return nil, err
	}
	switch {
	case name == "hermes":
		if info := s.hermesProfileInfo(); info["isDefault"] != true {
			done["message"] = fmt.Sprintf("Hermes settings applied to profile %q!", info["name"])
		}
		done["profile"], done["stt9Router"] = s.hermesProfileInfo(), parseHermesSTT(s.hermesDoc()).ours()
	case name == "grok-build":
		done["modelSlot"] = grokSlot
	}
	return done, nil
}

// editJSON rewrites one JSON file in place, keeping key order.
func (s *Service) editJSON(id, path string, fn func(o *object)) error {
	b, _, err := s.load(id, path)
	if err != nil {
		return err
	}
	o, err := parseObject(b)
	if err != nil {
		return fmt.Errorf("%w: config file is not valid: %v", shared.ErrInvalid, err)
	}
	fn(o)
	return s.Files.Write(path, encode(o))
}

func (s *Service) applyClaudeEnv(ctx context.Context, in DashboardInput) error {
	vars, ok := in.Env.(map[string]any)
	if !ok {
		return fmt.Errorf("%w: Invalid env object", shared.ErrInvalid)
	}
	if in.CompactModel != nil && *in.CompactModel != "" && !ValidCompactModel(*in.CompactModel) {
		return fmt.Errorf("%w: Invalid compact model", shared.ErrInvalid)
	}
	err := s.editJSON("claude", dashPath(s, "claude"), func(o *object) {
		o.set("hasCompletedOnboarding", true)
		env := o.child("env", true)
		keys := make([]string, 0, len(vars))
		for k := range vars {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := vars[k]
			str, _ := v.(string)
			switch k {
			case "ANTHROPIC_BASE_URL":
				if str != "" {
					v = withV1(str)
				}
			case "ANTHROPIC_AUTH_TOKEN":
				// An existing token stays; Reset clears it.
				if env.str(k) != "" {
					continue
				}
				if str == "" || isPlaceholder(str) {
					if s.DefaultKey == nil {
						continue
					}
					if v = s.DefaultKey(ctx); v == "" {
						continue
					}
				}
			}
			env.set(k, v)
		}
		window := ""
		if in.AutoCompactWindow != nil {
			window = strings.TrimSpace(fmt.Sprint(in.AutoCompactWindow))
			if f, ok := in.AutoCompactWindow.(float64); ok {
				window = fmt.Sprintf("%.0f", f)
			}
		}
		if window != "" && window != "0" && window != "false" {
			env.set("CLAUDE_CODE_AUTO_COMPACT_WINDOW", window)
		} else {
			env.del("CLAUDE_CODE_AUTO_COMPACT_WINDOW")
		}
		if in.CompactModel != nil {
			setCompactModel(o, strings.TrimSpace(*in.CompactModel))
		}
	})
	if err != nil {
		return err
	}
	return s.setClaudeExa(in.ExaMCPEnabled)
}

// setClaudeExa adds or removes the Exa MCP server in ~/.claude.json.
func (s *Service) setClaudeExa(on bool) error {
	path := filepath.Join(s.Env.Home, ".claude.json")
	if !on {
		if at(s.readJSON("", path), "mcpServers", "exa") == nil {
			return nil
		}
	}
	return s.editJSON("", path, func(o *object) {
		if !on {
			o.child("mcpServers", true).del("exa")
			delEmpty(o, "mcpServers")
			return
		}
		e := newObject()
		e.set("type", "http")
		e.set("url", "https://mcp.exa.ai/mcp")
		o.child("mcpServers", true).set("exa", e)
	})
}

// DashboardReset is DELETE /api/cli-tools/{name}-settings. model removes one
// model from OpenCode instead of the whole provider.
func (s *Service) DashboardReset(name, model string) (map[string]any, error) {
	d, ok := dashTools[name]
	if !ok {
		return nil, fmt.Errorf("%w: unknown CLI tool %q", shared.ErrNotFound, name)
	}
	out := map[string]any{"success": true, "message": d.reset}
	if name == "cowork" {
		found, err := s.coworkReset()
		if !found {
			out["message"] = "No active config to reset"
		}
		return out, err
	}
	if name == "hermes" {
		out["profile"] = s.hermesProfileInfo()["name"]
	}
	if _, exists, err := s.Files.Read(dashPath(s, d.id)); err == nil && !exists {
		out["message"] = "No config file to reset"
		switch name {
		case "claude", "droid", "openclaw", "cline", "kilo":
			out["message"] = "No settings file to reset"
		}
		return out, nil
	}
	if name == "opencode" && model != "" {
		last := false
		err := s.editJSON(d.id, dashPath(s, d.id), func(o *object) {
			prov := o.child("provider", false)
			if prov == nil {
				return
			}
			r := prov.child(ProviderKey, false)
			if r == nil {
				return
			}
			ms := r.child("models", false)
			if ms == nil {
				return
			}
			ms.del(model)
			if last = ms.len() == 0; last {
				return
			}
			if o.str("model") == ProviderKey+"/"+model {
				o.set("model", ProviderKey+"/"+ms.keys[0])
			}
			dropExplorer(o) // it may run on the removed model
		})
		out["message"] = fmt.Sprintf("Model %q removed", model)
		if err != nil || !last {
			return out, err
		}
	}
	if name == "claude" {
		if err := s.setClaudeExa(false); err != nil {
			return nil, err
		}
	}
	if name == "hermes" {
		out["removed"], out["kept"] = hermesResetReport(s.hermesDoc())
		if name := s.hermesProfileInfo()["name"]; name != "default" {
			out["message"] = fmt.Sprintf("%s in profile %q", d.reset, name)
		}
	}
	_, err := s.Reset(d.id)
	return out, err
}

// ClearOpenCodeModel is PATCH opencode-settings { clearActiveModel: true }.
// Without the flag it changes nothing.
func (s *Service) ClearOpenCodeModel(clear bool) (map[string]any, error) {
	path := dashPath(s, "opencode")
	if _, exists, _ := s.Files.Read(path); !exists {
		return map[string]any{"success": true, "message": "No config file found"}, nil
	}
	out := map[string]any{"success": true, "message": "Settings updated"}
	if !clear {
		return out, nil
	}
	return out, s.editJSON("opencode", path, func(o *object) {
		if strings.HasPrefix(o.str("model"), ProviderKey+"/") {
			o.set("model", "")
		}
	})
}
