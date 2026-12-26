package http_test

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestWebLoginRoutes(t *testing.T) {
	h := newHarness(t)

	// List providers + profiles.
	resp, b := h.do("GET", "/api/providers/web-login", admin, nil)
	var list map[string]any
	_ = json.Unmarshal(b, &list)
	if resp.StatusCode != 200 || len(list["providers"].([]any)) != 6 {
		t.Fatalf("list: %d %s", resp.StatusCode, b)
	}

	// Unknown provider status → 404.
	resp, _ = h.do("GET", "/api/providers/web-login?provider=chatgpt-web", admin, nil)
	if resp.StatusCode != 404 {
		t.Fatalf("status before start: %d", resp.StatusCode)
	}

	// Unsupported provider → 400.
	resp, _ = h.do("POST", "/api/providers/web-login", admin, map[string]any{"provider": "nope"})
	if resp.StatusCode != 400 {
		t.Fatalf("post unsupported: %d", resp.StatusCode)
	}

	// Start → 202; browser is unavailable so the session reports the source's
	// missing-Chrome error.
	resp, b = h.do("POST", "/api/providers/web-login", admin, map[string]any{"provider": "chatgpt-web"})
	var started map[string]any
	_ = json.Unmarshal(b, &started)
	if resp.StatusCode != 202 || started["profile"] != "default" {
		t.Fatalf("start: %d %s", resp.StatusCode, b)
	}
	resp, b = h.do("GET", "/api/providers/web-login?provider=chatgpt-web", admin, nil)
	var status map[string]any
	_ = json.Unmarshal(b, &status)
	if status["status"] != "error" || !strings.Contains(status["error"].(string), "Chrome/Chromium") {
		t.Fatalf("status: %s", b)
	}

	// Delete requires provider.
	resp, _ = h.do("DELETE", "/api/providers/web-login", admin, nil)
	if resp.StatusCode != 400 {
		t.Fatalf("delete missing provider: %d", resp.StatusCode)
	}
	resp, b = h.do("DELETE", "/api/providers/web-login?provider=chatgpt-web", admin, nil)
	var cancelled map[string]any
	_ = json.Unmarshal(b, &cancelled)
	if resp.StatusCode != 200 || cancelled["cancelled"] != false {
		t.Fatalf("cancel: %d %s", resp.StatusCode, b)
	}
}
