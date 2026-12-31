package catalog

import (
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Agentastic answers the Responses API only: /v1/chat/completions is a 404.
func TestAgentasticServesResponses(t *testing.T) {
	s, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	p, ok := s.Lookup("agentastic")
	if !ok {
		t.Fatal("agentastic is not in the catalog")
	}
	if p.BaseURL != AgentasticBaseURL || p.Format != shared.FormatOpenAIResponses {
		t.Errorf("%+v", p)
	}
	if p.Auth != catalog.AuthBearer || p.Alias != "agt" || len(p.Models) == 0 {
		t.Errorf("alias %q, %d models", p.Alias, len(p.Models))
	}
	if p.Headers["User-Agent"] != AgentasticUserUA {
		t.Errorf("User-Agent is %q", p.Headers["User-Agent"])
	}
	if !LiveCatalogs["agentastic"] {
		t.Error("its live model list is not used")
	}
}

// The sign-in is a page rather than an OAuth endpoint, so the flow has to be
// embedded for the built-in config to be found.
func TestAgentasticSignsInWithPKCE(t *testing.T) {
	oc, ok := BuiltinOAuth("agentastic")
	if !ok {
		t.Fatal("agentastic has no embedded sign-in")
	}
	if oc.AuthorizeURL != "https://www.agentastic.com/signup" {
		t.Errorf("authorizeURL is %q", oc.AuthorizeURL)
	}
	if oc.TokenURL != "https://auth.agentastic.ai/auth/v1/token" {
		t.Errorf("tokenURL is %q", oc.TokenURL)
	}
	if !oc.UsePKCE {
		t.Error("the sign-in is a PKCE flow")
	}
}
