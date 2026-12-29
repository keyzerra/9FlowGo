"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import PropTypes from "prop-types";
import { Button, Modal, ModelSelectModal, SegmentedControl } from "@/shared/components";
import Drawer from "@/shared/components/Drawer";
import ProviderIcon from "@/shared/components/ProviderIcon";
import { useCopyToClipboard } from "@/shared/hooks/useCopyToClipboard";
import { askModel } from "@/shared/utils/askModel";
import { renderMarkdown } from "@/shared/utils/safeMarkdown";
import { translate } from "@/i18n/runtime";
import { useNotificationStore } from "@/store/notificationStore";
import { modelName, seconds } from "../arena/modelName";
import SettingsPanel from "./SettingsPanel";
import { EMPTY, codeFor, messagesOf, optionsOf } from "./request";

const SETTINGS = "playground.settings"; // kept in this browser
const CHAT = "playground.chat"; // kept until the tab is closed
const MOST_IMAGES = 4;
const MOST_BYTES = 5 * 1024 * 1024;
const LANGUAGES = [
  { value: "curl", label: "curl" },
  { value: "python", label: "Python" },
  { value: "javascript", label: "JavaScript" },
];

// Questions to begin with. A click puts one into the input.
const IDEAS = [
  { icon: "lightbulb", title: "Explain something", text: "Explain how an API works to someone who has never programmed." },
  { icon: "code", title: "Write code", text: "Write a Python function that finds duplicate files in a folder." },
  { icon: "mail", title: "Write a message", text: "Write a short, friendly email that moves a meeting to Friday." },
  { icon: "table_chart", title: "Compare options", text: "Compare SQLite and PostgreSQL for a small web app, in a table." },
];

const newId = () => globalThis.crypto?.randomUUID?.() || `${Date.now()}-${Math.random()}`;
const read = (store, key, fallback) => {
  try {
    return JSON.parse(store.getItem(key)) ?? fallback;
  } catch {
    return fallback;
  }
};
const readImage = (file) => new Promise((resolve, reject) => {
  const reader = new FileReader();
  reader.onload = () => resolve(String(reader.result));
  reader.onerror = () => reject(reader.error);
  reader.readAsDataURL(file);
});

export default function PlaygroundClient() {
  const notify = useNotificationStore();
  const [ready, setReady] = useState(false);
  const [model, setModel] = useState("");
  const [settings, setSettings] = useState(EMPTY);
  const [turns, setTurns] = useState([]);
  const [draft, setDraft] = useState("");
  const [images, setImages] = useState([]);
  const [busy, setBusy] = useState(false);
  const [open, setOpen] = useState(""); // "model", "settings" or "code"
  const abortRef = useRef(null);
  const inputRef = useRef(null);
  const fileRef = useRef(null);
  const listRef = useRef(null);
  const followRef = useRef(true); // the newest words stay in view until the user scrolls up
  const [away, setAway] = useState(false); // scrolled up, away from the newest words

  // What was kept is only known in the browser, after the first render.
  useEffect(() => {
    const kept = read(localStorage, SETTINGS, {});
    const chat = read(sessionStorage, CHAT, []);
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setModel(typeof kept.model === "string" ? kept.model : "");
    setSettings({ ...EMPTY, ...kept.settings });
    setTurns(Array.isArray(chat) ? chat : []);
    setReady(true);
    return () => abortRef.current?.abort();
  }, []);

  useEffect(() => {
    if (!ready) return;
    try { localStorage.setItem(SETTINGS, JSON.stringify({ model, settings })); } catch { /* private mode */ }
  }, [ready, model, settings]);

  useEffect(() => {
    if (!ready || busy) return;
    try {
      sessionStorage.setItem(CHAT, JSON.stringify(turns));
    } catch { // pictures may be too large to keep
      try { sessionStorage.setItem(CHAT, JSON.stringify(turns.map((t) => ({ ...t, images: [] })))); } catch { /* private mode */ }
    }
  }, [ready, busy, turns]);

  useEffect(() => {
    if (followRef.current && listRef.current) listRef.current.scrollTop = listRef.current.scrollHeight;
  }, [turns]);

  const answer = async (before) => {
    const id = newId();
    const controller = new AbortController();
    abortRef.current = controller;
    const patch = (change) => setTurns((list) => list.map((t) => (t.id === id ? { ...t, ...change } : t)));
    followRef.current = true;
    setBusy(true);
    setTurns([...before, { id, role: "assistant", model, text: "", thinking: "", live: true }]);
    try {
      const done = await askModel({
        model,
        messages: messagesOf(settings, before),
        options: optionsOf(settings),
        signal: controller.signal,
        onText: (text) => patch({ text }),
        onThinking: (thinking) => patch({ thinking }),
      });
      patch({ live: false, text: done.text, stats: { ms: done.ms, ttftMs: done.ttftMs, tokens: done.tokens, promptTokens: done.promptTokens }, cut: done.finish === "length" });
    } catch (error) {
      patch(error.name === "AbortError" ? { live: false, stopped: true } : { live: false, error: error.message });
    } finally {
      setBusy(false);
    }
  };

  const send = () => {
    const text = draft.trim();
    if (busy || (!text && !images.length)) return;
    if (!model) { setOpen("model"); return; }
    // An answer that failed says nothing the model should see again.
    const before = turns.filter((t) => !(t.role === "assistant" && !t.text));
    setDraft("");
    setImages([]);
    answer([...before, { id: newId(), role: "user", text, images }]);
  };

  const addImages = async (files) => {
    const wanted = [...files].filter((f) => f.type.startsWith("image/"));
    const fit = wanted.filter((f) => f.size <= MOST_BYTES).slice(0, MOST_IMAGES - images.length);
    if (fit.length < wanted.length) notify.error("Up to 4 images of 5 MB each can be attached.");
    try {
      const urls = await Promise.all(fit.map(readImage));
      setImages((list) => [...list, ...urls].slice(0, MOST_IMAGES));
    } catch {
      notify.error("The image could not be read.");
    }
  };

  // Back to a question: it returns to the input, and what followed goes.
  const edit = (index) => {
    setDraft(turns[index].text);
    setImages(turns[index].images || []);
    setTurns(turns.slice(0, index));
    inputRef.current?.focus();
  };

  const clear = () => {
    abortRef.current?.abort();
    setTurns([]);
    inputRef.current?.focus();
  };

  const toNewest = () => listRef.current?.scrollTo({ top: listRef.current.scrollHeight, behavior: "smooth" });

  if (!ready) return null;
  const empty = !turns.length;
  const chosen = model ? modelName(model) : null;

  return (
    <div className="kz-play">
      <section className={`lg-surface kz-play-chat ${empty ? "is-empty" : ""}`} aria-label="Conversation">
        <header>
          <button type="button" className="kz-play-model" onClick={() => setOpen("model")} disabled={busy} aria-haspopup="dialog">
            {chosen && <ModelIcon m={chosen} />}
            <span><b title={model}>{chosen ? chosen.name : "Choose a model"}</b><small>{chosen ? chosen.provider : "From your connected providers"}</small></span>
            <span className="material-symbols-outlined" aria-hidden="true">expand_more</span>
          </button>
          <Tool icon="code" label="Get the code" onClick={() => setOpen("code")} disabled={!model} />
          <Tool icon="add" label="New chat" onClick={clear} disabled={!turns.length} />
          <Tool icon="tune" label="Settings" onClick={() => setOpen("settings")} className="kz-play-more" />
        </header>

        <div
          ref={listRef}
          className="kz-play-turns custom-scrollbar"
          onScroll={(e) => {
            const el = e.currentTarget;
            const left = el.scrollHeight - el.scrollTop - el.clientHeight;
            followRef.current = left < 48;
            setAway(left > 160);
          }}
        >
          {empty && (
            <div className="kz-play-empty">
              {chosen ? <ModelIcon m={chosen} size={44} /> : <span className="kz-icon-tile" aria-hidden="true"><span className="material-symbols-outlined">forum</span></span>}
              <h2>{chosen ? "What would you like to ask?" : "Choose a model to begin"}</h2>
              <p>The request goes through 9FlowGo like any other and uses your own accounts.</p>
              {!chosen && <Button onClick={() => setOpen("model")}>Choose a model</Button>}
            </div>
          )}
          {turns.map((t, i) => (t.role === "user"
            ? <Question key={t.id} turn={t} onEdit={busy ? null : () => edit(i)} />
            : <Answer key={t.id} turn={t} onAgain={!busy && i === turns.length - 1 && model ? () => answer(turns.slice(0, i)) : null} />))}
        </div>

        <div className="kz-play-dock">
          {away && !empty && (
            <button type="button" className="kz-play-down" onClick={toNewest} aria-label="To the newest answer" title="To the newest answer">
              <span className="material-symbols-outlined" aria-hidden="true">arrow_downward</span>
            </button>
          )}
          <form className="kz-play-input" onSubmit={(e) => { e.preventDefault(); send(); }} onClick={(e) => { if (e.target === e.currentTarget) inputRef.current?.focus(); }}>
            {images.length > 0 && (
              <ul>
                {images.map((url, i) => (
                  <li key={url.slice(-40) + i}>
                    {/* eslint-disable-next-line @next/next/no-img-element */}
                    <img src={url} alt={`Attached image ${i + 1}`} />
                    <button type="button" onClick={() => setImages((list) => list.filter((_, k) => k !== i))} aria-label="Remove this image">
                      <span className="material-symbols-outlined" aria-hidden="true">close</span>
                    </button>
                  </li>
                ))}
              </ul>
            )}
            <textarea
              ref={inputRef}
              rows={1}
              value={draft}
              aria-label="Message"
              placeholder="Ask something"
              onChange={(e) => setDraft(e.target.value)}
              onPaste={(e) => { if (e.clipboardData.files.length) { e.preventDefault(); addImages(e.clipboardData.files); } }}
              onKeyDown={(e) => { if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) { e.preventDefault(); send(); } }}
            />
            <div>
              <Tool icon="image" label="Attach an image" onClick={() => fileRef.current?.click()} disabled={images.length >= MOST_IMAGES} />
              <input ref={fileRef} type="file" accept="image/*" multiple hidden onChange={(e) => { addImages(e.target.files); e.target.value = ""; }} />
              <small>Enter sends, Shift + Enter starts a new line</small>
              {busy
                ? <button type="button" className="kz-play-send is-stop" onClick={() => abortRef.current?.abort()} aria-label="Stop" title="Stop"><span className="material-symbols-outlined fill-1" aria-hidden="true">stop</span></button>
                : <button type="submit" className="kz-play-send" disabled={!draft.trim() && !images.length} aria-label="Send" title="Send"><span className="material-symbols-outlined" aria-hidden="true">arrow_upward</span></button>}
            </div>
          </form>
        </div>

        {empty && (
          <ul className="kz-play-ideas" aria-label="Ideas">
            {IDEAS.map((idea) => (
              <li key={idea.icon}>
                <button type="button" onClick={() => { setDraft(translate(idea.text)); inputRef.current?.focus(); }}>
                  <span className="material-symbols-outlined" aria-hidden="true">{idea.icon}</span>
                  <span><b>{idea.title}</b><span>{idea.text}</span></span>
                </button>
              </li>
            ))}
          </ul>
        )}
      </section>

      <aside className="lg-surface kz-play-side custom-scrollbar" aria-label="Settings">
        <h2>Settings</h2>
        <SettingsPanel settings={settings} onChange={setSettings} />
      </aside>

      <Drawer isOpen={open === "settings"} onClose={() => setOpen("")} title="Settings" width="sm">
        <SettingsPanel settings={settings} onChange={setSettings} />
      </Drawer>
      {open === "model" && (
        <ModelSelectModal
          isOpen
          title="Choose a model"
          onClose={() => setOpen("")}
          onSelect={(m) => { if (m?.value) setModel(m.value); setOpen(""); inputRef.current?.focus(); }}
          addedModelValues={model ? [model] : []}
        />
      )}
      {open === "code" && <CodeModal onClose={() => setOpen("")} model={model} settings={settings} turns={turns.filter((t) => !t.error)} />}
    </div>
  );
}

function ModelIcon({ m, size = 28 }) {
  return <ProviderIcon src={`/providers/${m.icon}.png`} alt="" size={size} className={`${size > 28 ? "size-11 rounded-xl" : "size-7 rounded-md"} shrink-0 object-contain`} fallbackText={m.provider.slice(0, 2).toUpperCase()} />;
}

ModelIcon.propTypes = { m: PropTypes.object.isRequired, size: PropTypes.number };

function Tool({ icon, label, className = "", ...props }) {
  return (
    <button type="button" className={`kz-icon-btn ${className}`} title={label} aria-label={label} {...props}>
      <span className="material-symbols-outlined" aria-hidden="true">{icon}</span>
    </button>
  );
}

Tool.propTypes = { icon: PropTypes.string.isRequired, label: PropTypes.string.isRequired, className: PropTypes.string };

function Question({ turn, onEdit }) {
  return (
    <article className="kz-play-question">
      {turn.images?.length > 0 && (
        <div>
          {/* eslint-disable-next-line @next/next/no-img-element */}
          {turn.images.map((url, i) => <img key={i} src={url} alt={`Attached image ${i + 1}`} />)}
        </div>
      )}
      {turn.text && <p data-i18n-skip="true">{turn.text}</p>}
      {onEdit && <Tool icon="edit" label="Edit and ask again" onClick={onEdit} />}
    </article>
  );
}

Question.propTypes = { turn: PropTypes.object.isRequired, onEdit: PropTypes.func };

function Answer({ turn, onAgain }) {
  const { copied, copy } = useCopyToClipboard();
  const m = modelName(turn.model);
  const html = useMemo(() => (turn.live ? "" : renderMarkdown(turn.text)), [turn.live, turn.text]);
  const s = turn.stats;
  return (
    <article className="kz-play-answer" aria-busy={turn.live || undefined}>
      <ModelIcon m={m} />
      <div>
        <header><b title={turn.model} data-i18n-skip="true">{m.name}</b><small>{m.provider}</small></header>
        {turn.thinking && (
          <details>
            <summary><span className="material-symbols-outlined" aria-hidden="true">neurology</span><span>{turn.live && !turn.text ? "Thinking..." : "Thoughts"}</span><span className="material-symbols-outlined is-caret" aria-hidden="true">expand_more</span></summary>
            <p data-i18n-skip="true">{turn.thinking}</p>
          </details>
        )}
        {turn.live
          ? (turn.text ? <div className="is-live" data-i18n-skip="true">{turn.text}</div> : !turn.thinking && <div className="kz-play-wait" role="status" aria-label="Waiting for the first word..."><i /><i /><i /></div>)
          : turn.text && <div className="kz-md" data-i18n-skip="true" dangerouslySetInnerHTML={{ __html: html }} />}
        {turn.error && (
          <div className="kz-play-error" role="alert">
            <span className="material-symbols-outlined" aria-hidden="true">error</span>
            <p>{turn.error}</p>
            {onAgain && <Button size="sm" variant="secondary" onClick={onAgain}>Try again</Button>}
          </div>
        )}
        {turn.stopped && <p className="kz-play-note">Stopped before the answer was complete.</p>}
        {turn.cut && <p className="kz-play-note">Cut off: the answer reached the longest length you allow, or the model does.</p>}
        {!turn.live && !turn.error && (
          <footer>
            {turn.text && <Tool icon={copied ? "check" : "content_copy"} label={copied ? "Copied" : "Copy"} onClick={() => copy(turn.text)} />}
            {onAgain && <Tool icon="refresh" label="Answer again" onClick={onAgain} />}
            {s && (
              <small>
                <span><i>Time</i> {seconds(s.ms)}</span>
                <span><i>First word</i> {seconds(s.ttftMs)}</span>
                {s.promptTokens > 0 && <span><i>Tokens in</i> {s.promptTokens.toLocaleString()}</span>}
                <span><i>Tokens out</i> {s.tokens.toLocaleString()}</span>
              </small>
            )}
          </footer>
        )}
      </div>
    </article>
  );
}

Answer.propTypes = { turn: PropTypes.object.isRequired, onAgain: PropTypes.func };

function CodeModal({ onClose, model, settings, turns }) {
  const [language, setLanguage] = useState("curl");
  const { copied, copy } = useCopyToClipboard();
  const code = codeFor(language, { base: `${window.location.origin}/v1`, model, settings, turns });
  return (
    <Modal isOpen onClose={onClose} title="Get the code" size="lg">
      <div className="kz-play-code">
        <div>
          <SegmentedControl ariaLabel="Language" options={LANGUAGES} value={language} onChange={setLanguage} size="sm" />
          <Button size="sm" variant="secondary" icon={copied ? "check" : "content_copy"} onClick={() => copy(code)}>{copied ? "Copied" : "Copy"}</Button>
        </div>
        <pre className="custom-scrollbar" data-i18n-skip="true"><code>{code}</code></pre>
        <p>The same request with your present settings and conversation. Replace YOUR_API_KEY with a key from Endpoint &amp; Key.</p>
      </div>
    </Modal>
  );
}

CodeModal.propTypes = { onClose: PropTypes.func.isRequired, model: PropTypes.string.isRequired, settings: PropTypes.object.isRequired, turns: PropTypes.array.isRequired };
