"use client";

import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { usePathname, useRouter } from "next/navigation";
import Button from "@/shared/components/Button";
import { useDialogBehavior } from "@/shared/components/Modal";
import useSettingsStore from "@/store/settingsStore";
import useTourStore from "@/store/tourStore";
import useWelcomeStore from "@/store/welcomeStore";

// Every step opens its page and points at its entry in the menu. "where" is the
// way there, for phones, where the menu is folded away.
const STEPS = [
  {
    href: "/dashboard/providers", icon: "dns", where: ["Connect", "Providers"],
    title: "Connect a provider",
    text: "The answers come from here. Sign in with an account, paste an API key, or start with one that is free.",
  },
  {
    href: "/dashboard/endpoint", icon: "api", where: ["Connect", "Endpoint & Key"],
    title: "One address, one key",
    text: "All your apps use this address and a key from this page, whichever provider answers in the end.",
  },
  {
    href: "/dashboard/cli-tools", icon: "terminal", where: ["Tools", "CLI Tools"],
    title: "Set up your coding tool",
    text: "Open Claude Code, Codex or another one, choose a model and press Apply. A tool you do not have yet can be installed from here.",
  },
  {
    href: "/dashboard/combos", icon: "layers", where: ["Connect", "Combo & Vision Adapter"],
    title: "Put models behind one name",
    text: "When a model fails or reaches its limit, the next one in the combo answers. Your tool does not notice.",
  },
  {
    href: "/dashboard/playground", icon: "science", where: ["Tools", "Playground"],
    title: "Try it right here",
    text: "Chat with any connected model, to see that it works before you set up a tool.",
  },
  {
    href: "/dashboard/usage", icon: "bar_chart", where: ["Monitor", "Usage"],
    title: "See what is used",
    text: "Requests, tokens and estimated cost, for every provider and model.",
  },
  {
    href: "/dashboard/profile", icon: "settings", where: ["Settings"],
    title: "Choose your own password",
    text: "Change the first password here. You also find the backup of your data on this page.",
  },
];
const INTRO = -1;
const GAP = 16;

// The entry of a step in the menu, or the page's title where the menu is folded
// away: the drawer of phones is there too, but beside the screen.
function pointAt(href) {
  const entry = [...document.querySelectorAll(`.kz-sidebar a[href^="${href}"]`)].find((el) => {
    const r = el.getBoundingClientRect();
    return r.width > 0 && r.left >= 0 && r.right <= window.innerWidth;
  });
  return entry || document.querySelector(".kz-header-title");
}

function Steps() {
  const router = useRouter();
  const pathname = usePathname();
  const [at, setAt] = useState(INTRO);
  const [spot, setSpot] = useState(null); // where the light falls
  const [place, setPlace] = useState(null); // where the card stands; null in the first moment
  const panelRef = useRef(null);
  const step = STEPS[at];
  const last = at === STEPS.length;

  const end = () => {
    useTourStore.getState().stop();
    useSettingsStore.getState().patchSettings({ tourDone: true });
  };
  useDialogBehavior({ isOpen: true, onClose: end, panelRef });

  const go = (n) => {
    setAt(n);
    if (STEPS[n] && !pathname.startsWith(STEPS[n].href)) router.push(STEPS[n].href);
  };
  const connect = () => { end(); router.push("/dashboard/providers"); };

  useEffect(() => {
    const onKey = (e) => {
      if (e.key === "ArrowRight" && at < STEPS.length) go(at + 1);
      else if (e.key === "ArrowLeft" && at > 0) go(at - 1);
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  });

  // Pages load, the menu scrolls and windows change size: keep looking.
  useLayoutEffect(() => {
    const same = (a, b) => a === b || (!!a && !!b && Object.keys(a).every((k) => Math.abs(a[k] - b[k]) < 1));
    if (step) pointAt(step.href)?.scrollIntoView({ block: "nearest" });
    const look = () => {
      const card = panelRef.current;
      if (!card) return;
      const target = step && pointAt(step.href)?.getBoundingClientRect();
      const next = target ? { left: target.left - 4, top: target.top - 4, width: target.width + 8, height: target.height + 8 } : null;
      setSpot((was) => (same(was, next) ? was : next));
      const { innerWidth: w, innerHeight: h } = window;
      const { offsetWidth: cw, offsetHeight: ch } = card;
      let to = { left: (w - cw) / 2, top: (h - ch) / 2 };
      if (next && w < 1024) to = { left: (w - cw) / 2, top: h - ch - GAP };
      else if (next) to = { left: next.left + next.width + GAP, top: Math.max(GAP, Math.min(next.top, h - ch - GAP)) };
      setPlace((was) => (same(was, to) ? was : to));
    };
    look();
    const timer = setInterval(look, 80);
    window.addEventListener("resize", look);
    return () => { clearInterval(timer); window.removeEventListener("resize", look); };
  }, [step, at]);

  // Enter goes on: the buttons change with every step, and the focus with them.
  const ready = !!place;
  useEffect(() => {
    if (!ready) return undefined;
    const id = setTimeout(() => panelRef.current?.querySelector(".kz-tour-foot button:last-child")?.focus({ preventScroll: true }), 30);
    return () => clearTimeout(id);
  }, [at, ready]);

  const title = step ? step.title : last ? "That is all" : "New here? Take a short tour";
  return (
    <div className="fixed inset-0 z-[70]">
      {spot ? <div className="kz-tour-spot" style={spot} aria-hidden="true" /> : <div className="kz-tour-dark" aria-hidden="true" />}
      <div className="lg-scrim kz-tour-veil absolute inset-0" />
      <div
        ref={panelRef}
        role="dialog"
        aria-modal="true"
        aria-label={title}
        tabIndex={-1}
        className="kz-dialog kz-tour lg-materialize"
        style={place ? { left: place.left, top: place.top } : { visibility: "hidden" }}
      >
        <div className="kz-tour-body" aria-live="polite">
          <span className="kz-icon-tile" aria-hidden="true"><span className="material-symbols-outlined">{step?.icon || (last ? "check" : "explore")}</span></span>
          <div className="min-w-0 flex-1">
            {step && (
              <p className="kz-tour-where">
                {step.where.map((name, i) => <span key={name}>{i > 0 && <i aria-hidden="true">›</i>}<span>{name}</span></span>)}
              </p>
            )}
            <h2>{title}</h2>
            <p>{step ? step.text : last
              ? "Start with a provider: without one there are no models yet. You find this tour again in the menu at the top right."
              : "Seven steps show you what 9FlowGo does and where to find it. It takes about a minute."}</p>
          </div>
        </div>
        {at !== INTRO && (
          <div className="kz-tour-progress" role="img" aria-label={`${Math.min(at + 1, STEPS.length)} / ${STEPS.length}`}>
            {STEPS.map((s, i) => <i key={s.href} className={i <= at ? "is-on" : ""} />)}
          </div>
        )}
        <div className="kz-tour-foot">
          {at === INTRO && (
            <>
              <Button variant="ghost" size="sm" onClick={end}>Skip</Button>
              <Button variant="primary" size="sm" onClick={() => go(0)}>Start the tour</Button>
            </>
          )}
          {step && (
            <>
              <Button variant="ghost" size="sm" className="mr-auto" onClick={end}>Skip</Button>
              {at > 0 && <Button variant="secondary" size="sm" onClick={() => go(at - 1)}>Back</Button>}
              <Button variant="primary" size="sm" onClick={() => go(at + 1)}>Next</Button>
            </>
          )}
          {last && (
            <>
              <Button variant="ghost" size="sm" onClick={end}>Close</Button>
              <Button variant="primary" size="sm" onClick={connect}>Connect a provider</Button>
            </>
          )}
        </div>
      </div>
    </div>
  );
}

export default function Tour() {
  const open = useTourStore((s) => s.open);
  const busy = useWelcomeStore((s) => s.open || s.news); // the welcome comes first

  // A new installation: nobody has seen or skipped the tour, and there is no
  // provider yet.
  useEffect(() => {
    let mounted = true;
    (async () => {
      const settings = await useSettingsStore.getState().fetchSettings();
      if (!settings || settings.tourDone) return;
      const res = await fetch("/api/providers").catch(() => null);
      if (!res?.ok) return;
      const { connections } = await res.json();
      if (mounted && connections?.length === 0) useTourStore.getState().start();
    })().catch(() => {});
    return () => { mounted = false; };
  }, []);

  return open && !busy ? <Steps /> : null;
}
