"use client";

import { useState } from "react";
import { Option } from "./ToolPage";

const CLOSED = "9flowgo.installHintClosed";

function wasClosed() {
  try { return localStorage.getItem(CLOSED) === "1"; } catch { return false; } // private mode
}

// Says above the list that the tools can be installed from here. Once closed it
// stays closed in this browser. Rendered only after the list has loaded, so
// reading the storage at once is safe.
export default function InstallHint() {
  const [closed, setClosed] = useState(wasClosed);
  if (closed) return null;

  const close = () => {
    setClosed(true);
    try { localStorage.setItem(CLOSED, "1"); } catch { /* then it shows again next time */ }
  };
  return (
    <section className="lg-surface kz-install-hint" aria-label="Install tools from here">
      <Option
        icon="download"
        title="Install tools from here"
        control={(
          <button type="button" onClick={close} className="kz-icon-btn shrink-0" aria-label="Close" title="Close">
            <span className="material-symbols-outlined text-[18px]" aria-hidden="true">close</span>
          </button>
        )}
      >
        Open a tool that is not installed and press Install. You need no terminal and no administrator rights.
      </Option>
    </section>
  );
}
