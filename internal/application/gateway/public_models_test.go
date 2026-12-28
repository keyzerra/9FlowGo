package gateway

import (
	"context"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// What a provider gives away without an account comes from the provider.
func TestPublicModelsReplaceTheBuiltIn(t *testing.T) {
	p := catalog.Provider{ID: "oc", Alias: "oc", NoAuth: true, Models: []catalog.Model{{ID: "gone"}, {ID: "still"}, {ID: "judge", Kind: "systemone"}}}
	s := &ModelsService{PublicCatalogs: map[string]bool{"oc": true}, Public: func(context.Context, string) ([]map[string]any, error) {
		return []map[string]any{{"id": "still"}, {"id": "new-free"}}, nil
	}}
	rows := s.accountModels(t.Context(), []catalog.Provider{p}, nil)["oc"]
	ids := map[string]bool{}
	for _, m := range mergeLive(p, rowIDs(rows)) {
		ids[m.ID] = true
	}
	if ids["gone"] || !ids["still"] || !ids["new-free"] || !ids["judge"] {
		t.Errorf("%v", ids)
	}
	for id, want := range map[string]bool{"a": true, "ollama-local": false} {
		if got := s.needsNothing(catalog.Provider{ID: id, NoAuth: true}); got != want {
			t.Errorf("%s: %v", id, got)
		}
	}
	if s.needsNothing(catalog.Provider{ID: "x", NoAuth: true, Hidden: true}) || s.needsNothing(catalog.Provider{ID: "d", NoAuth: true, Hidden: true, Executor: catalog.ExecutorDevinCLI}) {
		t.Error("hidden providers and a missing Devin CLI are not offered")
	}
}
