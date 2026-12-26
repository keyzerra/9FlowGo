// Sends one conversation to a model through the dashboard chat and reports the
// answer as it arrives. Resolves to { text, ms, ttftMs, tokens }.
export async function askModel({ model, messages, signal, onText, onThinking }) {
  const started = performance.now();
  const since = () => Math.round(performance.now() - started);
  const res = await fetch("/api/dashboard/chat/completions", {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "text/event-stream" },
    body: JSON.stringify({ model, messages, stream: true, stream_options: { include_usage: true } }),
    signal,
  });
  if (!res.ok) {
    const data = await res.json().catch(() => ({}));
    throw new Error(data?.error?.message || (typeof data?.error === "string" ? data.error : "") || `The request failed (${res.status})`);
  }

  let text = "";
  let ttftMs = 0;
  let tokens = 0;
  const take = (chunk) => {
    if (chunk?.error) throw new Error(chunk.error.message || String(chunk.error));
    if (chunk?.usage?.completion_tokens) tokens = chunk.usage.completion_tokens;
    const part = chunk?.choices?.[0];
    const words = part?.delta?.content ?? part?.message?.content;
    if (typeof words === "string" && words) {
      if (!ttftMs) ttftMs = Math.max(1, since());
      text += words;
      onText(text);
    } else if (part?.delta?.reasoning_content || part?.delta?.reasoning) {
      onThinking();
    }
  };

  if (!(res.headers.get("content-type") || "").includes("text/event-stream")) {
    take(await res.json());
  } else {
    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let rest = "";
    for (;;) {
      const { value, done } = await reader.read();
      rest += done ? decoder.decode() : decoder.decode(value, { stream: true });
      const lines = rest.split(/\r?\n/);
      rest = done ? "" : lines.pop();
      for (const line of lines) {
        if (!line.startsWith("data:")) continue;
        const data = line.slice(5).trim();
        if (!data || data === "[DONE]") continue;
        let chunk;
        try { chunk = JSON.parse(data); } catch { continue; }
        take(chunk);
      }
      if (done) break;
    }
  }
  if (!text.trim()) throw new Error("The model returned an empty answer");
  return { text, ms: since(), ttftMs, tokens: tokens || Math.ceil(text.length / 4) };
}
