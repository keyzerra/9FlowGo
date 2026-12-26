package catalog

import (
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Port of 9router open-sse/providers/registry/claude.js.

const (
	ClaudeBaseURL = "https://api.anthropic.com/v1/messages?beta=true"
	ClaudeBeta    = "claude-code-20250219,interleaved-thinking-2025-05-14,context-management-2025-06-27,per-turn-control-2026-07-01,mid-conversation-tool-changes-2026-07-01,inline-tools-2026-09-15,advisor-tool-2026-03-01,thinking-token-count-2026-05-13,advanced-tool-use-2025-11-20,effort-2025-11-24"
)

// claudeModels is the registry's model list, in order.
func claudeModels() []catalog.Model {
	return []catalog.Model{
		{ID: "claude-fable-5-2", Name: "Claude Fable 5.2"},
		{ID: "claude-opus-5-6", Name: "Claude Opus 5.6"},
		{ID: "claude-opus-5-5", Name: "Claude Opus 5.5"},
		{ID: "claude-opus-5", Name: "Claude Opus 5"},
		{ID: "claude-fable-5", Name: "Claude Fable 5"},
		{ID: "claude-sonnet-5-6", Name: "Claude Sonnet 5.6"},
		{ID: "claude-sonnet-5-5", Name: "Claude Sonnet 5.5"},
		{ID: "claude-sonnet-5", Name: "Claude Sonnet 5"},
		{ID: "claude-haiku-5-5", Name: "Claude Haiku 5.5"},
		{ID: "claude-haiku-4-5-20251001", Name: "Claude 4.5 Haiku"},
	}
}

func claudeProvider() catalog.Provider {
	return catalog.Provider{
		ID: "claude", Alias: "cc", Name: "Claude Code", Format: shared.FormatClaude,
		BaseURL: ClaudeBaseURL, Auth: catalog.AuthXAPIKey, Executor: catalog.ExecutorClaude,
		Headers: map[string]string{
			"Anthropic-Version":                         "2023-06-01",
			"Anthropic-Beta":                            ClaudeBeta,
			"Anthropic-Dangerous-Direct-Browser-Access": "true",
			"User-Agent":                                "claude-cli/2.1.322 (external, cli)",
			"X-App":                                     "cli",
			"X-Stainless-Retry-Count":                   "0",
			"X-Stainless-Runtime-Version":               "v26.12.1",
			"X-Stainless-Package-Version":               "0.128.0",
			"X-Stainless-Runtime":                       "node",
			"X-Stainless-Lang":                          "js",
			"X-Stainless-Arch":                          "arm64",
			"X-Stainless-Os":                            "MacOS",
			"X-Stainless-Timeout":                       "600",
		},
		Models: claudeModels(),
	}
}
