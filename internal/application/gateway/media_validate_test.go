package gateway

import (
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

func TestCustomSystemOneModelTakesEitherShape(t *testing.T) {
	p := catalog.Provider{ID: "x"}.WithCustom([]catalog.CustomModel{{Provider: "x", ID: "mine", Type: "systemone", Upstream: "short"}})
	m, known := p.Model("mine")
	if m.Upstream != "short" {
		t.Fatalf("model %+v", m)
	}
	for _, shape := range []string{"questions", "fields"} {
		if err := validateSystemOne(map[string]any{"state": "s", shape: map[string]any{}}, m, known); err != nil {
			t.Errorf("%s: %v", shape, err)
		}
	}
	if validateSystemOne(map[string]any{"state": "s"}, m, known) == nil {
		t.Error("a body without questions or fields was accepted")
	}
}
