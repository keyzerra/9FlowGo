package catalog

import (
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// miniMaxCodeProvider is 9router registry/minimax-code.js (China) and
// minimax-code-global.js: one wire protocol, separate sign-ins.
func miniMaxCodeProvider(id, alias, name, host string) catalog.Provider {
	return catalog.Provider{
		ID: id, Alias: alias, Name: name, Format: shared.FormatClaude,
		BaseURL: "https://" + host + "/mavis/api/v1/llm/v1/messages", Auth: catalog.AuthBearer,
		Executor: catalog.ExecutorMiniMaxCode,
		Headers:  map[string]string{"User-Agent": "MiniMaxAgent", "X-Mavis-Agent-Id": "main"},
		Models: []catalog.Model{
			{ID: "MiniMax-M3.1-Flash-Preview", Name: "MiniMax M3.1 Flash Preview", ThinkingLevels: miniMaxCodeLevels},
			{ID: "MiniMax-M4", Name: "MiniMax M4", ThinkingLevels: miniMaxCodeLevels},
			{ID: "MiniMax-M3.1-Flash", Name: "MiniMax M3.1 Flash", ThinkingLevels: miniMaxCodeLevels},
			{ID: "MiniMax-M3", Name: "MiniMax M3", ThinkingLevels: []string{"none", "high"}},
			{ID: "MiniMax-M2.7", Name: "MiniMax M2.7", ThinkingLevels: miniMaxCodeLevels},
			{ID: "MiniMax-M2.7-highspeed", Name: "MiniMax M2.7 Highspeed", ThinkingLevels: miniMaxCodeLevels},
		},
	}
}

var miniMaxCodeLevels = []string{"low", "medium", "high", "xhigh", "max"}
