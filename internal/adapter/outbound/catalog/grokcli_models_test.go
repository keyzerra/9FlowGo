package catalog

import (
	"encoding/json"
	"os"
	"testing"
)

// Golden from ../upstream/testdata/gen_grokcli_models.mjs, which runs the
// original open-sse/services/grokCliModels.js.
func TestParseGrokCLIModels(t *testing.T) {
	b, err := os.ReadFile("../upstream/testdata/grokcli_models.json")
	if err != nil {
		t.Fatal(err)
	}
	var g struct {
		Cases []struct {
			Name   string          `json:"name"`
			Input  json.RawMessage `json:"input"`
			Output []struct {
				ID              string `json:"id"`
				Name            string `json:"name"`
				ContextLength   int64  `json:"contextLength"`
				MaxOutputTokens int64  `json:"maxOutputTokens"`
			} `json:"output"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	if len(g.Cases) == 0 {
		t.Fatal("golden holds no cases")
	}
	for _, c := range g.Cases {
		got := ParseGrokCLIModels(c.Input)
		if len(got) != len(c.Output) {
			t.Errorf("%s: got %d models %+v, want %d %+v", c.Name, len(got), got, len(c.Output), c.Output)
			continue
		}
		for i, w := range c.Output {
			if got[i].ID != w.ID || got[i].Name != w.Name ||
				got[i].ContextLength != w.ContextLength || got[i].MaxOutputTokens != w.MaxOutputTokens {
				t.Errorf("%s[%d]: got %+v want %+v", c.Name, i, got[i], w)
			}
		}
	}
	// Invalid JSON yields nothing rather than an error.
	if got := ParseGrokCLIModels([]byte("nope")); got != nil {
		t.Errorf("invalid json: %+v", got)
	}
}
