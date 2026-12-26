package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// LogConsole is the in-memory console log (logbuffer.Buffer).
type LogConsole interface {
	Snapshot() any
	Clear()
	Watch() (<-chan any, func())
}

// translatorFiles are the only workspace files of the translator console.
var translatorFiles = map[string]bool{
	"1_req_client.json": true, "2_req_source.json": true, "3_req_openai.json": true, "4_req_target.json": true,
	"5_res_provider.txt": true, "6_res_openai.txt": true, "7_res_client.txt": true, "7_res_client.json": true,
}

// registerTranslator adds the translator console and console log routes
// (from 9router src/app/api/translator/*).
func (s *Server) registerTranslator(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/translator/translate", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Step     any            `json:"step"`
			Body     map[string]any `json:"body"`
			Provider string         `json:"provider"`
			Model    string         `json:"model"`
		}
		if err := decode(r, &in); err != nil || in.Step == nil || in.Step == 0.0 || in.Step == "" || in.Body == nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "Step and body required"})
			return
		}
		body := in.Body
		if in.Provider == "" {
			in.Provider, _ = body["provider"].(string)
		}
		if in.Model == "" {
			in.Model, _ = body["model"].(string)
		}
		if inner, ok := body["body"].(map[string]any); ok {
			body = inner
			if p, _ := in.Body["provider"].(string); p != "" && in.Provider == "" {
				in.Provider = p
			}
			if m, _ := in.Body["model"].(string); m != "" && in.Model == "" {
				in.Model = m
			}
		}
		var (
			res any
			err error
		)
		switch in.Step {
		case 1.0:
			var ids providerIDs
			if ids, err = s.providerIDs(r.Context()); err != nil {
				break
			}
			var m map[string]any
			if m, err = s.Chat.ConsoleDetect(r.Context(), body); err == nil {
				if id, ok := m["provider"].(string); ok {
					m["provider"] = ids.uiProvider(id)
				}
				res = m
			}
		case 2.0:
			var b map[string]any
			b, err = s.Chat.ConsoleToOpenAI(r.Context(), body)
			res = map[string]any{"body": b}
		case 3.0:
			if in.Provider == "" || in.Model == "" {
				writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "provider and model required"})
				return
			}
			var ids providerIDs
			if ids, err = s.providerIDs(r.Context()); err == nil {
				in.Provider, err = ids.goProvider(in.Provider)
			}
			if err != nil {
				break
			}
			res, err = s.Chat.ConsoleBuild(r.Context(), in.Provider, in.Model, body)
		default:
			writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "Invalid step (1-3)"})
			return
		}
		if err != nil {
			status, msg := errorStatus(err)
			writeJSON(w, status, map[string]any{"success": false, "error": msg})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "result": res})
	})
	mux.HandleFunc("POST /api/translator/send", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Provider string         `json:"provider"`
			Model    string         `json:"model"`
			Body     map[string]any `json:"body"`
		}
		if err := decode(r, &in); err != nil || in.Provider == "" || in.Model == "" || in.Body == nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "provider, model, and body required"})
			return
		}
		ids, err := s.providerIDs(r.Context())
		if err == nil {
			in.Provider, err = ids.goProvider(in.Provider)
		}
		if err != nil {
			writeDomainError(w, err)
			return
		}
		resp, err := s.Chat.ConsoleSend(r.Context(), in.Provider, in.Model, in.Body)
		if err != nil {
			status, msg := errorStatus(err)
			writeJSON(w, status, map[string]any{"success": false, "error": msg})
			return
		}
		defer resp.Body.Close()
		if resp.Status >= 400 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
			writeJSON(w, resp.Status, map[string]any{"success": false, "error": fmt.Sprintf("Provider error: %d", resp.Status), "details": string(b)})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		buf := make([]byte, 16<<10)
		for {
			n, rerr := resp.Body.Read(buf)
			if n > 0 {
				if _, werr := w.Write(buf[:n]); werr != nil {
					return
				}
				if fl != nil {
					fl.Flush()
				}
			}
			if rerr != nil {
				return
			}
		}
	})
	mux.HandleFunc("GET /api/translator/load", func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Query().Get("file")
		if name == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "File parameter required"})
			return
		}
		if !translatorFiles[name] || s.TranslatorDir == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "Invalid file name"})
			return
		}
		b, err := os.ReadFile(filepath.Join(s.TranslatorDir, name))
		if errors.Is(err, fs.ErrNotExist) {
			writeJSON(w, http.StatusNotFound, map[string]any{"success": false, "error": "File not found"})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": "read failed"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "content": string(b)})
	})
	mux.HandleFunc("POST /api/translator/save", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			File    string  `json:"file"`
			Content *string `json:"content"`
		}
		if err := decode(r, &in); err != nil || in.File == "" || in.Content == nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "File and content required"})
			return
		}
		if !translatorFiles[in.File] || s.TranslatorDir == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "Invalid file name"})
			return
		}
		if err := os.MkdirAll(s.TranslatorDir, 0o700); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": "save failed"})
			return
		}
		if err := os.WriteFile(filepath.Join(s.TranslatorDir, in.File), []byte(*in.Content), 0o600); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": "save failed"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	})

	if s.Logs == nil {
		return
	}
	mux.HandleFunc("GET /api/translator/console-logs", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "logs": s.Logs.Snapshot()})
	})
	mux.HandleFunc("DELETE /api/translator/console-logs", func(w http.ResponseWriter, r *http.Request) {
		s.Logs.Clear()
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	})
	mux.HandleFunc("GET /api/translator/console-logs/stream", func(w http.ResponseWriter, r *http.Request) {
		fl, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		events, cancel := s.Logs.Watch()
		defer cancel()
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		send := func(v any) bool {
			b, _ := json.Marshal(v)
			if _, err := w.Write(append(append([]byte("data: "), b...), '\n', '\n')); err != nil {
				return false
			}
			fl.Flush()
			return true
		}
		if !send(map[string]any{"type": "init", "logs": s.Logs.Snapshot()}) {
			return
		}
		ping := time.NewTicker(25 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case ev, ok := <-events:
				if !ok || !send(ev) {
					return
				}
			case <-ping.C:
				if _, err := w.Write([]byte(": ping\n\n")); err != nil {
					return
				}
				fl.Flush()
			}
		}
	})
}
