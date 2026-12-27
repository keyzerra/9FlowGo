"use client";

import { useEffect, useRef, useState } from "react";
import { usePathname, useRouter } from "next/navigation";
import NewsScreen, { standing } from "@/shared/components/NewsScreen";
import WaterMark from "@/shared/components/WaterMark";
import useWelcomeStore from "@/store/welcomeStore";

const COVER_MS = 350; // the screen is opaque: swap the page behind it
const SHOW_MS = 2300; // shortest time on screen
const SHOW_REDUCED_MS = 1000;
const STUCK_MS = 6000; // load the dashboard the plain way
const LEAVE_MS = 1000; // as long as kz-welcome-down

function Welcome() {
  const router = useRouter();
  const pathname = usePathname();
  const { leaving, news, leave, hide, handOver } = useWelcomeStore();
  const screenRef = useRef(null);
  const [played, setPlayed] = useState(false);
  const done = played && pathname.startsWith("/dashboard");

  useEffect(() => {
    document.activeElement?.blur(); // Enter must not submit the form again
    const reduced = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    const timers = [
      setTimeout(() => router.replace("/dashboard"), COVER_MS),
      setTimeout(() => setPlayed(true), reduced ? SHOW_REDUCED_MS : SHOW_MS),
    ];
    return () => timers.forEach(clearTimeout);
  }, [router]);

  useEffect(() => {
    if (pathname.startsWith("/dashboard")) return;
    const id = setTimeout(() => window.location.assign("/dashboard"), STUCK_MS);
    return () => clearTimeout(id);
  }, [pathname]);

  useEffect(() => {
    if (!done || leaving) return;
    if (news) handOver(standing(screenRef.current)); // the news take over the screen
    else leave();
  }, [done, leaving, news, leave, handOver]);

  useEffect(() => {
    if (!leaving) return;
    const id = setTimeout(hide, LEAVE_MS);
    return () => clearTimeout(id);
  }, [leaving, hide]);

  return (
    <div ref={screenRef} className={`kz-welcome ${leaving ? "is-leaving" : ""}`} role="status">
      <WaterMark className="kz-welcome-mark" />
      <p>
        <span className="kz-welcome-word"><span>Welcome</span></span>
        <span className="kz-welcome-bang">!</span>
      </p>
    </div>
  );
}

export default function WelcomeScreen() {
  const open = useWelcomeStore((s) => s.open);
  const news = useWelcomeStore((s) => s.news);
  if (open) return <Welcome />;
  return news ? <NewsScreen /> : null;
}
