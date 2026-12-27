// Example settings for the holder of an API key.
export const SETUP_TOOLS = [
  { value: "claude", label: "Claude Code", file: "~/.claude/settings.json" },
  { value: "codex", label: "Codex", file: "~/.codex/config.toml" },
  { value: "opencode", label: "OpenCode", file: "~/.config/opencode/opencode.json" },
  { value: "curl", label: "cURL", file: "Terminal" },
];

export function setupText(tool, baseUrl, model, key) {
  switch (tool) {
    case "claude":
      return JSON.stringify({
        env: {
          ANTHROPIC_BASE_URL: baseUrl,
          ANTHROPIC_AUTH_TOKEN: key,
          ANTHROPIC_DEFAULT_OPUS_MODEL: model,
          ANTHROPIC_DEFAULT_SONNET_MODEL: model,
          ANTHROPIC_DEFAULT_HAIKU_MODEL: model,
        },
      }, null, 2);
    case "codex":
      return `model = "${model}"
model_provider = "9flowgo"

[model_providers.9flowgo]
name = "9FlowGo"
base_url = "${baseUrl}"
wire_api = "responses"

[model_providers.9flowgo.http_headers]
Authorization = "Bearer ${key}"`;
    case "opencode":
      return JSON.stringify({
        provider: {
          "9flowgo": {
            npm: "@ai-sdk/openai-compatible",
            options: { baseURL: baseUrl, apiKey: key },
            models: { [model]: { name: model } },
          },
        },
        model: `9flowgo/${model}`,
      }, null, 2);
    default:
      return `curl ${baseUrl}/chat/completions \\
  -H "Authorization: Bearer ${key}" \\
  -H "Content-Type: application/json" \\
  -d '${JSON.stringify({ model, messages: [{ role: "user", content: "Hello" }] })}'`;
  }
}
