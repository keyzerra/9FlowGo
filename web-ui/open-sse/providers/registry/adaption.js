export default {
  id: "adaption",
  priority: 76,
  alias: "adaption",
  display: {
    name: "Adaption",
    icon: "blur_on",
    color: "#1A1718",
    textIcon: "AD",
    website: "https://adaptionlabs.ai",
    notice: {
      text: "Usage is paid with Adaption credits. The Free plan allows 25 requests a minute, which a coding tool reaches quickly. Its servers answer 502 at times, so a combo with another provider helps.",
      apiKeyUrl: "https://adaptionlabs.ai/app/settings?tab=api_keys",
    },
  },
  category: "apikey",
  authType: "apikey",
  transport: {
    baseUrl: "https://api.prod.adaptionlabs.ai/api/v1/chat/completions",
    validateUrl: "https://api.prod.adaptionlabs.ai/api/v1/models",
  },
  models: [
    { id: "glm-5.3-flash", name: "GLM 5.3 Flash" },
    { id: "glm-5.2", name: "GLM 5.2" },
    { id: "deepseek-v4.1-flash-1017", name: "DeepSeek V4.1 Flash" },
    { id: "qwen4-35b-a3b", name: "Qwen 4 35B A3B" },
    { id: "qwen3.5-397b", name: "Qwen 3.5 397B" },
    { id: "gemma-4-31b-it", name: "Gemma 4 31B" },
    { id: "gemma-4-26b-a4b-it", name: "Gemma 4 26B A4B" },
    { id: "nemotron-SEA-LION-v4.8-120b-a12b", name: "Nemotron SEA-LION v4.8 120B" },
    { id: "qwen-SEA-LION-v5-397b-a17b-plus", name: "Qwen SEA-LION v5 397B Plus" },
  ],
};
