package catalog

import "github.com/keyzerra/9FlowGo/internal/domain/catalog"

// GitHub Copilot endpoints (open-sse/providers/registry/github.js transport).
const (
	CopilotChatURL      = "https://api.githubcopilot.com/chat/completions"
	CopilotResponsesURL = "https://api.githubcopilot.com/responses"
	CopilotMessagesURL  = "https://api.githubcopilot.com/v1/messages"
	CopilotModelsURL    = "https://api.githubcopilot.com/models"
	CopilotUsageURL     = "https://api.github.com/copilot_internal/user"
)

// copilotModels is the static Copilot catalog (registry/github.js models).
// The live /models catalog (upstream.ResolveCopilotModels) stays authoritative.
func copilotModels() []catalog.Model {
	return []catalog.Model{
		{ID: "gpt-5-mini", Name: "GPT-5 Mini"},
		{ID: "gpt-5.3-codex", Name: "GPT-5.3 Codex"},
		{ID: "gpt-5.4", Name: "GPT-5.4"},
		{ID: "gpt-5.4-mini", Name: "GPT-5.4 Mini"},
		{ID: "gpt-5.5", Name: "GPT-5.5"},
		{ID: "gpt-5.6-luna", Name: "GPT-5.6 Luna"},
		{ID: "gpt-5.6-sol", Name: "GPT-5.6 Sol"},
		{ID: "gpt-5.6-terra", Name: "GPT-5.6 Terra"},
		{ID: "gpt-6-astra", Name: "GPT-6 Astra"},
		{ID: "gpt-6-luna", Name: "GPT-6 Luna"},
		{ID: "gpt-6-sol", Name: "GPT-6 Sol"},
		{ID: "gpt-6.1-sol", Name: "GPT-6.1 Sol"},
		{ID: "gpt-6.3-astra", Name: "GPT-6.3 Astra"},
		{ID: "gpt-6.2-astra", Name: "GPT-6.2 Astra"},
		{ID: "gpt-6.2-sol", Name: "GPT-6.2 Sol"},
		{ID: "gpt-6.1-terra", Name: "GPT-6.1 Terra"},
		{ID: "mai-code-2", Name: "MAI Code 2"},
		{ID: "mai-code-2-flash", Name: "MAI Code 2 Flash"},
		{ID: "kimi-k3.1-pro", Name: "Kimi K3.1 Pro"},
		{ID: "grok-4.7", Name: "Grok 4.7"},
		{ID: "claude-fable-5", Name: "Claude Fable 5"},
		{ID: "claude-haiku-4.5", Name: "Claude Haiku 4.5"},
		{ID: "claude-haiku-5.5", Name: "Claude Haiku 5.5"},
		{ID: "claude-opus-4.8", Name: "Claude Opus 4.8"},
		{ID: "claude-opus-4.8-fast", Name: "Claude Opus 4.8 (Fast)"},
		{ID: "claude-opus-5", Name: "Claude Opus 5"},
		{ID: "claude-opus-5.5", Name: "Claude Opus 5.5"},
		{ID: "claude-sonnet-4.6", Name: "Claude Sonnet 4.6"},
		{ID: "claude-sonnet-5", Name: "Claude Sonnet 5"},
		{ID: "claude-sonnet-5.5", Name: "Claude Sonnet 5.5"},
		{ID: "gemini-3.7-flash", Name: "Gemini 3.7 Flash"},
		{ID: "gemini-3.8-flash", Name: "Gemini 3.8 Flash"},
		{ID: "gemini-4-argon", Name: "Gemini 4 Argon"},
		{ID: "kimi-k3", Name: "Kimi K3"},
		{ID: "mai-code-1.1-flash", Name: "MAI-Code-1.1-Flash"},
		{ID: "text-embedding-3-small", Name: "Text Embedding 3 Small (GitHub)", Kind: "embedding"},
		{ID: "text-embedding-ada-002", Name: "Text Embedding Ada 002 (GitHub)", Kind: "embedding"},
	}
}
