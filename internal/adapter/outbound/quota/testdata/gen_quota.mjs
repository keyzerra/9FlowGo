// Records what 9router's quota handlers ask for and return for cases.mjs:
//   TZ=UTC node gen_quota.mjs <9router folder>
import { writeFileSync } from "node:fs";
import { register } from "node:module";
import { pathToFileURL } from "node:url";
import cases, { NOW } from "./cases.mjs";

const root = pathToFileURL(process.argv[2] + "/").href;
register("data:text/javascript," + encodeURIComponent(`
const stub = "data:text/javascript," + encodeURIComponent("export const proxyAwareFetch=(u,o)=>globalThis.fetch(u,o);export default proxyAwareFetch;");
export async function resolve(s, c, n) {
  if (s.endsWith("utils/proxyFetch.js") || s === "./proxyFetch.js") return { url: stub, shortCircuit: true };
  if (s === "uuid") return { url: "data:text/javascript,export const v4=()=>crypto.randomUUID();export const v5=()=>crypto.randomUUID();", shortCircuit: true };
  if (s.startsWith("@/")) return n("${root}src/" + s.slice(2) + (/\\.m?js$/.test(s) ? "" : ".js"), c);
  if (s.startsWith("open-sse/")) return n("${root}" + s, c);
  return n(s, c);
}`));
const RealDate = Date;
globalThis.Date = class extends RealDate {
  constructor(...a) { a.length ? super(...a) : super(NOW); }
  static now() { return NOW; }
};
console.log = console.warn = console.error = () => {};
let answers, seen;
globalThis.fetch = async (url, init = {}) => {
  url = String(url);
  const headers = Object.fromEntries(new Headers(init.headers));
  const body = init.body == null ? "" : Buffer.from(init.body).toString("base64");
  seen.push({ method: init.method || "GET", url, headers, body });
  const hit = answers.find(([part]) => url.includes(part));
  const [, status, b, h] = hit || ["", 404, {}];
  return new Response(typeof b === "string" ? b : JSON.stringify(b), { status, headers: h });
};
const { getUsageForProvider } = await import(root + "open-sse/services/usage.js");
const out = [];
for (const [name, conn, res] of cases) {
  answers = res; seen = [];
  let result, error;
  // A token of its own keeps one case's cache out of the next.
  try { result = await getUsageForProvider(conn, null, { force: true }); } catch (e) { error = e.message; }
  out.push({ name, conn, answers: res.map(([part, status, body, headers]) => ({ part, status, body: typeof body === "string" ? body : JSON.stringify(body), headers })), requests: seen, result, error });
}
writeFileSync(new URL("quota.json", import.meta.url), JSON.stringify(out, null, 1) + "\n");
process.exit(0);
