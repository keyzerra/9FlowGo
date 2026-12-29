package http_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	catalogadapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// multiUpstream is an OpenAI-compatible fake that understands router prompts,
// judge prompts, embeddings and transcriptions, and records every request.
type multiUpstream struct {
	*httptest.Server
	mu     sync.Mutex
	bodies map[string][]map[string]any // by model
	paths  []string
	failOn string // model that always answers 500
}

func newMultiUpstream(t *testing.T) *multiUpstream {
	u := &multiUpstream{bodies: map[string][]map[string]any{}}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.paths = append(u.paths, r.URL.Path)
		u.mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/embeddings"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			u.record(body)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"object":"list","model":%q,"data":[{"embedding":[0.1,0.2]}],"usage":{"prompt_tokens":4}}`, body["model"])
			return
		case strings.HasSuffix(r.URL.Path, "/audio/transcriptions"):
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("multipart: %v", err)
			}
			f, _, err := r.FormFile("file")
			if err != nil {
				t.Errorf("file: %v", err)
				return
			}
			data, _ := io.ReadAll(f)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"text":"model=%s file=%s"}`, r.FormValue("model"), data)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		u.record(body)
		model, _ := body["model"].(string)
		if model == u.failOn {
			w.WriteHeader(500)
			io.WriteString(w, `{"error":{"message":"boom"}}`)
			return
		}
		reply := "pong:" + model
		msgs, _ := body["messages"].([]any)
		all, _ := json.Marshal(msgs)
		switch {
		case strings.Contains(string(all), "JUDGE in a model-fusion panel"):
			reply = fmt.Sprintf("fused(%d sources)", strings.Count(string(all), "[Source "))
		}
		if body["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": reply}, "finish_reason": "stop"}}})
			io.WriteString(w, "data: "+string(b)+"\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-x", "object": "chat.completion", "model": model,
			"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": reply}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 5, "completion_tokens": 1},
		})
	}))
	t.Cleanup(u.Close)
	return u
}

func (u *multiUpstream) record(body map[string]any) {
	u.mu.Lock()
	defer u.mu.Unlock()
	m, _ := body["model"].(string)
	u.bodies[m] = append(u.bodies[m], body)
}

func (u *multiUpstream) count(model string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.bodies[model])
}

func (h *harness) simpleSetup(upstreamURL string) string {
	h.mustAdmin("POST", "/api/provider-nodes", map[string]any{"prefix": "up", "apiType": "openai", "baseUrl": upstreamURL + "/v1"}, 201)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "up", "apiKey": "good"}, 201)
	return h.mustAdmin("POST", "/api/keys", map[string]any{"name": "cli"}, 201)["key"].(string)
}

func (h *harness) chat(key, model, text string, headers map[string]string) (*http.Response, []byte) {
	h.t.Helper()
	b, _ := json.Marshal(map[string]any{"model": model, "messages": []any{map[string]any{"role": "user", "content": text}}})
	req, _ := http.NewRequest("POST", h.srv.URL+"/v1/chat/completions", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+key)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp, out
}

func TestFusionCombo(t *testing.T) {
	up := newMultiUpstream(t)
	up.failOn = "c"
	h := newHarness(t)
	key := h.simpleSetup(up.URL)
	h.mustAdmin("POST", "/api/combos", map[string]any{"name": "fuse", "strategy": "fusion",
		"models": []string{"up/a", "up/b", "up/c"}, "config": map[string]any{"judgeModel": "up/judge", "stragglerGraceMs": 2000}}, 201)

	body := map[string]any{"model": "fuse", "stream": true,
		"tools":    []any{map[string]any{"type": "function", "function": map[string]any{"name": "f", "parameters": map[string]any{"type": "object"}}}},
		"messages": []any{map[string]any{"role": "user", "content": "explain"}}}
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", h.srv.URL+"/v1/chat/completions", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(out), "fused(2 sources)") {
		t.Fatalf("%d %s", resp.StatusCode, out)
	}
	for _, m := range []string{"a", "b"} {
		pb := up.bodies[m][0]
		if pb["stream"] != false || pb["tools"] != nil {
			t.Fatalf("panel request for %s must be non-streaming without tools: %v", m, pb)
		}
	}
	jb := up.bodies["judge"][0]
	if jb["stream"] != true {
		t.Fatal("judge must stream like the client")
	}
	if js, _ := json.Marshal(jb); strings.Contains(string(js), "up/a") || strings.Contains(string(js), "pong:") == false {
		t.Fatalf("judge prompt must contain the anonymized answers: %s", js)
	}
}

func TestComboCycleIsRejected(t *testing.T) {
	up := newMultiUpstream(t)
	h := newHarness(t)
	key := h.simpleSetup(up.URL)
	h.mustAdmin("POST", "/api/combos", map[string]any{"name": "ca", "models": []string{"cb"}}, 201)
	h.mustAdmin("POST", "/api/combos", map[string]any{"name": "cb", "models": []string{"ca"}}, 201)
	resp, b := h.chat(key, "ca", "x", nil)
	if resp.StatusCode != 400 || !strings.Contains(string(b), "No reachable combo members") {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
}

func TestResponsesClient(t *testing.T) {
	up := newMultiUpstream(t)
	h := newHarness(t)
	key := h.simpleSetup(up.URL)

	resp, b := h.do("POST", "/v1/responses", key, map[string]any{"model": "up/m", "input": "hi", "instructions": "be brief"})
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"object":"response"`) || !strings.Contains(string(b), "pong:m") {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	msgs := up.bodies["m"][0]["messages"].([]any)
	if len(msgs) != 2 || msgs[0].(map[string]any)["role"] != "system" {
		t.Fatalf("upstream got %v", msgs)
	}

	_, b = h.do("POST", "/v1/responses", key, map[string]any{"model": "up/m", "input": "hi", "stream": true})
	for _, want := range []string{"event: response.created", "event: response.output_text.delta", "event: response.completed"} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("missing %s in %s", want, b)
		}
	}
}

func TestGeminiClient(t *testing.T) {
	up := newMultiUpstream(t)
	h := newHarness(t)
	key := h.simpleSetup(up.URL)
	body := map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "hi"}}}}}

	// Gemini SDKs send the key as ?key=.
	resp, b := h.do("POST", "/v1beta/models/up/gm:generateContent?key="+key, "", body)
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"candidates"`) || !strings.Contains(string(b), "pong:gm") {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	resp, b = h.do("POST", "/v1beta/models/up/gm:streamGenerateContent?alt=sse", key, body)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "pong:gm") || strings.Contains(string(b), "[DONE]") {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	resp, b = h.do("POST", "/v1beta/models/up/gm:generateContent", "", body)
	if resp.StatusCode != 401 || !strings.Contains(string(b), "UNAUTHENTICATED") {
		t.Fatalf("gemini-shaped error expected: %d %s", resp.StatusCode, b)
	}
}

func TestMediaEndpoints(t *testing.T) {
	up := newMultiUpstream(t)
	h := newHarness(t)
	key := h.simpleSetup(up.URL)

	resp, b := h.do("POST", "/v1/embeddings", key, map[string]any{"model": "up/emb", "input": "x"})
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"model":"emb"`) {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("model", "up/whisper")
	fw, _ := mw.CreateFormFile("file", "a.wav")
	fw.Write([]byte("AUDIO"))
	mw.Close()
	req, _ := http.NewRequest("POST", h.srv.URL+"/v1/audio/transcriptions", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+key)
	r2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	tb, _ := io.ReadAll(r2.Body)
	r2.Body.Close()
	if r2.StatusCode != 200 || !strings.Contains(string(tb), "model=whisper file=AUDIO") {
		t.Fatalf("%d %s", r2.StatusCode, tb)
	}

	resp, b = h.do("POST", "/v1/messages/count_tokens", key, map[string]any{"model": "up/m",
		"messages": []any{map[string]any{"role": "user", "content": strings.Repeat("abcd", 100)}}})
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"input_tokens":10`) {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
}

// ---- OAuth ----

type fakeOAuth struct {
	*httptest.Server
	refreshes atomic.Int32
	slowDown  bool
}

func newFakeOAuth(t *testing.T) *fakeOAuth {
	f := &fakeOAuth{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("client_id") != "cid" {
			w.WriteHeader(401)
			io.WriteString(w, `{"error":"invalid_client"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/device":
			io.WriteString(w, `{"device_code":"dc","user_code":"ABCD-EFGH","verification_uri":"https://example.test/activate","expires_in":600,"interval":5}`)
		case "/token":
			switch r.Form.Get("grant_type") {
			case "urn:ietf:params:oauth:grant-type:device_code":
				if f.slowDown {
					io.WriteString(w, `{"error":"slow_down"}`)
					return
				}
				io.WriteString(w, `{"access_token":"access-1","refresh_token":"r1","expires_in":3600}`)
			case "authorization_code":
				if r.Form.Get("code") != "the-code" || r.Form.Get("code_verifier") == "" {
					w.WriteHeader(400)
					io.WriteString(w, `{"error":"invalid_grant"}`)
					return
				}
				io.WriteString(w, `{"access_token":"access-1","refresh_token":"r1","expires_in":3600}`)
			case "refresh_token":
				f.refreshes.Add(1)
				io.WriteString(w, `{"access_token":"access-2","expires_in":3600}`)
			}
		}
	}))
	t.Cleanup(f.Close)
	return f
}

// tokenUpstream accepts only Bearer access-2.
func tokenUpstream(t *testing.T, calls *atomic.Int32) *httptest.Server {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer access-2" {
			w.WriteHeader(401)
			io.WriteString(w, `{"error":{"message":"token expired"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"authorized"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(s.Close)
	return s
}

func oauthHarness(t *testing.T, oa *fakeOAuth, upstreamURL string) *harness {
	cat := catalogadapter.NewStatic([]catalog.Provider{{
		ID: "oa", Name: "OAuth test", Format: shared.FormatOpenAI, BaseURL: upstreamURL + "/v1/chat/completions",
		Auth: catalog.AuthBearer,
		OAuth: &catalog.OAuthConfig{ClientID: "cid", TokenURL: oa.URL + "/token", DeviceCodeURL: oa.URL + "/device",
			AuthorizeURL: "https://auth.example.test/authorize", UsePKCE: true, Scopes: []string{"a", "b"}},
	}})
	return newHarnessWith(t, cat)
}

func TestOAuthDeviceFlowAndRefreshOn401(t *testing.T) {
	oa := newFakeOAuth(t)
	var calls atomic.Int32
	up := tokenUpstream(t, &calls)
	h := oauthHarness(t, oa, up.URL)
	h.mustAdmin("PUT", "/api/settings", map[string]any{"requireApiKey": false}, 200)

	d := h.mustAdmin("POST", "/api/oauth/oa/device", map[string]any{"name": "me"}, 200)
	if d["userCode"] != "ABCD-EFGH" || d["flowId"] == "" {
		t.Fatalf("device start: %v", d)
	}
	if strings.Contains(fmt.Sprint(d), "dc") && d["deviceCode"] != nil {
		t.Fatal("the device_code must stay server-side")
	}
	p := h.mustAdmin("POST", "/api/oauth/device/"+d["flowId"].(string)+"/poll", nil, 200)
	if p["status"] != "complete" || p["connection"].(map[string]any)["authType"] != "oauth" {
		t.Fatalf("poll: %v", p)
	}
	// The flow is single-use.
	h.mustAdmin("POST", "/api/oauth/device/"+d["flowId"].(string)+"/poll", nil, 404)

	// access-1 is rejected upstream → refresh once → retry with access-2.
	resp, b := h.chat("", "oa/m", "hi", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "authorized") {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	if oa.refreshes.Load() != 1 || calls.Load() != 2 {
		t.Fatalf("refreshes=%d upstream calls=%d", oa.refreshes.Load(), calls.Load())
	}
	// The refreshed token was persisted: no further refresh.
	h.chat("", "oa/m", "hi", nil)
	if oa.refreshes.Load() != 1 || calls.Load() != 3 {
		t.Fatalf("refreshed token not persisted: refreshes=%d calls=%d", oa.refreshes.Load(), calls.Load())
	}
}

func TestOAuthCompatPollTellsTheBrowserToSlowDown(t *testing.T) {
	oa := newFakeOAuth(t)
	oa.slowDown = true
	h := oauthHarness(t, oa, "http://127.0.0.1")

	d := h.mustAdmin("GET", "/api/oauth/oa/device-code", nil, 200)
	p := h.mustAdmin("POST", "/api/oauth/oa/poll", map[string]any{"deviceCode": d["device_code"]}, 200)
	if p["pending"] != true || p["interval"] != float64(10) {
		t.Fatalf("pending poll must carry the new interval: %v", p)
	}
}

func TestOAuthCodeFlowWithPKCE(t *testing.T) {
	oa := newFakeOAuth(t)
	var calls atomic.Int32
	up := tokenUpstream(t, &calls)
	h := oauthHarness(t, oa, up.URL)

	v := h.mustAdmin("POST", "/api/oauth/oa/authorize", map[string]any{"name": "web"}, 200)
	authURL := v["authUrl"].(string)
	for _, want := range []string{"code_challenge_method=S256", "client_id=cid", "scope=a+b", "redirect_uri=http%3A%2F%2F127.0.0.1"} {
		if !strings.Contains(authURL, want) {
			t.Fatalf("auth url missing %s: %s", want, authURL)
		}
	}
	state := authURL[strings.Index(authURL, "state=")+6:]
	if i := strings.Index(state, "&"); i >= 0 {
		state = state[:i]
	}

	// Wrong state: rejected, nothing created.
	resp, _ := h.do("GET", "/oauth/callback?state=forged&code=the-code", "", nil)
	if resp.StatusCode != 400 {
		t.Fatalf("forged state: %d", resp.StatusCode)
	}
	resp, body := h.do("GET", "/oauth/callback?state="+state+"&code=the-code", "", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(body), "Connected") {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	// Replaying the same state fails (single use).
	if resp, _ := h.do("GET", "/oauth/callback?state="+state+"&code=the-code", "", nil); resp.StatusCode != 400 {
		t.Fatalf("replay: %d", resp.StatusCode)
	}
	// Reflected error text is escaped.
	_, body = h.do("GET", "/oauth/callback?error=%3Cscript%3E", "", nil)
	if strings.Contains(string(body), "<script>") {
		t.Fatal("callback page must escape provider errors")
	}
}

func TestConnectionOptionsValidatedAndMasked(t *testing.T) {
	h := newHarness(t)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "bedrock", "apiKey": "secret",
		"options": map[string]any{"nope": "x"}}, 400)
	c := h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "bedrock", "apiKey": "secret",
		"options": map[string]any{"region": "eu-west-1", "accessKeyId": "AKIAEXAMPLE1234", "sessionToken": "very-secret-session-token"}}, 201)
	opts := c["options"].(map[string]any)
	if opts["region"] != "eu-west-1" || strings.Contains(fmt.Sprint(opts), "very-secret") || strings.Contains(fmt.Sprint(opts), "AKIAEXAMPLE1234") {
		t.Fatalf("options: %v", opts)
	}
}
