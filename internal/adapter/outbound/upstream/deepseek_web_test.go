package upstream

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func resetDeepSeekWebCaches(t *testing.T) {
	t.Helper()
	clear := func() {
		dsCacheMu.Lock()
		dsTokenCache = map[string]dsTokenEntry{}
		dsTokenOrder = nil
		dsSessionCache = map[string]dsSessionEntry{}
		dsSessionOrder = nil
		dsCacheMu.Unlock()
	}
	clear()
	t.Cleanup(clear)
}

func deepseekTestProvider() catalog.Provider {
	return catalog.Provider{
		ID: "deepseek-web", Alias: "deepseek-web", Name: "DeepSeek Web", Format: shared.FormatOpenAI,
		BaseURL: dsCompletionURL, Auth: catalog.AuthBearer, Executor: catalog.ExecutorDeepSeekWeb,
	}
}

func deepseekPowChallengeJSON(salt string, expireAt int64) string {
	prefix := salt + "_" + dsNumStr(float64(expireAt)) + "_"
	digest := dsDigestNonce(prefix, 0)
	challenge := map[string]any{
		"algorithm":  dsPowAlgorithm,
		"challenge":  hex.EncodeToString(digest[:]),
		"salt":       salt,
		"signature":  "sig-1",
		"difficulty": 1,
		"expire_at":  expireAt,
	}
	outer := map[string]any{"data": map[string]any{"biz_data": map[string]any{"challenge": challenge}}}
	b, _ := json.Marshal(outer)
	return string(b)
}

func deepseekSSE(events ...string) string {
	var sb strings.Builder
	for _, ev := range events {
		sb.WriteString("data: ")
		sb.WriteString(ev)
		sb.WriteString("\n\n")
	}
	return sb.String()
}

func deepseekSSEContentResp(sse string) *http.Response {
	return &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(sse)),
	}
}

// deepseekBaseResponder wires the standard token/session/PoW chain; completion
// is delegated to the callback.
func deepseekBaseResponder(t *testing.T, rt *recorder, completion func(r *http.Request) *http.Response) func(r *http.Request) *http.Response {
	t.Helper()
	return func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/api/v0/users/current":
			return jsonResp(200, `{"code":0,"data":{"biz_data":{"token":"access-1"}}}`)
		case "/api/v0/chat_session/create":
			return jsonResp(200, `{"code":0,"data":{"biz_data":{"chat_session":{"id":"sess-1"}}}}`)
		case "/api/v0/chat/create_pow_challenge":
			return jsonResp(200, deepseekPowChallengeJSON("testsalt", 1700000000))
		case "/api/v0/chat/completion":
			return completion(r)
		case "/api/v0/chat_session/delete":
			return jsonResp(200, `{}`)
		}
		t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
		return jsonResp(500, `{}`)
	}
}

func readExecutorJSON(t *testing.T, resp *port.UpstreamResponse) map[string]any {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("json: %v (%s)", err, b)
	}
	return out
}

func errorMessageOf(t *testing.T, out map[string]any) string {
	t.Helper()
	e, _ := out["error"].(map[string]any)
	msg, _ := e["message"].(string)
	return msg
}

func TestDeepSeekPowDigestVectors(t *testing.T) {
	d0 := dsDigestNonce("testsalt_1700000000_", 0)
	if got := hex.EncodeToString(d0[:]); got != "b1f454f08e385082024f1ee8155c11dd1bb9eb772c8102904d7d4e462d0b77ed" {
		t.Fatalf("digest0 %s", got)
	}
	d7 := dsDigestNonce("saltX_2000000000_", 7)
	if got := hex.EncodeToString(d7[:]); got != "99f3e92fe5a78113fea2567738a052f99b71d19a02af558003a5c504d704906e" {
		t.Fatalf("digest7 %s", got)
	}
	if n := dsFindDeepSeekPowNonce("testsalt_1700000000_", hex.EncodeToString(d0[:]), 1); n != 0 {
		t.Fatalf("nonce0 %d", n)
	}
	if n := dsFindDeepSeekPowNonce("saltX_2000000000_", hex.EncodeToString(d7[:]), 100); n != 7 {
		t.Fatalf("nonce7 %d", n)
	}
	validated, err := dsValidatePowChallenge(dsPowAlgorithm, strings.ToUpper(hex.EncodeToString(d0[:])), "testsalt", 1, 1700000000)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	if validated.challenge != strings.ToLower(hex.EncodeToString(d0[:])) || validated.prefix != "testsalt_1700000000_" {
		t.Fatalf("validated %+v", validated)
	}
}

func TestDeepSeekWebMessagesToPrompt(t *testing.T) {
	messages := []any{
		map[string]any{"role": "system", "content": "sys A"},
		map[string]any{"role": "system", "content": []any{
			map[string]any{"type": "text", "text": "sys B"},
			map[string]any{"type": "image", "text": "ignore"},
		}},
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "look"},
			map[string]any{"type": "text", "text": "![img](u)"},
		}},
		map[string]any{"role": "assistant", "content": "calling", "tool_calls": []any{
			map[string]any{"id": "c1", "function": map[string]any{"name": "get_weather"}},
		}},
		map[string]any{"role": "tool", "tool_call_id": "c1", "content": "sunny"},
	}
	got := dsMessagesToPrompt(messages, 0)
	want := "sys A\n\nsys B\n\nUser: look\n\n\nAssistant: calling\n\nTool result (get_weather) sunny"
	if got != want {
		t.Fatalf("prompt:\n%q\nwant\n%q", got, want)
	}
	// Single-turn keeps system + last user message, stripping image markdown.
	single := dsMessagesToPrompt([]any{
		map[string]any{"role": "system", "content": "sys"},
		map[string]any{"role": "user", "content": "hello ![x](y)"},
	}, 0)
	if single != "sys\n\nhello " {
		t.Fatalf("single %q", single)
	}
	// Explicit historyWindow limits the transcript.
	got = dsMessagesToPrompt([]any{
		map[string]any{"role": "user", "content": "u1"},
		map[string]any{"role": "assistant", "content": "a1"},
		map[string]any{"role": "user", "content": "u2"},
	}, 2)
	if got != "Assistant: a1\n\nUser: u2" {
		t.Fatalf("window %q", got)
	}
}

func TestDeepSeekResolveModelOptions(t *testing.T) {
	cases := []struct {
		model    string
		body     string
		wantType string
		think    bool
		search   bool
	}{
		{"deepseek-v4-pro", `{}`, "expert", false, false},
		{"deepseek-v4-flash-think", `{}`, "default", true, false},
		{"DeepSeek-R1-Search", `{}`, "default", true, true},
		{"deepseek-chat", `{"reasoning_effort":"high","web_search":true}`, "default", true, true},
	}
	for _, tc := range cases {
		var body map[string]any
		_ = json.Unmarshal([]byte(tc.body), &body)
		mt, th, se := dsResolveModelOptions(tc.model, body)
		if mt != tc.wantType || th != tc.think || se != tc.search {
			t.Fatalf("%s => %s %v %v", tc.model, mt, th, se)
		}
	}
}

func TestDeepSeekWebNonStream(t *testing.T) {
	resetDeepSeekWebCaches(t)
	sse := deepseekSSE(
		`{"p":"response/fragments","v":[{"type":"THINK","content":"plan "}]}`,
		`{"p":"response/fragments","v":[{"type":"ANSWER","content":"Hello "}]}`,
		`{"v":"world"}`,
		`{"p":"response/status","v":"FINISHED"}`,
	)
	rt := &recorder{}
	rt.respond = deepseekBaseResponder(t, rt, func(r *http.Request) *http.Response {
		return deepseekSSEContentResp(sse)
	})
	e := NewHTTPExecutorWithClient(&http.Client{Transport: rt})
	body := `{"model":"deepseek-v4-pro-think","stream":false,"messages":[{"role":"user","content":"hi there"}],"ref_file_ids":["f1"]}`
	resp, err := e.Execute(context.Background(), port.UpstreamCall{
		Provider: deepseekTestProvider(), Model: "deepseek-v4-pro-think", Secret: "user-tok-1",
		Options: map[string]string{}, Body: []byte(body),
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if resp.Status != 200 {
		t.Fatalf("status %d", resp.Status)
	}
	out := readExecutorJSON(t, resp)
	choice := out["choices"].([]any)[0].(map[string]any)
	msg := choice["message"].(map[string]any)
	if choice["finish_reason"] != "stop" || msg["content"] != "Hello world" || msg["reasoning_content"] != "plan " {
		t.Fatalf("out %v", out)
	}
	if out["model"] != "deepseek-v4-pro-think" {
		t.Fatalf("model %v", out["model"])
	}

	if len(rt.reqs) < 5 {
		t.Fatalf("requests %d", len(rt.reqs))
	}
	byPath := map[string]*http.Request{}
	bodies := map[string]string{}
	for i, r := range rt.reqs {
		byPath[r.URL.Path] = r
		bodies[r.URL.Path] = rt.bodies[i]
	}
	u := byPath["/api/v0/users/current"]
	if u == nil || u.Header.Get("Authorization") != "Bearer user-tok-1" || u.Header.Get("X-Client-Version") != "2.0.0" {
		t.Fatalf("users request %+v", u)
	}
	cs := byPath["/api/v0/chat_session/create"]
	if cs == nil || cs.Header.Get("Authorization") != "Bearer access-1" || !strings.Contains(cs.Header.Get("Cookie"), "HWWAFSESID=") {
		t.Fatalf("session req %+v", cs)
	}
	comp := byPath["/api/v0/chat/completion"]
	if comp == nil || comp.Header.Get("Authorization") != "Bearer access-1" || comp.Header.Get("X-Client-Timezone-Offset") == "" {
		t.Fatalf("completion req %+v", comp)
	}
	powRaw, err := base64.StdEncoding.DecodeString(comp.Header.Get("X-Ds-Pow-Response"))
	if err != nil {
		t.Fatalf("pow header: %v", err)
	}
	var pow map[string]any
	if err := json.Unmarshal(powRaw, &pow); err != nil {
		t.Fatalf("pow json: %v", err)
	}
	if pow["algorithm"] != dsPowAlgorithm || pow["answer"].(float64) != 0 || pow["salt"] != "testsalt" ||
		pow["signature"] != "sig-1" || pow["target_path"] != "/api/v0/chat/completion" {
		t.Fatalf("pow %v", pow)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(bodies["/api/v0/chat/completion"]), &sent); err != nil {
		t.Fatalf("sent: %v", err)
	}
	if sent["chat_session_id"] != "sess-1" || sent["model_type"] != "expert" || sent["prompt"] != "hi there" ||
		sent["thinking_enabled"] != true || sent["search_enabled"] != false || sent["preempt"] != false {
		t.Fatalf("sent body %v", sent)
	}
	refs, _ := sent["ref_file_ids"].([]any)
	if len(refs) != 1 || refs[0] != "f1" {
		t.Fatalf("refs %v", sent["ref_file_ids"])
	}
	if del := byPath["/api/v0/chat_session/delete"]; del == nil || !strings.Contains(bodies["/api/v0/chat_session/delete"], `"chat_session_id":"sess-1"`) {
		t.Fatalf("delete %+v %q", del, bodies["/api/v0/chat_session/delete"])
	}
}

func TestDeepSeekWebSearchCitations(t *testing.T) {
	resetDeepSeekWebCaches(t)
	sse := deepseekSSE(
		`{"p":"response/search_results","v":[{"cite_index":2,"title":"Two","url":"https://two"},{"title":"none"},{"cite_index":1,"title":"One","url":"https://one"}]}`,
		`{"v":"Hi [citation:1] [citation:2]"}`,
		`{"p":"response/status","v":"FINISHED"}`,
	)
	rt := &recorder{}
	rt.respond = deepseekBaseResponder(t, rt, func(r *http.Request) *http.Response {
		return deepseekSSEContentResp(sse)
	})
	e := NewHTTPExecutorWithClient(&http.Client{Transport: rt})
	resp, err := e.Execute(context.Background(), port.UpstreamCall{
		Provider: deepseekTestProvider(), Model: "deepseek-v4-pro-search", Secret: "user-tok-search",
		Options: map[string]string{}, Body: []byte(`{"model":"deepseek-v4-pro-search","messages":[{"role":"user","content":"q"}]}`),
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	out := readExecutorJSON(t, resp)
	msg := out["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	want := "Hi [1] [2]\n\n[1]: [One](https://one)\n[2]: [Two](https://two)"
	if msg["content"] != want {
		t.Fatalf("content %q want %q", msg["content"], want)
	}
}

func TestDeepSeekWebStream(t *testing.T) {
	resetDeepSeekWebCaches(t)
	deleteSeen := make(chan struct{}, 1)
	sse := deepseekSSE(
		`{"v":"Hel"}`,
		`{"v":"lo"}`,
		`{"p":"response/status","v":"FINISHED"}`,
	)
	rt := &recorder{}
	base := deepseekBaseResponder(t, rt, func(r *http.Request) *http.Response {
		return deepseekSSEContentResp(sse)
	})
	rt.respond = func(r *http.Request) *http.Response {
		if r.URL.Path == "/api/v0/chat_session/delete" {
			select {
			case deleteSeen <- struct{}{}:
			default:
			}
		}
		return base(r)
	}
	e := NewHTTPExecutorWithClient(&http.Client{Transport: rt})
	resp, err := e.Execute(context.Background(), port.UpstreamCall{
		Provider: deepseekTestProvider(), Model: "deepseek-v4-pro", Secret: "user-tok-stream",
		Stream: true, Options: map[string]string{},
		Body: []byte(`{"model":"deepseek-v4-pro","stream":true,"messages":[{"role":"user","content":"hi"}]}`),
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if resp.ContentType != "text/event-stream" || resp.Status != 200 {
		t.Fatalf("resp %d %q", resp.Status, resp.ContentType)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	s := string(b)
	if !strings.Contains(s, `"role":"assistant"`) || !strings.Contains(s, `"content":"Hel"`) || !strings.Contains(s, `"content":"lo"`) {
		t.Fatalf("sse content %s", s)
	}
	if !strings.Contains(s, `"finish_reason":"stop"`) || !strings.HasSuffix(s, "data: [DONE]\n\n") {
		t.Fatalf("sse tail %s", s)
	}
	select {
	case <-deleteSeen:
	case <-time.After(2 * time.Second):
		t.Fatal("session delete not called after stream cleanup")
	}
}

func TestDeepSeekWebMissingToken(t *testing.T) {
	resetDeepSeekWebCaches(t)
	rt := &recorder{}
	e := NewHTTPExecutorWithClient(&http.Client{Transport: rt})
	resp, err := e.Execute(context.Background(), port.UpstreamCall{
		Provider: deepseekTestProvider(), Model: "deepseek-chat", Options: map[string]string{},
		Body: []byte(`{"messages":[{"role":"user","content":"hi"}]}`),
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if resp.Status != 400 || len(rt.reqs) != 0 {
		t.Fatalf("status %d reqs %d", resp.Status, len(rt.reqs))
	}
	out := readExecutorJSON(t, resp)
	if !strings.Contains(errorMessageOf(t, out), "Missing userToken") {
		t.Fatalf("out %v", out)
	}
}

func TestDeepSeekWebTokenInvalid(t *testing.T) {
	resetDeepSeekWebCaches(t)
	rt := &recorder{respond: func(r *http.Request) *http.Response {
		return jsonResp(401, `{}`)
	}}
	e := NewHTTPExecutorWithClient(&http.Client{Transport: rt})
	resp, err := e.Execute(context.Background(), port.UpstreamCall{
		Provider: deepseekTestProvider(), Model: "deepseek-chat", Secret: "bad-token", Options: map[string]string{},
		Body: []byte(`{"messages":[{"role":"user","content":"hi"}]}`),
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	out := readExecutorJSON(t, resp)
	if resp.Status != 502 || errorMessageOf(t, out) != "DeepSeek error: Token invalid or expired — get a new userToken from DeepSeek localStorage" {
		t.Fatalf("status %d out %v", resp.Status, out)
	}
}

func TestDeepSeekWebCompletionErrors(t *testing.T) {
	t.Run("http 401", func(t *testing.T) {
		resetDeepSeekWebCaches(t)
		rt := &recorder{}
		rt.respond = deepseekBaseResponder(t, rt, func(r *http.Request) *http.Response {
			return jsonResp(401, `{}`)
		})
		e := NewHTTPExecutorWithClient(&http.Client{Transport: rt})
		resp, _ := e.Execute(context.Background(), port.UpstreamCall{
			Provider: deepseekTestProvider(), Model: "deepseek-chat", Secret: "user-tok-401", Options: map[string]string{},
			Body: []byte(`{"messages":[{"role":"user","content":"hi"}]}`),
		})
		out := readExecutorJSON(t, resp)
		if resp.Status != 401 || errorMessageOf(t, out) != "DeepSeek token expired — get a fresh userToken from localStorage." {
			t.Fatalf("status %d out %v", resp.Status, out)
		}
	})
	t.Run("json code 40003", func(t *testing.T) {
		resetDeepSeekWebCaches(t)
		rt := &recorder{}
		rt.respond = deepseekBaseResponder(t, rt, func(r *http.Request) *http.Response {
			return jsonResp(200, `{"code":40003,"msg":"bad token"}`)
		})
		e := NewHTTPExecutorWithClient(&http.Client{Transport: rt})
		resp, _ := e.Execute(context.Background(), port.UpstreamCall{
			Provider: deepseekTestProvider(), Model: "deepseek-chat", Secret: "user-tok-40003", Options: map[string]string{},
			Body: []byte(`{"messages":[{"role":"user","content":"hi"}]}`),
		})
		out := readExecutorJSON(t, resp)
		eobj := out["error"].(map[string]any)
		if resp.Status != 401 || eobj["message"] != "DeepSeek error 40003: bad token" || eobj["code"].(float64) != 40003 {
			t.Fatalf("status %d out %v", resp.Status, out)
		}
	})
	t.Run("no FINISHED", func(t *testing.T) {
		resetDeepSeekWebCaches(t)
		rt := &recorder{}
		rt.respond = deepseekBaseResponder(t, rt, func(r *http.Request) *http.Response {
			return deepseekSSEContentResp(deepseekSSE(`{"v":"partial"}`))
		})
		e := NewHTTPExecutorWithClient(&http.Client{Transport: rt})
		resp, _ := e.Execute(context.Background(), port.UpstreamCall{
			Provider: deepseekTestProvider(), Model: "deepseek-chat", Secret: "user-tok-nofin", Options: map[string]string{},
			Body: []byte(`{"messages":[{"role":"user","content":"hi"}]}`),
		})
		out := readExecutorJSON(t, resp)
		msg := errorMessageOf(t, out)
		if resp.Status != 502 || !strings.HasPrefix(msg, "DeepSeek error: DeepSeek web session ended before completion") {
			t.Fatalf("status %d out %v", resp.Status, out)
		}
	})
}

var deepseekNonceInPromptRe = regexp.MustCompile(`"_nonce": "([^"]+)"`)

func TestDeepSeekWebToolsNonStream(t *testing.T) {
	resetDeepSeekWebCaches(t)
	rt := &recorder{}
	var gotPrompt string
	rt.respond = deepseekBaseResponder(t, rt, func(r *http.Request) *http.Response {
		var sent map[string]any
		_ = json.Unmarshal([]byte(rt.bodies[len(rt.bodies)-1]), &sent)
		gotPrompt, _ = sent["prompt"].(string)
		m := deepseekNonceInPromptRe.FindStringSubmatch(gotPrompt)
		if m == nil {
			t.Fatalf("nonce missing in prompt: %s", gotPrompt)
		}
		nonce := m[1]
		call := `<tool>{"name":"get_weather","arguments":{"city":"Jakarta"},"_nonce":"` + nonce + `"}</tool>`
		line, _ := json.Marshal(map[string]any{"v": "Checking. " + call})
		fin, _ := json.Marshal(map[string]any{"p": "response/status", "v": "FINISHED"})
		return deepseekSSEContentResp(deepseekSSE(string(line), string(fin)))
	})
	e := NewHTTPExecutorWithClient(&http.Client{Transport: rt})
	body := `{"model":"deepseek-chat","stream":false,"messages":[{"role":"user","content":"weather in Jakarta?"}],"tools":[{"type":"function","function":{"name":"get_weather","description":"Get weather","parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}}}]}`
	resp, err := e.Execute(context.Background(), port.UpstreamCall{
		Provider: deepseekTestProvider(), Model: "deepseek-chat", Secret: "user-tok-tools", Options: map[string]string{},
		Body: []byte(body),
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	out := readExecutorJSON(t, resp)
	choice := out["choices"].([]any)[0].(map[string]any)
	if choice["finish_reason"] != "tool_calls" {
		t.Fatalf("finish %v out %v", choice["finish_reason"], out)
	}
	msg := choice["message"].(map[string]any)
	if msg["content"] != "Checking." {
		t.Fatalf("content %q", msg["content"])
	}
	calls, _ := msg["tool_calls"].([]any)
	if len(calls) != 1 {
		t.Fatalf("calls %v", msg["tool_calls"])
	}
	call := calls[0].(map[string]any)
	fn := call["function"].(map[string]any)
	argsStr, _ := fn["arguments"].(string)
	if fn["name"] != "get_weather" || !strings.Contains(argsStr, `"city":"Jakarta"`) || strings.Contains(argsStr, "_nonce") {
		t.Fatalf("call %v", call)
	}
	if !strings.Contains(gotPrompt, "You can call tools.") || !strings.Contains(gotPrompt, "_nonce") || !strings.Contains(gotPrompt, "weather in Jakarta?") {
		t.Fatalf("prompt %q", gotPrompt)
	}
}

func TestDeepSeekWebToolsStream(t *testing.T) {
	resetDeepSeekWebCaches(t)
	rt := &recorder{}
	rt.respond = deepseekBaseResponder(t, rt, func(r *http.Request) *http.Response {
		var sent map[string]any
		_ = json.Unmarshal([]byte(rt.bodies[len(rt.bodies)-1]), &sent)
		prompt, _ := sent["prompt"].(string)
		m := deepseekNonceInPromptRe.FindStringSubmatch(prompt)
		if m == nil {
			t.Fatalf("nonce missing")
		}
		call := `<tool>{"name":"get_weather","arguments":{"city":"Bandung"},"_nonce":"` + m[1] + `"}</tool>`
		line, _ := json.Marshal(map[string]any{"v": call})
		fin, _ := json.Marshal(map[string]any{"p": "response/status", "v": "FINISHED"})
		return deepseekSSEContentResp(deepseekSSE(string(line), string(fin)))
	})
	e := NewHTTPExecutorWithClient(&http.Client{Transport: rt})
	body := `{"model":"deepseek-chat","stream":true,"messages":[{"role":"user","content":"weather?"}],"tools":[{"type":"function","function":{"name":"get_weather","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}}]}`
	resp, err := e.Execute(context.Background(), port.UpstreamCall{
		Provider: deepseekTestProvider(), Model: "deepseek-chat", Secret: "user-tok-tools-stream", Stream: true,
		Options: map[string]string{}, Body: []byte(body),
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	s := string(b)
	if !strings.Contains(s, `"tool_calls"`) || !strings.Contains(s, `"name":"get_weather"`) ||
		!strings.Contains(s, `"finish_reason":"tool_calls"`) || !strings.HasSuffix(s, "data: [DONE]\n\n") {
		t.Fatalf("sse %s", s)
	}
	if strings.Contains(s, "_nonce") {
		t.Fatalf("nonce leaked %s", s)
	}
}

func TestDeepSeekWebToolsRepair(t *testing.T) {
	resetDeepSeekWebCaches(t)
	rt := &recorder{}
	completions := 0
	rt.respond = deepseekBaseResponder(t, rt, func(r *http.Request) *http.Response {
		completions++
		var sent map[string]any
		_ = json.Unmarshal([]byte(rt.bodies[len(rt.bodies)-1]), &sent)
		prompt, _ := sent["prompt"].(string)
		if completions == 1 {
			line, _ := json.Marshal(map[string]any{"v": `</tool_call>`})
			fin, _ := json.Marshal(map[string]any{"p": "response/status", "v": "FINISHED"})
			return deepseekSSEContentResp(deepseekSSE(string(line), string(fin)))
		}
		if !strings.Contains(prompt, "Your previous response used an invalid tool envelope and was rejected.") {
			t.Fatalf("repair prompt missing: %s", prompt)
		}
		m := deepseekNonceInPromptRe.FindStringSubmatch(prompt)
		call := `<tool>{"name":"get_weather","arguments":{"city":"Jakarta"},"_nonce":"` + m[1] + `"}</tool>`
		line, _ := json.Marshal(map[string]any{"v": call})
		fin, _ := json.Marshal(map[string]any{"p": "response/status", "v": "FINISHED"})
		return deepseekSSEContentResp(deepseekSSE(string(line), string(fin)))
	})
	e := NewHTTPExecutorWithClient(&http.Client{Transport: rt})
	body := `{"model":"deepseek-chat","stream":false,"messages":[{"role":"user","content":"weather?"}],"tools":[{"type":"function","function":{"name":"get_weather","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}}]}`
	resp, err := e.Execute(context.Background(), port.UpstreamCall{
		Provider: deepseekTestProvider(), Model: "deepseek-chat", Secret: "user-tok-repair", Options: map[string]string{},
		Body: []byte(body),
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	out := readExecutorJSON(t, resp)
	choice := out["choices"].([]any)[0].(map[string]any)
	if choice["finish_reason"] != "tool_calls" || completions != 2 {
		t.Fatalf("finish %v completions %d out %v", choice["finish_reason"], completions, out)
	}
	sessions := 0
	for _, r := range rt.reqs {
		if r.URL.Path == "/api/v0/chat_session/create" {
			sessions++
		}
	}
	if sessions != 2 {
		t.Fatalf("sessions %d", sessions)
	}
}
