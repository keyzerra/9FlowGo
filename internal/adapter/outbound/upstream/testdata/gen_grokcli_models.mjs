// Generates grokcli_models.json from the original
// 9router/open-sse/services/grokCliModels.js. Run: node gen_grokcli_models.mjs > grokcli_models.json
const nativeFetch = globalThis.fetch;
const SRC = "../../../../../../9router/open-sse";
const { parseGrokCliModels } = await import(`${SRC}/services/grokCliModels.js`);
globalThis.fetch = nativeFetch;

const cases = {
  arrayOfObjects: [{ id: "grok-4.5", display_name: "Grok 4.5", context_length: 256000 },
    { model_id: "grok-4.6", name: "Grok 4.6" }],
  arrayOfStrings: ["grok-4.5", "grok-4.5", "  "],
  dataWrapper: { data: [{ id: "grok-build" }] },
  modelsWrapper: { models: [{ slug: "grok-x", maxOutputTokens: 1024 }] },
  resultsWrapper: { results: [{ modelId: "grok-y", contextWindow: 999 }] },
  keyedObject: { "grok-a": { name: "A" }, "grok-b": {} },
  defaultsFilledIn: [{ id: "grok-build" }],
  defaultsKept: [{ id: "grok-build", context_length: 10, max_output_tokens: 20 }],
  junk: [null, 1, [], { }, { id: "" }, { name: "from-name" }],
  empty: [],
  notAList: { foo: 1 },
};
const out = Object.entries(cases).map(([name, input]) => ({
  name, input, output: parseGrokCliModels(input).map((m) => ({
    id: m.id, name: m.name,
    contextLength: m.contextLength ?? 0, maxOutputTokens: m.maxOutputTokens ?? 0,
  })),
}));
process.stdout.write(JSON.stringify({ cases: out }, null, 1) + "\n");
