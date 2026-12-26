"use client";

import { Input } from "@/shared/components";

/** Reusable endpoint row component */
// Left column of an endpoint row: icon tile, name and a one-line hint.
export function EndpointLabel({ icon, title, hint, active = false }) {
  return (
    <div className={`kz-endpoint-label ${active ? "is-active" : ""}`}>
      <span className="kz-icon-tile" aria-hidden="true">
        <span className="material-symbols-outlined">{icon}</span>
      </span>
      <span className="min-w-0">
        <span className="block text-sm font-medium text-text-main">{title}</span>
        {hint && <span className="block truncate text-[11px] text-text-muted">{hint}</span>}
      </span>
    </div>
  );
}

export default function EndpointRow({ label, url, copyId, copied, onCopy, badge, actions, icon = "computer", hint = "This machine" }) {
  return (
    <div className="kz-endpoint-row">
      <EndpointLabel icon={icon} title={label} hint={hint} active={badge === "CF" || badge === "TS"} />
      <Input value={url} readOnly aria-label={`${label} endpoint URL`} className="flex-1 font-mono text-sm" inputClassName="h-9 py-0" />
      <button
        type="button"
        onClick={() => onCopy(url, copyId)}
        aria-label={`Copy ${label} endpoint URL`}
        className="flex size-9 shrink-0 items-center justify-center rounded-lg text-text-muted transition-colors hover:bg-black/5 hover:text-primary dark:hover:bg-white/5"
      >
        <span aria-hidden="true" className="material-symbols-outlined text-[18px]">{copied === copyId ? "check" : "content_copy"}</span>
      </button>
      {actions}
    </div>
  );
}
