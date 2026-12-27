"use client";

import PropTypes from "prop-types";
import { Toggle } from "@/shared/components";
import { cn } from "@/shared/utils/cn";
import { KeyAccessSummary } from "./KeyAccessControls";
import { KeyLimitBadge, KeyLimitMeter } from "./KeyLimitStatus";


// The start and the end tell keys apart, so only the dots give way to a narrow screen.
function MaskedKey({ value }) {
  if (value.length <= 10) return value;
  return (
    <>
      <span>{value.slice(0, 6)}</span>
      <span className="kz-key-dots">{"•".repeat(value.length - 10)}</span>
      <span>{value.slice(-4)}</span>
    </>
  );
}

MaskedKey.propTypes = { value: PropTypes.string.isRequired };

const fmtDate = (iso) => new Date(iso).toLocaleDateString("en-US", { month: "short", day: "numeric", year: "numeric" });

// One API key: who it is for, the key itself and its switch on top; what it may
// do and the ways to change it below.
export default function KeyRow({ apiKey, visible, copied, onShow, onCopy, onToggle, onEdit, onDelete }) {
  const on = apiKey.isActive !== false;
  return (
    <article className={cn("kz-key-row", !on && "is-off")} aria-label={apiKey.name}>
      <div className="kz-key-main">
        <span className="kz-icon-tile kz-key-icon" aria-hidden="true">
          <span className="material-symbols-outlined">vpn_key</span>
        </span>
        <div className="kz-key-name">
          <div>
            <h3 title={apiKey.name}>{apiKey.name}</h3>
            {!on && <span className="kz-tag kz-tag-warning">Paused</span>}
            <KeyLimitBadge status={apiKey.limitStatus} />
          </div>
          {apiKey.note && <p title={apiKey.note}>{apiKey.note}</p>}
        </div>
        <div className={cn("kz-key-code", visible && "is-open")}>
          <code data-i18n-skip="true">{visible ? apiKey.key : <MaskedKey value={apiKey.key || ""} />}</code>
          <button type="button" onClick={onShow} aria-label={visible ? "Hide key" : "Show key"} title={visible ? "Hide key" : "Show key"}>
            <span className="material-symbols-outlined" aria-hidden="true">{visible ? "visibility_off" : "visibility"}</span>
          </button>
          <button type="button" onClick={onCopy} className={cn("kz-key-copy", copied && "is-copied")} aria-label="Copy API key">
            <span className="material-symbols-outlined" aria-hidden="true">{copied ? "check" : "content_copy"}</span>
            <span>{copied ? "Copied" : "Copy"}</span>
          </button>
        </div>
        <Toggle checked={on} onChange={onToggle} title={on ? "Pause key" : "Resume key"} />
      </div>

      <div className="kz-key-foot">
        <span className="kz-key-fact">
          <span className="material-symbols-outlined" aria-hidden="true">calendar_today</span>
          <span>Created {fmtDate(apiKey.createdAt)}</span>
        </span>
        <KeyAccessSummary access={apiKey.access} onEdit={onEdit} />
        <KeyLimitMeter status={apiKey.limitStatus} />
        {apiKey.dashboard && (
          <span className="kz-key-fact" title="The holder can sign in with this key">
            <span className="material-symbols-outlined" aria-hidden="true">login</span>
            <span>Sign-in allowed</span>
          </span>
        )}
        <div className="kz-key-actions">
          <button type="button" onClick={onEdit} aria-label={`Edit API key ${apiKey.name}`}>
            <span className="material-symbols-outlined" aria-hidden="true">edit</span>
            <span>Edit</span>
          </button>
          <button type="button" onClick={onDelete} className="is-delete" aria-label={`Delete API key ${apiKey.name}`}>
            <span className="material-symbols-outlined" aria-hidden="true">delete</span>
            <span>Delete</span>
          </button>
        </div>
      </div>
    </article>
  );
}

KeyRow.propTypes = {
  apiKey: PropTypes.object.isRequired,
  visible: PropTypes.bool,
  copied: PropTypes.bool,
  onShow: PropTypes.func.isRequired,
  onCopy: PropTypes.func.isRequired,
  onToggle: PropTypes.func.isRequired,
  onEdit: PropTypes.func.isRequired,
  onDelete: PropTypes.func.isRequired,
};
