export default {
  id: "system-duo",
  priority: 77,
  alias: "system-duo",
  display: {
    name: "System Duo (vLLM-SR)",
    icon: "alt_route",
    color: "#2462E8",
    textIcon: "SD",
    website: "https://app.vllm-sr.ai",
    notice: {
      text: "Free, for research and evaluation only: commercial use is not allowed. Requests and answers are stored and used to train models, and parts may be published, so send nothing confidential. It picks the model itself, and at busy times refuses harder questions.",
      apiKeyUrl: "https://app.vllm-sr.ai/keys",
    },
  },
  category: "freeTier",
  authType: "apikey",
  transport: {
    baseUrl: "https://app.vllm-sr.ai/v1/chat/completions",
  },
  models: [
    { id: "vllm-sr/auto", name: "Auto" },
    { id: "vllm-sr/mobius-1-flash", name: "MOBIUS-1 Flash", kind: "systemone" },
    { id: "vllm-sr/mobius-1", name: "MOBIUS-1", kind: "systemone" },
  ],
  serviceKinds: ["llm", "systemone"],
  systemoneConfig: {
    baseUrl: "https://app.vllm-sr.ai/v1/systemone",
    authType: "apikey",
    authHeader: "bearer",
  },
};
