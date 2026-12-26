"use client";

// Read-only limit state for one API key row: a status badge (next to the name)
// and a compact usage meter + expiry line (in the row footer).
import PropTypes from "prop-types";
import { KEY_LIMIT_RESETS, KEY_LIMIT_WARN_RATIO } from "@/shared/constants/apiKeys.js";
import { formatLimitAmount } from "@/shared/utils/keyLimits.js";

const fmtDate = (iso) => new Date(iso).toLocaleDateString("en-US", { month: "short", day: "numeric" });
const fmtFullDate = (iso) => new Date(iso).toLocaleDateString("en-US", { month: "short", day: "numeric", year: "numeric" });

export function KeyLimitBadge({ status }) {
  if (!status?.expired && !status?.blocked) return null;
  return (
    <span className="kz-tag kz-tag-error">
      {status.expired ? "Expired" : "Limit reached"}
    </span>
  );
}

export function KeyLimitMeter({ status }) {
  if (!status) return null;
  const { limit, used, ratio, resetsAt, expiresAt, expired } = status;
  const pct = limit ? Math.min(100, Math.round(ratio * 100)) : 0;
  const tone = !limit || ratio < KEY_LIMIT_WARN_RATIO ? "" : ratio >= 1 ? "is-bad" : "is-near";
  const resetLabel = limit && (resetsAt ? `resets ${fmtDate(resetsAt)}` : KEY_LIMIT_RESETS.find((r) => r.value === limit.reset)?.per);

  return (
    <>
      {limit && (
        <span
          className={`kz-key-fact kz-key-limit ${tone}`}
          title={`${formatLimitAmount(limit.type, used)} of ${formatLimitAmount(limit.type, limit.value)} used (${pct}%)`}
        >
          <span role="progressbar" aria-label="Usage limit" aria-valuemin={0} aria-valuemax={100} aria-valuenow={pct}>
            <i style={{ width: `${pct}%` }} />
          </span>
          <span>
            {formatLimitAmount(limit.type, used, { unit: false })} / {formatLimitAmount(limit.type, limit.value)} · {resetLabel}
          </span>
        </span>
      )}
      {expiresAt && (
        <span className={`kz-key-fact ${expired ? "is-bad" : ""}`}>
          <span className="material-symbols-outlined" aria-hidden="true">schedule</span>
          <span>{expired ? "Expired" : "Expires"} {fmtFullDate(expiresAt)}</span>
        </span>
      )}
    </>
  );
}

const statusShape = PropTypes.shape({
  expired: PropTypes.bool,
  blocked: PropTypes.bool,
  expiresAt: PropTypes.string,
  limit: PropTypes.shape({ type: PropTypes.string, value: PropTypes.number, reset: PropTypes.string }),
  used: PropTypes.number,
  ratio: PropTypes.number,
  resetsAt: PropTypes.string,
});
KeyLimitBadge.propTypes = { status: statusShape };
KeyLimitMeter.propTypes = { status: statusShape };
