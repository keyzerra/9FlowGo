"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import Link from "next/link";
import PropTypes from "prop-types";
import { Button, ModelSelectModal, SegmentedControl, Toggle } from "@/shared/components";
import ActionMenu from "@/shared/components/ActionMenu";
import { useNotificationStore } from "@/store/notificationStore";
import { renderMarkdown } from "@/shared/utils/safeMarkdown";
import { askModel } from "@/shared/utils/askModel";
import { modelName, seconds } from "./modelName";
import Benchmark from "./Benchmark";
import Leaderboard from "./Leaderboard";

const SIDES = ["a", "b"];
const RANDOM_TRIES = 3; // models drawn for a random side before giving up
const EMPTY_BOARD = { standings: [], battles: [], total: 0 };
const EXAMPLES = [
  "Explain recursion to a ten-year-old.",
  "Write a function that finds the longest palindrome in a string.",
  "Plan a three-day trip to Yogyakarta on a small budget.",
];
const VOTES = [
  { value: "a", label: "A is better" },
  { value: "tie", label: "Tie" },
  { value: "bad", label: "Both are bad" },
  { value: "b", label: "B is better" },
];

const draw = (pool, not) => {
  const left = pool.filter((m) => !not.includes(m));
  return left.length ? left[Math.floor(Math.random() * left.length)] : null;
};
const newSide = (choice) => ({ model: choice, random: !choice, answers: [], status: "idle", error: "", ms: 0, ttftMs: 0, tokens: 0 });

export default function ArenaClient() {
  const notify = useNotificationStore();
  const [tab, setTab] = useState("battle");
  const [benched, setBenched] = useState(false); // opened once; a test goes on behind the other tabs
  const [board, setBoard] = useState(EMPTY_BOARD);
  const [pool, setPool] = useState(null); // null while loading
  const [choices, setChoices] = useState([null, null]); // null = random
  const [picking, setPicking] = useState(-1);
  const [blind, setBlind] = useState(true);
  const [draft, setDraft] = useState("");
  const [prompts, setPrompts] = useState([]);
  const [sides, setSides] = useState({ a: newSide(null), b: newSide(null) });
  const [result, setResult] = useState(null); // { outcome, moved: { a, b } } after the vote
  const [voting, setVoting] = useState(false);
  const abortRef = useRef(null);
  const inputRef = useRef(null);

  useEffect(() => {
    const load = async (url, store) => {
      try {
        const res = await fetch(url, { cache: "no-store" });
        const data = await res.json();
        if (!res.ok) throw new Error(data.error);
        store(data);
      } catch (error) {
        console.error("arena:", error);
        if (url.endsWith("models")) setPool([]);
      }
    };
    load("/api/arena", setBoard);
    load("/api/arena/models", (d) => setPool(d.models || []));
    return () => abortRef.current?.abort();
  }, []);

  const busy = SIDES.some((s) => sides[s].status === "waiting" || sides[s].status === "writing");
  const started = prompts.length > 0;
  const failed = SIDES.filter((s) => sides[s].status === "error");
  const canVote = started && !busy && !failed.length && !result;
  const named = !blind || !!result;
  const needsPool = choices.includes(null);
  const short = pool && needsPool && pool.filter((m) => !choices.includes(m)).length < choices.filter((c) => !c).length;
  const twins = choices[0] && choices[0] === choices[1];

  const patch = useCallback((side, change) => {
    setSides((prev) => ({ ...prev, [side]: { ...prev[side], ...(typeof change === "function" ? change(prev[side]) : change) } }));
  }, []);

  // One side answers `texts` (every prompt so far). A random model that fails on
  // the first turn is replaced by another one.
  const answer = async (side, start, texts, taken, signal) => {
    let { model } = start;
    const history = texts.flatMap((text, i) => [{ role: "user", content: text }, ...(start.answers[i] ? [{ role: "assistant", content: start.answers[i] }] : [])]);
    const turn = texts.length - 1;
    for (let tries = 1; ; tries += 1) {
      patch(side, { model, status: "waiting", error: "" });
      try {
        const done = await askModel({
          model,
          messages: history,
          signal,
          onThinking: () => {},
          onText: (text) => patch(side, (s) => ({ status: "writing", answers: [...s.answers.slice(0, turn), text] })),
        });
        patch(side, (s) => ({
          status: "done", answers: [...s.answers.slice(0, turn), done.text],
          ms: s.ms + done.ms, ttftMs: s.ttftMs || done.ttftMs, tokens: s.tokens + done.tokens,
        }));
        return;
      } catch (error) {
        if (error.name === "AbortError") {
          patch(side, { status: "error", error: "Stopped" });
          return;
        }
        const next = start.random && turn === 0 && tries < RANDOM_TRIES ? draw(pool || [], taken) : null;
        patch(side, (s) => ({ status: next ? "waiting" : "error", error: error.message, answers: s.answers.slice(0, turn) }));
        if (!next) return;
        taken.push(next);
        model = next;
      }
    }
  };

  const run = (current, texts, only = SIDES) => {
    const controller = new AbortController();
    abortRef.current = controller;
    const taken = SIDES.map((s) => current[s].model).filter(Boolean);
    only.forEach((s) => answer(s, current[s], texts, taken, controller.signal));
  };

  const send = (text) => {
    const words = text.trim();
    if (!words || busy || result || failed.length || twins || (needsPool && !pool) || short) return;
    let current = sides;
    if (!started) {
      const taken = choices.filter(Boolean);
      const pair = choices.map((choice) => {
        const model = choice || draw(pool, taken);
        if (!choice) taken.push(model);
        return { ...newSide(model), random: !choice };
      });
      // Hidden names only mean something if the order gives nothing away.
      if (blind && Math.random() < 0.5) pair.reverse();
      current = { a: pair[0], b: pair[1] };
      setSides(current);
    }
    const texts = [...prompts, words];
    setPrompts(texts);
    setDraft("");
    run(current, texts);
  };

  const reset = (keepPair) => {
    abortRef.current?.abort();
    if (keepPair) setChoices([sides.a.model, sides.b.model]);
    setPrompts([]);
    setResult(null);
    setSides({ a: newSide(null), b: newSide(null) });
    requestAnimationFrame(() => inputRef.current?.focus());
  };

  const vote = async (outcome) => {
    if (!canVote || voting) return;
    setVoting(true);
    const measured = (s) => ({ ms: Math.round(sides[s].ms / prompts.length), ttftMs: sides[s].ttftMs, tokens: sides[s].tokens });
    try {
      const res = await fetch("/api/arena", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ modelA: sides.a.model, modelB: sides.b.model, outcome, blind, a: measured("a"), b: measured("b") }),
      });
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || "The vote was not saved");
      const rating = (list, model) => list.find((x) => x.model === model)?.rating ?? 1000;
      const moved = (model) => ({ now: rating(data.standings, model), by: rating(data.standings, model) - rating(board.standings, model) });
      setResult({ outcome, moved: { a: moved(data.battle.modelA), b: moved(data.battle.modelB) } });
      setBoard(data);
    } catch (error) {
      notify.error(error.message);
    } finally {
      setVoting(false);
    }
  };

  const remove = async (id) => {
    try {
      const res = await fetch(`/api/arena${id ? `/${id}` : ""}`, { method: "DELETE" });
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || "Could not delete");
      setBoard(data);
    } catch (error) {
      notify.error(error.message);
    }
  };

  let blocked = "";
  if (!started) {
    if (twins) blocked = "Both sides are the same model. Change one of them.";
    else if (needsPool && !pool) blocked = "Looking up your models...";
    else if (short) blocked = "A battle needs two models. Connect a provider first.";
  }

  return (
    <div className="kz-arena">
      <SegmentedControl
        ariaLabel="Arena view"
        value={tab}
        onChange={(next) => { setTab(next); if (next === "bench") setBenched(true); }}
        options={[{ value: "battle", label: "Battle" }, { value: "bench", label: "Benchmark" }, { value: "board", label: "Leaderboard" }]}
      />

      {benched && <div className="kz-arena-bench" hidden={tab !== "bench"}><Benchmark standings={board.standings} /></div>}
      {tab === "bench" ? null : tab === "board" ? (
        <Leaderboard board={board} onDelete={remove} onStart={() => setTab("battle")} />
      ) : (
        <>
          {!started ? (
            <section className="lg-surface kz-arena-panel kz-arena-setup">
              <h2>One prompt, two models, your verdict</h2>
              <p>Both answer the same prompt side by side. Pick the better one and the ranking updates. A battle sends two requests on your own accounts.</p>
              <div className="kz-arena-slots">
                {[0, 1].map((i) => (
                  <Slot
                    key={i}
                    label={i ? "Second model" : "First model"}
                    model={choices[i]}
                    onRandom={() => setChoices((c) => c.map((m, k) => (k === i ? null : m)))}
                    onPick={() => setPicking(i)}
                  />
                ))}
              </div>
              <Toggle size="sm" checked={blind} onChange={setBlind} label="Hide the names until I vote" />
              <div className="kz-arena-examples">
                {EXAMPLES.map((text) => <button key={text} type="button" onClick={() => { setDraft(text); inputRef.current?.focus(); }}>{text}</button>)}
              </div>
            </section>
          ) : (
            prompts.map((prompt, turn) => (
              <section key={turn} className="kz-arena-turn">
                <p className="kz-arena-prompt">{prompt}</p>
                <div className="kz-arena-pair">
                  {SIDES.map((s) => (
                    <AnswerPanel
                      key={s}
                      letter={s.toUpperCase()}
                      side={sides[s]}
                      text={sides[s].answers[turn] || ""}
                      last={turn === prompts.length - 1}
                      named={named}
                      result={turn === prompts.length - 1 && result ? { won: result.outcome === s, ...result.moved[s] } : null}
                      onRetry={busy || result ? null : () => run(sides, prompts, [s])}
                    />
                  ))}
                </div>
              </section>
            ))
          )}

          <div className="kz-arena-dock">
            {canVote && (
              <div className="kz-arena-votes" role="group" aria-label="Which answer is better?">
                {VOTES.map((v) => (
                  <Button key={v.value} variant={v.value === "a" || v.value === "b" ? "primary" : "secondary"} disabled={voting} onClick={() => vote(v.value)}>{v.label}</Button>
                ))}
              </div>
            )}
            {result || (failed.length > 0 && !busy) ? (
              <div className="kz-arena-votes">
                {result && <Button variant="secondary" onClick={() => reset(true)}>Rematch</Button>}
                <Button variant={result ? "primary" : "secondary"} onClick={() => reset(false)}>New battle</Button>
              </div>
            ) : (
              <form className="lg-surface" onSubmit={(e) => { e.preventDefault(); send(draft); }}>
                <textarea
                  ref={inputRef}
                  value={draft}
                  rows={started ? 1 : 3}
                  aria-label="Prompt"
                  placeholder={started ? "Ask both a follow-up, or vote" : "Ask both models something"}
                  onChange={(e) => setDraft(e.target.value)}
                  onKeyDown={(e) => { if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) { e.preventDefault(); send(draft); } }}
                />
                {busy
                  ? <Button variant="secondary" onClick={() => abortRef.current?.abort()}>Stop</Button>
                  : <Button type="submit" disabled={!draft.trim() || !!blocked}>{started ? "Send" : "Start battle"}</Button>}
              </form>
            )}
            {blocked && (
              <p className="kz-arena-blocked" role="status">
                {blocked} {short && <Link href="/dashboard/providers">Open Providers</Link>}
              </p>
            )}
          </div>
        </>
      )}

      {picking >= 0 && (
        <ModelSelectModal
          isOpen
          title={picking ? "Second model" : "First model"}
          onClose={() => setPicking(-1)}
          onSelect={(m) => { if (m?.value) setChoices((c) => c.map((old, k) => (k === picking ? m.value : old))); setPicking(-1); }}
          addedModelValues={choices[picking] ? [choices[picking]] : []}
        />
      )}
    </div>
  );
}

function Slot({ label, model, onRandom, onPick }) {
  const m = model ? modelName(model) : null;
  return (
    <ActionMenu
      label={label}
      className="kz-arena-choice"
      items={[
        { icon: "casino", label: "Random model", onSelect: onRandom },
        { icon: "search", label: "Choose a model", onSelect: onPick },
      ]}
      trigger={({ open, ...props }) => (
        <button type="button" className="kz-arena-slot" {...props}>
          <span><small>{label}</small><b>{m ? m.name : "Random"}</b></span>
          <span className="material-symbols-outlined" aria-hidden="true">{open ? "expand_less" : "expand_more"}</span>
        </button>
      )}
    />
  );
}

Slot.propTypes = { label: PropTypes.string.isRequired, model: PropTypes.string, onRandom: PropTypes.func.isRequired, onPick: PropTypes.func.isRequired };

function AnswerPanel({ letter, side, text, last, named, result, onRetry }) {
  const m = named && side.model ? modelName(side.model) : null;
  const live = last && (side.status === "waiting" || side.status === "writing");
  const html = useMemo(() => (live ? "" : renderMarkdown(text)), [live, text]);
  return (
    <article className={`lg-surface kz-arena-answer ${result?.won ? "is-winner" : ""}`} aria-label={`Answer ${letter}`} aria-busy={live || undefined}>
      <header>
        <b>{letter}</b>
        <span>{m ? <>{m.name}<small>{m.provider}</small></> : "Hidden until you vote"}</span>
        {result && (
          <em>
            {result.now}
            <small className={result.by > 0 ? "is-up" : result.by < 0 ? "is-down" : ""}>{result.by > 0 ? `+${result.by}` : result.by}</small>
          </em>
        )}
      </header>
      {live ? (
        <div className="kz-arena-text is-live">{text || <span className="kz-arena-wait">Thinking...</span>}</div>
      ) : last && side.status === "error" ? (
        <div className="kz-arena-text kz-arena-error" role="alert">
          <p>{side.error === "Stopped" ? "Stopped before the answer was complete." : named ? side.error : side.error.replace(/^\[[^\]]+\]\s*/, "").replaceAll(side.model, "This model")}</p>
          {onRetry && <Button size="sm" variant="secondary" onClick={onRetry}>Try again</Button>}
        </div>
      ) : (
        <div className="kz-arena-text kz-md" dangerouslySetInnerHTML={{ __html: html }} />
      )}
      {result && <footer>{seconds(side.ms)}, first word after {seconds(side.ttftMs)}, {side.tokens.toLocaleString()} tokens</footer>}
    </article>
  );
}

AnswerPanel.propTypes = {
  letter: PropTypes.string.isRequired, side: PropTypes.object.isRequired, text: PropTypes.string, last: PropTypes.bool,
  named: PropTypes.bool, result: PropTypes.object, onRetry: PropTypes.func,
};
