"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import PropTypes from "prop-types";
import { Button, ConfirmModal, ModelSelectModal } from "@/shared/components";
import ProviderIcon from "@/shared/components/ProviderIcon";
import { useNotificationStore } from "@/store/notificationStore";
import { askModel } from "@/shared/utils/askModel";
import { AREAS, SUITE, TASKS, summarize } from "./benchmarkSuite";
import { modelName, seconds } from "./modelName";

const MOST = 4; // models side by side
const RETRY_MS = 1500;

// "cc/x" and "claude/x" are one model.
const keyOf = (id) => {
  const m = modelName(id);
  return `${m.icon}/${m.name}`;
};
const percent = (v) => `${v}%`;
const count = (v) => Math.round(v).toLocaleString();

const METRICS = [
  { group: "Right answers", rows: AREAS.map((a) => ({ id: a.id, label: a.label, show: percent, full: 100, best: Math.max })) },
  {
    group: "Speed",
    rows: [
      { id: "first", label: "First word", hint: "Lower is better", show: seconds, best: Math.min },
      { id: "time", label: "Whole answer", hint: "Lower is better", show: seconds, best: Math.min },
      { id: "speed", label: "Tokens per second", hint: "Higher is better", show: (v) => v.toFixed(v < 10 ? 1 : 0), best: Math.max },
    ],
  },
  {
    group: "Also",
    rows: [
      { id: "tokens", label: "Tokens written", hint: "For all tasks", show: count },
      { id: "rating", label: "Arena rating", hint: "From your votes", show: count, best: Math.max },
    ],
  },
];

const wait = (ms, signal) => new Promise((resolve, reject) => {
  const stop = () => { clearTimeout(timer); reject(new DOMException("Stopped", "AbortError")); };
  const timer = setTimeout(() => { signal.removeEventListener("abort", stop); resolve(); }, ms);
  if (signal.aborted) stop();
  else signal.addEventListener("abort", stop, { once: true });
});

export default function Benchmark({ standings }) {
  const notify = useNotificationStore();
  const [saved, setSaved] = useState(null); // null while loading
  const [chosen, setChosen] = useState([]);
  const [runs, setRuns] = useState({}); // per key: { tasks, error, live }
  const [picking, setPicking] = useState(false);
  const [clearing, setClearing] = useState(false);
  const aborts = useRef({});

  useEffect(() => {
    let gone = false;
    const open = aborts.current;
    (async () => {
      let list = [];
      try {
        const res = await fetch("/api/arena/benchmarks", { cache: "no-store" });
        const data = await res.json();
        if (!res.ok) throw new Error(data.error);
        list = data.benchmarks.filter((b) => b.suite === SUITE);
      } catch (error) {
        console.error("benchmarks:", error);
      }
      if (gone) return;
      setSaved(list);
      setChosen(list.slice(0, MOST).map((b) => b.model));
    })();
    return () => { gone = true; Object.values(open).forEach((c) => c.abort()); };
  }, []);

  const results = useMemo(() => {
    const rating = Object.fromEntries(standings.map((s) => [keyOf(s.model), s.rating]));
    return Object.fromEntries((saved || []).map((b) => {
      const key = keyOf(b.model);
      return [key, { ...b, ...summarize(b.tasks), rating: rating[key] ?? null, passed: Object.fromEntries(b.tasks.map((t) => [t.id, t.passed])) }];
    }));
  }, [saved, standings]);

  const patch = useCallback((key, change) => setRuns((prev) => ({ ...prev, [key]: { ...prev[key], ...change } })), []);

  // One model does the tasks one after the other. Only a complete run is kept:
  // a provider that gives out half-way says nothing about the model.
  const test = async (model) => {
    const key = keyOf(model);
    const controller = new AbortController();
    aborts.current[key] = controller;
    const { signal } = controller;
    const tasks = [];
    patch(key, { tasks, error: "", live: true });
    try {
      for (const task of TASKS) {
        const ask = () => askModel({ model, messages: [{ role: "user", content: task.prompt }], signal, onText: () => {}, onThinking: () => {} });
        let done;
        try {
          done = await ask();
        } catch (error) {
          if (error.name === "AbortError") throw error;
          await wait(RETRY_MS, signal);
          done = await ask();
        }
        tasks.push({ id: task.id, passed: task.check(done.text), ms: done.ms, ttftMs: done.ttftMs, tokens: done.tokens });
        patch(key, { tasks: [...tasks] });
      }
      const res = await fetch("/api/arena/benchmarks", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ model, suite: SUITE, tasks }),
      });
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || "The result was not saved");
      setSaved(data.benchmarks.filter((b) => b.suite === SUITE));
      patch(key, { live: false, tasks: [] });
    } catch (error) {
      patch(key, { live: false, error: error.name === "AbortError" ? "" : error.message, tasks: [] });
    }
  };

  const clear = async () => {
    setClearing(false);
    try {
      const res = await fetch("/api/arena/benchmarks", { method: "DELETE" });
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || "Could not delete");
      setSaved([]);
    } catch (error) {
      notify.error(error.message);
    }
  };

  if (!saved) return null;

  const live = chosen.filter((m) => runs[keyOf(m)]?.live);
  const untested = chosen.filter((m) => !results[keyOf(m)] && !runs[keyOf(m)]?.live);
  const shown = chosen.filter((m) => results[keyOf(m)]);
  const earlier = saved.filter((b) => !chosen.some((m) => keyOf(m) === keyOf(b.model)));
  const add = (model) => setChosen((list) => (list.length >= MOST || list.some((m) => keyOf(m) === keyOf(model)) ? list : [...list, model]));
  const remove = (model) => { aborts.current[keyOf(model)]?.abort(); setChosen((list) => list.filter((m) => m !== model)); };

  return (
    <>
      <section className="lg-surface kz-arena-panel kz-arena-setup kz-bench-setup">
        <h2>Same tasks, measured side by side</h2>
        <p>{`Each model gets ${TASKS.length} short tasks with one right answer, so the score needs no vote. Testing a model sends ${TASKS.length} requests on your own accounts.`}</p>
        <ul className="kz-bench-models">
          {chosen.map((model) => (
            <Chosen
              key={model}
              model={model}
              result={results[keyOf(model)]}
              run={runs[keyOf(model)]}
              onTest={() => test(model)}
              onRemove={() => remove(model)}
            />
          ))}
          {chosen.length < MOST && (
            <li>
              <button type="button" className="kz-bench-add" onClick={() => setPicking(true)}>
                <span className="material-symbols-outlined" aria-hidden="true">add</span>
                <span>Add a model</span>
              </button>
            </li>
          )}
        </ul>
        {earlier.length > 0 && chosen.length < MOST && (
          <div className="kz-bench-earlier">
            <span>Tested before</span>
            {earlier.map((b) => <button key={b.model} type="button" onClick={() => add(b.model)} title={b.model}>{modelName(b.model).name}</button>)}
          </div>
        )}
        <div className="kz-bench-actions">
          {live.length > 0 && <Button variant="secondary" onClick={() => live.forEach((m) => aborts.current[keyOf(m)]?.abort())}>Stop</Button>}
          {untested.length > 0 && (
            <Button onClick={() => untested.forEach((m) => test(m))}>{untested.length === 1 ? "Test the new model" : "Test the new models"}</Button>
          )}
        </div>
      </section>

      {shown.length > 0 && <Comparison models={shown} results={results} onClear={() => setClearing(true)} />}

      {picking && (
        <ModelSelectModal
          isOpen
          title="Add a model"
          onClose={() => setPicking(false)}
          onSelect={(m) => { if (m?.value) add(m.value); setPicking(false); }}
          addedModelValues={chosen}
        />
      )}
      <ConfirmModal
        isOpen={clearing}
        onClose={() => setClearing(false)}
        onConfirm={clear}
        title="Clear the results"
        message="Delete the benchmark results of every model? Your battles stay."
        confirmText="Clear results"
      />
    </>
  );
}

Benchmark.propTypes = { standings: PropTypes.array.isRequired };

function Chosen({ model, result, run, onTest, onRemove }) {
  const m = modelName(model);
  const done = run?.tasks || [];
  return (
    <li className={run?.live ? "is-live" : ""}>
      <Icon m={m} />
      <span className="kz-bench-name">
        <b title={model}>{m.name}</b>
        {run?.live ? <small><span>Task</span> {`${Math.min(done.length + 1, TASKS.length)}/${TASKS.length}`}</small>
          : run?.error ? <small className="is-error" role="alert" title={run.error}>{run.error.replace(/^\[[^\]]+\]\s*/, "")}</small>
            : result ? <small><span>Tested</span> {new Date(result.at).toLocaleDateString(undefined, { dateStyle: "medium" })}</small>
              : <small>Not tested yet</small>}
      </span>
      {result && !run?.live && (
        <button type="button" className="kz-icon-btn" onClick={onTest} title="Test again" aria-label="Test again">
          <span className="material-symbols-outlined" aria-hidden="true">refresh</span>
        </button>
      )}
      <button type="button" className="kz-icon-btn" onClick={onRemove} title="Take out of the comparison" aria-label="Take out of the comparison">
        <span className="material-symbols-outlined" aria-hidden="true">close</span>
      </button>
      {run?.live && (
        <span className="kz-bench-steps" aria-hidden="true">
          {TASKS.map((t, i) => <i key={t.id} className={done[i] ? (done[i].passed ? "is-right" : "is-wrong") : i === done.length ? "is-now" : ""} />)}
        </span>
      )}
    </li>
  );
}

Chosen.propTypes = { model: PropTypes.string.isRequired, result: PropTypes.object, run: PropTypes.object, onTest: PropTypes.func.isRequired, onRemove: PropTypes.func.isRequired };

function Icon({ m }) {
  return <ProviderIcon src={`/providers/${m.icon}.png`} alt="" size={28} className="size-7 shrink-0 rounded-md object-contain" fallbackText={m.provider.slice(0, 2).toUpperCase()} />;
}

Icon.propTypes = { m: PropTypes.object.isRequired };

function Comparison({ models, results, onClear }) {
  const cols = models.map((model) => ({ model, name: modelName(model), r: results[keyOf(model)] }));
  const top = Math.max(...cols.map((c) => c.r.score));
  const alone = cols.length === 1 || cols.every((c) => c.r.score === top);
  return (
    <section className="lg-surface kz-arena-panel" aria-label="Comparison" style={{ "--cols": cols.length }}>
      <div className="kz-arena-head">
        <h2>Comparison</h2>
        <Button size="sm" variant="ghost" onClick={onClear}>Clear results</Button>
      </div>
      <div className="kz-bench" role="table" aria-label="Comparison">
        <div className="kz-bench-row is-top" role="row">
          <span role="columnheader">Score</span>
          {cols.map((c) => (
            <div key={c.model} role="columnheader" className={!alone && c.r.score === top ? "is-best" : ""}>
              <span className="kz-bench-who"><Icon m={c.name} /><b title={c.model}>{c.name.name}</b></span>
              <strong>{c.r.score}<small>%</small></strong>
              <Bar share={c.r.score / 100} />
              <small><span>Right answers</span> {`${c.r.right}/${c.r.total}`}</small>
            </div>
          ))}
        </div>
        {METRICS.map((g) => {
          const rows = g.rows.filter((row) => cols.some((c) => c.r[row.id] !== null));
          return rows.length > 0 && (
            <div key={g.group} role="rowgroup">
              <h3>{g.group}</h3>
              {rows.map((row) => <Metric key={row.id} row={row} cols={cols} />)}
            </div>
          );
        })}
      </div>
      <details className="kz-bench-tasks">
        <summary>Every task<span className="material-symbols-outlined" aria-hidden="true">expand_more</span></summary>
        <div className="kz-bench" role="table" aria-label="Every task">
          {TASKS.map((t) => (
            <div key={t.id} className="kz-bench-row is-task" role="row">
              <span role="rowheader">{t.title}<small>{AREAS.find((a) => a.id === t.area).label}</small></span>
              {cols.map((c) => (
                <div key={c.model} role="cell" className={c.r.passed[t.id] ? "is-right" : "is-wrong"}>
                  <span className="material-symbols-outlined" aria-hidden="true">{c.r.passed[t.id] ? "check" : "close"}</span>
                  <span>{c.r.passed[t.id] ? "Right" : "Wrong"}</span>
                </div>
              ))}
            </div>
          ))}
        </div>
      </details>
      <p className="kz-arena-note">{`A quick check, not a published benchmark: one run of ${TASKS.length} tasks. Speed also depends on your provider and connection at that moment.`}</p>
    </section>
  );
}

Comparison.propTypes = { models: PropTypes.array.isRequired, results: PropTypes.object.isRequired, onClear: PropTypes.func.isRequired };

function Metric({ row, cols }) {
  const values = cols.map((c) => c.r[row.id]);
  const known = values.filter((v) => v !== null);
  const full = row.full || Math.max(...known) || 1;
  const best = row.best && known.length > 1 && new Set(known).size > 1 ? row.best(...known) : null;
  return (
    <div className="kz-bench-row" role="row">
      <span role="rowheader">{row.label}{row.hint && <small>{row.hint}</small>}</span>
      {cols.map((c, i) => (
        <div key={c.model} role="cell" className={best !== null && values[i] === best ? "is-best" : ""}>
          <b>{values[i] === null ? "—" : row.show(values[i])}</b>
          {values[i] !== null && <Bar share={values[i] / full} />}
        </div>
      ))}
    </div>
  );
}

Metric.propTypes = { row: PropTypes.object.isRequired, cols: PropTypes.array.isRequired };

function Bar({ share }) {
  return <i className="kz-bench-bar" aria-hidden="true"><i style={{ width: `${Math.max(0, Math.min(1, share)) * 100}%` }} /></i>;
}

Bar.propTypes = { share: PropTypes.number.isRequired };
