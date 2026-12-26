"use client";

import PropTypes from "prop-types";
import SegmentedControl from "@/shared/components/SegmentedControl";
import { fmtCompactTokens } from "./tokenDisplay";

const METRICS = [{ value: "tokens", label: "Tokens" }, { value: "requests", label: "Requests" }];

export const fmtValue = (n, metric) => (metric === "tokens" ? fmtCompactTokens(n) : n.toLocaleString());
export const fmtShare = (part) => (part > 0 && part < 0.01 ? "<1%" : `${Math.round(part * 100)}%`);

// One row of /api/usage/stats as both charts read it.
export const toRow = (id, provider, data) => ({
  id,
  provider,
  input: data.promptTokens || 0,
  output: data.completionTokens || 0,
  tokens: (data.promptTokens || 0) + (data.completionTokens || 0),
  requests: data.requests || 0,
  cost: data.cost || 0,
});

export default function BreakdownPanel({ title, metric, onMetric, empty, children }) {
  return (
    <section className="lg-surface kz-panel" aria-label={title}>
      <header className="kz-panel-head">
        <h2 className="kz-section-title">{title}</h2>
        <SegmentedControl size="sm" ariaLabel={`${title} metric`} options={METRICS} value={metric} onChange={onMetric} />
      </header>
      {children || <p className="kz-chart-empty">{empty}</p>}
    </section>
  );
}

BreakdownPanel.propTypes = {
  title: PropTypes.string.isRequired,
  metric: PropTypes.string.isRequired,
  onMetric: PropTypes.func.isRequired,
  empty: PropTypes.string.isRequired,
  children: PropTypes.node,
};
