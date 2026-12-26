"use client";

import { memo } from "react";
import PropTypes from "prop-types";
import { tokenizeConsoleLine } from "@/shared/utils/consoleLine";
import { useCopyToClipboard } from "@/shared/hooks/useCopyToClipboard";

// Every character of the line stays in the page, so what is selected and copied
// is the log as the server wrote it; only the looks differ. The line number is
// drawn by CSS and is never copied.
const RawLine = memo(function RawLine({ raw, number, level, kind, session }) {
  return (
    <div className={`kz-raw-line kz-log-${level} is-${kind}`} data-number={number} data-session={session || undefined}>
      <code>
        {tokenizeConsoleLine(raw).map(({ type, text }, i) => (type ? <span key={i} className={`is-${type}`}>{text}</span> : text))}
      </code>
    </div>
  );
});

RawLine.propTypes = {
  raw: PropTypes.string.isRequired,
  number: PropTypes.number.isRequired,
  level: PropTypes.string,
  kind: PropTypes.string,
  session: PropTypes.string,
};

export default function RawLog({ rows }) {
  return (
    <div className="kz-raw" style={{ "--digits": String(rows[rows.length - 1].number).length }} data-i18n-skip="true">
      {rows.map((row) => (
        <RawLine key={row.number} raw={row.raw} number={row.number} level={row.level} kind={row.kind} session={row.session} />
      ))}
    </div>
  );
}

RawLog.propTypes = { rows: PropTypes.array.isRequired };

export function CopyLog({ rows }) {
  const { copied, copy } = useCopyToClipboard();
  return (
    <button type="button" className="kz-raw-copy" onClick={() => copy(rows.map((row) => row.raw).join("\n"))}>
      <span className="material-symbols-outlined" aria-hidden="true">{copied ? "check" : "content_copy"}</span>
      <span>{copied ? "Copied" : "Copy"}</span>
    </button>
  );
}

CopyLog.propTypes = { rows: PropTypes.array.isRequired };
