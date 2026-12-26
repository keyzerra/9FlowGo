// Generates minimax_models.json from the original
// 9router/open-sse/services/minimaxModels.js (its merge step, driven through a
// stub fetch). Run: node gen_minimax_models.mjs > minimax_models.json
const nativeFetch = globalThis.fetch;
const SRC = "../../../../../../9router/open-sse";
const { resolveMiniMaxModels } = await import(`${SRC}/services/minimaxModels.js`);
const provider = (await import(`${SRC}/providers/registry/minimax.js`)).default;
globalThis.fetch = nativeFetch;

const reply = (data) => ({
  ok: true, status: 200, json: async () => (data === null ? {} : { data }),
});
const fail = () => ({ ok: false, status: 500, json: async () => ({}) });

const cases = {
  bothLists: {
    openai: [{ id: "MiniMax-M3", display_name: "MiniMax M3 Live" }, { id: "new-1" }],
    anthropic: [{ id: "MiniMax-M4", display_name: "M4 Anthropic" }],
  },
  openaiOnly: { openai: [{ id: "only-openai", display_name: "Only OpenAI" }], anthropic: null },
  anthropicOnly: { openai: null, anthropic: [{ id: "only-anthropic" }] },
  neither: { openai: null, anthropic: null },
  blankIds: { openai: [{ id: "   " }, { id: "", display_name: "x" }, 1, null], anthropic: null },
  nameFallsBackToStatic: { openai: [{ id: "MiniMax-M3" }], anthropic: null },
  duplicateAcrossLists: {
    openai: [{ id: "dup", display_name: "from openai" }],
    anthropic: [{ id: "dup" }],
  },
};

const out = [];
let seed = 0;
for (const [name, c] of Object.entries(cases)) {
  const stub = async (url) => {
    if (String(url).includes("/anthropic/")) return c.anthropic ? reply(c.anthropic) : fail();
    return c.openai ? reply(c.openai) : fail();
  };
  // A fresh key per case keeps the module's per-account cache out of the way.
  const result = await resolveMiniMaxModels({ apiKey: `key-${seed++}` }, stub);
  out.push({
    name, openai: c.openai, anthropic: c.anthropic,
    models: result ? result.models.map((m) => ({ id: m.id, name: m.name })) : null,
  });
}

process.stdout.write(JSON.stringify({
  static: provider.models.map((m) => ({ id: m.id, name: m.name })),
  cases: out,
}, null, 1) + "\n");
