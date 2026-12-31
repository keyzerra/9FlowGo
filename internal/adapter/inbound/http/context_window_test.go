package http_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

type guessedWindow struct{}

func (guessedWindow) Caps(string, string) map[string]any {
	return map[string]any{"contextWindow": 128000.0}
}

// The model list of a custom provider shows the context window the provider
// reports, whatever name it uses, and a known one when it reports none.
func TestReportedContextWindow(t *testing.T) {
	h := newHarness(t)
	h.app.ModelAdmin.Caps = guessedWindow{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":"gemma-4-a","max_input_tokens":256001},{"id":"gemma-4-b","max_model_len":4097},
			{"id":"gemma-4-c","context_length":8193,"max_input_tokens":1},{"id":"gemma-4-d"}]}`)
	}))
	defer up.Close()
	node := h.mustAdmin("POST", "/api/provider-nodes", map[string]any{"type": "openai-compatible", "apiType": "chat",
		"name": "Ctx", "prefix": "ctx", "baseUrl": up.URL + "/v1"}, 201)["node"].(map[string]any)
	conn := h.mustAdmin("POST", "/api/providers", map[string]any{"provider": node["id"], "name": "a", "apiKey": "k"}, 201)["connection"].(map[string]any)
	models := h.mustAdmin("GET", "/api/providers/"+conn["id"].(string)+"/models", nil, 200)["models"].([]any)
	if len(models) != 4 {
		t.Fatalf("%v", models)
	}
	for i, want := range []float64{256001, 4097, 8193} {
		if got := models[i].(map[string]any)["contextLength"]; got != want {
			t.Errorf("model %d: %v, want %v", i, got, want)
		}
	}
	if got, _ := models[3].(map[string]any)["contextLength"].(float64); got != 128000 {
		t.Errorf("no fallback: %v", models[3])
	}
}
