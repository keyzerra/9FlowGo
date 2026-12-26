package catalog

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// Golden from ../upstream/testdata/gen_minimax_models.mjs, which drives the
// original open-sse/services/minimaxModels.js through a stub fetch.
func TestMergeMiniMaxModels(t *testing.T) {
	b, err := os.ReadFile("../upstream/testdata/minimax_models.json")
	if err != nil {
		t.Fatal(err)
	}
	type entry struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	var g struct {
		Static []entry `json:"static"`
		Cases  []struct {
			Name      string            `json:"name"`
			OpenAI    []json.RawMessage `json:"openai"`
			Anthropic []json.RawMessage `json:"anthropic"`
			Models    []entry           `json:"models"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	if len(g.Cases) == 0 || len(g.Static) == 0 {
		t.Fatal("golden is incomplete")
	}
	static := make([]catalog.Model, 0, len(g.Static))
	for _, m := range g.Static {
		static = append(static, catalog.Model{ID: m.ID, Name: m.Name})
	}
	for _, c := range g.Cases {
		// A list the original could not fetch is nil, and so is one whose
		// entries all have a blank id.
		got := MergeMiniMaxModels(append([]catalog.Model{}, static...),
			MiniMaxLiveModels(c.OpenAI), MiniMaxLiveModels(c.Anthropic))
		if c.Models == nil {
			if got != nil {
				t.Errorf("%s: got %d models, want none", c.Name, len(got))
			}
			continue
		}
		if len(got) != len(c.Models) {
			t.Errorf("%s: got %d models, want %d", c.Name, len(got), len(c.Models))
			continue
		}
		for i, w := range c.Models {
			if got[i].ID != w.ID || got[i].Name != w.Name {
				t.Errorf("%s[%d]: got %s=%s want %s=%s", c.Name, i, got[i].ID, got[i].Name, w.ID, w.Name)
			}
		}
	}
}
