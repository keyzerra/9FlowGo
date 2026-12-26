package upstream

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func grokWithRecorder(t *testing.T, rt *recorder) {
	t.Helper()
	prev := grokTLSClientFor
	grokTLSClientFor = func(*port.ProxyRoute) *http.Client { return &http.Client{Transport: rt} }
	t.Cleanup(func() { grokTLSClientFor = prev })
}

func grokTestProvider() catalog.Provider {
	return catalog.Provider{
		ID: "grok-web", Alias: "grok-web", Name: "Grok Web", Format: shared.FormatOpenAI,
		BaseURL: grokChatAPI, Auth: catalog.AuthBearer, Executor: catalog.ExecutorGrokWeb,
	}
}

const grokSampleNDJSON = `{"result":{"response":{"responseId":"r1","llmInfo":{"modelHash":"fp1"},"token":"Hello "}}}
{"result":{"response":{"responseId":"r1","token":"world"}}}
`

func TestGrokWebNonStream(t *testing.T) {
	rt := &recorder{respond: func(r *http.Request) *http.Response {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/plain"}},
			Body: io.NopCloser(strings.NewReader(grokSampleNDJSON))}
	}}
	grokWithRecorder(t, rt)
	e := NewHTTPExecutorWithClient(&http.Client{Transport: rt})
	body := `{"model":"grok-4.1-fast","stream":false,"messages":[{"role":"system","content":"sys"},{"role":"user","content":"hi there"}]}`
	resp, err := e.Execute(context.Background(), port.UpstreamCall{
		Provider: grokTestProvider(), Model: "grok-4.1-fast", Secret: "sso=abc; sso-rw=rw; cf_clearance=cf", Body: []byte(body),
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
	if out["system_fingerprint"] != "fp1" {
		t.Fatalf("fingerprint %v", out["system_fingerprint"])
	}
	if len(rt.reqs) != 1 {
		t.Fatalf("requests %d", len(rt.reqs))
	}
	req := rt.reqs[0]
	if got := req.Header.Get("Cookie"); got != "sso=abc; sso-rw=rw; cf_clearance=cf" {
		t.Fatalf("cookie %q", got)
	}
	if req.Header.Get("x-statsig-id") == "" || req.Header.Get("Browser-Id") == "" || !strings.HasPrefix(req.Header.Get("traceparent"), "00-") {
		t.Fatalf("headers %v", req.Header)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(rt.bodies[0]), &sent); err != nil {
		t.Fatalf("sent json: %v", err)
	}
	if sent["modelName"] != "grok-4-1-thinking-1129" || sent["modelMode"] != "MODEL_MODE_FAST" {
		t.Fatalf("payload model=%v mode=%v", sent["modelName"], sent["modelMode"])
	}
	if sent["message"] != "system: sys\n\nhi there" {
		t.Fatalf("message %q", sent["message"])
	}
}

func TestGrokWebStream(t *testing.T) {
	rt := &recorder{respond: func(r *http.Request) *http.Response {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(grokSampleNDJSON))}
	}}
	grokWithRecorder(t, rt)
	e := NewHTTPExecutorWithClient(&http.Client{Transport: rt})
	body := `{"model":"grok-3-mini","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	resp, err := e.Execute(context.Background(), port.UpstreamCall{
		Provider: grokTestProvider(), Model: "grok-3-mini", Secret: "sso=abc", Stream: true, Body: []byte(body),
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	defer resp.Body.Close()
	if resp.ContentType != "text/event-stream" {
		t.Fatalf("content-type %q", resp.ContentType)
	}
	b, _ := io.ReadAll(resp.Body)
	s := string(b)
	if !strings.Contains(s, `"content":"Hello "`) || !strings.Contains(s, `"content":"world"`) {
		t.Fatalf("sse %s", s)
	}
	if !strings.Contains(s, `"finish_reason":"stop"`) || !strings.HasSuffix(s, "data: [DONE]\n\n") {
		t.Fatalf("sse tail %s", s)
	}
	if !strings.Contains(s, `"model":"grok-3-mini"`) {
		t.Fatalf("model missing %s", s)
	}
}

func TestGrokWebToolCallMarkup(t *testing.T) {
	rt := &recorder{respond: func(r *http.Request) *http.Response {
		line, _ := json.Marshal(map[string]any{
			"result": map[string]any{"response": map[string]any{
				"token": `Hi <tool_call>{"name":"get_weather","arguments":{"city":"Jakarta"}}</tool_call>`,
			}},
		})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(line) + "\n"))}
	}}
	grokWithRecorder(t, rt)
	e := NewHTTPExecutorWithClient(&http.Client{Transport: rt})
	body := `{"model":"grok-4","stream":false,"messages":[{"role":"user","content":"weather?"}],"tools":[{"type":"function","function":{"name":"get_weather","description":"Get weather","parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}}}]}`
	resp, err := e.Execute(context.Background(), port.UpstreamCall{
		Provider: grokTestProvider(), Model: "grok-4", Secret: "sso=abc", Body: []byte(body),
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("json: %v (%s)", err, b)
	}
	choice := out["choices"].([]any)[0].(map[string]any)
	if choice["finish_reason"] != "tool_calls" {
		t.Fatalf("finish %v (%s)", choice["finish_reason"], b)
	}
	msg := choice["message"].(map[string]any)
	if msg["content"] != "Hi" {
		t.Fatalf("content %q", msg["content"])
	}
	calls := msg["tool_calls"].([]any)
	call := calls[0].(map[string]any)
	fn := call["function"].(map[string]any)
	if fn["name"] != "get_weather" || !strings.Contains(fn["arguments"].(string), `"city":"Jakarta"`) {
		t.Fatalf("call %v", call)
	}
}

func TestGrokWebImageGallery(t *testing.T) {
	card, _ := json.Marshal(map[string]any{
		"image_chunk": map[string]any{"progress": 100, "imageUrl": "img/1.png", "mimeType": "image/png"},
	})
	outer, _ := json.Marshal(map[string]any{
		"result": map[string]any{"response": map[string]any{
			"cardAttachment": map[string]any{"jsonData": string(card)},
		}},
	})
	rt := &recorder{respond: func(r *http.Request) *http.Response {
		switch {
		case r.URL.Host == "grok.com":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(outer) + "\n"))}
		case r.URL.Host == "assets.grok.com" && r.URL.Path == "/img/1.png":
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"image/png"}},
				Body: io.NopCloser(strings.NewReader("imgbytes"))}
		}
		return jsonResp(200, `{}`)
	}}
	grokWithRecorder(t, rt)
	p := mediaProvider("grok-web", catalog.MediaImage, catalog.MediaConfig{BaseURL: grokChatAPI})
	call := port.UpstreamCall{Provider: p, Media: catalog.MediaImage, Secret: "sso=abc; cf_clearance=cf",
		Body: []byte(`{"prompt":"a cat","size":"1024x1024","n":1}`), ContentType: "application/json"}
	st, v := runMedia(t, rt, call)
	if st != 200 {
		t.Fatalf("status %d: %v", st, v)
	}
	data := v["data"].([]any)
	first := data[0].(map[string]any)
	if first["mime_type"] != "image/png" || first["b64_json"] != base64.StdEncoding.EncodeToString([]byte("imgbytes")) {
		t.Fatalf("result %v", first)
	}
	if len(rt.reqs) != 2 || rt.reqs[1].URL.String() != "https://assets.grok.com/img/1.png" {
		t.Fatalf("requests %v", rt.reqs)
	}
	var sent map[string]any
	_ = json.Unmarshal([]byte(rt.bodies[0]), &sent)
	if sent["enableImageGeneration"] != true || sent["message"] != "Generate an image (1024x1024): a cat" {
		t.Fatalf("payload %v", sent)
	}
}

func TestGrokWebVideoMedia(t *testing.T) {
	outer, _ := json.Marshal(map[string]any{"result": map[string]any{"response": map[string]any{
		"videoUrl": "v/clip.mp4",
	}}})
	rt := &recorder{respond: func(r *http.Request) *http.Response {
		switch {
		case r.URL.Host == "grok.com":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(outer) + "\n"))}
		case r.URL.Host == "assets.grok.com" && r.URL.Path == "/v/clip.mp4":
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"video/mp4"}},
				Body: io.NopCloser(strings.NewReader("mp4data"))}
		}
		return jsonResp(200, `{}`)
	}}
	grokWithRecorder(t, rt)
	p := mediaProvider("grok-web", catalog.MediaVideo, catalog.MediaConfig{BaseURL: grokChatAPI})
	call := port.UpstreamCall{Provider: p, Media: catalog.MediaVideo, Action: "generations", Model: "grok-video",
		Secret: "sso=abc", Body: []byte(`{"prompt":"a flying car","seconds":6,"size":"16:9"}`), ContentType: "application/json"}
	st, v := runMedia(t, rt, call)
	if st != 200 {
		t.Fatalf("status %d: %v", st, v)
	}
	wantURL := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString([]byte("mp4data"))
	video := v["video"].(map[string]any)
	if v["status"] != "completed" || video["url"] != wantURL {
		t.Fatalf("result %v", v)
	}
	var sent map[string]any
	_ = json.Unmarshal([]byte(rt.bodies[0]), &sent)
	gen := sent["mediaGenInput"].(map[string]any)["textToVideo"].(map[string]any)
	if sent["modelName"] != "imagine-video-gen" || gen["aspectRatio"] != "16:9" || gen["duration"].(float64) != 6 {
		t.Fatalf("payload %v", sent)
	}
}

func TestGrokFindVideoUrl(t *testing.T) {
	nested, _ := json.Marshal(map[string]any{"result": map[string]any{"response": map[string]any{
		"media": map[string]any{"videoUrl": "https://assets.grok.com/v/clip.mp4?x=1"},
	}}})
	other, _ := json.Marshal(map[string]any{"result": map[string]any{"response": map[string]any{
		"videoUrl": "https://assets.grok.com/v/final.mp4",
	}}})
	text := "partial\n" + string(nested) + "\n{broken\n" + string(other) + "\n"
	if got := findGrokVideoUrl(text); got != "https://assets.grok.com/v/final.mp4" {
		t.Fatalf("url %q", got)
	}
}
