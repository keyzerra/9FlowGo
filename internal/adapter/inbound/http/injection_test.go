package http_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestPromptInjection(t *testing.T) {
	var mu sync.Mutex
	var last map[string]any
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		last = nil
		_ = json.NewDecoder(r.Body).Decode(&last)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer up.Close()
	h := newHarness(t)
	key := h.simpleSetup(up.URL)
	const path = "/api/injections"

	if r, _ := h.do("GET", path, "", nil); r.StatusCode != 401 {
		t.Errorf("without a session: %d", r.StatusCode)
	}
	add := func(want int, name, model, prompt string) map[string]any {
		t.Helper()
		v := h.mustAdmin("POST", path, map[string]any{"name": name, "model": model, "prompt": prompt}, want)
		saved, _ := v["saved"].(map[string]any)
		return saved
	}
	h.mustAdmin("POST", "/api/combos", map[string]any{"name": "team", "models": []string{"up/m"}}, 201)
	add(400, "", "", "x")
	add(400, "n", "", " ")
	add(400, "two words", "up/m", "x")
	add(400, "n", "team", "x")
	add(409, "Team", "up/m", "x")
	add(404, "n", "nobody/m", "x")
	own := add(201, "pirate", "up/m", "TALK LIKE A PIRATE")
	add(409, "Pirate", "up/m", "x")
	h.mustAdmin("POST", "/api/combos", map[string]any{"name": "pirate", "models": []string{"up/m"}}, 400)
	h.mustAdmin("POST", "/api/combos", map[string]any{"name": "crew", "models": []string{"pirate"}}, 201)

	// ask sends one request and returns the system prompt and model upstream got.
	ask := func(model string) (string, string) {
		t.Helper()
		if r, b := h.chat(key, model, "hi", nil); r.StatusCode != 200 {
			t.Fatalf("%s: %d %s", model, r.StatusCode, b)
		}
		mu.Lock()
		defer mu.Unlock()
		return systemOf(last), last["model"].(string)
	}
	check := func(model, want string) {
		t.Helper()
		if sys, wire := ask(model); sys != want || wire != "m" {
			t.Errorf("%s: system %q (want %q), model %q", model, sys, want, wire)
		}
	}
	check("up/m", "")
	check("pirate", "TALK LIKE A PIRATE")
	check("crew", "TALK LIKE A PIRATE")

	all := add(201, "House rules", "", "BE BRIEF")
	check("up/m", "BE BRIEF")
	check("team", "BE BRIEF")
	check("pirate", "BE BRIEF\n\nTALK LIKE A PIRATE")

	// The page compares an answer with and without instructions not saved yet.
	try := func(id, prompt string) string {
		t.Helper()
		h.mustAdmin("POST", "/api/dashboard/chat/completions", map[string]any{"model": "up/m",
			"messages": []any{map[string]any{"role": "user", "content": "hi"}}, "_injection": map[string]any{"id": id, "prompt": prompt}}, 200)
		mu.Lock()
		defer mu.Unlock()
		if _, leaked := last["_injection"]; leaked {
			t.Error("the draft reached the provider")
		}
		return systemOf(last)
	}
	if got := try("", ""); got != "BE BRIEF" {
		t.Errorf("draft of a new one, left out: %q", got)
	}
	if got := try(all["id"].(string), ""); got != "" {
		t.Errorf("without the global one: %q", got)
	}
	if got := try(all["id"].(string), "BE LOUD"); got != "BE LOUD" {
		t.Errorf("with its draft: %q", got)
	}

	// Offered to clients, and allowed by its own name without its base model.
	listed := func() bool {
		_, b := h.do("GET", "/v1/models", key, nil)
		return strings.Contains(string(b), `"pirate"`)
	}
	if !listed() {
		t.Error("/v1/models does not list it")
	}
	k := h.mustAdmin("POST", "/api/keys", map[string]any{"name": "crew", "access": map[string]any{"restricted": true, "allow": []string{"pirate"}}}, 201)["key"].(string)
	if r, b := h.chat(k, "pirate", "hi", nil); r.StatusCode != 200 {
		t.Errorf("allowed by name: %d %s", r.StatusCode, b)
	}
	if r, _ := h.chat(k, "up/m", "hi", nil); r.StatusCode != 403 {
		t.Errorf("the base model must stay closed: %d", r.StatusCode)
	}

	// Other formats have their own place for instructions.
	for ep, body := range map[string]map[string]any{
		"/v1/messages":  {"model": "pirate", "max_tokens": 9, "messages": []any{map[string]any{"role": "user", "content": "hi"}}},
		"/v1/responses": {"model": "pirate", "input": "hi"},
	} {
		if r, b := h.do("POST", ep, key, body); r.StatusCode != 200 {
			t.Fatalf("%s: %d %s", ep, r.StatusCode, b)
		}
		if got := systemOf(last); got != "BE BRIEF\n\nTALK LIKE A PIRATE" {
			t.Errorf("%s: %q", ep, got)
		}
	}

	if own, _ := h.mustAdmin("GET", "/api/settings/database", nil, 200)["9flow-go"].(map[string]any); own == nil || len(own["tables"].(map[string]any)["prompt_injections"].([]any)) != 2 {
		t.Error("missing from the backup file")
	}

	// Switched off, the name goes on answering as the plain model.
	id := own["id"].(string)
	h.mustAdmin("PUT", path+"/"+id, map[string]any{"name": "pirate", "model": "up/m", "prompt": "x", "enabled": false}, 200)
	h.mustAdmin("DELETE", path+"/"+all["id"].(string), nil, 200)
	check("pirate", "")
	if listed() {
		t.Error("/v1/models lists one that is off")
	}
	h.mustAdmin("PUT", path+"/nope", map[string]any{"name": "a", "prompt": "x"}, 404)
	if v := h.mustAdmin("DELETE", path+"/"+id, nil, 200); len(v["injections"].([]any)) != 0 {
		t.Errorf("after deleting: %v", v)
	}
	h.mustAdmin("DELETE", path+"/"+id, nil, 404)
}

func systemOf(body map[string]any) string {
	m := body["messages"].([]any)[0].(map[string]any)
	if m["role"] != "system" {
		return ""
	}
	s, _ := m["content"].(string)
	return s
}
