package http_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	catalogadapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
)

// The upstream streams an answer; "slow" needs longer to begin.
func TestFastestCombo(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		if strings.HasPrefix(body.Model, "down") {
			w.WriteHeader(500)
			return
		}
		if strings.HasPrefix(body.Model, "slow") {
			time.Sleep(700 * time.Millisecond)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"id\":\"x\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"from %s\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", body.Model, body.Model)
	}))
	t.Cleanup(up.Close)
	h := newHarnessWith(t, catalogadapter.NewStatic(nil))
	key := h.simpleSetup(up.URL)
	for name, models := range map[string][]string{"race": {"up/slow", "up/quick"}, "flaky": {"up/down", "up/quick2"}, "nested": {"race", "up/other"}} {
		h.mustAdmin("POST", "/api/combos", map[string]any{"name": name, "models": models, "strategy": "fastest"}, 201)
	}
	ask := func(combo, session, want string) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"model": combo, "stream": true, "messages": []any{map[string]any{"role": "user", "content": "hi"}}})
		req, _ := http.NewRequest("POST", h.srv.URL+"/v1/chat/completions", strings.NewReader(string(b)))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("X-Session-Id", session)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		if !strings.Contains(string(out), "from "+want+`"`) {
			t.Fatalf("%s %s: want %s, got %d %s", combo, session, want, resp.StatusCode, out)
		}
	}
	speeds := func(combo string) []any {
		return h.mustAdmin("GET", "/api/combos/speeds", nil, 200)["speeds"].(map[string]any)[combo].([]any)
	}
	if v := speeds("race")[0].(map[string]any); v["model"] != "up/slow" || v["ms"] != float64(0) {
		t.Fatalf("before any answer: %v", v)
	}
	ask("race", "one", "slow")  // tried first
	ask("race", "two", "quick") // then the other
	ask("race", "three", "quick")
	ask("race", "one", "slow") // a conversation stays where the gap is small
	s := speeds("race")
	if slow, quick := s[0].(map[string]any)["ms"].(float64), s[1].(map[string]any)["ms"].(float64); quick <= 0 || slow < quick+100 {
		t.Fatalf("speeds: %v", s)
	}
	if n := speeds("nested"); n[0].(map[string]any)["ms"] != s[0].(map[string]any)["ms"] {
		t.Fatalf("a nested combo counts as its first model: %v", n)
	}
	// The failing model steps aside, for this conversation and new ones.
	ask("flaky", "one", "quick2")
	ask("flaky", "one", "quick2")
	ask("flaky", "two", "quick2")
	if got := h.mustAdmin("GET", "/api/settings", nil, 200)["comboStrategies"].(map[string]any)["race"].(map[string]any)["fallbackStrategy"]; got != "fastest" {
		t.Fatalf("settings: %v", got)
	}
}
