package gateway

import (
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

func TestMergeLive(t *testing.T) {
	p := catalog.Provider{ID: "codex", Alias: "cx", Models: []catalog.Model{{ID: "gpt-a", Name: "A"}, {ID: "gpt-a-review", Upstream: "gpt-a"},
		{ID: "gpt-a[1m]"}, {ID: "gone"}, {ID: "gone-review", Upstream: "gone"}, {ID: "voice", Kind: "tts"}}}
	got := map[string]string{}
	for _, m := range mergeLive(p, []string{"cx/gpt-a", "gpt-new", "text-embedding-9", "gpt-new"}) {
		got[m.ID] = m.Kind
	}
	want := map[string]string{"gpt-a": "", "gpt-new": "", "text-embedding-9": "embedding", "gpt-a-review": "", "gpt-a[1m]": "", "voice": "tts"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for id, kind := range want {
		if k, ok := got[id]; !ok || k != kind {
			t.Errorf("%s: %q %v", id, k, ok)
		}
	}
}
