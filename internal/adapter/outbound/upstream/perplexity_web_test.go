package upstream

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

const pplxSampleSSE = `data: {"backend_uuid":"bu1","blocks":[{"intended_usage":"pro_search_steps","plan_block":{"steps":[{"step_type":"SEARCH_WEB","search_web_content":{"queries":[{"query":"go lang"}]}}]}}]}

data: {"blocks":[{"intended_usage":"markdown","markdown_block":{"progress":"IN_PROGRESS","chunks":["Hello "]}}]}

data: {"blocks":[{"intended_usage":"markdown","markdown_block":{"progress":"IN_PROGRESS","chunks":["world[1]"]}}]}

data: {"blocks":[{"intended_usage":"markdown","markdown_block":{"progress":"DONE","chunks":["Hello world"]}}],"status":"COMPLETED"}

`

func pplxTestProvider() catalog.Provider {
	return catalog.Provider{
		ID: "perplexity-web", Alias: "perplexity-web", Name: "Perplexity Web",
		Format: "openai", BaseURL: "https://www.perplexity.ai/rest/sse/perplexity_ask",
		Auth: catalog.AuthBearer, Executor: catalog.ExecutorPplxWeb,
	}
}

func TestPerplexityWebNonStream(t *testing.T) {
	rt := &recorder{respond: func(r *http.Request) *http.Response {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}},
			Body: io.NopCloser(strings.NewReader(pplxSampleSSE))}
	}}
	e := NewHTTPExecutorWithClient(&http.Client{Transport: rt})
	body := `{"model":"pplx-gpt","stream":false,"thinking":true,"messages":[{"role":"system","content":"be nice"},{"role":"user","content":"what is go?"}]}`
	resp, err := e.Execute(context.Background(), port.UpstreamCall{
		Provider: pplxTestProvider(), Model: "pplx-gpt", Secret: "sess-token", Body: []byte(body),
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	defer resp.Body.Close()
	if resp.Status != 200 {
		t.Fatalf("status %d", resp.Status)
	}
	b, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("json: %v (%s)", err, b)
	}
	choice := out["choices"].([]any)[0].(map[string]any)
	msg := choice["message"].(map[string]any)
	if msg["content"] != "Hello world" {
		t.Fatalf("content %v", msg["content"])
	}
	if msg["reasoning_content"] != "Searching: go lang" {
		t.Fatalf("reasoning %v", msg["reasoning_content"])
	}
	// Verify request shape: thinking model pref, cookie, and query JSON.
	if len(rt.reqs) != 1 {
		t.Fatalf("requests %d", len(rt.reqs))
	}
	if got := rt.reqs[0].Header.Get("Cookie"); got != "__Secure-next-auth.session-token=sess-token" {
		t.Fatalf("cookie %q", got)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(rt.bodies[0]), &sent); err != nil {
		t.Fatalf("sent json: %v", err)
	}
	params := sent["params"].(map[string]any)
	if params["mode"] != "copilot" || params["model_preference"] != "gpt54_thinking" {
		t.Fatalf("params mode=%v pref=%v", params["mode"], params["model_preference"])
	}
}

func TestPerplexityWebStream(t *testing.T) {
	rt := &recorder{respond: func(r *http.Request) *http.Response {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}},
			Body: io.NopCloser(strings.NewReader(pplxSampleSSE))}
	}}
	e := NewHTTPExecutorWithClient(&http.Client{Transport: rt})
	body := `{"model":"pplx-auto","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	resp, err := e.Execute(context.Background(), port.UpstreamCall{
		Provider: pplxTestProvider(), Model: "pplx-auto", Secret: "tok", Body: []byte(body), Stream: true, Bearer: true,
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	defer resp.Body.Close()
	if resp.Status != 200 || resp.ContentType != "text/event-stream" {
		t.Fatalf("status %d ct %q", resp.Status, resp.ContentType)
	}
	b, _ := io.ReadAll(resp.Body)
	out := string(b)
	if !strings.Contains(out, `"reasoning_content":"Searching: go lang\n"`) {
		t.Fatalf("missing reasoning chunk: %s", out)
	}
	if !strings.Contains(out, `"content":"Hello "`) || !strings.Contains(out, `"content":"world"`) {
		t.Fatalf("missing content chunks: %s", out)
	}
	if !strings.Contains(out, `"finish_reason":"stop"`) || !strings.Contains(out, "data: [DONE]") {
		t.Fatalf("missing stop/done: %s", out)
	}
	if got := rt.reqs[0].Header.Get("Authorization"); got != "Bearer tok" {
		t.Fatalf("authorization %q", got)
	}
	if rt.reqs[0].Header.Get("Cookie") != "" {
		t.Fatalf("cookie should be empty for bearer")
	}
}
