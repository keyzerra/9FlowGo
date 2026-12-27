"use client";

import { Fragment, useId, useRef, useState, useEffect } from "react";
import PropTypes from "prop-types";
import Link from "next/link";
import { usePathname } from "next/navigation";
import { cn } from "@/shared/utils/cn";
import { APP_CONFIG } from "@/shared/constants/config";
import WaterMark from "@/shared/components/WaterMark";
import { MEDIA_PROVIDER_KINDS } from "@/shared/constants/providers";
import useSettingsStore from "@/store/settingsStore";
import useSidebarStore from "@/store/sidebarStore";
import UpdatePanel from "./UpdatePanel";

// const VISIBLE_MEDIA_KINDS = ["embedding", "image", "imageToText", "tts", "stt", "webSearch", "webFetch", "video", "music"];
const VISIBLE_MEDIA_KINDS = ["embedding", "image", "video", "tts", "stt", "systemone"];
// Combined entry: webSearch + webFetch share one page at /dashboard/media-providers/web
const COMBINED_WEB_ITEM = { id: "web", label: "Web Fetch & Search", icon: "travel_explore", href: "/dashboard/media-providers/web" };

// The menu by purpose: what requests go through, what changes them, what shows
// them, and what to use the models with.
const MEDIA = "media"; // the entry that unfolds
const TRANSLATOR = "/dashboard/translator"; // only when switched on
const GROUPS = [
  {
    label: "Connect",
    items: [
      { href: "/dashboard/endpoint", label: "Endpoint & Key", icon: "api" },
      { href: "/dashboard/providers", label: "Providers", icon: "dns" },
      MEDIA,
      { href: "/dashboard/combos", label: "Combo & Vision Adapter", icon: "layers" },
      { href: "/dashboard/proxy-pools", label: "Proxy Pools", icon: "lan" },
    ],
  },
  {
    label: "Optimize",
    items: [
      { href: "/dashboard/token-saver", label: "Token Saver", icon: "savings" },
      { href: "/dashboard/prompt-injection", label: "Prompt Injection", icon: "vaccines" }, // 9FlowGo only
    ],
  },
  {
    label: "Monitor",
    items: [
      { href: "/dashboard/usage", label: "Usage", icon: "bar_chart" },
      { href: "/dashboard/quota", label: "Quota Tracker", icon: "data_usage" },
      { href: "/dashboard/console-log", label: "Console Log", icon: "terminal" },
      { href: TRANSLATOR, label: "Translator", icon: "translate" },
    ],
  },
  {
    label: "Tools",
    items: [
      { href: "/dashboard/playground", label: "Playground", icon: "science" }, // 9FlowGo only
      { href: "/dashboard/arena", label: "Battle Model Arena", icon: "swords" }, // 9FlowGo only
      { href: "/dashboard/cli-tools", label: "CLI Tools", icon: "terminal" },
      { href: "/dashboard/terminal", label: "Terminal", icon: "code" }, // 9FlowGo only
      { href: "/dashboard/skills", label: "Skills", icon: "extension" },
    ],
  },
];

export default function Sidebar({ onClose }) {
  const pathname = usePathname();
  const mediaId = useId(); // the desktop and mobile sidebars are both mounted
  const [mediaOpen, setMediaOpen] = useState(false);
  const { rail: collapsed, setRail, init: initRail } = useSidebarStore();
  const rail = collapsed && !onClose; // the mobile drawer is never collapsed
  const [updateInfo, setUpdateInfo] = useState(null);
  const [isUpdating, setIsUpdating] = useState(false);
  const [enableTranslator, setEnableTranslator] = useState(false);

  useEffect(() => {
    useSettingsStore.getState().fetchSettings().then((data) => {
      if (data?.enableTranslator) setEnableTranslator(true);
    });
  }, []);

  useEffect(() => { initRail(); }, [initRail]);

  // A page low in the menu is brought into view on short screens.
  const navRef = useRef(null);
  useEffect(() => {
    navRef.current?.querySelector('[aria-current="page"]')?.scrollIntoView({ block: "nearest" });
  }, [pathname]);

  // A collapsed sidebar has no room for the submenu: open up to show it.
  const toggleMedia = () => {
    if (rail) setRail(false);
    setMediaOpen(rail || !mediaOpen);
  };

  const toggleRail = () => {
    if (!rail) setMediaOpen(false);
    setRail(!rail);
  };

  // Look for a new version in the background after initial render
  useEffect(() => {
    const timer = setTimeout(() => {
      fetch("/api/version")
        .then(res => res.json())
        .then(data => { if (data.hasUpdate) setUpdateInfo(data); })
        .catch(() => {});
    }, 2500);
    return () => clearTimeout(timer);
  }, []);

  const isActive = (href) => {
    if (href === "/dashboard/endpoint") {
      return pathname === "/dashboard" || pathname.startsWith("/dashboard/endpoint");
    }
    return pathname.startsWith(href);
  };

  const mediaMenu = (
    <>
      <button
        type="button"
        aria-expanded={mediaOpen}
        aria-controls={mediaId}
        onClick={toggleMedia}
        title={rail ? "Media Providers" : undefined}
        className={cn(
          "kz-nav-item lg-nav-item w-full",
          pathname.startsWith("/dashboard/media-providers") && "lg-nav-active"
        )}
      >
        <span className="material-symbols-outlined" aria-hidden="true">perm_media</span>
        <span className="flex-1 text-left">Media Providers</span>
        <span
          className="material-symbols-outlined kz-nav-caret transition-transform duration-300"
          aria-hidden="true"
          style={{ transform: mediaOpen ? "rotate(180deg)" : "rotate(0deg)" }}
        >
          expand_more
        </span>
      </button>
      <div id={mediaId} className={cn("kz-subnav-fold", mediaOpen && "is-open")}>
        <div className="kz-subnav">
          {MEDIA_PROVIDER_KINDS.filter((k) => VISIBLE_MEDIA_KINDS.includes(k.id)).map((kind) => (
            <SidebarLink
              key={kind.id}
              sub
              item={{ href: `/dashboard/media-providers/${kind.id}`, label: kind.label, icon: kind.icon }}
              active={pathname.startsWith(`/dashboard/media-providers/${kind.id}`)}
              onClick={onClose}
            />
          ))}
          <SidebarLink
            sub
            item={COMBINED_WEB_ITEM}
            active={pathname.startsWith(COMBINED_WEB_ITEM.href)}
            onClick={onClose}
          />
        </div>
      </div>
    </>
  );

  // Note: legacy updater poll removed. New flow: copy install cmd + shutdown server,
  // user runs the command manually in another terminal.


  return (
    <>
      <aside aria-label="Sidebar" className="kz-sidebar flex w-72 flex-col lg-glass-strong lg-pane rounded-[28px] overflow-hidden transition-colors duration-300 h-full">
        {/* Brand */}
        <div className="kz-sidebar-head">
          <Link href="/dashboard" className="kz-sidebar-brand flex items-center gap-3 min-w-0">
            <WaterMark small className="h-8 w-auto shrink-0 text-text-main" />
            <div className="flex min-w-0 flex-col gap-0.5">
              <span className="truncate text-[15px] font-medium leading-tight tracking-[-0.01em] text-text-main">
                {APP_CONFIG.name}
              </span>
              <span className="kz-chip w-fit">v{APP_CONFIG.version}</span>
            </div>
          </Link>
          {updateInfo && (
            <div className="kz-sidebar-update-in">
              <div>
                <button type="button" className="kz-sidebar-update" onClick={() => setIsUpdating(true)} title={rail ? `New version ${updateInfo.latestVersion}` : undefined}>
                  <span className="kz-sidebar-update-icon" aria-hidden="true">
                    <span className="material-symbols-outlined kz-sidebar-update-arrow">upgrade</span>
                  </span>
                  <span className="kz-sidebar-update-text">
                    <b>Update available</b>
                    <span data-i18n-skip="true">{updateInfo.currentVersion.replace(/^v/, "")} → {updateInfo.latestVersion.replace(/^v/, "")}</span>
                  </span>
                  <span className="material-symbols-outlined kz-sidebar-update-go" aria-hidden="true">chevron_right</span>
                </button>
              </div>
            </div>
          )}
        </div>

        {/* Navigation */}
        <nav ref={navRef} aria-label="Main navigation" className="kz-sidebar-nav flex-1 overflow-y-auto custom-scrollbar">
          {GROUPS.map((group) => (
            <Fragment key={group.label}>
              <p className="kz-sidebar-label">{group.label}</p>
              {group.items.map((item) => {
                if (item === MEDIA) return <Fragment key={MEDIA}>{mediaMenu}</Fragment>;
                if (item.href === TRANSLATOR && !enableTranslator) return null;
                return <SidebarLink key={item.href} item={item} active={isActive(item.href)} onClick={onClose} rail={rail} />;
              })}
            </Fragment>
          ))}
        </nav>

        {/* Pinned footer */}
        <div className="kz-sidebar-foot">
          <SidebarLink
            item={{ href: "/dashboard/profile", label: "Settings", icon: "settings" }}
            active={isActive("/dashboard/profile")}
            onClick={onClose}
            rail={rail}
          />
          {!onClose && (
            <button
              type="button"
              onClick={toggleRail}
              aria-expanded={!rail}
              aria-label={rail ? "Expand sidebar" : "Collapse sidebar"}
              title={rail ? "Expand sidebar" : undefined}
              className="kz-nav-item lg-nav-item w-full"
            >
              {/* drawn here: the icon font is cut down to the icons 9router uses */}
              <span className="material-symbols-outlined" aria-hidden="true">
                <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" className="kz-rail-icon">
                  <rect x="2.5" y="3.5" width="15" height="13" rx="2" />
                  <path d="M7.5 3.5v13" />
                  <path className="kz-rail-arrow" d="M13.5 7.75 11.25 10l2.25 2.25" />
                </svg>
              </span>
              <span className="flex-1 text-left">Collapse sidebar</span>
            </button>
          )}
        </div>
      </aside>


      {isUpdating && <UpdatePanel info={updateInfo} onClose={() => setIsUpdating(false)} />}
    </>
  );
}

Sidebar.propTypes = {
  onClose: PropTypes.func,
};

// One sidebar row: icon, label and an optional badge. External links open in
// a new tab and carry an arrow instead of an active state.
function SidebarLink({ item, active = false, onClick, sub = false, external = false, badge, rail = false }) {
  const content = (
    <>
      <span className={cn("material-symbols-outlined", active && "fill-1")} aria-hidden="true">{item.icon}</span>
      <span className="min-w-0 flex-1 truncate">{item.label}</span>
      {badge && <span className="kz-chip kz-chip-accent">{badge}</span>}
      {external && <span className="material-symbols-outlined kz-nav-caret" aria-hidden="true">open_in_new</span>}
    </>
  );
  const className = cn("kz-nav-item lg-nav-item", sub && "kz-nav-sub", active && "lg-nav-active");
  if (external) {
    return (
      <a href={item.href} target="_blank" rel="noreferrer" onClick={onClick} className={className}>
        {content}
      </a>
    );
  }
  return (
    <Link href={item.href} title={rail ? item.label : undefined} aria-current={active ? "page" : undefined} onClick={onClick} className={className}>
      {content}
    </Link>
  );
}
