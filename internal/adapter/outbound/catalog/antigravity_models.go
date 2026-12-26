package catalog

import (
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

const (
	antigravityBaseURL   = "https://daily-cloudcode-pa.googleapis.com"
	antigravityUserAgent = "antigravity/hub/2.33.0 darwin/arm64"
)

// antigravityProvider is 9router open-sse/providers/registry/antigravity.js.
// The original marks it deprecated (RISK_NOTICE): Google may ban accounts
// used outside the Antigravity IDE.
func antigravityProvider() catalog.Provider {
	return catalog.Provider{
		ID: "antigravity", Alias: "ag", Name: "Antigravity", Format: shared.FormatAntigravity,
		BaseURL: antigravityBaseURL, Auth: catalog.AuthBearer, Executor: catalog.ExecutorAntigravity,
		Headers: map[string]string{"User-Agent": antigravityUserAgent},
		Models:  antigravityModels(),
		Media: map[string]catalog.MediaConfig{
			catalog.MediaImage:      {BaseURL: antigravityBaseURL, DefaultModel: "gemini-3.1-flash-image"},
			catalog.MediaSearchChat: {Endpoint: antigravityBaseURL + "/v1internal:generateContent", DefaultModel: "gemini-2.5-flash"},
		},
	}
}

func antigravityModels() []catalog.Model {
	return []catalog.Model{
		{ID: "gemini-4-hydrogen-xhigh", Name: "Gemini 4 Hydrogen (XHigh)", Upstream: "gemini-4-hydrogen-xhigh(xhigh)"},
		{ID: "gemini-4-hydrogen-high", Name: "Gemini 4 Hydrogen (High)", Upstream: "gemini-4-hydrogen-high(high)"},
		{ID: "gemini-4-hydrogen-medium", Name: "Gemini 4 Hydrogen (Medium)", Upstream: "gemini-4-hydrogen-medium(medium)"},
		{ID: "gemini-4-hydrogen-low", Name: "Gemini 4 Hydrogen (Low)", Upstream: "gemini-4-hydrogen-low(low)"},
		{ID: "gemini-4-hydrogen", Name: "Gemini 4 Hydrogen", Upstream: "gemini-4-hydrogen-high(high)"},
		{ID: "gemini-helium-low", Name: "Gemini Helium (Low)", Upstream: "gemini-helium-low(low)"},
		{ID: "gemini-helium-medium", Name: "Gemini Helium (Medium)", Upstream: "gemini-helium-medium(medium)"},
		{ID: "gemini-helium-high", Name: "Gemini Helium (High)", Upstream: "gemini-helium-high(high)"},
		{ID: "gemini-helium-xhigh", Name: "Gemini Helium (XHigh)", Upstream: "gemini-helium-xhigh(xhigh)"},
		{ID: "gemini-helium", Name: "Gemini Helium", Upstream: "gemini-helium-high(high)"},
		{ID: "gemini-4-carbon-high", Name: "Gemini 4 Carbon (High)", Upstream: "gemini-4-carbon-high(high)"},
		{ID: "gemini-4-carbon-medium", Name: "Gemini 4 Carbon (Medium)", Upstream: "gemini-4-carbon-medium(medium)"},
		{ID: "gemini-4-carbon-low", Name: "Gemini 4 Carbon (Low)", Upstream: "gemini-4-carbon-low(low)"},
		{ID: "gemini-4-carbon", Name: "Gemini 4 Carbon", Upstream: "gemini-4-carbon-high(high)"},
		{ID: "gemini-4-argon-high", Name: "Gemini 4 Argon (High)", Upstream: "gemini-4-argon-high(high)"},
		{ID: "gemini-4-argon-medium", Name: "Gemini 4 Argon (Medium)", Upstream: "gemini-4-argon-medium(medium)"},
		{ID: "gemini-4-argon-low", Name: "Gemini 4 Argon (Low)", Upstream: "gemini-4-argon-low(low)"},
		{ID: "gemini-4-argon", Name: "Gemini 4 Argon", Upstream: "gemini-4-argon-high(high)"},
		{ID: "gemini-4-neon-xhigh", Name: "Gemini 4 Neon (XHigh)", Upstream: "gemini-4-neon-xhigh(xhigh)"},
		{ID: "gemini-4-neon-high", Name: "Gemini 4 Neon (High)", Upstream: "gemini-4-neon-high(high)"},
		{ID: "gemini-4-neon-medium", Name: "Gemini 4 Neon (Medium)", Upstream: "gemini-4-neon-medium(medium)"},
		{ID: "gemini-4-neon-low", Name: "Gemini 4 Neon (Low)", Upstream: "gemini-4-neon-low(low)"},
		{ID: "gemini-4-neon", Name: "Gemini 4 Neon", Upstream: "gemini-4-neon-high(high)"},
		{ID: "gemini-3.8-flash-high", Name: "Gemini 3.8 Flash (High)", Upstream: "gemini-3.8-flash-high(high)"},
		{ID: "gemini-3.8-flash-medium", Name: "Gemini 3.8 Flash (Medium)", Upstream: "gemini-3.8-flash-medium(medium)"},
		{ID: "gemini-3.8-flash-low", Name: "Gemini 3.8 Flash (Low)", Upstream: "gemini-3.8-flash-low(low)"},
		{ID: "gemini-3.8-flash", Name: "Gemini 3.8 Flash", Upstream: "gemini-3.8-flash-medium(medium)"},
		{ID: "gemini-3.7-flash-high", Name: "Gemini 3.7 Flash (High)", Upstream: "gemini-3.7-flash-tiered(high)"},
		{ID: "gemini-3.7-flash-medium", Name: "Gemini 3.7 Flash (Medium)", Upstream: "gemini-3.7-flash-tiered(medium)"},
		{ID: "gemini-3.7-flash-low", Name: "Gemini 3.7 Flash (Low)", Upstream: "gemini-3.7-flash-tiered(low)"},
		{ID: "gemini-3.6-flash-high", Name: "Gemini 3.6 Flash (High)", Upstream: "gemini-3.6-flash-tiered(high)"},
		{ID: "gemini-3.6-flash-medium", Name: "Gemini 3.6 Flash (Medium)", Upstream: "gemini-3.6-flash-tiered(medium)"},
		{ID: "gemini-3.6-flash-low", Name: "Gemini 3.6 Flash (Low)", Upstream: "gemini-3.6-flash-tiered(low)"},
		{ID: "gemini-3.1-pro-high", Name: "Gemini 3.1 Pro (High)", Upstream: "gemini-pro-agent"},
		{ID: "gemini-pro-agent", Name: "Gemini 3.1 Pro (High)", Upstream: "gemini-pro-agent"},
		{ID: "gemini-3.1-pro-low", Name: "Gemini 3.1 Pro (Low)", Upstream: "gemini-3.1-pro-low(low)"},
		{ID: "claude-sonnet-5-5-max", Name: "Claude Sonnet 5.5 (Max)", Upstream: "claude-sonnet-5-5-max(max)"},
		{ID: "claude-sonnet-5-5-high", Name: "Claude Sonnet 5.5 (High)", Upstream: "claude-sonnet-5-5-high(high)"},
		{ID: "claude-sonnet-5-5-medium", Name: "Claude Sonnet 5.5 (Medium)", Upstream: "claude-sonnet-5-5-medium(medium)"},
		{ID: "claude-sonnet-5-5-low", Name: "Claude Sonnet 5.5 (Low)", Upstream: "claude-sonnet-5-5-low(low)"},
		{ID: "claude-sonnet-5-5", Name: "Claude Sonnet 5.5 (Thinking)", Upstream: "claude-sonnet-5-5-medium(medium)"},
		{ID: "claude-opus-5-5-max", Name: "Claude Opus 5.5 (Max)", Upstream: "claude-opus-5-5-max(max)"},
		{ID: "claude-opus-5-5-high", Name: "Claude Opus 5.5 (High)", Upstream: "claude-opus-5-5-high(high)"},
		{ID: "claude-opus-5-5-medium", Name: "Claude Opus 5.5 (Medium)", Upstream: "claude-opus-5-5-medium(medium)"},
		{ID: "claude-opus-5-5-low", Name: "Claude Opus 5.5 (Low)", Upstream: "claude-opus-5-5-low(low)"},
		{ID: "claude-opus-5-5", Name: "Claude Opus 5.5 (Thinking)", Upstream: "claude-opus-5-5-medium(medium)"},
		{ID: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6 (Thinking)"},
		{ID: "claude-opus-4-6-thinking", Name: "Claude Opus 4.6 (Thinking)"},
		{ID: "gpt-oss-120b-medium", Name: "GPT-OSS 120B (Medium)"},
		{ID: "gemini-3.1-flash-image", Name: "Gemini 3.1 Flash (Image)", Kind: "image"},
	}
}
