// 9FlowGo only: FreePi's API key endpoint. The GitHub sign-in is freepi.js.
const freepiApi = {
  id: "freepi-api",
  priority: 86,
  alias: "freepi-api",
  uiAlias: "freepi-api",
  display: {
    name: "Freepi (API Key)",
    icon: "key",
    color: "#3B82F6",
    textIcon: "FP",
    website: "https://freepi.ai",
    notice: {
      text: "Freepi adds its own text to every request, so prompts count about 1,400 to 3,000 extra tokens. Its API calls itself a sponsored service: check product recommendations yourself.",
    },
  },
  category: "apikey",
  authType: "apikey",
  authModes: ["apikey"],
  transport: {
    baseUrl: "https://inference.freepi.ai/v1/chat/completions",
  },
  models: [{ id: "deepseek-v4.1-flash", name: "DeepSeek V4.1 Flash" }],
};

export default freepiApi;
