package http_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestTokenSaverEndToEnd(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		mu.Lock()
		bodies = append(bodies, b)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer up.Close()
	h := newHarness(t)
	key := h.simpleSetup(up.URL)
	h.mustAdmin("PUT", "/api/settings", map[string]any{"cavemanEnabled": true, "cavemanLevel": "lite",
		"customPromptEnabled": true, "customPromptConfig": map[string]any{"active": "p",
			"presets": []any{map[string]any{"name": "p", "system": "HOUSE RULES", "pairs": []any{}}}}}, 200)
	h.mustAdmin("PUT", "/api/settings", map[string]any{"cavemanLevel": "bogus"}, 400)

	if resp, b := h.chat(key, "up/m", "hi", nil); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	if resp, b := h.chat(key, "up/m", "hi", map[string]string{"X-9router-Token-Saver": "off"}); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	mu.Lock()
	defer mu.Unlock()
	sys := func(b map[string]any) string {
		m := b["messages"].([]any)[0].(map[string]any)
		if m["role"] != "system" {
			return ""
		}
		return m["content"].(string)
	}
	first, second := sys(bodies[0]), sys(bodies[1])
	if !strings.Contains(first, "HOUSE RULES") || len(first) < 200 {
		t.Fatalf("caveman + custom prompt expected, got %q", first)
	}
	if second != "HOUSE RULES" {
		t.Fatalf("opt-out keeps only the custom prompt, got %q", second)
	}
}

func TestPromptPresetSettings(t *testing.T) {
	h := newHarness(t)
	preset := func(name string, pairs ...any) map[string]any {
		return map[string]any{"name": name, "system": "S", "pairs": append([]any{}, pairs...)}
	}
	config := func(active string, presets ...any) map[string]any {
		return map[string]any{"customPromptConfig": map[string]any{"active": active, "presets": append([]any{}, presets...)}}
	}
	patch := func(body map[string]any, want int) map[string]any {
		t.Helper()
		return h.mustAdmin("PATCH", "/api/settings", body, want)
	}
	pair := map[string]any{"user": "q", "assistant": "a"}
	for msg, body := range map[string]map[string]any{
		"Invalid prompt presets":              {"customPromptConfig": nil},
		"Invalid prompt preset":               config("a", map[string]any{"name": "a", "pairs": []any{}}),
		"Enter a preset name":                 config("a ", preset("a ")),
		"Preset names must be unique":         config("a", preset("a"), preset("A")),
		"Invalid active preset":               config("z", preset("a")),
		"Complete both messages in each pair": config("a", preset("a", map[string]any{"user": "q", "assistant": " "})),
		"Invalid custom prompt settings":      {"customPromptEnabled": "yes"},
	} {
		if got := patch(body, 400); got["error"] != msg {
			t.Errorf("error %v, want %q", got["error"], msg)
		}
	}
	// The one-prompt setting of older clients is the "Default" preset.
	st := patch(map[string]any{"customPrompt": "old"}, 200)
	if c := st["customPromptConfig"].(map[string]any); c["active"] != "Default" || st["customPrompt"] != "old" {
		t.Fatalf("legacy prompt: %v", c)
	}
	many := []any{}
	for range 30 {
		many = append(many, pair)
	}
	patch(config("a", preset("a", many...), preset("b")), 200)
	st = patch(map[string]any{"customPrompt": "edited"}, 200)
	first := st["customPromptConfig"].(map[string]any)["presets"].([]any)[0].(map[string]any)
	if st["customPrompt"] != "edited" || first["system"] != "edited" || len(first["pairs"].([]any)) != 30 {
		t.Fatalf("legacy edit must keep the pairs: %v", first["system"])
	}
	patch(config("b", preset("b")), 200)
	if st := h.mustAdmin("GET", "/api/settings", nil, 200); len(st["customPromptConfig"].(map[string]any)["presets"].([]any)) != 1 {
		t.Fatal("a removed preset must go")
	}
	patch(map[string]any{"headroomEnabled": true, "headroomUrl": "localhost:1", "headroomTimeoutMs": 300000, "pxpipeMinChars": 99000000}, 200)
}
