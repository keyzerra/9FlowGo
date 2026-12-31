// Package upstream calls provider HTTP APIs. HTTPExecutor covers every
// provider that speaks OpenAI-compatible, Anthropic Messages, Responses or
// Gemini over HTTP, and dispatches Azure, Bedrock and Vertex to their own
// request builders.
package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/realdns"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/useragent"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// AnthropicVersion is sent when the client did not provide one.
const AnthropicVersion = "2023-06-01"

// HTTPExecutor implements port.UpstreamExecutor.
type HTTPExecutor struct {
	Client  *http.Client
	vertex  *vertexTokens
	proxies *proxyClients
	now     func() time.Time
	// Translator lets provider executors that speak a different wire format
	// internally (Copilot's /v1/messages and /responses routes, Kiro, ...)
	// translate the request and convert the reply back to Provider.Format.
	Translator port.Translator
	// DataDir holds machine-id derived identities (Grok CLI agent id, ...).
	DataDir string
	copilot *copilotTokens
	// preview replaces every client by one that only looks at the request.
	preview *http.Client
}

// customExecutors are providers whose executor builds, sends and post-processes
// the upstream call itself (9router open-sse/executors/<id>.js).
var customExecutors = map[string]func(*HTTPExecutor, context.Context, port.UpstreamCall) (*port.UpstreamResponse, error){}

// providerHooks wrap the default HTTP path for one provider id (chat calls
// only); a hook returns errUseDefault to let the default path run.
var providerHooks = map[string]func(*HTTPExecutor, context.Context, port.UpstreamCall) (*port.UpstreamResponse, error){}

var errUseDefault = errors.New("use default executor path")

var _ port.UpstreamExecutor = (*HTTPExecutor)(nil)

// NewHTTPExecutor builds an executor with streaming-friendly timeouts: no overall
// deadline (streams can run for minutes) but bounded connect and header waits.
// Outbound proxies follow HTTP_PROXY / HTTPS_PROXY / NO_PROXY.
func NewHTTPExecutor(headerTimeout time.Duration) *HTTPExecutor {
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           realdns.Dial((&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext),
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: headerTimeout,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return NewHTTPExecutorWithClient(&http.Client{Transport: useragent.Wrap(tr)})
}

// NewHTTPExecutorWithClient is used by tests to inject a client.
func NewHTTPExecutorWithClient(c *http.Client) *HTTPExecutor {
	e := &HTTPExecutor{Client: c, now: time.Now, proxies: newProxyClients(c)}
	e.vertex = newVertexTokens(c, e.now)
	e.copilot = newCopilotTokens(e.now)
	return e
}

// send performs req through the call's proxy route, falling back to a direct
// connection when a non-strict proxy is unreachable (as executeOnce does).
func (e *HTTPExecutor) send(ctx context.Context, call port.UpstreamCall, req *http.Request) (*http.Response, error) {
	client, proxied, err := e.tlsOrRouteClient(call, req)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil && proxied && call.Proxy.MayGoDirect() && ctx.Err() == nil && isProxyError(err) && req.GetBody != nil {
		if body, berr := req.GetBody(); berr == nil {
			retry := req.Clone(ctx)
			retry.Body = body
			resp, err = e.Client.Do(retry)
		}
	}
	if err != nil && proxied {
		return nil, proxyFailure(err, call.Proxy)
	}
	return resp, err
}

// statesItsWait are providers whose Retry-After is the exact wait. The others
// keep the growing backoff of 9router, which knows neither of these two.
var statesItsWait = map[string]bool{"adaption": true, "system-duo": true}

// retryAfterTime reads a Retry-After header, in seconds or as a date; zero when
// there is none.
func retryAfterTime(v string, now time.Time) time.Time {
	if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
		return now.Add(time.Duration(n) * time.Second)
	}
	t, _ := http.ParseTime(v)
	return t
}

// upstreamResponse wraps an http.Response as a port.UpstreamResponse.
func upstreamResponse(resp *http.Response) *port.UpstreamResponse {
	return &port.UpstreamResponse{Status: resp.StatusCode, ContentType: resp.Header.Get("Content-Type"),
		RetryAfter: resp.Header.Get("Retry-After"), Body: resp.Body}
}

// errConfig marks a connection/provider misconfiguration (reported as 400).
var errConfig = errors.New("configuration error")

func configErr(format string, a ...any) error {
	return fmt.Errorf("%w: %s", errConfig, fmt.Sprintf(format, a...))
}

func (e *HTTPExecutor) Execute(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	if call.Provider.ID == "claude" || (call.Provider.Custom && call.Provider.Format == shared.FormatClaude) {
		// Keep claude-cli/x.y.z headers on the live npm version without
		// blocking the request on the lookup (claudeCliVersion.js runs this
		// lazily in the background).
		go EnsureClaudeCliVersion(context.Background(), e.Client)
	}
	if call.Provider.ID == "freepi-api" && call.Endpoint == "" && call.Media == "" && call.Action == "" {
		return e.executeFreepiAPI(ctx, call)
	}
	resp, err := e.executeOnce(ctx, call)
	if err != nil || resp == nil || resp.Status >= 300 || call.Media != "" || call.Action != "" {
		return resp, err
	}
	maybeUnwrapCline(resp, call)
	return e.withGeminiLongDecode(ctx, call, resp), nil
}

func (e *HTTPExecutor) executeOnce(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	if call.Action == port.ActionDryRun {
		if out := e.previewRequest(ctx, call); out != nil {
			return out, nil
		}
	}
	var (
		req *http.Request
		err error
	)
	// The proxied client (if any) is picked before building the request so
	// helper calls made while building it (Vertex token) use it too.
	pre, _, err := e.routeClient(call.Proxy, "")
	if err != nil {
		return errorResponse(http.StatusBadGateway, err.Error()), nil
	}
	ctx = context.WithValue(ctx, clientKey{}, pre)
	if run, ok := customExecutors[call.Provider.Executor]; ok && call.Media == "" && call.Action != port.ActionDryRun &&
		!(call.Endpoint == "systemone" && call.Provider.SystemOneURL != "") {
		if call.Endpoint != "" { // custom executors only speak chat
			return errorResponse(http.StatusBadRequest, "provider "+call.Provider.ID+" does not support /"+call.Endpoint), nil
		}
		return run(e, ctx, call)
	}
	if hook, ok := providerHooks[call.Provider.ID]; ok && call.Media == "" && call.Action == "" {
		if resp, err := hook(e, ctx, call); !errors.Is(err, errUseDefault) {
			return resp, err
		}
	}
	if call.Action == port.ActionListModels && call.Media == "" {
		return e.listModels(ctx, call)
	}
	if call.Media == catalog.MediaImage && call.Provider.Executor == catalog.ExecutorAntigravity {
		return e.antigravityImage(ctx, call)
	}
	if call.Media != "" {
		return e.media(ctx, call)
	}
	switch call.Provider.Executor {
	case catalog.ExecutorAzure:
		req, err = e.azureRequest(ctx, call)
	case catalog.ExecutorBedrock:
		req, err = e.bedrockRequest(ctx, call)
	case catalog.ExecutorVertex:
		req, err = e.vertexRequest(ctx, call)
	default:
		req, err = e.httpRequest(ctx, call)
	}
	if err != nil {
		if errors.Is(err, errConfig) {
			return errorResponse(http.StatusBadRequest, err.Error()), nil
		}
		return nil, err
	}

	if call.Action == port.ActionDryRun {
		return dryRun(req, call)
	}
	client, proxied, err := e.tlsOrRouteClient(call, req)
	if err != nil {
		return errorResponse(http.StatusBadGateway, err.Error()), nil
	}
	resp, err := client.Do(req)
	if err != nil && proxied && call.Proxy.MayGoDirect() && ctx.Err() == nil && isProxyError(err) && req.GetBody != nil {
		// Non-strict pool: the proxy is unreachable, go direct (as the original).
		body, berr := req.GetBody()
		if berr == nil {
			retry := req.Clone(ctx)
			retry.Body = body
			resp, err = e.Client.Do(retry)
		}
	}
	if err != nil {
		if proxied {
			return nil, proxyFailure(err, call.Proxy)
		}
		return nil, err
	}
	out := &port.UpstreamResponse{
		Status:      resp.StatusCode,
		ContentType: resp.Header.Get("Content-Type"),
		RetryAfter:  resp.Header.Get("Retry-After"),
		Body:        resp.Body,
	}
	if resp.StatusCode == http.StatusTooManyRequests && statesItsWait[call.Provider.ID] {
		out.ResetsAt = retryAfterTime(out.RetryAfter, time.Now())
	}
	if call.Provider.Executor == catalog.ExecutorBedrock && call.Stream && resp.StatusCode < 400 {
		out.Body = eventStreamToSSE(resp.Body)
		out.ContentType = "text/event-stream"
	}
	return out, nil
}

// Do sends a request the caller built, over the route of call.
func (e *HTTPExecutor) Do(call port.UpstreamCall, req *http.Request) (*http.Response, error) {
	client, _, err := e.tlsOrRouteClient(call, req)
	if err != nil {
		return nil, err
	}
	return client.Do(req)
}

// errorResponse fabricates an upstream-shaped error without a network call.
func errorResponse(status int, msg string) *port.UpstreamResponse {
	b, _ := json.Marshal(map[string]any{"error": map[string]any{"message": msg, "type": "invalid_request_error"}})
	return &port.UpstreamResponse{Status: status, ContentType: "application/json", Body: io.NopCloser(bytes.NewReader(b))}
}

// newRequest builds a POST with the common headers.
func newRequest(ctx context.Context, rawURL string, call port.UpstreamCall) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(call.Body))
	if err != nil {
		return nil, err
	}
	ct := call.ContentType
	if ct == "" {
		ct = "application/json"
	}
	req.Header.Set("Content-Type", ct)
	switch {
	case call.Stream:
		req.Header.Set("Accept", "text/event-stream")
	case call.Endpoint == "audio/speech":
		req.Header.Set("Accept", "*/*")
	default:
		req.Header.Set("Accept", "application/json")
	}
	for k, v := range call.Provider.Headers {
		req.Header.Set(k, v)
	}
	for k, v := range call.Headers {
		req.Header.Set(k, v)
	}
	if call.Provider.ID == "muse" && call.Bearer {
		req.Header.Set("x-api-version", "1.0.0") // subscription keys only
	}
	applySystemDuoSession(req, call)
	applyClaudeCliVersion(req)
	applyClaudeHeaders(req, call)
	return req, nil
}

// applySystemDuoSession names the conversation, so that System Duo's router
// stays with the model at work. The id is hashed, and left out when the client
// sends none: the router then goes by how the conversation starts.
func applySystemDuoSession(req *http.Request, call port.UpstreamCall) {
	if call.Provider.ID != "system-duo" {
		return
	}
	if id := ExtractClientSessionID(call.ClientHeaders, nil, "", true); id != "" {
		req.Header.Set("X-Session-Id", sha16(id))
	}
}

// applyClaudeHeaders mirrors applyClaudeRequestHeaders from claudeCloaking.js.
func applyClaudeHeaders(req *http.Request, call port.UpstreamCall) {
	provider := call.Provider.ID
	if call.Provider.Custom && call.Provider.Format == shared.FormatClaude {
		provider = "anthropic-compatible-" + provider
	}
	if provider != "claude" && !(strings.HasPrefix(provider, "anthropic-compatible-") && strings.HasPrefix(call.Model, "claude-")) {
		return
	}
	var body map[string]any
	_ = json.Unmarshal(call.Body, &body)
	clientBeta := ""
	for k, v := range call.Headers {
		if strings.EqualFold(k, "anthropic-beta") {
			clientBeta = v
			break
		}
	}
	oauth := strings.Contains(call.Secret, "sk-ant-oat")
	official := provider == "claude" || IsOfficialAnthropicBase(call.Provider.BaseURL)
	headers := map[string]string{}
	if v := req.Header.Get("Anthropic-Beta"); v != "" {
		headers["Anthropic-Beta"] = v
	}
	headers = ApplyClaudeRequestHeaders(headers, provider, call.Model, body, oauth, official, clientBeta)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if !official { // only Anthropic knows Claude Code's own flag
		flags := slices.DeleteFunc(splitBetaFlags(req.Header.Get("Anthropic-Beta")), func(f string) bool { return f == anthropicBetaCC })
		req.Header.Set("Anthropic-Beta", strings.Join(flags, ","))
	}
	if provider == "claude" {
		req.Header.Set("X-Stainless-Arch", MapStainlessArch())
		req.Header.Set("X-Stainless-Os", MapStainlessOs())
	}
}

func applyClaudeCliVersion(req *http.Request) {
	for k, vals := range req.Header {
		for i, v := range vals {
			if strings.Contains(v, "claude-cli/") {
				nh := ApplyClaudeCliVersion(map[string]string{k: v})
				vals[i] = nh[k]
			}
		}
	}
}

// httpRequest handles plain HTTP providers (catalog entries and user nodes).
func (e *HTTPExecutor) httpRequest(ctx context.Context, call port.UpstreamCall) (*http.Request, error) {
	u, err := resolveURL(call)
	if err != nil {
		return nil, err
	}
	call = applyProviderTransform(call)
	req, err := newRequest(ctx, u, call)
	if err != nil {
		return nil, err
	}
	setAuth(req, call)
	applyClineHeaders(req, call)
	applyKimiHeaders(req, call)
	applySystemOneHeaders(req, call)
	if call.Provider.Format == shared.FormatClaude && req.Header.Get("anthropic-version") == "" {
		req.Header.Set("anthropic-version", AnthropicVersion)
	}
	return req, nil
}

// applySystemOneHeaders adds what the System One endpoint needs on top of the
// common headers (handlers/systemoneCore.js): the registry's systemoneConfig
// headers, the official client session for OpenCode's lanes, and the "public"
// bearer that a no-auth free lane carries in place of a credential.
func applySystemOneHeaders(req *http.Request, call port.UpstreamCall) {
	if call.Endpoint != "systemone" {
		return
	}
	// The original sets no Accept at all, so the wire carries the HTTP client's
	// default; OpenCode's free lane is gated on the client's identity.
	req.Header.Set("Accept", "*/*")
	if call.Secret == "" && call.Provider.NoAuth {
		req.Header.Set("Authorization", "Bearer public")
	}
	for k, v := range call.Provider.SystemOneHeaders {
		req.Header.Set(k, v)
	}
	if isOpenCodeProvider(call.Provider.ID) {
		req.Header.Set("x-opencode-session", GenerateOpenCodeSessionID(time.Now()))
	}
}

// applyProviderTransform patches the request body for providers that need
// extra fields injected (e.g. Mistral's metadata.call_source).
func applyProviderTransform(call port.UpstreamCall) port.UpstreamCall {
	switch call.Provider.ID {
	case "mistral":
		call.Body = injectMistralMetadata(call.Body)
	case "nvidia":
		if call.Model == "nvidia/nemotron-3.5-lightning-30b-a3b" {
			call.Body = forceNonEmptyContent(call.Body)
		}
	case "kimchi":
		call.Body = KimchiTransformBody(call.Body, call.Model)
	}
	return call
}

// forceNonEmptyContent asks NVIDIA for an answer outside the reasoning, which
// this model otherwise leaves empty.
func forceNonEmptyContent(body []byte) []byte {
	var obj map[string]any
	if json.Unmarshal(body, &obj) != nil {
		return body
	}
	kw, _ := obj["chat_template_kwargs"].(map[string]any)
	if kw == nil {
		kw = map[string]any{}
	}
	kw["force_nonempty_content"] = true
	obj["chat_template_kwargs"] = kw
	return mustJSON(obj)
}

// injectMistralMetadata ensures metadata.call_source = "vibe_code" so Mistral
// routes Vibe-scoped API keys to vibe_budget instead of api_budget.
func injectMistralMetadata(body []byte) []byte {
	var obj map[string]any
	if json.Unmarshal(body, &obj) != nil {
		return body
	}
	meta, _ := obj["metadata"].(map[string]any)
	if meta == nil {
		meta = map[string]any{}
	}
	if v, ok := meta["call_source"]; !ok || v == nil || v == "" {
		meta["call_source"] = "vibe_code"
	}
	obj["metadata"] = meta
	out, err := json.Marshal(obj)
	if err != nil {
		return body
	}
	return out
}

func setAuth(req *http.Request, call port.UpstreamCall) {
	if call.Secret == "" {
		return
	}
	if call.Bearer {
		req.Header.Set("Authorization", "Bearer "+call.Secret)
		if call.Provider.Auth == catalog.AuthXAPIKey && (call.Provider.ID == "kimi" || strings.HasPrefix(call.Provider.ID, "opencode-")) {
			req.Header.Set("x-api-key", call.Secret) // their Claude endpoints read this one
		}
		return
	}
	switch call.Provider.Auth {
	case catalog.AuthXAPIKey:
		req.Header.Set("x-api-key", call.Secret)
		if call.Provider.Custom && !IsOfficialAnthropicBase(call.Provider.BaseURL) {
			// Third-party gateways read either header.
			req.Header.Set("Authorization", "Bearer "+call.Secret)
		}
	case catalog.AuthGoogKey:
		req.Header.Set("x-goog-api-key", call.Secret)
	case catalog.AuthNone:
	default:
		req.Header.Set("Authorization", "Bearer "+call.Secret)
	}
}

// resolveURL derives the request URL from the provider base URL:
//   - Gemini: {base}/{model}:generateContent | :streamGenerateContent?alt=sse
//   - other endpoints of an OpenAI-compatible provider: replace /chat/completions
func resolveURL(call port.UpstreamCall) (string, error) {
	base := call.Provider.BaseURL
	if call.Endpoint == "systemone" {
		if base = call.Provider.SystemOneURL; base == "" {
			return "", configErr("provider %s does not support System One", call.Provider.ID)
		}
		if strings.Contains(base, "{model}") {
			if !safeModelPath.MatchString(call.Model) || strings.Contains(call.Model, "..") {
				return "", configErr("invalid model id for System One")
			}
			base = strings.ReplaceAll(base, "{model}", call.Model)
		}
		return fillAccountID(base, call)
	}
	if len(call.Provider.Regions) > 0 {
		r := call.Options["region"]
		if r == "" {
			r = call.Provider.DefaultRegion
		}
		api, ok := call.Provider.Regions[r]
		if !ok {
			return "", configErr("provider %s: unknown region %q", call.Provider.ID, r)
		}
		api = strings.TrimRight(api, "/")
		if call.Provider.Format == shared.FormatClaude {
			// registry/xiaomi-tokenplan executor: Claude transport is /anthropic/v1/messages.
			base = strings.TrimSuffix(api, "/v1") + "/anthropic/v1/messages"
		} else {
			base = api + "/chat/completions"
		}
	}
	if call.Provider.ID == "kimi" && !call.Bearer && call.Secret != "" && !strings.HasPrefix(call.Secret, "sk-kimi-") {
		// Moonshot platform keys use the pay-as-you-go API, Kimi Code keys the
		// coding one (services/kimi.js KIMI_PLATFORM_ENDPOINTS).
		if u, ok := kimiPlatformEndpoints[call.Provider.Format]; ok {
			base = u
		}
	}
	if base == "" {
		return "", configErr("provider %s has no base URL", call.Provider.ID)
	}
	base, err := fillAccountID(base, call)
	if err != nil {
		return "", err
	}
	if call.Endpoint != "" {
		return endpointURL(base, call.Provider, call.Endpoint)
	}
	if call.Provider.Format == shared.FormatGemini {
		return geminiURL(strings.TrimRight(base, "/"), call.Model, call.Stream), nil
	}
	return base, nil
}

const kimiPlatformURL = "https://api.moonshot.ai/v1/chat/completions"

var kimiPlatformEndpoints = map[shared.Format]string{
	shared.FormatOpenAI:          kimiPlatformURL,
	shared.FormatClaude:          "https://api.moonshot.ai/anthropic/v1/messages",
	shared.FormatOpenAIResponses: "https://api.moonshot.ai/v1/responses",
}

var (
	safeAccountID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	safeModelPath = regexp.MustCompile(`^[A-Za-z0-9@][A-Za-z0-9@/._:-]{0,199}$`)
)

// fillAccountID substitutes the {accountId} connection option (e.g.
// Cloudflare Workers AI); the value is restricted so it cannot change the
// host or path structure.
func fillAccountID(base string, call port.UpstreamCall) (string, error) {
	if !strings.Contains(base, "{accountId}") {
		return base, nil
	}
	id := call.Options["accountId"]
	if !safeAccountID.MatchString(id) {
		return "", configErr("provider %s needs connection option 'accountId'", call.Provider.ID)
	}
	return strings.ReplaceAll(base, "{accountId}", id), nil
}

func geminiURL(base, model string, stream bool) string {
	m := url.PathEscape(strings.TrimPrefix(model, "models/"))
	if stream {
		return base + "/" + m + ":streamGenerateContent?alt=sse"
	}
	return base + "/" + m + ":generateContent"
}

// endpointURL maps a non-chat endpoint onto an OpenAI-compatible base URL.
func endpointURL(base string, p catalog.Provider, endpoint string) (string, error) {
	const chat = "/chat/completions"
	if p.Format != shared.FormatOpenAI || !strings.HasSuffix(base, chat) {
		return "", configErr("provider %s does not support /%s", p.ID, endpoint)
	}
	return strings.TrimSuffix(base, chat) + "/" + endpoint, nil
}

// ===================== Azure OpenAI =====================

// DefaultAzureAPIVersion is used when the connection sets none.
const DefaultAzureAPIVersion = "2024-10-21"

func (e *HTTPExecutor) azureRequest(ctx context.Context, call port.UpstreamCall) (*http.Request, error) {
	endpoint := strings.TrimRight(psdString(call, "endpoint"), "/")
	if endpoint == "" {
		return nil, configErr("azure connection needs option 'endpoint' (https://<resource>.openai.azure.com)")
	}
	if err := requireHTTPS(endpoint); err != nil {
		return nil, err
	}
	deployment := psdString(call, "deployment")
	if deployment == "" || (psdString(call, "deploymentMode") == "pool" && call.Model != "") {
		deployment = call.Model
	}
	version := psdString(call, "apiVersion")
	if version == "" {
		version = DefaultAzureAPIVersion
	}
	path := "chat/completions"
	if call.Endpoint != "" {
		path = call.Endpoint
	}
	u := fmt.Sprintf("%s/openai/deployments/%s/%s?api-version=%s", endpoint, url.PathEscape(deployment), path, url.QueryEscape(version))
	req, err := newRequest(ctx, u, call)
	if err != nil {
		return nil, err
	}
	if call.Bearer {
		req.Header.Set("Authorization", "Bearer "+call.Secret) // Entra ID token
	} else {
		req.Header.Set("api-key", call.Secret)
	}
	if org := psdString(call, "organization"); org != "" {
		req.Header.Set("OpenAI-Organization", org)
	}
	return req, nil
}

// requireHTTPS rejects operator-supplied endpoints that are not https URLs
// with a host, so a connection option cannot point at plain-http or file URLs.
func requireHTTPS(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return configErr("endpoint must be an https URL, got %q", raw)
	}
	return nil
}

// ===================== AWS Bedrock (Anthropic models) =====================

// BedrockAnthropicVersion is required in Bedrock's Anthropic request body.
const BedrockAnthropicVersion = "bedrock-2023-05-31"

func (e *HTTPExecutor) bedrockRequest(ctx context.Context, call port.UpstreamCall) (*http.Request, error) {
	region, err := bedrockRegion(call)
	if err != nil {
		return nil, err
	}
	var body map[string]any
	if err := json.Unmarshal(call.Body, &body); err != nil {
		return nil, configErr("bedrock body: %v", err)
	}
	delete(body, "model")
	delete(body, "stream")
	if call.Provider.Format == shared.FormatClaude {
		if _, ok := body["anthropic_version"]; !ok {
			body["anthropic_version"] = BedrockAnthropicVersion
		}
	} else {
		// xAI Grok on Bedrock speaks Chat Completions; usage options are not accepted.
		delete(body, "stream_options")
	}
	if fam, ok := bedrockFamilies[call.Provider.ID]; ok && !strings.Contains(call.Model, fam) {
		return nil, configErr("Bedrock model %q is not served by provider %s (expects %s models)", call.Model, call.Provider.ID, fam)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	call.Body = raw

	action := "invoke"
	if call.Stream {
		action = "invoke-with-response-stream"
	}
	host := "bedrock-runtime." + region + ".amazonaws.com"
	u := &url.URL{Scheme: "https", Host: host, Path: "/model/" + call.Model + "/" + action,
		RawPath: "/model/" + awsEscape(call.Model) + "/" + action}
	req, err := newRequest(ctx, u.String(), call)
	if err != nil {
		return nil, err
	}
	if call.Stream {
		req.Header.Set("Accept", "application/vnd.amazon.eventstream")
	}
	// anthropic-beta etc. go in the body on Bedrock, not as headers.
	req.Header.Del("anthropic-version")
	req.Header.Del("anthropic-beta")

	if err := e.signBedrock(ctx, req, raw, call, region); err != nil {
		return nil, err
	}
	return req, nil
}

// signBedrock authorizes req with the connection's profile, static keys or
// Bedrock API key.
func (e *HTTPExecutor) signBedrock(ctx context.Context, req *http.Request, raw []byte, call port.UpstreamCall, region string) error {
	if profile := call.Options["profile"]; profile != "" { // wins over stray keys
		creds, err := awsProfileCredentials(ctx, profile, e.now())
		if err != nil {
			return err
		}
		signV4(req, raw, creds, region, "bedrock", e.now())
	} else if keyID := call.Options["accessKeyId"]; keyID != "" {
		signV4(req, raw, awsCredentials{AccessKeyID: keyID, SecretAccessKey: call.Secret, SessionToken: call.Options["sessionToken"]},
			region, "bedrock", e.now())
	} else {
		req.Header.Set("Authorization", "Bearer "+call.Secret) // Bedrock API key
	}
	return nil
}

func bedrockRegion(call port.UpstreamCall) (string, error) {
	region := strings.TrimSpace(firstNonEmpty(call.Options["region"], os.Getenv("AWS_REGION"), os.Getenv("AWS_DEFAULT_REGION"), "us-east-1"))
	if !validRegion(region) {
		return "", configErr("invalid AWS region %q", region)
	}
	return region, nil
}

// bedrockListModels lists the account's models of the provider's family.
func (e *HTTPExecutor) bedrockListModels(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	region, err := bedrockRegion(call)
	if err != nil {
		return errorResponse(http.StatusBadRequest, err.Error()), nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://bedrock."+region+".amazonaws.com/foundation-models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if err := e.signBedrock(ctx, req, nil, call, region); err != nil {
		return errorResponse(http.StatusBadRequest, err.Error()), nil
	}
	resp, err := clientFrom(ctx, e.Client).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	var v struct {
		Message string `json:"message"`
		Models  []struct {
			ID   string `json:"modelId"`
			Name string `json:"modelName"`
		} `json:"modelSummaries"`
	}
	_ = json.Unmarshal(b, &v)
	if resp.StatusCode >= 400 {
		return errorResponse(resp.StatusCode, firstNonEmpty(v.Message, fmt.Sprintf("HTTP %d", resp.StatusCode))), nil
	}
	out := []any{}
	for _, m := range v.Models {
		if strings.Contains(m.ID, bedrockFamilies[call.Provider.ID]) {
			out = append(out, map[string]any{"id": m.ID, "name": m.Name})
		}
	}
	return jsonResult(map[string]any{"data": out})
}

// bedrockFamilies limits each Bedrock provider to the model family whose wire
// format it speaks, so a mismatch fails before a billed call.
var bedrockFamilies = map[string]string{"bedrock": "anthropic.", "bedrock-xai": "xai."}

func validRegion(r string) bool {
	if len(r) < 4 || len(r) > 32 {
		return false
	}
	for _, c := range r {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}
