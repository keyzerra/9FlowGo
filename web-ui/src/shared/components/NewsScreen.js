"use client";

import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { Inline } from "@/shared/components/ChangelogModal";
import { useDialogBehavior } from "@/shared/components/Modal";
import WaterMark from "@/shared/components/WaterMark";
import { APP_CONFIG, GITHUB_CONFIG } from "@/shared/constants/config";
import { parseChangelog } from "@/shared/utils/changelog";
import useWelcomeStore from "@/store/welcomeStore";

// Shown once after an update: "Hello!", then what is new in this version. The
// text is the part of CHANGELOG.md that next.config.mjs builds in.

const HELLO_MS = 2500; // the ball of the K has come to rest
const HELLO_REDUCED_MS = 900;
const LEAVE_MS = 1000; // as long as kz-welcome-down
const SHRINK = { duration: 850, easing: "cubic-bezier(0.65, 0, 0.35, 1)" };

// Where a welcome screen has its logo and its word.
export function standing(screen) {
  const box = (selector) => {
    const { left, top, width, height } = screen.querySelector(selector).getBoundingClientRect();
    return { left, top, width, height };
  };
  return { mark: box(".kz-welcome-mark"), word: box("p"), text: screen.querySelector("p").textContent };
}

const release = parseChangelog(process.env.WHATS_NEW || "")[0];

export default function NewsScreen() {
  const hide = useWelcomeStore((s) => s.hideNews);
  const greeted = useWelcomeStore((s) => s.greeted); // then "Hello!" would be the second one
  const [from, setFrom] = useState(useWelcomeStore((s) => s.from));
  const [told, setTold] = useState(greeted);
  const [leaving, setLeaving] = useState(false);
  const panelRef = useRef(null);
  const close = () => { if (told) setLeaving(true); };
  useDialogBehavior({ isOpen: true, onClose: close, panelRef });

  // The logo goes from exactly where it stood to its place above the list.
  useLayoutEffect(() => {
    if (!told || !from || window.matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    const mark = panelRef.current.querySelector(".kz-welcome-mark");
    const to = mark.getBoundingClientRect();
    const x = from.mark.left + from.mark.width / 2 - (to.left + to.width / 2);
    const y = from.mark.top + from.mark.height / 2 - (to.top + to.height / 2);
    const moving = mark.animate([{ transform: `translate(${x}px, ${y}px) scale(${from.mark.height / to.height})` }, { transform: "none" }], SHRINK);
    return () => moving.cancel();
  }, [told, from]);

  useEffect(() => {
    if (told) {
      fetch("/api/version/seen", { method: "POST" }).catch(() => {}); // else it comes again
      panelRef.current?.querySelector(".kz-news-go")?.focus({ preventScroll: true });
      return;
    }
    const reduced = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    const id = setTimeout(() => {
      setFrom(standing(panelRef.current));
      setTold(true);
    }, reduced ? HELLO_REDUCED_MS : HELLO_MS);
    return () => clearTimeout(id);
  }, [told]);

  useEffect(() => {
    if (!leaving) return;
    const id = setTimeout(hide, LEAVE_MS);
    return () => clearTimeout(id);
  }, [leaving, hide]);

  return (
    <div
      ref={panelRef}
      role="dialog"
      aria-modal="true"
      aria-label="What's new"
      tabIndex={-1}
      className={`kz-welcome ${told ? "is-news" : ""} ${leaving ? "is-leaving" : ""}`}
    >
      <WaterMark className="kz-welcome-mark" />
      {told ? (
        <>
          {from && <p className="kz-news-word" aria-hidden="true" style={{ left: from.word.left, top: from.word.top, width: from.word.width }}>{from.text}</p>}
          <header className="kz-news-head">
            <h2><span>Welcome to</span> <span data-i18n-skip="true">v{APP_CONFIG.version}</span></h2>
            <p>{release ? "Here's what's new." : "9FlowGo is up to date."}</p>
          </header>
          {release && (
            <div className="kz-news-list custom-scrollbar" data-i18n-skip="true" tabIndex={0} role="region" aria-label={`v${release.version}`}>
              {release.sections.filter((s) => s.entries.length).map((s, i) => (
                <section key={i}>
                  {s.title && <h3>{s.title}</h3>}
                  <ul>
                    {s.entries.map((e, j) => (
                      <li key={j}>
                        {e.scope && <strong>{e.scope.replace(/\.$/, "")}</strong>}
                        <p><Inline text={e.text} /></p>
                      </li>
                    ))}
                  </ul>
                </section>
              ))}
            </div>
          )}
          <footer className="kz-news-foot">
            <button type="button" data-autofocus className="kz-news-go" onClick={close}>Open the dashboard</button>
            <a href={`${GITHUB_CONFIG.repoUrl}/blob/main/CHANGELOG.md`} target="_blank" rel="noreferrer">All versions</a>
          </footer>
        </>
      ) : (
        <p>
          <span className="kz-welcome-word"><span>Hello</span></span>
          <span className="kz-welcome-bang">!</span>
        </p>
      )}
    </div>
  );
}
