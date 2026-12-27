"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import PropTypes from "prop-types";
import { Button, ModelSelectModal } from "@/shared/components";
import { askModel } from "@/shared/utils/askModel";
import { renderMarkdown } from "@/shared/utils/safeMarkdown";
import { seconds } from "../arena/modelName";
import ModelButton from "./ModelButton";

const LAST_MODEL = "injection.testModel"; // kept in this browser
const SIDES = [
  { letter: "A", title: "Without the instructions" },
  { letter: "B", title: "With the instructions" },
];

/**
 * Asks one model the same question twice, without and with the instructions as
 * they stand in the editor, saved or not. baseModel null: the user picks one.
 */
export default function AbTest({ id, prompt, baseModel }) {
  const [picked, setPicked] = useState("");
  const [picking, setPicking] = useState(false);
  const [question, setQuestion] = useState("");
  const [sides, setSides] = useState([null, null]);
  const abortRef = useRef(null);

  useEffect(() => {
    // Only known in the browser, after the first render.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    try { setPicked(localStorage.getItem(LAST_MODEL) || ""); } catch { /* private mode */ }
    return () => abortRef.current?.abort();
  }, []);

  const chooses = baseModel === null;
  const model = chooses ? picked : baseModel;
  const busy = sides.some((side) => side?.live);
  const missing = !model ? (chooses ? "Choose a model to test with." : "Choose the base model first.") : !prompt ? "Write the instructions first." : "";

  const run = async (event) => {
    event?.preventDefault();
    const text = question.trim();
    if (busy || missing || !text) return;
    const controller = new AbortController();
    abortRef.current = controller;
    setSides([{ live: true, text: "" }, { live: true, text: "" }]);
    const patch = (at, change) => setSides((list) => list.map((side, i) => (i === at ? { ...side, ...change } : side)));
    await Promise.all(SIDES.map(async (_, at) => {
      try {
        const done = await askModel({
          model,
          messages: [{ role: "user", content: text }],
          options: { _injection: { id, prompt: at ? prompt : "" } },
          signal: controller.signal,
          onText: (words) => patch(at, { text: words }),
          onThinking: () => {},
        });
        patch(at, { live: false, ...done });
      } catch (error) {
        patch(at, { live: false, error: error.name === "AbortError" ? "Stopped before the answer was complete." : error.message });
      }
    }));
  };

  return (
    <section className="lg-surface kz-panel" aria-label="Test">
      <header className="kz-panel-head">
        <h2 className="kz-section-title">Test</h2>
        <p>Same model, same question, asked twice</p>
      </header>
      <form className="kz-inj-ask" onSubmit={run}>
        {chooses && <ModelButton model={picked} onClick={() => setPicking(true)} disabled={busy} />}
        <div>
          <textarea
            className="lg-inset"
            rows={1}
            value={question}
            aria-label="Question"
            placeholder="Ask something that should show the difference"
            onChange={(e) => setQuestion(e.target.value)}
            onKeyDown={(e) => { if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) run(e); }}
          />
          {busy
            ? <Button variant="secondary" onClick={() => abortRef.current?.abort()}>Stop</Button>
            : <Button type="submit" disabled={!!missing || !question.trim()}>Compare</Button>}
        </div>
        {missing && <p>{missing}</p>}
      </form>
      <div className="kz-inj-answers">
        {SIDES.map((side, at) => <Answer key={side.letter} {...side} answer={sides[at]} />)}
      </div>
      <ModelSelectModal
        isOpen={picking}
        title="Choose a model"
        providersOnly
        selectedModel={picked}
        onClose={() => setPicking(false)}
        onSelect={(m) => {
          if (!m?.value) return;
          setPicked(m.value);
          try { localStorage.setItem(LAST_MODEL, m.value); } catch { /* private mode */ }
        }}
      />
    </section>
  );
}

AbTest.propTypes = { id: PropTypes.string.isRequired, prompt: PropTypes.string.isRequired, baseModel: PropTypes.string };

function Answer({ letter, title, answer }) {
  const html = useMemo(() => (answer?.live || !answer?.text ? "" : renderMarkdown(answer.text)), [answer]);
  return (
    <article aria-busy={answer?.live || undefined}>
      <header>
        <b data-i18n-skip="true">{letter}</b>
        <span>{title}</span>
      </header>
      {!answer && <p className="is-quiet">The answer appears here.</p>}
      {answer?.live && (answer.text
        ? <div className="is-live" data-i18n-skip="true">{answer.text}</div>
        : <p className="is-quiet">Waiting for the first word...</p>)}
      {html && <div className="kz-md" data-i18n-skip="true" dangerouslySetInnerHTML={{ __html: html }} />}
      {answer?.error && <p className="is-error" role="alert">{answer.error}</p>}
      {answer?.ms > 0 && (
        <footer>
          <span><i>Time</i> {seconds(answer.ms)}</span>
          {answer.promptTokens > 0 && <span><i>Tokens in</i> {answer.promptTokens.toLocaleString()}</span>}
          <span><i>Tokens out</i> {answer.tokens.toLocaleString()}</span>
        </footer>
      )}
    </article>
  );
}

Answer.propTypes = { letter: PropTypes.string.isRequired, title: PropTypes.string.isRequired, answer: PropTypes.object };
