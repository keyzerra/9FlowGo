package catalog

import (
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

func TestFreepiHasASignInAndAnAPIKeyProvider(t *testing.T) {
	urls := map[string]string{}
	for _, p := range extraProviders() {
		if p.ID == "freepi" || p.ID == "freepi-api" {
			urls[p.ID] = p.BaseURL
			if p.Auth != catalog.AuthBearer || len(p.Models) == 0 || !LiveCatalogs[p.ID] {
				t.Fatalf("%+v", p)
			}
		}
	}
	if urls["freepi"] != "https://api.freepi.ai/v1/chat/completions" ||
		urls["freepi-api"] != "https://inference.freepi.ai/v1/chat/completions" {
		t.Fatalf("%v", urls)
	}
}
