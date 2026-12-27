package upstream

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// The golden file holds envelopes built by 9router's own translator and
// AntigravityExecutor.transformRequest.
func TestAntigravityTransformMatchesJS(t *testing.T) {
	b, err := os.ReadFile("testdata/antigravity_transform.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Src, Model string
		Body, Want map[string]any
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	e := NewHTTPExecutor(time.Second)
	e.now = func() time.Time { return time.UnixMilli(1700000000000) }
	for i, c := range cases {
		client := tsMap(deepCopyV(c.Body))
		body, err := translator.Translator{}.TranslateRequest(shared.Format(c.Src), shared.FormatAntigravity, c.Model, c.Body, true)
		if err != nil {
			t.Fatal(err)
		}
		call := port.UpstreamCall{Provider: catalog.Provider{ID: "antigravity"}, Model: c.Model, ConnectionID: "c",
			ClientHeaders: map[string]string{"x-session-id": "sess-1"}, ClientBody: client}
		if req := tsMap(body["request"]); isEmptyJS(req["sessionId"]) {
			req["sessionId"] = ToNumericSessionID(ResolveSessionID(call.ClientHeaders, client, "c", "", "antigravity"))
		}
		raw, _ := json.Marshal(e.transformAntigravity(call, agThinkingSuffix.ReplaceAllString(c.Model, ""), "proj-1", body))
		var got map[string]any
		_ = json.Unmarshal(raw, &got)
		if !reflect.DeepEqual(got, c.Want) {
			want, _ := json.Marshal(c.Want)
			t.Errorf("case %d %s/%s\n got %s\nwant %s", i, c.Src, c.Model, raw, want)
		}
	}
}

const (
	agOK     = "data: {\"response\":{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hi\"}]},\"finishReason\":\"STOP\"}]}}\n\n"
	agBare   = `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"Resource has been exhausted (e.g. check quota)."}}`
	agBody   = `{"request":{"contents":[{"role":"user","parts":[{"text":"q"}]}],"systemInstruction":{"parts":[{"text":"SYS"}]}}}`
	agSecret = "tok"
)

func agServer(t *testing.T, h func(n int, body string, w http.ResponseWriter)) (*HTTPExecutor, port.UpstreamCall, *int) {
	t.Helper()
	agGuard.refusals, agGuard.strikes = map[string]refusal{}, map[string]strike{}
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		b, _ := io.ReadAll(r.Body)
		if r.Header.Get("Authorization") != "Bearer "+agSecret || !strings.HasPrefix(r.Header.Get("User-Agent"), "antigravity/hub/") {
			t.Errorf("headers %v", r.Header)
		}
		h(n, r.URL.RequestURI()+" "+string(b), w)
	}))
	t.Cleanup(srv.Close)
	return NewHTTPExecutor(5 * time.Second), port.UpstreamCall{
		Provider: catalog.Provider{ID: "antigravity", BaseURL: srv.URL, Format: shared.FormatAntigravity, Executor: catalog.ExecutorAntigravity,
			Headers: map[string]string{"User-Agent": antigravityIDEUserAgent}},
		Model: "gemini-3.1-pro-low(low)", ConnectionID: "c1", Secret: agSecret, Stream: true, Body: []byte(agBody),
		ClientHeaders: map[string]string{"x-session-id": "s"},
		Options:       map[string]string{"projectId": "proj-1"}}, &n
}

func agDo(t *testing.T, e *HTTPExecutor, call port.UpstreamCall) (*port.UpstreamResponse, string) {
	t.Helper()
	resp, err := e.Execute(context.Background(), call)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func TestAntigravityRefusedPromptMovesSystemThenReplays(t *testing.T) {
	var bodies []string
	refuseAll := false
	e, call, n := agServer(t, func(i int, body string, w http.ResponseWriter) {
		bodies = append(bodies, body)
		if i == 1 || refuseAll {
			w.WriteHeader(429)
			io.WriteString(w, agBare)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, agOK)
	})
	resp, out := agDo(t, e, call)
	if resp.Status != 200 || out != agOK || *n != 2 {
		t.Fatalf("status %d calls %d body %q", resp.Status, *n, out)
	}
	if !strings.HasPrefix(bodies[0], "/v1internal:streamGenerateContent?alt=sse ") || !strings.Contains(bodies[1], `"parts":[{"text":"SYS"},{"text":"q"}]`) {
		t.Fatalf("bodies %v", bodies)
	}

	refuseAll = true
	call.Body = []byte(strings.Replace(agBody, `"q"`, `"q2"`, 1))
	if resp, out = agDo(t, e, call); resp.Status != 400 || !strings.Contains(out, "not your quota") || *n != 4 {
		t.Fatalf("status %d calls %d body %s", resp.Status, *n, out)
	}
	if resp, out = agDo(t, e, call); resp.Status != 400 || !strings.Contains(out, "not resending") || *n != 4 {
		t.Fatalf("replay: status %d calls %d body %s", resp.Status, *n, out)
	}
}

func TestAntigravityQuotaAndStrikes(t *testing.T) {
	e, call, n := agServer(t, func(_ int, _ string, w http.ResponseWriter) {
		w.WriteHeader(429)
		io.WriteString(w, `{"error":{"status":"RESOURCE_EXHAUSTED","message":"Quota will reset after 1h2m3s","details":[{"retryDelay":"90s"}]}}`)
	})
	for i := 1; i <= 3; i++ {
		resp, _ := agDo(t, e, call)
		wait := time.Until(resp.ResetsAt)
		if *n != i || resp.Status != 429 { // a long reset is never retried
			t.Fatalf("status %d calls %d", resp.Status, *n)
		}
		if long := wait > 14*time.Minute; wait < 80*time.Second || long != (i == 3) {
			t.Fatalf("attempt %d resets in %v", i, wait)
		}
	}
}

func TestAntigravityRetryDelay(t *testing.T) {
	now := time.Unix(1700000000, 0)
	for _, c := range []struct {
		status  int
		header  string
		body    string
		attempt int
		want    time.Duration
		ok      bool
	}{
		{429, "3", "", 1, 3 * time.Second, true},
		{429, "11", "", 1, 11 * time.Second, false},
		{429, "", "", 1, 2 * time.Second, true},
		{429, "", "", 5, 10 * time.Second, true},
		{503, "", "", 5, 15 * time.Second, true},
		{503, "", "reset after 5s", 1, 5 * time.Second, true},
		{400, "", "model at capacity", 1, 2 * time.Second, true},
		{400, "", "bad field", 1, 0, false},
		{429, "", agBare, 1, 0, false},
	} {
		h := http.Header{}
		if c.header != "" {
			h.Set("Retry-After", c.header)
		}
		if d, ok := antigravityRetryDelay(c.status, h, []byte(c.body), c.attempt, now); d != c.want || ok != c.ok {
			t.Errorf("%+v: got %v %v", c, d, ok)
		}
	}
}

func TestAntigravityStreamReadiness(t *testing.T) {
	t.Setenv("ANTIGRAVITY_STREAM_READINESS_TIMEOUT_MS", "50")
	release := make(chan struct{})
	var stall atomic.Bool // read by the server
	stall.Store(true)
	e, call, _ := agServer(t, func(_ int, _ string, w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		if stall.Load() {
			<-release
		}
	})
	defer close(release)
	if resp, _ := agDo(t, e, call); resp.Status != 504 {
		t.Fatalf("stalled stream: %d", resp.Status)
	}
	stall.Store(false)
	if resp, _ := agDo(t, e, call); resp.Status != 502 {
		t.Fatalf("empty stream: %d", resp.Status)
	}
}

func TestAntigravityMissingProjectIsNotSent(t *testing.T) {
	e, call, n := agServer(t, func(int, string, http.ResponseWriter) {})
	call.Options, call.ConnectionID = nil, ""
	if resp, out := agDo(t, e, call); resp.Status != 422 || *n != 0 || !strings.Contains(out, "projectId") {
		t.Fatalf("status %d calls %d", resp.Status, *n)
	}
}

func TestAntigravityImage(t *testing.T) {
	var sent string
	e, call, _ := agServer(t, func(_ int, body string, w http.ResponseWriter) {
		sent = body
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"response":{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"QUJD"}}]}}]}}`)
	})
	call.Media, call.Stream, call.Model = catalog.MediaImage, false, "gemini-3.1-flash-image"
	call.Body = []byte(`{"prompt":"cat","size":"1792x1024","negative_prompt":"dog","image":"data:image/png;base64,AAAA"}`)
	resp, out := agDo(t, e, call)
	if resp.Status != 200 || !strings.Contains(out, `"b64_json":"QUJD"`) {
		t.Fatalf("%d %s", resp.Status, out)
	}
	for _, want := range []string{"/v1internal:generateContent ", `"aspectRatio":"16:9"`, `"model":"gemini-3.1-flash-image"`, `Negative prompt: dog`,
		`"inlineData":{"data":"AAAA","mimeType":"image/png"}`, `"requestType":"image_gen"`} {
		if !strings.Contains(sent, want) {
			t.Errorf("missing %s in %s", want, sent)
		}
	}
}

func TestCompleteImportedToolHistory(t *testing.T) {
	body := map[string]any{"request": map[string]any{"contents": []any{
		map[string]any{"role": "model", "parts": []any{map[string]any{"functionCall": map[string]any{"name": "f", "id": "1"}}}},
		map[string]any{"role": "user", "parts": []any{map[string]any{"functionResponse": map[string]any{"name": "f", "id": "1"}}}},
	}}}
	scope := ReasoningScope(ThinkingScopeInput{Provider: "antigravity", Model: "gemini-pro-agent", ConnectionID: "c", TargetFormat: shared.FormatAntigravity})
	CompleteImportedToolHistory(body, scope)
	b, _ := json.Marshal(body)
	if !strings.Contains(string(b), `"thoughtSignature":"skip_thought_signature_validator"`) {
		t.Fatal(string(b))
	}
}

func TestCaptureGeminiFirstPart(t *testing.T) { // an empty part list used to panic
	msg := map[string]any{"parts": []any{}}
	captureGeminiEvent(&ThinkingScope{Gemini: true}, msg, map[string]any{"candidates": []any{map[string]any{
		"content": map[string]any{"parts": []any{map[string]any{"text": "a"}}}}}}, false)
	if len(tsSlice(msg["parts"])) != 1 {
		t.Fatal(msg)
	}
}
