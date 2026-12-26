// Runs the original 9router MITM code (config.js, antigravityIdeVersion.js,
// handlers/*) on fixed inputs and prints golden.json. Usage:
//   node gen_golden.cjs <path to 9router> > golden.json
const path = require("path"), fs = require("fs"), os = require("os");
process.env.DATA_DIR = fs.mkdtempSync(path.join(os.tmpdir(), "mitm-golden-"));
process.env.ROUTER_API_KEY = "sk-test";
process.env.MITM_ROUTER_BASE = "http://router.test:1/";
console.error = () => {};
const src = (f) => path.join(path.resolve(process.argv[2]), "src/mitm", f);
const cfg = require(src("config.js"));
const ide = require(src("antigravityIdeVersion.js"));
const handlers = Object.fromEntries(["antigravity", "copilot", "kiro", "cursor"].map((h) => [h, require(src(`handlers/${h}.js`))]));

// getMappedModel is private to server.js: evaluate its source.
const server = fs.readFileSync(src("server.js"), "utf8");
const fn = server.slice(server.indexOf("function getMappedModel"), server.indexOf("/**\n * Forward request to real upstream."));
let aliases = null;
const getMappedModel = new Function("getMitmAlias", "MODEL_SYNONYMS", "MODEL_PATTERNS", fn + "; return getMappedModel;")(() => aliases, cfg.MODEL_SYNONYMS, cfg.MODEL_PATTERNS);

const out = { tools: [], extract: [], map: [], ide: [], intercept: [] };

for (const host of [...cfg.TARGET_HOSTS, "api2.cursor.sh:443", "example.com", ""])
  for (const url of ["/", "/v1internal:streamGenerateContent?alt=sse", "/chat/completions", "/v1/messages", "/responses", "/generateAssistantResponse", "/x/RunSSE", "/login"])
    for (const target of ["", "KiroRuntimeService.GenerateAssistantResponse"]) {
      const tool = cfg.getToolForHost(host);
      out.tools.push({ host, url, target, tool: tool || "", chat: tool ? cfg.isChatRequest(tool, { url, headers: { "x-amz-target": target } }) : false });
    }

const tiered = (level, wrap) => { const g = { generationConfig: { thinkingConfig: { thinkingLevel: level } } }; return { model: "gemini-3.7-flash-tiered", ...(wrap ? { request: g } : g) }; };
for (const [url, body] of [
  ["/v1/models/gemini-pro:generateContent", "{}"], ["/v1/models/gemini-pro:generateContent", "not json"], ["/x", ""], ["/x", "null"],
  ["/x", '{"model":"gpt-5"}'], ["/x", '{"model":"models/gemini-3.8-flash-tiered"}'], ["/v1/models/a/b", '{"model":"z"}'],
  ["/x", JSON.stringify(tiered("HIGH", true))], ["/x", JSON.stringify(tiered("low", false))], ["/x", JSON.stringify(tiered("weird", true))],
  ["/", '{"conversationState":{"currentMessage":{"userInputMessage":{"modelId":"auto"}}}}'], ["/", '{"conversationState":{}}'],
  ["/models/q", "\u0001\u0002\u0003\u0004"],
]) out.extract.push({ url, body, model: cfg.extractModel(url, Buffer.from(body)) || "" });

const names = [...new Set([...Object.keys(cfg.MODEL_SYNONYMS.antigravity), ...Object.values(cfg.MODEL_SYNONYMS.antigravity), "models/gemini-3-pro-high",
  "gemini-flash-extra-low-x", "agent-flash", "pro-low", "GEMINI-PRO-9", "opus-5.5-max", "5-5-opus-high", "sonnet-5.5-medium-x", "claude-9", "opus-3", "gpt-oss-20b",
  "gemini-3.8", "claude-sonnet-5-5-lowest", "tab_flash_lite_preview", "unknown", "auto", "simple-task", "claude-sonnet-4.5-x"])];
const sets = [
  Object.fromEntries(cfg.MODEL_PATTERNS.antigravity.map((p) => [p.alias, "p/" + p.alias])),
  { "claude-sonnet-5-5-low": "a/low", "claude-sonnet-5-5": "a/base", "gemini-3.8-flash-low": "", "gemini-3.8-flash-high": "a/high" },
  { "claude-sonnet-5-5": "a/base", "claude-sonnet-5-5-low": "a/low", auto: "b/auto" }, {}, null,
];
for (const tool of ["antigravity", "kiro", "copilot"]) for (const set of sets) {
  aliases = set;
  out.map.push({ tool, aliases: set, models: names.map((model) => ({ model, noMap: (cfg.MODEL_NO_MAP[tool] || []).some((re) => re.test(model)), mapped: getMappedModel(tool, model) || "" })) });
}

for (const [url, ua, body] of [
  ["/v1internal:generateContent", "antigravity/2.22.0", '{ "metadata": {"ideName":"antigravity","ideVersion":"1"}, "z": 1.0, "a": "\\u00e9<" }'],
  ["/v1internal:streamGenerateContent", "antigravity/hub/2.0 darwin/arm64", '{"metadata":{"ideType":"Antigravity"}}'],
  ["/v1internal:streamGenerateContent", "other/1", '{"metadata":{"ideVersion":null}}'],
  ["/v1internal:streamGenerateContent", "antigravity/1 linux/x64 b", '{"metadata":[1]}'],
  ["/v1internal:streamGenerateContent", "antigravity/1", "bad"], ["/v1internal:loadCodeAssist", "antigravity/1", '{"metadata":{"ideName":"antigravity"}}'],
]) {
  const r = ide.applyAntigravityIdeVersionOverride(Buffer.from(body), { "user-agent": ua }, url);
  out.ide.push({ url, ua, body, outUA: r.headers["user-agent"], outBody: r.bodyBuffer.toString() });
}

const sse = (...cs) => cs.map((c) => `data: ${typeof c === "string" ? c : JSON.stringify(c)}\n\n`).join("");
const d = (delta, more = {}) => ({ model: "up-model", choices: [{ index: 0, delta, finish_reason: null, ...more }] });
const kiroBody = (over = {}) => ({ conversationState: { currentMessage: { userInputMessage: { content: " hi ", modelId: "auto", ...over } } } });
const image = (format, bytes) => ({ format, source: { bytes } });
const spec = (name, more) => ({ toolSpecification: { name, ...more } });
const plain = sse(d({ role: "assistant" }), d({ content: "Hello <b>\u2028 é" }), d({}, { finish_reason: "stop" }), { choices: [], usage: { prompt_tokens: 3, completion_tokens: 4 } }, "[DONE]");
const cases = [
  ["antigravity", "/v1internal:streamGenerateContent", { project: "p", model: "gemini-pro-agent", request: { contents: [{ role: "user" }], n: 1e3 } }, 200, "text/event-stream", plain],
  ["antigravity", "/v1internal:generateContent", { model: "", request: {} }, 429, "application/json", '{"error":{"message":"slow"}}'],
  ["antigravity", "/v1internal:streamGenerateContent", "throw", 0, "", ""],
  ["antigravity", "/v1internal:generateContent", "throw", 0, "", ""],
  ["copilot", "/chat/completions", { messages: [], model: "gpt" }, 200, "text/event-stream", plain],
  ["copilot", "/v1/messages?beta=true", { messages: [] }, 200, "", "x"],
  ["copilot", "/responses", { input: "x", model: "y" }, 500, "application/json", "{}"],
  ["cursor", "/RunSSE", {}, 200, "", ""],
  ["kiro", "/", kiroBody(), 200, "text/event-stream", plain],
  ["kiro", "/", kiroBody(), 500, "application/json", '{"error":{"message":"boom"}}'],
  ["kiro", "/", kiroBody(), 200, "text/event-stream", ""],
  ["kiro", "/", { conversationState: {} }, 200, "", ""],
  ["kiro", "/", kiroBody({ content: "  ", images: [image("jpg", "QUI="), image("svg", "x"), image("PNG", "x"), image("png", ""), { format: "gif", source: { bytes: 4 } }, null, []],
    userInputMessageContext: { toolResults: [{ toolUseId: "a", content: [{ text: "1" }, { json: {} }, { text: "2" }] }, {}], tools: [spec("t1", { description: "d", inputSchema: { json: { type: "object", z: 1, a: 2 } } }), spec("t2", {}), { name: "bare" }, {}] } }),
    200, "text/event-stream", sse(d({ reasoning_content: "why" }), d({ content: "a <think>x" }), d({ content: "y</think> b " }), d({ content: "<THINKING>q</thinking>r<think>s</think>t" }), d({}, { finish_reason: "stop" }))],
  ["kiro", "/", { conversationState: { history: [
    { userInputMessage: { content: "first", userInputMessageContext: { tools: [spec("h", { description: "hist" })] } } },
    { assistantResponseMessage: { content: "", toolUses: [{ toolUseId: "u1", name: "n", input: { b: 1.0, a: "\u00e9<&>", big: 1e21, small: 1e-7 } }, { toolUseId: "u2", name: "s", input: "raw" }, { toolUseId: "u3" }] } },
    { assistantResponseMessage: { content: "ok" } }, { other: 1 }], currentMessage: { userInputMessage: { userInputMessageContext: { toolResults: [{ toolUseId: "u1", content: [{ text: "r" }] }] } } } } },
    200, "text/event-stream", sse(
      d({ tool_calls: [{ index: 0, id: "c0", function: { name: "f0", arguments: "" } }] }), d({ tool_calls: [{ index: 0, function: { arguments: '{"a":' } }] }),
      d({ tool_calls: [{ index: 10, id: "c10", function: { name: "f10", arguments: "{}" } }, { index: 2, id: "c2", function: { name: "f2" } }] }),
      d({ tool_calls: [{ index: 0, function: { arguments: "1}" } }, { function: { arguments: "z" } }, { index: 7, function: { arguments: "orphan" } }] }),
      { ...d({}, { finish_reason: "tool_calls" }), usage: { prompt_tokens: 9 } }, d({ content: "late" }))],
  ["kiro", "/", kiroBody(), 200, "text/event-stream", sse(d({ content: ["a"] }), d({ content: "x <thinking>never closed" }), "{bad", "[DONE]") + "data: " + JSON.stringify(d({ content: "dropped" }))],
  ["kiro", "/", kiroBody(), 200, "text/event-stream", "event: x\r\n: c\r\ndata:" + JSON.stringify({ model: "m", choices: [{ delta: { content: "crlf" } }] }) + "\r\n\r\n"],
];
(async () => {
  for (const [tool, url, body, status, ct, reply] of cases) {
    const raw = typeof body === "string" ? body : JSON.stringify(body);
    let sent = null;
    globalThis.fetch = async (u, init) => {
      const h = new Headers(init.headers);
      sent = { url: String(u).replace("http://router.test:1", ""), auth: h.get("authorization"), type: h.get("content-type"), kept: h.get("x-keep"), body: init.body };
      const r = new Response(reply, { status });
      if (ct) r.headers.set("content-type", ct); else r.headers.delete("content-type");
      return r;
    };
    const chunks = [], res = { headersSent: false, status: 0, headers: {},
      writeHead(s, h) { this.headersSent = true; this.status = s; this.headers = h; }, write(c) { chunks.push(Buffer.from(c)); }, end(c) { if (c) chunks.push(Buffer.from(c)); } };
    await handlers[tool].intercept({ url, headers: { host: "h", authorization: "Bearer ide", "x-keep": "1", "content-type": "a/b" } }, res, Buffer.from(raw), "mapped/model");
    out.intercept.push({ tool, url, body: raw, reply: { status, type: ct, body: reply }, sent, status: res.status,
      type: res.headers["Content-Type"] || "", accel: res.headers["X-Accel-Buffering"] || "", out: Buffer.concat(chunks).toString("base64") });
  }
  process.stdout.write(JSON.stringify(out) + "\n");
})();
