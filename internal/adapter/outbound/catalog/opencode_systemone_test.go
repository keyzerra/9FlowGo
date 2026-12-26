package catalog

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// goldenPath holds the registry facts dumped from the original JS
// (open-sse/providers/registry/opencode.js and opencode-zen.js) by
// ../upstream/testdata/gen_opencode_systemone.mjs.
const goldenPath = "../upstream/testdata/opencode_systemone.json"

type registryGolden struct {
	Registry map[string]struct {
		SystemOneURL     string            `json:"systemoneUrl"`
		SystemOneHeaders map[string]string `json:"systemoneHeaders"`
		SystemOneModels  []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"systemoneModels"`
		Alias  string `json:"alias"`
		Name   string `json:"name"`
		NoAuth bool   `json:"noAuth"`
	} `json:"registry"`
}

// Wave 5: OpenCode's System One lanes must reach the built-in catalog exactly
// as the JS registry declares them.
func TestOpenCodeSystemOneCatalog(t *testing.T) {
	b, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatal(err)
	}
	var g registryGolden
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	if len(g.Registry) != 2 {
		t.Fatalf("golden holds %d providers", len(g.Registry))
	}
	cat, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range g.Registry {
		p, ok := cat.byToken[id]
		if !ok {
			t.Fatalf("provider %q missing from the catalog", id)
		}
		if p.SystemOneURL != want.SystemOneURL {
			t.Errorf("%s SystemOneURL = %q want %q", id, p.SystemOneURL, want.SystemOneURL)
		}
		if len(p.SystemOneHeaders) != len(want.SystemOneHeaders) {
			t.Errorf("%s SystemOneHeaders = %v want %v", id, p.SystemOneHeaders, want.SystemOneHeaders)
		}
		for k, v := range want.SystemOneHeaders {
			if p.SystemOneHeaders[k] != v {
				t.Errorf("%s header %s = %q want %q", id, k, p.SystemOneHeaders[k], v)
			}
		}
		if p.Name != want.Name || p.Alias != want.Alias || p.NoAuth != want.NoAuth {
			t.Errorf("%s = {%q %q noAuth=%v} want {%q %q noAuth=%v}",
				id, p.Name, p.Alias, p.NoAuth, want.Name, want.Alias, want.NoAuth)
		}
		var got []string
		for _, m := range p.Models {
			if m.Kind == catalog.KindSystemOne {
				got = append(got, m.ID+"="+m.Name)
			}
		}
		var wantIDs []string
		for _, m := range want.SystemOneModels {
			wantIDs = append(wantIDs, m.ID+"="+m.Name)
		}
		if len(got) != len(wantIDs) {
			t.Fatalf("%s System One models = %v want %v", id, got, wantIDs)
		}
		for i := range got {
			if got[i] != wantIDs[i] {
				t.Errorf("%s System One model %d = %s want %s", id, i, got[i], wantIDs[i])
			}
		}
	}
	// The other System One providers keep the endpoints they declare themselves.
	for id, want := range map[string]string{
		"ollama":        "https://ollama.com/v1/systemone",
		"nace":          "https://console.nace.ai/v1/systemone",
		"v1m":           "https://v1m.ir/v1/systemone",
		"cloudflare-ai": "https://api.cloudflare.com/client/v4/accounts/{accountId}/ai/run/{model}",
	} {
		p, ok := cat.byToken[id]
		if !ok || p.SystemOneURL != want {
			t.Errorf("%s SystemOneURL = %q want %q (found=%v)", id, p.SystemOneURL, want, ok)
		}
	}
}
