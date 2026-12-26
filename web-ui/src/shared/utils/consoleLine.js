// Turns one console line into the parts the Console Log page lays out. The
// server keeps writing 9router's own text (see gateway/console.go):
//
//   [10:38:10] 🟤 ▶ POST client → provider/model · FMT: a→b · JSON · 1 MSG · ACC:Key 2
//   [10:38:13] 🟤 📊 DONE 2761ms · TTFT 300ms · IN 100 (CACHE ↻40) · OUT 20
//   [10:38:10] 🟣 ✗ ERROR 429 · provider/model · 1714ms\n    URL: …\n    [429]: …
//   [10:38:13] ⚠️  [AUTH] Missing API key
//
// A line it does not recognise comes back as plain text, never dropped.

const TAGS = { "🟢": "green", "🔵": "blue", "🟣": "violet", "🟡": "yellow", "🟠": "orange", "🔴": "red", "⚪": "white", "🟤": "brown" };
const TAG_RE = new RegExp(`^(${Object.keys(TAGS).join("|")})\\s+(\\S+)\\s+([\\s\\S]*)$`, "u");
const AREAS = { AUTH: "Account", TOKEN: "Token", FALLBACK: "Fallback", COMBO: "Combo", FUSION: "Fusion", CHAT: "Chat", ROUTING: "Route" };

const plural = (n, word) => `${n} ${word}${n === 1 ? "" : "s"}`;

export function formatMs(ms) {
  if (ms < 1000) return `${ms} ms`;
  if (ms < 60000) return `${(ms / 1000).toFixed(ms < 10000 ? 1 : 0)} s`;
  return `${Math.floor(ms / 60000)}m ${Math.round((ms % 60000) / 1000)}s`;
}

function parseRequest(text) {
  const [route, ...rest] = text.split(" · ");
  const m = route.match(/^POST (.+) → (.+)$/);
  if (!m) return null;
  const facts = [];
  let account = "";
  rest.forEach((part, i) => {
    let f;
    if (account) account += ` · ${part}`; // the account name comes last and may hold a "·"
    else if (part.startsWith("ACC:")) account = part.slice(4);
    else if (part.startsWith("FMT: ")) {
      const [from, to] = part.slice(5).split("→");
      facts.push(!to || from === to ? from : `${from} → ${to}`);
    } else if ((f = part.match(/^(\d+) (MSG|TOOL)$/))) facts.push(plural(Number(f[1]), f[2] === "MSG" ? "message" : "tool"));
    else if (part.startsWith("THINK:")) facts.push(`thinking ${part.slice(6)}`);
    else facts.push(i < 3 ? part.toLowerCase() : part);
  });
  if (account && account !== "-") facts.push(account);
  return { kind: "request", label: "Request", from: m[1] === m[2] ? "" : m[1], title: m[2], facts };
}

function parseDone(text) {
  const m = text.match(/^DONE (\d+)ms(?: · TTFT (\d+)ms)? · IN (\d+)(?: \(CACHE([^)]*)\))? · OUT (\d+)$/);
  if (!m) return null;
  const cache = m[4] || "";
  const read = cache.match(/↻(\d+)/)?.[1];
  const write = cache.match(/\+(\d+)/)?.[1];
  const stats = [["in", m[3]], ["out", m[5]]];
  if (read) stats.push(["cached", read]);
  if (write) stats.push(["cache write", write]);
  return {
    kind: "done",
    label: "Done",
    title: "",
    stats: stats.map(([k, v]) => [k, Number(v).toLocaleString("en-US")]),
    note: m[2] ? `first token ${formatMs(Number(m[2]))}` : "",
    duration: formatMs(Number(m[1])),
  };
}

function parseError(text) {
  const [head, ...more] = text.split("\n");
  const m = head.match(/^ERROR (\d+) · (.+) · (\d+)ms$/);
  if (!m) return { kind: "error", label: "Error", title: head.replace(/^ERROR:\s*/, ""), detail: more.map((l) => l.trim()).join("\n") };
  const lines = more.map((l) => l.trim());
  const url = lines[0]?.startsWith("URL: ") ? lines.shift().slice(5) : "";
  return {
    kind: "error", label: "Error", status: m[1], title: m[2], url,
    detail: lines.join("\n").replace(/^\[\d+\]:\s*/, ""),
    duration: formatMs(Number(m[3])),
  };
}

// Startup and service lines end in key=value pairs.
function splitFields(text) {
  const m = text.match(/^([\s\S]*?)((?: [A-Za-z][\w.-]*=(?:"(?:[^"\\]|\\.)*"|[^\s"]\S*))+)$/);
  if (!m) return { title: text, fields: [] };
  const fields = [...m[2].matchAll(/ ([A-Za-z][\w.-]*)=("(?:[^"\\]|\\.)*"|\S+)/g)].map(([, k, v]) => {
    if (v.startsWith('"')) {
      try { return [k, JSON.parse(v)]; } catch { /* keep it as written */ }
    }
    return [k, v];
  });
  return { title: m[1], fields };
}

// The same line cut into pieces for the Raw view. Joined again they are the line
// exactly as written; a piece without a type is plain text.
const TOKENS = [
  ["time", /^\[\d{1,2}:\d{2}:\d{2}\]/u],
  ["dot", new RegExp(Object.keys(TAGS).join("|"), "u")],
  ["symbol", /✗|(?![\d#*])\p{Emoji}\uFE0F?/u],
  ["area", /\[[A-Z][A-Z ]*\]/u],
  ["string", /"(?:[^"\\\n]|\\.)*"/u],
  ["url", /https?:\/\/\S+/u],
  ["verb", /\b(?:POST|DONE|ERROR|TOKEN REFRESHED)\b/u],
  ["key", /\b(?:FMT|ACC|THINK|URL):|\b(?:IN|OUT|CACHE|TTFT|MSG|TOOL)\b|[A-Za-z][\w.-]*(?==)/u],
  ["model", /[\w.-]+(?:\/[\w.:-]+)+/u],
  ["number", /(?<![\w.:-])\d+(?:\.\d+)?(?:ms|s|m|h|d)?(?![\w.-])/u],
  ["sep", /[·→|]/u],
];
const TOKEN_RE = new RegExp(TOKENS.map(([type, re]) => `(?<${type}>${re.source})`).join("|"), "gu");

export function tokenizeConsoleLine(raw) {
  const pieces = [];
  let at = 0;
  for (const m of raw.matchAll(TOKEN_RE)) {
    if (m.index > at) pieces.push({ type: "", text: raw.slice(at, m.index) });
    pieces.push({ type: TOKENS.find(([type]) => m.groups[type] !== undefined)[0], text: m[0] });
    at = m.index + m[0].length;
  }
  if (at < raw.length) pieces.push({ type: "", text: raw.slice(at) });
  return pieces;
}

export function parseConsoleLine(entry) {
  const raw = typeof entry === "string" ? entry : entry?.line || "";
  const written = (typeof entry === "string" ? "" : entry?.level) || "info";
  const level = written === "error" ? "error" : written === "warn" || written === "warning" ? "warn" : "info";
  const [, time = "", text = ""] = raw.match(/^(?:\[(\d{1,2}:\d{2}:\d{2})\]\s*)?([\s\S]*)$/);
  const base = { raw, time, level, session: "", facts: [], fields: [], stats: [] };

  const tagged = text.match(TAG_RE);
  if (tagged) {
    const [, tag, symbol, rest] = tagged;
    const parsed =
      symbol === "▶" ? parseRequest(rest)
      : symbol === "📊" ? parseDone(rest)
      : symbol === "✗" ? parseError(rest)
      : symbol === "⚙" ? { kind: "saver", label: "Saver", title: rest }
      : null;
    return { ...base, kind: "note", label: "Info", title: rest, ...parsed, session: TAGS[tag] };
  }

  const plain = text.replace(/^(?:ℹ|[^\p{L}\p{N}[])+/u, "");
  const area = plain.match(/^\[([A-Za-z][^\]\n]*)\]\s*([\s\S]*)$/);
  if (area) {
    // "… {"status":503}" → the code alone.
    const status = area[2].match(/^([\s\S]*?)\s*\{"status":(\d+)\}$/);
    const name = AREAS[area[1]] || area[1].charAt(0) + area[1].slice(1).toLowerCase();
    return { ...base, kind: "note", label: name, title: (status ? status[1] : area[2]).replace(/^⇄ ACC:(.+) UNAVAILABLE \((\d+)\) → NEXT ACCOUNT$/, "$1 unavailable ($2), trying the next account"), status: status?.[1].includes(`(${status[2]})`) ? undefined : status?.[2] };
  }
  const call = plain.match(/^POST (\/\S+) \| ([\s\S]*)$/);
  if (call) return { ...base, kind: "request", label: "Request", title: call[2], from: "", facts: [call[1]] };
  const refreshed = plain.match(/^TOKEN REFRESHED · (.+?)(?: · ACC:(.*))?$/);
  if (refreshed) return { ...base, kind: "note", label: "Token", title: "Sign-in renewed", facts: [refreshed[1], refreshed[2]].filter(Boolean) };
  return { ...base, kind: "note", label: level === "error" ? "Error" : level === "warn" ? "Warning" : "Server", ...splitFields(plain) };
}
