// Generates mimofree.json from the original JS
// (9router/open-sse/executors/mimo-free.js).
// Run from this directory:  node gen_mimofree.mjs > mimofree.json
const nativeFetch = globalThis.fetch;
const SRC = "../../../../../../9router/open-sse";
const mod = await import(`${SRC}/executors/mimo-free.js`);
const registry = (await import(`${SRC}/providers/registry/mimo-free.js`)).default;
const mmf = (await import(`${SRC}/providers/registry/mmf.js`)).default;
globalThis.fetch = nativeFetch;

const t = mod.__test__;

const bodies = {
  noSystem: { model: "mimo-auto", messages: [{ role: "user", content: "hi" }] },
  alreadyMarked: {
    model: "mimo-auto",
    messages: [{ role: "system", content: `prefix ${t.MIMO_SYSTEM_MARKER} suffix` }, { role: "user", content: "hi" }],
  },
  otherSystem: {
    model: "mimo-auto",
    messages: [{ role: "system", content: "be brief" }, { role: "user", content: "hi" }],
  },
  arraySystemContent: {
    model: "mimo-auto",
    messages: [{ role: "system", content: [{ type: "text", text: t.MIMO_SYSTEM_MARKER }] }],
  },
  noMessages: { model: "mimo-auto" },
  emptyMessages: { model: "mimo-auto", messages: [] },
};
const inject = Object.entries(bodies).map(([name, body]) => ({
  name, input: structuredClone(body), output: t.injectSystemMarker(structuredClone(body)),
}));

const b64 = (o) => Buffer.from(JSON.stringify(o)).toString("base64");
const jwts = [
  ["header." + b64({ exp: 1800000000 }) + ".sig", 1800000000000],
  ["header." + b64({ exp: 0 }) + ".sig", null],
  ["header." + b64({ sub: "x" }) + ".sig", null],
  ["not-a-jwt", null],
  ["", null],
  ["a.!!!not-base64!!!.c", null],
];
// A null expiry means the fallback TTL from "now"; the generator records the
// TTL rather than a wall-clock value.
const expiries = jwts.map(([jwt, want]) => ({ jwt, expiresAt: want }));

process.stdout.write(JSON.stringify({
  marker: t.MIMO_SYSTEM_MARKER,
  bootstrapUrl: t.BOOTSTRAP_URL,
  chatUrl: t.CHAT_URL,
  sessionPrefix: t.SESSION_AFFINITY_PREFIX,
  sessionIdSample: t.generateSessionId(),
  fallbackTtlMs: t.parseJwtExp("not-a-jwt") - Date.now() >= 2999000 ? 3000000 : null,
  registry: {
    hidden: Boolean(registry.hidden), noAuth: Boolean(registry.noAuth),
    baseUrl: registry.transport.baseUrl, alias: registry.alias, name: registry.display.name,
    models: registry.models.map((m) => ({ id: m.id, name: m.name })),
  },
  mmf: {
    hidden: Boolean(mmf.hidden), baseUrl: mmf.transport.baseUrl, name: mmf.display.name,
    models: mmf.models.map((m) => ({ id: m.id, name: m.name })),
  },
  inject,
  expiries,
}, null, 1) + "\n");
