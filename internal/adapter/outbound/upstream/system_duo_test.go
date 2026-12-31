package upstream

import (
	"context"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

func TestSystemDuoSession(t *testing.T) {
	id := func(provider, session string) string {
		call := port.UpstreamCall{Provider: catalog.Provider{ID: provider}, ClientHeaders: map[string]string{}}
		if session != "" {
			call.ClientHeaders["x-claude-code-session-id"] = session
		}
		req, err := newRequest(context.Background(), "https://example.com", call)
		if err != nil {
			t.Fatal(err)
		}
		return req.Header.Get("X-Session-Id")
	}
	a, b := id("system-duo", "0b0c"), id("system-duo", "0b0d")
	if a == "" || a == b || a != id("system-duo", "0b0c") || a == "0b0c" {
		t.Errorf("%q %q", a, b)
	}
	if got := id("system-duo", "") + id("groq", "0b0c"); got != "" {
		t.Errorf("unwanted header %q", got)
	}
}
