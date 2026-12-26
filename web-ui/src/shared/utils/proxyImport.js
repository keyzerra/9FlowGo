// Reads one pasted proxy: "scheme://user:pass@host:port" or "host:port:user:pass".
export function parseProxyLine(line) {
  const trimmed = line.trim();
  if (!trimmed) return null;

  if (trimmed.includes("://")) {
    const parsed = new URL(trimmed);
    const hostLabel = parsed.port ? `${parsed.hostname}:${parsed.port}` : parsed.hostname;
    return { proxyUrl: parsed.toString(), name: `Imported ${hostLabel}` };
  }

  const parts = trimmed.split(":");
  if (parts.length === 4) {
    const [host, port, username, password] = parts;
    if (!host || !port || !username || !password) {
      throw new Error("Invalid host:port:user:pass format");
    }
    const parsed = new URL(`http://${encodeURIComponent(username)}:${encodeURIComponent(password)}@${host}:${port}`);
    return { proxyUrl: parsed.toString(), name: `Imported ${host}:${port}` };
  }

  throw new Error("Unsupported format");
}

export const poolKey = (proxyUrl, noProxy = "") => `${(proxyUrl || "").trim()}|||${(noProxy || "").trim()}`;

// Sorts pasted text into new proxies, ones already known, and unreadable lines.
export function readProxyList(text, pools = []) {
  const known = new Set(pools.map((pool) => poolKey(pool.proxyUrl, pool.noProxy)));
  const fresh = [];
  const invalid = [];
  let duplicates = 0;
  text.split(/\r?\n/).forEach((line, index) => {
    try {
      const entry = parseProxyLine(line);
      if (!entry) return;
      const key = poolKey(entry.proxyUrl);
      if (known.has(key)) {
        duplicates += 1;
        return;
      }
      known.add(key);
      fresh.push(entry);
    } catch (error) {
      invalid.push({ line: index + 1, message: error instanceof TypeError ? "Not a valid URL" : error.message });
    }
  });
  return { fresh, invalid, duplicates };
}

// The address without its password, for lists.
export function maskProxyUrl(url) {
  return String(url || "").replace(/^([a-z][a-z0-9+.-]*:\/\/[^:@/]*):[^@/]*@/i, "$1:••••@");
}
