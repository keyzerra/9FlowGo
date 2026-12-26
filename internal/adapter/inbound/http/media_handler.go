package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/gateway"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// mediaJSON serves JSON media endpoints (embeddings, images, speech).
func (s *Server) mediaJSON(endpoint string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
		if err != nil {
			writeGatewayError(w, shared.FormatOpenAI, &gateway.Error{Status: http.StatusRequestEntityTooLarge, Message: "request body too large"})
			return
		}
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil || body == nil {
			writeGatewayError(w, shared.FormatOpenAI, &gateway.Error{Status: http.StatusBadRequest, Message: "Invalid JSON body"})
			return
		}
		model, _ := body["model"].(string)
		cmd := gateway.MediaCommand{Endpoint: endpoint, Model: model, APIKey: ExtractAPIKey(r), Body: gateway.JSONBody(body),
			ConnectionID: r.Header.Get("X-Connection-Id"), Headers: map[string]string{}}
		switch endpoint {
		case gateway.EndpointEmbeddings, gateway.EndpointSpeech:
			cmd.Validate = needField(body, "input")
		case gateway.EndpointImages:
			cmd.Validate = needField(body, "prompt")
			if r.URL.Query().Get("response_format") == "binary" {
				cmd.Headers["x-image-binary"] = "1"
			}
			if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
				cmd.Headers["x-image-stream"] = "1"
			}
		}
		if f := r.URL.Query().Get("response_format"); endpoint == gateway.EndpointSpeech && f != "" {
			body["response_format"] = f
		}
		s.serveMedia(w, r, cmd)
	}
}

func str(v any) string { s, _ := v.(string); return s }

func missingField(name string) error {
	return &gateway.Error{Status: http.StatusBadRequest, Message: "Missing required field: " + name}
}

// needField refuses a body whose field is absent or empty.
func needField(body map[string]any, name string) func(context.Context) error {
	return func(context.Context) error {
		if v := body[name]; v == nil || v == "" || v == false || v == 0.0 {
			return missingField(name)
		}
		return nil
	}
}

// providerJSON serves /v1/search and /v1/web/fetch: the body names a
// provider (or a combo of providers) in "provider", or "model" as
// "provider" / "provider/search".
func (s *Server) providerJSON(endpoint string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
		if err != nil {
			writeGatewayError(w, shared.FormatOpenAI, &gateway.Error{Status: http.StatusRequestEntityTooLarge, Message: "request body too large"})
			return
		}
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil || body == nil {
			writeGatewayError(w, shared.FormatOpenAI, &gateway.Error{Status: http.StatusBadRequest, Message: "Invalid JSON body"})
			return
		}
		provider, _ := body["provider"].(string)
		if provider == "" {
			provider, _ = body["model"].(string)
		}
		delete(body, "model")
		check := func(ctx context.Context) error { return gateway.CheckPublicURL(ctx, str(body["url"])) }
		if endpoint == gateway.EndpointSearch {
			check = func(context.Context) error {
				if strings.TrimSpace(str(body["query"])) == "" {
					return missingField("query")
				}
				return nil
			}
		}
		s.serveMedia(w, r, gateway.MediaCommand{Endpoint: endpoint, Model: provider, ProviderOnly: true, APIKey: ExtractAPIKey(r),
			Body: gateway.JSONBody(body), Validate: check})
	}
}

// videoCreate serves POST /v1/videos/{generations|edits|extensions}. The
// body is forwarded as is (JSON or multipart); "model" picks the provider
// (a bare model id goes to xAI). The serving account is echoed in
// X-9router-Connection-Id, to be sent back as X-Connection-Id on polls.
func (s *Server) videoCreate(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
	if err != nil {
		writeGatewayError(w, shared.FormatOpenAI, &gateway.Error{Status: http.StatusRequestEntityTooLarge, Message: "request body too large"})
		return
	}
	ct := r.Header.Get("Content-Type")
	model := ""
	var build func(string) ([]byte, string, error)
	if mt, _, _ := mime.ParseMediaType(ct); mt == "multipart/form-data" {
		model = multipartField(raw, ct, "model")
		build = func(string) ([]byte, string, error) { return raw, ct, nil }
	} else {
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil || body == nil {
			writeGatewayError(w, shared.FormatOpenAI, &gateway.Error{Status: http.StatusBadRequest, Message: "Invalid JSON body"})
			return
		}
		model, _ = body["model"].(string)
		build = gateway.JSONBody(body)
	}
	cmd := gateway.MediaCommand{Endpoint: gateway.EndpointVideo, Model: model, Action: action, APIKey: ExtractAPIKey(r), Body: build,
		ConnectionID: r.Header.Get("X-Connection-Id")}
	if k := r.Header.Get("Idempotency-Key"); k != "" {
		cmd.Headers = map[string]string{"idempotency-key": k}
	}
	s.serveMedia(w, r, cmd)
}

// videoGet serves GET /v1/videos/{id}. The provider comes from ?provider=
// (default xai); X-Connection-Id pins the account that created the job.
func (s *Server) videoGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" || len(id) > 1024 || strings.ContainsAny(id, "/?#\\") {
		writeGatewayError(w, shared.FormatOpenAI, &gateway.Error{Status: http.StatusBadRequest, Message: "Invalid video id"})
		return
	}
	provider := r.URL.Query().Get("provider")
	s.serveMedia(w, r, gateway.MediaCommand{Endpoint: gateway.EndpointVideo, Model: provider, ProviderOnly: true, JobID: id,
		APIKey: ExtractAPIKey(r), ConnectionID: r.Header.Get("X-Connection-Id"),
		Body: func(string) ([]byte, string, error) { return nil, "", nil }})
}

// voices serves GET /v1/audio/voices?provider=&lang=.
func (s *Server) voices(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	provider := q.Get("provider")
	if provider == "" {
		writeGatewayError(w, shared.FormatOpenAI, &gateway.Error{Status: http.StatusBadRequest, Message: "provider must be one of: elevenlabs, deepgram, inworld, minimax, edge-tts, local-device"})
		return
	}
	res, err := s.Chat.AdminVoices(r.Context(), provider, q.Get("lang"), "", "voices") // remote callers passed remoteGate
	if err != nil {
		writeGatewayError(w, shared.FormatOpenAI, err)
		return
	}
	defer res.Body.Close()
	var data struct {
		Voices []map[string]any `json:"voices"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&data); err != nil {
		writeGatewayError(w, shared.FormatOpenAI, &gateway.Error{Status: http.StatusBadGateway, Message: "invalid voice list"})
		return
	}
	alias := provider
	if p, ok := s.Catalog.Lookup(provider); ok && p.Alias != "" {
		alias = p.Alias
	}
	out := make([]map[string]any, 0, len(data.Voices))
	for _, v := range data.Voices {
		id, _ := v["id"].(string)
		out = append(out, map[string]any{"id": id, "name": v["name"], "lang": strOr(v["lang"]), "gender": strOr(v["gender"]), "model": alias + "/" + id})
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": out})
}

func strOr(v any) string { s, _ := v.(string); return s }

// multipartField reads one text field from a buffered multipart body.
func multipartField(raw []byte, ct, name string) string {
	_, params, err := mime.ParseMediaType(ct)
	if err != nil {
		return ""
	}
	mr := multipart.NewReader(bytes.NewReader(raw), params["boundary"])
	for {
		p, err := mr.NextPart()
		if err != nil {
			return ""
		}
		if p.FormName() == name && p.FileName() == "" {
			b, _ := io.ReadAll(io.LimitReader(p, 4096))
			return strings.TrimSpace(string(b))
		}
	}
}

// transcriptions accepts multipart/form-data and re-encodes it with the
// upstream model id in the "model" field.
func (s *Server) transcriptions(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/form-data" {
		writeGatewayError(w, shared.FormatOpenAI, &gateway.Error{Status: http.StatusBadRequest, Message: "Invalid multipart form data"})
		return
	}
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeGatewayError(w, shared.FormatOpenAI, &gateway.Error{Status: http.StatusBadRequest, Message: "Invalid multipart form data"})
		return
	}
	defer r.MultipartForm.RemoveAll()
	form := r.MultipartForm
	model := ""
	if v := form.Value["model"]; len(v) > 0 {
		model = v[0]
	}
	build := func(upstreamModel string) ([]byte, string, error) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for k, vs := range form.Value {
			if k == "model" {
				continue
			}
			for _, v := range vs {
				if err := mw.WriteField(k, v); err != nil {
					return nil, "", err
				}
			}
		}
		if err := mw.WriteField("model", upstreamModel); err != nil {
			return nil, "", err
		}
		for k, fhs := range form.File {
			for _, fh := range fhs {
				f, err := fh.Open()
				if err != nil {
					return nil, "", err
				}
				part, err := mw.CreateFormFile(k, fh.Filename)
				if err == nil {
					_, err = io.Copy(part, f)
				}
				f.Close()
				if err != nil {
					return nil, "", err
				}
			}
		}
		if err := mw.Close(); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), mw.FormDataContentType(), nil
	}
	s.serveMedia(w, r, gateway.MediaCommand{Endpoint: gateway.EndpointTranscriptions, Model: model, APIKey: ExtractAPIKey(r), Body: build,
		Validate: func(context.Context) error {
			if len(form.File["file"]) == 0 {
				return missingField("file")
			}
			return nil
		}})
}

func (s *Server) serveMedia(w http.ResponseWriter, r *http.Request, cmd gateway.MediaCommand) {
	res, err := s.Chat.Media(r.Context(), cmd)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		writeGatewayError(w, shared.FormatOpenAI, err)
		return
	}
	defer res.Body.Close()
	ct := res.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Routed-Model", res.Routed)
	if cmd.Endpoint == gateway.EndpointVideo && res.ConnectionID != "" {
		w.Header().Set("X-9router-Connection-Id", res.ConnectionID)
	}
	for k, v := range res.Headers {
		w.Header().Set(k, v)
	}
	w.WriteHeader(res.Status)
	if ct != "text/event-stream" {
		_, _ = io.Copy(w, res.Body)
		return
	}
	buf := make([]byte, 32<<10)
	for {
		n, err := res.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			_ = http.NewResponseController(w).Flush()
		}
		if err != nil {
			return
		}
	}
}

func (s *Server) countTokens(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxBodyBytes)).Decode(&body); err != nil || body == nil {
		writeGatewayError(w, shared.FormatClaude, &gateway.Error{Status: http.StatusBadRequest, Message: "Invalid JSON body"})
		return
	}
	n, err := s.Chat.CountTokens(r.Context(), ExtractAPIKey(r), shared.FormatClaude, body)
	if err != nil {
		writeGatewayError(w, shared.FormatClaude, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"input_tokens": n})
}
