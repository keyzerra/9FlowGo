package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/clitools"
	"github.com/keyzerra/9FlowGo/internal/application/gateway"
	"github.com/keyzerra/9FlowGo/internal/application/tokensaver"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// forwardedHeaders are client headers passed upstream when formats match.
var forwardedHeaders = []string{"anthropic-version", "anthropic-beta"}

// ExtractAPIKey reads the client key: Bearer, x-api-key, x-goog-api-key.
func ExtractAPIKey(r *http.Request) string {
	if a := r.Header.Get("Authorization"); strings.HasPrefix(a, "Bearer ") {
		return strings.TrimSpace(a[len("Bearer "):])
	}
	if k := r.Header.Get("x-api-key"); k != "" {
		return k
	}
	if k := r.Header.Get("x-goog-api-key"); k != "" {
		return k
	}
	return r.URL.Query().Get("key")
}

// sessionHeaderKeys are the client headers sessionManager.js reads.
var sessionHeaderKeys = []string{"x-session-id", "session-id", "session_id", "x-amp-thread-id",
	"x-claude-code-session-id", "x-claude-code-agent-id", "x-client-request-id"}

func (s *Server) chatHandler(format shared.Format) http.HandlerFunc {
	return s.chatHandlerWith(format, nil)
}

// compactPrepare marks a /responses/compact request (body._compact).
func compactPrepare(_ *http.Request, body map[string]any) error {
	body["_compact"] = true
	return nil
}

// chatHandlerWith lets a route adjust the decoded body (Gemini puts the model
// and the stream flag in the URL).
func (s *Server) chatHandlerWith(format shared.Format, prepare func(r *http.Request, body map[string]any) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
		if err != nil {
			writeGatewayError(w, format, &gateway.Error{Status: http.StatusRequestEntityTooLarge, Message: "request body too large"})
			return
		}
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil || body == nil {
			writeGatewayError(w, format, &gateway.Error{Status: http.StatusBadRequest, Message: "Invalid JSON body"})
			return
		}
		format := format
		if _, list := body["input"].([]any); format == shared.FormatOpenAI && !list {
			// This route takes any format, told apart by the body's shape (a
			// list of input items is Cursor's, and counts as OpenAI).
			format = gateway.DetectFormat(body)
			if _, ok := body["stream"].(bool); !ok && (format == shared.FormatAntigravity || format == shared.FormatGemini) {
				body["stream"] = true // they always expect one
			}
		}
		if prepare != nil {
			if err := prepare(r, body); err != nil {
				writeGatewayError(w, format, &gateway.Error{Status: http.StatusBadRequest, Message: err.Error()})
				return
			}
		}
		fwd := map[string]string{}
		for _, h := range forwardedHeaders {
			if v := r.Header.Get(h); v != "" {
				fwd[h] = v
			}
		}
		sess := map[string]string{}
		for _, h := range sessionHeaderKeys {
			if v := r.Header.Get(h); v != "" {
				sess[h] = v
			}
		}
		res, err := s.Chat.Chat(r.Context(), gateway.ChatCommand{
			CompactModel: compactModel(r, format, body),
			SourceFormat: format, Body: body, APIKey: extractKey(r, format), Endpoint: r.URL.Path, ForwardHeaders: fwd,
			SessionHeaders:    sess,
			SessionID:         sessionID(r, body),
			DisableTokenSaver: strings.EqualFold(r.Header.Get(tokensaver.Header), "off"),
			ClientTool:        clientTool(r, body),
			UserAgent:         r.Header.Get("User-Agent"),
		})
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return // client went away
			}
			writeGatewayError(w, format, err)
			return
		}
		w.Header().Set("X-Routed-Model", res.Routed)
		if res.Stream == nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(res.Status)
			_, _ = w.Write(res.JSON)
			return
		}
		writeStream(w, res.Stream)
	}
}

// compactModel is the model Claude Code asked to use for compacting its
// conversation, on a compaction request (clitools.CompactHeader).
func compactModel(r *http.Request, format shared.Format, body map[string]any) string {
	m := r.Header.Get(clitools.CompactHeader)
	if m == "" {
		m = r.Header.Get(clitools.OldCompactHeader)
	}
	if m == "" || format != shared.FormatClaude || !clitools.ValidCompactModel(m) || clientTool(r, body) != "claude" {
		return ""
	}
	switch r.Header.Get("x-claude-code-compaction") {
	case "auto", "manual", "reactive":
	default:
		return ""
	}
	if c := r.Header.Get("x-claude-code-request-class"); c != "" && c != "compaction" {
		return ""
	}
	return strings.TrimSpace(m)
}

// writeStream copies already-encoded SSE to the client, flushing every read.
func writeStream(w http.ResponseWriter, stream io.ReadCloser) {
	defer stream.Close()
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, rerr := stream.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if rerr != nil {
			return
		}
	}
}

// writeGatewayError renders an error in the client's own format.
func writeGatewayError(w http.ResponseWriter, format shared.Format, err error) {
	var ge *gateway.Error
	if !errors.As(err, &ge) {
		ge = &gateway.Error{Status: http.StatusInternalServerError, Message: "internal error"}
	}
	if !ge.RetryAfter.IsZero() {
		secs := int(time.Until(ge.RetryAfter).Seconds()) + 1
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
	}
	typ, code := errorType(ge.Status)
	if ge.KeyCode != "" { // a body both OpenAI and Anthropic clients read
		w.Header().Set("X-Should-Retry", "false")
		writeJSON(w, ge.Status, map[string]any{"type": "error", "error": map[string]any{"type": typ, "code": ge.KeyCode, "message": ge.Message}})
		return
	}
	switch format {
	case shared.FormatClaude:
		writeJSON(w, ge.Status, map[string]any{"type": "error", "error": map[string]any{"type": typ, "message": ge.Message}})
		return
	case shared.FormatGemini, shared.FormatAntigravity:
		writeJSON(w, ge.Status, map[string]any{"error": map[string]any{"code": ge.Status, "message": ge.Message, "status": googleStatus(ge.Status)}})
		return
	}
	body := map[string]any{"message": ge.Message}
	switch ge.Shape {
	case gateway.ShapeMessage:
	case gateway.ShapeStatus:
		body["code"] = ge.Status
	default:
		body["type"], body["code"] = typ, code
	}
	writeJSON(w, ge.Status, map[string]any{"error": body})
}

// errorType mirrors ERROR_TYPES in open-sse/config/errorConfig.js.
func errorType(status int) (string, string) {
	switch status {
	case 400:
		return "invalid_request_error", "bad_request"
	case 401:
		return "authentication_error", "invalid_api_key"
	case 402:
		return "billing_error", "payment_required"
	case 403:
		return "permission_error", "insufficient_quota"
	case 404:
		return "invalid_request_error", "model_not_found"
	case 406:
		return "invalid_request_error", "model_not_supported"
	case 429:
		return "rate_limit_error", "rate_limit_exceeded"
	case 502:
		return "server_error", "bad_gateway"
	case 503:
		return "server_error", "service_unavailable"
	case 504:
		return "server_error", "gateway_timeout"
	}
	if status >= 500 {
		return "server_error", "internal_server_error"
	}
	return "invalid_request_error", ""
}

func (s *Server) listModels(w http.ResponseWriter, r *http.Request) {
	visible := s.Chat.ModelFilter(r.Context(), ExtractAPIKey(r))
	models, err := s.Models.List(r.Context())
	if err != nil {
		writeDomainError(w, err)
		return
	}
	data := make([]map[string]any, 0, len(models))
	now := time.Now().Unix()
	for _, m := range models {
		if !visible(m) {
			continue
		}
		data = append(data, chatModel(m, now))
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

// chatModel is one entry of /v1/models.
func chatModel(m gateway.ModelInfo, now int64) map[string]any {
	e := map[string]any{"id": m.ID, "object": "model", "created": now, "owned_by": m.OwnedBy}
	if m.Caps != nil {
		e["capabilities"] = m.Caps
		if v := m.Caps["contextWindow"]; v != nil {
			e["context_length"] = v
		}
		if v := m.Caps["maxOutput"]; v != nil {
			e["max_completion_tokens"] = v
		}
	}
	if len(m.Thinking) > 0 {
		e["thinking_levels"] = m.Thinking
	}
	return e
}

// geminiModels is GET /v1beta/models, for clients that speak Gemini. The
// original lists its whole catalog; this lists what the caller can use.
func (s *Server) geminiModels(w http.ResponseWriter, r *http.Request) {
	visible := s.Chat.ModelFilter(r.Context(), extractKey(r, shared.FormatGemini))
	models, err := s.Models.List(r.Context())
	if err != nil {
		writeDomainError(w, err)
		return
	}
	data := []map[string]any{}
	for _, m := range models {
		if !visible(m) {
			continue
		}
		e := map[string]any{"name": "models/" + m.ID, "displayName": m.ID, "description": m.OwnedBy + " model: " + m.ID,
			"supportedGenerationMethods": []string{"generateContent", "streamGenerateContent"},
			"inputTokenLimit":            128000, "outputTokenLimit": 8192}
		if v := m.Caps["contextWindow"]; v != nil {
			e["inputTokenLimit"] = v
		}
		if v := m.Caps["maxOutput"]; v != nil {
			e["outputTokenLimit"] = v
		}
		data = append(data, e)
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": data})
}

// extractKey also accepts Gemini's ?key= query parameter on Gemini routes,
// since the official Gemini SDKs send it there.
func extractKey(r *http.Request, f shared.Format) string {
	if k := ExtractAPIKey(r); k != "" {
		return k
	}
	if f == shared.FormatGemini {
		return r.URL.Query().Get("key")
	}
	return ""
}

// sessionID identifies a conversation for sticky smart combos.
func sessionID(r *http.Request, body map[string]any) string {
	for _, h := range []string{"X-Session-Id", "X-Claude-Code-Session-Id", "Session_id"} {
		if v := r.Header.Get(h); v != "" {
			return v
		}
	}
	if md, ok := body["metadata"].(map[string]any); ok {
		if v, _ := md["user_id"].(string); v != "" {
			return v
		}
	}
	for _, k := range []string{"prompt_cache_key", "user"} {
		if v, _ := body[k].(string); v != "" {
			return v
		}
	}
	return ""
}

func googleStatus(code int) string {
	switch code {
	case 400:
		return "INVALID_ARGUMENT"
	case 401:
		return "UNAUTHENTICATED"
	case 403:
		return "PERMISSION_DENIED"
	case 404:
		return "NOT_FOUND"
	case 429:
		return "RESOURCE_EXHAUSTED"
	case 503:
		return "UNAVAILABLE"
	case 504:
		return "DEADLINE_EXCEEDED"
	}
	return "INTERNAL"
}

// geminiPrepare reads "{model}:generateContent" / ":streamGenerateContent" from the path.
func geminiPrepare(r *http.Request, body map[string]any) error {
	rest := r.PathValue("rest")
	i := strings.LastIndex(rest, ":")
	if i <= 0 {
		return errors.New("expected /v1beta/models/{model}:generateContent")
	}
	model, action := rest[:i], rest[i+1:]
	switch action {
	case "generateContent":
		body["stream"] = false
	case "streamGenerateContent":
		body["stream"] = true
	default:
		return errors.New("unsupported action " + action)
	}
	body["model"] = model
	return nil
}

// modelByPath serves /v1/models/{kind} (models of one capability) and
// /v1/models/{provider}/{model} (one chat model), from 9router
// src/app/api/v1/models/[...model].
func (s *Server) modelByPath(w http.ResponseWriter, r *http.Request) {
	visible := s.Chat.ModelFilter(r.Context(), ExtractAPIKey(r))
	id := strings.Trim(r.PathValue("rest"), "/")
	now := time.Now().Unix()
	if kinds, ok := gateway.ModelKinds[id]; ok {
		models, err := s.Models.ListKind(r.Context(), kinds)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		data := make([]map[string]any, 0, len(models))
		for _, m := range models {
			if !visible(m) {
				continue
			}
			it := map[string]any{"id": m.ID, "object": "model", "created": now, "owned_by": m.OwnedBy, "kind": m.Kind}
			if m.Caps != nil {
				it["capabilities"] = m.Caps
			}
			data = append(data, it)
		}
		writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
		return
	}
	models, err := s.Models.List(r.Context())
	if err != nil {
		writeDomainError(w, err)
		return
	}
	for _, m := range models {
		if m.ID == id && visible(m) {
			writeJSON(w, http.StatusOK, chatModel(m, now))
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{
		"message": "The model '" + id + "' does not exist or you do not have access to it.",
		"type":    "invalid_request_error", "code": "model_not_found"}})
}

// clientTool recognizes the calling CLI from its own request headers.
func clientTool(r *http.Request, body map[string]any) string {
	return gateway.DetectClientTool(gateway.ClientHeaders{
		UserAgent: r.Header.Get("User-Agent"), XApp: r.Header.Get("X-App"),
		OpenAIIntent: r.Header.Get("Openai-Intent"), Initiator: r.Header.Get("X-Initiator"),
		Originator: r.Header.Get("Originator"),
	}, body)
}
