"use client";

import { useEffect, useState } from "react";
import { usePathname, useRouter } from "next/navigation";
import WaterMark from "@/shared/components/WaterMark";
import useFarewellStore from "@/store/farewellStore";
import { useNotificationStore } from "@/store/notificationStore";

// The welcome run backwards: the water drains out of the K. After a logout the
// screen slides down off the login page; after a shutdown it stays, because
// there is no page left to show.

const SHOW_MS = 2300; // shortest time on screen
const SHOW_REDUCED_MS = 1000;
const STUCK_MS = 6000; // open the login page the plain way
const LEAVE_MS = 1000; // as long as kz-welcome-down
const STOP_LIMIT_MS = 12000; // still answering after this: it did not stop
const POLL_MS = 600;
const RETURN_POLL_MS = 3000;

const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const showTime = () => (window.matchMedia("(prefers-reduced-motion: reduce)").matches ? SHOW_REDUCED_MS : SHOW_MS);

async function isRunning() {
  try {
    await fetch("/api/health", { cache: "no-store", signal: AbortSignal.timeout(2500) });
    return true; // any answer comes from a running router
  } catch {
    return false;
  }
}

function Screen({ leaving = false, word, bang = false, children }) {
  return (
    <div className={`kz-welcome is-farewell ${leaving ? "is-leaving" : ""}`} role="status">
      <WaterMark className="kz-welcome-mark" />
      <p key={word}>
        <span className="kz-welcome-word"><span>{word}</span></span>
        {bang && <span className="kz-welcome-bang">!</span>}
      </p>
      {children}
    </div>
  );
}

function Logout() {
  const router = useRouter();
  const pathname = usePathname();
  const hide = useFarewellStore((s) => s.hide);
  const [played, setPlayed] = useState(false);
  const leaving = played && pathname.startsWith("/login");

  useEffect(() => {
    let gone = false;
    document.activeElement?.blur();
    (async () => {
      const [ok] = await Promise.all([
        fetch("/api/auth/logout", { method: "POST" }).then((r) => r.ok, () => false),
        wait(showTime()),
      ]);
      if (gone) return;
      if (!ok) {
        hide();
        useNotificationStore.getState().error("Could not log out. Check that the router is running.");
        return;
      }
      router.replace("/login");
      setPlayed(true);
    })();
    return () => { gone = true; };
  }, [router, hide]);

  useEffect(() => {
    if (!played || leaving) return;
    const id = setTimeout(() => window.location.assign("/login"), STUCK_MS);
    return () => clearTimeout(id);
  }, [played, leaving]);

  useEffect(() => {
    if (!leaving) return;
    const id = setTimeout(hide, LEAVE_MS);
    return () => clearTimeout(id);
  }, [leaving, hide]);

  return <Screen word="Goodbye" bang leaving={leaving} />;
}

function Shutdown() {
  const hide = useFarewellStore((s) => s.hide);
  const [stopped, setStopped] = useState(false);

  useEffect(() => {
    let gone = false;
    document.activeElement?.blur();
    const fail = (message) => {
      if (gone) return;
      hide();
      useNotificationStore.getState().error(message);
    };
    (async () => {
      const started = Date.now();
      // No answer at all can mean that it is already down; the check below tells.
      const refused = await fetch("/api/version/shutdown", { method: "POST" }).then((r) => !r.ok, () => false);
      if (refused) return fail("The router refused to shut down.");
      while (await isRunning()) {
        if (gone) return;
        if (Date.now() - started > STOP_LIMIT_MS) return fail("The router is still running.");
        await wait(POLL_MS);
      }
      await wait(Math.max(0, showTime() - (Date.now() - started)));
      if (!gone) setStopped(true);
    })();
    return () => { gone = true; };
  }, [hide]);

  // Started again: open the dashboard afresh.
  useEffect(() => {
    if (!stopped) return;
    const id = setInterval(async () => {
      if (await isRunning()) window.location.reload();
    }, RETURN_POLL_MS);
    return () => clearInterval(id);
  }, [stopped]);

  if (!stopped) return <Screen word="Shutting down" />;
  return (
    <Screen word="Router stopped">
      <small className="kz-farewell-note">You can close this page. It opens again by itself once the router is running.</small>
    </Screen>
  );
}

export default function FarewellScreen() {
  const kind = useFarewellStore((s) => s.kind);
  if (kind === "logout") return <Logout />;
  return kind === "shutdown" ? <Shutdown /> : null;
}
