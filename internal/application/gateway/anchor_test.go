package gateway

import (
	"compress/gzip"
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// The cases were recorded from 9router's anchorClaudeCache
// (../tokensaver/testdata/gen_saver.mjs).
func TestAnchorClaudeCacheMatchesReference(t *testing.T) {
	f, err := os.Open("../tokensaver/testdata/saver.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var ref struct {
		Anchor []struct{ Body, Out map[string]any }
	}
	if err := json.NewDecoder(zr).Decode(&ref); err != nil || len(ref.Anchor) == 0 {
		t.Fatal(err, len(ref.Anchor))
	}
	for i, c := range ref.Anchor {
		before, _ := json.Marshal(c.Body)
		if got := anchorClaudeCache(c.Body); !reflect.DeepEqual(got, c.Out) {
			g, _ := json.Marshal(got)
			w, _ := json.Marshal(c.Out)
			t.Errorf("case %d:\n got %s\nwant %s", i, g, w)
		}
		if after, _ := json.Marshal(c.Body); string(after) != string(before) {
			t.Errorf("case %d: the client's request was changed", i)
		}
	}
}
