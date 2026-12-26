"use client";

import { useEffect, useRef, useState } from "react";
import PropTypes from "prop-types";

const SEEN_MS = 1000; // at least half of the ad on screen for this long
const NEXT_MS = 10 * 60 * 1000;
const ASK_MS = 4000;

// Freepi pays for its free models with ads, so an account has to see one first.
// It loads with the page and changes every ten minutes while the page is open.
// An ad is reported only after it was really in view; nothing is claimed for a
// hidden tab or an ad that was scrolled away.
export default function FreepiAd({ connections }) {
  const accounts = connections.filter((c) => c.isActive !== false);
  const [accountId, setAccountId] = useState("");
  const [round, setRound] = useState(0);
  const [ad, setAd] = useState(null);
  const [status, setStatus] = useState("");
  const card = useRef(null);
  const askedAt = useRef(0);
  const account = accounts.find((c) => c.id === accountId) || accounts[0];
  const id = account?.id;

  useEffect(() => {
    if (!id) return undefined;
    let live = true;
    const load = async () => {
      setAd(null);
      setStatus("Loading ad...");
      try {
        const res = await fetch(`/api/freepi/${id}/ad`, { cache: "no-store" });
        const data = await res.json();
        if (!live) return;
        if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
        setAd(data.ad);
        setStatus(data.ad ? "Keep the ad in view." : "No ad is available right now.");
      } catch (error) {
        if (live) setStatus(error.message);
      }
    };
    // A hidden tab asks for nothing until it is looked at.
    const start = () => {
      if (document.visibilityState !== "visible") return;
      document.removeEventListener("visibilitychange", start);
      load();
    };
    document.addEventListener("visibilitychange", start);
    start();
    const next = setTimeout(() => setRound((n) => n + 1), NEXT_MS);
    return () => {
      live = false;
      clearTimeout(next);
      document.removeEventListener("visibilitychange", start);
    };
  }, [id, round]);

  // A request held up by a missing ad waits on the server; show its account one
  // right away. A hidden tab does not ask, so the server knows not to wait.
  useEffect(() => {
    if (!id) return undefined;
    const ask = async () => {
      if (document.visibilityState !== "visible") return;
      try {
        const { accounts: waiting = [] } = await (await fetch("/api/freepi/waiting", { cache: "no-store" })).json();
        // The ad asked for last time gets a moment to load and be seen.
        if (waiting.length === 0 || Date.now() - askedAt.current < 3 * ASK_MS) return;
        askedAt.current = Date.now();
        setAccountId(waiting.includes(id) ? id : waiting[0]);
        setRound((n) => n + 1);
      } catch { /* server restarting: ask again */ }
    };
    ask();
    const timer = setInterval(ask, ASK_MS);
    document.addEventListener("visibilitychange", ask);
    return () => { clearInterval(timer); document.removeEventListener("visibilitychange", ask); };
  }, [id]);

  useEffect(() => {
    if (!ad || !card.current) return undefined;
    let inView = false;
    let timer = null;
    let sent = false;
    const report = async () => {
      sent = true;
      try {
        const res = await fetch(`/api/freepi/${id}/ad/seen`, {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ id: ad.id }),
        });
        const data = await res.json();
        setStatus(res.ok ? "Seen. Freepi has been told." : data.error);
      } catch (error) {
        setStatus(error.message);
      }
    };
    const check = () => {
      clearTimeout(timer);
      if (!sent && inView && document.visibilityState === "visible") timer = setTimeout(report, SEEN_MS);
    };
    const observer = new IntersectionObserver(([entry]) => { inView = entry.intersectionRatio >= 0.5; check(); }, { threshold: [0, 0.5, 1] });
    observer.observe(card.current);
    document.addEventListener("visibilitychange", check);
    return () => {
      clearTimeout(timer);
      observer.disconnect();
      document.removeEventListener("visibilitychange", check);
    };
  }, [ad, id]);

  if (!account) return null;

  return (
    <section className="lg-surface kz-panel" aria-label="Ads for free models">
      <header className="kz-panel-head">
        <h2 className="kz-section-title">Ads for free models</h2>
        {accounts.length > 1 && (
            <select className="lg-select-compact h-8 rounded-[10px] px-3 text-sm lg-inset" aria-label="Account" value={id} onChange={(e) => setAccountId(e.target.value)}>
              {accounts.map((c) => <option key={c.id} value={c.id}>{c.name || c.email || c.id}</option>)}
            </select>
        )}
      </header>
      <div className="flex flex-col gap-3 p-5 text-sm text-text-muted">
        <p>Freepi pauses free models until the account has seen an ad. While this page is in view, paused requests wait for the ad here and continue by themselves.</p>
        {ad && (
          <article ref={card} className="rounded-xl border border-border p-4" data-i18n-skip="true">
            <p className="text-xs">Ad{ad.brand ? `, ${ad.brand}` : ""}</p>
            <h3 className="mt-1 text-base font-medium text-text-main">{ad.headline}</h3>
            {ad.body && <p className="mt-1 leading-relaxed">{ad.body}</p>}
            {ad.url && (
              <a href={ad.url} target="_blank" rel="noopener noreferrer sponsored" className="mt-3 inline-block text-text-main underline underline-offset-4">
                {ad.cta || "Open"}
              </a>
            )}
          </article>
        )}
        {status && <p role="status">{status}</p>}
      </div>
    </section>
  );
}

FreepiAd.propTypes = { connections: PropTypes.array.isRequired };
