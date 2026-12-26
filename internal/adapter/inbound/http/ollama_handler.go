package http

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/gateway"
	"github.com/keyzerra/9FlowGo/internal/application/tokensaver"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// ollamaChat serves POST /v1/api/chat for Ollama clients (from 9router
// src/app/api/v1/api/chat + open-sse/utils/ollamaTransform.js): the body is
// routed as an OpenAI chat request and the answer is re-encoded as Ollama
// NDJSON. Unlike the original, "stream": false returns one JSON object.
func (s *Server) ollamaChat(w http.ResponseWriter, r *http.Request) {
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
	if model == "" {
		model = "llama3.2"
	}
	wantStream := body["stream"] != false
	body["stream"] = true
	delete(body, "options")
	delete(body, "format")
	delete(body, "keep_alive")
	res, err := s.Chat.Chat(r.Context(), gateway.ChatCommand{
		SourceFormat: shared.FormatOpenAI, Body: body, APIKey: ExtractAPIKey(r), Endpoint: r.URL.Path,
		SessionID: sessionID(r, body), DisableTokenSaver: strings.EqualFold(r.Header.Get(tokensaver.Header), "off"),
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		writeGatewayError(w, shared.FormatOpenAI, err)
		return
	}
	w.Header().Set("X-Routed-Model", res.Routed)
	if res.Stream == nil { // upstream answered non-streaming
		var v map[string]any
		_ = json.Unmarshal(res.JSON, &v)
		msg := asObj(asObj(firstElem(v["choices"]))["message"])
		content, _ := msg["content"].(string)
		out := map[string]any{"model": model, "message": map[string]any{"role": "assistant", "content": content}, "done": true}
		if tc := ollamaToolCalls(msg["tool_calls"]); len(tc) > 0 {
			out["message"].(map[string]any)["tool_calls"] = tc
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	defer res.Stream.Close()
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	enc := json.NewEncoder(w)
	emit := func(content string, toolCalls []any, done bool) {
		msg := map[string]any{"role": "assistant", "content": content}
		if len(toolCalls) > 0 {
			msg["tool_calls"] = toolCalls
		}
		_ = enc.Encode(map[string]any{"model": model, "message": msg, "done": done})
		if flusher != nil {
			flusher.Flush()
		}
	}
	type pending struct{ name, args strings.Builder }
	calls := map[int]*pending{}
	var full strings.Builder
	flushCalls := func() []any {
		idx := make([]int, 0, len(calls))
		for i := range calls {
			idx = append(idx, i)
		}
		sort.Ints(idx)
		var out []any
		for _, i := range idx {
			var args any = map[string]any{}
			_ = json.Unmarshal([]byte(calls[i].args.String()), &args)
			out = append(out, map[string]any{"function": map[string]any{"name": calls[i].name.String(), "arguments": args}})
		}
		calls = map[int]*pending{}
		return out
	}
	sc := bufio.NewScanner(res.Stream)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(line[5:])
		if data == "[DONE]" {
			break
		}
		var chunk map[string]any
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		choice := asObj(firstElem(chunk["choices"]))
		delta := asObj(choice["delta"])
		for _, tc := range asArr(delta["tool_calls"]) {
			t := asObj(tc)
			i := int(asNum(t["index"]))
			if calls[i] == nil {
				calls[i] = &pending{}
			}
			f := asObj(t["function"])
			if n, _ := f["name"].(string); n != "" {
				calls[i].name.WriteString(n)
			}
			if a, _ := f["arguments"].(string); a != "" {
				calls[i].args.WriteString(a)
			}
		}
		if c, _ := delta["content"].(string); c != "" {
			if wantStream {
				emit(c, nil, false)
			} else {
				full.WriteString(c)
			}
		}
	}
	tc := flushCalls()
	if wantStream {
		emit("", tc, true)
	} else {
		emit(full.String(), tc, true)
	}
}

func ollamaToolCalls(v any) []any {
	var out []any
	for _, tc := range asArr(v) {
		f := asObj(asObj(tc)["function"])
		var args any = map[string]any{}
		if a, ok := f["arguments"].(string); ok {
			_ = json.Unmarshal([]byte(a), &args)
		}
		out = append(out, map[string]any{"function": map[string]any{"name": f["name"], "arguments": args}})
	}
	return out
}

func asObj(v any) map[string]any { m, _ := v.(map[string]any); return m }
func asArr(v any) []any          { a, _ := v.([]any); return a }
func asNum(v any) float64        { f, _ := v.(float64); return f }
func firstElem(v any) any {
	if a := asArr(v); len(a) > 0 {
		return a[0]
	}
	return nil
}

// modelInfo serves GET /v1/models/info?id=provider/model[&kind=] (from
// 9router src/app/api/v1/models/info): kind, endpoint and parameters of one
// catalog model. Public, like the original: it shows catalog data only.
var kindEndpoint = map[string]string{
	"llm": "/v1/chat/completions", "image": "/v1/images/generations", "tts": "/v1/audio/speech",
	"stt": "/v1/audio/transcriptions", "embedding": "/v1/embeddings", "imageToText": "/v1/chat/completions",
	"webSearch": "/v1/search", "webFetch": "/v1/web/fetch", "video": "/v1/videos/generations",
}

var voiceListProviders = map[string]bool{"elevenlabs": true, "deepgram": true, "inworld": true, "local-device": true, "minimax": true}

func modelKind(k string) string {
	switch k {
	case "", "chat":
		return "llm"
	case "embeddings":
		return "embedding"
	}
	return k
}

func (s *Server) modelInfo(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	kind := r.URL.Query().Get("kind")
	notFound := func() {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"message": "Model not found: " + id, "type": "not_found"}})
	}
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "Missing required query param: id (e.g. ?id=openai/dall-e-3)", "type": "invalid_request_error"}})
		return
	}
	alias, modelID, ok := strings.Cut(id, "/")
	if !ok {
		notFound()
		return
	}
	p, ok := s.Catalog.Lookup(alias)
	if !ok {
		notFound()
		return
	}
	build := func(m catalog.Model, k string) map[string]any {
		out := map[string]any{"id": alias + "/" + m.ID, "name": firstStr(m.Name, m.ID), "kind": k, "owned_by": alias, "endpoint": nil}
		if e := kindEndpoint[k]; e != "" {
			out["endpoint"] = e
		}
		if len(m.Params) > 0 {
			out["params"] = m.Params
		}
		if k == "tts" && voiceListProviders[p.ID] {
			out["voicesUrl"] = "/v1/audio/voices?provider=" + p.ID
		}
		if k == "webSearch" {
			if c, ok := p.MediaFor(catalog.MediaSearch); ok {
				if len(c.SearchTypes) > 0 {
					out["searchTypes"] = c.SearchTypes
				}
				if c.MaxMax > 0 {
					out["maxResults"] = c.MaxMax
				}
			}
		}
		return out
	}
	models := append([]catalog.Model{}, p.Models...)
	for _, c := range p.Media {
		models = append(models, c.Models...)
	}
	for _, m := range models {
		if m.ID != modelID {
			continue
		}
		k := modelKind(m.Kind)
		if kind != "" && k != kind {
			continue
		}
		writeJSON(w, http.StatusOK, build(m, k))
		return
	}
	if _, ok := p.MediaFor(catalog.MediaSearch); ok && modelID == "search" {
		writeJSON(w, http.StatusOK, build(catalog.Model{ID: "search", Name: p.Name + " Search",
			Params: []string{"query", "max_results", "country", "language", "time_range", "domain_filter", "search_type"}}, "webSearch"))
		return
	}
	if _, ok := p.MediaFor(catalog.MediaFetch); ok && modelID == "fetch" {
		writeJSON(w, http.StatusOK, build(catalog.Model{ID: "fetch", Name: p.Name + " Fetch", Params: []string{"url", "format", "max_characters"}}, "webFetch"))
		return
	}
	notFound()
}

func firstStr(vals ...string) string {
	for _, s := range vals {
		if s != "" {
			return s
		}
	}
	return ""
}
