package upstream

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// Media services (embeddings, images, speech, transcription, video, web
// search, web fetch) for providers whose wire format is not plain
// OpenAI-compatible. Ported from 9router open-sse/handlers/*Core.js and the
// per-provider adapters next to them. Every response is normalized to the
// OpenAI-style shape the client asked for.

// maxMediaBody bounds upstream media responses (audio/video can be large).
const maxMediaBody = 128 << 20

// pollInterval / pollTimeout bound async jobs (fal, BFL, Runway, ...).
var (
	pollInterval = 1500 * time.Millisecond
	pollTimeout  = 120 * time.Second
)

// mediaReq is the per-call state shared by the media builders.
type mediaReq struct {
	e      *HTTPExecutor
	call   port.UpstreamCall
	cfg    catalog.MediaConfig
	body   map[string]any
	client *http.Client
}

func (e *HTTPExecutor) media(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	cfg, ok := call.Provider.MediaFor(call.Media)
	if !ok && call.Media == catalog.MediaSearch {
		cfg, ok = call.Provider.MediaFor(catalog.MediaSearchChat)
		if ok {
			call.Media = catalog.MediaSearchChat
		}
	}
	if !ok {
		if call.Media != catalog.MediaSystemOne && call.Action != "voices" {
			return errorResponse(http.StatusBadRequest, fmt.Sprintf("Provider '%s' does not support %s", call.Provider.ID, call.Media)), nil
		}
	}
	r := &mediaReq{e: e, call: call, cfg: cfg, client: clientFrom(ctx, e.Client)}
	if call.Media != catalog.MediaSTT && len(call.Body) > 0 && !strings.HasPrefix(call.ContentType, "multipart/") {
		if err := json.Unmarshal(call.Body, &r.body); err != nil {
			return errorResponse(http.StatusBadRequest, "Invalid JSON body"), nil
		}
	}
	if r.body == nil {
		r.body = map[string]any{}
	}
	var (
		res *port.UpstreamResponse
		err error
	)
	switch call.Media {
	case catalog.MediaEmbeddings:
		res, err = r.embeddings(ctx)
	case catalog.MediaImage:
		res, err = r.image(ctx)
	case catalog.MediaTTS:
		if call.Action == "voices" {
			res, err = r.voices(ctx)
			break
		}
		if call.Action == "tts-models" {
			res, err = r.ttsModels(ctx)
			break
		}
		res, err = r.tts(ctx)
	case catalog.MediaSTT:
		res, err = r.stt(ctx)
	case catalog.MediaVideo:
		res, err = r.video(ctx)
	case catalog.MediaSearch:
		res, err = r.search(ctx)
	case catalog.MediaSearchChat:
		res, err = r.chatSearch(ctx)
	case catalog.MediaFetch:
		res, err = r.fetch(ctx)
	case catalog.MediaSystemOne:
		res, err = r.systemOne(ctx)
	default:
		return errorResponse(http.StatusBadRequest, "unknown media service "+call.Media), nil
	}
	if err != nil {
		var ue *upstreamErr
		switch {
		case errors.As(err, &ue):
			return errorResponse(ue.status, r.scrub(r.errorText(ue))), nil
		case errors.Is(err, errConfig):
			return errorResponse(http.StatusBadRequest, r.scrub(r.errorText(&upstreamErr{msg: err.Error()}))), nil
		case errors.Is(err, context.DeadlineExceeded):
			return errorResponse(http.StatusGatewayTimeout, "upstream timeout"), nil
		}
		switch call.Media {
		case catalog.MediaVideo, catalog.MediaEmbeddings, catalog.MediaImage, catalog.MediaSystemOne:
			ue := &upstreamErr{status: http.StatusBadGateway, msg: err.Error(), remote: true}
			return errorResponse(ue.status, r.scrub(r.errorText(ue))), nil
		}
		return nil, errors.New(r.scrub(err.Error()))
	}
	return res, nil
}

// errorText words an error as the original does for the service: refusals of
// the provider carry their status, video errors name the provider.
func (r *mediaReq) errorText(ue *upstreamErr) string {
	switch r.call.Media {
	case catalog.MediaEmbeddings, catalog.MediaImage, catalog.MediaSystemOne:
		if ue.remote {
			return fmt.Sprintf("[%d]: %s", ue.status, ue.msg)
		}
	case catalog.MediaVideo:
		return "[" + r.call.Provider.ID + "] " + ue.msg
	}
	return ue.msg
}

// upstreamErr carries an upstream (or validation) status to the client.
type upstreamErr struct {
	status int
	msg    string
	remote bool // the provider's own answer to the request
}

func (u *upstreamErr) Error() string { return u.msg }

func badRequest(format string, a ...any) error {
	return &upstreamErr{status: http.StatusBadRequest, msg: fmt.Sprintf(format, a...)}
}

func badGateway(format string, a ...any) error {
	return &upstreamErr{status: http.StatusBadGateway, msg: fmt.Sprintf(format, a...)}
}

// scrub removes the credential from text going back to the client.
func (r *mediaReq) scrub(s string) string {
	if sec := r.call.Secret; len(sec) >= 8 {
		s = strings.ReplaceAll(s, sec, "[redacted]")
	}
	return bearerRe.ReplaceAllString(s, "Bearer [redacted]")
}

var bearerRe = regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._~+/=-]{8,}`)

// ---------- request helpers ----------

// authHeaders sends the secret the way the provider's config asks.
func (r *mediaReq) authHeaders(h http.Header) {
	sec := r.call.Secret
	if sec == "" || strings.EqualFold(r.cfg.AuthType, "none") {
		return
	}
	switch strings.ToLower(r.cfg.AuthHeader) {
	case "token":
		h.Set("Authorization", "Token "+sec)
	case "x-api-key":
		h.Set("x-api-key", sec)
	case "xi-api-key":
		h.Set("xi-api-key", sec)
	case "key":
		// Google APIs: the header form keeps the key out of URLs and logs.
		h.Set("x-goog-api-key", sec)
	case "basic":
		h.Set("Authorization", "Basic "+sec)
	case "x-subscription-token":
		h.Set("X-Subscription-Token", sec)
	case "none":
	default:
		h.Set("Authorization", "Bearer "+sec)
	}
}

// do sends one request and returns the response with a bounded body.
func (r *mediaReq) do(ctx context.Context, method, rawURL string, hdr http.Header, body []byte) (*http.Response, []byte, error) {
	if err := checkUpstreamURL(rawURL); err != nil {
		return nil, nil, err
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, rd)
	if err != nil {
		return nil, nil, configErr("bad upstream URL: %v", err)
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	for k, v := range r.cfg.Headers {
		req.Header.Set(k, v)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxMediaBody))
	if err != nil {
		return nil, nil, err
	}
	return resp, b, nil
}

// doJSON posts v as JSON with auth and returns status, content type, body.
func (r *mediaReq) doJSON(ctx context.Context, method, rawURL string, v any, extra map[string]string) (*http.Response, []byte, error) {
	h := http.Header{}
	h.Set("Accept", "application/json")
	var body []byte
	if v != nil {
		b, err := json.Marshal(v)
		if err != nil {
			return nil, nil, err
		}
		body = b
		h.Set("Content-Type", "application/json")
	}
	r.authHeaders(h)
	for k, val := range extra {
		if val == "" {
			h.Del(k)
			continue
		}
		h.Set(k, val)
	}
	return r.do(ctx, method, rawURL, h, body)
}

// checkUpstreamURL accepts http(s) URLs with a host only.
func checkUpstreamURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return configErr("invalid upstream URL %q", raw)
	}
	return nil
}

// failed turns an upstream error reply into an upstreamErr.
func failed(resp *http.Response, b []byte) error {
	return &upstreamErr{status: resp.StatusCode, msg: extractUpstreamMessage(b, resp.StatusCode), remote: true}
}

func extractUpstreamMessage(b []byte, status int) string {
	var v map[string]any
	if json.Unmarshal(b, &v) == nil {
		if e, ok := v["error"].(map[string]any); ok {
			if m, ok := e["message"].(string); ok && m != "" {
				return m
			}
		}
		for _, k := range []string{"error", "message", "msg"} {
			if m, ok := v[k].(string); ok && m != "" {
				return m
			}
		}
		if d, ok := v["detail"].(map[string]any); ok {
			if m, ok := d["message"].(string); ok {
				return m
			}
		}
		if d, ok := v["detail"].(string); ok {
			return d
		}
	}
	s := strings.TrimSpace(string(b))
	if len(s) > 500 {
		s = s[:500]
	}
	if s == "" {
		s = fmt.Sprintf("upstream error (%d)", status)
	}
	return s
}

// jsonResult builds a 200 JSON response.
func jsonResult(v any) (*port.UpstreamResponse, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return &port.UpstreamResponse{Status: http.StatusOK, ContentType: "application/json", Body: io.NopCloser(bytes.NewReader(b))}, nil
}

func rawResult(status int, ct string, b []byte) *port.UpstreamResponse {
	if ct == "" {
		ct = "application/json"
	}
	return &port.UpstreamResponse{Status: status, ContentType: ct, Body: io.NopCloser(bytes.NewReader(b))}
}

// baseURL returns the config URL, or the connection's baseUrl option when
// the provider allows one (self-hosted services). The option is set by the
// operator on the connection, never by the API client.
func (r *mediaReq) baseURL() string {
	if o := strings.TrimSpace(r.call.Options["baseUrl"]); o != "" {
		return strings.TrimRight(o, "/")
	}
	return strings.TrimRight(r.cfg.BaseURL, "/")
}

// waitPoll sleeps for one poll interval or until ctx ends.
func waitPoll(ctx context.Context) error {
	t := time.NewTimer(pollInterval)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// ---------- values ----------

func str(m map[string]any, k string) string {
	if s, ok := m[k].(string); ok {
		return s
	}
	return ""
}

func num(m map[string]any, k string) (float64, bool) {
	switch v := m[k].(type) {
	case float64:
		return v, true
	case string:
		var f float64
		if _, err := fmt.Sscan(v, &f); err == nil {
			return f, true
		}
	}
	return 0, false
}

func obj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func arr(v any) []any {
	a, _ := v.([]any)
	return a
}

func nowSec() int64 { return time.Now().Unix() }

// imageRefs returns "image"/"images" strings from the request.
func imageRefs(body map[string]any) []string {
	var out []string
	if s := strings.TrimSpace(str(body, "image")); s != "" {
		out = append(out, s)
	}
	if s := strings.TrimSpace(str(body, "image_url")); s != "" {
		out = append(out, s)
	}
	for _, v := range arr(body["images"]) {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

var dataURLRe = regexp.MustCompile(`(?s)^data:([^;,]+);base64,(.*)$`)

// imageBase64 turns a data URL, raw base64 or public http(s) URL into
// base64 bytes. URLs are fetched through a client that refuses private,
// loopback and link-local addresses (the URL comes from the API client).
func (r *mediaReq) imageBase64(ctx context.Context, ref string) (string, string, error) {
	if m := dataURLRe.FindStringSubmatch(ref); m != nil {
		return m[2], m[1], nil
	}
	if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
		b, ct, err := fetchPublic(ctx, ref, 32<<20)
		if err != nil {
			return "", "", badRequest("image fetch failed: %v", err)
		}
		return base64.StdEncoding.EncodeToString(b), ct, nil
	}
	return ref, "image/png", nil
}

// publicClient dials only public addresses and follows at most 3 redirects.
var publicClient = &http.Client{
	Timeout: 30 * time.Second,
	Transport: &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout: 10 * time.Second,
			Control: func(_, address string, _ syscall.RawConn) error {
				host, _, err := net.SplitHostPort(address)
				if err != nil {
					return err
				}
				ip := net.ParseIP(host)
				if ip == nil || !publicIP(ip) {
					return fmt.Errorf("address %s is not public", host)
				}
				return nil
			},
		}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "https" && req.URL.Scheme != "http" {
			return errors.New("redirect to non-http URL")
		}
		return nil
	},
}

// publicIP rejects loopback, private, link-local, CGNAT, multicast and
// unspecified addresses.
func publicIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 100 && v4[1]&0xc0 == 64 { // 100.64.0.0/10
			return false
		}
		if v4[0] == 0 || v4[0] >= 240 {
			return false
		}
	}
	return true
}

func fetchPublic(ctx context.Context, rawURL string, limit int64) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := publicClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, "", fmt.Errorf("status %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	return b, resp.Header.Get("Content-Type"), err
}

// ---------- embeddings ----------

func (r *mediaReq) embeddings(ctx context.Context) (*port.UpstreamResponse, error) {
	input := r.body["input"]
	switch input.(type) {
	case string, []any:
	case nil:
		return nil, badRequest("Missing required field: input")
	default:
		return nil, badRequest("input must be a string or array of strings")
	}
	model := r.call.Model
	if r.call.Provider.ID == "gemini" {
		return r.geminiEmbeddings(ctx, model, input)
	}
	u, h, err := r.embeddingEndpoint(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"model": model, "input": input}
	ef := str(r.body, "encoding_format")
	if ef == "" {
		ef = "float"
	}
	out["encoding_format"] = ef
	if d, ok := num(r.body, "dimensions"); ok && d > 0 {
		out["dimensions"] = d
	}
	// Asymmetric models refuse a request without input_type; the others must
	// not receive one (config/embeddingParams.js).
	if m, ok := r.call.Provider.Model(model); ok && slices.Contains(m.Params, "input_type") {
		it := strings.ToLower(strings.TrimSpace(str(r.body, "input_type")))
		if it != "query" && it != "passage" {
			it = "query"
		}
		out["input_type"] = it
	}
	resp, b, err := r.doJSON(ctx, http.MethodPost, u, out, h)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, failed(resp, b)
	}
	if !json.Valid(b) {
		return nil, badGateway("Invalid JSON response from %s", r.call.Provider.ID)
	}
	return rawResult(http.StatusOK, "application/json", b), nil
}

// embeddingEndpoint returns the URL and the headers beyond the usual bearer.
func (r *mediaReq) embeddingEndpoint(ctx context.Context) (string, map[string]string, error) {
	saved := strings.TrimRight(strings.TrimSpace(r.call.Options["baseUrl"]), "/")
	switch id := r.call.Provider.ID; {
	case id == "github":
		h := http.Header{}
		copilotHeaders(h, r.e.copilotTokenFor(ctx, r.call), false)
		out := map[string]string{}
		for _, k := range []string{"Authorization", "copilot-integration-id", "editor-version", "editor-plugin-version", "user-agent", "x-github-api-version"} {
			out[k] = h.Get(k)
		}
		return r.cfg.BaseURL, out, nil
	case id == "ollama-local":
		host := firstNonEmpty(saved, strings.TrimRight(r.cfg.BaseURL, "/"))
		host = strings.TrimSuffix(strings.TrimSuffix(host, "/v1/embeddings"), "/v1")
		h := map[string]string{}
		if r.call.Secret != "" {
			h["Authorization"] = "Bearer " + r.call.Secret
		}
		return host + "/v1/embeddings", h, nil
	case id == "selfhosted-embedding" || r.call.Provider.Custom:
		if saved == "" && id == "selfhosted-embedding" {
			// Never fall back to a cloud: it would send the input and the key there.
			return "", nil, badRequest("[%s/%s] Self-hosted Embedding needs an endpoint: set this connection's baseUrl to the OpenAI base URL of your server, e.g. http://host:8080/v1 (note the /v1 — \"/embeddings\" is appended to it).", id, r.call.Model)
		}
		return strings.TrimSuffix(firstNonEmpty(saved, strings.TrimRight(r.cfg.BaseURL, "/")), "/embeddings") + "/embeddings", nil, nil
	}
	if r.cfg.BaseURL == "" {
		return "", nil, configErr("provider %s has no embeddings endpoint", r.call.Provider.ID)
	}
	return r.cfg.BaseURL, nil, nil
}

func (r *mediaReq) geminiEmbeddings(ctx context.Context, model string, input any) (*port.UpstreamResponse, error) {
	m := model
	if !strings.HasPrefix(m, "models/") {
		m = "models/" + m
	}
	if !safeModelPath.MatchString(strings.TrimPrefix(m, "models/")) {
		return nil, badRequest("invalid model id")
	}
	dim, hasDim := num(r.body, "dimensions")
	part := func(text string) map[string]any {
		req := map[string]any{"model": m, "content": map[string]any{"parts": []any{map[string]any{"text": text}}}}
		if hasDim && dim > 0 {
			req["outputDimensionality"] = dim
		}
		return req
	}
	base := r.baseURL()
	var reqBody any
	op := "embedContent"
	if list, ok := input.([]any); ok {
		op = "batchEmbedContents"
		reqs := make([]any, 0, len(list))
		for _, t := range list {
			reqs = append(reqs, part(fmt.Sprint(t)))
		}
		reqBody = map[string]any{"requests": reqs}
	} else {
		reqBody = part(fmt.Sprint(input))
	}
	resp, b, err := r.doJSON(ctx, http.MethodPost, base+"/"+strings.TrimPrefix(m, "models/")+":"+op, reqBody, nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, failed(resp, b)
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Invalid JSON response from gemini"}
	}
	var items []any
	if embs := arr(raw["embeddings"]); embs != nil {
		for i, e := range embs {
			items = append(items, map[string]any{"object": "embedding", "index": i, "embedding": obj(e)["values"]})
		}
	} else if e := obj(raw["embedding"]); e != nil {
		items = append(items, map[string]any{"object": "embedding", "index": 0, "embedding": e["values"]})
	}
	return jsonResult(map[string]any{"object": "list", "data": items, "model": model,
		"usage": map[string]any{"prompt_tokens": 0, "total_tokens": 0}})
}

// utf16Len is a JavaScript string length.
func utf16Len(s string) int {
	n := 0
	for _, c := range s {
		if n++; c > 0xFFFF {
			n++
		}
	}
	return n
}
