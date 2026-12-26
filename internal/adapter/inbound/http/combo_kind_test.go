package http_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMediaComboKind(t *testing.T) {
	h := newHarness(t)
	up := httptest.NewServer(http.NotFoundHandler())
	defer up.Close()
	key := h.setup(up.URL)

	// Combos may start empty (the original's "Create combo").
	web := h.mustAdmin("POST", "/api/combos", map[string]any{"name": "search-combo", "models": []string{}, "kind": "webSearch"}, 201)
	if web["kind"] != "webSearch" {
		t.Fatalf("created: %v", web)
	}
	h.mustAdmin("POST", "/api/combos", map[string]any{"name": "empty-chat", "models": []string{}}, 201)
	h.mustAdmin("POST", "/api/combos", map[string]any{"name": "bad-kind", "models": []string{"x"}, "kind": "nope"}, 400)
	chat := h.mustAdmin("POST", "/api/combos", map[string]any{"name": "chat-combo", "models": []string{"up/m1"}}, 201)
	if chat["kind"] != nil {
		t.Fatalf("chat combo kind must be null: %v", chat)
	}
	// Update without kind keeps it.
	h.mustAdmin("PUT", "/api/combos/"+web["id"].(string), map[string]any{"name": "search-combo", "models": []string{"tavily"}}, 200)

	_, b := h.do("GET", "/api/combos", admin, nil)
	var combos []map[string]any
	_ = json.Unmarshal(b, &combos)
	for _, c := range combos {
		if c["name"] == "search-combo" && c["kind"] != "webSearch" {
			t.Fatalf("kind lost on update: %v", c)
		}
	}

	_, b = h.do("GET", "/v1/models", key, nil)
	if strings.Contains(string(b), `"search-combo"`) || !strings.Contains(string(b), `"chat-combo"`) {
		t.Fatalf("/v1/models lists only chat combos: %s", b)
	}
	_, b = h.do("GET", "/v1/models/web", key, nil)
	if !strings.Contains(string(b), `"search-combo"`) || !strings.Contains(string(b), `"webSearch"`) || strings.Contains(string(b), `"chat-combo"`) {
		t.Fatalf("/v1/models/web lists web combos with kind: %s", b)
	}
}

func TestVersionShutdown(t *testing.T) {
	h := newHarness(t)
	h.mustAdmin("POST", "/api/version/shutdown", nil, 503) // no shutdown hook wired
	done := make(chan struct{}, 1)
	h.app.Shutdown = func() { done <- struct{}{} }
	h.mustAdmin("POST", "/api/version/shutdown", nil, 200)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown not triggered")
	}
}
