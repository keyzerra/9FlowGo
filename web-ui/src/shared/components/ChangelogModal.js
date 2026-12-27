"use client";

import { useWheelScroll } from "@/shared/hooks/useWheelScroll";
import { useCallback, useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import PropTypes from "prop-types";
import Button from "./Button";
import WaterMark from "./WaterMark";
import { useDialogBehavior } from "./Modal";
import { cn } from "@/shared/utils/cn";
import { inlineParts, parseChangelog } from "@/shared/utils/changelog";
import { APP_CONFIG, GITHUB_CONFIG } from "@/shared/constants/config";

export function Inline({ text }) {
  return inlineParts(text).map((p, i) => {
    switch (p.type) {
      case "code": return <code key={i}>{p.text}</code>;
      case "bold": return <strong key={i}>{p.text}</strong>;
      case "link": return <a key={i} href={p.href} target="_blank" rel="noreferrer">{p.text}</a>;
      case "issue": return <a key={i} href={`${GITHUB_CONFIG.repoUrl}/issues/${p.id}`} target="_blank" rel="noreferrer">{p.text}</a>;
      default: return p.text;
    }
  });
}

function Release({ release }) {
  return (
    <>
      <header className="kz-changes-title">
        <h3>v{release.version}</h3>
        {release.date && <time dateTime={release.date}>{release.date}</time>}
      </header>
      {release.sections.filter((s) => s.entries.length).map((section, i) => (
        <section key={i} className="kz-changes-section">
          {section.title && <h4>{section.title} <span>{section.entries.length}</span></h4>}
          <ul>
            {section.entries.map((e, j) => (
              <li key={j}>
                {e.scope && <strong className="kz-changes-scope">{e.scope}</strong>}
                <div>
                  <p><Inline text={e.text} /></p>
                  {e.credits && <p className="kz-changes-credit"><Inline text={e.credits} /></p>}
                </div>
              </li>
            ))}
          </ul>
        </section>
      ))}
    </>
  );
}

export default function ChangelogModal({ isOpen, onClose }) {
  const [releases, setReleases] = useState(null);
  const [error, setError] = useState("");
  const [version, setVersion] = useState("");
  const panelRef = useRef(null);
  const bodyRef = useRef(null);
  const versionsRef = useWheelScroll();
  useDialogBehavior({ isOpen, onClose, panelRef });

  const load = useCallback(async () => {
    try {
      const res = await fetch(GITHUB_CONFIG.changelogUrl);
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      const list = parseChangelog(await res.text());
      if (!list.length) throw new Error("The file has no releases");
      setReleases(list);
      setError("");
    } catch (err) {
      setError(err.message || "Failed to load");
    }
  }, []);

  useEffect(() => {
    if (!isOpen || releases) return;
    const id = setTimeout(load, 0);
    return () => clearTimeout(id);
  }, [isOpen, releases, load]);

  if (!isOpen || typeof document === "undefined") return null;

  const current = releases?.find((r) => r.version === version) || releases?.[0];
  const pick = (v) => {
    setVersion(v);
    bodyRef.current?.scrollTo({ top: 0 });
  };

  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center p-2 sm:p-4">
      <div className="absolute inset-0 lg-scrim fade-in" onClick={onClose} />
      <div
        ref={panelRef}
        role="dialog"
        aria-modal="true"
        aria-label="Change Log"
        tabIndex={-1}
        className="kz-dialog kz-changes lg-materialize"
      >
        <div className="kz-dialog-head">
          <h2 className="min-w-0 truncate text-[15px] font-medium tracking-[-0.01em] text-text-main">Change Log</h2>
          <button type="button" onClick={onClose} className="kz-dialog-close" aria-label="Close">
            <span className="material-symbols-outlined text-[20px]" aria-hidden="true">close</span>
          </button>
        </div>

        {current ? (
          <div className="kz-changes-main">
            <nav ref={versionsRef} className="kz-changes-versions custom-scrollbar" aria-label="Versions">
              {releases.map((r) => (
                <button
                  key={r.version}
                  type="button"
                  onClick={() => pick(r.version)}
                  aria-current={r === current ? "true" : undefined}
                  className={cn(r === current && "is-active")}
                >
                  <span>v{r.version}</span>
                  <small>{r.version === APP_CONFIG.version ? "Installed" : r.date}</small>
                </button>
              ))}
            </nav>
            <div ref={bodyRef} key={current.version} className="kz-changes-body custom-scrollbar" data-i18n-skip tabIndex={0} aria-label={`v${current.version}`} role="region">
              <Release release={current} />
            </div>
          </div>
        ) : error ? (
          <div className="kz-changes-empty" role="alert">
            <p className="kz-changes-empty-title">The change log could not be loaded</p>
            <p>It is read from GitHub, so this computer needs to be online.</p>
            <code>{error}</code>
            <div>
              <Button size="sm" onClick={() => { setError(""); load(); }}>Try again</Button>
              <a href={`${GITHUB_CONFIG.repoUrl}/blob/main/CHANGELOG.md`} target="_blank" rel="noreferrer">Open on GitHub</a>
            </div>
          </div>
        ) : (
          <div className="kz-changes-empty" role="status">
            <WaterMark small className="h-12 w-auto text-text-main" />
            <p>Loading...</p>
          </div>
        )}
      </div>
    </div>,
    document.body
  );
}

ChangelogModal.propTypes = {
  isOpen: PropTypes.bool.isRequired,
  onClose: PropTypes.func.isRequired,
};
