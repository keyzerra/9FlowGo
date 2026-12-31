export default {
  id: "agentastic",
  priority: 77,
  alias: "agt",
  uiAlias: "agentastic",
  display: {
    name: "Agentastic",
    icon: "terminal",
    color: "#7C3AED",
    textIcon: "AG",
    website: "https://www.agentastic.dev",
    notice: {
      text: "Free models carry no data-retention guarantee: Agentastic states zero data retention is off, so sessions may be kept or used to train models. Do not send secrets or code you may not share.",
      signupUrl: "https://www.agentastic.com/signup",
    },
  },
  category: "oauth",
  hasOAuth: true,
  authModes: ["oauth"],
  transport: {
    baseUrl: "https://api.agentastic.ai/v1/responses",
    responsesUrl: "https://api.agentastic.ai/v1/responses",
    validateUrl: "https://api.agentastic.ai/v1/user",
    modelsUrl: "https://api.agentastic.ai/v1/models",
    format: "openai-responses",
    headers: { "User-Agent": "agentastic-cli/0.28.1" },
  },
  // What the free plan serves; the rest of the catalog answers
  // "not included in this plan" until the account is paid.
  models: [
    { id: "agentastic:free", name: "Agentastic Free" },
    { id: "agentastic:fast", name: "Agentastic Fast" },
    { id: "agentastic:flash-lite", name: "Google Gemini 3.5 Flash-Lite" },
    { id: "agentastic:muse-ember", name: "Meta Muse Ember" },
    { id: "agentastic:gpt-luna", name: "OpenAI GPT-6 Luna" },
    { id: "agentastic:mistral-flash", name: "Mistral 5 Flash" },
  ],
  oauth: {
    authorizeUrl: "https://www.agentastic.com/signup",
    tokenUrl: "https://auth.agentastic.ai/auth/v1/token",
    callbackPath: "/callback",
  },
};