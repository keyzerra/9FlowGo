// Package catalog is the built-in provider registry adapter.
//
// providers.json is generated from the 9router JS registry
// (open-sse/providers/registry/*.js): API-key providers that speak the OpenAI or
// Claude format over a plain HTTP endpoint and need no special executor.
package catalog

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

//go:embed providers.json
var providersJSON []byte

type entry struct {
	ID      string   `json:"id"`
	Alias   string   `json:"alias"`
	Aliases []string `json:"aliases"`
	Name    string   `json:"name"`
	Format  string   `json:"format"`
	BaseURL string   `json:"baseUrl"`
	Auth    string   `json:"auth"`
	Models  []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"models"`
}

// Static is an in-memory ProviderCatalog.
type Static struct {
	byToken map[string]catalog.Provider
	list    []catalog.Provider
}

var _ port.ProviderCatalog = (*Static)(nil)

// Builtin loads the embedded catalog plus local no-auth providers.
func Builtin() (*Static, error) {
	ps, err := builtinProviders()
	if err != nil {
		return nil, err
	}
	return NewStatic(ps), nil
}

func builtinProviders() ([]catalog.Provider, error) {
	var entries []entry
	if err := json.Unmarshal(providersJSON, &entries); err != nil {
		return nil, fmt.Errorf("parse providers.json: %w", err)
	}
	var ps []catalog.Provider
	for _, e := range entries {
		p := catalog.Provider{
			ID: e.ID, Alias: e.Alias, Aliases: e.Aliases, Name: e.Name,
			Format: shared.Format(e.Format), BaseURL: e.BaseURL, Auth: catalog.AuthBearer,
		}
		if strings.Contains(e.BaseURL, "{") {
			// Only {accountId} (a connection option) is supported.
			if strings.Count(e.BaseURL, "{") != 1 || !strings.Contains(e.BaseURL, "{accountId}") {
				continue
			}
			p.Options = []string{"accountId"}
		}
		if e.Auth == "x-api-key" {
			p.Auth = catalog.AuthXAPIKey
		}
		for _, m := range e.Models {
			p.Models = append(p.Models, catalog.Model{ID: m.ID, Name: m.Name})
		}
		ps = append(ps, p)
	}
	ps = append(ps, extraProviders()...)
	ps = append(ps, moreProviders()...)
	ps = append(ps, catalog.Provider{
		ID: "ollama-local", Alias: "ollama-local", Name: "Ollama (local)", Format: shared.FormatOpenAI,
		BaseURL: "http://localhost:11434/v1/chat/completions", Auth: catalog.AuthNone, NoAuth: true,
	})
	// Embed first-party OAuth login config (item 1) so built-in providers that
	// ship a client ID can sign in without operator configuration. Applies to
	// every source (providers.json, moreProviders, extraProviders).
	for i := range ps {
		if oc, ok := BuiltinOAuth(ps[i].ID); ok {
			c := oc
			ps[i].OAuth = &c
		}
	}
	ps, err := mergeMedia(ps)
	if err != nil {
		return nil, err
	}
	if ps, err = applyOverlay(ps); err != nil {
		return nil, err
	}
	return ps, applyTransports(ps) // last: the overlay adds models with formats of their own
}

// NewStatic builds a catalog from providers (useful in tests).
func NewStatic(ps []catalog.Provider) *Static {
	s := &Static{byToken: map[string]catalog.Provider{}}
	sort.Slice(ps, func(i, j int) bool { return ps[i].ID < ps[j].ID })
	for _, p := range ps {
		s.list = append(s.list, p)
		for _, tok := range p.Lookups() {
			if _, taken := s.byToken[tok]; !taken {
				s.byToken[tok] = p
			}
		}
	}
	// Ids win over further names of other providers, but not over a main alias:
	// "mmf" is the free MiMo channel (alias of mimo-free), as in the original.
	for _, p := range ps {
		s.byToken[p.ID] = p
	}
	for _, p := range ps {
		if q, taken := s.byToken[p.Alias]; p.Alias != "" && taken && q.ID == p.Alias {
			s.byToken[p.Alias] = p
		}
	}
	return s
}

func (s *Static) Lookup(token string) (catalog.Provider, bool) {
	p, ok := s.byToken[token]
	return p, ok
}

func (s *Static) List() []catalog.Provider { return s.list }

// ListJSON returns a display-friendly view of the catalog for the management API.
func (s *Static) ListJSON() any {
	type model struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Kind string `json:"kind,omitempty"`
	}
	type prov struct {
		ID      string   `json:"id"`
		Alias   string   `json:"alias,omitempty"`
		Name    string   `json:"name"`
		Format  string   `json:"format"`
		NoAuth  bool     `json:"noAuth,omitempty"`
		Hidden  bool     `json:"hidden,omitempty"`
		Options []string `json:"options,omitempty"`
		OAuth   bool     `json:"oauth,omitempty"`
		Media   []string `json:"media,omitempty"`
		Models  []model  `json:"models"`
	}
	out := make([]prov, 0, len(s.list))
	for _, p := range s.list {
		ms := make([]model, 0, len(p.Models))
		for _, m := range p.Models {
			ms = append(ms, model{ID: m.ID, Name: m.Name, Kind: m.Kind})
		}
		var media []string
		for k := range p.Media {
			media = append(media, k)
		}
		sort.Strings(media)
		out = append(out, prov{ID: p.ID, Alias: p.Alias, Name: p.Name, Format: string(p.Format), NoAuth: p.NoAuth, Hidden: p.Hidden, Options: p.Options, OAuth: p.OAuth != nil, Media: media, Models: ms})
	}
	return out
}

func models(ids ...string) []catalog.Model {
	out := make([]catalog.Model, len(ids))
	for i, id := range ids {
		out[i] = catalog.Model{ID: id, Name: id}
	}
	return out
}

// openCodeSystemOneHeaders are the official client headers OpenCode's System
// One lanes expect (registry/opencode.js + opencode-zen.js systemoneConfig).
var openCodeSystemOneHeaders = map[string]string{
	"x-opencode-client": "desktop",
	"User-Agent":        "opencode/1.18.31",
}

// systemOne declares System One (decision model) endpoints, from the JS
// registry's systemoneConfig.
var systemOne = map[string]struct {
	url     string
	path    string // appended to a base URL saved on the account
	headers map[string]string
	models  []catalog.Model
}{
	"cloudflare-ai": {
		url: "https://api.cloudflare.com/client/v4/accounts/{accountId}/ai/run/{model}",
		models: []catalog.Model{
			{ID: "@cf/cloudflare/clef-flash", Name: "Clef Flash", Kind: catalog.KindSystemOne, Upstream: "clef-flash"},
			{ID: "@cf/cloudflare/clef", Name: "Clef", Kind: catalog.KindSystemOne, Upstream: "clef"},
			{ID: "@cf/cloudflare/clef-omni", Name: "Clef Omni", Kind: catalog.KindSystemOne, Upstream: "clef-omni"},
			{ID: "@cf/cloudflare/clairic", Name: "Clairic", Kind: catalog.KindSystemOne, Upstream: "clairic", PayloadShape: "fields"},
		},
	},
	"ollama": {
		url: "https://ollama.com/v1/systemone",
		models: []catalog.Model{
			{ID: "clef", Name: "Clef", Kind: catalog.KindSystemOne},
			{ID: "clef-flash", Name: "Clef Flash", Kind: catalog.KindSystemOne},
			{ID: "clef:cloud", Name: "Clef (Cloud)", Kind: catalog.KindSystemOne},
		},
	},
	"ollama-local": {
		url: "http://localhost:11434/v1/systemone", path: "/v1/systemone",
		models: []catalog.Model{
			{ID: "clef", Name: "Clef", Kind: catalog.KindSystemOne},
			{ID: "clef-flash", Name: "Clef Flash", Kind: catalog.KindSystemOne},
		},
	},
	"openrouter": {
		url:     "https://openrouter.ai/api/v1/systemone",
		headers: map[string]string{"HTTP-Referer": "https://endpoint-proxy.local", "X-Title": "Endpoint Proxy"},
		models: []catalog.Model{
			{ID: "typesafe/jev-1.13", Name: "Jev 1.13", Kind: catalog.KindSystemOne},
		},
	},
	"opencode-go": {
		url: "https://opencode.ai/inference/go/systemone/v1/systemone",
		models: []catalog.Model{
			{ID: "jev-1.14", Name: "Jev 1.14", Kind: catalog.KindSystemOne},
		},
	},
	// registry/opencode.js: the free lane needs no credential, so only the
	// "-free" decision model is offered there.
	"opencode": {
		url:     "https://opencode.ai/zen/v1/systemone",
		headers: openCodeSystemOneHeaders,
		models: []catalog.Model{
			{ID: "jev-1.13-free", Name: "Jev 1.13 Free", Kind: catalog.KindSystemOne},
		},
	},
	// registry/opencode-zen.js: the keyed lane carries both.
	"opencode-zen": {
		url:     "https://opencode.ai/zen/v1/systemone",
		headers: openCodeSystemOneHeaders,
		models: []catalog.Model{
			{ID: "jev-1.13", Name: "Jev 1.13", Kind: catalog.KindSystemOne},
			{ID: "jev-1.13-free", Name: "Jev 1.13 Free", Kind: catalog.KindSystemOne},
		},
	},
	"system-duo": {
		url: "https://app.vllm-sr.ai/v1/systemone",
		models: []catalog.Model{
			{ID: "vllm-sr/mobius-1-flash", Name: "MOBIUS-1 Flash", Kind: catalog.KindSystemOne},
			{ID: "vllm-sr/mobius-1", Name: "MOBIUS-1", Kind: catalog.KindSystemOne},
		},
	},
}

// applySystemOne attaches the System One endpoint, its headers and its
// decision models to every provider that declares one. Providers that set
// SystemOneURL themselves (nace, v1m) are left alone.
func applySystemOne(ps []catalog.Provider) {
	for i := range ps {
		so, ok := systemOne[ps[i].ID]
		if !ok || ps[i].SystemOneURL != "" {
			continue
		}
		ps[i].SystemOneURL, ps[i].SystemOnePath = so.url, so.path
		ps[i].SystemOneHeaders = so.headers
		ps[i].Models = mergeModels(ps[i].Models, so.models)
	}
}

// mergeModels replaces same-id entries of base with extra and appends the rest.
func mergeModels(base, extra []catalog.Model) []catalog.Model {
	idx := map[string]int{}
	for i, m := range base {
		idx[m.ID] = i
	}
	for _, m := range extra {
		if i, ok := idx[m.ID]; ok {
			base[i] = m
		} else {
			base = append(base, m)
		}
	}
	return base
}

// extraProviders are providers that need a non-chat URL scheme or their own
// executor, so they are declared here rather than generated.
func extraProviders() []catalog.Provider {
	return []catalog.Provider{
		codexProvider(),
		antigravityProvider(),
		commandCodeProvider(),
		kimchiProvider(),
		freepiProvider(),
		freepiAPIProvider(),
		agentasticProvider(),
		miniMaxCodeProvider("minimax-code", "mm", "MiniMax Code", "agent.minimax.cn"),
		miniMaxCodeProvider("minimax-code-global", "mmg", "MiniMax Code (Global)", "agent.minimax.io"),
		qoderProvider(QoderIntl),
		kiroProvider(),
		claudeProvider(),
		googleAIPlanProvider(),
		cursorProvider(),
		qoderProvider(QoderCN),
		codeBuddyProvider(CodeBuddyCN),
		codeBuddyProvider(CodeBuddyIntl),
		{
			// open-sse/providers/registry/github.js + executors/github.js.
			ID: "github", Alias: "gh", Name: "GitHub Copilot", Format: shared.FormatOpenAI,
			BaseURL: CopilotChatURL, Auth: catalog.AuthBearer, Executor: catalog.ExecutorCopilot,
			Headers: map[string]string{
				"copilot-integration-id": "vscode-chat", "editor-version": "vscode/1.110.0",
				"editor-plugin-version": "copilot-chat/0.38.0", "user-agent": "GitHubCopilotChat/0.38.0",
				"openai-intent": "conversation-panel", "x-github-api-version": "2025-04-01",
				"x-vscode-user-agent-library-version": "electron-fetch", "X-Initiator": "user",
				"Accept": "application/json", "Content-Type": "application/json",
			},
			Models: copilotModels(),
			Media: map[string]catalog.MediaConfig{
				"embeddings": {BaseURL: "https://api.githubcopilot.com/embeddings", AuthType: "apikey", AuthHeader: "bearer"},
			},
		},
		{
			// open-sse/providers/registry/gemini-cli.js + executors/gemini-cli.js.
			ID: "gemini-cli", Alias: "gc", Name: "Gemini CLI", Format: shared.FormatGemini,
			BaseURL: "https://cloudcode-pa.googleapis.com/v1internal", Auth: catalog.AuthBearer, Executor: catalog.ExecutorGeminiCLI,
			Models: []catalog.Model{
				{ID: "gemini-3.1-pro-preview", Name: "Gemini 3.1 Pro Preview"},
				{ID: "gemini-3-pro-preview", Name: "Gemini 3 Pro Preview"},
				{ID: "gemini-3-flash-preview", Name: "Gemini 3 Flash Preview"},
				{ID: "gemini-3.1-flash-lite-preview", Name: "Gemini 3.1 Flash Lite Preview"},
				{ID: "gemini-2.5-pro", Name: "Gemini 2.5 Pro"},
				{ID: "gemini-2.5-flash", Name: "Gemini 2.5 Flash"},
				{ID: "gemini-2.5-flash-lite", Name: "Gemini 2.5 Flash Lite"},
			},
		},
		{
			// open-sse/providers/registry/grok-cli.js + executors/grok-cli.js.
			ID: "grok-cli", Alias: "gcli", Aliases: []string{"grok-build", "gb"}, Name: "Grok CLI (Grok Build)", Format: shared.FormatOpenAIResponses,
			BaseURL: "https://cli-chat-proxy.grok.com/v1/responses", Auth: catalog.AuthBearer, Executor: catalog.ExecutorGrokCLI,
			Headers: map[string]string{"User-Agent": "grok-shell/1.0.44 (linux; x86_64)", "x-grok-client-identifier": "grok-shell", "x-grok-client-version": "1.0.44"},
			Models: []catalog.Model{
				{ID: "grok-build", Name: "Grok Build"},
				{ID: "grok-4.7", Name: "Grok 4.7"},
				{ID: "grok-4.5", Name: "Grok 4.5"},
				{ID: "grok-4.5-high", Name: "Grok 4.5 (High)", Upstream: "grok-4.5"},
				{ID: "grok-4.5-medium", Name: "Grok 4.5 (Medium)", Upstream: "grok-4.5"},
				{ID: "grok-4.5-low", Name: "Grok 4.5 (Low)", Upstream: "grok-4.5"},
			},
		},
		{
			// open-sse/providers/registry/zed.js + executors/zed.js. The model
			// list is live (cloud.zed.dev/models); any model id passes through.
			ID: "zed", Alias: "zd", Name: "Zed", Format: shared.FormatOpenAI,
			BaseURL: "https://cloud.zed.dev/completions", Auth: catalog.AuthBearer, Executor: catalog.ExecutorZed,
			Headers: map[string]string{"content-type": "application/json"},
		},
		{
			// open-sse/providers/registry/windsurf.js + executors/windsurf.js:
			// Codeium gRPC-web. The original comments this provider out of
			// registry/index.js ("no tool calling"), so it is registered here as
			// hidden: reachable by name, left out of the dashboard pickers.
			ID: "windsurf", Alias: "ws", Name: "Windsurf", Format: shared.FormatOpenAI, Hidden: true,
			BaseURL: "https://server.codeium.com/exa.language_server_pb.LanguageServerService/GetChatMessage",
			Auth:    catalog.AuthBearer, Executor: catalog.ExecutorWindsurf,
			Headers: map[string]string{
				"Content-Type": "application/grpc-web+proto",
				"Accept":       "application/grpc-web+proto",
				"X-Grpc-Web":   "1",
			},
			Models: windsurfModels,
		},
		{
			// open-sse/providers/registry/mimo-free.js + executors/mimo-free.js.
			// Hidden in the original: "MiMo free API service has ended".
			ID: "mimo-free", Alias: "mmf", Name: "MiMo Code Free", Format: shared.FormatOpenAI,
			BaseURL: "https://api.xiaomimimo.com/api/free-ai/openai/chat",
			Auth:    catalog.AuthNone, NoAuth: true, Hidden: true, Executor: catalog.ExecutorMimoFree,
			Models: []catalog.Model{{ID: "mimo-auto", Name: "MiMo Auto"}},
		},
		{
			// open-sse/providers/registry/mmf.js: the same endpoint behind an API
			// key, also hidden.
			ID: "mmf", Name: "MMF", Format: shared.FormatOpenAI,
			BaseURL: "https://api.xiaomimimo.com/api/free-ai/openai/chat",
			Auth:    catalog.AuthNone, NoAuth: true, Hidden: true,
			Models: []catalog.Model{{ID: "mimo-auto", Name: "MiMo Auto"}},
		},
		{
			// open-sse/providers/registry/devin-cli.js + executors/devin-cli.js.
			// Hidden in the original; noAuth — the local `devin` binary holds the
			// credentials and is spawned as an ACP subprocess.
			ID: "devin-cli", Alias: "dv", Aliases: []string{"devin"}, Name: "Devin CLI", Format: shared.FormatOpenAI,
			BaseURL: "devin://acp/stdio", Auth: catalog.AuthNone, NoAuth: true, Hidden: true, Executor: catalog.ExecutorDevinCLI,
			Models: []catalog.Model{
				{ID: "swe-1.6-fast", Name: "SWE-1.6 Fast"},
				{ID: "swe-1.6", Name: "SWE-1.6"},
				{ID: "swe-1.5-fast", Name: "SWE-1.5 Fast"},
				{ID: "swe-1.5", Name: "SWE-1.5"},
				{ID: "claude-opus-4.7-max", Name: "Claude Opus 4.7 Max"},
				{ID: "claude-opus-4.7-high", Name: "Claude Opus 4.7 High"},
				{ID: "claude-opus-4.7-medium", Name: "Claude Opus 4.7 Medium"},
				{ID: "claude-opus-4.7-low", Name: "Claude Opus 4.7 Low"},
				{ID: "claude-sonnet-4.6-thinking-1m", Name: "Claude Sonnet 4.6 Thinking 1M"},
				{ID: "claude-sonnet-4.6-thinking", Name: "Claude Sonnet 4.6 Thinking"},
				{ID: "claude-sonnet-4.6", Name: "Claude Sonnet 4.6"},
				{ID: "claude-opus-4.6-thinking", Name: "Claude Opus 4.6 Thinking"},
				{ID: "claude-opus-4.6", Name: "Claude Opus 4.6"},
				{ID: "claude-sonnet-4.5", Name: "Claude Sonnet 4.5"},
				{ID: "claude-haiku-4.5", Name: "Claude Haiku 4.5"},
				{ID: "gpt-5.5-xhigh", Name: "GPT-5.5 XHigh"},
				{ID: "gpt-5.5-high", Name: "GPT-5.5 High"},
				{ID: "gpt-5.5-medium", Name: "GPT-5.5 Medium"},
				{ID: "gpt-5.5-low", Name: "GPT-5.5 Low"},
				{ID: "gpt-5.4-high", Name: "GPT-5.4 High"},
				{ID: "gpt-5.4-medium", Name: "GPT-5.4 Medium"},
				{ID: "gpt-5.4-low", Name: "GPT-5.4 Low"},
				{ID: "gpt-5.3-codex-high", Name: "GPT-5.3 Codex High"},
				{ID: "gpt-5.3-codex-medium", Name: "GPT-5.3 Codex Medium"},
				{ID: "gpt-5.3-codex-low", Name: "GPT-5.3 Codex Low"},
				{ID: "gpt-5.2-high", Name: "GPT-5.2 High"},
				{ID: "gpt-5.2-medium", Name: "GPT-5.2 Medium"},
				{ID: "gpt-5.2-low", Name: "GPT-5.2 Low"},
				{ID: "gemini-3.1-pro-high", Name: "Gemini 3.1 Pro High"},
				{ID: "gemini-3.1-pro-low", Name: "Gemini 3.1 Pro Low"},
				{ID: "gemini-3.0-flash-high", Name: "Gemini 3 Flash High"},
				{ID: "gemini-2.5-pro", Name: "Gemini 2.5 Pro"},
				{ID: "deepseek-v4", Name: "DeepSeek V4"},
				{ID: "kimi-k2.6", Name: "Kimi K2.6"},
				{ID: "glm-5.1", Name: "GLM-5.1"},
			},
		},
		{
			// open-sse/providers/registry/trae.js + executors/trae.js.
			ID: "trae", Alias: "tr", Aliases: []string{"marscode"}, Name: "Trae", Format: shared.FormatOpenAI,
			BaseURL: "https://core-normal.trae.ai/api/remote/v1", Auth: catalog.AuthBearer, Executor: catalog.ExecutorTrae,
			Headers: map[string]string{"X-Trae-Client-Type": "web", "X-Preferenced-Language": "en", "Referer": "https://solo.trae.ai/"},
			Regions: map[string]string{"cn": "https://api.marscode.com", "sg": "https://api.trae.ai", "us": "https://www.trae.ai"}, DefaultRegion: "cn",
			Models: []catalog.Model{
				{ID: "auto", Name: "Auto (Server Picks)"},
				{ID: "work", Name: "Work (Fast)"},
				{ID: "gemini-3.1-pro", Name: "Gemini 3.1 Pro"},
				{ID: "gemini-3-flash-solo", Name: "Gemini 3 Flash"},
				{ID: "minimax-m3", Name: "MiniMax M3"},
				{ID: "minimax-m2.7", Name: "MiniMax M2.7"},
				{ID: "kimi-k2.5", Name: "Kimi K2.5"},
				{ID: "gpt-5.4", Name: "GPT 5.4"},
				{ID: "gpt-5.2", Name: "GPT 5.2"},
			},
		},
		{
			// open-sse/providers/registry/perplexity-web.js + executors/perplexity-web.js.
			ID: "perplexity-web", Alias: "perplexity-web", Aliases: []string{"pw"}, Name: "Perplexity Web (Pro/Max)", Format: shared.FormatOpenAI,
			BaseURL: "https://www.perplexity.ai/rest/sse/perplexity_ask", Auth: catalog.AuthBearer, Executor: catalog.ExecutorPplxWeb,
			Models: []catalog.Model{
				{ID: "pplx-auto", Name: "Perplexity Auto (Free)"},
				{ID: "pplx-sonar", Name: "Perplexity Sonar"},
				{ID: "pplx-gpt", Name: "GPT-5.4 (via Perplexity)"},
				{ID: "pplx-gemini", Name: "Gemini 3.1 Pro (via Perplexity)"},
				{ID: "pplx-sonnet", Name: "Claude Sonnet 4.6 (via Perplexity)"},
				{ID: "pplx-opus", Name: "Claude Opus 4.6 (via Perplexity)"},
				{ID: "pplx-nemotron", Name: "Nemotron 3 Super (via Perplexity)"},
			},
		},
		{
			// open-sse/providers/registry/grok-web.js + executors/grok-web.js.
			ID: "grok-web", Alias: "grok-web", Aliases: []string{"gw"}, Name: "Grok Web (Subscription)", Format: shared.FormatOpenAI,
			BaseURL: "https://grok.com/rest/app-chat/conversations/new", Auth: catalog.AuthBearer, Executor: catalog.ExecutorGrokWeb,
			Models: []catalog.Model{
				{ID: "grok-image", Name: "Grok Imagine Image", Kind: "image", Params: []string{"n", "size"}},
				{ID: "grok-video", Name: "Grok Imagine Video", Kind: "video", Params: []string{"seconds", "size"}},
				{ID: "grok-3", Name: "Grok 3"},
				{ID: "grok-3-mini", Name: "Grok 3 Mini (Thinking)"},
				{ID: "grok-3-thinking", Name: "Grok 3 Thinking"},
				{ID: "grok-4", Name: "Grok 4"},
				{ID: "grok-4-mini", Name: "Grok 4 Mini (Thinking)"},
				{ID: "grok-4-thinking", Name: "Grok 4 Thinking"},
				{ID: "grok-4-heavy", Name: "Grok 4 Heavy (SuperGrok)"},
				{ID: "grok-4.1-mini", Name: "Grok 4.1 Mini (Thinking)"},
				{ID: "grok-4.1-fast", Name: "Grok 4.1 Fast"},
				{ID: "grok-4.1-expert", Name: "Grok 4.1 Expert"},
				{ID: "grok-4.1-thinking", Name: "Grok 4.1 Thinking"},
				{ID: "grok-4.2", Name: "Grok 4.2 (4.20 Beta)"},
			},
		},
		{
			// open-sse/providers/registry/deepseek-web.js + executors/deepseek-web.js.
			ID: "deepseek-web", Alias: "deepseek-web", Aliases: []string{"ds-web"}, Name: "DeepSeek Web", Format: shared.FormatOpenAI,
			BaseURL: "https://chat.deepseek.com/api/v0/chat/completion", Auth: catalog.AuthBearer, Executor: catalog.ExecutorDeepSeekWeb,
			Models: []catalog.Model{
				{ID: "deepseek-v4-pro", Name: "DeepSeek V4 Pro"},
				{ID: "deepseek-v4-pro-think", Name: "DeepSeek V4 Pro Think"},
				{ID: "deepseek-v4-pro-search", Name: "DeepSeek V4 Pro Search"},
				{ID: "deepseek-v4-pro-think-search", Name: "DeepSeek V4 Pro Think+Search"},
				{ID: "deepseek-v4-flash", Name: "DeepSeek V4 Flash"},
				{ID: "deepseek-v4-flash-think", Name: "DeepSeek V4 Flash Think"},
				{ID: "deepseek-v4-flash-search", Name: "DeepSeek V4 Flash Search"},
				{ID: "deepseek-v4-flash-think-search", Name: "DeepSeek V4 Flash Think+Search"},
				{ID: "deepseek-chat", Name: "DeepSeek Chat"},
				{ID: "deepseek-reasoner", Name: "DeepSeek Reasoner"},
				{ID: "DeepSeek-R1", Name: "DeepSeek R1"},
				{ID: "DeepSeek-R1-Search", Name: "DeepSeek R1 Search"},
				{ID: "DeepSeek-V3.2", Name: "DeepSeek V3.2"},
				{ID: "DeepSeek-Search", Name: "DeepSeek Search"},
			},
		},
		{
			// open-sse/providers/registry/chatgpt-web.js + executors/chatgpt-web.js.
			ID: "chatgpt-web", Alias: "chatgpt-web", Aliases: []string{"cg"}, Name: "ChatGPT Web", Format: shared.FormatOpenAI,
			BaseURL: "https://chatgpt.com", Auth: catalog.AuthBearer, Executor: catalog.ExecutorChatGptWeb,
			Models: []catalog.Model{
				{ID: "gpt-5-6", Name: "GPT-5.6 Sol — Instant"},
				{ID: "gpt-5-6-thinking", Name: "GPT-5.6 Sol — Thinking"},
				{ID: "gpt-5-6-pro", Name: "GPT-5.6 Sol — Pro"},
				{ID: "gpt-5.6-luna-free", Name: "GPT-5.6 Luna — Free"},
				{ID: "gpt-5.6-luna-free-thinking", Name: "GPT-5.6 Luna — Free Thinking"},
				{ID: "gpt-5-5-instant", Name: "GPT-5.5 — Instant"},
				{ID: "gpt-5-5-thinking", Name: "GPT-5.5 — Thinking"},
				{ID: "gpt-5-5-pro", Name: "GPT-5.5 — Pro"},
				{ID: "gpt-image-2", Name: "GPT Image 2 (web)", Kind: "image", Params: []string{"n", "size"}},
			},
		},
		{
			// open-sse/providers/registry/gemini-web.js + executors/gemini-web.js.
			ID: "gemini-web", Alias: "gemini-web", Aliases: []string{"gweb"}, Name: "Gemini Web", Format: shared.FormatOpenAI,
			BaseURL: "https://gemini.google.com/app", Auth: catalog.AuthBearer, Executor: catalog.ExecutorGeminiWeb,
			Models: []catalog.Model{
				{ID: "gemini-3.1-pro", Name: "Gemini 3.1 Pro"},
				{ID: "gemini-3.7-flash", Name: "Gemini 3.7 Flash"},
				{ID: "gemini-3.1-flash-lite", Name: "Gemini 3.1 Flash-Lite"},
				{ID: "gemini-image", Name: "Gemini Image (web)", Kind: "image", Params: []string{"n", "size"}},
			},
		},
		{
			// open-sse/providers/registry/muse-web.js + executors/muse-web.js.
			ID: "muse-web", Alias: "muse-web", Aliases: []string{"mu"}, Name: "Muse Web", Format: shared.FormatOpenAI,
			BaseURL: "https://muse.ai", Auth: catalog.AuthBearer, Executor: catalog.ExecutorMuseWeb,
			Models: []catalog.Model{
				{ID: "muse-chat", Name: "Muse Chat"},
				{ID: "muse-image", Name: "Muse Image", Kind: "image", Params: []string{"n", "size"}},
				{ID: "muse-video", Name: "Muse Video", Kind: "video", Params: []string{"size", "seconds", "image"}},
			},
		},
		{
			// open-sse/providers/registry/iflow.js + executors/iflow.js.
			ID: "iflow", Alias: "if", Name: "iFlow AI", Format: shared.FormatOpenAI,
			BaseURL: "https://apis.iflow.cn/v1/chat/completions", Auth: catalog.AuthBearer, Executor: catalog.ExecutorIFlow,
			Headers: map[string]string{"User-Agent": "iFlow-Cli"},
			Models: []catalog.Model{
				{ID: "qwen3-coder-plus", Name: "Qwen3 Coder Plus"},
				{ID: "qwen3-max", Name: "Qwen3 Max"},
				{ID: "qwen3-vl-plus", Name: "Qwen3 VL Plus"},
				{ID: "qwen3-max-preview", Name: "Qwen3 Max Preview"},
				{ID: "qwen3-235b", Name: "Qwen3 235B A22B"},
				{ID: "qwen3-235b-a22b-instruct", Name: "Qwen3 235B A22B Instruct"},
				{ID: "qwen3-235b-a22b-thinking-2507", Name: "Qwen3 235B A22B Thinking"},
				{ID: "qwen3-32b", Name: "Qwen3 32B"},
				{ID: "kimi-k2", Name: "Kimi K2"},
				{ID: "deepseek-v3.2", Name: "DeepSeek V3.2 Exp"},
				{ID: "deepseek-v3.1", Name: "DeepSeek V3.1 Terminus"},
				{ID: "deepseek-v3", Name: "DeepSeek V3 671B"},
				{ID: "deepseek-r1", Name: "DeepSeek R1"},
				{ID: "glm-4.7", Name: "GLM 4.7"},
				{ID: "iflow-rome-30ba3b", Name: "iFlow ROME"},
			},
		},
		{
			// From 9router open-sse/providers/registry/xiaomi-mimo.js (API key
			// transport; the Desktop account-session route is not ported).
			ID: "xiaomi-mimo", Alias: "xiaomi-mimo", Aliases: []string{"mimo", "xmd"}, Name: "Xiaomi MiMo", Format: shared.FormatOpenAI,
			BaseURL: "https://api.xiaomimimo.com/v1/chat/completions", Auth: catalog.AuthBearer,
			Models: []catalog.Model{
				{ID: "mimo-v2.6-pro", Name: "MiMo V2.6 Pro", Upstream: "xiaomi/mimo-v2.6-pro"},
				{ID: "mimo-v2.6-flash", Name: "MiMo V2.6 Flash", Upstream: "xiaomi/mimo-v2.6-flash"},
				{ID: "mimo-v2.6-pro-ultraspeed", Name: "MiMo V2.6 Pro UltraSpeed", Upstream: "xiaomi/mimo-v2.6-pro-ultraspeed"},
				{ID: "mimo-v2.5-pro", Name: "MiMo V2.5 Pro"}, {ID: "mimo-v2.5", Name: "MiMo V2.5"},
				{ID: "mimo-v2-omni", Name: "MiMo V2 Omni"}, {ID: "mimo-v2-flash", Name: "MiMo V2 Flash"},
			},
		},
		{
			// From 9router open-sse/providers/registry/gitlab.js (GitLab Duo,
			// personal access token on gitlab.com).
			ID: "gitlab", Alias: "gitlab", Name: "GitLab Duo", Format: shared.FormatOpenAI,
			BaseURL: "https://gitlab.com/api/v4/chat/completions", Auth: catalog.AuthBearer,
		},
		{
			ID: "gemini", Alias: "gemini", Name: "Google Gemini (AI Studio)", Format: shared.FormatGemini,
			BaseURL: "https://generativelanguage.googleapis.com/v1beta/models", Auth: catalog.AuthGoogKey,
			Models: models("gemini-3.1-pro-preview", "gemini-3-flash-preview", "gemini-3.1-flash-lite-preview",
				"gemini-2.5-pro", "gemini-2.5-flash", "gemini-2.5-flash-lite"),
		},
		{
			ID: "gemini-openai", Name: "Google Gemini (OpenAI-compatible)", Format: shared.FormatOpenAI,
			BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions", Auth: catalog.AuthBearer,
			Models: models("gemini-2.5-pro", "gemini-2.5-flash"),
		},
		{
			ID: "mistral", Alias: "mistral", Name: "Mistral", Format: shared.FormatOpenAI,
			BaseURL: "https://api.mistral.ai/v1/chat/completions", Auth: catalog.AuthBearer,
			Models: models("mistral-large-latest", "mistral-medium-latest", "codestral-latest"),
		},
		{
			ID: "xai", Alias: "xai", Name: "xAI", Format: shared.FormatOpenAI,
			BaseURL: "https://api.x.ai/v1/chat/completions", Auth: catalog.AuthBearer,
			Models: models("grok-4.7", "grok-4.6", "grok-4.5", "grok-4", "grok-4-fast-reasoning", "grok-code-fast-1", "grok-3"),
		},
		{
			ID: "ollama", Alias: "ollama", Aliases: []string{"olc", "ollama-cloud"}, Name: "Ollama Cloud", Format: shared.FormatOpenAI,
			BaseURL: "https://ollama.com/v1/chat/completions", Auth: catalog.AuthBearer,
			Models: models("gpt-oss:120b", "glm-5.4", "kimi-k3.1-pro", "deepseek-v4.1-flash:cloud", "qwen3.5", "minimax-m3"),
		},
		{
			// registry/opencode.js + executors/opencode.js — OpenCode Free lane.
			ID: "opencode", Alias: "oc", Name: "OpenCode Free", Format: shared.FormatOpenAI,
			BaseURL: "https://opencode.ai", Auth: catalog.AuthNone, NoAuth: true, Executor: catalog.ExecutorOpenCode,
			Headers: map[string]string{"x-opencode-client": "desktop"},
			Models: []catalog.Model{
				// The list of 2026-12-29, for when OpenCode does not answer (ModelsService.Public).
				{ID: "deepseek-v4.1-flash-free", Name: "DeepSeek V4.1 Flash Free"},
				{ID: "mimo-v2.6-flash-free", Name: "MiMo V2.6 Flash Free"},
				{ID: "muse-ember-1.1-free", Name: "Muse Ember 1.1 Free", TargetFormat: shared.FormatOpenAIResponses},
				{ID: "hy4-flash-free", Name: "Hy4.1 Flash Free"},
				{ID: "iceman-free", Name: "Iceman Free"},
				{ID: "flint-v1.1-free", Name: "Flint 1.1 Free"},
				{ID: "nemotron-3.5-lightning-free", Name: "Nemotron 3.5 Lightning Free"},
				{ID: "nemotron-3.5-super-vl-free", Name: "Nemotron 3.5 Super VL Free"},
			},
		},
		{
			// registry/topaz.js: listed with no service of its own yet.
			ID: "topaz", Alias: "topaz", Name: "Topaz", Auth: catalog.AuthBearer,
		},
		{
			ID: "azure", Alias: "azure", Name: "Azure OpenAI", Format: shared.FormatOpenAI,
			Executor: catalog.ExecutorAzure, Auth: catalog.AuthBearer,
			Options: []string{"endpoint", "apiVersion", "deployment", "deploymentMode", "organization"},
		},
		{
			ID: "bedrock", Alias: "br", Name: "AWS Bedrock (Claude)", Format: shared.FormatClaude,
			Executor: catalog.ExecutorBedrock, Auth: catalog.AuthBearer,
			Options: []string{"region", "accessKeyId", "sessionToken", "profile"},
			Models: models("us.anthropic.claude-opus-4-5-20251101-v1:0", "us.anthropic.claude-sonnet-4-5-20250929-v1:0",
				"us.anthropic.claude-sonnet-4-20250514-v1:0", "us.anthropic.claude-3-haiku-20240307-v1:0"),
		},
		{
			ID: "vertex", Alias: "vertex", Name: "Google Vertex AI", Format: shared.FormatGemini,
			Executor: catalog.ExecutorVertex, Auth: catalog.AuthBearer,
			Options: []string{"project", "location"},
			Models:  models("gemini-3.1-pro-preview", "gemini-3-flash-preview", "gemini-2.5-pro", "gemini-2.5-flash"),
		},
	}
}
