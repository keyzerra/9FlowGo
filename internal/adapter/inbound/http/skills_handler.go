package http

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/keyzerra/9FlowGo/skills"
)

// skillList describes the agent skills (from 9router
// src/shared/constants/skills.js). The SKILL.md files are served by
// 9FlowGo itself instead of pointing at a GitHub repository. The files in the
// skills folder beside this one only point to the new place: dashboards up to
// v0.1.7 link to them on GitHub.
var skillList = []map[string]any{
	{"id": "9flow-go", "name": "9FlowGo (Entry)", "description": "Setup and index of every capability skill. Start here.", "endpoint": nil, "icon": "hub", "isEntry": true},
	{"id": "9flow-go-chat", "name": "Chat", "description": "Chat / code generation in OpenAI, Anthropic, Responses or Gemini format with streaming.", "endpoint": "/v1/chat/completions", "icon": "chat"},
	{"id": "9flow-go-image", "name": "Image Generation", "description": "Text-to-image with any configured image provider.", "endpoint": "/v1/images/generations", "icon": "image"},
	{"id": "9flow-go-tts", "name": "Text-to-Speech", "description": "OpenAI / ElevenLabs / Deepgram / MiniMax voices.", "endpoint": "/v1/audio/speech", "icon": "record_voice_over"},
	{"id": "9flow-go-stt", "name": "Speech-to-Text", "description": "Transcription via Whisper, Groq, Deepgram, AssemblyAI, Gemini…", "endpoint": "/v1/audio/transcriptions", "icon": "mic"},
	{"id": "9flow-go-embeddings", "name": "Embeddings", "description": "Vectors for RAG / semantic search.", "endpoint": "/v1/embeddings", "icon": "scatter_plot"},
	{"id": "9flow-go-video", "name": "Video Generation", "description": "Video jobs via xAI, OpenRouter, Vertex Veo.", "endpoint": "/v1/videos/generations", "icon": "movie"},
	{"id": "9flow-go-web-search", "name": "Web Search", "description": "Tavily / Exa / Brave / Serper / SearXNG / Google PSE / You.com…", "endpoint": "/v1/search", "icon": "search"},
	{"id": "9flow-go-web-fetch", "name": "Web Fetch", "description": "URL → markdown / text / HTML via Firecrawl, Jina, Tavily, Exa.", "endpoint": "/v1/web/fetch", "icon": "language"},
}

var skillID = regexp.MustCompile(`^9flow-go(-[a-z-]+)?$`)

// registerSkills serves the SKILL.md files (public: documentation only)
// and the skill list for the dashboard.
func (s *Server) registerSkills(mux, admin *http.ServeMux) {
	mux.HandleFunc("GET /skills/{id}/SKILL.md", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !skillID.MatchString(id) {
			http.NotFound(w, r)
			return
		}
		b, err := skills.Files.ReadFile(id + "/SKILL.md")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		_, _ = w.Write(b)
	})
	admin.HandleFunc("GET /api/skills", func(w http.ResponseWriter, r *http.Request) {
		base := strings.TrimRight(s.PublicURL, "/")
		if base == "" {
			scheme := "http"
			if r.TLS != nil {
				scheme = "https"
			}
			base = scheme + "://" + r.Host
		}
		out := make([]map[string]any, 0, len(skillList))
		for _, sk := range skillList {
			e := map[string]any{}
			for k, v := range sk {
				e[k] = v
			}
			e["rawUrl"] = base + "/skills/" + sk["id"].(string) + "/SKILL.md"
			out = append(out, e)
		}
		writeJSON(w, http.StatusOK, map[string]any{"skills": out})
	})
}
