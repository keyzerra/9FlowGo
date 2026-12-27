// The settings of the playground, and the request they make. A setting left
// empty is not sent: the model then uses its own.
export const EMPTY = { system: "", temperature: null, topP: null, maxTokens: "", effort: "", stream: true };

export function optionsOf(settings) {
  const max = Number.parseInt(settings.maxTokens, 10);
  return {
    ...(settings.temperature === null ? {} : { temperature: settings.temperature }),
    ...(settings.topP === null ? {} : { top_p: settings.topP }),
    ...(max > 0 ? { max_tokens: max } : {}),
    ...(settings.effort ? { reasoning_effort: settings.effort } : {}),
    stream: settings.stream,
  };
}

export function messagesOf(settings, turns) {
  const system = settings.system.trim();
  return [
    ...(system ? [{ role: "system", content: system }] : []),
    ...turns.filter((t) => t.text || t.images?.length).map((t) => ({
      role: t.role,
      content: t.images?.length
        ? [...(t.text ? [{ type: "text", text: t.text }] : []), ...t.images.map((url) => ({ type: "image_url", image_url: { url } }))]
        : t.text,
    })),
  ];
}

const shorten = (messages) => messages.map((m) => (typeof m.content === "string" ? m : {
  ...m,
  content: m.content.map((c) => (c.image_url ? { ...c, image_url: { url: `${c.image_url.url.slice(0, c.image_url.url.indexOf(",") + 1)}...` } } : c)),
}));

function python(value, pad = "") {
  const deep = `${pad}    `;
  if (value === true) return "True";
  if (value === false) return "False";
  if (Array.isArray(value)) return `[\n${value.map((v) => `${deep}${python(v, deep)},\n`).join("")}${pad}]`;
  if (value && typeof value === "object") return `{${Object.entries(value).map(([k, v]) => `${JSON.stringify(k)}: ${python(v, pad)}`).join(", ")}}`;
  return JSON.stringify(value);
}

// The same request for use elsewhere. The key is never filled in.
export function codeFor(language, { base, model, settings, turns }) {
  const { stream, ...options } = optionsOf(settings);
  const lastQuestion = turns.findLastIndex((t) => t.role === "user");
  const asked = shorten(messagesOf(settings, turns.slice(0, lastQuestion + 1)));
  const messages = asked.some((m) => m.role === "user") ? asked : [...asked, { role: "user", content: "Hello!" }];
  const body = { model, messages, ...options, ...(stream ? { stream: true } : {}) };
  if (language === "python") {
    const args = Object.entries(body).map(([k, v]) => `    ${k}=${python(v, "    ")},\n`).join("");
    return `from openai import OpenAI\n\nclient = OpenAI(base_url="${base}", api_key="YOUR_API_KEY")\n\n${stream ? "stream" : "answer"} = client.chat.completions.create(\n${args})\n\n`
      + (stream ? "for part in stream:\n    if part.choices:\n        print(part.choices[0].delta.content or \"\", end=\"\")\n" : "print(answer.choices[0].message.content)\n");
  }
  if (language === "javascript") {
    return `import OpenAI from "openai";\n\nconst client = new OpenAI({ baseURL: "${base}", apiKey: "YOUR_API_KEY" });\n\nconst ${stream ? "stream" : "answer"} = await client.chat.completions.create(${JSON.stringify(body, null, 2)});\n\n`
      + (stream ? "for await (const part of stream) {\n  process.stdout.write(part.choices[0]?.delta?.content ?? \"\");\n}\n" : "console.log(answer.choices[0].message.content);\n");
  }
  return `curl ${base}/chat/completions \\\n  -H "Authorization: Bearer YOUR_API_KEY" \\\n  -H "Content-Type: application/json" \\\n  -d '${JSON.stringify(body, null, 2).replaceAll("'", "'\\''")}'\n`;
}
