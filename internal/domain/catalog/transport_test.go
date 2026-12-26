package catalog

import (
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func TestForSource(t *testing.T) {
	p := Provider{ID: "x", Format: shared.FormatOpenAI, BaseURL: "https://x/chat", Auth: AuthBearer,
		Transports: []Transport{
			{Format: shared.FormatOpenAI, BaseURL: "https://x/chat", Auth: AuthBearer},
			{Format: shared.FormatClaude, BaseURL: "https://x/messages", URLSuffix: "?beta=true", Auth: AuthXAPIKey, Headers: map[string]string{"Anthropic-Beta": "b"}},
			{Format: shared.FormatOpenAIResponses, BaseURL: "https://x/responses", Auth: AuthBearer},
		},
		Models: []Model{
			{ID: "chat-only", SupportedFormats: []shared.Format{shared.FormatOpenAI}},
			{ID: "resp-only", SupportedFormats: []shared.Format{shared.FormatOpenAIResponses}, TargetFormat: shared.FormatOpenAIResponses},
		}}
	got := p.ForSource(shared.FormatClaude, "any")
	if got.Format != shared.FormatClaude || got.BaseURL != "https://x/messages?beta=true" || got.Auth != AuthXAPIKey || got.Headers["Anthropic-Beta"] != "b" {
		t.Fatalf("claude client: %+v", got)
	}
	if p.Headers != nil {
		t.Fatal("original provider must not change")
	}
	if got := p.ForSource(shared.FormatClaude, "chat-only"); got.Format != shared.FormatOpenAI || got.BaseURL != "https://x/chat" {
		t.Fatalf("model without claude support keeps the default: %+v", got)
	}
	if got := p.ForSource(shared.FormatOpenAI, "resp-only"); got.Format != shared.FormatOpenAIResponses {
		t.Fatalf("responses-only model uses its target transport: %+v", got)
	}
	if got := p.ForSource(shared.FormatGemini, "any"); got.Format != shared.FormatOpenAI {
		t.Fatalf("no gemini transport: default kept, got %+v", got)
	}
}
