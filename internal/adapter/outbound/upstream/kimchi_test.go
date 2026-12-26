package upstream

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	catalogadapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
)

// kimchiGolden is produced by testdata/gen_kimchi.mjs, which runs the original
// open-sse/executors/kimchi.js and services/kimchiModels.js.
type kimchiGolden struct {
	ModelsURL map[string]string `json:"modelsUrl"`
	UserAgent string            `json:"userAgent"`
	API       string            `json:"api"`
	Registry  struct {
		BaseURL string            `json:"baseUrl"`
		Headers map[string]string `json:"headers"`
		Name    string            `json:"name"`
		Alias   string            `json:"alias"`
		Models  []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"models"`
	} `json:"registry"`
	Transforms []struct {
		Name   string         `json:"name"`
		Model  string         `json:"model"`
		Input  map[string]any `json:"input"`
		Output map[string]any `json:"output"`
	} `json:"transforms"`
	Normalized []*struct {
		ID               string `json:"id"`
		Name             string `json:"name"`
		UpstreamProvider string `json:"upstreamProvider"`
		Reasoning        bool   `json:"reasoning"`
		Vision           bool   `json:"vision"`
	} `json:"normalized"`
	AnthropicByName map[string]bool `json:"anthropicByName"`
}

func loadKimchiGolden(t *testing.T) kimchiGolden {
	t.Helper()
	b, err := os.ReadFile("testdata/kimchi.json")
	if err != nil {
		t.Fatal(err)
	}
	var g kimchiGolden
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	return g
}

func TestKimchiTransform(t *testing.T) {
	g := loadKimchiGolden(t)
	if len(g.Transforms) == 0 {
		t.Fatal("golden holds no transforms")
	}
	catalogadapter.ClearKimchiCatalog()
	for _, c := range g.Transforms {
		in, err := json.Marshal(c.Input)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(KimchiTransformBody(in, c.Model), &got); err != nil {
			t.Fatalf("%s: %v", c.Name, err)
		}
		if !reflect.DeepEqual(got, c.Output) {
			gj, _ := json.Marshal(got)
			wj, _ := json.Marshal(c.Output)
			t.Errorf("%s:\n got %s\nwant %s", c.Name, gj, wj)
		}
	}
	// An unparsable body is passed through untouched.
	if out := string(KimchiTransformBody([]byte("not json"), "minimax-m3")); out != "not json" {
		t.Errorf("invalid body: %q", out)
	}
}

func TestKimchiModelMetadata(t *testing.T) {
	g := loadKimchiGolden(t)
	if g.API != catalogadapter.KimchiAPI || g.UserAgent != catalogadapter.KimchiUserAgent {
		t.Errorf("api %q/%q user agent %q/%q", catalogadapter.KimchiAPI, g.API,
			catalogadapter.KimchiUserAgent, g.UserAgent)
	}
	for endpoint, want := range g.ModelsURL {
		if got := catalogadapter.BuildKimchiModelsURL(endpoint); got != want {
			t.Errorf("BuildKimchiModelsURL(%q) = %q want %q", endpoint, got, want)
		}
	}
	// normalizeKimchiModel, in the golden's order; nil means the entry is dropped.
	raws := []catalogadapter.KimchiRaw{
		{Slug: "claude-opus-4-6", DisplayName: "Claude Opus 4.6", Provider: "anthropic", Reasoning: true, InputModalities: []string{"text", "image"}},
		{ID: "minimax-m3", Name: "MiniMax-M3", Provider: "minimax", InputModalities: []string{"text"}},
		{Model: "kimi-k2.7", DisplayNameCaml: "Kimi K2.7", Provider: "moonshot"},
		{Name: "  spaced  "},
		{Slug: "   ", Provider: "anthropic"},
		{Provider: "anthropic"},
		{},
	}
	if len(raws) != len(g.Normalized) {
		t.Fatalf("golden holds %d normalized entries, test has %d", len(g.Normalized), len(raws))
	}
	for i, raw := range raws {
		got, ok := catalogadapter.NormalizeKimchiModel(raw)
		want := g.Normalized[i]
		if want == nil {
			if ok {
				t.Errorf("entry %d: got %+v want dropped", i, got)
			}
			continue
		}
		if !ok {
			t.Errorf("entry %d: dropped, want %+v", i, want)
			continue
		}
		if got.ID != want.ID || got.Name != want.Name || got.UpstreamProvider != want.UpstreamProvider ||
			got.Reasoning != want.Reasoning || got.Vision != want.Vision {
			t.Errorf("entry %d: got %+v want %+v", i, got, want)
		}
	}
}

func TestKimchiAnthropicDetection(t *testing.T) {
	g := loadKimchiGolden(t)
	catalogadapter.ClearKimchiCatalog()
	for id, want := range g.AnthropicByName {
		if got := IsAnthropicBackedKimchiModel(id); got != want {
			t.Errorf("IsAnthropicBackedKimchiModel(%q) = %v want %v", id, got, want)
		}
	}
	// Live metadata wins over the name, as in the original.
	catalogadapter.RememberKimchiModels([]catalogadapter.KimchiModel{
		{ID: "mystery-1", UpstreamProvider: "anthropic"},
	})
	defer catalogadapter.ClearKimchiCatalog()
	if !IsAnthropicBackedKimchiModel("mystery-1") || !IsAnthropicBackedKimchiModel("vendor/mystery-1") {
		t.Error("live metadata did not mark mystery-1 as Anthropic-backed")
	}
	if IsAnthropicBackedKimchiModel("mystery-2") {
		t.Error("mystery-2 should not be Anthropic-backed")
	}
}
