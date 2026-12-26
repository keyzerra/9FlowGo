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
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func TestSentinelHashVector(t *testing.T) {
	cases := map[string]string{
		"test":        "d3705a82",
		"hello world": "b90456ec",
		"":            "ab3e7c0b",
	}
	for in, want := range cases {
		if got := sentinelHash(in); got != want {
			t.Errorf("sentinelHash(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestChatGptReadCookieHeader(t *testing.T) {
	got, err := cgptReadCookieHeader("abc.def.ghi")
	if err != nil || got != "__Secure-next-auth.session-token=abc.def.ghi" {
		t.Fatalf("bare token: %q %v", got, err)
	}
	got, err = cgptReadCookieHeader("Cookie: foo=1; __Secure-next-auth.session-token.0=tok; Path=/")
	if err != nil || !strings.Contains(got, "__Secure-next-auth.session-token.0=tok") || strings.Contains(got, "Path=") {
		t.Fatalf("header: %q %v", got, err)
	}
	if _, err := cgptReadCookieHeader("foo=bar"); err == nil {
		t.Fatal("expected missing session token error")
	}
	got, err = cgptReadCookieHeader(`{"cookies":[{"name":"__Secure-next-auth.session-token","value":"tok"}]}`)
	if err != nil || got != "__Secure-next-auth.session-token=tok" {
		t.Fatalf("json: %q %v", got, err)
	}
}

func TestCgptBuildPrompt(t *testing.T) {
	msgs := []any{
		map[string]any{"role": "system", "content": "sys"},
		map[string]any{"role": "user", "content": "hi"},
	}
	got := cgptBuildPrompt(false, msgs)
	if got != "sys\n\nhi" {
		t.Fatalf("prompt %q", got)
	}
	withTools := cgptBuildPrompt(true, []any{map[string]any{"role": "user", "content": "hi"}})
	if !strings.HasPrefix(withTools, "Use the client tools provided below.") || !strings.Contains(withTools, "Respond with ONLY <tool> blocks") {
		t.Fatalf("tool prompt %q", withTools)
	}
	// With an existing tool result the lead/trail wrappers are skipped.
	withResult := cgptBuildPrompt(true, []any{
		map[string]any{"role": "user", "content": "hi"},
		map[string]any{"role": "tool", "tool_call_id": "c1", "content": "ok"},
	})
	if strings.Contains(withResult, "Use the client tools provided below.") || !strings.Contains(withResult, "Tool result (c1): ok") {
		t.Fatalf("tool result prompt %q", withResult)
	}
}

func TestChatGptWebHTTPChat(t *testing.T) {
	rt := &recorder{respond: func(r *http.Request) *http.Response {
		p := r.URL.Path
		switch {
		case p == "/api/auth/session":
			return jsonResp(200, `{"accessToken":"tok"}`)
		case p == "/backend-api/sentinel/chat-requirements/prepare":
			return jsonResp(200, `{"prepare_token":"pt"}`)
		case p == "/backend-api/sentinel/chat-requirements":
			return jsonResp(200, `{"token":"rt"}`)
		case p == "/backend-api/f/conversation/prepare":
			return jsonResp(200, `{"conduit_token":"ct"}`)
		case p == "/backend-api/f/conversation":
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}},
				Body: io.NopCloser(strings.NewReader(`data: {"conversation_id":"12345678-1234-1234-1234-123456789abc"}` + "\n\n"))}
		case strings.HasPrefix(p, "/backend-api/conversation/"):
			return jsonResp(200, `{"mapping":{"a":{"message":{"author":{"role":"assistant"},"metadata":{"is_complete":true},"content":{"content_type":"text","parts":["hi back"]}}}}}`)
		}
		return jsonResp(404, `{}`)
	}}
	e := newTestExecutor(rt)
	provider := catalog.Provider{
		ID: "chatgpt-web", Alias: "chatgpt-web", Name: "ChatGPT Web", Format: shared.FormatOpenAI,
		BaseURL: "https://chatgpt.com", Auth: catalog.AuthBearer, Executor: catalog.ExecutorChatGptWeb,
	}
	body := `{"model":"gpt-5-6","stream":false,"messages":[{"role":"user","content":"hello"}]}`
	resp, err := e.Execute(context.Background(), port.UpstreamCall{
		Provider: provider, Model: "gpt-5-6", Secret: "__Secure-next-auth.session-token=tok", Body: []byte(body),
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	defer resp.Body.Close()
	if resp.Status != 200 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status %d: %s", resp.Status, b)
	}
	b, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("json %v (%s)", err, b)
	}
	msg := out["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	if msg["content"] != "hi back" {
		t.Fatalf("content %v", msg["content"])
	}
	seen := map[string]bool{}
	for _, r := range rt.reqs {
		seen[r.URL.Path] = true
		if r.URL.Path != "/api/auth/session" && r.Header.Get("Authorization") != "Bearer tok" {
			t.Fatalf("missing bearer on %s", r.URL.Path)
		}
	}
	for _, want := range []string{"/backend-api/sentinel/chat-requirements/prepare", "/backend-api/sentinel/chat-requirements", "/backend-api/f/conversation/prepare", "/backend-api/f/conversation"} {
		if !seen[want] {
			t.Fatalf("missing request %s (saw %v)", want, seen)
		}
	}
}

func TestChatGptWebBrowserRequired503(t *testing.T) {
	rt := &recorder{}
	e := newTestExecutor(rt)
	provider := catalog.Provider{
		ID: "chatgpt-web", Alias: "chatgpt-web", Name: "ChatGPT Web", Format: shared.FormatOpenAI,
		Auth: catalog.AuthBearer, Executor: catalog.ExecutorChatGptWeb,
	}
	resp, err := e.Execute(context.Background(), port.UpstreamCall{
		Provider: provider, Model: "gpt-5-6", Secret: "foo=bar",
		Body: []byte(`{"messages":[{"role":"user","content":"hi"}]}`),
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	defer resp.Body.Close()
	if resp.Status != 503 {
		t.Fatalf("status %d", resp.Status)
	}
	if len(rt.reqs) != 0 {
		t.Fatalf("unexpected requests %d", len(rt.reqs))
	}
	b, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(b), "ChatGPT Web requires a Chrome/Chromium browser") {
		t.Fatalf("body %s", b)
	}
}

func TestGeminiWebGuardsAnd503(t *testing.T) {
	rt := &recorder{}
	e := newTestExecutor(rt)
	provider := catalog.Provider{
		ID: "gemini-web", Alias: "gemini-web", Name: "Gemini Web", Format: shared.FormatOpenAI,
		Auth: catalog.AuthBearer, Executor: catalog.ExecutorGeminiWeb,
	}
	cases := []struct {
		name   string
		secret string
		body   string
		status int
		substr string
	}{
		{"tools", "__Secure-1PSID=x", `{"messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function"}]}`, 400, "does not support OpenAI function tools"},
		{"functions", "__Secure-1PSID=x", `{"messages":[{"role":"user","content":"hi"}],"functions":[{"name":"f"}]}`, 400, "does not support legacy function tools"},
		{"reasoning", "__Secure-1PSID=x", `{"messages":[{"role":"user","content":"hi"}],"reasoning_effort":"high"}`, 400, "does not support"},
		{"tool_choice", "__Secure-1PSID=x", `{"messages":[{"role":"user","content":"hi"}],"tool_choice":"required"}`, 400, "cannot guarantee a forced tool call"},
		{"missing cookie", "", `{"messages":[{"role":"user","content":"hi"}]}`, 401, "Missing Gemini cookies"},
		{"no user", "__Secure-1PSID=x", `{"messages":[{"role":"system","content":"sys"}]}`, 400, "No user message found"},
		{"browser path", "__Secure-1PSID=x", `{"messages":[{"role":"user","content":"hi"}]}`, 503, "Gemini Web needs a Chrome/Chromium binary"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := e.Execute(context.Background(), port.UpstreamCall{
				Provider: provider, Model: "gemini-3.1-pro", Secret: tc.secret, Body: []byte(tc.body),
			})
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			if resp.Status != tc.status || !strings.Contains(string(b), tc.substr) {
				t.Fatalf("status %d body %s", resp.Status, b)
			}
		})
	}
}

func TestGeminiBuildPrompt(t *testing.T) {
	one := geminiWebBuildPrompt([]any{map[string]any{"role": "user", "content": "hello"}})
	if one != "hello" {
		t.Fatalf("single %q", one)
	}
	withSys := geminiWebBuildPrompt([]any{
		map[string]any{"role": "system", "content": "sys"},
		map[string]any{"role": "user", "content": "hello"},
	})
	if withSys != "System:\nsys\n\nhello" {
		t.Fatalf("sys %q", withSys)
	}
	multi := geminiWebBuildPrompt([]any{
		map[string]any{"role": "system", "content": "sys"},
		map[string]any{"role": "user", "content": "q1"},
		map[string]any{"role": "assistant", "content": "a1"},
		map[string]any{"role": "user", "content": "q2"},
	})
	want := "System:\nsys\n\nPrevious conversation:\nUser: q1\n\nAssistant: a1\n\nCurrent user message:\nq2"
	if multi != want {
		t.Fatalf("multi %q", multi)
	}
}

func TestMuseFlattenMessages(t *testing.T) {
	text, imgs := museFlattenMessages([]any{map[string]any{"role": "user", "content": "hello"}})
	if text != "hello" || len(imgs) != 0 {
		t.Fatalf("single %q %v", text, imgs)
	}
	text, _ = museFlattenMessages([]any{
		map[string]any{"role": "system", "content": "sys"},
		map[string]any{"role": "user", "content": "hello"},
	})
	want := "[System]\nsys\n\n[User]\nhello\n\n[Instruction]\nContinue the conversation above and reply as the Assistant to the last User message. Output only the reply."
	if text != want {
		t.Fatalf("multi %q", text)
	}
	_, imgs = museFlattenMessages([]any{map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "text", "text": "look"},
		map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://x/y.png"}},
	}}})
	if len(imgs) != 1 || imgs[0] != "https://x/y.png" {
		t.Fatalf("images %v", imgs)
	}
}

func TestMuseWebRenewSessionAnd503(t *testing.T) {
	rt := &recorder{respond: func(r *http.Request) *http.Response {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/session":
			h := http.Header{"Content-Type": {"application/json"}, "Set-Cookie": {"hatch_gw=newgw; Path=/; HttpOnly"}}
			return &http.Response{StatusCode: 200, Header: h,
				Body: io.NopCloser(strings.NewReader(`{"status":"assigned","vm_id":"vm1","vm_state":"RUNNING"}`))}
		case r.Method == http.MethodPost && r.URL.Path == "/api/hatch/vm/wake":
			return jsonResp(200, `{}`)
		}
		return jsonResp(404, `{}`)
	}}
	e := newTestExecutor(rt)
	provider := catalog.Provider{
		ID: "muse-web", Alias: "muse-web", Name: "Muse Web", Format: shared.FormatOpenAI,
		Auth: catalog.AuthBearer, Executor: catalog.ExecutorMuseWeb,
	}
	resp, err := e.Execute(context.Background(), port.UpstreamCall{
		Provider: provider, Model: "muse-chat",
		Secret: "hatch_sess=sess; hatch_gw=oldgw; hatch_vml=vml; hatch_native_auth_device=dev",
		Body:   []byte(`{"messages":[{"role":"user","content":"hi"}]}`),
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.Status != 503 || !strings.Contains(string(b), "Muse Web needs a Chrome/Chromium binary") {
		t.Fatalf("status %d body %s", resp.Status, b)
	}
	if len(rt.reqs) != 2 {
		t.Fatalf("requests %d", len(rt.reqs))
	}
	if got := rt.reqs[0].Header.Get("Cookie"); !strings.Contains(got, "hatch_sess=sess") {
		t.Fatalf("session cookie %q", got)
	}
	if got := rt.reqs[1].Header.Get("Cookie"); !strings.Contains(got, "hatch_gw=newgw") {
		t.Fatalf("rotated cookie %q", got)
	}
	var wake map[string]any
	if err := json.Unmarshal([]byte(rt.bodies[1]), &wake); err != nil {
		t.Fatalf("wake json %v", err)
	}
	if wake["vm_id"] != "vm1" || wake["retry_count"] != float64(0) {
		t.Fatalf("wake body %v", wake)
	}
}

func TestMuseWebGuards(t *testing.T) {
	rt := &recorder{}
	e := newTestExecutor(rt)
	provider := catalog.Provider{
		ID: "muse-web", Alias: "muse-web", Name: "Muse Web", Format: shared.FormatOpenAI,
		Auth: catalog.AuthBearer, Executor: catalog.ExecutorMuseWeb,
	}
	resp, err := e.Execute(context.Background(), port.UpstreamCall{
		Provider: provider, Model: "muse-chat", Secret: "hatch_sess=s",
		Body: []byte(`{"messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function"}]}`),
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.Status != 400 || !strings.Contains(string(b), "Muse Web does not support OpenAI function tools") {
		t.Fatalf("status %d body %s", resp.Status, b)
	}
	resp2, _ := e.Execute(context.Background(), port.UpstreamCall{
		Provider: provider, Model: "muse-chat", Secret: "hatch_sess=s",
		Body: []byte(`{"messages":[]}`),
	})
	defer resp2.Body.Close()
	b2, _ := io.ReadAll(resp2.Body)
	if resp2.Status != 400 || !strings.Contains(string(b2), "No user message found") {
		t.Fatalf("status %d body %s", resp2.Status, b2)
	}
}
