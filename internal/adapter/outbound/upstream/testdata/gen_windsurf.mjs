// Generates windsurf.json from the original JS
// (9router/open-sse/executors/windsurf.js + providers/registry/windsurf.js).
// Run from this directory:  node gen_windsurf.mjs > windsurf.json
const nativeFetch = globalThis.fetch;
const SRC = "../../../../../../9router/open-sse";
const ws = await import(`${SRC}/executors/windsurf.js`);
const registry = (await import(`${SRC}/providers/registry/windsurf.js`)).default;
globalThis.fetch = nativeFetch; // undo utils/proxyFetch.js patching the global

const { resolveWsModelId, buildGetChatMessageRequest, grpcWebFrame, decodeCompletionChunk } = ws;
const hex = (u8) => Buffer.from(u8).toString("hex");

// ─── model alias map ────────────────────────────────────────────────────────
const models = {};
for (const m of registry.models) models[m.id] = resolveWsModelId(m.id);
for (const id of ["gpt-5.5", "gpt-5.4", "gpt-5.3-codex", "gemini-3.1-pro", "gemini-3.0-flash",
  "claude-opus-4.5", "not-a-model", ""]) {
  models[id] = resolveWsModelId(id);
}

// ─── request encoding ───────────────────────────────────────────────────────
// buildGetChatMessageRequest makes its own UUIDs, so they are read back out of
// the bytes and handed to the Go builder, which takes them as parameters.
function readVarint(buf, off) {
  let r = 0, shift = 0;
  while (off < buf.length) {
    const b = buf[off++];
    r |= (b & 0x7f) << shift;
    if ((b & 0x80) === 0) break;
    shift += 7;
  }
  return [r >>> 0, off];
}
function fields(buf) {
  const out = [];
  let off = 0;
  while (off < buf.length) {
    let tag; [tag, off] = readVarint(buf, off);
    const num = tag >>> 3, wire = tag & 7;
    if (wire !== 2) break;
    let len; [len, off] = readVarint(buf, off);
    out.push([num, buf.slice(off, off + len)]);
    off += len;
  }
  return out;
}
const dec = new TextDecoder();
function idsOf(payload) {
  let session = "", cascade = "";
  for (const [num, body] of fields(payload)) {
    if (num === 1) {
      for (const [n, b] of fields(body)) if (n === 5) session = dec.decode(b);
    } else if (num === 2) {
      cascade = dec.decode(body);
    }
  }
  return { session, cascade };
}

const cases = [
  { apiKey: "sk-ws-abc", model: "swe-1-6", messages: [{ role: "user", content: "hi" }] },
  {
    apiKey: "", model: "MODEL_PRIVATE_2", messages: [
      { role: "system", content: "be brief" },
      { role: "user", content: "héllo 🌊" },
      { role: "assistant", content: "" },
      { role: "tool", content: "result", toolCallId: "call_1" },
    ],
  },
  { apiKey: "k".repeat(200), model: "gpt-5-5-medium", messages: [{ role: "user", content: "x".repeat(300) }] },
];
const requests = cases.map((c) => {
  const payload = buildGetChatMessageRequest(c.apiKey, c.model, c.messages);
  return { ...c, ...idsOf(payload), payload: hex(payload), framed: hex(grpcWebFrame(payload)) };
});

// ─── chunk decoding ─────────────────────────────────────────────────────────
const enc = new TextEncoder();
function varint(v) {
  const out = [];
  let x = v >>> 0;
  while (x > 0x7f) { out.push((x & 0x7f) | 0x80); x >>>= 7; }
  out.push(x & 0x7f);
  return Uint8Array.from(out);
}
function field(num, payload) {
  return Uint8Array.from([...varint((num << 3) | 2), ...varint(payload.length), ...payload]);
}
function vfield(num, value) {
  return Uint8Array.from([...varint(num << 3), ...varint(value)]);
}
const cat = (...a) => Uint8Array.from(a.flatMap((x) => [...x]));
const contentChunk = (text) => field(1, field(1, enc.encode(text)));
const doneChunk = (p, c) => field(3, field(1, cat(vfield(1, p), vfield(2, c))));
const errorChunk = (msg) => field(4, field(1, enc.encode(msg)));
const toolChunk = () => field(2, field(1, enc.encode("tool")));

const chunkCases = {
  content: contentChunk("hello"),
  contentUnicode: contentChunk("héllo 🌊"),
  contentEmpty: contentChunk(""),
  done: doneChunk(12, 34),
  doneNoUsage: field(3, new Uint8Array(0)),
  error: errorChunk("boom"),
  errorEmpty: field(4, new Uint8Array(0)),
  toolCall: toolChunk(),
  empty: new Uint8Array(0),
  varintOnly: vfield(7, 9),
  truncated: Uint8Array.from([0x0a, 0x05, 0x01]),
};
const chunks = Object.entries(chunkCases).map(([name, buf]) => ({
  name, payload: hex(buf), decoded: decodeCompletionChunk(buf),
}));

// ─── transformToSSE ─────────────────────────────────────────────────────────
// The executor stamps id/created from the clock, so both are normalised away.
const exec = new ws.WindsurfExecutor();
const frame = (flag, payload) => {
  const out = new Uint8Array(5 + payload.length);
  out[0] = flag;
  new DataView(out.buffer).setUint32(1, payload.length, false);
  out.set(payload, 5);
  return out;
};
const trailer = (text) => frame(0x80, enc.encode(text));

const streamCases = {
  twoChunks: [[contentChunk("he"), contentChunk("llo"), doneChunk(3, 2)]],
  splitMidFrame: [(() => {
    const all = cat(frame(0, contentChunk("ab")), frame(0, doneChunk(1, 1)));
    return [all.slice(0, 7), all.slice(7)];
  })()],
  errorChunkOnly: [[errorChunk("upstream exploded")]],
  grpcTrailerError: [[contentChunk("partial")]],
  noUsage: [[contentChunk("x")]],
  toolOnly: [[toolChunk()]],
  nothing: [[]],
};

async function runSSE(parts) {
  const body = new ReadableStream({
    start(controller) {
      for (const p of parts) controller.enqueue(p);
      controller.close();
    },
  });
  const res = exec.transformToSSE(new Response(body), "swe-1.6");
  const text = await res.text();
  return text
    .replace(/"id":"chatcmpl-ws-\d+"/g, '"id":"chatcmpl-ws-0"')
    .replace(/"created":\d+/g, '"created":0');
}

const streams = [];
for (const [name, [parts]] of Object.entries(streamCases)) {
  // Raw byte parts: pre-framed arrays stay as they are, chunk lists get framed.
  let bytes;
  if (name === "splitMidFrame") bytes = parts;
  else if (name === "grpcTrailerError") bytes = [cat(...parts.map((p) => frame(0, p))), trailer("grpc-status: 13\r\ngrpc-message: it%20broke%20badly\r\n")];
  else bytes = [parts.length ? cat(...parts.map((p) => frame(0, p))) : new Uint8Array(0)];
  streams.push({ name, parts: bytes.map(hex), sse: await runSSE(bytes) });
}

process.stdout.write(JSON.stringify({ models, requests, chunks, streams }, null, 1) + "\n");
