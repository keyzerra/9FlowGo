"use client";

import { useMemo, useState } from "react";
import PropTypes from "prop-types";
import { formatResetTime, getRemainingPercentage } from "./utils";

const PAGE_SIZE = 10;

// Only a quota that needs attention gets a colour.
function tone(remaining) {
  if (remaining <= 10) return "is-out";
  if (remaining < 30) return "is-low";
  return "";
}

// "premium_interactions" → "Premium interactions"
function quotaTitle(name) {
  const text = String(name || "").replace(/_/g, " ").trim();
  return text.charAt(0).toUpperCase() + text.slice(1);
}

// "4d 0h 0m" → "4d", "3h 20m" stays: minutes do not matter days ahead.
function shortCountdown(text) {
  return (/\dd/.test(text) ? text.replace(/ \d+m$/, "") : text.replace(/ 0m$/, "")).replace(/ 0h$/, "");
}

function fullDate(value) {
  const date = value ? new Date(value) : null;
  return date && !Number.isNaN(date.getTime())
    ? date.toLocaleString(undefined, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" })
    : undefined;
}

function ResetNote({ quota }) {
  if (quota.emptyMessage) return quota.emptyMessage;
  if (quota.neverExpires) return "Never expires";
  if (!quota.resetAt && quota.detailUrl) {
    return (
      <a href={quota.detailUrl} target="_blank" rel="noopener noreferrer" aria-label={`Open usage details for ${quota.name}`}>
        See details
      </a>
    );
  }
  const countdown = formatResetTime(quota.resetAt);
  if (!countdown || countdown === "-") return null;
  // A missing flag means the quota refills; bonus packs set recurring to false
  // and are gone at resetAt.
  const verb = quota.recurring === false ? "Expires in" : "Resets in";
  return <span title={fullDate(quota.resetAt)}>{verb} {shortCountdown(countdown)}</span>;
}

ResetNote.propTypes = { quota: PropTypes.object.isRequired };

function sortQuotas(quotas, sortMode) {
  if (sortMode === "remaining-asc") return [...quotas].sort((a, b) => a.remaining - b.remaining || a.name.localeCompare(b.name));
  if (sortMode === "remaining-desc") return [...quotas].sort((a, b) => b.remaining - a.remaining || a.name.localeCompare(b.name));
  return quotas;
}

/** The quotas of one account: what is left, as a bar, and when it refills. */
export default function QuotaTable({ quotas = [], sortMode = "default", showSortLabel = false, onHideQuota = null }) {
  const [wantedPage, setPage] = useState(1);
  const rows = useMemo(
    () => sortQuotas((quotas || []).map((quota, index) => ({ ...quota, index, remaining: getRemainingPercentage(quota) })), sortMode),
    [quotas, sortMode],
  );
  if (!rows.length) return null;

  const pages = Math.ceil(rows.length / PAGE_SIZE);
  const page = Math.min(wantedPage, pages);
  const first = (page - 1) * PAGE_SIZE;

  return (
    <>
      {showSortLabel && <p className="kz-quota-sorted">Sorted by account remaining</p>}
      <ul className="kz-quota-list">
        {rows.slice(first, first + PAGE_SIZE).map((quota) => {
          const credit = quota.isCreditBalance === true;
          const unlimited = quota.unlimited === true;
          const level = credit || unlimited ? "" : tone(quota.colorPercentage ?? quota.remaining);
          const used = Number(quota.used) || 0;
          const total = Number(quota.total) || 0;
          // "34 / 100" says nothing the percentage does not.
          const amount = !credit && !unlimited && total > 0 && total !== 100
            ? `${used.toLocaleString()} / ${total.toLocaleString()}${quota.unit ? ` ${quota.unit}` : ""}`
            : unlimited && used > 0 ? `${used.toLocaleString()} used` : "";
          const width = Math.max(0, Math.min(100, quota.remaining));
          return (
            <li key={`${quota.name}-${quota.index}`} className={level}>
              <div className="kz-quota-line">
                <b title={quota.name}>{quotaTitle(quota.name)}</b>
                {typeof onHideQuota === "function" && (
                  <button type="button" onClick={() => onHideQuota(quota)} title="Hide this quota row" aria-label={`Hide quota ${quota.name}`}>
                    <span className="material-symbols-outlined" aria-hidden="true">visibility_off</span>
                  </button>
                )}
                <strong>
                  {credit ? `${total.toFixed(2)} ${quota.currency || ""}` : unlimited ? "Unlimited" : <>{quota.remaining}%<span> left</span></>}
                </strong>
              </div>
              {!credit && !unlimited && (
                <div
                  className="kz-quota-meter"
                  role="progressbar"
                  aria-label={`${quota.name} remaining`}
                  aria-valuemin={0}
                  aria-valuemax={100}
                  aria-valuenow={Math.round(width)}
                >
                  <i style={{ width: `${width}%` }} />
                </div>
              )}
              <div className="kz-quota-note">
                <span><ResetNote quota={quota} /></span>
                <span>{credit ? "Credit balance" : amount}</span>
              </div>
            </li>
          );
        })}
      </ul>
      {pages > 1 && (
        <div className="kz-quota-pages">
          <span>{first + 1}–{Math.min(first + PAGE_SIZE, rows.length)} of {rows.length}</span>
          <button type="button" onClick={() => setPage(page - 1)} disabled={page === 1}>Prev</button>
          <button type="button" onClick={() => setPage(page + 1)} disabled={page === pages}>Next</button>
        </div>
      )}
    </>
  );
}

QuotaTable.propTypes = {
  quotas: PropTypes.array,
  sortMode: PropTypes.string,
  showSortLabel: PropTypes.bool,
  onHideQuota: PropTypes.func,
};
