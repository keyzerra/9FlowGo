package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/access"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/settings"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

// Media endpoints served through OpenAI-compatible providers.
const (
	EndpointEmbeddings     = "embeddings"
	EndpointImages         = "images/generations"
	EndpointSpeech         = "audio/speech"
	EndpointTranscriptions = "audio/transcriptions"
	EndpointSystemOne      = "systemone"
	EndpointVideo          = "videos"
	EndpointSearch         = "search"
	EndpointFetch          = "web/fetch"
	EndpointVoices         = "audio/voices"
)

// mediaKind maps an endpoint to the catalog media service it uses.
var mediaKind = map[string]string{
	EndpointEmbeddings:     catalog.MediaEmbeddings,
	EndpointImages:         catalog.MediaImage,
	EndpointSpeech:         catalog.MediaTTS,
	EndpointTranscriptions: catalog.MediaSTT,
	EndpointVideo:          catalog.MediaVideo,
	EndpointSearch:         catalog.MediaSearch,
	EndpointSystemOne:      catalog.MediaSystemOne,
	EndpointFetch:          catalog.MediaFetch,
	EndpointVoices:         catalog.MediaTTS,
}

// providerOnlyModel is the model id of provider-only services, so API-key
// allow lists can name them ("tavily/search", as /v1/models/info does).
var providerOnlyModel = map[string]string{EndpointSearch: "search", EndpointFetch: "fetch", EndpointVoices: "voices"}

// DefaultVideoProvider serves video requests whose model has no provider
// prefix (as the original: video was xAI-only at first).
const DefaultVideoProvider = "xai"

// MediaCommand is a non-chat request (embeddings, images, audio).
type MediaCommand struct {
	Endpoint string // one of the Endpoint* constants
	Model    string // as sent by the client
	APIKey   string
	// Body builds the upstream body for the resolved upstream model id; it
	// returns the body and its content type. JSON callers use JSONBody.
	Body func(upstreamModel string) ([]byte, string, error)
	// ProviderOnly: Model names a provider (or a combo of providers), not a
	// model: web search and web fetch.
	ProviderOnly bool
	// Action / JobID are the video action and the polled job.
	Action string
	JobID  string
	// ConnectionID is the preferred account (video polls go to the creating one).
	ConnectionID string
	// Validate checks the body once the client is authenticated and named a model.
	Validate func(ctx context.Context) error
	// Headers are forwarded to media adapters (e.g. idempotency-key).
	Headers map[string]string
}

// JSONBody returns a MediaCommand body builder that sets "model" in a JSON object.
func JSONBody(body map[string]any) func(string) ([]byte, string, error) {
	return func(model string) ([]byte, string, error) {
		c := make(map[string]any, len(body))
		for k, v := range body {
			c[k] = v
		}
		if model != "" {
			c["model"] = model
		}
		b, err := json.Marshal(c)
		return b, "application/json", err
	}
}

// MediaResult is the upstream answer, passed through unchanged.
type MediaResult struct {
	Status      int
	ContentType string
	Body        io.ReadCloser
	Routed      string
	// ConnectionID is the account that served the call (video jobs are
	// bound to it; clients echo it on polls).
	ConnectionID string
	// Headers are extra answer headers (Content-Disposition, X-Usage-*).
	Headers map[string]string
}

// Media serves a media request. Combos follow their strategy;
// smart and fusion only apply to chat and keep the declared order here.
func (s *ChatService) Media(ctx context.Context, cmd MediaCommand) (*MediaResult, error) {
	st, err := s.d.Settings.Get(ctx)
	if err != nil {
		return nil, err
	}
	key, err := s.authenticate(ctx, cmd.APIKey, st)
	if err != nil {
		return nil, err
	}
	res, err := s.mediaAs(ctx, st, key, cmd)
	s.logRefusal(mediaArea(cmd.Endpoint), err)
	return res, err
}

// mediaArea is the tag of an endpoint's console lines.
func mediaArea(endpoint string) string {
	area, _, _ := strings.Cut(endpoint, "/")
	return strings.ToUpper(area)
}

// mediaAs routes an authenticated (or internal, key nil) media request.
func (s *ChatService) mediaAs(ctx context.Context, st settings.Settings, key *access.APIKey, cmd MediaCommand) (*MediaResult, error) {
	model := strings.TrimSpace(cmd.Model)
	if cmd.Endpoint == EndpointVideo && cmd.JobID != "" {
		model = s.videoProvider(ctx, cmd)
	}
	if model == "" && cmd.Endpoint == EndpointVideo {
		model = DefaultVideoProvider
		cmd.ProviderOnly = true
	}
	if model == "" {
		if cmd.ProviderOnly {
			return nil, newError(http.StatusBadRequest, "Missing required field: provider (or model)")
		}
		return nil, newError(http.StatusBadRequest, "Missing model")
	}
	if cmd.Validate != nil {
		if err := cmd.Validate(ctx); err != nil {
			return nil, err
		}
	}
	req := &request{settings: st, started: s.d.Clock.Now()}
	req.cmd.Endpoint = "/v1/" + cmd.Endpoint
	if cmd.Action != "voices" {
		s.d.Logger.Info("📥 POST " + req.cmd.Endpoint + " | " + model)
	}
	if key != nil {
		req.keyID = key.ID
	}

	members := []string{model}
	cb, err := s.d.Resolver.Combo(ctx, model)
	if err != nil {
		return nil, err
	}
	if cb != nil {
		if !s.permits(ctx, key, access.Target{Combo: cb.Name}) {
			return nil, keyDenied(model)
		}
		if cmd.Endpoint == EndpointVideo {
			return nil, newError(http.StatusBadRequest, "Combos are not supported for video generation")
		}
		if len(cb.Models) == 0 {
			return nil, newError(http.StatusBadRequest, "Invalid model format")
		}
		strategy := cb.Strategy
		if strategy == "" {
			strategy = st.ComboStrategy
		}
		members = s.planner.Order(cb.Name, cb.Models, strategy, st.ComboStickyLimit)
		s.info(mediaArea(cmd.Endpoint), "Combo %q with %d models (strategy: %s, sticky: %d)", cb.Name, len(members),
			firstNonEmpty(string(strategy), "fallback"), st.ComboStickyLimit)
	}

	var fails comboFailures
	for _, m := range members {
		ref, p, err := s.mediaRef(ctx, cmd, m)
		if err == nil && cb == nil && !s.permits(ctx, key, access.Target{Model: ref}) {
			return nil, keyDenied(model)
		}
		var res *MediaResult
		if err != nil {
			err = toGatewayError(err)
		} else if res, err = s.mediaSingle(ctx, req, cmd, ref, p); err == nil {
			return res, nil
		}
		if cb == nil || ctx.Err() != nil {
			return nil, err
		}
		if err := s.memberFailed(ctx, &fails, m, err); err != nil {
			return nil, err
		}
	}
	return nil, s.comboFailed(&fails)
}

// mediaRef resolves a combo member: a provider id for search/fetch, a
// model elsewhere (a bare video model goes to the default video provider).
func (s *ChatService) mediaRef(ctx context.Context, cmd MediaCommand, m string) (catalog.ModelRef, catalog.Provider, error) {
	if cmd.ProviderOnly {
		id := m
		if i := strings.Index(m, "/"); i > 0 {
			id = m[:i]
		}
		p, ok, err := s.d.Resolver.Provider(ctx, id)
		if err != nil {
			return catalog.ModelRef{}, catalog.Provider{}, err
		}
		if !ok {
			return catalog.ModelRef{}, catalog.Provider{}, newError(http.StatusBadRequest, "Unknown provider: %s", m)
		}
		model := providerOnlyModel[cmd.Endpoint]
		if i := strings.Index(m, "/"); i > 0 && cmd.Endpoint == EndpointVideo {
			model = m[i+1:]
		}
		return catalog.ModelRef{Provider: p.ID, Model: model}, p, nil
	}
	if id, ok := strings.CutSuffix(m, "/"); ok {
		// "provider/" names the provider's default model, never another provider.
		if p, ok, err := s.d.Resolver.Provider(ctx, id); err != nil || ok {
			return catalog.ModelRef{Provider: p.ID}, p, err
		}
	}
	ref, p, err := s.d.Resolver.ModelRef(ctx, m)
	if cmd.Endpoint == EndpointVideo && !strings.Contains(m, "/") {
		// Bare ids are inferred among the chat providers; video ones are xAI's.
		if _, ok := p.MediaFor(catalog.MediaVideo); err != nil || !ok {
			if p, ok, perr := s.d.Resolver.Provider(ctx, DefaultVideoProvider); perr == nil && ok {
				return catalog.ModelRef{Provider: p.ID, Model: m}, p, nil
			}
		}
	}
	return ref, p, err
}

// videoProvider picks the provider of a job poll, which names no model: the
// one of the pinned account, else ?provider=, else xAI.
func (s *ChatService) videoProvider(ctx context.Context, cmd MediaCommand) string {
	ids := []string{cmd.Model}
	if cmd.ConnectionID != "" {
		if c, err := s.d.Connections.Get(ctx, cmd.ConnectionID); err == nil {
			ids = []string{c.Provider, cmd.Model}
		}
	}
	for _, id := range ids {
		if p, ok, err := s.d.Resolver.Provider(ctx, id); err == nil && ok {
			if _, video := p.MediaFor(catalog.MediaVideo); video {
				return p.ID
			}
		}
	}
	return DefaultVideoProvider
}

// mediaRules are the account rules of the endpoint's handler.
func mediaRules(cmd MediaCommand, ref catalog.ModelRef, p catalog.Provider) *accountRules {
	r := &accountRules{label: ref.String(), lockModel: ref.Model}
	switch cmd.Endpoint {
	case EndpointImages:
		r.prefer = cmd.ConnectionID
		if p.ID == "codex" {
			r.usable = noImagePlan
		}
	case EndpointSpeech:
		if p.ID == "xai" {
			r.authType = connection.AuthAPIKey
		}
	case EndpointTranscriptions:
		// Bad audio and unsupported parameters are the client's fault.
		switch p.ID {
		case "codex":
			r.clientFaults = []int{400, 413, 504}
		case "xai":
			r.authType, r.clientFaults = connection.AuthAPIKey, []int{400, 413, 415, 422, 504}
		}
	case EndpointVideo:
		r.label = p.ID + "/" + firstNonEmpty(ref.Model, "video")
		r.prefer, r.single, r.billable = cmd.ConnectionID, cmd.JobID != "", true
	case EndpointSearch:
		r.label, r.lockModel = p.ID, "websearch:"+p.ID
		r.fallback = p.CredentialFallback
	case EndpointFetch:
		r.label, r.lockModel = p.ID, "webfetch:"+p.ID
	case EndpointVoices:
		r.single, r.untracked = true, true
	}
	return r
}

// readMediaUsage reads provider counters under any of their names
// (imageProviders/_base.js readImageUsage); ok is false unless both counts
// are whole numbers.
func readMediaUsage(u map[string]any) (t usage.TokenUsage, ok bool) {
	count := func(m map[string]any, keys ...string) (int64, bool) {
		for _, k := range keys {
			if v := m[k]; v != nil {
				f, isNum := v.(float64)
				return int64(f), isNum && f >= 0 && f == math.Trunc(f)
			}
		}
		return 0, false
	}
	in, okIn := count(u, "input_tokens", "prompt_tokens", "promptTokenCount")
	out, okOut := count(u, "output_tokens", "completion_tokens", "candidatesTokenCount")
	if !okIn || !okOut {
		return t, false
	}
	cached, okCached := count(asMap(u["input_tokens_details"]), "cached_tokens")
	if !okCached {
		cached, okCached = count(asMap(u["prompt_tokens_details"]), "cached_tokens")
	}
	if !okCached {
		cached, okCached = count(u, "cachedContentTokenCount")
	}
	if !okCached || cached > in {
		cached = 0
	}
	return usage.TokenUsage{Prompt: in - cached, Completion: out, CacheRead: cached}, true
}

// mediaUsage decides whether an answer is recorded, and with which tokens:
// embeddings only with exact counts, images when there is one, System One
// when usage is reported; the other services are not recorded.
func mediaUsage(endpoint string, body, reported map[string]any) (usage.TokenUsage, bool) {
	u := reported
	if u == nil {
		u = asMap(body["usage"])
	}
	switch endpoint {
	case EndpointEmbeddings:
		in, ok := u["prompt_tokens"].(float64)
		if !ok {
			in, _ = u["input_tokens"].(float64)
		}
		total, _ := u["total_tokens"].(float64)
		exact := in > 0 && in == math.Trunc(in) && total == in && asInt64(u["completion_tokens"]) == 0 &&
			asInt64(u["output_tokens"]) == 0 && u["estimated"] != true
		return usage.TokenUsage{Prompt: int64(in)}, exact
	case EndpointImages:
		t, _ := readMediaUsage(u)
		data, _ := body["data"].([]any)
		return t, body["error"] == nil && slices.ContainsFunc(data, func(v any) bool {
			m := asMap(v)
			b, _ := m["b64_json"].(string)
			link, _ := m["url"].(string)
			return b != "" || link != ""
		})
	case EndpointSystemOne:
		return usage.TokenUsage{Prompt: asInt64(u["input_tokens"]), Completion: asInt64(u["output_tokens"])}, u != nil
	}
	return usage.TokenUsage{}, false
}

func isObject(v any) bool { _, ok := v.(map[string]any); return ok }

// validateSystemOne checks the payload at the trust boundary: decision
// models take "questions", extraction models ("fields" shape) take
// "fields"; unknown models accept either.
func validateSystemOne(body map[string]any, m catalog.Model, known bool) error {
	if v, ok := body["state"]; !ok || v == nil {
		return newError(http.StatusBadRequest, "Missing required field: state")
	}
	shape := m.PayloadShape
	if shape == "" && known {
		shape = "questions"
	}
	switch shape {
	case "fields":
		if !isObject(body["fields"]) {
			return newError(http.StatusBadRequest, "Missing required field: fields")
		}
	case "questions":
		if !isObject(body["questions"]) {
			return newError(http.StatusBadRequest, "Missing required field: questions")
		}
	default:
		if !isObject(body["questions"]) && !isObject(body["fields"]) {
			return newError(http.StatusBadRequest, "Missing required field: questions")
		}
	}
	return nil
}

func (s *ChatService) mediaSingle(ctx context.Context, req *request, cmd MediaCommand, ref catalog.ModelRef, p catalog.Provider) (*MediaResult, error) {
	upstreamModel := ref.Model
	if cmd.Endpoint == EndpointSystemOne {
		m, known := p.Model(ref.Model)
		var raw map[string]any
		if b, _, err := cmd.Body(ref.Model); err == nil {
			_ = json.Unmarshal(b, &raw)
		}
		if err := validateSystemOne(raw, m, known); err != nil {
			return nil, err
		}
		if p.SystemOneURL == "" {
			return nil, newError(http.StatusBadRequest, "Provider '%s' does not support System One.", p.ID)
		}
		if m.Upstream != "" {
			upstreamModel = m.Upstream // Cloudflare wants the short selector ("clef")
		}
	}
	if cmd.Endpoint == EndpointTranscriptions && p.ID == "codex" && ref.Model != "transcribe" {
		return nil, newError(http.StatusBadRequest, "Use model cx/transcribe for Codex STT")
	}
	kind := mediaKind[cmd.Endpoint]
	// Voice lists also exist for providers without a speech service here (Deepgram).
	useMedia := cmd.Endpoint == EndpointSystemOne || cmd.Endpoint == EndpointVoices
	if kind != "" && !useMedia {
		_, useMedia = p.MediaFor(kind)
		if !useMedia && kind == catalog.MediaSearch {
			_, useMedia = p.MediaFor(catalog.MediaSearchChat)
		}
		if !useMedia && (cmd.ProviderOnly || kind == catalog.MediaVideo || kind == catalog.MediaFetch) {
			if kind == catalog.MediaVideo {
				return nil, newError(http.StatusBadRequest, "Provider '%s' does not support video generation", p.ID)
			}
			what := map[string]string{catalog.MediaSearch: "web search", catalog.MediaFetch: "web fetch"}[kind]
			return nil, newError(http.StatusBadRequest, "Provider %s does not support %s", p.ID, what)
		}
	}
	body, ct, err := cmd.Body(upstreamModel)
	if err != nil {
		return nil, newError(http.StatusBadRequest, "%v", err)
	}
	var res *MediaResult
	ctx = context.WithValue(ctx, accountRulesKey{}, mediaRules(cmd, ref, p))
	s.info("ROUTING", "Provider: %s, Model: %s", p.ID, firstNonEmpty(ref.Model, "-"))
	err = s.withAccounts(ctx, req.settings, ref, p, func(conn *connection.Connection, _ accountState) (failed *failure) {
		console := s.startAttempt(req, ref, p, conn)
		defer func() {
			if failed != nil && ctx.Err() == nil {
				secret := ""
				if conn != nil {
					secret = callSecret(p, conn)
				}
				s.logFailure(console, failed, secret)
			}
		}()
		call := s.upstreamCall(ctx, req, p, ref.Model, conn)
		if conn != nil {
			s.info("AUTH", "Using %s account: %s", p.ID, conn.DisplayName())
		} else {
			s.info("AUTH", "%s no-auth mode", p.ID)
		}
		call.Body, call.ContentType = body, ct
		if cmd.Endpoint == EndpointImages {
			call.OnImage = func(u map[string]any) {
				t, _ := readMediaUsage(u)
				s.recordUsage(usage.Record{Timestamp: req.started, Provider: ref.Provider, Model: ref.Model, ConnectionID: call.ConnectionID,
					APIKeyID: req.keyID, Endpoint: req.cmd.Endpoint, Status: http.StatusOK, Tokens: t}, sessionTag(call.ConnectionID), 0)
			}
		}
		if useMedia {
			call.Media, call.Action, call.JobID, call.Headers = kind, cmd.Action, cmd.JobID, cmd.Headers
		} else {
			call.Endpoint = cmd.Endpoint
		}
		resp, err := s.d.Executor.Execute(ctx, call)
		if err != nil {
			return &failure{status: 0, message: "upstream request failed: " + err.Error()}
		}
		if resp.Status >= 400 {
			defer resp.Body.Close()
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
			return &failure{status: resp.Status, message: extractErrorMessage(b), retryAfter: resp.RetryAfter, resetsAt: resp.ResetsAt}
		}
		connID := ""
		if conn != nil {
			connID = conn.ID
		}
		out := resp.Body
		if strings.HasPrefix(resp.ContentType, "application/json") || resp.Usage != nil {
			// Small answers: read them to record token usage.
			b, err := io.ReadAll(io.LimitReader(resp.Body, 128<<20))
			resp.Body.Close()
			if err != nil {
				return &failure{status: 0, message: "read upstream body: " + err.Error()}
			}
			var v map[string]any
			_ = json.Unmarshal(b, &v)
			if v == nil && resp.Usage != nil {
				v = map[string]any{"data": []any{map[string]any{"url": "binary"}}}
			}
			if t, ok := mediaUsage(cmd.Endpoint, v, resp.Usage); ok {
				s.recordUsage(usage.Record{Timestamp: req.started, Provider: ref.Provider, Model: ref.Model, ConnectionID: connID,
					APIKeyID: req.keyID, Endpoint: req.cmd.Endpoint, Status: resp.Status, Tokens: t}, sessionTag(connID), 0)
			}
			out = io.NopCloser(bytes.NewReader(b))
		}
		res = &MediaResult{Status: resp.Status, ContentType: resp.ContentType, Body: out, Routed: ref.String(), ConnectionID: connID, Headers: resp.Headers}
		return nil
	})
	var ge *Error
	if cmd.Endpoint == EndpointSearch && errors.As(err, &ge) && ge.Upstream {
		ge.Shape = ShapeStatus
	}
	return res, err
}

func asInt64(v any) int64 {
	f, _ := v.(float64)
	return int64(f)
}

// CountTokens estimates input tokens for /v1/messages/count_tokens. The
// estimate is ~4 characters per token over the text the model would read; no
// upstream call is made, so it works for every provider.
func (s *ChatService) CountTokens(ctx context.Context, apiKey string, f shared.Format, body map[string]any) (int64, error) {
	if err := s.Authenticate(ctx, apiKey); err != nil {
		return 0, err
	}
	var n int
	for _, k := range []string{"system", "messages", "tools", "input", "instructions", "contents", "systemInstruction"} {
		if v, ok := body[k]; ok {
			n += countChars(v)
		}
	}
	tokens := int64((n + 3) / 4)
	if tokens == 0 {
		tokens = 1
	}
	return tokens, nil
}

// countChars sums string lengths in a JSON value, skipping base64 payloads
// (images are billed differently and would wildly inflate the estimate).
func countChars(v any) int {
	switch x := v.(type) {
	case string:
		return len(x)
	case []any:
		n := 0
		for _, e := range x {
			n += countChars(e)
		}
		return n
	case map[string]any:
		n := 0
		for k, e := range x {
			if k == "data" || k == "image_url" || k == "source" {
				continue
			}
			n += countChars(e)
		}
		return n
	}
	return 0
}
