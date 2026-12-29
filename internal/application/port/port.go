// Package port defines the output (driven) ports the application layer needs.
// Adapters in internal/adapter/outbound implement them.
package port

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/access"
	"github.com/keyzerra/9FlowGo/internal/domain/arena"
	"github.com/keyzerra/9FlowGo/internal/domain/auth"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/combo"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/injection"
	"github.com/keyzerra/9FlowGo/internal/domain/proxypool"
	"github.com/keyzerra/9FlowGo/internal/domain/settings"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

// ---- Repositories ----

type ConnectionRepository interface {
	List(ctx context.Context) ([]*connection.Connection, error)
	ListByProvider(ctx context.Context, provider string) ([]*connection.Connection, error)
	Get(ctx context.Context, id string) (*connection.Connection, error)
	// Untroubled reports that MarkSuccess would change nothing.
	Untroubled(ctx context.Context, id string) (bool, error)
	Save(ctx context.Context, c *connection.Connection) error
	Delete(ctx context.Context, id string) error
}

type ComboRepository interface {
	Get(ctx context.Context, id string) (*combo.Combo, error)
	GetByName(ctx context.Context, name string) (*combo.Combo, error)
	List(ctx context.Context) ([]*combo.Combo, error)
	Save(ctx context.Context, c *combo.Combo) error
	Delete(ctx context.Context, id string) error
}

// AliasRepository stores model aliases: alias → "provider/model".
type AliasRepository interface {
	Get(ctx context.Context, alias string) (string, error)
	List(ctx context.Context) (map[string]string, error)
	Set(ctx context.Context, alias, target string) error
	Delete(ctx context.Context, alias string) error
}

type APIKeyRepository interface {
	Get(ctx context.Context, id string) (*access.APIKey, error)
	GetByKey(ctx context.Context, key string) (*access.APIKey, error)
	List(ctx context.Context) ([]*access.APIKey, error)
	Save(ctx context.Context, k *access.APIKey) error
	Delete(ctx context.Context, id string) error
}

type NodeRepository interface {
	Get(ctx context.Context, id string) (catalog.ProviderNode, error)
	List(ctx context.Context) ([]catalog.ProviderNode, error)
	Save(ctx context.Context, n catalog.ProviderNode) error
	Delete(ctx context.Context, id string) error
}

// ProviderImageRepository stores the pictures of custom providers.
type ProviderImageRepository interface {
	Image(ctx context.Context, id string) ([]byte, error)
	// ImageIDs are the providers that have one.
	ImageIDs(ctx context.Context) (map[string]bool, error)
	// SetImage replaces the picture; an empty one removes it.
	SetImage(ctx context.Context, id string, image []byte) error
}

type ProxyPoolRepository interface {
	Get(ctx context.Context, id string) (*proxypool.Pool, error)
	List(ctx context.Context) ([]*proxypool.Pool, error)
	Save(ctx context.Context, p *proxypool.Pool) error
	Delete(ctx context.Context, id string) error
}

// AuthConfigRepository stores the dashboard auth configuration (one row).
type AuthConfigRepository interface {
	Get(ctx context.Context) (auth.Config, error)
	Save(ctx context.Context, c auth.Config) error
}

type SettingsRepository interface {
	Get(ctx context.Context) (settings.Settings, error)
	Save(ctx context.Context, s settings.Settings) error
}

// UsageFilter narrows usage queries. Zero values mean "any".
type UsageFilter struct {
	Provider     string
	Model        string
	APIKeyID     string
	ConnectionID string
	Outcome      string // "success", "error" or "" (request details only)
	Since        time.Time
	Until        time.Time
	Limit        int
	Offset       int
}

type UsageRepository interface {
	Append(ctx context.Context, r usage.Record) error
	// KeyTotals sums what an API key spent since a time (zero = ever).
	KeyTotals(ctx context.Context, keyID string, since time.Time) (cost float64, tokens int64, err error)
	List(ctx context.Context, f UsageFilter) ([]usage.Record, error)
	// Totals sums the records matching f by provider, model, account, key and
	// endpoint. Like Hours it takes no Outcome, Until or Limit.
	Totals(ctx context.Context, f UsageFilter) ([]usage.Group, error)
	// Hours sums them by hour, newest first; Since counts from its full hour.
	Hours(ctx context.Context, f UsageFilter) ([]usage.Hour, error)
	// Minutes sums the records matching f by minute, for a short time back.
	Minutes(ctx context.Context, f UsageFilter) ([]usage.Hour, error)
	// SaveDetail stores one request detail and drops the oldest beyond keep.
	SaveDetail(ctx context.Context, d usage.Detail, keep int) error
	// Details lists request details, newest first, and counts all matches.
	Details(ctx context.Context, f UsageFilter) ([]usage.Detail, int, error)
	// DetailProviders lists the distinct providers among the details, sorted.
	DetailProviders(ctx context.Context) ([]string, error)
	// LastID is the id of the newest record (0 when empty).
	LastID(ctx context.Context) (int64, error)
}

// ModelPrefsRepository stores disabled model ids and custom models.
type ModelPrefsRepository interface {
	Disabled(ctx context.Context) (map[string][]string, error)
	Disable(ctx context.Context, provider string, ids []string) error
	// Enable re-enables ids; none means every model of the provider.
	Enable(ctx context.Context, provider string, ids []string) error
	CustomModels(ctx context.Context) ([]catalog.CustomModel, error)
	// AddCustom inserts or replaces m; it reports whether m is new.
	AddCustom(ctx context.Context, m catalog.CustomModel) (bool, error)
	DeleteCustom(ctx context.Context, provider, id, typ string) error
}

// BattleRepository stores the votes of the model arena.
type BattleRepository interface {
	Add(ctx context.Context, b arena.Battle) error
	// List returns every battle, oldest first.
	List(ctx context.Context) ([]arena.Battle, error)
	// Delete removes one battle; "" means all.
	Delete(ctx context.Context, id string) error
}

// InjectionRepository stores the instructions added to chat requests.
type InjectionRepository interface {
	// List returns them oldest first.
	List(ctx context.Context) ([]injection.Injection, error)
	Save(ctx context.Context, i injection.Injection) error
	Delete(ctx context.Context, id string) error
}

// BenchmarkRepository keeps the latest benchmark of every model.
type BenchmarkRepository interface {
	SaveBenchmark(ctx context.Context, b arena.Benchmark) error
	// ListBenchmarks returns them newest first.
	ListBenchmarks(ctx context.Context) ([]arena.Benchmark, error)
	ClearBenchmarks(ctx context.Context) error
}

// QuotaFetcher reads an account's plan quota / balance from the provider.
type QuotaFetcher interface {
	Supports(provider string) bool
	Fetch(ctx context.Context, q QuotaRequest) (map[string]any, error)
}

// QuotaResetter is implemented by a QuotaFetcher that can spend quota resets.
type QuotaResetter interface {
	ClaudeReset(ctx context.Context, q QuotaRequest, grantID, requestID string) (map[string]any, error)
	CodexCredits(ctx context.Context, q QuotaRequest) (map[string]any, error)
	CodexConsume(ctx context.Context, q QuotaRequest, redeemID string) (CodexRedeem, error)
}

// CodexRedeem is the outcome of spending a Codex reset credit.
type CodexRedeem struct {
	OK, NoCredit  bool
	Status        int
	Code, Message string
	Detail        string // the provider's error text
	WindowsReset  float64
	Credit        any
}

// QuotaRequest asks for the quota of one account.
type QuotaRequest struct {
	Provider string
	// Which of the two is set decides how some providers are called.
	APIKey, AccessToken string
	Options             map[string]string
	// Force skips answers kept from an earlier read.
	Force bool
	// Client carries the connection's proxy; nil uses the fetcher's own.
	Client *http.Client
}

type PricingRepository interface {
	Get(ctx context.Context, provider, model string) (usage.Pricing, bool, error)
	Set(ctx context.Context, provider, model string, p usage.Pricing) error
	List(ctx context.Context) (map[string]usage.Pricing, error)
	// Delete removes prices; "" matches any provider / model.
	Delete(ctx context.Context, provider, model string) error
}

// ---- Catalog ----

// ProviderCatalog is the built-in provider registry.
type ProviderCatalog interface {
	Lookup(idOrAlias string) (catalog.Provider, bool)
	List() []catalog.Provider
}

// ---- Translation (anti-corruption layer) ----

// SSEEvent is one server-sent event.
type SSEEvent struct {
	Event string
	Data  string
	// JSON is Data decoded, if somebody did that already: see Object.
	JSON map[string]any
}

// Object is Data as a JSON object; ok is false when it is not one.
func (e SSEEvent) Object() (v map[string]any, ok bool) {
	if e.JSON != nil {
		return e.JSON, true
	}
	return v, json.Unmarshal([]byte(e.Data), &v) == nil
}

// StreamTranslator converts upstream SSE events into client SSE bytes.
type StreamTranslator interface {
	// Event handles one upstream event and returns encoded client frames (may be empty).
	Event(ev SSEEvent) ([]byte, error)
	// Finish flushes trailing frames (e.g. "data: [DONE]").
	Finish() []byte
	// Usage returns the token usage seen in the stream.
	Usage() usage.TokenUsage
}

type Translator interface {
	// TranslateRequest converts a decoded request body from one format to another.
	TranslateRequest(from, to shared.Format, model string, body map[string]any, stream bool) (map[string]any, error)
	// TranslateResponse converts a complete non-streaming response body.
	TranslateResponse(from, to shared.Format, model string, body []byte) ([]byte, usage.TokenUsage, error)
	// NewStreamTranslator builds a translator for one streaming response.
	NewStreamTranslator(from, to shared.Format, model string) StreamTranslator
	// ForRequest is the translator for the answer to one request: tools that
	// were renamed for the provider get back the names the client gave them.
	ForRequest(from shared.Format, body map[string]any) Translator
}

// ---- Upstream ----

// UpstreamCall is one HTTP call to a provider.
// ActionListModels in UpstreamCall.Action asks for the provider's live
// model list ({data:[{id,name}]}) instead of a completion.
const ActionListModels = "list-models"

// ActionDryRun asks the executor to build the upstream request and return
// it as {url, headers, body} (credentials redacted) without sending it.
const ActionDryRun = "dry-run"

type UpstreamCall struct {
	Provider catalog.Provider
	// Model is the upstream model id (some providers put it in the URL).
	Model  string
	Secret string
	// APIKey is the connection's stored apiKey next to an OAuth access token
	// (iFlow, Windsurf, ...); empty for plain API-key connections.
	APIKey string
	// ConnectionID is the account serving the call (session scoping).
	ConnectionID string
	// ClientHeaders are the client's session-identifying headers, lowercase
	// keys (x-session-id, x-claude-code-session-id, ...): credentials.rawHeaders.
	ClientHeaders map[string]string
	// ClientKey, SourceFormat and ClientBody describe the request as the client
	// sent it (reasoning-replay scope). ClientBody is read-only.
	ClientKey    string
	SourceFormat shared.Format
	ClientBody   map[string]any
	// AccountChanged is set once another account already failed this request.
	AccountChanged bool
	// AvailableAccounts counts the eligible accounts left, this one included
	// (0 = unknown): with more than one an overload can fail over.
	AvailableAccounts int
	// Options are the connection's provider-specific settings (region, deployment, ...).
	Options map[string]string
	Body    []byte
	Stream  bool
	// Headers are extra headers forwarded from the client (e.g. anthropic-beta).
	Headers map[string]string
	// Endpoint, when set, selects a non-chat endpoint of an OpenAI-compatible
	// provider ("embeddings", "images/generations", "audio/speech", ...).
	Endpoint string
	// ContentType overrides application/json (e.g. multipart uploads).
	ContentType string
	// Bearer forces "Authorization: Bearer" (OAuth access tokens), whatever
	// the provider's API-key header is.
	Bearer bool
	// Lease marks a connection without a stored secret that borrows the token
	// of a desktop app for each call (MiniMax Code).
	Lease bool
	// Proxy routes the call through an outbound proxy; nil uses the default
	// transport (global outbound proxy setting or HTTP(S)_PROXY env).
	Proxy *ProxyRoute
	// Media, when set, calls one of the provider's media services
	// (catalog.Media*) instead of chat. Body is the client's JSON request
	// (multipart bytes for STT, with ContentType); the response is
	// normalized to the OpenAI-style shape of that service.
	Media string
	// Action is the video action (generations | edits | extensions).
	Action string
	// JobID polls an existing video job instead of creating one.
	JobID string
	// OnImage is called when a streamed image is complete, with the usage the
	// provider reported (nil when it reported none).
	OnImage func(usage map[string]any)
}

// ProxyRoute is the resolved outbound proxy for one call.
type ProxyRoute struct {
	URL     string
	NoProxy string
	// Relay makes URL a relay endpoint: the request is sent to it with
	// x-relay-target / x-relay-path headers, and x-relay-auth when the relay
	// has a secret. A relay is never replaced by a direct connection.
	Relay       bool
	RelaySecret string
	// NoReplay keeps a failed call from being sent again without the proxy
	// (its signature works once); hosts in NoProxy still go direct.
	NoReplay bool
	// Next is the route of hosts in NoProxy (nil = the default transport).
	Next *ProxyRoute
	// Strict: never fall back to a direct connection. With URL empty it
	// means "a strict pool was selected but is unusable": fail the call.
	Strict bool
}

// MayGoDirect reports whether a call whose proxy cannot be reached is sent
// over a direct connection instead.
func (r *ProxyRoute) MayGoDirect() bool { return r != nil && !r.Strict && !r.Relay && !r.NoReplay }

// Bypassed is the route of a host in NoProxy. A strict route stays strict: such
// a host may use another proxy, but never the direct connection.
func (r *ProxyRoute) Bypassed() *ProxyRoute {
	if r.Next == nil {
		if r.Strict {
			return &ProxyRoute{Strict: true}
		}
		return nil
	}
	n := *r.Next
	n.Strict = n.Strict || r.Strict
	return &n
}

// ProxyTestResult is the outcome of a proxy connectivity test.
type ProxyTestResult struct {
	OK     bool `json:"ok"`
	Status int  `json:"status,omitempty"`
	// StatusText is the reason phrase of Status ("OK").
	StatusText string `json:"statusText,omitempty"`
	LatencyMs  int64  `json:"latencyMs"`
	Error      string `json:"error,omitempty"`
}

// RelayDeployRequest asks a serverless platform to host the relay worker.
type RelayDeployRequest struct {
	Platform    string            // vercel | cloudflare | deno | netlify
	Name        string            // project / script / site name
	Secret      string            // baked into the worker
	Credentials map[string]string // platform token (+ accountId / orgDomain); never stored
}

// RelayDeployError is a refusal of the platform, worded for the dashboard.
type RelayDeployError struct {
	Status  int // HTTP status to answer with
	Message string
}

func (e *RelayDeployError) Error() string { return e.Message }

// RelayDeployer deploys the relay worker and returns its endpoint URL.
type RelayDeployer interface {
	Deploy(ctx context.Context, req RelayDeployRequest) (string, error)
	// Template returns the worker source for a manual deploy.
	Template(platform, secret string) (string, error)
}

// ProxyTester checks that a proxy can reach testURL.
type ProxyTester interface {
	Test(ctx context.Context, proxyURL, testURL string, timeout time.Duration) ProxyTestResult
	// TestRelay checks a relay endpoint by fetching testURL through it.
	TestRelay(ctx context.Context, relayURL, secret, testURL string, timeout time.Duration) ProxyTestResult
}

// UpstreamResponse is the raw provider reply. Body must be closed by the caller.
type UpstreamResponse struct {
	Status      int
	ContentType string
	RetryAfter  string
	// ResetsAt is the exact quota reset reported by the provider (resetsAtMs);
	// it overrides the backoff of the account that failed.
	ResetsAt time.Time
	Body     io.ReadCloser
	// Headers are extra answer headers for the client (Content-Disposition, ...).
	Headers map[string]string
	// Usage is the usage the provider reported when Body does not carry it.
	Usage map[string]any
}

type FreepiAd struct {
	ID       string `json:"id"`
	Headline string `json:"headline"`
	Body     string `json:"body"`
	CTA      string `json:"cta"`
	Brand    string `json:"brand"`
	URL      string `json:"url"`
}

// ErrUpstreamStalled is returned by a response body that sent nothing for too
// long while a JSON answer was being assembled (reported as 504).
var ErrUpstreamStalled = errors.New("Upstream Responses stream stalled while preparing JSON")

type UpstreamExecutor interface {
	Execute(ctx context.Context, call UpstreamCall) (*UpstreamResponse, error)
}

// TokenRefresher exchanges a refresh token for a new access token.
type TokenRefresher interface {
	Refresh(ctx context.Context, p catalog.Provider, refreshToken string) (connection.Tokens, error)
}

// CredentialRefresher refreshes a connection's credential in place.
type CredentialRefresher interface {
	Refresh(ctx context.Context, c *connection.Connection) (any, error)
}

// DeviceAuthorization is the start of an OAuth device-code flow (RFC 8628).
type DeviceAuthorization struct {
	DeviceCode              string
	UserCode                string
	VerificationURI         string
	VerificationURIComplete string
	ExpiresIn               time.Duration
	Interval                time.Duration
	// Internal carries provider-held state between StartDevice and PollDevice
	// (e.g. a stable kimi deviceId for the OAuth session). Never surfaced to
	// the operator.
	Internal map[string]any
}

// ErrAuthorizationPending / ErrSlowDown are returned while the user has not
// finished a device-code login yet.
var (
	ErrAuthorizationPending = errors.New("authorization_pending")
	ErrSlowDown             = errors.New("slow_down")
)

// SlowDownError is a slow_down that also carries the polling interval asked
// for by the provider (Freepi forwards GitHub's backoff in retry_after).
// It still satisfies errors.Is(err, ErrSlowDown), so a provider that omits the
// interval keeps the older +5s behavior.
type SlowDownError struct {
	RetryAfter time.Duration
}

func (e SlowDownError) Error() string { return ErrSlowDown.Error() }

func (e SlowDownError) Is(target error) bool { return target == ErrSlowDown }

// OAuthClient talks to a provider's OAuth 2.0 endpoints.
type OAuthClient interface {
	TokenRefresher
	AuthorizeURL(p catalog.Provider, redirectURI, state, codeChallenge string) (string, error)
	ExchangeCode(ctx context.Context, p catalog.Provider, code, redirectURI, codeVerifier, state string) (OAuthLogin, error)
	StartDevice(ctx context.Context, p catalog.Provider) (DeviceAuthorization, error)
	PollDevice(ctx context.Context, p catalog.Provider, deviceCode string, extra map[string]any) (OAuthLogin, error)
}

// OAuthLogin is the outcome of an OAuth login: the token set plus the richer
// credential fields the source mapTokens produces (scope, email, apiKey and
// provider-specific data). It mirrors the JS mapped token object.
type OAuthLogin struct {
	connection.Tokens
	Scope       string
	Email       string
	APIKey      string
	DisplayName string
	ProjectID   string
	// PSD is providerSpecificData (dpopJwk, agentKeyId, region, authMethod, …).
	PSD map[string]any
}

// Clock re-exports the domain clock.
type Clock = shared.Clock

// RequestLog writes per-request debug files (ENABLE_REQUEST_LOGS). Start
// returns nil when logging is off.
type RequestLog interface {
	Start(src, dst shared.Format, model string) RequestLogSession
}

// RequestLogSession records one request's stages.
type RequestLogSession interface {
	Client(endpoint string, body map[string]any)
	// OpenAI records the request as translated to OpenAI's format on the way.
	OpenAI(body map[string]any)
	Target(provider string, body []byte)
	Provider(status int, body []byte)
	ProviderStream(r io.ReadCloser) io.ReadCloser
	Converted(body []byte)
	ConvertedStream(r io.ReadCloser) io.ReadCloser
	Error(msg string)
}

// ---- MITM proxy ----

// MITMStatus is the state of the local interception proxy.
type MITMStatus struct {
	Running     bool
	PID         int
	CertExists  bool
	CertTrusted bool
	DNSStatus   map[string]bool // by tool
}

// MITMPortOwner is the program listening on port 443.
type MITMPortOwner struct {
	PID  int    `json:"pid"`
	Name string `json:"name"`
}

// MITMPortBusyError asks the user before the owner of port 443 is killed.
type MITMPortBusyError struct{ Owner MITMPortOwner }

func (e *MITMPortBusyError) Error() string {
	return fmt.Sprintf("Port 443 is already in use by %q (PID %d).", e.Owner.Name, e.Owner.PID)
}

// MITM controls the interception proxy, its certificate, hosts file entries
// and model mappings. An empty password falls back to the remembered one.
type MITM interface {
	// SudoPassword is the password the user gave earlier ("" when none).
	SudoPassword(ctx context.Context) string
	Status(ctx context.Context) MITMStatus
	Start(ctx context.Context, apiKey, sudoPassword string, forceKillPort443 bool) (pid int, err error)
	Stop(ctx context.Context, sudoPassword string) error
	SetDNS(ctx context.Context, tool string, on bool, sudoPassword string) error
	TrustCert(ctx context.Context, sudoPassword string) error
	KillByPIDFile()

	CachedPassword() string
	SetCachedPassword(string)
	SavedPassword(ctx context.Context) string
	NeedsSudoPassword() bool
	IsAdmin() bool
	IsWindows() bool

	Aliases(ctx context.Context, tool string) (json.RawMessage, error)
	AllAliases(ctx context.Context) (map[string]json.RawMessage, error)
	SetAliases(ctx context.Context, tool string, mappings json.RawMessage) (json.RawMessage, error)
}
