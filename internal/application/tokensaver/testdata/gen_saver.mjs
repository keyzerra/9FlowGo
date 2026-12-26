// Records what 9router's own token savers do for many texts and bodies:
//   node gen_saver.mjs <9router folder> [number of random texts]
import { writeFileSync } from "node:fs";
import { gzipSync } from "node:zlib";
import { register } from "node:module";
import { pathToFileURL } from "node:url";

const root = pathToFileURL(process.argv[2] + "/").href;
const RANDOM = Number(process.argv[3] || 400);
register("data:text/javascript," + encodeURIComponent(`
export async function resolve(s, c, n) {
  if (s === "uuid") return { url: "data:text/javascript,export const v4=()=>crypto.randomUUID();export const v5=()=>crypto.randomUUID();", shortCircuit: true };
  if (s === "undici") return { url: "data:text/javascript,export const Agent=class{};export const ProxyAgent=Agent;export const fetch=globalThis.fetch;export const request=null;export const setGlobalDispatcher=()=>{};export default {};", shortCircuit: true };
  if (s.startsWith("@/")) return n("${root}src/" + s.slice(2) + (/\\.m?js$/.test(s) ? "" : ".js"), c);
  if (s.startsWith("open-sse/")) return n("${root}" + s, c);
  return n(s, c);
}`));
console.log = console.warn = () => {};
const imp = (p) => import(root + "open-sse/rtk/" + p);
const { compressMessages } = await imp("index.js");
const { injectCaveman } = await imp("caveman.js");
const { injectPonytail } = await imp("ponytail.js");
const { injectCustomPrompt } = await imp("customPrompt.js");
const { CAVEMAN_PROMPTS } = await imp("cavemanPrompts.js");
const { PONYTAIL_PROMPTS } = await imp("ponytailPrompt.js");
const { compressWithHeadroom, formatHeadroomLog } = await imp("headroom.js");

// ---------------- RTK texts ----------------
let seed = 7;
const rnd = (n) => (seed = (seed * 1103515245 + 12345) % 2147483648) % n;
const pick = (a) => a[rnd(a.length)];
const rep = (n, f) => Array.from({ length: n }, (_, i) => f(i)).join("\n");
const jl = (o) => JSON.stringify(o);
const texts = {
  gitStatusLong: "On branch main\nYour branch is up to date.\n\nChanges to be committed:\n  (use \"git restore\")\n\tnew file:   a.go\n\trenamed:    b.go -> c.go\n\nChanges not staged for commit:\n" + rep(20, i => `\tmodified:   internal/pkg${i}/file.go`) + "\n\tdeleted:    old.go\n\tboth modified:   clash.go\n\nUntracked files:\n  (use \"git add\")\n" + rep(15, i => `\tnew/dir${i}/x y.txt`) + "\n\nno changes added",
  gitClean: "On branch dev\nnothing to commit, working tree clean\n" + " ".repeat(600),
  porcelain: "## main...origin/main [ahead 2]\n" + rep(40, i => `${pick([" M", "M ", "??", "A ", "UU", "R ", "MM", "AD", "!!"])} src/some/long/path/file${i}.ts`),
  numberedPorcelain: rep(60, i => `${String(i).padStart(2)}| const value${i} = ${i};`),
  pytest: "=== test session starts ===\n" + rep(40, i => `tests/test_${i}.py ....`) + "\n=== FAILURES ===\n___ test_x ___\nassert 1 == 2\n=== short test summary ===\nFAILED x\n\n",
  pytestAnsi: "\x1b[1m=== test session starts ===\x1b[0m\n" + rep(40, i => `\x1b[32mtests/test_${i}.py ....\x1b[0m`) + "\n\x1b[31m=== ERRORS ===\x1b[0m\nboom\n",
  goTest: [jl({ Action: "start", Package: "a/b" }), ...Array.from({ length: 12 }, (_, i) => jl({ Action: "run", Package: "a/b", Test: "T" + i })), jl({ Action: "output", Package: "a/b", Test: "T1", Output: "   bad <x> & é\n" }), jl({ Action: "fail", Package: "a/b", Test: "T1", Elapsed: 0.1 }), jl({ Action: "pass", Package: "a/b", Test: "T2" }), jl({ Action: "skip", Package: "a/b", Test: "T3" }), jl({ Action: "fail", Package: "a/b" }), jl({ ImportPath: "c/d", Action: "build-output", Output: "# c/d\n" }), jl({ ImportPath: "c/d", Action: "build-output", Output: "x.go:1:2: undefined: y\n" }), jl({ ImportPath: "c/d", Action: "build-fail" }), jl({ Action: "fail", Package: "c/d", FailedBuild: "c/d" }), jl({ Action: "output", Package: "e/f", Output: "panic: init\n" }), jl({ Action: "fail", Package: "e/f" }), "exit status 1"].join("\n"),
  goTestEmptyAction: "\ufeff" + jl({ Action: "start", Package: "p" }) + "\n" + rep(30, () => jl({ Action: "", Package: "p" })) + "\n" + jl({ Action: "pass", Package: "p", Test: "A" }),
  npm: rep(12, i => `npm warn deprecated pkg${i}@1.0.0: old`) + "\n" + rep(9, i => `npm warn config ${i}`) + "\n\n\n\nadded 120 packages in 3s\nnpm error code 1\n",
  cargo: rep(30, i => `   Compiling crate${i} v0.1.${i}`) + "\nwarning: unused\n" + rep(12, i => ` Downloading x${i} v1`) + "\nerror[E0308]: mismatched\n    Finished dev in 3s\n",
  pip: "Collecting requests\n" + rep(20, i => `  Using cached pkg${i}.whl`) + "\nRequirement already satisfied: a\nSuccessfully installed requests\n",
  find: rep(90, i => `./src/dir${i % 25}/file${i}.go`),
  findWindows: rep(40, i => `C:\\Users\\me\\dir${i % 6}\\file${i}.js`),
  findUnicode: rep(40, i => `./é${i % 7}/ﬀ😀${i}.txt`),
  grep: rep(40, i => `src/a${i}.js:${i}:const x = ${i}`),
  tree: ".\n" + rep(60, i => `├── file${i}.go`) + "\n└── last\n\n3 directories, 61 files\n",
  ls: "total 48\n" + rep(30, i => `${i % 4 ? "-" : "d"}rw-r--r--  1 me staff  ${i * 700} Jan ${1 + i % 28} 12:${10 + i} ${pick(["a", "b c", "node_modules", ".git", "Makefile", "x.y"])}${i}.${pick(["go", "js", "md", "ts", "css", "json", "txt"])}`),
  lsNoise: "total 8\ndrwxr-xr-x 2 me me 4096 Mar  3 2024 node_modules\ndrwxr-xr-x 2 me me 4096 Mar  3 2024 .\n" + rep(14, i => `-rw-r--r-- 1 me me 01234 Mar  3 2024 .env${i}`),
  searchList: "Result of search in '/w' (total 45 files):\n" + rep(45, i => `- src/d${i % 23}/f${i}.ts`),
  numbered: rep(300, i => `${String(i + 1).padStart(6)}|line ${i}`),
  dups: rep(80, i => i % 9 < 6 ? "same log line here" : `other ${i}`) + "\n\n\n\nend\n\n",
  blob: "x".repeat(1100) + rep(300, i => `y${i % 3}`),
  accents: rep(8, () => "ééééééééééééééééééééééééééééé") + "\n\n\n" + rep(8, () => "ééééééééééééé"),
  accentsLong: rep(30, i => i % 4 ? "sama sekali é 漢字 😀" : `baris ${i}`),
  nbspLines: rep(30, i => i % 3 ? "\u00a0" : `row ${i} é`) + "\u0085",
  crlfUnknown: rep(50, i => i % 5 ? "dup\r" : `line ${i}\r`),
  crlfLog: "commit 0123456789abcdef\r\n" + rep(50, i => i % 5 ? "    dup\r" : `    line ${i}\r`),
  crlfStatus: "On branch main\r\n" + rep(40, i => `\tmodified:   a${i}.go\r`),
  progress: rep(12, i => Array.from({ length: 12 }, (_, k) => `\r${k * 8}% [${"#".repeat(k)}]`).join("") + ` done ${i}   `),
  ansi: rep(40, i => `\x1b[32mok\x1b[0m \x1b]0;title\x07step ${i}   `),
  diff: "diff --git a/x b/x\n@@ -1 +1 @@\n" + rep(60, () => " same"),
  small: "tiny", nearLimit: "a\n".repeat(249) + "b", atLimit: "a\n".repeat(250),
};
const vocab = ["On branch x", " M a/b.go", "?? c", "commit 0123456", "@@ -1 @@", "", " ", "\t", "same", "same", "same", "a:1:b", "./a/b", "/x/y", "C:\\a\\b", "total 4", "-rw-r--r-- 1 u g 10 Jan 1 10:00 a.b", "├── a", "│   └── b", "Compiling a v1", "npm warn x", "npm warn deprecated y", "ERROR: no", "  12|x", "word é", "漢字 lines", "\u00a0", "\u2028", "a\rb", "x\r", "Fetching z", "BUILD FAILED", "- a/b", "Untracked files:", "3 directories, 4 files", "UU q", "\x1b[1mb\x1b[0m", "nothing to commit", "Changes not staged", "modified:   z ", "😀😀"];
for (let n = 0; n < RANDOM; n++) {
  const words = Array.from({ length: 1 + rnd(6) }, () => pick(vocab));
  texts["random" + n] = rep(5 + rnd(120), () => pick(words));
}
const rtk = [];
for (const [name, text] of Object.entries(texts)) {
  for (const tool of ["", "Bash", "Read"]) {
    if (tool === "Read" && name.startsWith("random")) continue;
    const id = "c1";
    const body = { messages: [{ role: "assistant", content: null, tool_calls: [{ id, type: "function", function: { name: tool, arguments: "{}" } }] }, { role: "tool", tool_call_id: id, content: text }] };
    const stats = compressMessages(body, true);
    rtk.push({ name, tool, text, out: body.messages[1].content === text ? null : body.messages[1].content, stats });
  }
}

// ---------------- bodies ----------------
const big = texts.dups, plain = "Please summarise the following long paragraph for me, thank you very much indeed.";
const tool = (o) => ({ type: "tool_result", tool_use_id: "t1", ...o });
const kiroUser = (content, results, extra) => ({ userInputMessage: { content, modelId: "m", ...extra, ...(results ? { userInputMessageContext: { toolResults: results } } : {}) } });
const bodies = {
  openai: ["openai", { model: "m", messages: [{ role: "system", content: "Be nice" }, { role: "user", content: plain }, { role: "assistant", content: null, tool_calls: [{ id: "c1", type: "function", function: { name: "Bash", arguments: "{}" } }] }, { role: "tool", tool_call_id: "c1", content: big }, { role: "user", content: [{ type: "text", text: plain }] }] }],
  openaiNoSystem: ["openai", { messages: [{ role: "user", content: plain }] }],
  openaiDeveloper: ["openai", { messages: [{ role: "developer", content: [{ type: "text", text: "Dev" }] }, { role: "user", content: plain }] }],
  openaiNullSystem: ["openai", { messages: [{ role: "system", content: null }, { role: "user", content: plain }] }],
  openaiToolFirst: ["openai", { messages: [{ role: "tool", tool_call_id: "x", content: [{ type: "text", text: big }] }] }],
  openaiOnlySystem: ["openai", { messages: [{ role: "system", content: "S" }] }],
  claude: ["claude", { system: [{ type: "text", text: "You are Claude Code, Anthropic's official CLI for Claude.", cache_control: { type: "ephemeral" } }], messages: [{ role: "user", content: plain }, { role: "assistant", content: [{ type: "text", text: "Running the command for you right now." }, { type: "tool_use", id: "t1", name: "Bash", input: { a: "<x>&", b: 1 } }] }, { role: "user", content: [tool({ content: big }), { type: "text", text: plain }] }] }],
  claudeArray: ["claude", { system: "Sys", messages: [{ role: "assistant", content: [{ type: "tool_use", id: "t1", name: "Read", input: {} }] }, { role: "user", content: [tool({ content: [{ type: "text", text: big }, { type: "image" }] }), tool({ is_error: true, content: big })] }] }],
  claudeCached: ["claude", { system: [{ type: "text", text: "A" }, { type: "text", text: "B", cache_control: {} }, { type: "text", text: "C" }], messages: [{ role: "user", content: [{ type: "text", text: plain }] }] }],
  claudeNoSystem: ["claude", { messages: [{ role: "user", content: plain }] }],
  responses: ["openai-responses", { instructions: "Ins", input: [{ type: "message", role: "user", content: [{ type: "input_text", text: plain }] }, { type: "message", role: "assistant", content: [{ type: "output_text", text: plain }] }] }],
  responsesTools: ["openai-responses", { input: [{ type: "message", role: "developer", content: [{ type: "input_text", text: "Dev" }] }, { type: "message", role: "user", content: plain }, { type: "function_call", call_id: "c1", name: "Bash", arguments: "{}" }, { type: "function_call_output", call_id: "c1", output: big }, { type: "function_call_output", call_id: "c1", output: [{ type: "input_text", text: big }] }, { type: "function_call_output", call_id: "c2", output: "{\"json\":true}" }] }],
  responsesString: ["openai-responses", { instructions: "Ins", input: plain }],
  responsesPlain: ["openai-responses", { input: [{ role: "user", content: plain }] }],
  gemini: ["gemini", { systemInstruction: { parts: [{ text: "Sys" }] }, contents: [{ role: "user", parts: [{ text: plain }] }, { role: "model", parts: [{ functionCall: { name: "f", args: {} } }] }, { role: "user", parts: [{ functionResponse: { name: "f", response: { result: big, other: big } } }] }] }],
  geminiSnake: ["gemini", { system_instruction: { parts: [{ text: "Sys" }] }, contents: [{ role: "user", parts: [{ text: plain }] }] }],
  geminiToolFirst: ["gemini", { contents: [{ role: "user", parts: [{ functionResponse: { name: "f", response: { output: [{ type: "text", text: big }] } } }] }] }],
  antigravity: ["antigravity", { project: "p", request: { contents: [{ role: "user", parts: [{ text: plain }] }, { role: "user", parts: [{ functionResponse: { name: "f", response: { content: { text: big } } } }] }] } }],
  kiro: ["kiro", { conversationState: { history: [kiroUser(plain), { assistantResponseMessage: { content: "Running the command for you right now.", toolUses: [{ toolUseId: "k1", name: "Bash", input: { z: 1 } }] } }], currentMessage: kiroUser("next step, please and thank you very much", [{ toolUseId: "k1", status: "success", content: [{ text: big }] }, { toolUseId: "k2", status: "error", content: [{ text: big }] }]) } }],
  kiroSingle: ["kiro", { conversationState: { currentMessage: kiroUser(plain, null, { systemInstruction: "A system instruction that is long enough to shorten." }) } }],
  kiroRead: ["kiro", { conversationState: { history: [{ assistantResponseMessage: { content: "x", toolUses: [{ toolUseId: "k1", name: "Read" }] } }], currentMessage: kiroUser("", [{ toolUseId: "k1", content: [{ text: big }, { json: {} }] }]) } }],
  cursor: ["cursor", { model: "m", messages: [{ role: "user", content: plain }, { role: "assistant", content: "ok then" }] }],
  empty: ["openai", {}],
};
const pairs = [{ user: "hi", assistant: "yo" }, { user: "2", assistant: "two" }];
const steps = {
  rtk: (b) => compressMessages(b, true),
  caveman: (b, f) => injectCaveman(b, f, "ultra"),
  ponytailTwice: (b, f) => { injectPonytail(b, f, "full"); injectPonytail(b, f, "full"); },
  system: (b, f) => injectCustomPrompt(b, f, "My rules\n\nTwo", null),
  blankSystem: (b, f) => injectCustomPrompt(b, f, "  ", []),
  pairs: (b, f) => injectCustomPrompt(b, f, "", pairs),
  both: (b, f) => injectCustomPrompt(b, f, "My rules", pairs),
  bothTwice: (b, f) => { injectCustomPrompt(b, f, "My rules", pairs); return injectCustomPrompt(b, f, "My rules", pairs); },
};
const inject = [];
for (const [name, [format, body]] of Object.entries(bodies)) {
  for (const [step, run] of Object.entries(steps)) {
    const b = structuredClone(body);
    const ret = run(b, format);
    inject.push({ name, step, format, body, out: b, ret: ret ?? null });
  }
}

// ---------------- Headroom ----------------
// The fake proxy keeps the first half of every text over 40 characters.
const half = (s) => typeof s === "string" && s.length > 40 ? s.slice(0, s.length / 2 | 0) : s;
const modes = {
  ok: (m) => ({ status: 200, body: { messages: m.map(x => ({ ...x, content: Array.isArray(x.content) ? x.content.map(p => p?.text ? { ...p, text: half(p.text) } : p) : half(x.content) })), tokens_before: 1000, tokens_after: 400, tokens_saved: 600 } }),
  created: (m) => ({ status: 201, body: { messages: m, tokens_before: 10 } }),
  short: (m) => ({ status: 200, body: { messages: m.slice(1) } }),
  roles: (m) => ({ status: 200, body: { messages: m.map(x => ({ ...x, role: "user", tool_call_id: "zz" })) } }),
  noText: (m) => ({ status: 200, body: { messages: m.map(x => ({ ...x, content: null })) } }),
  noList: () => ({ status: 200, body: {} }),
  http500: () => ({ status: 500, body: {} }),
};
const headroom = [];
for (const [name, [format, body]] of Object.entries(bodies)) {
  for (const [mode, answer] of Object.entries(modes)) {
    const b = structuredClone(body);
    let sent = null, url = null;
    globalThis.fetch = async (u, init) => {
      url = String(u); sent = JSON.parse(init.body);
      const a = answer(sent.messages);
      return new Response(JSON.stringify(a.body), { status: a.status });
    };
    const diagnostics = {};
    const stats = await compressWithHeadroom(b, { enabled: true, url: "http://u:p@proxy.test/base/?k=1#f", model: "up-model", format, compressUserMessages: mode === "ok", timeoutMs: 3000, diagnostics });
    headroom.push({ name, mode, format, body, out: b, sent, url, line: formatHeadroomLog(stats), before: diagnostics.before ?? null, after: diagnostics.after ?? null, reason: diagnostics.reason ?? null, endpoint: diagnostics.endpoint ?? null });
  }
}
// ---------------- cache anchors ----------------
const { anchorClaudeCache } = await import(root + "open-sse/translator/formats/claude.js");
const cc = { cache_control: { type: "ephemeral" } };
const t = (text, o) => ({ type: "text", text, ...o });
const anchor = [
  { system: [t("a", cc), t("b")], tools: [{ name: "x" }, { name: "y", defer_loading: true, ...cc }], messages: [{ role: "user", content: [t("q", cc)] }] },
  { system: "text", messages: [{ role: "user", content: [t("q", cc)] }, { role: "assistant", content: [t("r"), { type: "thinking", thinking: "z" }] }, { role: "user", content: [tool({ content: "r" })] }] },
  { system: [t("a")], tools: [{ name: "x" }], messages: [{ role: "user", content: [t("1", cc), t("2", cc), t("3", cc)] }, { role: "assistant", content: [t("4", cc)] }] },
  { messages: [{ role: "user", content: t("bare", cc) }] },
  { messages: [{ role: "user", content: "plain" }] },
  { system: [], tools: [], messages: [{ role: "assistant", content: [{ type: "thinking", thinking: "z" }] }, { role: "user", content: [t("q")] }] },
  { tools: [{ name: "y", defer_loading: true, ...cc }], messages: [{ role: "assistant", content: [t("r")] }, { role: "user", content: [t("q", cc), tool({ content: "r" })] }] },
].map((body) => ({ body, out: anchorClaudeCache(structuredClone(body)) }));
const data = { anchor, prompts: { caveman: CAVEMAN_PROMPTS, ponytail: PONYTAIL_PROMPTS }, rtk, inject, headroom };
writeFileSync(process.argv[4] || new URL("saver.json.gz", import.meta.url), gzipSync(JSON.stringify(data), { level: 9 }));
