package http_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	catalogadapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

type seen struct {
	mu   sync.Mutex
	reqs []string // "METHOD path auth"
}

func (s *seen) add(r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
}

func (s *seen) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

func mediaHarness(t *testing.T) (*harness, *seen, string) {
	t.Helper()
	sn := &seen{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sn.add(r)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/search":
			io.WriteString(w, `{"results":[{"title":"Go","url":"https://go.dev","content":"The Go language"}]}`)
		case r.URL.Path == "/videos/generations":
			if r.Header.Get("Authorization") == "Bearer broken" {
				w.WriteHeader(500)
				io.WriteString(w, `{"error":"boom"}`)
				return
			}
			io.WriteString(w, `{"request_id":"vid-1"}`)
		case strings.HasPrefix(r.URL.Path, "/videos/"):
			io.WriteString(w, `{"status":"done","video":{"url":"https://cdn/x.mp4"}}`)
		case r.URL.Path == "/v1/chat/completions":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			w.Header().Set("Content-Type", "text/event-stream")
			for _, c := range []string{
				`{"choices":[{"index":0,"delta":{"role":"assistant","content":"Hel"}}]}`,
				`{"choices":[{"index":0,"delta":{"content":"lo"}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"get","arguments":"{\"a\":"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]},"finish_reason":"tool_calls"}]}`,
				`[DONE]`,
			} {
				io.WriteString(w, "data: "+c+"\n\n")
			}
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(up.Close)
	cat := catalogadapter.NewStatic([]catalog.Provider{
		{ID: "tavily", Alias: "tavily", Name: "Tavily", Auth: catalog.AuthBearer,
			Media: map[string]catalog.MediaConfig{catalog.MediaSearch: {BaseURL: up.URL + "/search", SearchTypes: []string{"web", "news"}, MaxMax: 20}}},
		{ID: "xai", Alias: "xai", Name: "xAI", Format: shared.FormatOpenAI, Auth: catalog.AuthBearer, BaseURL: up.URL + "/v1/chat/completions",
			Models: []catalog.Model{{ID: "grok-4", Name: "Grok 4"}},
			Media:  map[string]catalog.MediaConfig{catalog.MediaVideo: {BaseURL: up.URL + "/videos"}}},
	})
	h := newHarnessWith(t, cat)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "tavily", "apiKey": "tv-key"}, 201)
	key := h.mustAdmin("POST", "/api/keys", map[string]any{"name": "cli"}, 201)["key"].(string)
	return h, sn, key
}

func TestSearchRoute(t *testing.T) {
	h, sn, key := mediaHarness(t)
	resp, b := h.do("POST", "/v1/search", key, map[string]any{"provider": "tavily", "query": "golang", "provider_options": map[string]any{"baseUrl": "https://evil.example"}})
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, b)
	}
	var v map[string]any
	_ = json.Unmarshal(b, &v)
	if v["provider"] != "tavily" || len(v["results"].([]any)) != 1 {
		t.Fatalf("body %s", b)
	}
	if got := sn.list(); len(got) != 1 || got[0] != "POST /search Bearer tv-key" {
		t.Fatalf("upstream %v", got)
	}
	if resp, _ := h.do("POST", "/v1/search", key, map[string]any{"provider": "tavily"}); resp.StatusCode != 400 {
		t.Fatalf("missing query: %d", resp.StatusCode)
	}
	if resp, _ := h.do("POST", "/v1/search", key, map[string]any{"provider": "xai", "query": "x"}); resp.StatusCode != 400 {
		t.Fatalf("provider without search: %d", resp.StatusCode)
	}
	if resp, _ := h.do("POST", "/v1/search", "", map[string]any{"provider": "tavily", "query": "x"}); resp.StatusCode != 401 {
		t.Fatalf("no key: %d", resp.StatusCode)
	}
	// A restricted key must be allowed "tavily/search".
	rk := h.mustAdmin("POST", "/api/keys", map[string]any{"name": "r", "restricted": true, "allow": []string{"xai/grok-4"}}, 201)["key"].(string)
	if resp, _ := h.do("POST", "/v1/search", rk, map[string]any{"provider": "tavily", "query": "x"}); resp.StatusCode != 403 {
		t.Fatalf("restricted key: %d", resp.StatusCode)
	}
}

func TestVideoRoutesPinAccount(t *testing.T) {
	h, sn, key := mediaHarness(t)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "xai", "name": "a", "apiKey": "xa", "priority": 1}, 201)
	bID, _ := h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "xai", "name": "b", "apiKey": "xb", "priority": 2}, 201)["id"].(string)
	resp, b := h.do("POST", "/v1/videos/generations", key, map[string]any{"model": "xai/grok-imagine-video", "prompt": "a cat"})
	if resp.StatusCode != 200 || !strings.Contains(string(b), "vid-1") {
		t.Fatalf("create %d %s", resp.StatusCode, b)
	}
	conn := resp.Header.Get("X-9router-Connection-Id")
	if conn == "" {
		t.Fatal("no X-9router-Connection-Id echoed")
	}
	if bID == "" || bID == conn {
		t.Fatalf("connection ids: created by %q, b=%q", conn, bID)
	}
	req, _ := http.NewRequest("GET", h.srv.URL+"/v1/videos/vid-1?provider=xai", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("X-Connection-Id", bID)
	pr, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	pr.Body.Close()
	if pr.StatusCode != 200 {
		t.Fatalf("poll %d", pr.StatusCode)
	}
	got := sn.list()
	if last := got[len(got)-1]; last != "GET /videos/vid-1 Bearer xb" {
		t.Fatalf("poll not pinned to account b: %v", got)
	}
	if resp, _ := h.do("POST", "/v1/videos/delete", key, map[string]any{"model": "xai/x", "prompt": "p"}); resp.StatusCode != 400 {
		t.Fatalf("unknown action: %d", resp.StatusCode)
	}
}

func TestVideoCreateIsNotResentOn5xx(t *testing.T) {
	h, sn, key := mediaHarness(t)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "xai", "name": "a", "apiKey": "broken", "priority": 1}, 201)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "xai", "name": "b", "apiKey": "xb", "priority": 2}, 201)
	resp, _ := h.do("POST", "/v1/videos/generations", key, map[string]any{"model": "grok-imagine-video", "prompt": "a cat"})
	if resp.StatusCode != 500 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if n := len(sn.list()); n != 1 {
		t.Fatalf("job creation sent %d times", n)
	}
}

func TestOllamaChatRoute(t *testing.T) {
	h, _, key := mediaHarness(t)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "xai", "apiKey": "xa"}, 201)
	resp, b := h.do("POST", "/v1/api/chat", key, map[string]any{"model": "xai/grok-4", "messages": []any{map[string]any{"role": "user", "content": "hi"}}})
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/x-ndjson" {
		t.Fatalf("status %d ct %s: %s", resp.StatusCode, resp.Header.Get("Content-Type"), b)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	var text strings.Builder
	var last map[string]any
	for _, l := range lines {
		var v map[string]any
		if err := json.Unmarshal([]byte(l), &v); err != nil {
			t.Fatalf("bad line %q", l)
		}
		text.WriteString(v["message"].(map[string]any)["content"].(string))
		last = v
	}
	if text.String() != "Hello" || last["done"] != true {
		t.Fatalf("lines %v", lines)
	}
	tc := last["message"].(map[string]any)["tool_calls"].([]any)[0].(map[string]any)["function"].(map[string]any)
	if tc["name"] != "get" || tc["arguments"].(map[string]any)["a"] != float64(1) {
		t.Fatalf("tool call %v", tc)
	}
	// stream:false gives one object.
	resp, b = h.do("POST", "/v1/api/chat", key, map[string]any{"model": "xai/grok-4", "stream": false, "messages": []any{map[string]any{"role": "user", "content": "hi"}}})
	if n := len(strings.Split(strings.TrimSpace(string(b)), "\n")); resp.StatusCode != 200 || n != 1 || !strings.Contains(string(b), `"Hello"`) {
		t.Fatalf("non-stream %d lines=%d %s", resp.StatusCode, n, b)
	}
}

func TestModelInfoRoute(t *testing.T) {
	h, _, _ := mediaHarness(t)
	_, b := h.do("GET", "/v1/models/info?id=tavily/search", "", nil)
	var v map[string]any
	_ = json.Unmarshal(b, &v)
	if v["kind"] != "webSearch" || v["endpoint"] != "/v1/search" || v["maxResults"] != float64(20) {
		t.Fatalf("info %s", b)
	}
	_, b = h.do("GET", "/v1/models/info?id=xai/grok-4", "", nil)
	if !strings.Contains(string(b), `"kind":"llm"`) {
		t.Fatalf("llm info %s", b)
	}
	if resp, _ := h.do("GET", "/v1/models/info?id=xai/nope", "", nil); resp.StatusCode != 404 {
		t.Fatalf("unknown: %d", resp.StatusCode)
	}
	if resp, _ := h.do("GET", "/v1/models/info", "", nil); resp.StatusCode != 400 {
		t.Fatalf("missing id: %d", resp.StatusCode)
	}
}

// A failed web search only cools the account down for searching, and the
// answer keeps the provider's status.
func TestMediaFailureKeepsStatusAndScope(t *testing.T) {
	h, _, key := mediaHarness(t)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "xai", "name": "a", "apiKey": "broken", "priority": 1}, 201)
	resp, b := h.do("POST", "/v1/videos/generations", key, map[string]any{"model": "xai/grok-imagine-video", "prompt": "x"})
	if resp.StatusCode != 500 || !strings.Contains(string(b), "[xai] ") {
		t.Fatalf("first: %d %s", resp.StatusCode, b)
	}
	resp, b = h.do("POST", "/v1/videos/generations", key, map[string]any{"model": "xai/grok-imagine-video", "prompt": "x"})
	if resp.StatusCode != 500 || !strings.Contains(string(b), "(reset after") || strings.Contains(string(b), `"type"`) || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("locked: %d %s", resp.StatusCode, b)
	}
	resp, b = h.do("POST", "/v1/images/generations", key, map[string]any{"model": "openai/gpt-image-2"})
	if resp.StatusCode != 400 || !strings.Contains(string(b), "Missing required field: prompt") {
		t.Fatalf("no prompt: %d %s", resp.StatusCode, b)
	}
}
