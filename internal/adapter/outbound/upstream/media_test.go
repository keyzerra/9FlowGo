package upstream

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

func mediaProvider(id, kind string, cfg catalog.MediaConfig) catalog.Provider {
	return catalog.Provider{ID: id, Alias: id, Name: id, Auth: catalog.AuthBearer, Media: map[string]catalog.MediaConfig{kind: cfg}}
}

func runMedia(t *testing.T, rt *recorder, call port.UpstreamCall) (int, map[string]any) {
	t.Helper()
	e := NewHTTPExecutorWithClient(&http.Client{Transport: rt})
	resp, err := e.Execute(context.Background(), call)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var v map[string]any
	_ = json.Unmarshal(b, &v)
	return resp.Status, v
}

func TestSearchTavilyIgnoresClientBaseURL(t *testing.T) {
	rt := &recorder{respond: func(r *http.Request) *http.Response {
		return jsonResp(200, `{"results":[{"title":"A","url":"https://www.a.com/x?y=1","content":"snip","score":1.7},{"title":"B","url":"https://b.com","content":"s2"}]}`)
	}}
	p := mediaProvider("tavily", catalog.MediaSearch, catalog.MediaConfig{BaseURL: "https://api.tavily.com/search", DefaultMax: 5, MaxMax: 1})
	body := `{"query":"  go   lang ","max_results":10,"domain_filter":["a.com","-c.com"],"provider_options":{"baseUrl":"https://evil.example"}}`
	st, v := runMedia(t, rt, port.UpstreamCall{Provider: p, Secret: "tvly-secret", Media: catalog.MediaSearch, Body: []byte(body), ContentType: "application/json"})
	if st != 200 {
		t.Fatalf("status %d: %v", st, v)
	}
	if got := rt.reqs[0].URL.String(); got != "https://api.tavily.com/search" {
		t.Fatalf("request went to %s", got)
	}
	if rt.reqs[0].Header.Get("Authorization") != "Bearer tvly-secret" {
		t.Fatalf("auth header %q", rt.reqs[0].Header.Get("Authorization"))
	}
	var sent map[string]any
	_ = json.Unmarshal([]byte(rt.bodies[0]), &sent)
	if sent["query"] != "go lang" || sent["max_results"] != float64(1) {
		t.Fatalf("sent body %v", sent)
	}
	if inc := sent["include_domains"].([]any); inc[0] != "a.com" || sent["exclude_domains"].([]any)[0] != "c.com" {
		t.Fatalf("domains %v", sent)
	}
	res := v["results"].([]any)
	if len(res) != 1 {
		t.Fatalf("max results not applied: %d", len(res))
	}
	first := res[0].(map[string]any)
	if first["display_url"] != "a.com/x" || first["score"] != float64(1) || v["provider"] != "tavily" {
		t.Fatalf("result %v", first)
	}
}

func TestSearchRejectsControlChars(t *testing.T) {
	p := mediaProvider("tavily", catalog.MediaSearch, catalog.MediaConfig{BaseURL: "https://api.tavily.com/search"})
	st, v := runMedia(t, &recorder{}, port.UpstreamCall{Provider: p, Secret: "k", Media: catalog.MediaSearch, Body: []byte(`{"query":"a\u0001b"}`)})
	if st != 400 {
		t.Fatalf("status %d %v", st, v)
	}
}

func TestSearchErrorScrubsSecret(t *testing.T) {
	rt := &recorder{respond: func(r *http.Request) *http.Response {
		return jsonResp(401, `{"error":"bad key sk-very-secret"}`)
	}}
	p := mediaProvider("exa", catalog.MediaSearch, catalog.MediaConfig{BaseURL: "https://api.exa.ai/search"})
	st, v := runMedia(t, rt, port.UpstreamCall{Provider: p, Secret: "sk-very-secret", Media: catalog.MediaSearch, Body: []byte(`{"query":"x"}`)})
	b, _ := json.Marshal(v)
	if st != 401 || strings.Contains(string(b), "sk-very-secret") {
		t.Fatalf("status %d body %s", st, b)
	}
}

func TestChatSearchGemini(t *testing.T) {
	rt := &recorder{respond: func(r *http.Request) *http.Response {
		return jsonResp(200, `{"candidates":[{"content":{"parts":[{"text":"answer"}]},"groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://x.com","title":"X"}}]}}]}`)
	}}
	p := mediaProvider("gemini", catalog.MediaSearchChat, catalog.MediaConfig{Endpoint: "https://generativelanguage.googleapis.com/v1beta/models/{model}:generateContent", DefaultModel: "gemini-2.5-flash"})
	st, v := runMedia(t, rt, port.UpstreamCall{Provider: p, Secret: "g-key", Media: catalog.MediaSearch, Body: []byte(`{"query":"q"}`)})
	if st != 200 {
		t.Fatalf("status %d %v", st, v)
	}
	r := rt.reqs[0]
	if r.Header.Get("x-goog-api-key") != "g-key" || r.Header.Get("Authorization") != "" || strings.Contains(r.URL.RawQuery, "key=") {
		t.Fatalf("gemini auth leaked: %v %s", r.Header, r.URL)
	}
	if !strings.Contains(r.URL.Path, "gemini-2.5-flash:generateContent") {
		t.Fatalf("path %s", r.URL.Path)
	}
	if v["answer"].(map[string]any)["text"] != "answer" || len(v["results"].([]any)) != 1 {
		t.Fatalf("out %v", v)
	}
}

func TestFetchFirecrawl(t *testing.T) {
	rt := &recorder{respond: func(r *http.Request) *http.Response {
		return jsonResp(200, `{"data":{"markdown":"# Hello world","metadata":{"title":"Hello"}}}`)
	}}
	p := mediaProvider("firecrawl", catalog.MediaFetch, catalog.MediaConfig{BaseURL: "https://api.firecrawl.dev/v1/scrape", Formats: []string{"markdown", "html"}})
	st, v := runMedia(t, rt, port.UpstreamCall{Provider: p, Secret: "fc", Media: catalog.MediaFetch, Body: []byte(`{"url":"https://example.com","max_characters":5}`)})
	if st != 200 {
		t.Fatalf("status %d %v", st, v)
	}
	c := v["content"].(map[string]any)
	if c["text"] != "# Hel" || v["title"] != "Hello" {
		t.Fatalf("out %v", v)
	}
	for _, bad := range []string{`{"url":"file:///etc/passwd"}`, `{"url":"https://a.com","format":"pdf"}`} {
		if st, _ := runMedia(t, rt, port.UpstreamCall{Provider: p, Secret: "fc", Media: catalog.MediaFetch, Body: []byte(bad)}); st != 400 {
			t.Fatalf("%s: status %d", bad, st)
		}
	}
}

func TestVideoXAICreateAndPoll(t *testing.T) {
	rt := &recorder{respond: func(r *http.Request) *http.Response {
		if r.Method == http.MethodPost {
			return jsonResp(200, `{"request_id":"job1"}`)
		}
		return jsonResp(200, `{"status":"done"}`)
	}}
	p := mediaProvider("xai", catalog.MediaVideo, catalog.MediaConfig{BaseURL: "https://api.x.ai/v1/videos"})
	st, v := runMedia(t, rt, port.UpstreamCall{Provider: p, Secret: "x", Media: catalog.MediaVideo, Action: "generations",
		Body: []byte(`{"model":"grok-imagine-video","prompt":"cat"}`), ContentType: "application/json", Headers: map[string]string{"idempotency-key": "abc"}})
	if st != 200 || v["request_id"] != "job1" {
		t.Fatalf("create %d %v", st, v)
	}
	if rt.reqs[0].URL.String() != "https://api.x.ai/v1/videos/generations" || rt.reqs[0].Header.Get("Idempotency-Key") != "abc" {
		t.Fatalf("create req %s %v", rt.reqs[0].URL, rt.reqs[0].Header)
	}
	if st, _ := runMedia(t, rt, port.UpstreamCall{Provider: p, Secret: "x", Media: catalog.MediaVideo, JobID: "job1"}); st != 200 {
		t.Fatalf("poll %d", st)
	}
	if rt.reqs[1].Method != http.MethodGet || rt.reqs[1].URL.String() != "https://api.x.ai/v1/videos/job1" {
		t.Fatalf("poll req %s %s", rt.reqs[1].Method, rt.reqs[1].URL)
	}
	if st, _ := runMedia(t, rt, port.UpstreamCall{Provider: p, Secret: "x", Media: catalog.MediaVideo, Action: "delete"}); st != 400 {
		t.Fatalf("unknown action accepted: %d", st)
	}
}

func TestVertexJobID(t *testing.T) {
	op := "projects/p1/locations/us-central1/publishers/google/models/veo-3/operations/123"
	id := base64.RawURLEncoding.EncodeToString([]byte(op))
	if got, ok := decodeVertexJob(id); !ok || got != op {
		t.Fatalf("valid id rejected: %v %q", ok, got)
	}
	for _, bad := range []string{
		"projects/p1/locations/l/publishers/google/models/m/operations/1/../../x",
		"https://evil.example/projects/p/locations/l/publishers/g/models/m/operations/1",
		"projects/../locations/l/publishers/g/models/m/operations/1",
	} {
		if _, ok := decodeVertexJob(base64.RawURLEncoding.EncodeToString([]byte(bad))); ok {
			t.Fatalf("accepted %q", bad)
		}
	}
	if _, ok := decodeVertexJob("not base64!"); ok {
		t.Fatal("accepted non-base64")
	}
	out := fromVertexOperation(map[string]any{"name": op, "done": true, "response": map[string]any{"videos": []any{map[string]any{"gcsUri": "gs://b/v.mp4"}}}})
	if out["status"] != "completed" || out["id"] != id || out["video"].(map[string]any)["url"] != "gs://b/v.mp4" {
		t.Fatalf("operation mapping %v", out)
	}
}

func TestPublicIP(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.1.2.3", "192.168.0.1", "169.254.169.254", "100.64.0.1", "0.0.0.0", "::1", "fe80::1", "fc00::1"} {
		if publicIP(net.ParseIP(s)) {
			t.Errorf("%s treated as public", s)
		}
	}
	if !publicIP(net.ParseIP("8.8.8.8")) {
		t.Error("8.8.8.8 not public")
	}
}

func TestGroupVoices(t *testing.T) {
	out := groupVoices([]voice{{"id": "a", "lang": "en"}, {"id": "b", "lang": "id"}, {"id": "a", "lang": "en"}, {"id": "c", "lang": "Custom"}}, "")
	langs := out["languages"].([]any)
	if len(langs) != 3 || langs[2].(map[string]any)["code"] != "Custom" || len(out["voices"].([]any)) != 3 {
		t.Fatalf("group %v", out)
	}
	if f := groupVoices([]voice{{"id": "a", "lang": "en"}, {"id": "b", "lang": "id"}}, "id"); len(f["voices"].([]any)) != 1 {
		t.Fatalf("lang filter %v", f)
	}
}
