package upstream

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// kimiGolden is produced by testdata/gen_kimi.mjs, which runs the original
// open-sse/services/kimi.js and config/appConstants.js.
type kimiGolden struct {
	CodePrefix           string            `json:"codePrefix"`
	PlatformBase         string            `json:"platformBase"`
	Endpoints            map[string]string `json:"endpoints"`
	PlatformKeys         map[string]bool   `json:"platformKeys"`
	HeaderKeys           []string          `json:"headerKeys"`
	HeaderPlatform       string            `json:"headerPlatform"`
	HeaderDeviceID       string            `json:"headerDeviceId"`
	HeaderFallbackPrefix string            `json:"headerFallbackPrefix"`
}

func TestKimiPlatformSwitch(t *testing.T) {
	b, err := os.ReadFile("testdata/kimi.json")
	if err != nil {
		t.Fatal(err)
	}
	var g kimiGolden
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	if g.CodePrefix != KimiCodeAPIKeyPrefix {
		t.Errorf("prefix %q want %q", KimiCodeAPIKeyPrefix, g.CodePrefix)
	}
	for key, want := range g.PlatformKeys {
		if got := IsKimiPlatformAPIKey(key); got != want {
			t.Errorf("IsKimiPlatformAPIKey(%q) = %v want %v", key, got, want)
		}
	}
	// The endpoint table and the URL the executor resolves for a platform key.
	formats := map[string]shared.Format{
		"openai": shared.FormatOpenAI, "claude": shared.FormatClaude,
		"openai-responses": shared.FormatOpenAIResponses,
	}
	// The coding transports the registry declares (catalog/transports.json).
	codingURL := map[shared.Format]string{
		shared.FormatOpenAI:          "https://api.kimi.com/coding/v1/chat/completions",
		shared.FormatClaude:          "https://api.kimi.com/coding/v1/messages?beta=true",
		shared.FormatOpenAIResponses: "https://api.kimi.com/coding/v1/responses",
	}
	for name, want := range g.Endpoints {
		f, ok := formats[name]
		if !ok {
			t.Fatalf("unknown format %q in golden", name)
		}
		if got := kimiPlatformEndpoints[f]; got != want {
			t.Errorf("endpoint %s = %q want %q", name, got, want)
		}
		got, err := resolveURL(port.UpstreamCall{
			Provider: catalog.Provider{ID: "kimi", Format: f, BaseURL: codingURL[f]},
			Secret:   "sk-platform", Model: "kimi-latest",
		})
		if err != nil || got != want {
			t.Errorf("platform key %s: %q %v want %q", name, got, err, want)
		}
	}
	// A Kimi Code key keeps the coding endpoint.
	got, err := resolveURL(port.UpstreamCall{
		Provider: catalog.Provider{ID: "kimi", Format: shared.FormatClaude, BaseURL: codingURL[shared.FormatClaude]},
		Secret:   "sk-kimi-abc", Model: "kimi-latest",
	})
	if err != nil || !strings.Contains(got, "api.kimi.com") {
		t.Errorf("code key: %q %v", got, err)
	}
}

func TestKimiHeaders(t *testing.T) {
	b, _ := os.ReadFile("testdata/kimi.json")
	var g kimiGolden
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	h := BuildKimiHeaders("  dev-1  ")
	var keys []string
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if strings.Join(keys, ",") != strings.Join(g.HeaderKeys, ",") {
		t.Errorf("header keys %v want %v", keys, g.HeaderKeys)
	}
	if h["X-Msh-Platform"] != g.HeaderPlatform || h["X-Msh-Device-Id"] != g.HeaderDeviceID {
		t.Errorf("headers %v", h)
	}
	if id := BuildKimiHeaders("")["X-Msh-Device-Id"]; !strings.HasPrefix(id, g.HeaderFallbackPrefix) {
		t.Errorf("fallback device id %q", id)
	}

	// On the wire: the coding endpoint carries the hook's headers, the Moonshot
	// platform endpoint carries none (the original clears auth.hooks there).
	var got http.Header
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{}`)
	}))
	defer up.Close()
	e := NewHTTPExecutorWithClient(up.Client())
	call := port.UpstreamCall{
		Provider: catalog.Provider{ID: "kimi", Format: shared.FormatClaude, Auth: catalog.AuthXAPIKey,
			BaseURL: "https://api.kimi.com/coding/v1/messages?beta=true"},
		Model: "kimi-latest", Secret: "sk-kimi-abc", Body: []byte(`{}`),
		Options: map[string]string{"deviceId": "dev-9"},
	}
	e.Client = &http.Client{Transport: rewriteHost{up.URL, up.Client().Transport}}
	if _, err := e.Execute(t.Context(), call); err != nil {
		t.Fatal(err)
	}
	if got.Get("X-Msh-Device-Id") != "dev-9" || got.Get("X-Msh-Platform") != "9router" {
		t.Errorf("coding headers %v", got)
	}
	call.Secret = "sk-platform"
	if _, err := e.Execute(t.Context(), call); err != nil {
		t.Fatal(err)
	}
	if got.Get("X-Msh-Device-Id") != "" {
		t.Errorf("platform request carries %q", got.Get("X-Msh-Device-Id"))
	}
}
