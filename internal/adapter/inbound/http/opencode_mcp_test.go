package http_test

import (
	"strings"
	"sync"
	"testing"
)

func TestOpenCodeMCPRoutes(t *testing.T) {
	h := newHarness(t)
	const path = "/api/cli-tools/opencode-mcp"
	count := func(v map[string]any) int { return len(v["servers"].([]any)) }
	if n := count(h.mustAdmin("GET", path, nil, 200)); n != 0 {
		t.Fatalf("%d servers in a new config", n)
	}
	// Added at the same moment, both stay.
	var wg sync.WaitGroup
	for _, in := range []map[string]any{
		{"name": "docs", "url": "https://mcp.example.com/mcp", "headers": map[string]string{"X-Key": "top-secret"}},
		{"name": "files", "command": "npx -y files-mcp"},
	} {
		wg.Go(func() { h.do("POST", path, admin, in) })
	}
	wg.Wait()
	resp, b := h.do("GET", path, admin, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"docs"`) || !strings.Contains(string(b), `"files"`) || strings.Contains(string(b), "top-secret") {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	v := h.mustAdmin("PATCH", path+"/docs", map[string]any{"enabled": false}, 200)
	if s := v["servers"].([]any)[0].(map[string]any); s["enabled"] != false {
		t.Fatalf("still on: %v", s)
	}
	h.mustAdmin("POST", path, map[string]any{"name": "docs", "url": "https://x.example"}, 400)
	h.mustAdmin("DELETE", path+"/ghost", nil, 404)
	if n := count(h.mustAdmin("DELETE", path+"/docs", nil, 200)); n != 1 {
		t.Fatalf("%d left, want 1", n)
	}
	if resp, _ := h.do("GET", path, "", nil); resp.StatusCode != 401 {
		t.Fatalf("without signing in: %d", resp.StatusCode)
	}
}
