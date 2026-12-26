package http_test

import (
	"bufio"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestTranslatorConsoleSteps(t *testing.T) {
	h, _ := modelsHarness(t)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "acme", "apiKey": "good-key"}, 201)
	claudeBody := map[string]any{"model": "ac/a-1", "system": "be brief", "max_tokens": 10, "stream": false,
		"messages": []any{map[string]any{"role": "user", "content": "hi"}}}

	r := h.mustAdmin("POST", "/api/translator/translate", map[string]any{"step": 1, "body": claudeBody}, 200)
	res := r["result"].(map[string]any)
	if res["provider"] != "acme" || res["sourceFormat"] != "claude" || res["targetFormat"] != "openai" || res["model"] != "a-1" {
		t.Fatalf("step1 = %v", res)
	}
	r = h.mustAdmin("POST", "/api/translator/translate", map[string]any{"step": 2, "body": claudeBody}, 200)
	ob := r["result"].(map[string]any)["body"].(map[string]any)
	msgs := ob["messages"].([]any)
	if msgs[0].(map[string]any)["role"] != "system" {
		t.Fatalf("step2 = %v", ob)
	}
	r = h.mustAdmin("POST", "/api/translator/translate", map[string]any{"step": 3, "provider": "acme", "model": "a-1", "body": ob}, 200)
	built := r["result"].(map[string]any)
	hdr := built["headers"].(map[string]any)
	if hdr["Authorization"] != "Bearer [redacted]" || !strings.HasSuffix(built["url"].(string), "/v1/chat/completions") {
		t.Fatalf("step3 = %v", built)
	}
	if strings.Contains(strings.ToLower(toJSON(built)), "good-key") {
		t.Fatal("secret leaked in step 3")
	}
	h.mustAdmin("POST", "/api/translator/translate", map[string]any{"step": 9, "body": ob}, 400)

	// Streaming is on unless the request turns it off.
	r = h.mustAdmin("POST", "/api/translator/translate", map[string]any{"step": 3, "body": map[string]any{"provider": "acme", "model": "a-1", "messages": []any{}}}, 200)
	if b := r["result"].(map[string]any); b["headers"].(map[string]any)["Accept"] != "text/event-stream" {
		t.Fatalf("stream default: %v", b)
	}
	// An unknown provider is shown, not refused.
	r = h.mustAdmin("POST", "/api/translator/translate", map[string]any{"step": 1, "body": map[string]any{"model": "zzz/m"}}, 200)
	if res := r["result"].(map[string]any); res["provider"] != "zzz" || res["model"] != "m" || res["targetFormat"] != "openai" {
		t.Fatalf("unknown provider: %v", res)
	}

	resp, b := h.do("POST", "/api/translator/send", admin, map[string]any{"provider": "acme", "model": "a-1", "body": map[string]any{
		"model": "a-1", "stream": false, "messages": []any{map[string]any{"role": "user", "content": "x"}}}})
	if resp.StatusCode != 200 || !strings.Contains(string(b), "chat.completion") {
		t.Fatalf("send: %d %s", resp.StatusCode, b)
	}
	h.mustAdmin("POST", "/api/translator/send", map[string]any{"provider": "nope", "model": "a", "body": map[string]any{}}, 400)
}

func TestTranslatorWorkspaceFiles(t *testing.T) {
	h := newHarness(t)
	h.mustAdmin("POST", "/api/translator/save", map[string]any{"file": "../../etc/passwd", "content": "x"}, 400)
	h.mustAdmin("GET", "/api/translator/load?file=../router.db", nil, 400)
	h.mustAdmin("GET", "/api/translator/load?file=1_req_client.json", nil, 404)
	h.mustAdmin("POST", "/api/translator/save", map[string]any{"file": "1_req_client.json", "content": `{"a":1}`}, 200)
	v := h.mustAdmin("GET", "/api/translator/load?file=1_req_client.json", nil, 200)
	if v["content"] != `{"a":1}` {
		t.Fatalf("load = %v", v)
	}
}

func TestConsoleLogs(t *testing.T) {
	h := newHarness(t)
	h.mustAdmin("POST", "/api/models/test", map[string]any{"model": "nope/x"}, 200) // produces log lines or not; fine
	v := h.mustAdmin("GET", "/api/translator/console-logs", nil, 200)
	if v["success"] != true {
		t.Fatalf("logs = %v", v)
	}
	h.mustAdmin("DELETE", "/api/translator/console-logs", nil, 200)

	req, _ := http.NewRequest("GET", h.srv.URL+"/api/translator/console-logs/stream", nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	cl := &http.Client{Timeout: 3 * time.Second}
	resp, err := cl.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	line, _ := bufio.NewReader(resp.Body).ReadString('\n')
	if !strings.HasPrefix(line, `data: {"logs":`) && !strings.Contains(line, `"type":"init"`) {
		t.Fatalf("first SSE line = %q", line)
	}
	// Unauthenticated access is refused.
	r2, _ := h.do("GET", "/api/translator/console-logs", "", nil)
	if r2.StatusCode != 401 {
		t.Fatalf("unauthenticated console-logs: %d", r2.StatusCode)
	}
}

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
