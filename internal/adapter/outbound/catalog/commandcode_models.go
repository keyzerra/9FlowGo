package catalog

import (
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// commandCodeProvider is 9router open-sse/providers/registry/commandcode.js.
// The executor converts to and from the CommandCode wire, so the gateway sees
// an OpenAI provider. The model list is the offline fallback of the live
// catalog (upstream/commandcode.go).
func commandCodeProvider() catalog.Provider {
	return catalog.Provider{
		ID: "commandcode", Alias: "commandcode", Aliases: []string{"cmc"}, Name: "Command Code", Format: shared.FormatOpenAI,
		BaseURL: "https://api.commandcode.ai/alpha/generate", Auth: catalog.AuthBearer, Executor: catalog.ExecutorCommandCode,
		// Identity headers of command-code@1.96.1 buildCommandAuthHeaders().
		Headers: map[string]string{
			"User-Agent": "cli", "x-command-code-version": "1.96.1", "x-cli-environment": "production",
			"x-cli-surface": "cli", "x-taste-learning": "false",
		},
		Models: []catalog.Model{
			{ID: "deepseek/deepseek-v4-pro", Name: "DeepSeek V4 Pro"},
			{ID: "deepseek/deepseek-v4-flash", Name: "DeepSeek V4 Flash"},
			{ID: "moonshotai/Kimi-K3.1-Pro", Name: "Kimi K3.1 Pro"},
			{ID: "moonshotai/Kimi-K2.7-Code", Name: "Kimi K2.7 Code"},
			{ID: "moonshotai/Kimi-K2.7-Code-Highspeed", Name: "Kimi K2.7 Code HighSpeed"},
			{ID: "moonshotai/Kimi-K2.6", Name: "Kimi K2.6"},
			{ID: "moonshotai/Kimi-K2.5", Name: "Kimi K2.5"},
			{ID: "zai-org/GLM-5.4", Name: "GLM 5.4"},
			{ID: "zai-org/GLM-5.2", Name: "GLM 5.2"},
			{ID: "zai-org/GLM-5.2-Fast", Name: "GLM 5.2 Fast"},
			{ID: "zai-org/GLM-5.1", Name: "GLM 5.1"},
			{ID: "zai-org/GLM-5", Name: "GLM 5"},
			{ID: "MiniMaxAI/MiniMax-M3", Name: "MiniMax M3"},
			{ID: "MiniMaxAI/MiniMax-M2.7", Name: "MiniMax M2.7"},
			{ID: "MiniMaxAI/MiniMax-M2.5", Name: "MiniMax M2.5"},
			{ID: "xiaomi/mimo-v2.5-pro", Name: "MiMo V2.5 Pro"},
			{ID: "xiaomi/mimo-v2.5", Name: "MiMo V2.5"},
			{ID: "Qwen/Qwen3.6-Max-Preview", Name: "Qwen 3.6 Max Preview"},
			{ID: "Qwen/Qwen3.6-Plus", Name: "Qwen 3.6 Plus"},
			{ID: "Qwen/Qwen3.7-Max", Name: "Qwen 3.7 Max"},
			{ID: "Qwen/Qwen3.7-Plus", Name: "Qwen 3.7 Plus"},
			{ID: "stepfun/Step-3.7-Flash", Name: "Step 3.7 Flash"},
			{ID: "stepfun/Step-3.5-Flash", Name: "Step 3.5 Flash"},
			{ID: "nvidia/nemotron-3-ultra-550b-a55b", Name: "Nemotron 3 Ultra"},
			{ID: "google/gemini-4-carbon", Name: "Gemini 4 Carbon"},
			{ID: "claude-fable-5-2", Name: "Claude Fable 5.2"},
		},
	}
}
