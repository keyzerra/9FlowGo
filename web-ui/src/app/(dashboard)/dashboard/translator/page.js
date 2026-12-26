"use client";

import { useWheelScroll } from "@/shared/hooks/useWheelScroll";
import { useState } from "react";
import { Button } from "@/shared/components";
import { useCopyToClipboard } from "@/shared/hooks/useCopyToClipboard";
import { useTheme } from "@/shared/hooks/useTheme";
import dynamic from "next/dynamic";
import { MONACO_VS_PATH } from "@/shared/constants/monaco";

const Editor = dynamic(
  () => import("@monaco-editor/react").then((mod) => {
    mod.loader.config({ paths: { vs: MONACO_VS_PATH } });
    return mod.default;
  }),
  { ssr: false }
);

// 7 steps matching requestLogger files exactly
const STEPS = [
  { id: 1, label: "Client Request",         file: "1_req_client.json",  lang: "json", desc: "Raw request from client" },
  { id: 2, label: "Source Body",            file: "2_req_source.json",  lang: "json", desc: "After initial conversion" },
  { id: 3, label: "OpenAI Intermediate",    file: "3_req_openai.json",  lang: "json", desc: "source → openai" },
  { id: 4, label: "Target Request",         file: "4_req_target.json",  lang: "json", desc: "openai → target + URL + headers" },
  { id: 5, label: "Provider Response",      file: "5_res_provider.txt", lang: "text", desc: "Raw SSE from provider" },
  { id: 6, label: "OpenAI Response",        file: "6_res_openai.txt",   lang: "text", desc: "target → openai (response)" },
  { id: 7, label: "Client Response",        file: "7_res_client.txt",   lang: "text", desc: "Final response to client" },
];

const STEP_GROUPS = [
  { label: "Request", ids: [1, 2, 3, 4] },
  { label: "Response", ids: [5, 6, 7] },
];

// Editor in the Keyzerra palette instead of the stock VS Code greys.
const defineThemes = (monaco) => {
  monaco.editor.defineTheme("kz-dark", {
    base: "vs-dark",
    inherit: true,
    rules: [
      { token: "string.key.json", foreground: "9CC5BE" },
      { token: "string.value.json", foreground: "E3C77A" },
      { token: "number", foreground: "F0A08C" },
      { token: "keyword.json", foreground: "9FC7B0" },
    ],
    colors: {
      "editor.background": "#00000000",
      "editorGutter.background": "#00000000",
      "editorWidget.background": "#17302E",
      "editor.foreground": "#E8E6DC",
      "editorLineNumber.foreground": "#5F7A76",
      "editorLineNumber.activeForeground": "#E8E6DC",
      "editor.lineHighlightBackground": "#E8E6DC0D",
      "editor.lineHighlightBorder": "#00000000",
      "editor.selectionBackground": "#46605D",
    },
  });
  monaco.editor.defineTheme("kz-light", {
    base: "vs",
    inherit: true,
    rules: [
      { token: "string.key.json", foreground: "1D3C3A" },
      { token: "string.value.json", foreground: "8A5A0B" },
      { token: "number", foreground: "A4482F" },
      { token: "keyword.json", foreground: "2F7A57" },
    ],
    colors: {
      "editor.background": "#00000000",
      "editorGutter.background": "#00000000",
      "editorWidget.background": "#F4F2EA",
      "editor.foreground": "#1D3C3A",
      "editorLineNumber.foreground": "#8EA19C",
      "editorLineNumber.activeForeground": "#1D3C3A",
      "editor.lineHighlightBackground": "#1D3C3A0D",
      "editor.lineHighlightBorder": "#00000000",
      "editor.selectionBackground": "#D9D6C8",
    },
  });
};

const EDITOR_OPTIONS = {
  padding: { top: 12, bottom: 12 },
  overviewRulerLanes: 0,
  overviewRulerBorder: false,
  stickyScroll: { enabled: false },
  bracketPairColorization: { enabled: false },
  minimap: { enabled: false },
  fontSize: 12,
  lineNumbers: "on",
  scrollBeyondLastLine: false,
  wordWrap: "on",
  automaticLayout: true,
};

export default function TranslatorPage() {
  const stepsRef = useWheelScroll();
  const { isDark } = useTheme();
  const [contents, setContents] = useState({});
  const [activeId, setActiveId] = useState(1);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState({});
  // Detected from step 1: { provider, model, sourceFormat, targetFormat }
  const [meta, setMeta] = useState(null);

  const setLoad = (key, val) => setLoading(prev => ({ ...prev, [key]: val }));
  const setContent = (id, val) => setContents(prev => ({ ...prev, [id]: val }));
  const openStep = (id) => {
    setError("");
    setActiveId(id);
  };

  // Load file from logs/translator/
  const handleLoad = async (stepId) => {
    const step = STEPS.find(s => s.id === stepId);
    setError("");
    setLoad(`load-${stepId}`, true);
    try {
      const res = await fetch(`/api/translator/load?file=${step.file}`);
      const data = await res.json();
      if (data.success) {
        setContent(stepId, data.content);
        if (stepId === 1) await detectMeta(data.content);
      } else {
        setError(data.error || "File not found");
      }
    } catch (e) {
      setError(e.message);
    }
    setLoad(`load-${stepId}`, false);
  };

  // Step 1: detect provider/format from model field
  const detectMeta = async (rawContent) => {
    try {
      const body = typeof rawContent === "string" ? JSON.parse(rawContent) : rawContent;
      const res = await fetch("/api/translator/translate", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ step: 1, body })
      });
      const data = await res.json();
      if (data.success) setMeta(data.result);
    } catch { /* ignore */ }
  };

  const save = (file, content) => fetch("/api/translator/save", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ file, content })
  }).catch(() => {});

  // Step 1 → Step 3: source → OpenAI intermediate
  const handleToOpenAI = async () => {
    setError("");
    setLoad("toOpenAI", true);
    try {
      const raw = contents[1];
      const body = JSON.parse(raw);
      // Save input: 1_req_client.json + 2_req_source.json (body only)
      save("1_req_client.json", raw);
      save("2_req_source.json", JSON.stringify({ timestamp: new Date().toISOString(), headers: {}, body: body.body || body }, null, 2));

      const res = await fetch("/api/translator/translate", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ step: 2, body })
      });
      const data = await res.json();
      if (!data.success) { setError(data.error); return; }
      const str = JSON.stringify(data.result.body, null, 2);
      setContent(3, str);
      openStep(3);
    } catch (e) { setError(e.message); }
    finally { setLoad("toOpenAI", false); }
  };

  // Step 3 → Step 4: OpenAI → target + build URL/headers
  const handleToTarget = async () => {
    setError("");
    setLoad("toTarget", true);
    try {
      const raw = contents[3];
      const openaiBody = JSON.parse(raw);
      // Save input: 3_req_openai.json
      save("3_req_openai.json", raw);

      const res = await fetch("/api/translator/translate", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ step: 3, body: { ...openaiBody, provider: meta?.provider, model: meta?.model } })
      });
      const data = await res.json();
      if (!data.success) { setError(data.error); return; }
      // Embed provider + model so Send works even without meta
      const step4Content = { ...data.result, provider: meta?.provider, model: meta?.model };
      setContent(4, JSON.stringify(step4Content, null, 2));
      openStep(4);
    } catch (e) { setError(e.message); }
    finally { setLoad("toTarget", false); }
  };

  // Step 4 → Step 5: send to provider via executor
  const handleSend = async () => {
    setError("");
    setLoad("send", true);
    try {
      const raw = contents[4];
      const step4 = JSON.parse(raw);
      // Save input: 4_req_target.json
      save("4_req_target.json", raw);

      // Read provider/model from step4 content (embedded during build), fallback to meta
      const provider = step4.provider || meta?.provider;
      const model = step4.model || meta?.model;

      if (!provider || !model) {
        setError("Missing provider or model. Please run step 1 first to detect them.");
        return;
      }

      const res = await fetch("/api/translator/send", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ provider, model, body: step4.body || step4 })
      });

      if (!res.ok) {
        const err = await res.json().catch(() => ({ error: res.statusText }));
        setError(err.error || "Send failed");
        return;
      }

      // Accumulate streaming response
      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      let full = "";
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        full += decoder.decode(value, { stream: true });
      }

      setContent(5, full);
      openStep(5);

      // Save to logs/translator/5_res_provider.txt
      await fetch("/api/translator/save", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ file: "5_res_provider.txt", content: full })
      });
    } catch (e) {
      setError(e.message);
    } finally {
      setLoad("send", false);
    }
  };

  const { copied, copy } = useCopyToClipboard();

  const handleCopy = async (id) => {
    if (!contents[id]) return;
    copy(contents[id], `translator-step-${id}`);
  };

  const handleFormat = (id) => {
    try {
      const obj = JSON.parse(contents[id]);
      setContent(id, JSON.stringify(obj, null, 2));
    } catch { setError("This step is not valid JSON, so it can't be formatted."); }
  };

  // Render action button per step
  const getAction = (stepId) => {
    if (stepId === 1) return <Button size="sm" icon="arrow_forward" loading={loading["toOpenAI"]} disabled={!contents[stepId]} onClick={handleToOpenAI}>Convert to OpenAI</Button>;
    if (stepId === 3) return <Button size="sm" icon="arrow_forward" loading={loading["toTarget"]} disabled={!contents[stepId]} onClick={handleToTarget}>Build target request</Button>;
    if (stepId === 4) return <Button size="sm" icon="send" loading={loading["send"]} disabled={!contents[stepId]} onClick={handleSend}>Send to provider</Button>;
    return null;
  };

  const step = STEPS.find((s) => s.id === activeId);
  const content = contents[activeId] || "";
  const metaItems = [
    ["Source format", meta?.sourceFormat],
    ["Target format", meta?.targetFormat],
    ["Provider", meta?.provider],
    ["Model", meta?.model],
  ];

  return (
    <div className="flex min-w-0 flex-col gap-4">
      <dl className="lg-surface kz-meta">
        {metaItems.map(([label, value]) => (
          <div key={label}>
            <dt>{label}</dt>
            <dd className={value ? "" : "is-empty"} title={value || undefined}>{value || "Not detected"}</dd>
          </div>
        ))}
      </dl>

      <div className="lg-surface kz-panel kz-flow">
        <nav ref={stepsRef} className="kz-flow-nav" aria-label="Translation steps">
          {STEP_GROUPS.map((group) => (
            <div key={group.label}>
              <p className="kz-flow-label">{group.label}</p>
              {STEPS.filter((s) => group.ids.includes(s.id)).map((s) => (
                <button
                  key={s.id}
                  type="button"
                  onClick={() => openStep(s.id)}
                  aria-current={activeId === s.id ? "step" : undefined}
                  className={`kz-flow-step ${contents[s.id] ? "is-filled" : ""}`}
                >
                  <span className="kz-flow-num">{s.id}</span>
                  <span className="min-w-0">
                    <span className="block truncate text-[13px]">{s.label}</span>
                    <span className="block truncate text-[11px] opacity-70">
                      {contents[s.id] ? `${contents[s.id].length.toLocaleString()} chars` : "Empty"}
                    </span>
                  </span>
                </button>
              ))}
            </div>
          ))}
        </nav>

        <section className="flex min-w-0 flex-col" aria-label={step.label}>
          <header className="kz-panel-head">
            <div className="min-w-0">
              <h2 className="kz-section-title">{step.label}</h2>
              <p className="truncate text-xs text-text-muted">{step.desc}</p>
            </div>
            <code className="text-[11px] text-text-muted">{step.file}</code>
          </header>
          {error && (
            <p role="alert" className="kz-flow-error">
              <span className="material-symbols-outlined text-[16px]" aria-hidden="true">error</span>
              {error}
            </p>
          )}
          <div className="kz-flow-editor">
            <Editor
              key={step.id}
              height="100%"
              defaultLanguage={step.lang === "text" ? "plaintext" : "json"}
              value={content}
              beforeMount={defineThemes}
              onChange={(v) => {
                setContent(step.id, v || "");
                if (step.id === 1) detectMeta(v || "");
              }}
              theme={isDark ? "kz-dark" : "kz-light"}
              options={EDITOR_OPTIONS}
            />
          </div>
          <footer className="kz-flow-foot">
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant="outline" icon="folder_open" loading={loading[`load-${step.id}`]} onClick={() => handleLoad(step.id)}>Load from log</Button>
              {step.lang === "json" && (
                <Button size="sm" variant="ghost" icon="data_object" disabled={!content} onClick={() => handleFormat(step.id)}>Format</Button>
              )}
              <Button size="sm" variant="ghost" icon={copied === `translator-step-${step.id}` ? "check" : "content_copy"} disabled={!content} onClick={() => handleCopy(step.id)}>Copy</Button>
            </div>
            {getAction(step.id)}
          </footer>
        </section>
      </div>
    </div>
  );
}
