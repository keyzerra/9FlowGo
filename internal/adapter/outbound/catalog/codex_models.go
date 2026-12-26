package catalog

import (
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// CodexCLIVersion is the client identity OpenAI's backend checks (GPT 6.3
// needs >= 0.177.0).
const CodexCLIVersion = "0.177.1"

var (
	codexLiteLevels  = []string{"low", "medium", "high", "xhigh", "max"}
	codexAstraLevels = []string{"low", "medium", "high", "xhigh", "max", "persistent"}
)

// codexProvider is 9router open-sse/providers/registry/codex.js. Its image and
// transcription models need their own handlers (imageProviders/codex.js,
// codexStt.js) and are left out until those are ported.
func codexProvider() catalog.Provider {
	return catalog.Provider{
		ID: "codex", Alias: "cx", Name: "OpenAI Codex", Format: shared.FormatOpenAIResponses,
		BaseURL: "https://chatgpt.com/backend-api/codex/responses", Auth: catalog.AuthBearer, Executor: catalog.ExecutorCodex,
		Headers: map[string]string{"originator": "codex_cli_rs", "User-Agent": "codex_cli_rs/" + CodexCLIVersion, "version": CodexCLIVersion},
		Models:  codexModels(),
	}
}

func codexModels() []catalog.Model {
	return []catalog.Model{
		{ID: "gpt-6.3-astra", Name: "GPT 6.3 Astra", ResponsesLite: true, ThinkingLevels: codexAstraLevels},
		{ID: "gpt-6.3-astra[1m]", Name: "GPT 6.3 Astra (extended context)", Upstream: "gpt-6.3-astra", ResponsesLite: true, ThinkingLevels: codexAstraLevels},
		{ID: "gpt-6.2-sol", Name: "GPT 6.2 Sol", ResponsesLite: true, ThinkingLevels: codexLiteLevels},
		{ID: "gpt-6.2-sol[1m]", Name: "GPT 6.2 Sol (extended context)", Upstream: "gpt-6.2-sol", ResponsesLite: true, ThinkingLevels: codexLiteLevels},
		{ID: "gpt-6.2-astra", Name: "GPT 6.2 Astra"},
		{ID: "gpt-6.2-astra[1m]", Name: "GPT 6.2 Astra (extended context)", Upstream: "gpt-6.2-astra"},
		{ID: "gpt-6.1-sol", Name: "GPT 6.1 Sol", ResponsesLite: true, ThinkingLevels: codexLiteLevels},
		{ID: "gpt-6.1-terra", Name: "GPT 6.1 Terra", ResponsesLite: true, ThinkingLevels: codexLiteLevels},
		{ID: "gpt-6-astra", Name: "GPT 6.0 Astra"},
		{ID: "gpt-6-astra[1m]", Name: "GPT 6.0 Astra (extended context)", Upstream: "gpt-6-astra"},
		{ID: "gpt-6-sol", Name: "GPT 6.0 Sol", ResponsesLite: true, ThinkingLevels: codexLiteLevels},
		{ID: "gpt-6-sol[1m]", Name: "GPT 6.0 Sol (extended context)", Upstream: "gpt-6-sol", ResponsesLite: true, ThinkingLevels: codexLiteLevels},
		{ID: "gpt-6-luna", Name: "GPT 6.0 Luna", ResponsesLite: true, ThinkingLevels: codexLiteLevels},
		{ID: "gpt-6-luna[1m]", Name: "GPT 6.0 Luna (extended context)", Upstream: "gpt-6-luna", ResponsesLite: true, ThinkingLevels: codexLiteLevels},
		{ID: "gpt-5.6-sol", Name: "GPT 5.6 Sol"},
		{ID: "gpt-5.6-sol[1m]", Name: "GPT 5.6 Sol (extended context)", Upstream: "gpt-5.6-sol"},
		{ID: "gpt-5.6-sol-review", Name: "GPT 5.6 Sol Review", Upstream: "gpt-5.6-sol"},
		{ID: "gpt-5.6-terra", Name: "GPT 5.6 Terra"},
		{ID: "gpt-5.6-terra[1m]", Name: "GPT 5.6 Terra (extended context)", Upstream: "gpt-5.6-terra"},
		{ID: "gpt-5.6-terra-review", Name: "GPT 5.6 Terra Review", Upstream: "gpt-5.6-terra"},
		{ID: "gpt-5.6-luna", Name: "GPT 5.6 Luna"},
		{ID: "gpt-5.6-luna[1m]", Name: "GPT 5.6 Luna (extended context)", Upstream: "gpt-5.6-luna"},
		{ID: "gpt-5.6-luna-review", Name: "GPT 5.6 Luna Review", Upstream: "gpt-5.6-luna"},
		{ID: "gpt-daybreak-blue-latest", Name: "GPT Daybreak Blue"},
		{ID: "gpt-reserve", Name: "GPT Reserve"},
		{ID: "codex-auto-review", Name: "Codex Auto Review", Upstream: "codex-auto-review"},
	}
}
