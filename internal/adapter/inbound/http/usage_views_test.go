package http_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// usageUpstream answers by model name: "bad" fails, "mute" streams without
// usage, "claude*" reports cache writes, "wait" blocks until release closes.
func usageUpstream(t *testing.T, release <-chan struct{}) *httptest.Server {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		model, _ := body["model"].(string)
		w.Header().Set("Content-Type", "application/json")
		switch model {
		case "bad":
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"message":"no"}}`)
			return
		case "zero":
			io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}]}`)
			return
		case "mute":
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"12345678\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			return
		case "wait":
			<-release
		}
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":40}}}`)
	}))
	t.Cleanup(up.Close)
	return up
}

func usageHarness(t *testing.T, release <-chan struct{}) (*harness, string) {
	h := newHarness(t)
	return h, h.simpleSetup(usageUpstream(t, release).URL)
}

func (h *harness) send(key, model string, stream bool) int {
	resp, _ := h.do("POST", "/v1/chat/completions", key, map[string]any{"model": "up/" + model, "stream": stream,
		"messages": []any{map[string]any{"role": "user", "content": "hello there"}}})
	return resp.StatusCode
}

func (h *harness) eventually(what string, ok func() bool) {
	h.t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	h.t.Fatalf("never happened: %s", what)
}

func TestUsageStatsByKey(t *testing.T) {
	h, key := usageHarness(t, nil)
	other := h.mustAdmin("POST", "/api/keys", map[string]any{"name": "other"}, 201)
	h.send(key, "m", false)
	h.send(key, "m2", false)
	h.send(other["key"].(string), "m", false)

	st := h.mustAdmin("GET", "/api/usage/stats?period=today", nil, 200)
	if st["totalRequests"] != float64(3) || st["totalPromptTokens"] != float64(300) || st["totalCachedTokens"] != float64(120) {
		t.Fatalf("all keys: %v", st)
	}
	n := 0.0
	for _, b := range st["last10Minutes"].([]any) {
		n += b.(map[string]any)["requests"].(float64)
	}
	if len(st["last10Minutes"].([]any)) != 10 || n != 3 {
		t.Fatalf("last10Minutes = %v", st["last10Minutes"])
	}
	st = h.mustAdmin("GET", "/api/usage/stats?period=7d&keyId="+other["id"].(string), nil, 200)
	if st["totalRequests"] != float64(1) || len(st["byModel"].(map[string]any)) != 1 || len(st["recentRequests"].([]any)) != 1 {
		t.Fatalf("one key: %v", st)
	}
	h.mustAdmin("GET", "/api/usage/stats?keyId=nope", nil, 404)
	h.mustAdmin("GET", "/api/usage/stats?keyId=", nil, 400)
	if hist := h.mustAdmin("GET", "/api/usage/history", nil, 200); hist["totalRequests"] != float64(3) {
		t.Fatalf("history: %v", hist)
	}
}

func TestUsageCountsOnlyRequestsWithTokens(t *testing.T) {
	h, key := usageHarness(t, nil)
	h.send(key, "zero", false) // the provider reported nothing
	h.send(key, "bad", false)
	h.send(key, "mute", true) // estimated: the stream carried no usage
	var logs []string
	h.eventually("one log line", func() bool {
		_, b := h.do("GET", "/api/usage/logs", admin, nil)
		_ = json.Unmarshal(b, &logs)
		return len(logs) > 0
	})
	f := strings.Split(logs[0], " | ")
	if len(logs) != 1 || f[1] != "mute" || f[4] == "0" || f[5] != "2" {
		t.Fatalf("logs = %q", logs)
	}
}

func TestRequestDetailsFollowTheSetting(t *testing.T) {
	h, key := usageHarness(t, nil)
	total := func(q string) float64 {
		return h.mustAdmin("GET", "/api/usage/request-details?"+q, nil, 200)["pagination"].(map[string]any)["totalItems"].(float64)
	}
	h.send(key, "m", false)
	if n := total(""); n != 0 {
		t.Fatalf("%v details stored while the setting is off", n)
	}
	h.mustAdmin("PATCH", "/api/settings", map[string]any{"enableObservability": true, "observabilityMaxRecords": 3}, 200)
	h.send(key, "bad", false)
	h.send(key, "m", false)
	if all, failed, ok := total(""), total("status=error"), total("status=success"); all != 2 || failed != 1 || ok != 1 {
		t.Fatalf("details: %v, %v failed, %v ok", all, failed, ok)
	}
	d := h.mustAdmin("GET", "/api/usage/request-details?status=success", nil, 200)["details"].([]any)[0].(map[string]any)
	tok := d["tokens"].(map[string]any)
	if tok["prompt_tokens"] != float64(100) || tok["cached_tokens"] != float64(40) {
		t.Fatalf("tokens = %v", tok)
	}
	// The dashboard names a custom node by its id, in the row and the filter.
	prov := d["provider"].(string)
	if !strings.HasPrefix(prov, "openai-compatible-") || total("provider="+prov) != 2 {
		t.Fatalf("provider = %q", prov)
	}
	for range 4 {
		h.send(key, "m", false)
	}
	if n := total(""); n != 3 {
		t.Fatalf("%v details kept, want 3", n)
	}
}

func TestUsageShowsRunningRequests(t *testing.T) {
	release := make(chan struct{})
	h, key := usageHarness(t, release)
	done := make(chan struct{})
	go func() { h.send(key, "wait", false); close(done) }()
	h.eventually("a running request", func() bool {
		st := h.mustAdmin("GET", "/api/usage/stats?period=today", nil, 200)
		active := st["activeRequests"].([]any)
		pending := st["pending"].(map[string]any)
		return len(active) == 1 && active[0].(map[string]any)["model"] == "wait" &&
			pending["byModel"].(map[string]any)["wait (up)"] == float64(1) && len(pending["byAccount"].(map[string]any)) == 1
	})
	close(release)
	<-done
	h.eventually("nothing running", func() bool {
		return len(h.mustAdmin("GET", "/api/usage/stats?period=today", nil, 200)["activeRequests"].([]any)) == 0
	})
}
