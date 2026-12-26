// Generates cursor.json from the original JS
// (9router/open-sse/utils/cursorChecksum.js, cursorProtobuf.js, cursorSession.js,
//  open-sse/executors/cursor.js, open-sse/services/cursorModels.js,
//  open-sse/translator/request/openai-to-cursor.js, src/lib/comboPresets.js).
// Run from this directory:  node gen_cursor.mjs > cursor.json
//
// 9router has no node_modules, so two bare specifiers are resolved by a loader
// hook instead: `uuid` to an RFC 4122 v4/v5 implementation written here (the
// algorithms are fixed by the RFC, so this does not weaken the comparison), and
// `undici` to a stub that only has to satisfy translator/concerns/image.js,
// which imports `Agent` and never constructs one on these code paths. The two
// path aliases the Next app resolves through its bundler (`@/…`, `open-sse/…`)
// are mapped to their directories.
import { registerHooks } from "node:module";
import { fileURLToPath } from "node:url";

const ROOT = fileURLToPath(new URL("../../../../../../9router/", import.meta.url));
const SRC = `${ROOT}open-sse`;

const uuidShim = `
import { createHash, randomBytes } from "node:crypto";
const parse = (u) => Buffer.from(u.replace(/-/g, ""), "hex");
const fmt = (b) => {
  const h = Buffer.from(b).toString("hex");
  return h.slice(0, 8) + "-" + h.slice(8, 12) + "-" + h.slice(12, 16) + "-" + h.slice(16, 20) + "-" + h.slice(20);
};
export function v5(name, ns) {
  const d = createHash("sha1").update(Buffer.concat([parse(ns), Buffer.from(name, "utf8")])).digest();
  const b = d.subarray(0, 16);
  b[6] = (b[6] & 0x0f) | 0x50;
  b[8] = (b[8] & 0x3f) | 0x80;
  return fmt(b);
}
v5.DNS = "6ba7b810-9dad-11d1-80b4-00c04fd430c8";
v5.URL = "6ba7b811-9dad-11d1-80b4-00c04fd430c8";
export function v4() {
  const b = randomBytes(16);
  b[6] = (b[6] & 0x0f) | 0x40;
  b[8] = (b[8] & 0x3f) | 0x80;
  return fmt(b);
}
export default { v4, v5 };
`;
const undiciShim = `
export class Agent {}
export class ProxyAgent {}
export const fetch = globalThis.fetch;
export default { Agent, ProxyAgent, fetch };
`;
const dataURL = (src) => "data:text/javascript," + encodeURIComponent(src);
const { existsSync } = await import("node:fs");
const withExt = (path) => (existsSync(path) ? path : `${path}.js`);
const uuidURL = dataURL(uuidShim);
const undiciURL = dataURL(undiciShim);
registerHooks({
  resolve(spec, ctx, next) {
    if (spec === "uuid") return { url: uuidURL, shortCircuit: true };
    if (spec === "undici") return { url: undiciURL, shortCircuit: true };
    // The Next app resolves these two aliases, and extensionless at that.
    if (spec.startsWith("@/")) return next(withExt(`${ROOT}src/${spec.slice(2)}`), ctx);
    if (spec.startsWith("open-sse/")) return next(withExt(`${SRC}/${spec.slice(9)}`), ctx);
    return next(spec, ctx);
  },
});

const nativeFetch = globalThis.fetch;
const pb = await import(`${SRC}/utils/cursorProtobuf.js`);
const ck = await import(`${SRC}/utils/cursorChecksum.js`);
const cs = await import(`${SRC}/utils/cursorSession.js`);
const cm = await import(`${SRC}/services/cursorModels.js`);
const tr = await import(`${SRC}/translator/request/openai-to-cursor.js`);
const ex = await import(`${SRC}/executors/cursor.js`);
const registry = (await import(`${SRC}/providers/registry/cursor.js`)).default;
globalThis.fetch = nativeFetch; // undo utils/proxyFetch.js patching the global

const hex = (b) => Buffer.from(b).toString("hex");
const enc = new TextEncoder();
const dec = new TextDecoder();

// ─── checksum / hashes / session id ─────────────────────────────────────────
// generateCursorChecksum reads the clock itself, so Date.now is pinned around
// each call and the pinned value travels to the Go side in the golden.
function checksumAt(machineId, nowMs) {
  const real = Date.now;
  Date.now = () => nowMs;
  try {
    return ck.generateCursorChecksum(machineId);
  } finally {
    Date.now = real;
  }
}

const checksumCases = [
  { machineId: "mid", nowMs: 0 },
  { machineId: "", nowMs: 1_000_000 },
  { machineId: "abc123", nowMs: 1_766_000_000_000 },
  { machineId: "f".repeat(64), nowMs: 1_700_123_456_789 },
  { machineId: "x", nowMs: 999_999 },
  { machineId: "y", nowMs: 4_294_967_296_000_000 }, // forces the 32-bit wrap
];
const checksums = checksumCases.map((c) => ({ ...c, checksum: checksumAt(c.machineId, c.nowMs) }));

const hashCases = ["", "tok", "héllo 🌊", "a".repeat(300)];
const hashes = hashCases.map((input) => ({
  input,
  plain: ck.generateHashed64Hex(input),
  salted: ck.generateHashed64Hex(input, "machineId"),
  sessionId: ck.generateSessionId(input),
}));

// ─── buildCursorHeaders ─────────────────────────────────────────────────────
// Only the derived headers are compared: trace id, config version and request
// id are fresh uuids on every call, and the os/arch/timezone follow the host.
const headerCases = [
  { accessToken: "jwt.body.sig", machineId: "mid-1", ghostMode: true, nowMs: 1_766_000_000_000 },
  { accessToken: "user_01::jwt.body.sig", machineId: "mid-2", ghostMode: false, nowMs: 1_766_000_000_000 },
  { accessToken: "no-machine-id", machineId: null, ghostMode: true, nowMs: 1_700_123_456_789 },
];
const headers = headerCases.map((c) => {
  const real = Date.now;
  Date.now = () => c.nowMs;
  let built;
  try {
    built = ck.buildCursorHeaders(c.accessToken, c.machineId, c.ghostMode);
  } finally {
    Date.now = real;
  }
  const picked = {};
  for (const key of [
    "authorization", "connect-accept-encoding", "connect-protocol-version", "content-type",
    "user-agent", "x-client-key", "x-cursor-checksum", "x-cursor-client-version",
    "x-cursor-client-commit", "x-cursor-client-type", "x-cursor-client-device-type",
    "x-ghost-mode", "x-session-id",
  ]) picked[key] = built[key];
  return { ...c, headers: picked };
});

// buildCursorHeaders refuses a still-encrypted token.
let encryptedTokenError = "";
try {
  ck.buildCursorHeaders(cs.CURSOR_SAFE_STORAGE_PREFIX + "abc", "mid", true);
} catch (error) {
  encryptedTokenError = error.message;
}

// ─── request encoding ───────────────────────────────────────────────────────
// encodeRequest makes its own uuids and reads process/clock for the metadata,
// so those are decoded back out of the produced bytes and handed to the Go
// builder, which takes them as parameters.
function fieldsOf(buf) {
  const out = [];
  let off = 0;
  while (off < buf.length) {
    const [num, wire, value, next] = pb.decodeField(buf, off);
    if (num === null || next === off) break;
    out.push([num, wire, value]);
    off = next;
  }
  return out;
}
function firstBytes(buf, field) {
  for (const [num, wire, value] of fieldsOf(buf)) if (num === field && wire === 2) return value;
  return null;
}
function readRequestIds(framed) {
  const payload = Buffer.from(framed).subarray(5);
  const request = firstBytes(payload, 1); // StreamUnifiedChatRequestWithTools.request
  const messageIds = [];
  let conversationId = "";
  let meta = null;
  for (const [num, wire, value] of fieldsOf(request)) {
    if (num === 30 && wire === 2) {
      messageIds.push(dec.decode(firstBytes(value, 1)));
    } else if (num === 23 && wire === 2) {
      conversationId = dec.decode(value);
    } else if (num === 26 && wire === 2) {
      meta = {
        platform: dec.decode(firstBytes(value, 1) || new Uint8Array()),
        arch: dec.decode(firstBytes(value, 2) || new Uint8Array()),
        version: dec.decode(firstBytes(value, 3) || new Uint8Array()),
        cwd: dec.decode(firstBytes(value, 4) || new Uint8Array()),
        timestamp: dec.decode(firstBytes(value, 5) || new Uint8Array()),
      };
    }
  }
  return { messageIds, conversationId, meta };
}

const toolSchema = {
  type: "object",
  properties: { path: { type: "string" }, lines: { type: "number" } },
  required: ["path"],
};
const requestCases = [
  { name: "plain", messages: [{ role: "user", content: "hi" }], model: "gpt-5.2", tools: [], reasoningEffort: null, forceAgentMode: false },
  {
    name: "unicodeAndHistory",
    messages: [
      { role: "user", content: "héllo 🌊" },
      { role: "assistant", content: "sure" },
      { role: "user", content: "again" },
    ],
    model: "claude-4.5-sonnet", tools: [], reasoningEffort: "medium", forceAgentMode: false,
  },
  {
    name: "withTools",
    messages: [{ role: "user", content: "read it" }],
    model: "claude-4.5-opus-high-thinking",
    tools: [{ type: "function", function: { name: "Read", description: "read a file", parameters: toolSchema } }],
    reasoningEffort: "high", forceAgentMode: false,
  },
  {
    name: "forceAgentNoTools",
    messages: [{ role: "user", content: "go" }], model: "default", tools: [],
    reasoningEffort: "low", forceAgentMode: true,
  },
  {
    name: "toolResults",
    messages: [
      { role: "user", content: "run" },
      {
        role: "assistant", content: "",
        tool_results: [
          { tool_call_id: "call_1\nmc_42", tool_name: "mcp__fs__Read", raw_args: '{"path":"a"}', result_content: "ok" },
          { tool_name: "Write", result: "written", tool_index: 3 },
        ],
      },
    ],
    model: "gpt-5.2", tools: [{ function: { name: "Read" } }], reasoningEffort: null, forceAgentMode: false,
  },
  {
    name: "mixedAssistantSplit",
    messages: [
      { role: "user", content: "x" },
      {
        role: "assistant", content: "calling",
        tool_calls: [{ id: "call_a", function: { name: "Read", arguments: "{}" } }],
        tool_results: [{ tool_call_id: "call_a", tool_name: "Read", result_content: "r" }],
      },
    ],
    model: "gpt-5.2", tools: [], reasoningEffort: null, forceAgentMode: false,
  },
  {
    name: "mixedAssistantNoSplit",
    messages: [
      {
        role: "assistant", content: "calling",
        tool_calls: [{ id: "call_b", function: { name: "Read", arguments: "{}" } }],
        tool_results: [{ tool_call_id: "call_b", tool_name: "Read", result_content: "r" }],
      },
      { role: "assistant", content: "", tool_results: [{ tool_call_id: "call_b", tool_name: "Read", result_content: "r" }] },
    ],
    model: "gpt-5.2", tools: [], reasoningEffort: null, forceAgentMode: false,
  },
  {
    name: "arrayContent",
    messages: [{ role: "user", content: [{ type: "text", text: "dropped" }] }],
    model: "gpt-5.2", tools: [], reasoningEffort: null, forceAgentMode: false,
  },
];
const requests = requestCases.map((c) => {
  const framed = pb.generateCursorBody(c.messages, c.model, c.tools, c.reasoningEffort, c.forceAgentMode);
  return { ...c, ...readRequestIds(framed), framed: hex(framed) };
});

// ─── tool-result request frame ──────────────────────────────────────────────
const toolResultCases = [
  { tool_call_id: "call_1", tool_name: "mcp_custom_Write", result_content: "done" },
  { tool_call_id: "call_2\nmc_7", tool_name: "mcp_fs_Read", result_content: "" },
  { tool_call_id: "", tool_name: "Plain", result_content: "x" },
  { tool_call_id: "call_3", tool_name: "", result_content: "y" },
];
const toolResults = toolResultCases.map((c) => ({ input: c, framed: hex(pb.generateToolResultBody(c)) }));

// ─── response decoding ──────────────────────────────────────────────────────
function varint(v) {
  const out = [];
  let x = v >>> 0;
  while (x > 0x7f) { out.push((x & 0x7f) | 0x80); x >>>= 7; }
  out.push(x & 0x7f);
  return Uint8Array.from(out);
}
const cat = (...parts) => Uint8Array.from(parts.flatMap((p) => [...p]));
const lenField = (num, payload) => cat(varint((num << 3) | 2), varint(payload.length), payload);
const varField = (num, value) => cat(varint(num << 3), varint(value));
const textOf = (s) => enc.encode(s);

const textFrame = (s) => lenField(2, lenField(1, textOf(s)));
const thinkFrame = (s) => lenField(2, lenField(25, lenField(1, textOf(s))));
const textAndThinkFrame = (t, k) => lenField(2, cat(lenField(1, textOf(t)), lenField(25, lenField(1, textOf(k)))));
const toolFrame = (id, name, args, isLast) => lenField(1, cat(
  lenField(3, textOf(id)),
  lenField(9, textOf(name)),
  lenField(10, textOf(args)),
  ...(isLast === undefined ? [] : [varField(11, isLast ? 1 : 0)]),
));
const toolFrameMcp = (id, name, nested, args, isLast) => lenField(1, cat(
  lenField(3, textOf(id)),
  lenField(9, textOf(name)),
  varField(11, isLast ? 1 : 0),
  lenField(27, lenField(1, cat(lenField(1, textOf(nested)), lenField(3, textOf(args))))),
));

const responseCases = {
  text: textFrame("hello"),
  textUnicode: textFrame("héllo 🌊"),
  textEmpty: textFrame(""),
  thinking: thinkFrame("pondering"),
  textAndThinking: textAndThinkFrame("out", "think"),
  toolCall: toolFrame("call_1", "mcp_custom_Read", '{"a":1}', true),
  toolCallMultilineId: toolFrame("call_1\nmc_9", "mcp_custom_Read", "{}", false),
  toolCallNoArgs: toolFrame("call_2", "mcp_custom_Read", ""),
  toolCallMcpParams: toolFrameMcp("call_3", "mcp_custom_Read", "Read", '{"path":"x"}', true),
  toolCallNoName: toolFrame("call_4", "", "{}", true),
  toolCallNoId: toolFrame("", "mcp_custom_Read", "{}", true),
  empty: new Uint8Array(0),
  unknownField: varField(7, 9),
  bothToolAndText: cat(toolFrame("call_5", "mcp_custom_Read", "{}", true), textFrame("ignored")),
};
const responses = Object.entries(responseCases).map(([name, payload]) => {
  const r = pb.extractTextFromResponse(payload);
  return {
    name, payload: hex(payload),
    text: r.text, thinking: r.thinking,
    toolCall: r.toolCall ? { id: r.toolCall.id, name: r.toolCall.function.name, arguments: r.toolCall.function.arguments, isLast: r.toolCall.isLast } : null,
  };
});

// ─── connect frame parsing ──────────────────────────────────────────────────
const zlib = await import("node:zlib");
const framed = (flags, payload) => {
  const out = new Uint8Array(5 + payload.length);
  out[0] = flags;
  new DataView(out.buffer).setUint32(1, payload.length, false);
  out.set(payload, 5);
  return out;
};
const frameCases = {
  plain: framed(0, textOf("abc")),
  gzip: framed(1, new Uint8Array(zlib.gzipSync(Buffer.from("compressed")))),
  gzipBroken: framed(1, textOf("not gzip at all")),
  short: Uint8Array.from([0, 0, 0]),
  truncated: Uint8Array.from([0, 0, 0, 0, 10, 1, 2]),
  zeroLength: framed(0, new Uint8Array(0)),
};
const frames = Object.entries(frameCases).map(([name, buf]) => {
  const parsed = pb.parseConnectRPCFrame(buf);
  return {
    name, input: hex(buf),
    parsed: parsed ? { flags: parsed.flags, length: parsed.length, payload: hex(parsed.payload), consumed: parsed.consumed } : null,
  };
});

// ─── google.protobuf.Value + agent MCP ──────────────────────────────────────
const agentValueCases = {
  null: null,
  true: true,
  false: false,
  zero: 0,
  number: 3.5,
  negative: -17.25,
  string: "héllo 🌊",
  emptyString: "",
  emptyList: [],
  list: [1, "a", false, null],
  emptyStruct: {},
  // One key only: a Go map has no insertion order, so multi-key structs are
  // compared through decodeAgentValue instead of byte for byte.
  struct: { k: "v" },
  nestedStruct: { a: { b: [1, 2] } },
};
const agentValues = Object.entries(agentValueCases).map(([name, value]) => {
  const encoded = pb.encodeAgentValue(value);
  return { name, value, encoded: hex(encoded), decoded: pb.decodeAgentValue(encoded) };
});

const mcpToolCases = [
  [],
  [{ type: "function", function: { name: "Read", description: "read", parameters: { type: "object" } } }],
  [{ name: "Bare", description: "d", input_schema: {} }, { function: { name: "Second" } }],
];
const mcpTools = mcpToolCases.map((tools) => ({ tools, encoded: hex(pb.encodeMcpTools(tools)) }));

const mcpArgsCases = {
  full: cat(
    lenField(1, textOf("mcp_custom_Read")),
    lenField(2, cat(lenField(1, textOf("path")), lenField(2, pb.encodeAgentValue("/tmp/x")))),
    lenField(2, cat(lenField(1, textOf("lines")), lenField(2, pb.encodeAgentValue(12)))),
    lenField(3, textOf("call_9")),
    lenField(5, textOf("Read")),
  ),
  empty: new Uint8Array(0),
  nameOnly: lenField(1, textOf("only")),
};
const mcpArgs = Object.entries(mcpArgsCases).map(([name, payload]) => ({
  name, payload: hex(payload), decoded: pb.decodeMcpArgs(payload),
}));

const mcpResults = {
  successEmpty: hex(pb.encodeMcpResultSuccess({})),
  successText: hex(pb.encodeMcpResultSuccess({ textItems: ["a", "b"] })),
  successError: hex(pb.encodeMcpResultSuccess({ textItems: ["bad"], isError: true })),
  error: hex(pb.encodeMcpResultError("boom")),
  errorEmpty: hex(pb.encodeMcpResultError(null)),
  toolNotFound: hex(pb.encodeMcpResultToolNotFound("Nope")),
};

// ─── stored session ─────────────────────────────────────────────────────────
const safeStorageCases = [
  { plaintext: "jwt.body.sig", password: "peanuts" },
  { plaintext: "", password: "peanuts" },
  { plaintext: "héllo 🌊", password: "" },
  { plaintext: "x".repeat(32), password: "pw" },
];
const safeStorage = safeStorageCases.map((c) => {
  const wrapped = cs.encryptCursorSafeStorage(c.plaintext, c.password);
  return { ...c, wrapped, roundTrip: cs.decryptCursorSafeStorage(wrapped, c.password) };
});

const jwt = (payload) => `h.${Buffer.from(JSON.stringify(payload)).toString("base64url")}.s`;
const expiryCases = [
  { token: jwt({ exp: 1_766_000_000 }) },
  { token: jwt({ nope: 1 }) },
  { token: "not.a.jwt.at.all" },
  { token: "two.parts" },
  { token: "" },
];
const expiries = expiryCases.map((c) => ({ ...c, expiresAtMs: cs.cursorAccessTokenExpiresAtMs(c.token) }));

const dpopJwk = { kty: "EC", crv: "P-256", x: "x", y: "y", d: "d" };
const refreshCases = [
  { name: "dueSoon", credentials: { accessToken: jwt({ exp: 1_766_000_000 }), refreshToken: "session_rt_a", providerSpecificData: { dpopJwk } }, nowMs: 1_766_000_000_000 - 30_000 },
  { name: "notDue", credentials: { accessToken: jwt({ exp: 1_766_000_000 }), refreshToken: "session_rt_a", providerSpecificData: { dpopJwk } }, nowMs: 1_766_000_000_000 - 600_000 },
  { name: "noDpop", credentials: { accessToken: jwt({ exp: 1_766_000_000 }), refreshToken: "session_rt_a", providerSpecificData: {} }, nowMs: 1_766_000_000_000 },
  { name: "plainRefreshToken", credentials: { accessToken: jwt({ exp: 1_766_000_000 }), refreshToken: "rt_a", providerSpecificData: { dpopJwk } }, nowMs: 1_766_000_000_000 },
  { name: "noExpiry", credentials: { accessToken: "opaque", refreshToken: "session_rt_a", providerSpecificData: { dpopJwk } }, nowMs: 1_766_000_000_000 },
  { name: "expiresAtFallback", credentials: { accessToken: "opaque", refreshToken: "session_rt_a", expiresAt: new Date(1_766_000_000_000).toISOString(), providerSpecificData: { dpopJwk } }, nowMs: 1_766_000_000_000 - 30_000 },
];
const needsRefresh = refreshCases.map((c) => ({
  name: c.name,
  accessToken: c.credentials.accessToken,
  refreshToken: c.credentials.refreshToken,
  hasDpop: !!c.credentials.providerSpecificData.dpopJwk,
  expiresAtMs: c.credentials.expiresAt ? Date.parse(c.credentials.expiresAt) : 0,
  nowMs: c.nowMs,
  needsRefresh: cs.cursorSessionNeedsRefresh(c.credentials, c.nowMs),
}));

const trailerCases = {
  debugError: JSON.stringify({ error: { code: "unknown", details: [{ debug: { error: "ERROR_NOT_LOGGED_IN", details: { detail: "sign in again" } } }] } }),
  debugTitle: JSON.stringify({ error: { code: "x", details: [{ debug: { error: "ERROR_X", details: { title: "a title" } } }] } }),
  messageOnly: JSON.stringify({ error: { message: "plain failure" } }),
  genericMessage: JSON.stringify({ error: { message: "Error" } }),
  unauthenticated: JSON.stringify({ error: { code: "unauthenticated", message: "nope" } }),
  codeOnly: JSON.stringify({ error: { code: "resource_exhausted" } }),
  notAnError: JSON.stringify({ ok: true }),
  notJson: "plain text",
  empty: "",
};
const trailers = Object.entries(trailerCases).map(([name, text]) => {
  const result = cs.cursorConnectTrailerError(Buffer.from(text));
  const gz = text ? cs.cursorConnectTrailerError(zlib.gzipSync(Buffer.from(text))) : null;
  return { name, text, error: result, gzipError: gz };
});

// ─── live model catalog ─────────────────────────────────────────────────────
const modelDetail = (id, displayId, name, shortName) => lenField(1, cat(
  lenField(1, textOf(id)),
  ...(displayId ? [lenField(3, textOf(displayId))] : []),
  ...(name ? [lenField(4, textOf(name))] : []),
  ...(shortName ? [lenField(5, textOf(shortName))] : []),
));
const availableModel = (id, flags = {}) => lenField(2, cat(
  lenField(1, textOf(id)),
  varField(2, flags.defaultOn ? 1 : 0),
  varField(4, flags.isChatOnly ? 1 : 0),
  varField(5, flags.supportsAgent ? 1 : 0),
  varField(35, flags.isHidden ? 1 : 0),
));

const catalogCases = {
  empty: new Uint8Array(0),
  names: cat(
    modelDetail("claude-4.5-sonnet", "", "Claude 4.5 Sonnet", ""),
    modelDetail("gpt-5.2", "gpt-5-2", "", "GPT 5.2 short"),
    modelDetail("grok-4.7", "grok-4-7", "", ""),
    modelDetail("  ", "", "", ""),
    modelDetail("claude-4.5-sonnet", "", "duplicate dropped", ""),
  ),
  withFlags: cat(
    modelDetail("a", "", "Model A", ""),
    modelDetail("b", "", "Model B", ""),
    modelDetail("c", "", "Model C", ""),
    availableModel("a", { isChatOnly: true }),
    availableModel("b", { supportsAgent: true }),
    availableModel("c", { supportsAgent: true, defaultOn: true }),
  ),
  hiddenOnly: cat(
    modelDetail("h", "", "Hidden", ""),
    availableModel("h", { supportsAgent: true, isHidden: true }),
  ),
  agentNoDefault: cat(
    modelDetail("p", "", "P", ""),
    modelDetail("q", "", "Q", ""),
    availableModel("p", { supportsAgent: true }),
    availableModel("q", { supportsAgent: true }),
  ),
};
const catalogs = Object.entries(catalogCases).map(([name, payload]) => {
  const usable = cm.parseCursorUsableModels(payload);
  const available = cm.parseCursorAvailableModels(payload);
  const merged = cm.mergeCursorModelFlags(cm.parseCursorUsableModels(payload), payload);
  return {
    name, payload: hex(payload), usable, available, merged,
    auto: cm.resolveAutoModelSelection(merged),
  };
});

// ─── request translator ─────────────────────────────────────────────────────
const translatorCases = {
  systemToUser: { messages: [{ role: "system", content: "be brief" }, { role: "user", content: "hi" }] },
  arrayContent: {
    messages: [{ role: "user", content: [{ type: "text", text: "a" }, { type: "image_url" }, { type: "text", text: "b" }] }],
  },
  toolRoleResult: {
    messages: [
      { role: "assistant", content: "", tool_calls: [{ id: "call_1", type: "function", function: { name: "Read", arguments: "{}" } }] },
      { role: "tool", tool_call_id: "call_1", content: "file body" },
    ],
  },
  toolRoleUnknownId: { messages: [{ role: "tool", tool_call_id: "call_x", content: "orphan" }] },
  toolRoleControlChars: { messages: [{ role: "tool", tool_call_id: "c", content: "a\u0000b\u001fc\u007fd" }] },
  toolRoleXmlEscape: { messages: [{ role: "tool", tool_call_id: "c", name: "T<>&", content: "<result> & </result>" }] },
  claudeToolUse: {
    messages: [
      { role: "assistant", content: [{ type: "text", text: "calling" }, { type: "tool_use", id: "tu_1", name: "Read", input: { path: "x" } }] },
      { role: "user", content: [{ type: "tool_result", tool_use_id: "tu_1", content: [{ type: "text", text: "body" }] }] },
    ],
  },
  claudeToolUseNoId: {
    messages: [{ role: "assistant", content: [{ type: "tool_use", name: "Read", input: {} }] }],
  },
  multilineToolCallId: {
    messages: [
      { role: "assistant", content: "", tool_calls: [{ id: "call_1\nmc_2", type: "function", function: { name: "Read", arguments: "{}" } }] },
      { role: "tool", tool_call_id: "call_1", content: "body" },
    ],
  },
  toolCallIndexStripped: {
    messages: [{ role: "assistant", content: "x", tool_calls: [{ index: 0, id: "c1", type: "function", function: { name: "R", arguments: "{}" } }] }],
  },
  emptyAssistant: { messages: [{ role: "assistant", content: "" }, { role: "user", content: "hi" }] },
  droppedFields: {
    messages: [{ role: "user", content: "hi" }],
    user: "u", metadata: { a: 1 }, tool_choice: "auto", stream_options: { include_usage: true },
    system: "sys", temperature: 0.4, max_tokens: 10,
  },
  noMessages: {},
};
const translator = Object.entries(translatorCases).map(([name, body]) => ({
  name, body, result: tr.openaiToCursorRequest("gpt-5.2", body, true, {}),
}));

// ─── transformProtobufToSSE / transformProtobufToJSON ───────────────────────
const exec = new ex.CursorExecutor();
const toBuffer = (parts) => Buffer.concat(parts.map((p) => Buffer.from(framed(0, p))));
const normalize = (s) => s
  .replace(/"id":"chatcmpl-cursor-\d+"/g, '"id":"chatcmpl-cursor-0"')
  .replace(/"created":\d+/g, '"created":0');

const streamCases = {
  textOnly: { frames: [textFrame("he"), textFrame("llo")], model: "gpt-5.2" },
  textAndTool: {
    frames: [textFrame("before"), toolFrame("call_1", "mcp_custom_Read", '{"a":', false), toolFrame("call_1", "mcp_custom_Read", "1}", true)],
    model: "gpt-5.2",
  },
  toolNoIsLast: { frames: [toolFrame("call_2", "mcp_custom_Read", "{}")], model: "gpt-5.2" },
  composerThinking: { frames: [thinkFrame("reason</think>visible answer")], model: "grok-composer-2" },
  composerThinkingSplit: {
    frames: [thinkFrame("reason</think>vis"), thinkFrame("ible")],
    model: "composer-1",
  },
  nonComposerThinking: { frames: [thinkFrame("hidden</think>text")], model: "gpt-5.2" },
  jsonErrorFirst: { frames: [textOf(JSON.stringify({ error: { code: "resource_exhausted", message: "slow down", details: [{ debug: { error: "RATE", details: { title: "Too many" } } }] } }))], model: "gpt-5.2" },
  jsonErrorAfterText: { frames: [textFrame("partial"), textOf(JSON.stringify({ error: { message: "late" } }))], model: "gpt-5.2" },
  emptyStream: { frames: [], model: "gpt-5.2" },
  onlyEmptyText: { frames: [textFrame("")], model: "gpt-5.2" },
  twoTools: {
    frames: [toolFrame("call_a", "mcp_custom_A", "{}", true), toolFrame("call_b", "mcp_custom_B", "{}", true)],
    model: "gpt-5.2",
  },
};
const streams = [];
for (const [name, c] of Object.entries(streamCases)) {
  const buffer = toBuffer(c.frames);
  const body = { messages: [{ role: "user", content: "hi" }], model: c.model };
  const sseResponse = exec.transformProtobufToSSE(buffer, c.model, body);
  const jsonResponse = exec.transformProtobufToJSON(buffer, c.model, body);
  streams.push({
    name, model: c.model, body, buffer: hex(buffer),
    sseStatus: sseResponse.status, sse: normalize(await sseResponse.text()),
    jsonStatus: jsonResponse.status, json: normalize(await jsonResponse.text()),
  });
}

// ─── AgentService run frame ─────────────────────────────────────────────────
// buildAgentRunFrame stamps a fresh uuid into UserMessageAction field 2; it is
// read back out so the Go builder can be given the same one.
function readAgentUserUuid(frame) {
  const payload = Buffer.from(frame).subarray(5);
  const runRequest = firstBytes(payload, 1);
  const conversationAction = firstBytes(runRequest, 2);
  const userAction = firstBytes(conversationAction, 1);
  const userMessage = firstBytes(userAction, 1);
  return dec.decode(firstBytes(userMessage, 2) || new Uint8Array());
}
const agentCases = [
  { name: "plain", messages: [{ role: "user", content: "hi" }], model: "claude-4.5-sonnet", tools: [], effort: null },
  {
    name: "systemFolded",
    messages: [{ role: "system", content: "be brief" }, { role: "user", content: "hi" }],
    model: "claude-4.5-sonnet", tools: [], effort: "high",
  },
  {
    name: "history",
    messages: [
      { role: "user", content: "first" },
      { role: "assistant", content: "answer", tool_calls: [{ id: "c1", function: { name: "Read", arguments: "{}" } }] },
      { role: "tool", tool_call_id: "c1", content: "body" },
      { role: "user", content: "second" },
    ],
    model: "gpt-5.2", tools: [], effort: "ultra",
  },
  {
    name: "gptReasoning",
    messages: [{ role: "user", content: "hi" }], model: "gpt-5.3-codex", tools: [], effort: "minimal",
  },
  {
    name: "withTools",
    messages: [{ role: "user", content: "hi" }], model: "claude-4.5-sonnet",
    tools: [{ function: { name: "Read", description: "d", parameters: { type: "object" } } }], effort: null,
  },
  { name: "noUser", messages: [{ role: "assistant", content: "only" }], model: "gpt-5.2", tools: [], effort: "none" },
];
const agentFrames = agentCases.map((c) => {
  const frame = ex.buildAgentRunFrame(c.messages, c.model, c.tools, c.effort);
  return { ...c, userUuid: readAgentUserUuid(frame), frame: hex(frame) };
});

const agentCapable = [
  { name: "strings", body: { messages: [{ role: "user", content: "hi" }] } },
  { name: "textParts", body: { messages: [{ role: "user", content: [{ type: "text", text: "hi" }] }] } },
  { name: "imagePart", body: { messages: [{ role: "user", content: [{ type: "image_url", image_url: {} }] }] } },
  { name: "nullContent", body: { messages: [{ role: "assistant", content: null }] } },
  { name: "noMessages", body: {} },
  { name: "emptyMessages", body: { messages: [] } },
].map((c) => ({ ...c, agentCapable: ex.isAgentCapableRequest(c.body) }));

const tailOnlyCases = [
  {
    name: "longSession",
    messages: [
      { role: "system", content: "keep" },
      { role: "system", content: "[9router] dropped" },
      { role: "user", content: "old" },
      { role: "assistant", content: "older answer" },
      { role: "user", content: "latest" },
    ],
  },
  { name: "assistantTail", messages: [{ role: "user", content: "a" }, { role: "assistant", content: "b" }] },
  { name: "empty", messages: [] },
].map((c) => ({ ...c, tail: ex.tailOnlyCursorMessages(c.messages) }));

// ─── kv / exec client messages ──────────────────────────────────────────────
const kvMessages = [
  { kvId: 0, field: 2, payload: "", metadata: "" },
  { kvId: 5, field: 2, payload: "", metadata: "6d657461" },
  { kvId: 7, field: 3, payload: "", metadata: "" },
].map((c) => ({
  ...c,
  encoded: hex(ex.encodeKvClientMessage(c.kvId, c.field, Buffer.from(c.payload, "hex"), c.metadata ? Buffer.from(c.metadata, "hex") : null)),
}));

// ─── combo presets ──────────────────────────────────────────────────────────
const cp = await import(`${ROOT}src/lib/comboPresets.js`);
const presets = {
  static: cp.buildCursorPresetItems(),
  live: cp.buildCursorPresetItems({ liveModels: [{ id: "live-a", name: "A" }, "live-b", { name: "no id" }, { id: "bad name!" }, { id: "live-a" }] }),
  emptyLive: cp.buildCursorPresetItems({ liveModels: [] }),
};

const registryModels = registry.models.map((m) => ({ id: m.id, name: m.name }));

process.stdout.write(JSON.stringify({
  checksums, hashes, headers, encryptedTokenError,
  requests, toolResults, responses, frames,
  agentValues, mcpTools, mcpArgs, mcpResults,
  safeStorage, expiries, needsRefresh, trailers,
  catalogs, translator, streams,
  agentFrames, agentCapable, tailOnlyCases, kvMessages,
  presets, registryModels,
}, null, 1) + "\n");
