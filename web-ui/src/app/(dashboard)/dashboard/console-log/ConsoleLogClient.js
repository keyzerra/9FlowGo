"use client";

import { useState, useEffect, useMemo, useRef } from "react";
import { Button } from "@/shared/components";
import { CONSOLE_LOG_CONFIG } from "@/shared/constants/config";
import { parseConsoleLine } from "@/shared/utils/consoleLine";
import RawLog, { CopyLog } from "./RawLog";

const LEVELS = ["all", "info", "warn", "error"];
const LEVEL_LABEL = { all: "All", info: "Info", warn: "Warn", error: "Error" };

const ICONS = { request: "arrow_forward", done: "check", error: "close", saver: "savings" };

function LogRow({ row, linked }) {
  return (
    <div className={`kz-log-row kz-log-${row.level} is-${row.kind} ${linked ? "is-linked" : ""}`} data-session={row.session || undefined}>
      <span className="kz-log-time">{row.time || "—"}</span>
      <span className="kz-log-event">
        <span className="material-symbols-outlined kz-log-icon" aria-hidden="true">
          {ICONS[row.kind] || (row.level === "info" ? "terminal" : "warning")}
        </span>
        {row.label}
      </span>
      <div className="kz-log-body">
        <div className="kz-log-line">
          {(row.title || row.status) && (
            <span className="kz-log-title">
              {row.from && <span className="kz-log-from">{row.from} → </span>}
              {row.title}
              {row.status && <span className="kz-log-status">{row.status}</span>}
            </span>
          )}
          {row.stats.map(([k, v]) => <span key={k} className="kz-log-fact"><b>{v}</b> {k}</span>)}
          {row.note && <span className="kz-log-fact">{row.note}</span>}
          {row.facts.map((f, i) => <span key={i} className="kz-log-fact">{f}</span>)}
          {row.fields.map(([k, v]) => <span key={k} className="kz-log-fact"><span className="kz-log-key">{k}</span> {v}</span>)}
        </div>
        {row.detail && <p className="kz-log-detail">{row.detail}</p>}
        {row.url && <p className="kz-log-url">{row.url}</p>}
      </div>
      <span className="kz-log-duration">{row.duration}</span>
    </div>
  );
}

export default function ConsoleLogClient() {
  const [logs, setLogs] = useState([]);
  const [connected, setConnected] = useState(false);
  const [filter, setFilter] = useState("all");
  const [raw, setRaw] = useState(false);
  const [follow, setFollow] = useState(true);
  const logRef = useRef(null);
  const rows = useMemo(() => logs.map((entry, i) => ({ ...parseConsoleLine(entry), number: i + 1 })), [logs]);
  const shown = filter === "all" ? rows : rows.filter((r) => r.level === filter);
  const counts = rows.reduce((acc, r) => {
    acc[r.level] = (acc[r.level] || 0) + 1;
    return acc;
  }, {});

  const handleClear = async () => {
    try {
      await fetch("/api/translator/console-logs", { method: "DELETE" });
      // UI cleared via SSE "clear" event
    } catch (err) {
      console.error("Failed to clear console logs:", err);
    }
  };

  useEffect(() => {
    const es = new EventSource("/api/translator/console-logs/stream");

    es.onopen = () => setConnected(true);

    es.onmessage = (e) => {
      const msg = JSON.parse(e.data);
      if (msg.type === "init") {
        setLogs(msg.logs.slice(-CONSOLE_LOG_CONFIG.maxLines));
      } else if (msg.type === "line") {
        setLogs((prev) => {
          const next = [...prev, msg.line];
          return next.length > CONSOLE_LOG_CONFIG.maxLines ? next.slice(-CONSOLE_LOG_CONFIG.maxLines) : next;
        });
      } else if (msg.type === "lines") {
        setLogs((prev) => {
          const next = [...prev, ...msg.lines];
          return next.length > CONSOLE_LOG_CONFIG.maxLines ? next.slice(-CONSOLE_LOG_CONFIG.maxLines) : next;
        });
      } else if (msg.type === "clear") {
        setLogs([]);
      }
    };

    es.onerror = () => setConnected(false);

    return () => es.close();
  }, []);

  // Follow the tail unless the reader scrolled up.
  useEffect(() => {
    if (!logRef.current || !follow) return;
    logRef.current.scrollTop = logRef.current.scrollHeight;
  }, [logs, filter, follow, raw]);

  const onScroll = () => {
    const el = logRef.current;
    if (!el) return;
    setFollow(el.scrollHeight - el.scrollTop - el.clientHeight < 24);
  };

  return (
    <section className="kz-console lg-surface" aria-label="Console log">
      <header className="kz-console-head">
        <div className="flex min-w-0 items-center gap-3">
          <span className={`kz-live ${connected ? "is-on" : ""}`}>
            <span className="kz-live-dot" aria-hidden="true" />
            {connected ? "Live" : "Disconnected"}
          </span>
          <span className="text-xs tabular-nums text-text-muted">
            {logs.length} {logs.length === 1 ? "line" : "lines"}
          </span>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <div className="kz-seg" role="tablist" aria-label="Filter by level">
            {LEVELS.map((lv) => (
              <button
                key={lv}
                type="button"
                role="tab"
                aria-selected={filter === lv}
                onClick={() => setFilter(lv)}
                className={filter === lv ? "is-active" : ""}
              >
                {LEVEL_LABEL[lv]}
                {lv !== "all" && counts[lv] ? <span className="kz-seg-count">{counts[lv]}</span> : null}
              </button>
            ))}
          </div>
          <div className="kz-seg" role="group" aria-label="Line style">
            {[["Tidy", false], ["Raw", true]].map(([label, value]) => (
              <button key={label} type="button" aria-pressed={raw === value} onClick={() => setRaw(value)} className={raw === value ? "is-active" : ""}>
                {label}
              </button>
            ))}
          </div>
          <Button size="sm" variant="outline" icon="delete" onClick={handleClear}>
            Clear
          </Button>
        </div>
      </header>
      <div className="kz-console-body">
        <div
          ref={logRef}
          onScroll={onScroll}
          role="log"
          aria-live="polite"
          className="kz-console-scroll custom-scrollbar"
        >
          {shown.length === 0 ? (
            <div className="kz-console-empty">
              <span className="material-symbols-outlined" aria-hidden="true">terminal</span>
              {logs.length === 0 ? "No console logs yet." : "No lines at this level."}
            </div>
          ) : (
            raw ? (
              <RawLog rows={shown} />
            ) : (
              shown.map((row, i) => (
                <LogRow key={i} row={row} linked={!!row.session && shown[i + 1]?.session === row.session && shown[i + 1].kind !== "request"} />
              ))
            )
          )}
        </div>
        {raw && shown.length > 0 && <CopyLog rows={shown} />}
        {!follow && (
          <button
            type="button"
            className="kz-console-jump"
            onClick={() => setFollow(true)}
          >
            <span className="material-symbols-outlined text-[16px]" aria-hidden="true">arrow_downward</span>
            Latest
          </button>
        )}
      </div>
    </section>
  );
}
