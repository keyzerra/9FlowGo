package catalog

import (
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Port of 9router open-sse/providers/registry/cursor.js: the static Cursor IDE
// entry. The live per-account catalog comes from open-sse/services/cursorModels.js
// (ported in internal/application/management/cursor_models.go).

const (
	CursorBaseURL   = "https://api2.cursor.sh"
	CursorChatPath  = "/aiserver.v1.ChatService/StreamUnifiedChatWithTools"
	CursorChatURL   = CursorBaseURL + CursorChatPath
	CursorAgentURL  = "https://agent.api5.cursor.sh"
	CursorAgentNP   = "https://agentn.api5.cursor.sh"
	CursorAPI3URL   = "https://api3.cursor.sh"
	CursorAgentPath = "/agent.v1.AgentService/Run"
	CursorModelsAPI = "/agent.v1.AgentService/GetUsableModels"
	CursorUsageURL  = "https://api2.cursor.sh/aiserver.v1.DashboardService/GetCurrentPeriodUsage"
	CursorPlanURL   = "https://api2.cursor.sh/aiserver.v1.DashboardService/GetPlanInfo"
	CursorAuthUsage = "https://api2.cursor.sh/auth/usage"
	CursorClientVer = "3.12.17"
	CursorClientTyp = "ide"
)

// cursorModels is the registry's static model list, in its order.
func cursorModels() []catalog.Model {
	return []catalog.Model{
		{ID: "default", Name: "Auto (Server Picks)"},
		{ID: "grok-4.7", Name: "Grok 4.7"},
		{ID: "grok-4.6", Name: "Grok 4.6"},
		{ID: "grok-4.5", Name: "Grok 4.5"},
		{ID: "grok-4", Name: "Grok 4"},
		{ID: "grok-3", Name: "Grok 3"},
		{ID: "grok-composer-2.5", Name: "Grok Composer 2.5"},
		{ID: "grok-composer-2", Name: "Grok Composer 2"},
		{ID: "claude-4.5-opus-high-thinking", Name: "Claude 4.5 Opus High Thinking"},
		{ID: "claude-4.5-opus-high", Name: "Claude 4.5 Opus High"},
		{ID: "claude-4.5-sonnet-thinking", Name: "Claude 4.5 Sonnet Thinking"},
		{ID: "claude-4.5-sonnet", Name: "Claude 4.5 Sonnet"},
		{ID: "claude-4.5-haiku", Name: "Claude 4.5 Haiku"},
		{ID: "claude-4.5-opus", Name: "Claude 4.5 Opus"},
		{ID: "gpt-5.2-codex", Name: "GPT 5.2 Codex"},
		{ID: "claude-4.6-opus-max", Name: "Claude 4.6 Opus Max"},
		{ID: "claude-4.6-sonnet-medium-thinking", Name: "Claude 4.6 Sonnet Medium Thinking"},
		{ID: "kimi-k2.5", Name: "Kimi K2.5"},
		{ID: "gemini-3-flash-preview", Name: "Gemini 3 Flash Preview"},
		{ID: "gpt-5.2", Name: "GPT 5.2"},
		{ID: "gpt-5.3-codex", Name: "GPT 5.3 Codex"},
	}
}

// cursorProvider is the static Cursor IDE entry.
func cursorProvider() catalog.Provider {
	return catalog.Provider{
		ID: "cursor", Alias: "cu", Name: "Cursor IDE", Format: shared.FormatCursor,
		BaseURL: CursorChatURL, Auth: catalog.AuthBearer, Executor: catalog.ExecutorCursor,
		Headers: map[string]string{
			"connect-accept-encoding":  "gzip",
			"connect-protocol-version": "1",
			"Content-Type":             "application/connect+proto",
			"User-Agent":               "connect-es/1.6.1",
		},
		Models: cursorModels(),
	}
}
