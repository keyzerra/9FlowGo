package catalog

import (
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func freepiProvider() catalog.Provider {
	return catalog.Provider{
		ID: "freepi", Alias: "freepi", Name: "Freepi", Format: shared.FormatOpenAI,
		BaseURL: "https://api.freepi.ai/v1/chat/completions", Auth: catalog.AuthBearer,
		Models: []catalog.Model{
			{ID: "particle", Name: "Particle-1"},
			{ID: "deepseek-v4.1-flash", Name: "DeepSeek V4.1 Flash"},
			{ID: "glm-5.3-flash", Name: "GLM 5.3 Flash"},
			{ID: "gpt-oss-20b", Name: "GPT-OSS 20B"},
			{ID: "hy4-flash", Name: "Hy4 Flash"},
			{ID: "deepseek-v4-pro", Name: "DeepSeek V4 Pro (credits)"},
			{ID: "glm-5.4", Name: "GLM 5.4 (credits)"},
			{ID: "kimi-k3.1-pro", Name: "Kimi K3.1 Pro (credits)"},
			{ID: "claude-opus-5.6", Name: "Claude Opus 5.6 (credits)"},
			{ID: "claude-sonnet-5.6", Name: "Claude Sonnet 5.6 (credits)"},
			{ID: "gpt-6.3-astra", Name: "GPT-6.3 Astra (credits)"},
			{ID: "gpt-6.2-astra", Name: "GPT-6.2 Astra (credits)"},
			{ID: "gemini-4-carbon", Name: "Gemini 4 Carbon (credits)"},
		},
	}
}

func freepiAPIProvider() catalog.Provider {
	return catalog.Provider{
		ID: "freepi-api", Alias: "freepi-api", Name: "Freepi (API Key)", Format: shared.FormatOpenAI,
		BaseURL: "https://inference.freepi.ai/v1/chat/completions", Auth: catalog.AuthBearer,
		Models: []catalog.Model{{ID: "deepseek-v4.1-flash", Name: "DeepSeek V4.1 Flash"}},
	}
}
