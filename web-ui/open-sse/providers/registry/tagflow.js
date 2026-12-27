export default {
  id: "tagflow",
  priority: 75,
  alias: "tagflow",
  display: {
    name: "TagFlow AI",
    icon: "hub",
    color: "#2B53A6",
    textIcon: "TF",
    website: "https://tagflow-ai.com",
    notice: {
      text: "TagFlow's own models. It also accepts names such as gpt-4o or claude-sonnet-4, but these are other names for its own models, so they are not listed.",
      apiKeyUrl: "https://tagflow-ai.com/api-keys",
    },
  },
  category: "apikey",
  authType: "apikey",
  transport: {
    baseUrl: "https://api.tagflow-ai.com/v1/chat/completions",
    validateUrl: "https://api.tagflow-ai.com/v1/models",
  },
  // tagflow-autocomplete-1 is left out: it only answers /v1/completions.
  models: [
    { id: "tagflow-code-27b", name: "TagFlow Code 27B" },
    { id: "tagflow-code-flash-1", name: "TagFlow Code Flash 1" },
    { id: "tagflow-code-mini-1", name: "TagFlow Code Mini 1" },
    { id: "tagflow-vlm", name: "TagFlow VLM (Vision)" },
    { id: "tagflow-embed-v1", name: "TagFlow Embed v1", kind: "embedding" },
    { id: "tagflow-image-1", name: "TagFlow Image 1", kind: "image", params: ["n", "size"] },
  ],
  serviceKinds: ["llm", "embedding", "image"],
  embeddingConfig: { baseUrl: "https://api.tagflow-ai.com/v1/embeddings" },
  imageConfig: { baseUrl: "https://api.tagflow-ai.com/v1/images/generations" },
};
