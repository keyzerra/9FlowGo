package catalog

import (
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Agentastic serves OpenAI-compatible models through its own gateway. Its
// chat endpoint is the Responses API and not /v1/chat/completions: that path
// answers 404, so the format is openai-responses like grok-cli and chatgpt.
//
// Signing in is a PKCE flow whose authorize URL is a page rather than an OAuth
// endpoint, so the flow lives in outbound/oauth/agentastic_login.go.
//
// The list below is what GET /v1/models answers that the free plan actually
// serves: the other 70 models of that list answer "not included in this plan"
// until the account is paid. The whole list still arrives through the live
// catalog for an account that has those models.
const (
	AgentasticBaseURL = "https://api.agentastic.ai/v1/responses"
	AgentasticUserUA  = "agentastic-cli/0.28.1"
)

func agentasticProvider() catalog.Provider {
	return catalog.Provider{
		ID: "agentastic", Alias: "agt", Name: "Agentastic", Format: shared.FormatOpenAIResponses,
		BaseURL: AgentasticBaseURL, Auth: catalog.AuthBearer,
		Headers: map[string]string{"User-Agent": AgentasticUserUA},
		Models: []catalog.Model{
			{ID: "agentastic:free", Name: "Agentastic Free"},
			{ID: "agentastic:fast", Name: "Agentastic Fast"},
			{ID: "agentastic:flash-lite", Name: "Google Gemini 3.5 Flash-Lite"},
			{ID: "agentastic:muse-ember", Name: "Meta Muse Ember"},
			{ID: "agentastic:gpt-luna", Name: "OpenAI GPT-6 Luna"},
			{ID: "agentastic:mistral-flash", Name: "Mistral 5 Flash"},
		},
	}
}
