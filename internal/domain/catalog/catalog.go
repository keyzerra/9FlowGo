// Package catalog models upstream providers, their models and model references.
package catalog

import (
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// AuthScheme describes how the credential is sent upstream.
type AuthScheme string

const (
	AuthBearer  AuthScheme = "bearer"         // Authorization: Bearer <secret>
	AuthXAPIKey AuthScheme = "x-api-key"      // x-api-key: <secret> (Anthropic)
	AuthGoogKey AuthScheme = "x-goog-api-key" // x-goog-api-key: <secret> (Gemini)
	AuthNone    AuthScheme = "none"
)

// Executor names a non-default upstream adapter.
const (
	ExecutorHTTP         = ""               // plain HTTP JSON/SSE (OpenAI, Claude, Gemini, Responses)
	ExecutorAzure        = "azure"          // Azure OpenAI deployments
	ExecutorBedrock      = "bedrock"        // AWS Bedrock (SigV4 + EventStream)
	ExecutorVertex       = "vertex"         // Google Vertex AI (service account or API key)
	ExecutorCopilot      = "github"         // GitHub Copilot (copilot token, /chat/completions + /responses + /v1/messages)
	ExecutorGeminiCLI    = "gemini-cli"     // Cloud Code Assist ({project, model, request} wrapper)
	ExecutorIFlow        = "iflow"          // iFlow (HMAC-SHA256 signed headers)
	ExecutorTrae         = "trae"           // Trae SOLO remote agent (session + events SSE)
	ExecutorGrokCLI      = "grok-cli"       // Grok CLI (cli-chat-proxy Responses API + x-grok-* headers)
	ExecutorCodex        = "codex"          // ChatGPT Codex backend (Responses API)
	ExecutorAntigravity  = "antigravity"    // Google Antigravity (Cloud Code envelope)
	ExecutorCommandCode  = "commandcode"    // CommandCode /alpha/generate (AI SDK NDJSON)
	ExecutorCodeBuddy    = "codebuddy"      // Tencent CodeBuddy CN and international
	ExecutorMiniMaxCode  = "minimax-code"   // MiniMax Code CN and global (Claude wire, desktop lease)
	ExecutorQoder        = "qoder"          // Qoder intl and CN (COSY-signed envelope)
	ExecutorKiro         = "kiro"           // Kiro / AWS CodeWhisperer (EventStream)
	ExecutorZed          = "zed"            // Zed hosted LLM aggregator (LLM token + NDJSON)
	ExecutorPplxWeb      = "perplexity-web" // Perplexity web SSE (cookie/accessToken)
	ExecutorGrokWeb      = "grok-web"       // Grok Web NDJSON (sso cookie, Cloudflare-gated)
	ExecutorDeepSeekWeb  = "deepseek-web"   // DeepSeek Web (userToken + PoW completion)
	ExecutorChatGptWeb   = "chatgpt-web"    // ChatGPT Web plain HTTP (Sentinel + /backend-api/f/conversation, picture_v2 image)
	ExecutorGeminiWeb    = "gemini-web"     // Gemini Web (browser-driven; chat guarded, image via prompt emulation)
	ExecutorMuseWeb      = "muse-web"       // Muse Web muse.ai Hatch (renewSession + chat; browser-driven media)
	ExecutorWindsurf     = "windsurf"       // Windsurf / Codeium gRPC-web (protobuf GetChatMessage)
	ExecutorMimoFree     = "mimo-free"      // Xiaomi MiMo free channel (bootstrap JWT + CLI fingerprint)
	ExecutorDevinCLI     = "devin-cli"      // Devin CLI over ACP JSON-RPC (stdio subprocess)
	ExecutorCursor       = "cursor"         // Cursor IDE AgentService h2 + legacy ChatService protobuf
	ExecutorClaude       = "claude"         // Claude Code OAuth (thinking replay + recovery)
	ExecutorOpenCode     = "opencode"       // OpenCode Free lane (/inference/v1, TLS fingerprint, session)
	ExecutorGoogleAIPlan = "google-ai-plan" // Google AI Ultra (Gemini → Interactions per-user quota)
)

// OAuthConfig describes a provider's OAuth 2.0 endpoints. Client credentials are
// supplied by the operator (see oauth-providers.json); none are built in.
type OAuthConfig struct {
	ClientID      string   `json:"clientId"`
	ClientSecret  string   `json:"clientSecret,omitempty"`
	AuthorizeURL  string   `json:"authorizeUrl,omitempty"`
	TokenURL      string   `json:"tokenUrl"`
	DeviceCodeURL string   `json:"deviceCodeUrl,omitempty"`
	Scopes        []string `json:"scopes,omitempty"`
	// UsePKCE enables S256 PKCE on the authorization-code flow.
	UsePKCE bool `json:"usePkce,omitempty"`
	// ExtraAuthParams are appended to the authorize URL.
	ExtraAuthParams map[string]string `json:"extraAuthParams,omitempty"`
}

// SupportsDevice reports whether the device-code flow is configured.
func (o *OAuthConfig) SupportsDevice() bool { return o != nil && o.DeviceCodeURL != "" }

// SupportsCode reports whether the authorization-code flow is configured.
func (o *OAuthConfig) SupportsCode() bool { return o != nil && o.AuthorizeURL != "" }

// Model is a model offered by a provider.
type Model struct {
	ID   string
	Name string
	Kind string // "" (chat), "embedding", "tts", "systemone", ...
	// Upstream, when set, is the id sent upstream instead of ID.
	Upstream string
	// PayloadShape is "questions" (default), "fields" or "any" for System One models.
	PayloadShape string
	// Transport overrides the provider's STT format for this model.
	Transport string
	// Params lists the request fields the model accepts (media models).
	Params []string
	// SupportedFormats, when set, lists the client wire formats whose
	// transport this model accepts (multi-endpoint providers).
	SupportedFormats []shared.Format
	// TargetFormat is the transport used when the client's format is not
	// supported by the model.
	TargetFormat shared.Format
	// Strip lists the content kinds the model cannot take ("image", "audio");
	// such blocks are removed from the request (9router PROVIDER_MODELS strip[]).
	Strip []string
	// ThinkingLevels, when set, are the reasoning levels the model accepts.
	ThinkingLevels []string
	// ResponsesLite marks Codex models that take tools and instructions as
	// input prefix items.
	ResponsesLite bool
}

// KindSystemOne marks System One decision/extraction models.
const KindSystemOne = "systemone"

// CustomModel is a user-added model id for a provider (dashboard "custom
// models"). Type is "llm", "embedding", "image", "tts", "stt", ...
type CustomModel struct {
	Provider  string          `json:"providerAlias"`
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Name      string          `json:"name,omitempty"`
	Caps      map[string]bool `json:"caps,omitempty"`
	Transport string          `json:"transport,omitempty"`
	Upstream  string          `json:"upstreamModelId,omitempty"`
}

// Kind maps the custom model type to Model.Kind ("" for chat).
func (c CustomModel) Kind() string {
	switch c.Type {
	case "", "llm":
		return ""
	case "embeddings":
		return "embedding"
	}
	return c.Type
}

// WithCustom returns p with the custom models that belong to it appended
// (an id already in the catalog is left as is).
func (p Provider) WithCustom(cms []CustomModel) Provider {
	added := false
	for _, c := range cms {
		if !p.Named(c.Provider) {
			continue
		}
		if m, ok := p.Model(c.ID); ok && m.Kind == c.Kind() {
			continue
		}
		if !added {
			p.Models = append([]Model(nil), p.Models...)
			added = true
		}
		m := Model{ID: c.ID, Name: c.Name, Kind: c.Kind(), Upstream: c.Upstream, Transport: c.Transport}
		if m.Kind == KindSystemOne {
			m.PayloadShape = "any" // the user's own model may decide or extract
		}
		p.Models = append(p.Models, m)
	}
	return p
}

// Model returns the provider's model entry for id, if listed.
func (p Provider) Model(id string) (Model, bool) {
	for _, m := range p.Models {
		if m.ID == id {
			return m, true
		}
	}
	return Model{}, false
}

// Provider is an upstream AI service and how to talk to it.
type Provider struct {
	ID      string
	Alias   string
	Aliases []string
	Name    string
	Format  shared.Format
	// BaseURL is the full chat endpoint (e.g. https://api.openai.com/v1/chat/completions).
	BaseURL string
	Auth    AuthScheme
	Headers map[string]string
	Models  []Model
	// NoAuth providers need no stored connection (e.g. local Ollama).
	NoAuth bool
	// ForceStream providers answer streaming requests only.
	ForceStream bool
	// Hidden marks a provider the registry keeps but does not advertise
	// (registry `hidden: true`): it still resolves for saved connections and
	// explicit model references, but the dashboard leaves it out of its
	// pickers. 9router hides the providers whose upstream service ended or
	// that it comments out of registry/index.js.
	Hidden bool
	// Custom marks providers that come from a user-defined ProviderNode.
	Custom bool
	// Executor selects the upstream adapter (ExecutorHTTP by default).
	Executor string
	// OAuth is set for providers that support OAuth sign-in.
	OAuth *OAuthConfig
	// Options lists connection options the provider needs (e.g. "region").
	Options []string
	// SystemOneURL is the System One endpoint; it may contain {accountId}
	// (connection option) and {model}.
	SystemOneURL string
	// SystemOnePath, when set, is appended to a base URL saved on the account.
	SystemOnePath string
	// CredentialFallback names the provider whose accounts serve this one when
	// it has none (ollama-search uses the Ollama chat key).
	CredentialFallback string
	// SystemOneHeaders are extra headers the System One endpoint needs
	// (systemoneConfig.headers; OpenCode's lanes want the official client
	// headers). They are sent only on System One calls, not on chat.
	SystemOneHeaders map[string]string
	// Media lists the non-chat services the provider offers, by kind
	// (MediaEmbeddings, MediaImage, ...).
	Media map[string]MediaConfig
	// Regions maps a "region" connection option to the API base (without
	// /chat/completions) for providers with region-bound keys; BaseURL is the
	// DefaultRegion's chat endpoint.
	Regions       map[string]string
	DefaultRegion string
	// Transports are alternative endpoints by wire format: a request is sent
	// to the one matching the client format so it needs no translation
	// (9router transports[] + resolveTransport).
	Transports []Transport
}

// Transport is one wire-format endpoint of a multi-endpoint provider.
// BaseURL is empty for region-bound providers (derived from the region).
type Transport struct {
	Format    shared.Format
	BaseURL   string
	URLSuffix string
	Auth      AuthScheme
	Headers   map[string]string
}

// ForSource returns the provider as it serves a request in client format src
// for model: the transport matching src when the model accepts it, else the
// transport of the model's target format, else the provider unchanged.
func (p Provider) ForSource(src shared.Format, model string) Provider {
	if len(p.Transports) == 0 {
		return p
	}
	find := func(f shared.Format) (Transport, bool) {
		for _, t := range p.Transports {
			if t.Format == f {
				return t, true
			}
		}
		return Transport{}, false
	}
	m, listed := p.Model(model)
	if target, formats, ok := openCodeFormats(p.ID, model, listed); ok {
		m.TargetFormat, m.SupportedFormats = target, formats
	}
	want := src
	if len(m.SupportedFormats) > 0 && !slices.Contains(m.SupportedFormats, src) {
		if m.TargetFormat == "" {
			return p
		}
		want = m.TargetFormat
	}
	t, ok := find(want)
	if !ok {
		if m.TargetFormat == "" {
			return p
		}
		if t, ok = find(m.TargetFormat); !ok {
			return p
		}
	}
	if t.Format != shared.FormatClaude && p.Format == shared.FormatClaude {
		p.Headers = maps.Clone(p.Headers)
		maps.DeleteFunc(p.Headers, func(k, _ string) bool { return strings.HasPrefix(strings.ToLower(k), "anthropic-") })
	}
	p.Format = t.Format
	if t.BaseURL != "" {
		p.BaseURL = t.BaseURL + t.URLSuffix
	}
	if t.Auth != "" {
		p.Auth = t.Auth
	}
	if len(t.Headers) > 0 {
		h := make(map[string]string, len(p.Headers)+len(t.Headers))
		for k, v := range p.Headers {
			h[k] = v
		}
		for k, v := range t.Headers {
			h[k] = v
		}
		p.Headers = h
	}
	return p
}

var (
	museSpark = regexp.MustCompile(`(?i)^muse[-_]?spark($|[-_:.\s])`)
	// openCodeFamilies place OpenCode's models that are in no list yet (its
	// catalog changes often) on the endpoint their family is served by.
	openCodeFamilies = []struct {
		match   *regexp.Regexp
		formats []shared.Format
	}{
		{regexp.MustCompile(`(?i)^(grok|gpt|muse[-_]?(spark|ember))`), []shared.Format{shared.FormatOpenAIResponses}},
		{regexp.MustCompile(`^deepseek-v4-(pro|flash)`), []shared.Format{shared.FormatOpenAI, shared.FormatClaude, shared.FormatOpenAIResponses}},
		{regexp.MustCompile(`^(minimax|qwen)`), []shared.Format{shared.FormatOpenAI, shared.FormatClaude}},
		{regexp.MustCompile(`(?i)^claude-`), []shared.Format{shared.FormatClaude}},
	}
)

// openCodeFormats is the endpoint choice OpenCode's providers make by model
// name; ok is false when the model's own entry decides.
func openCodeFormats(provider, model string, listed bool) (target shared.Format, formats []shared.Format, ok bool) {
	if provider != "opencode" && provider != "opencode-go" && provider != "opencode-zen" {
		return "", nil, false
	}
	base := model[strings.LastIndexByte(model, '/')+1:]
	if museSpark.MatchString(base) {
		return shared.FormatOpenAIResponses, []shared.Format{shared.FormatOpenAIResponses}, true
	}
	if listed {
		return "", nil, false
	}
	for _, f := range openCodeFamilies {
		if f.match.MatchString(base) {
			return f.formats[0], f.formats, true
		}
	}
	return shared.FormatOpenAI, []shared.Format{shared.FormatOpenAI}, true
}

// Media service kinds.
const (
	MediaEmbeddings = "embeddings"
	MediaImage      = "image"
	MediaTTS        = "tts"
	MediaSTT        = "stt"
	MediaVideo      = "video"
	MediaSearch     = "search"
	MediaSystemOne  = "systemone"
	MediaFetch      = "fetch"
	// MediaSearchChat is web search answered by a chat model with a search tool.
	MediaSearchChat = "searchChat"
)

// MediaConfig describes one media endpoint of a provider. Format selects the
// wire shape; the remaining fields are shape-specific and optional.
type MediaConfig struct {
	BaseURL      string            `json:"baseUrl"`
	Format       string            `json:"format,omitempty"`
	AuthType     string            `json:"authType,omitempty"`
	AuthHeader   string            `json:"authHeader,omitempty"`
	Method       string            `json:"method,omitempty"`
	Headers      map[string]string `json:"headers,omitempty"`
	DefaultModel string            `json:"defaultModel,omitempty"`
	DefaultVoice string            `json:"defaultVoice,omitempty"`
	Endpoint     string            `json:"endpoint,omitempty"` // searchChat endpoint ({model} allowed)
	PollURL      string            `json:"pollUrl,omitempty"`
	BodyFields   []string          `json:"bodyFields,omitempty"`
	SearchTypes  []string          `json:"searchTypes,omitempty"`
	Formats      []string          `json:"formats,omitempty"`
	DefaultMax   int               `json:"defaultMaxResults,omitempty"`
	MaxMax       int               `json:"maxMaxResults,omitempty"`
	TimeoutMs    int               `json:"timeoutMs,omitempty"`
	MaxChars     int               `json:"maxCharacters,omitempty"`
	CostPerQuery *float64          `json:"costPerQuery,omitempty"`
	CreditsPer   *float64          `json:"creditsPerResult,omitempty"`
	// ModelMap maps a model id to a router path (HuggingFace image).
	ModelMap        map[string]any    `json:"modelMap,omitempty"`
	ResponseFormats map[string]string `json:"responseFormats,omitempty"`
	Models          []Model           `json:"-"`
}

// MediaFor returns the provider's config for a media kind.
func (p Provider) MediaFor(kind string) (MediaConfig, bool) {
	c, ok := p.Media[kind]
	return c, ok
}

// Lookups returns every token that resolves to this provider.
func (p Provider) Lookups() []string {
	out := []string{p.ID}
	if p.Alias != "" && p.Alias != p.ID {
		out = append(out, p.Alias)
	}
	return append(out, p.Aliases...)
}

// Named reports whether token is one of p's names.
func (p Provider) Named(token string) bool {
	return token != "" && (token == p.ID || token == p.Alias || slices.Contains(p.Aliases, token))
}

// ModelRef points to a concrete model on a provider: "provider/model".
type ModelRef struct {
	Provider string
	Model    string
}

func (r ModelRef) String() string { return r.Provider + "/" + r.Model }

// IsZero reports whether r is empty.
func (r ModelRef) IsZero() bool { return r.Provider == "" && r.Model == "" }

// ParseModelString splits "provider/model". When the string has no slash it is a
// bare name (model alias or combo name) and bare is true.
// Only the first slash separates provider from model: "openrouter/meta/llama" →
// provider "openrouter", model "meta/llama".
func ParseModelString(s string) (ref ModelRef, bare bool) {
	s = strings.TrimSpace(s)
	i := strings.IndexByte(s, '/')
	if i <= 0 || i == len(s)-1 {
		return ModelRef{Model: s}, true
	}
	return ModelRef{Provider: s[:i], Model: s[i+1:]}, false
}

// ProviderNode is a user-registered OpenAI- or Anthropic-compatible endpoint.
type ProviderNode struct {
	ID      string
	Prefix  string // used as the provider token in model strings
	Name    string
	Format  shared.Format
	BaseURL string
	// Set by the repository; zero for nodes saved before they were kept.
	CreatedAt, UpdatedAt time.Time
}

// A node id tells its type and is what the dashboard calls the provider
// (9router's ids). It never changes, unlike the prefix.
const (
	OpenAINodePrefix    = "openai-compatible-"
	AnthropicNodePrefix = "anthropic-compatible-"
	// EmbeddingNodePrefix starts the id of a node that only serves embeddings.
	EmbeddingNodePrefix = "custom-embedding-"
)

// IsNodeID reports whether id is a node id rather than a provider name.
func IsNodeID(id string) bool {
	return strings.HasPrefix(id, OpenAINodePrefix) || strings.HasPrefix(id, AnthropicNodePrefix) ||
		strings.HasPrefix(id, EmbeddingNodePrefix)
}

// NodeIDPrefix is what the id of a new node with format f starts with.
func NodeIDPrefix(f shared.Format) string {
	switch f {
	case shared.FormatClaude:
		return AnthropicNodePrefix
	case shared.FormatOpenAIResponses:
		return OpenAINodePrefix + "responses-"
	}
	return OpenAINodePrefix + "chat-"
}

// Named reports whether token names the node: its prefix, or its id as the
// dashboard writes it in model strings.
func (n ProviderNode) Named(token string) bool {
	return token != "" && (n.Prefix == token || n.ID == token)
}

// Embedding reports whether the node only serves embeddings.
func (n ProviderNode) Embedding() bool { return strings.HasPrefix(n.ID, EmbeddingNodePrefix) }

// NewProviderNode validates and builds a ProviderNode.
// The base URL must be http(s) to limit SSRF to plain web endpoints.
func NewProviderNode(id, prefix, name string, format shared.Format, baseURL string) (ProviderNode, error) {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" || strings.ContainsAny(prefix, "/ ") {
		return ProviderNode{}, fmt.Errorf("%w: prefix must be non-empty without '/' or spaces", shared.ErrInvalid)
	}
	if format != shared.FormatOpenAI && format != shared.FormatClaude && format != shared.FormatOpenAIResponses {
		return ProviderNode{}, fmt.Errorf("%w: node format must be openai, openai-responses or claude", shared.ErrInvalid)
	}
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ProviderNode{}, fmt.Errorf("%w: baseUrl must be an absolute http(s) URL", shared.ErrInvalid)
	}
	if name == "" {
		name = prefix
	}
	return ProviderNode{ID: id, Prefix: prefix, Name: name, Format: format, BaseURL: strings.TrimRight(baseURL, "/")}, nil
}

// ToProvider exposes the node as a Provider. The base URL of a node is the API
// root (…/v1); the chat path is appended according to the format.
func (n ProviderNode) ToProvider() Provider {
	p := Provider{ID: n.Prefix, Name: n.Name, Format: n.Format, Custom: true}
	switch n.Format {
	case shared.FormatClaude:
		p.BaseURL = joinPath(n.BaseURL, "/messages")
		p.Auth = AuthXAPIKey
	case shared.FormatOpenAIResponses:
		p.BaseURL = joinPath(n.BaseURL, "/responses")
		p.Auth = AuthBearer
	default:
		p.BaseURL = joinPath(n.BaseURL, "/chat/completions")
		p.Auth = AuthBearer
	}
	return p
}

func joinPath(base, suffix string) string {
	if strings.HasSuffix(base, suffix) {
		return base
	}
	return base + suffix
}
