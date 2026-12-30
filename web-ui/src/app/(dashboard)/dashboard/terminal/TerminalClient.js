"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import dynamic from "next/dynamic";
import Link from "next/link";
import { Button } from "@/shared/components";

// xterm needs the browser's window, so it is left out of the static export.
const TerminalView = dynamic(() => import("./TerminalView"), { ssr: false });

// A shell that ends this soon failed to start: its message stays readable.
const FAILED_START_MS = 3000;

async function request(method = "GET", path = "", body) {
  const res = await fetch(`/api/terminal${path}`, {
    method,
    headers: body ? { "Content-Type": "application/json" } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    const err = new Error(data.error || `Request failed (${res.status})`);
    err.status = res.status;
    throw err;
  }
  return data;
}

export default function TerminalClient() {
  const [tabs, setTabs] = useState(null); // null while loading
  const [active, setActive] = useState("");
  const [error, setError] = useState(null);
  const [opening, setOpening] = useState(false);
  const loaded = useRef(false);

  const open = useCallback(async () => {
    setOpening(true);
    try {
      const tab = await request("POST", "", { cols: 80, rows: 24 });
      setTabs((prev) => [...(prev || []), tab]);
      setActive(tab.id);
      setError(null);
    } catch (err) {
      setTabs((prev) => prev || []);
      setError(err);
    } finally {
      setOpening(false);
    }
  }, []);

  // Shells keep running while the page is away: show them again.
  useEffect(() => {
    if (loaded.current) return;
    loaded.current = true;
    (async () => {
      try {
        const { sessions } = await request();
        if (sessions.length === 0) return open();
        setTabs(sessions);
        setActive(sessions[sessions.length - 1].id);
      } catch (err) {
        setTabs([]);
        setError(err);
      }
    })();
  }, [open]);

  const remove = useCallback((id) => {
    setTabs((prev) => (prev || []).filter((t) => t.id !== id));
  }, []);

  const close = async (id) => {
    try {
      await request("DELETE", `/${id}`);
    } catch (err) {
      if (err.status !== 404) return setError(err); // 404: it ended by itself
    }
    remove(id);
  };

  const ended = useCallback((tab) => {
    if (Date.now() - new Date(tab.createdAt).getTime() > FAILED_START_MS) remove(tab.id);
  }, [remove]);

  const list = tabs || [];
  // The tab next to a closed one takes its place.
  const current = list.some((t) => t.id === active) ? active : list[list.length - 1]?.id;
  const blocked = error && [401, 403, 501].includes(error.status);

  return (
    <section className="kz-console kz-term lg-surface" aria-label="Terminal">
      <header className="kz-console-head">
        <div className="kz-term-tabs custom-scrollbar" role="tablist" aria-label="Open terminals">
          {list.map((t, i) => (
            <div key={t.id} className={`kz-term-tab ${t.id === current ? "is-active" : ""}`}>
              <button type="button" role="tab" aria-selected={t.id === current} onClick={() => setActive(t.id)} data-i18n-skip>
                {i + 1}. {t.shell}
              </button>
              <button type="button" className="kz-term-close" aria-label={`Close terminal ${i + 1}`} title="Close" onClick={() => close(t.id)}>
                <span className="material-symbols-outlined" aria-hidden="true">close</span>
              </button>
            </div>
          ))}
        </div>
        <Button size="sm" variant="outline" icon="add" onClick={open} disabled={opening || tabs === null || !!blocked}>
          New terminal
        </Button>
      </header>
      {error && !blocked && <p className="kz-term-error" role="alert">{error.message}</p>}
      <div className="kz-console-body">
        <div className="kz-term-screen">
          {list.map((t) => (
            <TerminalView key={t.id} tab={t} active={t.id === current} onEnded={ended} />
          ))}
          {tabs !== null && list.length === 0 && (
            <div className="kz-console-empty">
              <span className="material-symbols-outlined" aria-hidden="true">{blocked ? "lock" : "terminal"}</span>
              {!blocked && "No open terminals."}
              {error?.status === 401 && (
                <>
                  <span>The terminal always needs a signed-in session.</span>
                  <span>Turn on Require login in <Link href="/dashboard/profile" className="font-medium">Settings</Link>, then sign in.</span>
                </>
              )}
              {error?.status === 403 && "Dashboard access through the tunnel is turned off."}
              {error?.status === 501 && "The terminal is not available on this operating system."}
            </div>
          )}
        </div>
      </div>
    </section>
  );
}
