"use client";

import { useEffect, useMemo, useState } from "react";
import PropTypes from "prop-types";
import { Area, AreaChart, ResponsiveContainer, Tooltip, YAxis } from "recharts";
import RollingNumber from "@/shared/components/RollingNumber";
import { CHART_RESIZE_MS, fmtCompactTokens } from "./tokenDisplay";

const fmt = (n) => new Intl.NumberFormat().format(n || 0);
const fmtCost = (n) => `$${(n || 0).toFixed(2)}`;
const SERIES = ["requests", "promptTokens", "cachedTokens", "completionTokens", "cost"];
const TOTALS = {
  requests: "totalRequests",
  promptTokens: "totalPromptTokens",
  cachedTokens: "totalCachedTokens",
  completionTokens: "totalCompletionTokens",
  cost: "totalCost",
};
const FLAT = [0, 1].map((i) => ({ label: "", ...Object.fromEntries(SERIES.map((k) => [k, 0])), i }));

// Buckets for the stat lines. "today" ends at the current hour: the hours that
// have not happened yet would otherwise draw as a drop to zero.
function toSeries(buckets, period) {
  if (!Array.isArray(buckets) || buckets.length === 0) return FLAT;
  let rows = buckets;
  if (period === "today") {
    let last = new Date().getHours();
    buckets.forEach((b, i) => { if (b.requests > 0 && i > last) last = i; });
    rows = buckets.slice(0, last + 1);
  }
  return rows.length === 1 ? [rows[0], rows[0]] : rows;
}

function StatTip({ active, payload, format }) {
  const point = payload?.[0];
  if (!active || !point?.payload?.label) return null;
  return (
    <div className="kz-stat-tip">
      <span>{point.payload.label}</span>
      <strong>{format(point.value)}</strong>
    </div>
  );
}

StatTip.propTypes = {
  active: PropTypes.bool,
  payload: PropTypes.array,
  format: PropTypes.func.isRequired,
};

// What the latest requests added, or nothing when the totals are of another period.
function toGains(before, after) {
  if (before.forPeriod !== after.forPeriod) return {};
  return Object.fromEntries(SERIES.map((key) => [key, (after[TOTALS[key]] || 0) - (before[TOTALS[key]] || 0)]));
}

export default function OverviewCards({ stats, period = "today" }) {
  const [buckets, setBuckets] = useState([]);
  const [seen, setSeen] = useState({ stats, gains: {}, run: 0 });
  if (seen.stats !== stats) setSeen({ stats, gains: toGains(seen.stats, stats), run: seen.run + 1 });

  // Refetch when the totals change, so the lines and the numbers agree.
  useEffect(() => {
    let cancelled = false;
    fetch(`/api/usage/chart?period=${period}`)
      .then((res) => (res.ok ? res.json() : []))
      .then((json) => { if (!cancelled) setBuckets(json || []); })
      .catch(() => {});
    return () => { cancelled = true; };
  }, [period, stats.totalRequests]);

  const series = useMemo(() => toSeries(buckets, period), [buckets, period]);
  const input = stats.totalPromptTokens || 0;
  const cached = stats.totalCachedTokens || 0;
  const items = [
    { key: "requests", label: "Requests", value: fmt(stats.totalRequests), format: fmt },
    { key: "promptTokens", label: "Input tokens", value: fmt(input), format: fmtCompactTokens },
    {
      key: "cachedTokens",
      label: "Cached tokens",
      value: fmt(cached),
      share: input > 0 ? Math.round((cached / input) * 100) : null,
      format: fmtCompactTokens,
    },
    { key: "completionTokens", label: "Output tokens", value: fmt(stats.totalCompletionTokens), format: fmtCompactTokens },
    { key: "cost", label: "Est. cost", value: `~${fmtCost(stats.totalCost)}`, hint: "Not actual billing", format: (n) => `$${(n || 0).toFixed(4)}` },
  ];

  return (
    <dl className="kz-stats">
      {items.map((item) => (
        <div key={item.key} className="kz-stat lg-surface">
          <dt>
            <span>{item.label}</span>
            {seen.gains[item.key] > 0 && (
              <span key={seen.run} className="kz-stat-gain" aria-hidden="true">+{item.format(seen.gains[item.key])}</span>
            )}
          </dt>
          <dd title={item.value}><RollingNumber text={item.value} amount={stats[TOTALS[item.key]] || 0} /></dd>
          <p>
            {item.share != null
              ? <><RollingNumber text={`${item.share}%`} amount={item.share} /> <span>of input</span></>
              : item.hint || "\u00a0"}
          </p>
          <div className="kz-stat-chart" aria-hidden="true">
            <ResponsiveContainer width="100%" height="100%" className="kz-chart-fluid" debounce={CHART_RESIZE_MS}>
              <AreaChart preserveAspectRatio="none" data={series} margin={{ top: 4, right: 0, left: 0, bottom: 2 }}>
                <defs>
                  <linearGradient id={`kz-stat-${item.key}`} x1="0" y1="0" x2="0" y2="1">
                    <stop offset="0%" stopColor="var(--color-primary)" stopOpacity={0.22} />
                    <stop offset="100%" stopColor="var(--color-primary)" stopOpacity={0} />
                  </linearGradient>
                </defs>
                <YAxis hide domain={[0, (max) => max || 1]} />
                <Tooltip content={<StatTip format={item.format} />} cursor={{ stroke: "var(--kz-line)" }} isAnimationActive={false} />
                <Area
                  type="monotone"
                  dataKey={item.key}
                  stroke="var(--color-primary)"
                  strokeWidth={1.75}
                  strokeOpacity={0.85}
                  fill={`url(#kz-stat-${item.key})`}
                  dot={false}
                  activeDot={{ r: 3, strokeWidth: 0, fill: "var(--color-primary)" }}
                  isAnimationActive={false}
                />
              </AreaChart>
            </ResponsiveContainer>
          </div>
        </div>
      ))}
    </dl>
  );
}

OverviewCards.propTypes = {
  stats: PropTypes.object.isRequired,
  period: PropTypes.string,
};
