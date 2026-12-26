"use client";

import { Fragment, useMemo, useState } from "react";
import PropTypes from "prop-types";
import ProviderIcon from "@/shared/components/ProviderIcon";
import SegmentedControl from "@/shared/components/SegmentedControl";
import { USAGE_VALUE_COLUMNS, buildUsageGroups } from "@/shared/utils/usageGrouping";
import { translate } from "@/i18n/runtime";
import { fmtShare } from "./BreakdownPanel";

// key: the field rows are grouped by. storage: where the open rows are remembered.
const VIEWS = {
  model: { label: "Model", source: "byModel", key: "rawModel", storage: "usage-stats:expanded-models", empty: "No usage recorded yet." },
  account: { label: "Account", source: "byAccount", key: "accountName", icon: "account_circle", storage: "usage-stats:expanded-accounts", empty: "No account-specific usage recorded yet." },
  apiKey: { label: "API key", source: "byApiKey", key: "keyName", icon: "vpn_key", storage: "usage-stats:expanded-apikeys", empty: "No API key usage recorded yet." },
  endpoint: { label: "Endpoint", source: "byEndpoint", key: "endpoint", icon: "api", storage: "usage-stats:expanded-endpoints", empty: "No endpoint usage recorded yet." },
};
const VIEW_OPTIONS = Object.entries(VIEWS).map(([value, { label }]) => ({ value, label }));
const METRICS = [{ value: "costs", label: "Costs" }, { value: "tokens", label: "Tokens" }];
const NAME_FIELDS = Object.values(VIEWS).map((v) => v.key);
const FIRST_ROWS = 10;

const fmtNumber = (n) => (n || 0).toLocaleString();
const fmtCost = (n) => (n > 0 && n < 0.01 ? "<$0.01" : `$${(n || 0).toFixed(2)}`);

function fmtTime(iso) {
  if (!iso) return "Never";
  const minutes = Math.floor((Date.now() - new Date(iso)) / 60000);
  if (minutes < 1) return "Just now";
  if (minutes < 60) return `${minutes}m ago`;
  if (minutes < 1440) return `${Math.floor(minutes / 60)}h ago`;
  return new Date(iso).toLocaleDateString();
}

// Requests in flight, keyed like the rows of the view.
function pendingFor(view, stats, pending) {
  if (view === "model") return pending?.byModel || {};
  if (view !== "account" || !pending?.byAccount) return {};
  return Object.fromEntries(Object.entries(stats.byAccount || {}).map(([key, row]) => {
    const model = row.provider ? `${row.rawModel} (${row.provider})` : row.rawModel;
    return [key, pending.byAccount[row.connectionId]?.[model] || 0];
  }));
}

function readOpen(key) {
  try { return new Set(JSON.parse(localStorage.getItem(key)) || []); } catch { return new Set(); }
}

export default function UsageTable({ stats, pending, nameOf, sortBy, sortOrder, onSort }) {
  const [view, setView] = useState("model");
  const [metric, setMetric] = useState("costs");
  const [open, setOpen] = useState(() => readOpen(VIEWS.model.storage));
  const [all, setAll] = useState(false);

  const { key, source, icon, storage, empty } = VIEWS[view];
  const values = USAGE_VALUE_COLUMNS[metric];
  const totalField = values[values.length - 1].field;

  // The sort lives in the URL. A name or value column of another view or unit
  // means the same column of this one; without a sort the biggest come first.
  const place = Object.values(USAGE_VALUE_COLUMNS).map((cols) => cols.findIndex((c) => c.field === sortBy)).find((i) => i >= 0);
  const field = !sortBy ? totalField : NAME_FIELDS.includes(sortBy) ? key : place >= 0 ? values[place].field : sortBy;
  const order = sortBy ? sortOrder : "desc";

  const groups = useMemo(
    () => buildUsageGroups(stats[source], pendingFor(view, stats, pending), field, order, key),
    [stats, source, view, pending, field, order, key]
  );
  const total = groups.reduce((sum, g) => sum + g.summary[totalField], 0);
  const shown = all ? groups : groups.slice(0, FIRST_ROWS);

  const changeView = (next) => {
    setView(next);
    setOpen(readOpen(VIEWS[next].storage));
    setAll(false);
  };

  const toggle = (name) => {
    const next = new Set(open);
    if (!next.delete(name)) next.add(name);
    setOpen(next);
    try { localStorage.setItem(storage, JSON.stringify([...next])); } catch { /* storage blocked */ }
  };

  const header = (id, label, className = "is-num") => {
    const active = field === id;
    return (
      <th key={id} className={className} aria-sort={active ? (order === "asc" ? "ascending" : "descending") : "none"}>
        <button type="button" onClick={() => onSort(id, active ? (order === "asc" ? "desc" : "asc") : id === key ? "asc" : "desc")}>
          {label}
          <span className="material-symbols-outlined" aria-hidden="true">{active && order === "asc" ? "arrow_upward" : "arrow_downward"}</span>
        </button>
      </th>
    );
  };

  const fmt = metric === "costs" ? fmtCost : fmtNumber;
  const numbers = (row, share) => (
    <>
      <td className="is-num">{fmtNumber(row.requests)}</td>
      <td className="is-num is-extra">{fmtTime(row.lastUsed)}</td>
      {values.slice(0, -1).map((c) => (
        <td key={c.field} className="is-num is-extra">{row[c.field] > 0 ? fmt(row[c.field]) : "—"}</td>
      ))}
      <td className="is-num">
        <b>{fmt(row[totalField])}</b>
        {share && total > 0 && <small>{fmtShare(row[totalField] / total)}</small>}
      </td>
    </>
  );

  return (
    <section className="lg-surface kz-panel" aria-label="Usage breakdown">
      <header className="kz-panel-head kz-usage-head">
        <SegmentedControl size="sm" ariaLabel="Group usage by" options={VIEW_OPTIONS} value={view} onChange={changeView} />
        <SegmentedControl size="sm" ariaLabel="Table values" options={METRICS} value={metric} onChange={setMetric} />
      </header>
      {groups.length === 0 ? (
        <p className="kz-chart-empty">{empty}</p>
      ) : (
        <div className="kz-usage-scroll">
          <table className="kz-usage">
            <thead>
              <tr>
                {header(key, VIEWS[view].label, "")}
                {header("requests", "Requests")}
                {header("lastUsed", "Last used", "is-num is-extra")}
                {values.map((c, i) => header(c.field, c.label, i < values.length - 1 ? "is-num is-extra" : "is-num"))}
              </tr>
            </thead>
            <tbody>
              {shown.map(({ groupKey, summary, items }) => {
                const first = items[0];
                // One model from one provider has nothing more to show.
                const canOpen = view !== "model" || items.length > 1;
                const isOpen = canOpen && open.has(groupKey);
                const name = view === "apiKey" ? first.keyName || groupKey : groupKey;
                const note = view === "model"
                  ? items.map((item) => nameOf(item.provider)).join(", ")
                  : [view === "apiKey" && first.apiKeyMasked, `${items.length} ${translate(items.length === 1 ? "model" : "models")}`].filter(Boolean).join(", ");
                const label = (
                  <>
                    <span className="kz-icon-tile">
                      {icon
                        ? <span className="material-symbols-outlined" aria-hidden="true">{icon}</span>
                        : <ProviderIcon providerId={first.provider} alt="" size={18} fallbackText={nameOf(first.provider).slice(0, 2).toUpperCase()} />}
                    </span>
                    <span className="kz-usage-name">
                      <b title={name}>{name}{summary.pending > 0 && <i title="Running now" />}</b>
                      <small title={note}>{note}</small>
                    </span>
                  </>
                );
                return (
                  <Fragment key={groupKey}>
                    <tr className={canOpen ? "can-open" : ""} onClick={canOpen ? () => toggle(groupKey) : undefined}>
                      <td>
                        {canOpen ? (
                          <button type="button" className="kz-usage-label" aria-expanded={isOpen}>
                            {label}
                            <span className="material-symbols-outlined kz-usage-caret" aria-hidden="true">expand_more</span>
                          </button>
                        ) : (
                          <div className="kz-usage-label">{label}</div>
                        )}
                      </td>
                      {numbers(summary, true)}
                    </tr>
                    {isOpen && items.map((item) => (
                      <tr key={item.key} className="is-detail">
                        <td>
                          <div className="kz-usage-label">
                            <ProviderIcon providerId={item.provider} alt="" size={18} fallbackText={nameOf(item.provider).slice(0, 2).toUpperCase()} />
                            <span className="kz-usage-name">
                              <span title={item.rawModel}>{view === "model" ? nameOf(item.provider) : item.rawModel}</span>
                              {view !== "model" && <small>{nameOf(item.provider)}</small>}
                            </span>
                          </div>
                        </td>
                        {numbers(item, false)}
                      </tr>
                    ))}
                  </Fragment>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      {groups.length > FIRST_ROWS && (
        <button type="button" className="kz-usage-more" aria-expanded={all} onClick={() => setAll(!all)}>
          {all ? translate("Show less") : `${translate("Show all")} ${groups.length}`}
        </button>
      )}
    </section>
  );
}

UsageTable.propTypes = {
  stats: PropTypes.object.isRequired,
  pending: PropTypes.object,
  nameOf: PropTypes.func.isRequired,
  sortBy: PropTypes.string,
  sortOrder: PropTypes.string,
  onSort: PropTypes.func.isRequired,
};
