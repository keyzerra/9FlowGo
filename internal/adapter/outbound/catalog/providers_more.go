package catalog

import (
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// moreProviders are API-key (and operator-OAuth) providers ported from the
// 9router registry that need a URL scheme or quirk the generated list lacks.
// None of them sends another client's identity; OAuth client credentials, if
// wanted, come from the operator's oauth-providers.json.
func moreProviders() []catalog.Provider {
	return []catalog.Provider{
		{
			// registry/kimi.js, API-key transport. Kimi Code keys (sk-kimi-)
			// go to api.kimi.com/coding, Moonshot platform keys to
			// api.moonshot.ai (see upstream.resolveURL).
			ID: "kimi", Alias: "kimi", Aliases: []string{"kimi-coding", "kmc"}, Name: "Kimi", Format: shared.FormatClaude,
			BaseURL: KimiCodeURL, Auth: catalog.AuthXAPIKey,
			Models: []catalog.Model{
				{ID: "kimi-k3", Name: "Kimi K3"},
				{ID: "k3", Name: "Kimi K3 (Code)"},
				{ID: "k3.1-pro", Name: "Kimi K3.1 Pro (Code)"},
				{ID: "k3.1-pro-highspeed", Name: "Kimi K3.1 Pro Highspeed (Code)"},
				{ID: "kimi-for-coding", Name: "Kimi for Coding"},
				{ID: "kimi-for-coding-highspeed", Name: "Kimi for Coding Highspeed"},
				{ID: "kimi-k2.7-code", Name: "Kimi K2.7 Code"},
				{ID: "kimi-k2.7-code-highspeed", Name: "Kimi K2.7 Code Highspeed"},
				{ID: "kimi-k2.6", Name: "Kimi K2.6"},
				{ID: "kimi-k2.5", Name: "Kimi K2.5"},
				{ID: "kimi-k2.5-thinking", Name: "Kimi K2.5 Thinking"},
				{ID: "kimi-latest", Name: "Kimi Latest"},
			},
		},
		{
			// registry/opencode-go.js (OpenAI transport; API key from opencode.ai/auth).
			ID: "opencode-go", Alias: "opencode-go", Aliases: []string{"ocg"}, Name: "OpenCode Go", Format: shared.FormatOpenAI,
			BaseURL: "https://opencode.ai/inference/go/openai/v1/chat/completions", Auth: catalog.AuthBearer,
			Models: []catalog.Model{
				{ID: "deepseek-flash", Name: "DeepSeek Flash"},
				{ID: "step-5", Name: "Step 5"},
				{ID: "glm-5.4", Name: "GLM 5.4"},
				{ID: "minimax-m4", Name: "MiniMax M4"},
				{ID: "deepseek-v4.1-flash-fast", Name: "DeepSeek V4.1 Flash Fast"},
				{ID: "glm-5.3-fast", Name: "GLM 5.3 Fast"},
				{ID: "kimi-k3.1-pro-fast", Name: "Kimi K3.1 Pro Fast"},
				{ID: "glm-5.3-flash", Name: "GLM 5.3 Flash (Vision)"},
				{ID: "glm-5.3", Name: "GLM 5.3"},
				{ID: "glm-5.2", Name: "GLM 5.2"},
				{ID: "glm-5.1", Name: "GLM 5.1"},
				{ID: "glm-5", Name: "GLM 5"},
				{ID: "kimi-k2.7-code", Name: "Kimi K2.7 Code"},
				{ID: "kimi-k2.6", Name: "Kimi K2.6"},
				{ID: "kimi-k2.5", Name: "Kimi K2.5"},
				{ID: "kimi-k3", Name: "Kimi K3"},
				{ID: "kimi-k3.1-pro", Name: "Kimi K3.1 Pro"},
				{ID: "deepseek-v4-pro", Name: "DeepSeek V4 Pro"},
				{ID: "deepseek-v4-flash", Name: "DeepSeek V4 Flash"},
				{ID: "deepseek-v4-flash-vision-exp", Name: "DeepSeek V4 Flash Vision (Exp)"},
				{ID: "deepseek-v4.1-flash", Name: "DeepSeek V4.1 Flash"},
				{ID: "longcat-2.0", Name: "LongCat 2.0"},
				{ID: "mimo-v2.6-flash", Name: "MiMo V2.6 Flash"},
				{ID: "mimo-v2.6-pro", Name: "MiMo V2.6 Pro"},
				{ID: "mimo-v2.5", Name: "MiMo V2.5"},
				{ID: "mimo-v2.5-pro", Name: "MiMo V2.5 Pro"},
				{ID: "mimo-v2-pro", Name: "MiMo V2 Pro"},
				{ID: "mimo-v2-omni", Name: "MiMo V2 Omni"},
				{ID: "minimax-m3", Name: "MiniMax M3"},
				{ID: "minimax-m2.7", Name: "MiniMax M2.7"},
				{ID: "minimax-m2.5", Name: "MiniMax M2.5"},
				{ID: "space-bunny-free", Name: "Space Bunny Free"},
				{ID: "qwen3.8-max", Name: "Qwen 3.8 Max"},
				{ID: "qwen3.8-flash", Name: "Qwen 3.8 Flash"},
				{ID: "qwen3.7-max", Name: "Qwen 3.7 Max"},
				{ID: "qwen3.7-plus", Name: "Qwen 3.7 Plus"},
				{ID: "qwen3.6-plus", Name: "Qwen 3.6 Plus"},
				{ID: "qwen3.5-plus", Name: "Qwen 3.5 Plus"},
				{ID: "hy4-preview", Name: "Hy4 Preview"},
				{ID: "hy3", Name: "Hy3"},
				{ID: "hy3-preview", Name: "Hy3 Preview"},
				{ID: "omen-alpha", Name: "Omen Alpha"},
				{ID: "jev-1.14", Name: "Jev 1.14", Kind: catalog.KindSystemOne},
			},
		},
		{
			// registry/xiaomi-tokenplan.js: Token Plan keys (tp-) are bound to a cluster.
			ID: "xiaomi-tokenplan", Alias: "xiaomi-tokenplan", Aliases: []string{"xmtp"}, Name: "Xiaomi MiMo (Token Plan)", Format: shared.FormatOpenAI,
			BaseURL: "https://token-plan-sgp.xiaomimimo.com/v1/chat/completions", Auth: catalog.AuthBearer,
			Options: []string{"region"}, DefaultRegion: "sgp",
			Regions: map[string]string{
				"sgp": "https://token-plan-sgp.xiaomimimo.com/v1",
				"cn":  "https://token-plan-cn.xiaomimimo.com/v1",
				"ams": "https://token-plan-ams.xiaomimimo.com/v1",
			},
			Models: []catalog.Model{
				{ID: "mimo-v2.6-pro", Name: "MiMo V2.6 Pro"},
				{ID: "mimo-v2.6-flash", Name: "MiMo V2.6 Flash"},
				// The registry lists these media models; like the original, no
				// TTS/STT handler is bound to this provider (only xiaomi-mimo
				// has one), so they are catalog entries only.
				{ID: "mimo-v2.5-asr", Name: "MiMo V2.5 ASR", Kind: catalog.MediaSTT, Params: []string{"language"}},
				{ID: "mimo-v2.5-tts", Name: "MiMo V2.5 TTS", Kind: catalog.MediaTTS},
				{ID: "mimo-v2.5-tts-voiceclone", Name: "MiMo V2.5 TTS Voice Clone", Kind: catalog.MediaTTS},
				{ID: "mimo-v2.5-tts-voicedesign", Name: "MiMo V2.5 TTS Voice Design", Kind: catalog.MediaTTS},
			},
		},
		{
			// registry/bedrock-xai.js: Grok on Bedrock speaks Chat Completions.
			ID: "bedrock-xai", Alias: "brx", Aliases: []string{"bedrock-grok"}, Name: "AWS Bedrock (xAI)", Format: shared.FormatOpenAI,
			Executor: catalog.ExecutorBedrock, Auth: catalog.AuthBearer,
			Options: []string{"region", "accessKeyId", "sessionToken", "profile"},
			Models: []catalog.Model{
				{ID: "us.xai.grok-4.6", Name: "Grok 4.6"},
				{ID: "global.xai.grok-4.6", Name: "Grok 4.6 (global)"},
			},
		},
		{
			// registry/vertex-partner.js: partner models on the Vertex MaaS
			// OpenAI-compatible endpoint (service-account key + project).
			ID: "vertex-partner", Alias: "vertex-partner", Aliases: []string{"vxp"}, Name: "Vertex Partner", Format: shared.FormatOpenAI,
			Executor: catalog.ExecutorVertex, Auth: catalog.AuthBearer,
			Options: []string{"project"},
			Models: []catalog.Model{
				{ID: "deepseek-ai/deepseek-v3.2-maas", Name: "DeepSeek V3.2 (Vertex)"},
				{ID: "qwen/qwen3-next-80b-a3b-thinking-maas", Name: "Qwen3 Next 80B Thinking (Vertex)"},
				{ID: "qwen/qwen3-next-80b-a3b-instruct-maas", Name: "Qwen3 Next 80B Instruct (Vertex)"},
				{ID: "zai-org/glm-5-maas", Name: "GLM-5 (Vertex)"},
			},
		},
		{
			// registry/nace.js: Drex decision models (System One protocol).
			ID: "nace", Alias: "nace", Aliases: []string{"drex"}, Name: "Nace Drex", Format: shared.FormatOpenAI, Auth: catalog.AuthBearer,
			SystemOneURL: "https://console.nace.ai/v1/systemone",
			Models: []catalog.Model{
				{ID: "drex-max", Name: "Drex Max", Kind: catalog.KindSystemOne},
				{ID: "drex-v2.0", Name: "Drex 2.0", Kind: catalog.KindSystemOne},
			},
		},
		{
			// registry/v1m.js: v1m System One decision engine.
			ID: "v1m", Alias: "v1m", Aliases: []string{"systemone", "jev"}, Name: "v1m (System One)", Format: shared.FormatOpenAI, Auth: catalog.AuthBearer,
			SystemOneURL: "https://v1m.ir/v1/systemone",
			Models: []catalog.Model{
				{ID: "rev-latest", Name: "v1m Rev Latest (Calibrated)", Kind: catalog.KindSystemOne},
				{ID: "v1m-decision-engine", Name: "v1m Decision Engine", Kind: catalog.KindSystemOne},
			},
		},
		{
			// registry/cline.js: Cline account (API key, or a token from the
			// operator's OAuth config), sent with 9FlowGo's own client headers.
			ID: "cline", Alias: "cl", Name: "Cline", Format: shared.FormatOpenAI,
			BaseURL: "https://api.cline.bot/api/v1/chat/completions", Auth: catalog.AuthBearer,
			Headers: clientHeaders, Models: []catalog.Model{
				{ID: "anthropic/claude-opus-4.7", Name: "Claude Opus 4.7"},
				{ID: "anthropic/claude-sonnet-4.6", Name: "Claude Sonnet 4.6"},
				{ID: "anthropic/claude-opus-4.6", Name: "Claude Opus 4.6"},
				{ID: "openai/gpt-5.3-codex", Name: "GPT-5.3 Codex"},
				{ID: "openai/gpt-5.4", Name: "GPT-5.4"},
				{ID: "google/gemini-3.1-pro-preview", Name: "Gemini 3.1 Pro Preview"},
				{ID: "google/gemini-3.1-flash-lite-preview", Name: "Gemini 3.1 Flash Lite Preview"},
				{ID: "kwaipilot/kat-coder-pro", Name: "KAT Coder Pro"},
			},
		},
		{
			// registry/clinepass.js: ClinePass API keys (clp_...).
			ID: "clinepass", Alias: "clinepass", Name: "ClinePass", Format: shared.FormatOpenAI,
			BaseURL: "https://api.cline.bot/api/v1/chat/completions", Auth: catalog.AuthBearer,
			Headers: clientHeaders, Models: []catalog.Model{
				{ID: "cline-pass/glm-5.2", Name: "GLM-5.2 (ClinePass)"},
				{ID: "cline-pass/kimi-k2.7-code", Name: "Kimi K2.7 Code (ClinePass)"},
				{ID: "cline-pass/kimi-k2.6", Name: "Kimi K2.6 (ClinePass)"},
				{ID: "cline-pass/deepseek-v4-pro", Name: "DeepSeek V4 Pro (ClinePass)"},
				{ID: "cline-pass/deepseek-v4-flash", Name: "DeepSeek V4 Flash (ClinePass)"},
				{ID: "cline-pass/mimo-v2.5", Name: "MiMo-V2.5 (ClinePass)"},
				{ID: "cline-pass/mimo-v2.5-pro", Name: "MiMo-V2.5-Pro (ClinePass)"},
				{ID: "cline-pass/minimax-m3", Name: "MiniMax M3 (ClinePass)"},
				{ID: "cline-pass/qwen3.7-max", Name: "Qwen3.7 Max (ClinePass)"},
				{ID: "cline-pass/qwen3.7-plus", Name: "Qwen3.7 Plus (ClinePass)"},
			},
		},
		{
			// registry/kilocode.js: Kilo gateway (OpenRouter-compatible).
			ID: "kilocode", Alias: "kc", Name: "Kilo Code", Format: shared.FormatOpenAI,
			BaseURL: "https://api.kilo.ai/api/openrouter/chat/completions", Auth: catalog.AuthBearer,
			Models: []catalog.Model{
				{ID: "anthropic/claude-sonnet-4-20250514", Name: "Claude Sonnet 4"},
				{ID: "anthropic/claude-opus-4-20250514", Name: "Claude Opus 4"},
				{ID: "google/gemini-2.5-pro", Name: "Gemini 2.5 Pro"},
				{ID: "google/gemini-2.5-flash", Name: "Gemini 2.5 Flash"},
				{ID: "openai/gpt-4.1", Name: "GPT-4.1"},
				{ID: "openai/o3", Name: "o3"},
				{ID: "deepseek/deepseek-chat", Name: "DeepSeek Chat"},
				{ID: "deepseek/deepseek-reasoner", Name: "DeepSeek Reasoner"},
			},
		},
		{
			// registry/muse.js: Meta Model API (API key transport).
			ID: "muse", Alias: "muse", Aliases: []string{"muse-ai", "meta-model-api", "muse-code", "muse-subscription"}, Name: "Muse (Meta Model API)", Format: shared.FormatOpenAI,
			BaseURL: "https://api.meta.ai/v1/chat/completions", Auth: catalog.AuthBearer,
			Models: []catalog.Model{
				{ID: "muse-spark-1.3", Name: "Muse Spark 1.3"},
				{ID: "muse-ember-1.1", Name: "Muse Ember 1.1"},
				{ID: "muse-ember-1.0", Name: "Muse Ember 1.0"},
				{ID: "muse-wonder-1.0", Name: "Muse Wonder 1.0"},
				{ID: "muse-spark-1.2", Name: "Muse Spark 1.2"},
				{ID: "muse-spark-1.1", Name: "Muse Spark 1.1"},
				{ID: "muse-spark-1.3-contributor", Name: "Muse Spark 1.3 Contributor"},
				{ID: "muse-spark-1.2-contributor", Name: "Muse Spark 1.2 Contributor"},
			},
		},
		{
			// registry/chatgpt.js: "Sign in with ChatGPT" plan usage on the
			// public Responses API; the access token comes from the operator's
			// OAuth registration in oauth-providers.json.
			ID: "chatgpt", Alias: "cgt", Aliases: []string{"chatgpt-plan", "siwc"}, Name: "ChatGPT (plan)", Format: shared.FormatOpenAIResponses,
			BaseURL: "https://api.openai.com/v1/responses", Auth: catalog.AuthBearer,
			Headers: map[string]string{"User-Agent": "9flow-go"}, Models: []catalog.Model{
				{ID: "gpt-6.3-astra", Name: "GPT 6.3 Astra"},
				{ID: "gpt-6.2-sol", Name: "GPT 6.2 Sol"},
				{ID: "gpt-6.2-astra", Name: "GPT 6.2 Astra"},
				{ID: "gpt-6.1-sol", Name: "GPT 6.1 Sol"},
				{ID: "gpt-6.1-terra", Name: "GPT 6.1 Terra"},
				{ID: "gpt-6-sol", Name: "GPT 6.0 Sol"},
				{ID: "gpt-6-astra", Name: "GPT 6.0 Astra"},
				{ID: "gpt-6-luna", Name: "GPT 6.0 Luna"},
				{ID: "gpt-5.6-sol", Name: "GPT 5.6 Sol"},
				{ID: "gpt-5.6-terra", Name: "GPT 5.6 Terra"},
				{ID: "gpt-5.6-luna", Name: "GPT 5.6 Luna"},
			},
		},
		{
			// registry/glm.js (API key mode; transports in transports.json).
			ID: "glm", Alias: "glm", Aliases: []string{"zai"}, Name: "Zai GLM Coding", Format: shared.FormatClaude,
			BaseURL: "https://api.z.ai/api/anthropic/v1/messages", Auth: catalog.AuthXAPIKey,
			Models: []catalog.Model{
				{ID: "glm-5.4", Name: "GLM 5.4"},
				{ID: "glm-5.3", Name: "GLM 5.3"},
				{ID: "glm-5.3-flash", Name: "GLM 5.3 Flash (Vision)"},
				{ID: "glm-5.2", Name: "GLM 5.2"},
				{ID: "glm-5.1", Name: "GLM 5.1"},
				{ID: "glm-5-turbo", Name: "GLM 5 Turbo"},
				{ID: "glm-5", Name: "GLM 5"},
				{ID: "glm-4.7", Name: "GLM 4.7"},
				{ID: "glm-4.6v", Name: "GLM 4.6V (Vision)"},
			},
		},
		{
			// registry/opencode-zen.js (API key from opencode.ai; transports in transports.json).
			ID: "opencode-zen", Alias: "ocz", Aliases: []string{"opencode-zen"}, Name: "OpenCode Zen", Format: shared.FormatOpenAI,
			BaseURL: "https://opencode.ai/zen/v1/chat/completions", Auth: catalog.AuthBearer,
			Models: []catalog.Model{
				{ID: "claude-fable-5", Name: "Claude Fable 5"},
				{ID: "claude-opus-5", Name: "Claude Opus 5"},
				{ID: "claude-opus-4-8", Name: "Claude Opus 4.8"},
				{ID: "claude-opus-4-7", Name: "Claude Opus 4.7"},
				{ID: "claude-opus-4-6", Name: "Claude Opus 4.6"},
				{ID: "claude-opus-4-5", Name: "Claude Opus 4.5"},
				{ID: "claude-sonnet-5", Name: "Claude Sonnet 5"},
				{ID: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6"},
				{ID: "claude-sonnet-4-5", Name: "Claude Sonnet 4.5"},
				{ID: "claude-sonnet-4", Name: "Claude Sonnet 4"},
				{ID: "claude-haiku-4-5", Name: "Claude Haiku 4.5"},
				{ID: "gemini-3.6-flash", Name: "Gemini 3.6 Flash"},
				{ID: "gemini-3.8-flash", Name: "Gemini 3.8 Flash"},
				{ID: "gemini-3.7-flash", Name: "Gemini 3.7 Flash"},
				{ID: "gemini-3.5-flash-lite", Name: "Gemini 3.5 Flash Lite"},
				{ID: "gemini-3.5-flash", Name: "Gemini 3.5 Flash"},
				{ID: "gemini-3.1-pro", Name: "Gemini 3.1 Pro"},
				{ID: "gemini-3-flash", Name: "Gemini 3 Flash"},
				{ID: "gpt-6-astra", Name: "GPT 6 Astra"},
				{ID: "gpt-6.3-astra", Name: "GPT-6.3 Astra"},
				{ID: "muse-ember-1.1", Name: "Muse Ember 1.1"},
				{ID: "grok-4.7", Name: "Grok 4.7"},
				{ID: "gpt-5.6-sol", Name: "GPT 5.6 Sol"},
				{ID: "gpt-5.6-terra", Name: "GPT 5.6 Terra"},
				{ID: "gpt-5.6-luna", Name: "GPT 5.6 Luna"},
				{ID: "gpt-5.5", Name: "GPT 5.5"},
				{ID: "gpt-5.5-pro", Name: "GPT 5.5 Pro"},
				{ID: "gpt-5.4", Name: "GPT 5.4"},
				{ID: "gpt-5.4-pro", Name: "GPT 5.4 Pro"},
				{ID: "gpt-5.4-mini", Name: "GPT 5.4 Mini"},
				{ID: "gpt-5.4-nano", Name: "GPT 5.4 Nano"},
				{ID: "gpt-5.3-codex-spark", Name: "GPT 5.3 Codex Spark"},
				{ID: "gpt-5.3-codex", Name: "GPT 5.3 Codex"},
				{ID: "gpt-5.2", Name: "GPT 5.2"},
				{ID: "gpt-5.2-codex", Name: "GPT 5.2 Codex"},
				{ID: "gpt-5.1", Name: "GPT 5.1"},
				{ID: "gpt-5.1-codex-max", Name: "GPT 5.1 Codex Max"},
				{ID: "gpt-5.1-codex", Name: "GPT 5.1 Codex"},
				{ID: "gpt-5.1-codex-mini", Name: "GPT 5.1 Codex Mini"},
				{ID: "gpt-5", Name: "GPT 5"},
				{ID: "gpt-5-codex", Name: "GPT 5 Codex"},
				{ID: "gpt-5-nano", Name: "GPT 5 Nano"},
				{ID: "grok-build-0.1", Name: "Grok Build 0.1"},
				{ID: "grok-4.6", Name: "Grok 4.6"},
				{ID: "grok-4.5", Name: "Grok 4.5"},
				{ID: "muse-spark-1.3", Name: "Muse Spark 1.3"},
				{ID: "muse-spark-1.2", Name: "Muse Spark 1.2"},
				{ID: "qwen3.6-plus", Name: "Qwen 3.6 Plus"},
				{ID: "qwen3.5-plus", Name: "Qwen 3.5 Plus"},
				{ID: "amazon-ergo-1.0", Name: "Amazon Ergo 1.0"},
				{ID: "deepseek-v4.1-flash-fast", Name: "DeepSeek V4.1 Flash Fast"},
				{ID: "glm-5.3-fast", Name: "GLM 5.3 Fast"},
				{ID: "kimi-k3.1-pro-fast", Name: "Kimi K3.1 Pro Fast"},
				{ID: "deepseek-v4-pro", Name: "DeepSeek V4 Pro"},
				{ID: "deepseek-v4-flash", Name: "DeepSeek V4 Flash"},
				{ID: "deepseek-v4-flash-vision-exp", Name: "DeepSeek V4 Flash Vision Exp"},
				{ID: "glm-5.3-flash", Name: "GLM 5.3 Flash (Vision)"},
				{ID: "glm-5.3", Name: "GLM 5.3"},
				{ID: "glm-5.2", Name: "GLM 5.2"},
				{ID: "glm-5.1", Name: "GLM 5.1"},
				{ID: "glm-5", Name: "GLM 5"},
				{ID: "minimax-m3", Name: "MiniMax M3"},
				{ID: "minimax-m2.7", Name: "MiniMax M2.7"},
				{ID: "minimax-m2.5", Name: "MiniMax M2.5"},
				{ID: "kimi-k3", Name: "Kimi K3"},
				{ID: "kimi-k2.7-code", Name: "Kimi K2.7 Code"},
				{ID: "kimi-k2.6", Name: "Kimi K2.6"},
				{ID: "kimi-k2.5", Name: "Kimi K2.5"},
				{ID: "big-pickle", Name: "Big Pickle"},
				{ID: "union-alpha", Name: "Union Alpha"},
			},
		},
	}
}

// Kimi endpoints by key type.
const (
	KimiCodeURL     = "https://api.kimi.com/coding/v1/messages?beta=true"
	KimiPlatformURL = "https://api.moonshot.ai/v1/chat/completions"
)

// clientHeaders identify 9FlowGo itself to gateways that ask for a client name.
var clientHeaders = map[string]string{"User-Agent": "9flow-go", "X-Client-Type": "9flow-go", "X-Title": "9flow-go"}
