// Package relaydeploy deploys the router's relay worker to serverless
// platforms (Vercel, Cloudflare Workers, Deno Deploy, Netlify) through their
// public APIs, using a token the operator supplies for that one call.
//
// The worker differs from the original's on purpose: it refuses requests
// without the shared secret (x-relay-auth, compared in constant time), only
// forwards to a plain scheme://host target, and strips the relay headers and
// the caller's address before forwarding, so a deployed relay is not an open proxy.
package relaydeploy

import (
	"encoding/json"
	"fmt"
	"strings"
)

// shared JS: auth check and target validation, used by every template.
const relayCore = `const SECRET = __SECRET__;
const DROP = new Set(["x-relay-target", "x-relay-path", "x-relay-auth", "host", "content-length", "connection", "keep-alive",
  "proxy-authenticate", "proxy-authorization", "proxy-connection", "te", "trailer", "transfer-encoding", "upgrade", "x-real-ip", "forwarded"]);
// Neither the connection's own headers nor the caller's address may reach the target.
function dropped(k) {
  k = k.toLowerCase();
  return DROP.has(k) || k.startsWith("cf-") || k.startsWith("x-forwarded-") || k.startsWith("x-vercel-") || k.startsWith("x-nf-");
}
function safeEqual(a, b) {
  if (typeof a !== "string" || a.length !== b.length) return false;
  let r = 0;
  for (let i = 0; i < a.length; i++) r |= a.charCodeAt(i) ^ b.charCodeAt(i);
  return r === 0;
}
function relayTarget(get) {
  if (!safeEqual(get("x-relay-auth") || "", SECRET)) return { status: 403, error: "auth" };
  const target = get("x-relay-target") || "";
  const path = get("x-relay-path") || "/";
  if (!/^https?:\/\/[A-Za-z0-9.-]+(:[0-9]{1,5})?$/.test(target)) return { status: 400, error: "target" };
  if (!path.startsWith("/") || path.startsWith("//")) return { status: 400, error: "path" };
  return { url: target + path };
}
`

const fetchWorker = relayCore + `
async function handle(request) {
  const t = relayTarget((k) => request.headers.get(k));
  if (t.error) {
    return new Response(JSON.stringify({ error: "relay: " + t.error }), {
      status: t.status, headers: { "content-type": "application/json", "x-relay-error": t.error },
    });
  }
  const headers = new Headers();
  for (const [k, v] of request.headers) if (!dropped(k)) headers.set(k, v);
  const hasBody = request.method !== "GET" && request.method !== "HEAD";
  try {
    const upstream = await fetch(t.url, {
      method: request.method, headers, redirect: "manual",
      body: hasBody ? request.body : undefined, ...(hasBody ? { duplex: "half" } : {}),
    });
    return new Response(upstream.body, { status: upstream.status, headers: upstream.headers });
  } catch (e) {
    return new Response(JSON.stringify({ error: "relay: upstream fetch failed" }), {
      status: 502, headers: { "content-type": "application/json", "x-relay-error": "fetch" },
    });
  }
}
`

// Netlify digest-deployed functions run on the Lambda-compatible runtime:
// CommonJS handler, string bodies (responses are buffered).
const netlifyWorker = relayCore + `
exports.handler = async (event) => {
  const lower = {};
  for (const [k, v] of Object.entries(event.headers || {})) lower[k.toLowerCase()] = v;
  const t = relayTarget((k) => lower[k]);
  if (t.error) {
    return { statusCode: t.status, headers: { "content-type": "application/json", "x-relay-error": t.error },
      body: JSON.stringify({ error: "relay: " + t.error }) };
  }
  const headers = {};
  for (const [k, v] of Object.entries(lower)) if (!dropped(k)) headers[k] = v;
  const hasBody = event.httpMethod !== "GET" && event.httpMethod !== "HEAD" && event.body;
  try {
    const upstream = await fetch(t.url, {
      method: event.httpMethod, headers, redirect: "manual",
      body: hasBody ? (event.isBase64Encoded ? Buffer.from(event.body, "base64") : event.body) : undefined,
    });
    const out = {};
    upstream.headers.forEach((v, k) => { out[k] = v; });
    const type = upstream.headers.get("content-type") || "";
    const isText = /^(text\/|[^;]*json|[^;]*event-stream|[^;]*javascript|[^;]*xml|[^;]*urlencoded)/i.test(type);
    const raw = Buffer.from(await upstream.arrayBuffer());
    return { statusCode: upstream.status, headers: out, body: isText ? raw.toString("utf8") : raw.toString("base64"), isBase64Encoded: !isText };
  } catch (e) {
    return { statusCode: 502, headers: { "content-type": "application/json", "x-relay-error": "fetch" },
      body: JSON.stringify({ error: "relay: upstream fetch failed" }) };
  }
};
`

func withSecret(src, secret string) (string, error) {
	if len(secret) < 32 || strings.ContainsAny(secret, "\r\n") {
		return "", fmt.Errorf("invalid relay secret")
	}
	lit, _ := json.Marshal(secret) // a JS string literal
	return strings.Replace(src, "__SECRET__", string(lit), 1), nil
}

// Source returns the worker source for a platform with the secret baked in.
func Source(platform, secret string) (string, error) {
	var src string
	switch platform {
	case "vercel":
		src = "export const config = { runtime: \"edge\" };\n" + fetchWorker + "export default handle;\n"
	case "cloudflare", "relay":
		src = fetchWorker + "export default { fetch: (request) => handle(request) };\n"
	case "deno":
		src = fetchWorker + "Deno.serve(handle);\n"
	case "netlify":
		src = netlifyWorker
	default:
		return "", fmt.Errorf("unknown relay platform %q", platform)
	}
	return withSecret(src, secret)
}
