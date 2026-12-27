package http_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
)

// The model pickers get the models an account reports, not only the built-in
// ones, and fall back to those when the provider does not answer.
func TestLiveModelsForPickers(t *testing.T) {
	h := newHarness(t)
	for _, p := range []string{"freepi-api", "groq"} {
		if resp, b := h.do("POST", "/api/providers", admin, map[string]any{"provider": p, "apiKey": "k", "name": p}); resp.StatusCode >= 300 {
			t.Fatalf("%s: %d %s", p, resp.StatusCode, b)
		}
	}
	conns, err := h.conns.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	provider := map[string]string{}
	for _, c := range conns {
		provider[c.ID] = c.Provider
	}
	var asked atomic.Int32
	answer := make(chan struct{})
	h.app.Models.LiveCatalogs = map[string]bool{"freepi-api": true, "groq": true}
	h.app.Models.AccountModels = func(_ context.Context, id string) ([]map[string]any, error) {
		asked.Add(1)
		<-answer
		if provider[id] == "groq" {
			return nil, errors.New("down")
		}
		return []map[string]any{{"id": "deepseek-v4.1-flash"}, {"id": "brand-new", "name": "Brand New (credits)", "type": "model", "freeTier": "limited"}}, nil
	}
	type model struct{ ID, Name, Type, FreeTier string }
	read := func() map[string][]model {
		resp, b := h.do("GET", "/api/providers?include=models", admin, nil)
		var out struct{ LiveModels map[string][]model }
		if err := json.Unmarshal(b, &out); err != nil || resp.StatusCode != http.StatusOK {
			t.Errorf("%d %s", resp.StatusCode, b)
		}
		return out.LiveModels
	}
	// Two pickers at once share one question, and both wait for the answer.
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			live := read()
			got := live["freepi-api"]
			if len(got) != 2 || got[0].Name != "DeepSeek V4.1 Flash" || got[1] != (model{ID: "brand-new", Name: "Brand New (credits)", FreeTier: "limited"}) {
				t.Errorf("freepi-api: %+v", got)
			}
			if _, ok := live["groq"]; ok {
				t.Error("groq did not answer")
			}
		})
	}
	close(answer)
	wg.Wait()
	read()
	if n := asked.Load(); n != 2 {
		t.Errorf("asked %d times", n)
	}
	// What the provider's page has just read counts here too.
	for id, p := range provider {
		h.app.Models.Remember(id, p, []any{map[string]any{"id": "newer", "context_length": 5e5}})
	}
	if live := read(); len(live["groq"]) == 0 || live["groq"][0].ID != "newer" || len(live["freepi-api"]) != 1 {
		t.Errorf("after a refresh: %+v", live)
	}
}
