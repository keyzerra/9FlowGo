// Generates chatgpt.json from the original JS
// (9router/open-sse/executors/chatgpt.js, config/chatgpt.js).
// Run from this directory:  node gen_chatgpt.mjs > chatgpt.json
const SRC = "../../../../../../9router/open-sse";
const cfg = await import(`${SRC}/config/chatgpt.js`);
const ex = await import(`${SRC}/executors/chatgpt.js`);

const cases = [
  { name: "string-input", model: "gpt-5.6-sol", body: { input: "hi", temperature: 0.2, max_output_tokens: 50, stream: false, _hidden: 1 } },
  { name: "array-input", model: "gpt-5.6-sol", body: { input: [
    { role: "system", content: "be nice" }, { role: "user", content: "q" },
    { type: "additional_tools", role: "developer", tools: [ { type: "function", name: "f" }, { type: "web_search_preview" }, { type: "tool_search" } ] },
  ] } },
  { name: "tools-mix", model: "gpt-5.6-sol", body: { input: "q", tools: [
    { type: "function", name: "f" }, { type: "web_search" }, { type: "image_generation" },
    { type: "namespace", tools: [ { type: "custom", name: "c" } ] },
  ] } },
  { name: "empty", model: "gpt-5.6-sol", body: {} },
  { name: "bad-tools", model: "gpt-5.6-sol", body: { input: "q", tools: [ "not-an-object" ] } },
  { name: "nested-namespace", model: "gpt-5.6-sol", body: { input: "q", tools: [ { type: "namespace", tools: [ { type: "namespace", tools: [ { type: "function", name: "z" } ] } ] } ] } },
];

const out = { cases: [], scope: {}, config: {}, omitFields: null };
for (const c of cases) {
  try { out.cases.push({ name: c.name, ok: true, body: ex.prepareChatGptRequest(c.model, c.body) }); }
  catch (e) { out.cases.push({ name: c.name, ok: false, error: String(e && e.message || e) }); }
}
out.scope = {
  "chatgpt.tokens.use.direct": cfg.hasChatGptPlanScope(["chatgpt.tokens.use.direct"]),
  "other": cfg.hasChatGptPlanScope(["openid"]),
  "empty": cfg.hasChatGptPlanScope([]),
  "nonarray": cfg.hasChatGptPlanScope("chatgpt.tokens.use.direct"),
};
out.config = { clientId: cfg.CHATGPT_CLIENT_ID, authorizeUrl: cfg.CHATGPT_AUTHORIZE_URL, tokenUrl: cfg.CHATGPT_TOKEN_URL,
  scope: cfg.CHATGPT_SCOPES, resource: cfg.CHATGPT_RESOURCE, responsesUrl: cfg.CHATGPT_RESPONSES_URL,
  planScope: cfg.CHATGPT_PLAN_SCOPE, fixedPort: cfg.CHATGPT_FIXED_PORT };
process.stdout.write(JSON.stringify(out, null, 1) + "\n");
