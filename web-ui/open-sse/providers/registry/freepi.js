// 9FlowGo only: 9router has no Freepi. The server side is upstream/freepi.go
// and oauth/freepi_login.go.
export default {
  id: "freepi",
  priority: 85,
  alias: "freepi",
  uiAlias: "freepi",
  display: {
    name: "Freepi",
    icon: "terminal",
    color: "#3B82F6",
    textIcon: "FP",
    website: "https://freepi.ai",
    notice: {
      signupUrl: "https://freepi.ai",
      text: "Free models are paid for by ads, and Freepi may train on or sell free sessions. Models marked (credits) need credits bought on freepi.ai. One request per account runs at a time.",
      // Shown before the sign-in; accepting it is what consent version 4 records.
      consent: {
        text: [
          "Freepi is free. In exchange it shows ads and may use your sessions to train AI models, and may license or sell them.",
          "Do not send secrets or code you are not allowed to share on the free tier.",
          "You must be at least 13 in the US, 16 in the EEA or UK, or 18 elsewhere.",
        ],
        links: [
          { label: "Terms", url: "https://freepi.ai/terms" },
          { label: "Privacy", url: "https://freepi.ai/privacy" },
        ],
      },
    },
  },
  category: "oauth",
  authModes: ["oauth"],
  hasOAuth: true,
  transport: {
    baseUrl: "https://api.freepi.ai/v1/chat/completions",
    headers: {},
    auth: { combined: true, header: "Authorization", scheme: "bearer" },
  },
  // freeTier follows "access" in GET /client-version; a connected account brings the live value.
  models: [
    { id: "particle", name: "Particle-1", freeTier: "unlimited" },
    { id: "deepseek-v4.1-flash", name: "DeepSeek V4.1 Flash", freeTier: "unlimited" },
    { id: "glm-5.3-flash", name: "GLM 5.3 Flash", freeTier: "unlimited" },
    { id: "gpt-oss-20b", name: "GPT-OSS 20B", freeTier: "limited" },
    { id: "hy4-flash", name: "Hy4 Flash", freeTier: "limited" },
    { id: "deepseek-v4-pro", name: "DeepSeek V4 Pro (credits)" },
    { id: "glm-5.4", name: "GLM 5.4 (credits)" },
    { id: "kimi-k3.1-pro", name: "Kimi K3.1 Pro (credits)" },
    { id: "claude-opus-5.6", name: "Claude Opus 5.6 (credits)" },
    { id: "claude-sonnet-5.6", name: "Claude Sonnet 5.6 (credits)" },
    { id: "gpt-6.3-astra", name: "GPT-6.3 Astra (credits)" },
    { id: "gpt-6.2-astra", name: "GPT-6.2 Astra (credits)" },
    { id: "gemini-4-carbon", name: "Gemini 4 Carbon (credits)" },
  ],
  passthroughModels: true,
  oauth: {
    apiBaseUrl: "https://api.freepi.ai",
    initiateUrl: "https://api.freepi.ai/auth/github/device",
  },
};
