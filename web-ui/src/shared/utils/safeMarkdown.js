import { Marked } from "marked";

const escape = (text) => String(text).replace(/[&<>"']/g, (c) => `&#${c.charCodeAt(0)};`);
const safeUrl = (url) => (/^(https?:|mailto:)/i.test(String(url || "").trim()) ? String(url).trim() : "");

// Markdown written by a model is not trusted: its HTML shows as text, links open
// apart, and pictures become links so that nothing is fetched on its own.
const marked = new Marked({
  gfm: true,
  breaks: true,
  renderer: {
    html({ text }) {
      return escape(text);
    },
    link({ href, tokens }) {
      const label = this.parser.parseInline(tokens);
      const url = safeUrl(href);
      return url ? `<a href="${escape(url)}" target="_blank" rel="noopener noreferrer">${label}</a>` : label;
    },
    image({ href, text }) {
      const url = safeUrl(href);
      const label = escape(text || href || "image");
      return url ? `<a href="${escape(url)}" target="_blank" rel="noopener noreferrer">${label}</a>` : label;
    },
  },
});

export function renderMarkdown(text) {
  return marked.parse(String(text || ""));
}
