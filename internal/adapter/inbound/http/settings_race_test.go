package http_test

import (
	"sync"
	"testing"
)

// Switches pressed at the same moment must all count.
func TestSettingsChangedTogether(t *testing.T) {
	h := newHarness(t)
	h.simpleSetup("http://127.0.0.1:1")
	keys := []string{"ponytailEnabled", "cavemanEnabled", "reaAllowEnabled", "ccFilterNaming"}
	for round := range 15 {
		on := round%2 == 0
		var wg sync.WaitGroup
		for i, k := range keys {
			method := []string{"PATCH", "PUT"}[i%2]
			wg.Go(func() { h.do(method, "/api/settings", admin, map[string]any{k: on}) })
		}
		wg.Wait()
		got := h.mustAdmin("GET", "/api/settings", nil, 200)
		for _, k := range keys {
			if got[k] != on {
				t.Fatalf("round %d: %s = %v, want %v", round, k, got[k], on)
			}
		}
	}
}
