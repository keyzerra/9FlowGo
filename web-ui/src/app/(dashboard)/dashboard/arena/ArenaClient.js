"use client";

import { useCallback, useDeferredValue, useEffect, useMemo, useRef, useState } from "react";
import Link from "next/link";
import PropTypes from "prop-types";
import { Button, ModelSelectModal, SegmentedControl, Toggle } from "@/shared/components";
import ProviderIcon from "@/shared/components/ProviderIcon";
import { useNotificationStore } from "@/store/notificationStore";
import { renderMarkdown } from "@/shared/utils/safeMarkdown";
import { askModel } from "@/shared/utils/askModel";
import { modelName, seconds } from "./modelName";
import Benchmark from "./Benchmark";
import Leaderboard from "./Leaderboard";

const SIDES = ["a", "b"];
const RANDOM_TRIES = 3; // models drawn for a random side before giving up
const THOUGHTS_SHOWN = 600; // characters, the latest
const EMPTY_BOARD = { standings: [], battles: [], total: 0 };
const LIVE = ["waiting", "thinking", "writing"];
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

const VERDICTS = { a: "You chose A.", b: "You chose B.", tie: "You called it a tie.", bad: "You found both bad." };

const draw = (pool, not) => {
  const left = pool.filter((m) => !not.includes(m));
  return left.length ? left[Math.floor(Math.random() * left.length)] : null;
};
const newSide = (choice) => ({ model: choice, random: !choice, answers: [], status: "idle", error: "", thoughts: "", since: 0, ms: 0, ttftMs: 0, tokens: 0 });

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
  const [facing, setFacing] = useState("a"); // the answer a phone shows
  const abortRef = useRef(null);
  const inputRef = useRef(null);
  const lastTurnRef = useRef(null);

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

  // A follow-up comes into view by itself.
  useEffect(() => {
    if (prompts.length > 1) lastTurnRef.current?.scrollIntoView({ block: "start" });
  }, [prompts.length]);

  const busy = SIDES.some((s) => LIVE.includes(sides[s].status));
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
      patch(side, { model, status: "waiting", error: "", thoughts: "", since: Date.now() });
      try {
        const done = await askModel({
          model,
          messages: history,
          signal,
          onThinking: (all) => patch(side, (s) => ({ status: s.status === "waiting" ? "thinking" : s.status, thoughts: all.slice(-THOUGHTS_SHOWN) })),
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
    // A side tried again while the other still answers shares its Stop.
    const controller = busy ? abortRef.current : new AbortController();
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
    setFacing("a");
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

  // From the ranking: a battle with this model against a random one.
  const challenge = (model) => {
    setTab("battle");
    if (busy) return;
    reset(false);
    setChoices([model, null]);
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
        <Leaderboard board={board} onDelete={remove} onStart={() => setTab("battle")} onChallenge={busy ? null : challenge} />
      ) : (
        <>
          {!started ? (
            <form className="lg-surface kz-arena-panel kz-arena-setup" onSubmit={(e) => { e.preventDefault(); send(draft); }}>
              <h2>One prompt, two models, your verdict</h2>
              <p>Both answer the same prompt side by side. Pick the better one and the ranking updates. A battle sends two requests on your own accounts.</p>
              <div className="kz-arena-slots">
                {[0, 1].map((i) => (
                  <Slot
                    key={i}
                    letter={i ? "B" : "A"}
                    model={choices[i]}
                    onRandom={() => setChoices((c) => c.map((m, k) => (k === i ? null : m)))}
                    onPick={() => setPicking(i)}
                  />
                ))}
              </div>
              <div className="kz-arena-ask">
                <Prompt inputRef={inputRef} rows={3} value={draft} onChange={setDraft} onSend={() => send(draft)} placeholder="Ask both models something" />
                <div>
                  <Toggle size="sm" checked={blind} onChange={setBlind} label="Hide the names until I vote" />
                  <Button type="submit" icon="swords" disabled={!draft.trim() || !!blocked}>Start battle</Button>
                </div>
              </div>
              {blocked && (
                <p className="kz-arena-blocked" role="status">
                  {blocked} {short && <Link href="/dashboard/providers">Open Providers</Link>}
                </p>
              )}
              <div className="kz-arena-examples">
                <span>Or try one of these</span>
                {EXAMPLES.map((text) => <button key={text} type="button" aria-pressed={draft === text} onClick={() => { setDraft(text); inputRef.current?.focus(); }}>{text}</button>)}
              </div>
            </form>
          ) : (
            <>
              <div className="kz-arena-switch" role="group" aria-label="Answer to show">
                {SIDES.map((s) => (
                  <button key={s} type="button" aria-pressed={facing === s} onClick={() => setFacing(s)}>
                    <b>{s.toUpperCase()}</b><Status side={sides[s]} />
                  </button>
                ))}
              </div>
              {prompts.map((prompt, turn) => (
                <section key={turn} ref={turn === prompts.length - 1 ? lastTurnRef : undefined} className="kz-arena-turn">
                  <p className="kz-arena-prompt" data-i18n-skip>{prompt}</p>
                  <div className="kz-arena-pair" data-facing={facing}>
                    {SIDES.map((s) => (
                      <AnswerPanel
                        key={s}
                        letter={s.toUpperCase()}
                        side={sides[s]}
                        text={sides[s].answers[turn] || ""}
                        last={turn === prompts.length - 1}
                        named={named}
                        result={turn === prompts.length - 1 && result ? { won: result.outcome === s, ...result.moved[s] } : null}
                        onRetry={result ? null : () => run(sides, prompts, [s])}
                      />
                    ))}
                  </div>
                </section>
              ))}

              <div className="lg-surface kz-arena-dock">
                {busy ? (
                  <div className="kz-arena-line">
                    <span>{failed.length ? "One answer is missing. You can try it again now." : "You can vote when both answers are complete."}</span>
                    <Button variant="secondary" size="sm" icon="stop" onClick={() => abortRef.current?.abort()}>Stop</Button>
                  </div>
                ) : result ? (
                  <div className="kz-arena-line">
                    <span>{VERDICTS[result.outcome]}</span>
                    <Button variant="ghost" size="sm" onClick={() => setTab("board")}>See the ranking</Button>
                    <Button variant="secondary" size="sm" onClick={() => reset(true)}>Same models again</Button>
                    <Button size="sm" onClick={() => reset(false)}>New battle</Button>
                  </div>
                ) : failed.length > 0 ? (
                  <div className="kz-arena-line">
                    <span>Voting needs both answers. Try the missing one again, or start over.</span>
                    <Button variant="secondary" size="sm" onClick={() => reset(false)}>New battle</Button>
                  </div>
                ) : (
                  <>
                    <div className="kz-arena-line">
                      <span>Which answer is better?</span>
                      <Button variant="ghost" size="sm" disabled={voting} onClick={() => reset(false)}>End without a vote</Button>
                    </div>
                    <div className="kz-arena-votes" role="group" aria-label="Which answer is better?">
                      {VOTES.map((v) => (
                        <Button key={v.value} variant={v.value === "a" || v.value === "b" ? "primary" : "secondary"} disabled={voting} onClick={() => vote(v.value)}>{v.label}</Button>
                      ))}
                    </div>
                    <form onSubmit={(e) => { e.preventDefault(); send(draft); }}>
                      <Prompt inputRef={inputRef} rows={1} value={draft} onChange={setDraft} onSend={() => send(draft)} placeholder="Not sure yet? Ask both a follow-up" />
                      <button type="submit" className="kz-icon-btn" disabled={!draft.trim()} title="Send" aria-label="Send">
                        <span className="material-symbols-outlined" aria-hidden="true">arrow_upward</span>
                      </button>
                    </form>
                  </>
                )}
              </div>
            </>
          )}
        </>
      )}

      {picking >= 0 && (
        <ModelSelectModal
          isOpen
          title={picking ? "Model B" : "Model A"}
          onClose={() => setPicking(-1)}
          onSelect={(m) => { if (m?.value) setChoices((c) => c.map((old, k) => (k === picking ? m.value : old))); setPicking(-1); }}
          addedModelValues={choices[picking] ? [choices[picking]] : []}
        />
      )}
    </div>
  );
}

function Slot({ letter, model, onRandom, onPick }) {
  const m = model ? modelName(model) : null;
  return (
    <div className="kz-arena-slot">
      <button type="button" onClick={onPick} aria-label={`Choose model ${letter}`}>
        {m ? <ModelIcon m={m} /> : <span className="material-symbols-outlined" aria-hidden="true">casino</span>}
        <span>
          <small>{`Model ${letter}`}</small>
          <b title={model || undefined}>{m ? m.name : "Random"}</b>
          <small>{m ? m.provider : "Click to choose one yourself"}</small>
        </span>
      </button>
      {m && (
        <button type="button" className="kz-icon-btn" onClick={onRandom} title="Use a random model" aria-label="Use a random model">
          <span className="material-symbols-outlined" aria-hidden="true">close</span>
        </button>
      )}
    </div>
  );
}

Slot.propTypes = { letter: PropTypes.string.isRequired, model: PropTypes.string, onRandom: PropTypes.func.isRequired, onPick: PropTypes.func.isRequired };

function ModelIcon({ m }) {
  return <ProviderIcon src={`/providers/${m.icon}.png`} alt="" size={28} className="size-7 shrink-0 rounded-md object-contain" fallbackText={m.provider.slice(0, 2).toUpperCase()} />;
}

ModelIcon.propTypes = { m: PropTypes.object.isRequired };

function Prompt({ inputRef, rows, value, onChange, onSend, placeholder }) {
  return (
    <textarea
      ref={inputRef}
      value={value}
      rows={rows}
      aria-label="Prompt"
      placeholder={placeholder}
      onChange={(e) => onChange(e.target.value)}
      onKeyDown={(e) => { if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) { e.preventDefault(); onSend(); } }}
    />
  );
}

Prompt.propTypes = {
  inputRef: PropTypes.object, rows: PropTypes.number, value: PropTypes.string.isRequired, onChange: PropTypes.func.isRequired,
  onSend: PropTypes.func.isRequired, placeholder: PropTypes.string,
};

const STATES = { waiting: "Waiting", thinking: "Thinking", writing: "Writing", done: "Done", error: "No answer" };

// What a side is doing, with a running clock: two silent columns look as if one
// waited for the other.
function Status({ side }) {
  const live = LIVE.includes(side.status);
  const [now, setNow] = useState(0);
  useEffect(() => {
    if (!live) return;
    const tick = () => setNow(Date.now());
    const first = setTimeout(tick, 0);
    const timer = setInterval(tick, 1000);
    return () => { clearTimeout(first); clearInterval(timer); };
  }, [live, side.since]);
  if (!STATES[side.status]) return null;
  return (
    <span className={`kz-arena-status is-${side.status}`}>
      <i aria-hidden="true" />
      <span>{STATES[side.status]}</span>
      {live && <time>{`${Math.max(0, Math.floor((now - side.since) / 1000))} s`}</time>}
      {side.status === "done" && <time>{seconds(side.ms)}</time>}
    </span>
  );
}

Status.propTypes = { side: PropTypes.object.isRequired };

function AnswerPanel({ letter, side, text, last, named, result, onRetry }) {
  const m = named && side.model ? modelName(side.model) : null;
  const live = last && LIVE.includes(side.status);
  const shown = useDeferredValue(text);
  const html = useMemo(() => renderMarkdown(shown), [shown]);
  const failed = last && side.status === "error";
  return (
    <article className={`lg-surface kz-arena-answer ${result?.won ? "is-winner" : ""}`} data-side={letter.toLowerCase()} aria-label={`Answer ${letter}`} aria-busy={live || undefined}>
      <header>
        <b>{letter}</b>
        {m && <ModelIcon m={m} />}
        <span>{m ? <>{m.name}<small>{m.provider}</small></> : "Hidden until you vote"}</span>
        {result ? (
          <em>
            {result.now}
            <small className={result.by > 0 ? "is-up" : result.by < 0 ? "is-down" : ""}>{result.by > 0 ? `+${result.by}` : result.by}</small>
          </em>
        ) : last && <Status side={side} />}
      </header>
      {failed ? (
        <div className="kz-arena-text kz-arena-error" role="alert">
          <p>{side.error === "Stopped" ? "Stopped before the answer was complete." : named ? side.error : side.error.replace(/^\[[^\]]+\]\s*/, "").replaceAll(side.model, "This model")}</p>
          {onRetry && <Button size="sm" variant="secondary" onClick={onRetry}>Try again</Button>}
        </div>
      ) : live && !text ? (
        <div className="kz-arena-text kz-arena-thoughts" data-i18n-skip={side.thoughts ? "" : undefined}>
          <div><p>{side.thoughts || "The model has not started yet."}</p></div>
        </div>
      ) : (
        <div className="kz-arena-text kz-md" data-i18n-skip tabIndex={0} dangerouslySetInnerHTML={{ __html: html }} />
      )}
      {result && <footer>{seconds(side.ms)}, first word after {seconds(side.ttftMs)}, {side.tokens.toLocaleString()} tokens</footer>}
    </article>
  );
}

AnswerPanel.propTypes = {
  letter: PropTypes.string.isRequired, side: PropTypes.object.isRequired, text: PropTypes.string, last: PropTypes.bool,
  named: PropTypes.bool, result: PropTypes.object, onRetry: PropTypes.func,
};
