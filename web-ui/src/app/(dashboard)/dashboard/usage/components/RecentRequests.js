"use client";

import { useEffect, useState } from "react";
import Link from "next/link";
import PropTypes from "prop-types";
import { AI_PROVIDERS } from "@/shared/constants/providers";
import { useCopyToClipboard } from "@/shared/hooks/useCopyToClipboard";
import { fmtCompactTokens } from "./tokenDisplay";

function timeAgo(timestamp) {
  const diff = Math.max(0, Math.floor((Date.now() - new Date(timestamp)) / 1000));
  if (diff < 5) return "now";
  if (diff < 60) return `${diff}s`;
  if (diff < 3600) return `${Math.floor(diff / 60)}m`;
  if (diff < 86400) return `${Math.floor(diff / 3600)}h`;
  return `${Math.floor(diff / 86400)}d`;
}

const isOk = (r) => !r.status || r.status === "ok" || r.status === "success";
const keyOf = (r) => r.id ?? `${r.timestamp}-${r.model}-${r.promptTokens}`;

function EmptyState() {
  const { copied, copy } = useCopyToClipboard(2000);
  const url = `${typeof window === "undefined" ? "" : window.location.origin}/v1`;
  return (
    <div className="kz-recent-empty">
      <div className="kz-recent-ghost" aria-hidden="true">
        {[62, 44, 54].map((w) => (
          <div key={w}>
            <span />
            <span style={{ width: `${w}%` }} />
          </div>
        ))}
      </div>
      <p className="text-sm font-medium">Waiting for the first request</p>
      <p className="mt-1 text-xs leading-relaxed text-text-muted">
        Point a client at this base URL and its requests show up here.
      </p>
      <button type="button" className="kz-recent-url" onClick={() => copy(url)} aria-label="Copy base URL" title="Copy base URL">
        <code>{url}</code>
        <span className="material-symbols-outlined" aria-hidden="true">{copied ? "check" : "content_copy"}</span>
      </button>
      <Link href="/dashboard/endpoint" className="kz-saver-link">Get an API key</Link>
    </div>
  );
}

function RequestRow({ request: r }) {
  const ok = isOk(r);
  const provider = r.providerName || AI_PROVIDERS[r.provider]?.name || r.provider;
  return (
    <li className="kz-recent-row">
      <div className="min-w-0">
        <p className="truncate text-[12.5px] font-medium" title={r.model}>{r.model}</p>
        <p className="truncate text-[11px] text-text-muted" title={provider}>{provider}</p>
      </div>
      {ok ? (
        [["input", r.promptTokens], ["output", r.completionTokens]].map(([label, n]) => (
          <span key={label} className={`kz-recent-num is-${label}`} title={`${(n || 0).toLocaleString()} ${label} tokens`}>
            <span className="sr-only">{label} </span>{fmtCompactTokens(n)}
          </span>
        ))
      ) : (
        <span className="kz-recent-failed">Failed</span>
      )}
      <time className="kz-recent-time" dateTime={r.timestamp} title={new Date(r.timestamp).toLocaleString()}>{timeAgo(r.timestamp)}</time>
    </li>
  );
}

RequestRow.propTypes = { request: PropTypes.object.isRequired };

export default function RecentRequests({ requests = [] }) {
  // One clock for every relative time in the list.
  const [, setTick] = useState(0);
  const hasRows = requests.length > 0;
  useEffect(() => {
    if (!hasRows) return undefined;
    const id = setInterval(() => setTick((t) => t + 1), 5000);
    return () => clearInterval(id);
  }, [hasRows]);

  const failed = requests.filter((r) => !isOk(r)).length;
  return (
    <section className="lg-surface kz-panel kz-recent h-[360px] sm:h-[480px] lg:h-0 lg:min-h-full" aria-label="Recent requests">
      <header className="kz-panel-head">
        <h2 className="kz-section-title">Recent requests</h2>
        {hasRows && (
          <span className="text-xs tabular-nums text-text-muted">
            {failed > 0 ? `${failed} of last ${requests.length} failed` : `Last ${requests.length}`}
          </span>
        )}
      </header>
      {hasRows ? (
        <>
          <div className="kz-recent-cols custom-scrollbar" aria-hidden="true">
            <span>Model</span>
            <span className="is-input" data-i18n-skip="true"><span className="material-symbols-outlined">arrow_upward</span>In</span>
            <span className="is-output" data-i18n-skip="true"><span className="material-symbols-outlined">arrow_downward</span>Out</span>
            <span>Time</span>
          </div>
          <ul className="kz-recent-list custom-scrollbar">
            {requests.map((r) => <RequestRow key={keyOf(r)} request={r} />)}
          </ul>
        </>
      ) : (
        <EmptyState />
      )}
    </section>
  );
}

RecentRequests.propTypes = { requests: PropTypes.array };
