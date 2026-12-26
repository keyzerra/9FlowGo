"use client";

import { useMemo, useState } from "react";
import PropTypes from "prop-types";
import { translate } from "@/i18n/runtime";
import BreakdownPanel, { fmtShare, fmtValue, toRow } from "./BreakdownPanel";

const SLICES = 5;
const COLORS = 8;
const GAP = 0.7; // percent of the ring

// How the usage splits between providers: a ring, its total in the middle, and
// a legend that carries every number.
export default function ProviderBarChart({ byProvider, nameOf }) {
  const [metric, setMetric] = useState("tokens");
  const [active, setActive] = useState(null);

  const { slices, total } = useMemo(() => {
    // The colour belongs to the provider, so it stays when the metric changes.
    const rows = Object.entries(byProvider || {})
      .map(([id, data]) => ({ ...toRow(id, id, data), name: nameOf(id) }))
      .sort((a, b) => b.tokens - a.tokens || b.requests - a.requests)
      .map((row, i) => ({ ...row, color: i < COLORS ? `var(--chart-${i + 1})` : "var(--chart-rest)" }))
      .filter((row) => row[metric] > 0)
      .sort((a, b) => b[metric] - a[metric]);
    const sum = rows.reduce((n, row) => n + row[metric], 0);
    const rest = rows.slice(SLICES);
    const list = rest.length > 1
      ? [...rows.slice(0, SLICES), { id: "__rest", rest: rest.length, color: "var(--chart-rest)", [metric]: rest.reduce((n, row) => n + row[metric], 0) }]
      : rows;
    // Slivers get a visible minimum; the others give up the room in proportion.
    const drawn = list.map((row) => Math.max((row[metric] / sum) * 100, list.length > 1 ? 1.6 : 0));
    const scale = 100 / drawn.reduce((a, b) => a + b, 0);
    return {
      total: sum,
      slices: list.map((row, i) => ({
        ...row,
        start: drawn.slice(0, i).reduce((a, b) => a + b, 0) * scale,
        size: drawn[i] * scale,
        share: row[metric] / sum,
      })),
    };
  }, [byProvider, nameOf, metric]);

  const label = (s) => (s.rest ? `${s.rest} ${translate("others")}` : s.name);
  const focus = slices.find((s) => s.id === active);
  const gap = slices.length > 1 ? GAP : 0;

  return (
    <BreakdownPanel title="By provider" metric={metric} onMetric={setMetric} empty="No provider usage yet">
      {slices.length > 0 && (
        <div className="kz-donut" onPointerLeave={() => setActive(null)}>
          <div className="kz-donut-ring">
            <svg viewBox="0 0 120 120" aria-hidden="true">
              {slices.map((s) => (
                <circle
                  key={s.id}
                  cx="60" cy="60" r="50" pathLength="100"
                  className={focus && focus !== s ? "is-dim" : ""}
                  style={{ stroke: s.color, strokeDasharray: `${s.size - gap} ${100 - s.size + gap}`, strokeDashoffset: -s.start }}
                  onPointerEnter={() => setActive(s.id)}
                />
              ))}
            </svg>
            <p>
              <b>{focus ? fmtShare(focus.share) : fmtValue(total, metric)}</b>
              <small>{focus ? label(focus) : translate(metric)}</small>
            </p>
          </div>
          <ul>
            {slices.map((s) => (
              <li
                key={s.id}
                className={focus && focus !== s ? "is-dim" : ""}
                title={s.rest ? undefined : `${s.input.toLocaleString()} input tokens, ${s.output.toLocaleString()} output tokens, ${s.requests.toLocaleString()} requests, about $${s.cost.toFixed(2)}`}
                onPointerEnter={() => setActive(s.id)}
              >
                <i style={{ backgroundColor: s.color }} aria-hidden="true" />
                <span>
                  {label(s)}
                  <small>{fmtValue(s[metric], metric)} {translate(metric)}</small>
                </span>
                <b>{fmtShare(s.share)}</b>
              </li>
            ))}
          </ul>
        </div>
      )}
    </BreakdownPanel>
  );
}

ProviderBarChart.propTypes = { byProvider: PropTypes.object, nameOf: PropTypes.func.isRequired };
