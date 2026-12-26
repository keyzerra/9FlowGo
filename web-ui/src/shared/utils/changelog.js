// Reads CHANGELOG.md, which has 9router's format: "# v1.2.3 (date)" releases, "## Features" sections
// and "- **Scope**: text (thanks @who, #123)" entries.

const RELEASE = /^#\s+(v?\d\S*)\s*(?:\(([^)]*)\))?/;
const SECTION = /^##+\s+(.+)/;
const ENTRY = /^\s*[-*]\s+(.*)/;
const CREDIT = /\s*\(thanks\s+([^()]*)\)/gi;

function parseEntry(raw) {
  const credits = [];
  let text = raw.replace(CREDIT, (_, who) => {
    credits.push(who.trim());
    return "";
  });
  let scope = "";
  const lead = text.match(/^\*\*([^*]+)\*\*(:?)\s*/);
  if (lead) {
    scope = lead[1].replace(/:$/, "");
    text = text.slice(lead[0].length);
    text = text.charAt(0).toUpperCase() + text.slice(1);
  }
  return { scope, text: text.trim(), credits: credits.join(", ") };
}

export function parseChangelog(markdown) {
  const releases = [];
  let release = null;
  let section = null;
  let raw = null;
  const flush = () => {
    if (raw !== null) section.entries.push(parseEntry(raw));
    raw = null;
  };
  const open = (title) => {
    section = { title, entries: [] };
    release.sections.push(section);
  };
  for (const line of markdown.split(/\r?\n/)) {
    const head = line.match(RELEASE);
    if (head) {
      flush();
      release = { version: head[1].replace(/^v/, ""), date: head[2] || "", sections: [] };
      section = null;
      releases.push(release);
      continue;
    }
    if (!release) continue;
    const title = line.match(SECTION);
    if (title) {
      flush();
      open(title[1].trim());
      continue;
    }
    const entry = line.match(ENTRY);
    if (entry) {
      flush();
      if (!section) open("");
      raw = entry[1];
    } else if (!line.trim()) {
      flush();
    } else if (raw !== null) {
      raw += ` ${line.trim()}`; // a wrapped line
    } else {
      if (!section) open("");
      raw = line.trim();
    }
  }
  flush();
  return releases.filter((r) => r.sections.some((s) => s.entries.length));
}

// Splits text into plain, **bold**, `code`, [link](https://…) and #123 parts.
export function inlineParts(text) {
  const parts = [];
  const token = /`([^`]+)`|\*\*([^*]+)\*\*|\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)|#(\d{2,})\b/g;
  let last = 0;
  for (const m of text.matchAll(token)) {
    if (m.index > last) parts.push({ type: "text", text: text.slice(last, m.index) });
    if (m[1]) parts.push({ type: "code", text: m[1] });
    else if (m[2]) parts.push({ type: "bold", text: m[2] });
    else if (m[3]) parts.push({ type: "link", text: m[3], href: m[4] });
    else parts.push({ type: "issue", text: m[0], id: m[5] });
    last = m.index + m[0].length;
  }
  if (last < text.length) parts.push({ type: "text", text: text.slice(last) });
  return parts;
}
