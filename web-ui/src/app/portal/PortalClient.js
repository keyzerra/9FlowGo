"use client";

// What the holder of an API key sees after signing in with it: their own key,
// its usage, the models it may use and how to connect a tool. The server
// (portal_handler.go) gives this session nothing else.
import { useCallback, useEffect, useMemo, useState } from "react";
import PropTypes from "prop-types";
import { Button, Select, SegmentedControl, ThemeToggle } from "@/shared/components";
import HeaderLanguage from "@/shared/components/HeaderLanguage";
import KeyzerraMark from "@/shared/components/KeyzerraMark";
import { useCopyToClipboard } from "@/shared/hooks/useCopyToClipboard";
import { KEY_LIMIT_RESETS, KEY_LIMIT_WARN_RATIO } from "@/shared/constants/apiKeys.js";
import { formatLimitAmount } from "@/shared/utils/keyLimits.js";
import { SETUP_TOOLS, setupText } from "./setup";
import styles from "./Portal.module.css";

const TABS = [
  { value: "overview", label: "Overview" },
  { value: "usage", label: "Usage" },
  { value: "models", label: "Models" },
  { value: "setup", label: "How to use" },
];
const PERIODS = [
  { value: "today", label: "Today" },
  { value: "7d", label: "7 days" },
  { value: "30d", label: "30 days" },
  { value: "all", label: "All" },
];
const METRICS = [
  { value: "requests", label: "Requests" },
  { value: "tokens", label: "Tokens" },
  { value: "cost", label: "Cost" },
];

const compact = (n) => new Intl.NumberFormat("en-US", { notation: "compact", maximumFractionDigits: 1 }).format(n || 0);
const cost = (n) => `$${(n || 0).toFixed(n > 0 && n < 1 ? 4 : 2)}`;
const day = (iso) => new Date(iso).toLocaleDateString("en-US", { month: "short", day: "numeric", year: "numeric" });
const moment = (iso) => new Date(iso).toLocaleString("en-US", { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false });

const toLogin = () => window.location.assign("/login/?with=key");

async function read(path) {
  const res = await fetch(`/api/portal/${path}`, { cache: "no-store" });
  if (res.status === 401) {
    toLogin(); // paused, expired, deleted or no longer allowed
    return new Promise(() => {});
  }
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return res.json();
}

function useRead(path) {
  const [state, setState] = useState({ path: "", data: null, failed: false });
  const load = useCallback(async () => {
    try {
      const data = await read(path);
      setState({ path, data, failed: false });
    } catch {
      setState((s) => ({ path, data: s.path === path ? s.data : null, failed: true }));
    }
  }, [path]);
  useEffect(() => {
    load();
    const again = () => document.visibilityState === "visible" && load();
    document.addEventListener("visibilitychange", again);
    return () => document.removeEventListener("visibilitychange", again);
  }, [load]);
  return { data: state.path === path ? state.data : null, failed: state.failed, reload: load };
}

function Panel({ title, action, children }) {
  return (
    <section className={`lg-surface ${styles.panel}`}>
      {(title || action) && (
        <header>
          <h2>{title}</h2>
          {action}
        </header>
      )}
      {children}
    </section>
  );
}
Panel.propTypes = { title: PropTypes.string, action: PropTypes.node, children: PropTypes.node };

function Waiting({ failed, onRetry }) {
  return (
    <div className={`lg-surface ${styles.panel} ${styles.empty}`} role="status">
      {failed ? (
        <>
          <p>Could not load this.</p>
          <Button size="sm" variant="secondary" onClick={onRetry}>Try again</Button>
        </>
      ) : <p>Loading...</p>}
    </div>
  );
}
Waiting.propTypes = { failed: PropTypes.bool, onRetry: PropTypes.func };

function Stat({ label, value }) {
  return (
    <div>
      <dt>{label}</dt>
      <dd data-i18n-skip="true">{value}</dd>
    </div>
  );
}
Stat.propTypes = { label: PropTypes.string.isRequired, value: PropTypes.string.isRequired };

function Overview({ info }) {
  const usage = useRead("usage?period=30d").data;
  const status = info.limitStatus;
  const limit = status?.limit;
  const pct = limit ? Math.min(100, Math.round(status.ratio * 100)) : 0;
  const tone = !limit || status.ratio < KEY_LIMIT_WARN_RATIO ? "" : status.blocked ? styles.bad : styles.near;
  return (
    <>
      <Panel>
        <div className={`${styles.limit} ${tone}`}>
          <div className={styles.limitHead}>
            <h2>Usage limit</h2>
            {status?.blocked ? <span className="kz-tag kz-tag-error">Limit reached</span> : <span className="kz-tag kz-tag-success">Active</span>}
          </div>
          {limit ? (
            <>
              <p className={styles.big} data-i18n-skip="true">
                {formatLimitAmount(limit.type, status.used, { unit: false })}
                <span> / {formatLimitAmount(limit.type, limit.value)}</span>
              </p>
              <div className={styles.meter} role="progressbar" aria-label="Usage limit" aria-valuemin={0} aria-valuemax={100} aria-valuenow={pct}>
                <i style={{ width: `${pct}%` }} />
              </div>
              <p className={styles.note}>
                {status.resetsAt ? <><span>Starts again on</span> <b data-i18n-skip="true">{moment(status.resetsAt)}</b></>
                  : <span>This limit does not start again.</span>}
              </p>
              {status.blocked && <p className={styles.note}>Requests with this key are refused until then. Its owner can raise the limit.</p>}
            </>
          ) : (
            <>
              <p className={styles.big}>No limit</p>
              <p className={styles.note}>This key can be used without a cap.</p>
            </>
          )}
        </div>
      </Panel>
      <Panel title="Last 30 days">
        <dl className={styles.stats}>
          <Stat label="Requests" value={usage ? compact(usage.requests) : "–"} />
          <Stat label="Tokens" value={usage ? compact(usage.promptTokens + usage.completionTokens) : "–"} />
          <Stat label="Cost" value={usage ? cost(usage.cost) : "–"} />
        </dl>
      </Panel>
      <Panel title="About this key">
        <dl className={styles.facts}>
          <div><dt>Name</dt><dd data-i18n-skip="true">{info.name || "–"}</dd></div>
          <div><dt>Key</dt><dd data-i18n-skip="true"><code>{info.hint}</code></dd></div>
          <div><dt>Models</dt><dd>{info.restricted ? "Selected only" : "All models"}</dd></div>
          <div><dt>Limit period</dt><dd>{limit ? KEY_LIMIT_RESETS.find((r) => r.value === limit.reset)?.label : "–"}</dd></div>
          <div><dt>Created</dt><dd data-i18n-skip="true">{day(info.createdAt)}</dd></div>
          <div><dt>Expires</dt><dd data-i18n-skip={info.expiresAt ? "true" : undefined}>{info.expiresAt ? day(info.expiresAt) : "No expiry"}</dd></div>
        </dl>
      </Panel>
    </>
  );
}
Overview.propTypes = { info: PropTypes.object.isRequired };

function Bars({ data, metric }) {
  const max = Math.max(...data.map((d) => d[metric] || 0), 0);
  if (!max) return <p className={styles.none}>No data for this period</p>;
  const show = metric === "cost" ? cost : compact;
  const every = Math.max(1, Math.ceil(data.length / 7));
  return (
    <figure className={styles.chart}>
      <span className={styles.max} data-i18n-skip="true">{show(max)}</span>
      <ol>
        {data.map((d, i) => (
          <li key={`${d.label}-${i}`} title={`${d.label}: ${show(d[metric])}`} data-i18n-skip="true">
            <i style={{ height: d[metric] ? `max(2px, ${(d[metric] / max) * 100}%)` : 0 }} />
            <small>{i % every === 0 ? d.label : ""}</small>
            <span className="sr-only">{show(d[metric])}</span>
          </li>
        ))}
      </ol>
    </figure>
  );
}
Bars.propTypes = { data: PropTypes.array.isRequired, metric: PropTypes.string.isRequired };

function Usage() {
  const [period, setPeriod] = useState("7d");
  const [metric, setMetric] = useState("requests");
  const { data, failed, reload } = useRead(`usage?period=${period}`);
  return (
    <>
      <div className={styles.bar}>
        <SegmentedControl size="sm" ariaLabel="Period" options={PERIODS} value={period} onChange={setPeriod} />
      </div>
      {!data ? <Waiting failed={failed} onRetry={reload} /> : (
        <>
          <Panel>
            <dl className={styles.stats}>
              <Stat label="Requests" value={compact(data.requests)} />
              <Stat label="Input tokens" value={compact(data.promptTokens)} />
              <Stat label="Output tokens" value={compact(data.completionTokens)} />
              <Stat label="Cost" value={cost(data.cost)} />
            </dl>
          </Panel>
          <Panel title="Over time" action={<SegmentedControl size="sm" ariaLabel="Chart metric" options={METRICS} value={metric} onChange={setMetric} />}>
            <Bars data={data.chart} metric={metric} />
          </Panel>
          {data.models.length > 0 && (
            <Panel title="By model">
              <div className={styles.scroll}>
                <table>
                  <thead><tr><th>Model</th><th>Requests</th><th>Tokens</th><th>Cost</th></tr></thead>
                  <tbody data-i18n-skip="true">
                    {data.models.map((m) => (
                      <tr key={m.model}><td title={m.model}>{m.model}</td><td>{compact(m.requests)}</td><td>{compact(m.tokens)}</td><td>{cost(m.cost)}</td></tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </Panel>
          )}
          {data.recent.length > 0 && (
            <Panel title="Recent requests">
              <div className={styles.scroll}>
                <table>
                  <thead><tr><th>Model</th><th>Time</th><th>Input</th><th>Output</th><th>Cost</th></tr></thead>
                  <tbody data-i18n-skip="true">
                    {data.recent.map((r, i) => (
                      <tr key={`${r.at}-${i}`}><td title={r.model}>{r.model}</td><td>{moment(r.at)}</td><td>{compact(r.promptTokens)}</td><td>{compact(r.completionTokens)}</td><td>{cost(r.cost)}</td></tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </Panel>
          )}
        </>
      )}
    </>
  );
}

function Models({ models, failed, onRetry }) {
  const [query, setQuery] = useState("");
  const { copied, copy } = useCopyToClipboard();
  const found = useMemo(() => {
    const q = query.trim().toLowerCase();
    return (models || []).filter((m) => m.id.toLowerCase().includes(q));
  }, [models, query]);
  if (!models) return <Waiting failed={failed} onRetry={onRetry} />;
  return (
    <Panel>
      <label className={styles.search}>
        <span className="material-symbols-outlined" aria-hidden="true">search</span>
        <input type="search" value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Search models" aria-label="Search models" />
        <small data-i18n-skip="true">{found.length}</small>
      </label>
      {found.length === 0 ? <p className={styles.none}>{models.length ? "No model matches" : "This key may not use any model yet."}</p> : (
        <ul className={`custom-scrollbar ${styles.models}`} tabIndex={0} aria-label="Models">
          {found.map((m) => (
            <li key={m.id}>
              <code data-i18n-skip="true" title={m.id}>{m.id}</code>
              {m.combo && <span className="kz-tag kz-tag-info">Combo</span>}
              {m.context > 0 && <small data-i18n-skip="true" title="Context window">{compact(m.context)}</small>}
              <button type="button" className="kz-icon-btn" onClick={() => copy(m.id, m.id)} aria-label="Copy model name" title="Copy model name">
                <span className="material-symbols-outlined" aria-hidden="true">{copied === m.id ? "check" : "content_copy"}</span>
              </button>
            </li>
          ))}
        </ul>
      )}
    </Panel>
  );
}
Models.propTypes = { models: PropTypes.array, failed: PropTypes.bool, onRetry: PropTypes.func };

function Setup({ models, hint }) {
  const [tool, setTool] = useState("claude");
  const [picked, setPicked] = useState("");
  const { copied, copy } = useCopyToClipboard();
  const baseUrl = `${window.location.origin}/v1`; // rendered after the data came, so never on the server
  const model = picked || models?.[0]?.id || "provider/model-id";
  const [secret, setSecret] = useState(""); // fetched when it is first needed
  const [visible, setVisible] = useState(false);
  const [failed, setFailed] = useState(false);
  const shown = visible && secret ? secret : hint;

  const withSecret = async (done) => {
    try {
      const key = secret || (await read("secret")).key;
      setSecret(key);
      setFailed(false);
      done(key);
    } catch {
      setFailed(true);
    }
  };
  return (
    <>
      <Panel title="Base URL" action={<Button size="sm" variant="secondary" icon={copied === "url" ? "check" : "content_copy"} onClick={() => copy(baseUrl, "url")}>{copied === "url" ? "Copied" : "Copy"}</Button>}>
        <pre className={styles.code} data-i18n-skip="true">{baseUrl}</pre>
      </Panel>
      <Panel
        title="API key"
        action={(
          <span className={styles.actions}>
            <Button size="sm" variant="secondary" icon={visible ? "visibility_off" : "visibility"} onClick={() => (visible ? setVisible(false) : withSecret(() => setVisible(true)))}>{visible ? "Hide" : "Show"}</Button>
            <Button size="sm" variant="secondary" icon={copied === "key" ? "check" : "content_copy"} onClick={() => withSecret((key) => copy(key, "key"))}>{copied === "key" ? "Copied" : "Copy"}</Button>
          </span>
        )}
      >
        <pre className={styles.code} data-i18n-skip="true">{shown}</pre>
        {failed && <p role="alert" className={styles.note}>Could not load this.</p>}
      </Panel>
      <Panel title="Connect a tool" action={<SegmentedControl size="sm" ariaLabel="Tool" options={SETUP_TOOLS} value={tool} onChange={setTool} />}>
        {models?.length > 0 && (
          <Select label="Model" options={models.map((m) => ({ value: m.id, label: m.id }))} value={model} onChange={(e) => setPicked(e.target.value)} />
        )}
        <div className={styles.file}>
          <span data-i18n-skip="true">{SETUP_TOOLS.find((t) => t.value === tool).file}</span>
          <Button size="sm" variant="secondary" icon={copied === "code" ? "check" : "content_copy"} onClick={() => withSecret((key) => copy(setupText(tool, baseUrl, model, key), "code"))}>{copied === "code" ? "Copied" : "Copy"}</Button>
        </div>
        <pre className={styles.code} data-i18n-skip="true">{setupText(tool, baseUrl, model, shown)}</pre>
        <p className={styles.note}>
          Copy puts your full API key in. Keep the file to yourself.
        </p>
      </Panel>
    </>
  );
}
Setup.propTypes = { models: PropTypes.array, hint: PropTypes.string.isRequired };

export default function PortalClient() {
  const [tab, setTab] = useState("overview");
  const [leaving, setLeaving] = useState(false);
  const key = useRead("key");
  const models = useRead("models");
  const list = models.data?.models;

  const logout = async () => {
    setLeaving(true);
    const ok = await fetch("/api/portal/logout", { method: "POST" }).then((r) => r.ok, () => false);
    if (ok) toLogin();
    else setLeaving(false);
  };

  return (
    <div className="flex h-dvh w-full flex-col overflow-hidden bg-bg lg-stage lg-app-shell">
      <div className={`lg-scroll-region custom-scrollbar ${styles.page}`}>
        <header className={`lg-surface ${styles.head}`}>
          <KeyzerraMark className={styles.mark} />
          <div className={styles.who}>
            <h1 data-i18n-skip="true">{key.data?.name || "9FlowGo"}</h1>
            <p data-i18n-skip="true">{key.data?.hint || "\u00a0"}</p>
          </div>
          <HeaderLanguage />
          <ThemeToggle />
          <button type="button" className="kz-icon-btn" onClick={logout} disabled={leaving} aria-label="Log out" title="Log out">
            <span className="material-symbols-outlined" style={{ fontSize: "18px" }} aria-hidden="true">logout</span>
          </button>
        </header>
        <SegmentedControl ariaLabel="Page" options={TABS} value={tab} onChange={setTab} className={styles.tabs} />
        <main className={styles.main}>
          {!key.data ? <Waiting failed={key.failed} onRetry={key.reload} /> : (
            <>
              {tab === "overview" && <Overview info={key.data} />}
              {tab === "usage" && <Usage />}
              {tab === "models" && <Models models={list} failed={models.failed} onRetry={models.reload} />}
              {tab === "setup" && <Setup models={list} hint={key.data.hint} />}
            </>
          )}
        </main>
      </div>
    </div>
  );
}
