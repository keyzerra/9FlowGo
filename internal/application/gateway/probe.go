package gateway

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/upstream"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Operator probes (from 9router src/app/api/models/test/ping.js and
// src/app/api/providers/[id]/test/testUtils.js). They are run from the
// admin API, so no client API key is checked; the original sent itself an
// HTTP request with a stored key instead.

// PingResult is the outcome of one probe.
type PingResult struct {
	OK        bool   `json:"ok"`
	LatencyMs int64  `json:"latencyMs"`
	Error     string `json:"error,omitempty"`
	Status    int    `json:"status,omitempty"`
}

// PingKinds are the model kinds Ping can test.
var PingKinds = map[string]bool{"llm": true, "embedding": true, "tts": true, "stt": true}

// Ping sends a minimal request to a model (or combo) through the normal
// routing: one-token chat, a short embedding, a short speech or a silent
// transcription. Image/video/search models are not probed (each call bills).
func (s *ChatService) Ping(ctx context.Context, model, kind string) PingResult {
	if kind == "" {
		kind = "llm"
	}
	if !PingKinds[kind] {
		return PingResult{Error: fmt.Sprintf("ping is not supported for %q models", kind)}
	}
	st, err := s.d.Settings.Get(ctx)
	if err != nil {
		return PingResult{Error: err.Error()}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	start := s.d.Clock.Now()
	done := func(status int, err error) PingResult {
		r := PingResult{OK: err == nil, LatencyMs: s.d.Clock.Now().Sub(start).Milliseconds(), Status: status}
		if err != nil {
			var ge *Error
			if errors.As(err, &ge) {
				r.Status, r.Error = ge.Status, fmt.Sprintf("HTTP %d: %s", ge.Status, clip(ge.Message, 240))
			} else {
				r.Error = err.Error()
			}
		}
		return r
	}
	if kind == "llm" {
		res, err := s.chatAs(ctx, st, nil, ChatCommand{SourceFormat: shared.FormatOpenAI, Endpoint: "/api/models/test",
			Body: map[string]any{"model": model, "max_tokens": 1, "stream": false,
				"messages": []any{map[string]any{"role": "user", "content": "hi"}}}}, true)
		s.logRefusal("CHAT", err)
		if err != nil {
			return done(0, err)
		}
		if res.Stream != nil {
			res.Stream.Close()
		}
		return done(res.Status, nil)
	}
	cmd := MediaCommand{Model: model}
	switch kind {
	case "embedding":
		cmd.Endpoint, cmd.Body = EndpointEmbeddings, JSONBody(map[string]any{"input": "test"})
	case "tts":
		cmd.Endpoint, cmd.Body = EndpointSpeech, JSONBody(map[string]any{"input": "Hi.", "voice": "alloy"})
	case "stt":
		cmd.Endpoint, cmd.Body = EndpointTranscriptions, silentWavForm
	}
	res, err := s.mediaAs(ctx, st, nil, cmd)
	s.logRefusal(mediaArea(cmd.Endpoint), err)
	if err != nil {
		return done(0, err)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 16<<20))
	return done(res.Status, nil)
}

// silentWavForm builds a multipart body with 250 ms of 16 kHz silence.
func silentWavForm(model string) ([]byte, string, error) {
	const rate, samples = 16000, 4000
	var wav bytes.Buffer
	wav.WriteString("RIFF")
	_ = binary.Write(&wav, binary.LittleEndian, uint32(36+samples*2))
	wav.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(rate), uint32(rate * 2), uint16(2), uint16(16)} {
		_ = binary.Write(&wav, binary.LittleEndian, v)
	}
	wav.WriteString("data")
	_ = binary.Write(&wav, binary.LittleEndian, uint32(samples*2))
	wav.Write(make([]byte, samples*2))
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("model", model)
	fw, err := mw.CreateFormFile("file", "silence.wav")
	if err != nil {
		return nil, "", err
	}
	_, _ = fw.Write(wav.Bytes())
	if err := mw.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), mw.FormDataContentType(), nil
}

// ConnTestResult is the outcome of a credential test.
type ConnTestResult struct {
	Valid     bool      `json:"valid"`
	Error     string    `json:"error,omitempty"`
	Refreshed bool      `json:"refreshed"`
	LatencyMs int64     `json:"latencyMs"`
	TestedAt  time.Time `json:"testedAt"`
	Model     string    `json:"model,omitempty"`
}

// ErrNoProbe means the provider has no chat model to test the key with.
var ErrNoProbe = errors.New("no credential test available for this provider")

// TestConnection checks one account's credentials with a one-token chat
// request on the provider's first chat model, sent to that account only.
// 401/403 means invalid; any other answer means the key was accepted. The
// outcome is stored on the connection (no cooldown is applied).
func (s *ChatService) TestConnection(ctx context.Context, id string) (ConnTestResult, error) {
	conn, err := s.d.Connections.Get(ctx, id)
	if err != nil {
		return ConnTestResult{}, err
	}
	p, ok, err := s.d.Resolver.Provider(ctx, conn.Provider)
	if err != nil {
		return ConnTestResult{}, err
	}
	if !ok {
		return ConnTestResult{}, fmt.Errorf("%w: unknown provider %q", shared.ErrInvalid, conn.Provider)
	}
	return s.testConn(ctx, conn, p, true)
}

// testConn runs the credential test; save stores the outcome on conn.
func (s *ChatService) testConn(ctx context.Context, conn *connection.Connection, p catalog.Provider, save bool) (ConnTestResult, error) {
	model := ""
	for _, m := range p.Models {
		if m.Kind == "" {
			model = m.ID
			break
		}
	}
	// A chat provider with a free check of its own needs no model to send to.
	free := keyURLs[p.ID] != "" && p.BaseURL != "" && p.Format != "" && conn.AuthType != connection.AuthOAuth
	if model == "" && p.Executor == "" && p.BaseURL != "" && p.Format != "" && !free {
		return s.testNode(ctx, conn, p, save)
	}
	if model == "" && p.Executor == catalog.ExecutorAzure {
		model = firstNonEmpty(conn.Options["deployment"], "gpt-4")
	}
	if model == "" && !free {
		return s.testService(ctx, conn, p, save)
	}
	st, err := s.d.Settings.Get(ctx)
	if err != nil {
		return ConnTestResult{}, err
	}
	res := ConnTestResult{Model: model, TestedAt: s.d.Clock.Now()}
	if save && conn.NeedsRefresh(s.d.Clock.Now(), RefreshLead) {
		if c, err := s.refresh(ctx, p, conn.ID, conn.AccessToken); err == nil {
			conn, res.Refreshed = c, true
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if save && conn.AuthType == connection.AuthOAuth {
		started := s.d.Clock.Now()
		if status, ok := s.probeOAuth(ctx, p, conn, &res); ok {
			res.Model, res.LatencyMs = "", s.d.Clock.Now().Sub(started).Milliseconds()
			if fresh, err := s.d.Connections.Get(ctx, conn.ID); err == nil {
				conn = fresh // the probe may have renewed its token
			}
			conn.RecordTest(res.Valid, res.Error, status, s.d.Clock.Now())
			return res, s.d.Connections.Save(ctx, conn)
		}
	}
	if p.Executor == catalog.ExecutorBedrock && (conn.Options["profile"] != "" || conn.Options["accessKeyId"] != "") {
		return s.testAWS(ctx, conn, p, save)
	}
	if conn.AuthType != connection.AuthOAuth {
		started := s.d.Clock.Now()
		if status, ok := s.probeKey(ctx, p, conn, &res); ok {
			res.Model, res.LatencyMs = "", s.d.Clock.Now().Sub(started).Milliseconds()
			if !save {
				return res, nil
			}
			conn.RecordTest(res.Valid, res.Error, status, s.d.Clock.Now())
			return res, s.d.Connections.Save(ctx, conn)
		}
	}
	req := &request{settings: st, started: s.d.Clock.Now(), internal: true}
	body := map[string]any{"model": model, "max_tokens": 1, "stream": false, "messages": []any{map[string]any{"role": "user", "content": "test"}}}
	body, err = s.d.Translator.TranslateRequest(shared.FormatOpenAI, p.Format, model, body, false)
	if err != nil {
		return ConnTestResult{}, err
	}
	if p.Executor == catalog.ExecutorAzure { // its newer models refuse max_tokens
		body["max_completion_tokens"] = body["max_tokens"]
		delete(body, "max_tokens")
	}
	raw, _ := json.Marshal(body)
	call := s.upstreamCall(ctx, req, p, model, conn)
	call.Body = raw
	start := s.d.Clock.Now()
	resp, err := s.d.Executor.Execute(ctx, call)
	res.LatencyMs = s.d.Clock.Now().Sub(start).Milliseconds()
	status := 0
	switch {
	case err != nil:
		res.Error = "upstream request failed: " + err.Error()
	default:
		status = resp.Status
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		switch {
		case keyRefused(status, b):
			res.Error = "Invalid API key (" + clip(extractErrorMessage(b), 160) + ")"
		case status == http.StatusNotFound && p.ID == "cloudflare-ai":
			res.Error = "Invalid API token or Account ID"
		case status == http.StatusGone || status == http.StatusNotFound && !json.Valid(b):
			// No API answers at this address any more; an unknown model gets a JSON error.
			res.Error = fmt.Sprintf("The provider's service was not found (HTTP %d)", status)
		case status == http.StatusServiceUnavailable && !save && (p.Executor == catalog.ExecutorGeminiWeb || p.Executor == catalog.ExecutorMuseWeb):
			res.Valid = true // no Chrome on this machine: the cookie itself was not refused
		case status >= 500:
			res.Error = fmt.Sprintf("Provider error HTTP %d: %s", status, clip(extractErrorMessage(b), 160))
		default:
			res.Valid = true
			if status >= 400 {
				res.Error = fmt.Sprintf("key accepted; test request returned HTTP %d: %s", status, clip(extractErrorMessage(b), 160))
			}
		}
	}
	if sec := conn.Secret(); sec != "" {
		res.Error = strings.ReplaceAll(res.Error, sec, "[redacted]")
	}
	if !save {
		return res, nil
	}
	conn.RecordTest(res.Valid, res.Error, status, s.d.Clock.Now())
	if res.Valid && res.Error != "" {
		conn.LastError = res.Error // soft warning, as the original keeps it
	}
	if err := s.d.Connections.Save(ctx, conn); err != nil {
		return res, err
	}
	return res, nil
}

// testAWS checks AWS credentials by listing Bedrock's models, which is free. An
// account that may not list them still proved who it is.
func (s *ChatService) testAWS(ctx context.Context, conn *connection.Connection, p catalog.Provider, save bool) (ConnTestResult, error) {
	st, err := s.d.Settings.Get(ctx)
	if err != nil {
		return ConnTestResult{}, err
	}
	call := s.upstreamCall(ctx, &request{settings: st, started: s.d.Clock.Now(), internal: true}, p, "", conn)
	call.Action = port.ActionListModels
	start := s.d.Clock.Now()
	_, err = s.listModels(ctx, call)
	res := ConnTestResult{Valid: err == nil, TestedAt: start, LatencyMs: s.d.Clock.Now().Sub(start).Milliseconds()}
	status := 0
	if err != nil {
		var ge *Error
		if errors.As(err, &ge) {
			status = ge.Status
		}
		if status == http.StatusForbidden && strings.Contains(err.Error(), "not authorized to perform") {
			res.Valid = true
		} else {
			res.Error = "AWS rejected the credentials: " + clip(err.Error(), 200)
		}
	}
	if !save {
		return res, nil
	}
	conn.RecordTest(res.Valid, res.Error, status, s.d.Clock.Now())
	return res, s.d.Connections.Save(ctx, conn)
}

// testNode checks a custom endpoint's key by listing its models: no model is
// known to send a chat request to.
func (s *ChatService) testNode(ctx context.Context, conn *connection.Connection, p catalog.Provider, save bool) (ConnTestResult, error) {
	st, err := s.d.Settings.Get(ctx)
	if err != nil {
		return ConnTestResult{}, err
	}
	call := s.upstreamCall(ctx, &request{settings: st, started: s.d.Clock.Now(), internal: true}, p, "", conn)
	call.Action = port.ActionListModels
	start := s.d.Clock.Now()
	_, err = s.listModels(ctx, call)
	res := ConnTestResult{Valid: err == nil, TestedAt: start, LatencyMs: s.d.Clock.Now().Sub(start).Milliseconds()}
	status := 0
	if err != nil {
		res.Error = err.Error()
		var ge *Error
		if errors.As(err, &ge) {
			status = ge.Status
			res.Error = "Invalid API key or base URL (" + clip(ge.Message, 160) + ")"
		}
	}
	if !save {
		return res, nil
	}
	conn.RecordTest(res.Valid, res.Error, status, s.d.Clock.Now())
	return res, s.d.Connections.Save(ctx, conn)
}

// TestConnections tests every active connection selected by filter.
func (s *ChatService) TestConnections(ctx context.Context, filter func(c *connection.Connection, p catalog.Provider) bool) ([]map[string]any, error) {
	conns, err := s.d.Connections.List(ctx)
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for _, c := range conns {
		if !c.Active {
			continue
		}
		p, ok, err := s.d.Resolver.Provider(ctx, c.Provider)
		if err != nil || !ok || !filter(c, p) {
			continue
		}
		r, err := s.TestConnection(ctx, c.ID)
		entry := map[string]any{"connectionId": c.ID, "provider": c.Provider, "connectionName": c.DisplayName(),
			"authType": string(c.AuthType), "valid": r.Valid, "latencyMs": r.LatencyMs, "testedAt": r.TestedAt, "error": nil}
		if err != nil {
			entry["valid"], entry["error"] = false, err.Error()
		} else if r.Error != "" {
			entry["error"] = r.Error
		}
		out = append(out, entry)
	}
	return out, nil
}

// ValidateKey tests credentials before they are saved (dashboard "check
// key" button). Nothing is stored.
func (s *ChatService) ValidateKey(ctx context.Context, provider, apiKey string, options map[string]string) (ConnTestResult, error) {
	p, ok, err := s.d.Resolver.Provider(ctx, provider)
	if err != nil {
		return ConnTestResult{}, err
	}
	if !ok {
		return ConnTestResult{}, fmt.Errorf("%w: unknown provider %q", shared.ErrInvalid, provider)
	}
	if strings.TrimSpace(apiKey) == "" && !p.NoAuth {
		return ConnTestResult{}, fmt.Errorf("%w: Provider and API key required", shared.ErrInvalid)
	}
	if p.ID == "nous" {
		// Nous exposes /models publicly, so a models request cannot validate
		// the Portal key. Use the smallest authenticated inference instead.
		probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		status, err := upstream.ProbeNousAPIKey(probeCtx, nil, strings.TrimSpace(apiKey))
		if err != nil {
			return ConnTestResult{}, err
		}
		res := ConnTestResult{Valid: upstream.NousIsAPIKeyAccepted(status), TestedAt: s.d.Clock.Now()}
		if !res.Valid {
			res.Error = upstream.NousAPIKeyValidationError(status)
		}
		return res, nil
	}
	conn := &connection.Connection{Provider: p.ID, AuthType: connection.AuthAPIKey, APIKey: strings.TrimSpace(apiKey), Active: true, Options: options}
	return s.testConn(ctx, conn, p, false)
}

// noModelList are executors that would take a list request for a chat one.
var noModelList = map[string]bool{catalog.ExecutorIFlow: true, catalog.ExecutorWindsurf: true, catalog.ExecutorTrae: true,
	catalog.ExecutorPplxWeb: true, catalog.ExecutorGrokWeb: true, catalog.ExecutorDeepSeekWeb: true, catalog.ExecutorChatGptWeb: true,
	catalog.ExecutorGeminiWeb: true, catalog.ExecutorMuseWeb: true}

// ProviderModels lists the live models of a connection's provider; when
// the provider has no list endpoint the catalog models are returned.
func (s *ChatService) ProviderModels(ctx context.Context, id string) (map[string]any, error) {
	conn, err := s.d.Connections.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if !conn.Active {
		return nil, fmt.Errorf("%w: No active catalog for this account", shared.ErrInvalid)
	}
	p, ok, err := s.d.Resolver.Provider(ctx, conn.Provider)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%w: unknown provider %q", shared.ErrInvalid, conn.Provider)
	}
	st, err := s.d.Settings.Get(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"provider": p.ID, "connectionId": conn.ID}
	if p.BaseURL != "" && !noModelList[p.Executor] {
		req := &request{settings: st, started: s.d.Clock.Now(), internal: true}
		call := s.upstreamCall(ctx, req, p, "", conn)
		call.Action = port.ActionListModels
		if models, err := s.listModels(ctx, call); err == nil && (len(models) > 0 || len(p.Models) == 0) {
			out["models"], out["source"] = models, "live"
			return out, nil
		} else if err != nil && len(p.Models) == 0 {
			return nil, err
		}
	}
	models := []any{}
	for _, m := range p.Models {
		models = append(models, map[string]any{"id": m.ID, "name": firstNonEmpty(m.Name, m.ID), "kind": firstNonEmpty(m.Kind, "llm")})
	}
	out["models"], out["source"] = models, "catalog"
	return out, nil
}

// ValidateNode checks a compatible endpoint (base URL + key) before a provider
// node is saved: it lists the models, and asks modelID, when given, for one
// token. Some endpoints have no list, others show it to any key.
func (s *ChatService) ValidateNode(ctx context.Context, format shared.Format, embedding bool, baseURL, apiKey, modelID string) (map[string]any, error) {
	n, err := catalog.NewProviderNode("validate", "validate", "validate", format, baseURL)
	if err != nil {
		return nil, err
	}
	p := n.ToProvider()
	apiKey, modelID = strings.TrimSpace(apiKey), strings.TrimSpace(modelID)
	invalid := func(format string, a ...any) (map[string]any, error) {
		msg := fmt.Sprintf(format, a...)
		if apiKey != "" {
			msg = strings.ReplaceAll(msg, apiKey, "[redacted]")
		}
		return map[string]any{"valid": false, "error": msg}, nil
	}
	conn := &connection.Connection{Provider: p.ID, AuthType: connection.AuthAPIKey, APIKey: apiKey, Active: true}
	ask := func(url string, body map[string]any) (int, []byte, error) {
		raw, _ := json.Marshal(body)
		headers := map[string]string{"Authorization": "Bearer " + apiKey}
		if format == shared.FormatClaude {
			headers["x-api-key"], headers["anthropic-version"] = apiKey, "2023-06-01"
		}
		return s.sendProbe(ctx, p, conn, probe{method: http.MethodPost, url: url, body: string(raw), headers: headers})
	}
	if embedding {
		if modelID == "" {
			return invalid("Model ID required for embedding validation")
		}
		status, _, err := ask(strings.TrimSuffix(p.BaseURL, "/chat/completions")+"/embeddings", map[string]any{"model": modelID, "input": "ping"})
		switch {
		case err != nil:
			return invalid("%s", err)
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			return invalid("API key unauthorized")
		case status >= 300:
			return invalid("Embeddings request failed (%d)", status)
		}
		return map[string]any{"valid": true, "method": "embeddings"}, nil
	}

	call := port.UpstreamCall{Provider: p, Secret: apiKey, Action: port.ActionListModels}
	models, listErr := s.listModels(ctx, call)
	var ge *Error
	refused := errors.As(listErr, &ge) && (ge.Status == http.StatusUnauthorized || ge.Status == http.StatusForbidden)
	switch {
	case refused:
		return invalid("API key unauthorized")
	case modelID == "" && listErr != nil && ge != nil && ge.Status == http.StatusNotFound:
		return invalid("/models endpoint not found - try chat validation with model ID")
	case modelID == "" && listErr != nil:
		return invalid("%s", listErr)
	case modelID == "":
		return map[string]any{"valid": true, "models": models}, nil
	}
	body := map[string]any{"model": modelID, "max_tokens": 1, "messages": []any{map[string]any{"role": "user", "content": "ping"}}}
	if format == shared.FormatOpenAIResponses {
		body = map[string]any{"model": modelID, "max_output_tokens": 16, "input": "ping"}
	}
	status, reply, err := ask(p.BaseURL, body)
	switch {
	case err != nil:
		return invalid("%s", err)
	case keyRefused(status, reply):
		return invalid("API key unauthorized")
	case status < 300 || listErr == nil: // the list worked and the key passed
		return map[string]any{"valid": true, "method": "chat", "models": models}, nil
	case status == http.StatusBadRequest:
		return invalid("Invalid model or bad request")
	case status == http.StatusNotFound:
		return invalid("Chat endpoint not found")
	case status >= 500:
		return invalid("Server error - try again later")
	}
	return invalid("Chat request failed (%d)", status)
}

func (s *ChatService) listModels(ctx context.Context, call port.UpstreamCall) ([]any, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	resp, err := s.d.Executor.Execute(ctx, call)
	if err != nil {
		msg := err.Error()
		if call.Secret != "" {
			msg = strings.ReplaceAll(msg, call.Secret, "[redacted]")
		}
		return nil, newError(http.StatusBadGateway, "%s", msg)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.Status >= 400 {
		return nil, newError(resp.Status, "%s", extractErrorMessage(b))
	}
	var v struct {
		Data []any `json:"data"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, newError(http.StatusBadGateway, "invalid model list")
	}
	return v.Data, nil
}

// AdminVoices lists a TTS provider's voices (or, with action "tts-models",
// its live TTS models) using the provider's first active account, for the
// dashboard voice picker (9router src/app/api/media-providers/tts/*).
func (s *ChatService) AdminVoices(ctx context.Context, provider, lang, voiceType, action string) (*MediaResult, error) {
	st, err := s.d.Settings.Get(ctx)
	if err != nil {
		return nil, err
	}
	if action == "" {
		action = "voices"
	}
	return s.mediaAs(ctx, st, nil, MediaCommand{Endpoint: EndpointVoices, Model: provider, ProviderOnly: true, Action: action,
		Headers: map[string]string{"lang": lang, "voice_type": voiceType},
		Body:    func(string) ([]byte, string, error) { return []byte("{}"), "application/json", nil }})
}
