package upstream

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// chatgptGolden is produced by testdata/gen_chatgpt.mjs, which runs the
// original 9router open-sse/executors/chatgpt.js and config/chatgpt.js.
type chatgptGolden struct {
	Cases []struct {
		Name  string         `json:"name"`
		OK    bool           `json:"ok"`
		Body  map[string]any `json:"body"`
		Error string         `json:"error"`
	} `json:"cases"`
	Scope map[string]bool `json:"scope"`
}

func TestChatGPTPrepareRequestGolden(t *testing.T) {
	b, err := os.ReadFile("testdata/chatgpt.json")
	if err != nil {
		t.Fatal(err)
	}
	var g chatgptGolden
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	inputs := map[string]map[string]any{
		"string-input":    {"input": "hi", "temperature": 0.2, "max_output_tokens": 50, "stream": false, "_hidden": 1},
		"array-input": {"input": []any{
			map[string]any{"role": "system", "content": "be nice"}, map[string]any{"role": "user", "content": "q"},
			map[string]any{"type": "additional_tools", "role": "developer", "tools": []any{
				map[string]any{"type": "function", "name": "f"}, map[string]any{"type": "web_search_preview"},
				map[string]any{"type": "tool_search"}}},
		}},
		"tools-mix": {"input": "q", "tools": []any{
			map[string]any{"type": "function", "name": "f"}, map[string]any{"type": "web_search"},
			map[string]any{"type": "image_generation"},
			map[string]any{"type": "namespace", "tools": []any{map[string]any{"type": "custom", "name": "c"}}},
		}},
		"empty":     {},
		"bad-tools": {"input": "q", "tools": []any{"not-an-object"}},
		"nested-namespace": {"input": "q", "tools": []any{
			map[string]any{"type": "namespace", "tools": []any{
				map[string]any{"type": "namespace", "tools": []any{map[string]any{"type": "function", "name": "z"}}}}},
		}},
	}
	for _, c := range g.Cases {
		in, ok := inputs[c.Name]
		if !ok {
			t.Fatalf("no input for golden case %q", c.Name)
		}
		got, err := prepareChatGPTRequest("gpt-5.6-sol", in)
		if c.OK {
			if err != nil {
				t.Errorf("%s: unexpected error %v", c.Name, err)
				continue
			}
			if !reflect.DeepEqual(got, c.Body) {
				t.Errorf("%s:\n got %v\nwant %v", c.Name, got, c.Body)
			}
		} else if err == nil {
			t.Errorf("%s: expected error %q, got %v", c.Name, c.Error, got)
		}
	}

	// hasChatGptPlanScope
	cases := []struct {
		name string
		val  any
	}{
		{"chatgpt.tokens.use.direct", []any{"chatgpt.tokens.use.direct"}},
		{"other", []any{"openid"}},
		{"empty", []any{}},
		{"nonarray", "chatgpt.tokens.use.direct"},
	}
	for _, c := range cases {
		if got := hasChatGPTPlanScope(c.val); got != g.Scope[c.name] {
			t.Errorf("hasChatGPTPlanScope(%v) = %v want %v", c.val, got, g.Scope[c.name])
		}
	}
}

func TestChatGPTGateAndWire(t *testing.T) {
	var gotBody map[string]any
	var gotHeader http.Header
	var gotPath string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotHeader = r.Header.Clone()
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"type\":\"response.completed\"}\n\n")
	}))
	defer up.Close()

	e := NewHTTPExecutorWithClient(up.Client())
	e.Client = &http.Client{Transport: rewriteHost{up.URL, up.Client().Transport}}
	psdJSON, _ := json.Marshal(map[string]any{"scopes": []any{"openid", "chatgpt.tokens.use.direct"}})
	call := port.UpstreamCall{
		Provider: catalog.Provider{ID: "chatgpt", Format: shared.FormatOpenAIResponses, Auth: catalog.AuthBearer,
			BaseURL: "https://api.openai.com/v1/responses", Headers: map[string]string{"User-Agent": "9flow-go"}},
		Model: "gpt-5.6-sol", Secret: "tok", Body: []byte(`{"input":"hi","temperature":0.3}`),
		Options: map[string]string{connection.OAuthPSDOptionsKey: string(psdJSON)},
	}
	resp, err := e.Execute(t.Context(), call)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.Status != 200 || gotPath != "/v1/responses" {
		t.Fatalf("status %d path %q", resp.Status, gotPath)
	}
	if gotHeader.Get("Authorization") != "Bearer tok" || gotHeader.Get("User-Agent") != "9flow-go" {
		t.Errorf("headers %v", gotHeader)
	}
	if _, ok := gotBody["temperature"]; ok {
		t.Errorf("temperature was not omitted: %v", gotBody)
	}
	if gotBody["stream"] != true || gotBody["store"] != false {
		t.Errorf("body %v", gotBody)
	}

	// Without the plan scope the hook refuses the call locally.
	noScope, _ := json.Marshal(map[string]any{"scopes": []any{"openid"}})
	call.Options = map[string]string{connection.OAuthPSDOptionsKey: string(noScope)}
	resp, err = e.Execute(t.Context(), call)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.Status != http.StatusForbidden {
		t.Errorf("no-scope status %d want 403", resp.Status)
	}
}
