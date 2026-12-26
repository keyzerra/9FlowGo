package http_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestUsageDetailRoutes(t *testing.T) {
	var calls atomic.Int32
	up := fakeOpenAI(t, &calls)
	defer up.Close()
	h := newHarness(t)
	key := h.setup(up.URL)
	h.mustAdmin("PATCH", "/api/settings", map[string]any{"enableObservability": true}, 200)
	for i := 0; i < 3; i++ {
		if resp, b := h.do("POST", "/v1/chat/completions", key, map[string]any{"model": "up/m", "messages": []any{map[string]any{"role": "user", "content": "hi"}}}); resp.StatusCode != 200 {
			t.Fatalf("chat %d %s", resp.StatusCode, b)
		}
	}
	var chart []map[string]any
	_, b := h.do("GET", "/api/usage/chart?period=7d", admin, nil)
	if err := json.Unmarshal(b, &chart); err != nil || len(chart) != 7 || chart[6]["requests"] != float64(3) {
		t.Fatalf("chart %s", b)
	}
	// The stat boxes plot one series per metric; together they are the total.
	last := chart[6]
	in, _ := last["promptTokens"].(float64)
	out, _ := last["completionTokens"].(float64)
	if _, ok := last["cachedTokens"].(float64); !ok || in <= 0 || out <= 0 || in+out != last["tokens"] {
		t.Fatalf("chart series %v", last)
	}
	if resp, _ := h.do("GET", "/api/usage/chart?period=1y", admin, nil); resp.StatusCode != 400 {
		t.Fatalf("bad period %d", resp.StatusCode)
	}
	// The Usage page reads totals, breakdowns and "ok" statuses from one object.
	st := h.mustAdmin("GET", "/api/usage/stats?period=7d", nil, 200)
	recent, _ := st["recentRequests"].([]any)
	if st["totalRequests"] != float64(3) || len(recent) < 1 || len(recent) > 2 || recent[0].(map[string]any)["status"] != "ok" {
		t.Fatalf("stats %v", st)
	}
	for _, k := range []string{"byProvider", "byModel", "byAccount", "byApiKey", "byEndpoint"} {
		m, _ := st[k].(map[string]any)
		if len(m) != 1 {
			t.Fatalf("stats %s = %v", k, st[k])
		}
		for _, b := range m {
			if b.(map[string]any)["requests"] != float64(3) {
				t.Fatalf("stats %s = %v", k, b)
			}
		}
	}
	if resp, _ := h.do("GET", "/api/usage/stats?period=1y", admin, nil); resp.StatusCode != 400 {
		t.Fatalf("bad stats period %d", resp.StatusCode)
	}
	keys := h.mustAdmin("GET", "/api/usage/keys?period=today", nil, 200)
	ks := keys["keys"].([]any)
	if len(ks) != 1 || ks[0].(map[string]any)["requests"] != float64(3) {
		t.Fatalf("keys %v", keys)
	}
	if resp, _ := h.do("GET", "/api/usage/keys?keyId=nope", admin, nil); resp.StatusCode != 404 {
		t.Fatalf("unknown key %d", resp.StatusCode)
	}
	var logs []string
	_, b = h.do("GET", "/api/usage/logs", admin, nil)
	if json.Unmarshal(b, &logs); len(logs) != 3 || !strings.Contains(logs[0], "| m | UP | good |") || !strings.HasSuffix(logs[0], "| ok") {
		t.Fatalf("logs %s", b)
	}
	prov := h.mustAdmin("GET", "/api/usage/providers", nil, 200)
	if p := prov["providers"].([]any); len(p) != 1 || !strings.HasPrefix(p[0].(map[string]any)["id"].(string), "openai-compatible-") {
		t.Fatalf("providers %v", prov)
	}
	det := h.mustAdmin("GET", "/api/usage/request-details?pageSize=2&page=2", nil, 200)
	// Three answers and the failed first account.
	pg := det["pagination"].(map[string]any)
	d := det["details"].([]any)
	if pg["totalItems"] != float64(4) || pg["totalPages"] != float64(2) || len(d) != 2 || d[0].(map[string]any)["request"].(map[string]any)["redacted"] != true {
		t.Fatalf("details %v", det)
	}
	if resp, _ := h.do("GET", "/api/usage/request-details?pageSize=500", admin, nil); resp.StatusCode != 400 {
		t.Fatalf("pageSize %d", resp.StatusCode)
	}
	// Quota for a provider without a quota API is a message; usage views need admin.
	conns := []map[string]any{}
	_, b = h.do("GET", "/api/connections", admin, nil)
	json.Unmarshal(b, &conns)
	if resp, _ := h.do("GET", "/api/usage/"+conns[0]["id"].(string), admin, nil); resp.StatusCode != 200 {
		t.Fatalf("quota unsupported %d", resp.StatusCode)
	}
	if resp, _ := h.do("GET", "/api/usage/chart", "", nil); resp.StatusCode != 401 {
		t.Fatalf("no admin %d", resp.StatusCode)
	}
}

func TestUsageStreamSendsStats(t *testing.T) {
	h := newHarness(t)
	req, _ := http.NewRequest("GET", h.srv.URL+"/api/usage/stream", nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "data: ") || !strings.Contains(line, `"totalRequests":0`) {
		t.Fatalf("first event %q %v", line, err)
	}
}

// The provider map lights up from "activity" events: the provider must be
// listed while its call runs and gone afterwards; a failure is reported too.
func TestUsageStreamReportsActivity(t *testing.T) {
	release := make(chan struct{})
	var fail atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(500)
			return
		}
		<-release
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hi"}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`))
	}))
	defer up.Close()
	h := newHarness(t)
	key := h.setup(up.URL)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", h.srv.URL+"/api/usage/stream", nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(nil, 1<<20)
	wait := func(what string, match func(event, data string) bool) {
		t.Helper()
		event := ""
		for sc.Scan() {
			line := sc.Text()
			if v, ok := strings.CutPrefix(line, "event: "); ok {
				event = v
			} else if v, ok := strings.CutPrefix(line, "data: "); ok && match(event, v) {
				return
			} else if line == "" {
				event = ""
			}
		}
		t.Fatalf("stream ended before %s: %v", what, sc.Err())
	}
	wait("idle", func(e, d string) bool { return e == "activity" && d == "[]" })
	chat := func(done chan<- struct{}) {
		h.do("POST", "/v1/chat/completions", key, map[string]any{"model": "up/m", "messages": []any{map[string]any{"role": "user", "content": "hi"}}})
		close(done)
	}
	done := make(chan struct{})
	go chat(done)
	wait("busy", func(e, d string) bool { return e == "activity" && d != "[]" })
	close(release)
	wait("idle again", func(e, d string) bool { return e == "activity" && d == "[]" })
	<-done
	fail.Store(true)
	done = make(chan struct{})
	go chat(done)
	wait("failure", func(e, d string) bool {
		return e == "" && strings.Contains(d, `"errorProvider":"`) && !strings.Contains(d, `"errorProvider":""`)
	})
	<-done
}
