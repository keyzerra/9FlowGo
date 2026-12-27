"use client";

import { useMemo, useState } from "react";
import PropTypes from "prop-types";
import { translate } from "@/i18n/runtime";
import { formatResetTime, getRemainingPercentage } from "./utils";

const PAGE_SIZE = 3; // every card has room for as many

function tone(remaining) {
  if (remaining <= 10) return "is-out";
  if (remaining < 30) return "is-low";
  return "is-ok";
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
  return (
    <span title={`${translate(verb)} ${shortCountdown(countdown)}\n${fullDate(quota.resetAt) || ""}`.trim()}>
      <i className="material-symbols-outlined" aria-hidden="true">schedule</i>
      <span className="sr-only">{verb} </span>{shortCountdown(countdown)}
    </span>
  );
}

ResetNote.propTypes = { quota: PropTypes.object.isRequired };

function sortQuotas(quotas, sortMode) {
  if (sortMode === "remaining-asc") return [...quotas].sort((a, b) => a.remaining - b.remaining || a.name.localeCompare(b.name));
  if (sortMode === "remaining-desc") return [...quotas].sort((a, b) => b.remaining - a.remaining || a.name.localeCompare(b.name));
  return quotas;
}

/**
 * The quotas of one account, three at a time: what is left, as a bar, and when
 * it refills. With more than three, those with the least left come first.
 */
export default function QuotaTable({ quotas = [], sortMode = "default", showSortLabel = false, onHideQuota = null }) {
  const [wantedPage, setPage] = useState(1);
  const rows = useMemo(
    () => sortQuotas(
      (quotas || []).map((quota, index) => ({ ...quota, index, remaining: getRemainingPercentage(quota) })),
      sortMode === "default" && quotas?.length > PAGE_SIZE ? "remaining-asc" : sortMode,
    ),
    [quotas, sortMode],
  );
  if (!rows.length) return null;
  // A balance alone is a figure, not a bar.
  if (rows.length === 1 && rows[0].isCreditBalance === true) {
    return (
      <p className="kz-quota-balance">
        <strong>{(Number(rows[0].total) || 0).toFixed(2)} <span>{rows[0].currency || ""}</span></strong>
        <span>Credit balance</span>
      </p>
    );
  }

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
          const level = credit ? "" : unlimited ? "is-ok" : tone(quota.colorPercentage ?? quota.remaining);
          const used = Number(quota.used) || 0;
          const total = Number(quota.total) || 0;
          // "34 / 100" says nothing the percentage does not.
          const amount = !credit && !unlimited && total > 0 && total !== 100
            ? `${used.toLocaleString()} / ${total.toLocaleString()}${quota.unit ? ` ${quota.unit}` : ""}`
            : unlimited && used > 0 ? `${used.toLocaleString()} used` : "";
          const width = unlimited ? 100 : Math.max(0, Math.min(100, quota.remaining));
          return (
            <li key={`${quota.name}-${quota.index}`} className={level}>
              <div className="kz-quota-line">
                <b title={quota.name}>{quotaTitle(quota.name)}</b>
                <small>
                  {amount && <span>{amount}</span>}
                  <ResetNote quota={quota} />
                </small>
                {typeof onHideQuota === "function" && (
                  <button type="button" onClick={() => onHideQuota(quota)} title="Hide this quota row" aria-label={`Hide quota ${quota.name}`}>
                    <span className="material-symbols-outlined" aria-hidden="true">visibility_off</span>
                  </button>
                )}
                <strong title={credit || unlimited ? undefined : translate("left")}>
                  {credit ? `${total.toFixed(2)} ${quota.currency || ""}` : unlimited ? "Unlimited" : `${quota.remaining}%`}
                </strong>
              </div>
              {!credit && (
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
            </li>
          );
        })}
      </ul>
      {pages > 1 && (
        <div className="kz-quota-pages">
          <span>{first + 1}–{Math.min(first + PAGE_SIZE, rows.length)} of {rows.length}</span>
          <button type="button" onClick={() => setPage(page - 1)} disabled={page === 1} aria-label="Previous quotas"><span className="material-symbols-outlined" aria-hidden="true">chevron_left</span></button>
          <button type="button" onClick={() => setPage(page + 1)} disabled={page === pages} aria-label="Next quotas"><span className="material-symbols-outlined" aria-hidden="true">chevron_right</span></button>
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
