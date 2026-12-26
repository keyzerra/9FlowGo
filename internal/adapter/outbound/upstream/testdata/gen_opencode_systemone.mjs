// Generates opencode_systemone.json from the original JS:
//   open-sse/handlers/systemoneCore.js, open-sse/executors/opencode-zen.js,
//   open-sse/providers/registry/opencode.js, .../opencode-zen.js
// Run from this directory:  node gen_opencode_systemone.mjs > opencode_systemone.json
import http from "node:http";

// Importing the handler pulls in utils/proxyFetch.js, which replaces the global
// fetch with its proxy/DNS-bypass wrapper and needs the undici package. None of
// that is part of System One, so the native fetch is put back afterwards.
const nativeFetch = globalThis.fetch;

const SRC = "../../../../../../9router/open-sse";
const { handleSystemoneCore } = await import(`${SRC}/handlers/systemoneCore.js`);
const { generateSessionId, OPENCODE_SESSION_RE } = await import(`${SRC}/executors/opencode-zen.js`);
const free = (await import(`${SRC}/providers/registry/opencode.js`)).default;
const zen = (await import(`${SRC}/providers/registry/opencode-zen.js`)).default;
globalThis.fetch = nativeFetch;

const seen = [];
const server = http.createServer((req, res) => {
  let body = "";
  req.on("data", (c) => { body += c; });
  req.on("end", () => {
    seen.push({ headers: { ...req.headers }, body: JSON.parse(body || "{}") });
    res.writeHead(200, { "Content-Type": "application/json" });
    res.end(JSON.stringify({ answers: { q1: { choice: "yes" } }, usage: { input_tokens: 7, output_tokens: 2 } }));
  });
});
await new Promise((r) => server.listen(0, "127.0.0.1", r));
const url = `http://127.0.0.1:${server.address().port}/zen/v1/systemone`;

const calls = [];
for (const [provider, model, credentials] of [
  ["opencode", "jev-1.13-free", { accessToken: "public" }],
  ["opencode-zen", "jev-1.13", { apiKey: "oc_sk_test" }],
  ["opencode-zen", "jev-1.13-free", { apiKey: "oc_sk_test" }],
]) {
  const before = seen.length;
  const out = await handleSystemoneCore({
    body: { model, state: { x: 1 }, questions: { q1: "?" } },
    modelInfo: { provider, model },
    credentials: { ...credentials, providerSpecificData: { baseUrl: url } },
  });
  const got = seen[before];
  calls.push({
    provider,
    model,
    headers: got.headers,
    body: got.body,
    usage: out.usage,
    response: await out.response.json(),
  });
}
server.close();

// Session-id prefixes are deterministic for a timestamp; only the 14-char
// suffix is random.
const sessions = [0, 1, 1700000000000, 1767225600000, 2000000000000].map((ts) => [
  ts,
  generateSessionId(ts).slice(4, 16),
]);

const reg = (p) => ({
  systemoneUrl: p.systemoneConfig.baseUrl,
  systemoneHeaders: p.systemoneConfig.headers,
  systemoneModels: p.models.filter((m) => m.kind === "systemone").map((m) => ({ id: m.id, name: m.name })),
  alias: p.alias,
  name: p.display.name,
  noAuth: Boolean(p.noAuth),
});

process.stdout.write(JSON.stringify({
  sessionRE: OPENCODE_SESSION_RE.source,
  sessions,
  registry: { opencode: reg(free), "opencode-zen": reg(zen) },
  calls,
}, null, 1) + "\n");
