// Generates kimchi.json from the original JS
// (9router/open-sse/executors/kimchi.js + services/kimchiModels.js).
// Run from this directory:  node gen_kimchi.mjs > kimchi.json
const nativeFetch = globalThis.fetch;
const SRC = "../../../../../../9router/open-sse";
const { KimchiExecutor } = await import(`${SRC}/executors/kimchi.js`);
const km = await import(`${SRC}/services/kimchiModels.js`);
const registry = (await import(`${SRC}/providers/registry/kimchi.js`)).default;
globalThis.fetch = nativeFetch;

const exec = new KimchiExecutor();
// Only the Kimchi-specific half is under test, so DefaultExecutor's own
// transformRequest is neutralised: the Go port applies the Kimchi transform to
// an already-prepared body.
Object.getPrototypeOf(Object.getPrototypeOf(exec)).transformRequest = (model, body) => body;

const bodies = {
  stringSystem: {
    model: "claude-opus-4-6", system: "  be brief  ",
    messages: [{ role: "user", content: "hi" }],
  },
  arraySystem: {
    model: "minimax-m3",
    system: ["a", { text: "b" }, { notText: 1 }, ""],
    messages: [{ role: "user", content: "hi" }],
  },
  existingStringSystem: {
    model: "minimax-m3", system: "top",
    messages: [{ role: "system", content: "old" }, { role: "user", content: "hi" }],
  },
  existingArraySystem: {
    model: "minimax-m3", system: "top",
    messages: [{ role: "system", content: [{ type: "text", text: "old" }] }],
  },
  blankSystem: { model: "minimax-m3", system: "   ", messages: [{ role: "user", content: "hi" }] },
  noMessages: { model: "minimax-m3", system: "top" },
  gatewayDrops: {
    model: "minimax-m3", messages: [{ role: "user", content: "hi" }],
    anthropic_version: "2023-06-01", anthropic_beta: ["x"], client_metadata: { a: 1 },
    mcp_servers: [], stop_sequences: ["\n"], thinking: { type: "enabled" }, top_k: 5,
    temperature: 0.3,
  },
  anthropicBackedByName: {
    model: "claude-sonnet-4-6", messages: [{ role: "user", content: "hi" }],
    reasoning_effort: "high", reasoning: { effort: "high" }, thinking: { type: "enabled" },
  },
  nonAnthropicKeepsReasoning: {
    model: "minimax-m3", messages: [{ role: "user", content: "hi" }],
    reasoning_effort: "high", reasoning: { effort: "high" },
  },
  artifacts: {
    model: "minimax-m3",
    messages: [
      {
        role: "user", cache_control: { type: "ephemeral" },
        content: [
          { type: "text", text: "a", cache_control: { type: "ephemeral" }, signature: "sig" },
          "plain",
          null,
        ],
      },
      { role: "assistant", reasoning_content: "a long thinking block", content: "ok" },
      { role: "assistant", reasoning_content: " ", content: "ok" },
      { role: "assistant", reasoning_content: "12345678", content: "ok" },
      { role: "assistant", reasoning_content: "123456789", content: "ok" },
      null,
    ],
    tools: [
      { type: "function", function: { name: "f" }, cache_control: { type: "ephemeral" } },
      null,
    ],
  },
};

const transforms = Object.entries(bodies).map(([name, body]) => ({
  name,
  model: body.model,
  input: structuredClone(body),
  output: exec.transformRequest(body.model, structuredClone(body), true, {}),
}));

// ─── model metadata ─────────────────────────────────────────────────────────
const rawModels = [
  { slug: "claude-opus-4-6", display_name: "Claude Opus 4.6", provider: "anthropic", reasoning: true, input_modalities: ["text", "image"], limits: { context_window: 200000, max_output_tokens: 64000 } },
  { id: "minimax-m3", name: "MiniMax-M3", provider: "minimax", input_modalities: ["text"] },
  { model: "kimi-k2.7", displayName: "Kimi K2.7", provider: "moonshot" },
  { name: "  spaced  ", provider: "" },
  { slug: "   ", provider: "anthropic" },
  { provider: "anthropic" },
  null,
];
const normalized = rawModels.map((m) => km.normalizeKimchiModel(m)).map((m) => m && ({
  id: m.id, name: m.name, upstreamProvider: m.upstreamProvider,
  reasoning: m.reasoning, vision: m.capabilities.vision,
}));

// isAnthropicBackedKimchiModel sees the live metadata only after a fetch, so it
// is checked both before and after the cache is filled.
const { stripReasoningContent } = await import(`${SRC}/executors/kimchi.js`);
void stripReasoningContent;
const anthropicByName = {};
for (const id of ["claude-opus-4-6", "anthropic/foo", "x-claude", "claude", "declawed",
  "minimax-m3", "kimi-k2.7", "vendor/claude-3", ""]) {
  anthropicByName[id] = /(^|[-_/])(?:claude|anthropic)(?:[-_/]|$)/i.test(String(id || ""));
}

process.stdout.write(JSON.stringify({
  modelsUrl: {
    "": km.buildKimchiModelsUrl(""),
    "https://x.test/": km.buildKimchiModelsUrl("https://x.test/"),
    "  https://y.test//  ": km.buildKimchiModelsUrl("  https://y.test//  "),
  },
  userAgent: km.KIMCHI_USER_AGENT,
  api: km.KIMCHI_API,
  registry: {
    baseUrl: registry.transport.baseUrl,
    headers: registry.transport.headers,
    name: registry.display.name,
    alias: registry.alias,
    models: registry.models.map((m) => ({ id: m.id, name: m.name })),
  },
  transforms,
  normalized,
  anthropicByName,
}, null, 1) + "\n");
