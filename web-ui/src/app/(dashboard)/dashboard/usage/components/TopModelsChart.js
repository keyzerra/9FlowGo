"use client";

import { useMemo, useState } from "react";
import PropTypes from "prop-types";
import ProviderIcon from "@/shared/components/ProviderIcon";
import BreakdownPanel, { fmtValue, toRow } from "./BreakdownPanel";

const COLUMNS = 6;

// The busiest models as columns, each with its value on top and its provider's
// icon at the foot. Pointing at one shows what is behind the number.
export default function TopModelsChart({ byModel, nameOf }) {
  const [metric, setMetric] = useState("tokens");

  const rows = useMemo(() => Object.entries(byModel || {})
    .map(([id, data]) => ({ ...toRow(id, data.provider, data), name: data.rawModel || "Unknown", owner: nameOf(data.provider) }))
    .filter((row) => row[metric] > 0)
    .sort((a, b) => b[metric] - a[metric])
    .slice(0, COLUMNS), [byModel, nameOf, metric]);
  const top = rows[0]?.[metric] || 1;

  return (
    <BreakdownPanel title="Top models" metric={metric} onMetric={setMetric} empty="No model usage yet">
      {rows.length > 0 && (
        <ol className="kz-cols">
          {rows.map((row, i) => (
            <li key={row.id} tabIndex={0} className={i < rows.length / 2 ? "" : "is-right"}>
              <div className="kz-cols-plot">
                <b>{fmtValue(row[metric], metric)}</b>
                <i style={{ "--h": row[metric] / top }} aria-hidden="true" />
              </div>
              <span className="kz-icon-tile">
                <ProviderIcon providerId={row.provider} alt="" size={18} fallbackText={(row.owner || "?").slice(0, 2).toUpperCase()} />
              </span>
              <span className="kz-cols-name">{row.name}</span>
              <dl className="kz-cols-tip">
                <div><dt>{row.name}</dt><dd>{row.owner}</dd></div>
                <div><dt>Input tokens</dt><dd>{row.input.toLocaleString()}</dd></div>
                <div><dt>Output tokens</dt><dd>{row.output.toLocaleString()}</dd></div>
                <div><dt>Requests</dt><dd>{row.requests.toLocaleString()}</dd></div>
                <div><dt>Est. cost</dt><dd>${row.cost.toFixed(2)}</dd></div>
              </dl>
            </li>
          ))}
        </ol>
      )}
    </BreakdownPanel>
  );
}

TopModelsChart.propTypes = { byModel: PropTypes.object, nameOf: PropTypes.func.isRequired };
