"use client";

import { useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { usePathname } from "next/navigation";
import Link from "next/link";
import PropTypes from "prop-types";
import ProviderIcon from "@/shared/components/ProviderIcon";
import HeaderMenu from "@/shared/components/HeaderMenu";
import HeaderLanguage from "@/shared/components/HeaderLanguage";
import ThemeToggle from "@/shared/components/ThemeToggle";
import DonateModal from "@/shared/components/DonateModal";
import { useHeaderSearchStore } from "@/store/headerSearchStore";
import { useHeaderFilterStore } from "@/store/headerFilterStore";
import { useHeaderTitleStore } from "@/store/headerTitleStore";
import { MEDIA_PROVIDER_KINDS, AI_PROVIDERS } from "@/shared/constants/providers";
import { CLI_TOOLS } from "@/shared/constants/cliTools";
import { getProviderIconSrc } from "@/shared/utils/providerIcon";
import { translate } from "@/i18n/runtime";

const noopSubscribe = () => () => {};

// 9FlowGo: pages with an id in the address are exported once with "__" in its
// place. The first render has to match that page (see useClientParams).
const exportedPath = (path) =>
  path?.replace(/(\/providers\/|\/media-providers\/[^/]+\/)(?!new\/?$)[^/]+(\/?)$/, "$1__$2");

// named: what the page itself registered (headerTitleStore), if anything.
const getPageInfo = (rawPath, named) => {
  if (!rawPath) return { title: "", description: "", breadcrumbs: [] };
  // The static export uses trailing slashes; match without them.
  const pathname = rawPath.replace(/\/+$/, "");

  // Media provider detail: /dashboard/media-providers/[kind]/[id]
  const mediaDetailMatch = pathname.match(/\/media-providers\/([^/]+)\/([^/]+)$/);
  if (mediaDetailMatch) {
    const kindId = mediaDetailMatch[1];
    const providerId = mediaDetailMatch[2];
    // Not a provider: it has no icon, and no list page above it.
    if (kindId === "combo") return { title: "Media Combo", description: "", icon: "layers", breadcrumbs: [] };
    const kindConfig = MEDIA_PROVIDER_KINDS.find((k) => k.id === kindId);
    const provider = AI_PROVIDERS[providerId];
    return {
      title: provider?.name || providerId,
      description: "",
      breadcrumbs: [
        { label: "Media Providers", href: `/dashboard/media-providers/${kindId}` },
        { label: kindConfig?.label || kindId, href: `/dashboard/media-providers/${kindId}` },
        { label: provider?.name || providerId, image: getProviderIconSrc(providerId) },
      ],
    };
  }

  // Media provider kind: /dashboard/media-providers/[kind]
  const mediaKindMatch = pathname.match(/\/media-providers\/([^/]+)$/);
  if (mediaKindMatch) {
    const kindId = mediaKindMatch[1];
    const kindConfig = kindId === "web"
      ? { label: "Web Fetch & Search", icon: "travel_explore" } // one page for both kinds, as in the sidebar
      : MEDIA_PROVIDER_KINDS.find((k) => k.id === kindId);
    return {
      title: kindConfig?.label || kindId,
      description: `Manage your ${kindConfig?.label || kindId} providers`,
      icon: kindConfig?.icon || "perm_media",
      breadcrumbs: [],
    };
  }

  // Provider detail page: /dashboard/providers/[id]
  const providerMatch = pathname.match(/\/providers\/([^/]+)$/);
  if (providerMatch) {
    const providerId = providerMatch[1];
    const known = AI_PROVIDERS[providerId];
    const providerInfo = named?.id === providerId ? named
      : known && { name: known.name, image: getProviderIconSrc(known.id) };
    if (providerInfo) {
      return {
        title: providerInfo.name,
        description: "",
        breadcrumbs: [
          { label: "Providers", href: "/dashboard/providers" },
          {
            label: providerInfo.name,
            image: providerInfo.image,
          },
        ],
      };
    }
  }

  if (pathname.includes("/providers") && !pathname.includes("/media-providers"))
    return {
      title: "Providers",
      description: "Manage your AI provider connections",
      icon: "dns",
      breadcrumbs: [],
    };
  if (pathname.includes("/combos"))
    return {
      title: "Combos",
      description: "Group models under one name, then pick a strategy per combo",
      icon: "layers",
      breadcrumbs: [],
    };
  if (pathname.includes("/usage"))
    return {
      title: "Usage & Analytics",
      description:
        "Monitor your API usage, token consumption, and request logs",
      icon: "bar_chart",
      breadcrumbs: [],
    };
  if (pathname.includes("/auth-files"))
    return {
      title: "Auth Files",
      description: "Map provider credentials stored in the local database",
      icon: "vpn_key",
      breadcrumbs: [],
    };
  if (pathname.includes("/quota"))
    return {
      title: "Quota Tracker",
      description: "Track and manage your API quota limits",
      icon: "data_usage",
      breadcrumbs: [],
    };
  if (pathname.includes("/mitm"))
    return {
      title: "MITM Proxy",
      description: "Intercept CLI tool traffic and route through 9FlowGo",
      icon: "security",
      back: { label: "Back to CLI Tools", href: "/dashboard/cli-tools" },
      breadcrumbs: [],
    };
  if (pathname.includes("/token-saver"))
    return {
      title: "Token Saver",
      description: "Compress prompts and outputs to save tokens",
      icon: "savings",
      breadcrumbs: [],
    };
  // One tool: its own logo, name and description, and the way back.
  const tool = CLI_TOOLS[pathname.match(/\/cli-tools\/([^/]+)$/)?.[1]];
  if (tool)
    return {
      title: tool.name,
      isName: true,
      description: tool.description,
      image: tool.image,
      icon: tool.icon || "terminal",
      back: { label: "Back to CLI Tools", href: "/dashboard/cli-tools" },
      breadcrumbs: [],
    };
  if (pathname.includes("/cli-tools"))
    return {
      title: "CLI Tools",
      description: "Configure CLI tools",
      icon: "terminal",
      breadcrumbs: [],
    };
  if (pathname.includes("/proxy-pools"))
    return {
      title: "Proxy Pools",
      description: "Manage your proxy pool configurations",
      icon: "lan",
      breadcrumbs: [],
    };
  if (pathname.includes("/skills"))
    return {
      title: "Agent Skills",
      description: "Copy a link and paste to your AI to use 9FlowGo — no install needed",
      icon: "extension",
      breadcrumbs: [],
    };
  if (pathname.includes("/endpoint"))
    return {
      title: "Endpoint",
      description: "API endpoint configuration",
      icon: "api",
      breadcrumbs: [],
    };
  if (pathname.includes("/settings/pricing"))
    return {
      title: "Pricing",
      description: "Configure pricing rates for cost tracking",
      icon: "payments",
      breadcrumbs: [],
    };
  if (pathname.includes("/profile"))
    return {
      title: "Settings",
      description: "Manage your preferences",
      icon: "settings",
      breadcrumbs: [],
    };
  if (pathname.includes("/translator"))
    return {
      title: "Translator",
      description: "Debug translation flow between formats",
      icon: "translate",
      breadcrumbs: [],
    };
  if (pathname.includes("/prompt-injection"))
    return {
      title: "Prompt Injection",
      description: "Add your own instructions to one model or to all of them",
      icon: "vaccines",
      breadcrumbs: [],
    };
  if (pathname.includes("/playground"))
    return {
      title: "Playground",
      description: "Try any model with your own settings",
      icon: "science",
      breadcrumbs: [],
    };
  if (pathname.includes("/arena"))
    return {
      title: "Battle Model Arena",
      description: "Compare two models on the same prompt and rank them",
      icon: "swords",
      breadcrumbs: [],
    };
  if (pathname.includes("/terminal"))
    return {
      title: "Terminal",
      description: "Run commands on the machine running the router",
      icon: "code",
      breadcrumbs: [],
    };
  if (pathname.includes("/basic-chat"))
    return {
      title: "Basic Chat",
      description: "Chat with any model from your connected providers",
      icon: "chat",
      breadcrumbs: [],
    };
  if (pathname.includes("/pxpipe"))
    return {
      title: "PXPIPE",
      description: "Requests sent as images to save tokens",
      icon: "image",
      breadcrumbs: [],
    };
  if (pathname.includes("/console-log"))
    return {
      title: "Console Log",
      description: "Live server console output",
      icon: "monitor",
      breadcrumbs: [],
    };
  if (pathname === "/dashboard")
    return {
      title: "Endpoint",
      description: "API endpoint configuration",
      icon: "api",
      breadcrumbs: [],
    };
  return { title: "", description: "", breadcrumbs: [] };
};

export default function Header({ onMenuClick, showMenuButton = true }) {
  const livePath = usePathname();
  const hydrated = useSyncExternalStore(noopSubscribe, () => true, () => false);
  const pathname = hydrated ? livePath : exportedPath(livePath);
  const [displayName, setDisplayName] = useState("");
  const [loginMethod, setLoginMethod] = useState("");
  const [donateOpen, setDonateOpen] = useState(false);
  const [finding, setFinding] = useState(false); // phones: search and filter unfold under the title
  const hasSearch = useHeaderSearchStore((s) => s.visible);
  const hasFilter = useHeaderFilterStore((s) => s.visible);
  const query = useHeaderSearchStore((s) => s.query);
  const canFind = hasSearch || hasFilter;
  const named = useHeaderTitleStore((s) => s.page);

  // Memoize page info to prevent unnecessary recalculations
  const pageInfo = useMemo(() => getPageInfo(pathname, named), [pathname, named]);
  const { title, isName, description, icon, back, breadcrumbs } = pageInfo;
  const current = breadcrumbs[breadcrumbs.length - 1];
  const logo = pageInfo.image || current?.image;
  const trail = breadcrumbs.slice(0, -1);

  useEffect(() => {
    let cancelled = false;

    async function loadAuthStatus() {
      try {
        const res = await fetch("/api/auth/status", { cache: "no-store" });
        if (!res.ok) return;
        const data = await res.json();
        if (!cancelled) {
          setDisplayName(data?.displayName || data?.samlName || data?.samlEmail || data?.oidcName || data?.oidcEmail || "");
          setLoginMethod(data?.loginMethod || "");
        }
      } catch {
        if (!cancelled) {
          setDisplayName("");
          setLoginMethod("");
        }
      }
    }

    loadAuthStatus();
    return () => {
      cancelled = true;
    };
  }, []);

  return (
    <header className="kz-header-wrap">
      <div className={`kz-header lg-surface ${finding && canFind ? "is-finding" : ""} ${back ? "has-back" : ""}`}>
        {showMenuButton && (
          <button type="button" onClick={onMenuClick} className="kz-icon-btn kz-header-menu" aria-label="Open navigation">
            <span className="material-symbols-outlined text-[20px]" aria-hidden="true">menu</span>
          </button>
        )}

        {back && (
          <Link href={back.href} className="kz-icon-btn kz-header-back" aria-label={back.label} title={back.label}>
            <span className="material-symbols-outlined text-[20px]" aria-hidden="true">arrow_back</span>
          </Link>
        )}

        <div className="kz-header-title">
          {logo ? (
            <span className="kz-icon-tile kz-header-icon is-logo">
              <ProviderIcon
                key={logo}
                src={logo}
                alt=""
                size={back ? 30 : 24}
                className={`${back ? "size-[30px] rounded-[7px]" : "size-6 rounded"} object-contain`}
                fallbackText={title.slice(0, 2).toUpperCase()}
              />
            </span>
          ) : icon ? (
            <span className="kz-icon-tile kz-header-icon" aria-hidden="true">
              <span className="material-symbols-outlined">{icon}</span>
            </span>
          ) : null}
          <div className="min-w-0">
            {trail.length > 0 && (
              <nav aria-label="Breadcrumb" className="kz-header-trail">
                {trail.map((crumb) => (
                  <span key={crumb.label}>
                    <Link href={crumb.href}>{translate(crumb.label)}</Link>
                    <span aria-hidden="true">/</span>
                  </span>
                ))}
              </nav>
            )}
            {title && (isName ? <h1 translate="no" data-i18n-skip="true">{title}</h1> : <h1>{translate(title)}</h1>)}
            {trail.length === 0 && description && <p>{translate(description)}</p>}
          </div>
        </div>

        <div className="kz-header-tools">
          <HeaderFilter />
          <HeaderSearch />
          {displayName && (loginMethod === "OIDC" || loginMethod === "SAML") && (
            <span className="kz-header-user" title={`${displayName} (${loginMethod})`}>
              <span aria-hidden="true" className="material-symbols-outlined text-[16px]">person</span>
              <span className="truncate">{displayName}</span>
            </span>
          )}
          <div className="kz-header-actions">
            {canFind && (
              <button
                type="button"
                className="kz-icon-btn kz-header-find"
                aria-label={finding ? "Close search" : "Search"}
                aria-expanded={finding}
                onClick={(e) => {
                  setFinding(!finding);
                  const bar = e.currentTarget.closest(".kz-header");
                  if (!finding) requestAnimationFrame(() => bar.querySelector(".kz-header-search input")?.focus());
                }}
              >
                <span aria-hidden="true" className="material-symbols-outlined text-[20px]">{finding ? "close" : "search"}</span>
                {!finding && query && <i aria-hidden="true" />}
              </button>
            )}
            <button type="button" onClick={() => setDonateOpen(true)} className="kz-icon-btn kz-header-donate" aria-label="Donate" title="Donate">
              <span aria-hidden="true" className="material-symbols-outlined text-[18px]">volunteer_activism</span>
            </button>
            <ThemeToggle />
            <HeaderLanguage />
            <HeaderMenu />
          </div>
        </div>
      </div>
      <DonateModal isOpen={donateOpen} onClose={() => setDonateOpen(false)} />
    </header>
  );
}

function HeaderFilter() {
  const visible = useHeaderFilterStore((s) => s.visible);
  const options = useHeaderFilterStore((s) => s.options);
  const value = useHeaderFilterStore((s) => s.value);
  const setValue = useHeaderFilterStore((s) => s.setValue);

  if (!visible) return null;

  return (
    <div className="kz-header-filter">
      <select
        value={value}
        onChange={(e) => setValue(e.target.value)}
        aria-label="Filter"
        className="w-full h-9 pl-3 rounded-[10px] lg-inset appearance-none text-sm text-text-main cursor-pointer focus:outline-none focus:ring-2 focus:ring-brand-500/25 focus:border-brand-500/40 transition-all"
      >
        {options.map((option) => (
          <option key={option.value} value={option.value}>
            {option.label}
          </option>
        ))}
      </select>
    </div>
  );
}

// An icon that opens into the field when clicked, and closes again once it is
// left empty. On phones the header's own search button unfolds it instead.
function HeaderSearch() {
  const visible = useHeaderSearchStore((s) => s.visible);
  const query = useHeaderSearchStore((s) => s.query);
  const placeholder = useHeaderSearchStore((s) => s.placeholder);
  const setQuery = useHeaderSearchStore((s) => s.setQuery);
  const [open, setOpen] = useState(false);
  const inputRef = useRef(null);

  useEffect(() => { if (open) inputRef.current?.focus(); }, [open]);

  if (!visible) return null;

  const shown = open || !!query;
  const stay = (e) => e.preventDefault(); // a click on a button keeps the cursor in the field

  return (
    <div className={`kz-header-search ${shown ? "is-open" : ""}`} role="search">
      <button
        type="button"
        onMouseDown={stay}
        onClick={() => { if (shown && !query) setOpen(false); else if (shown) inputRef.current?.focus(); else setOpen(true); }}
        aria-label="Search"
        aria-expanded={shown}
        title={shown ? undefined : placeholder}
      >
        <span className="material-symbols-outlined" aria-hidden="true">search</span>
      </button>
      <input
        ref={inputRef}
        type="text"
        value={query}
        onChange={(e) => setQuery(e.target.value)}
        onBlur={() => setOpen(false)}
        onKeyDown={(e) => { if (e.key === "Escape") { setQuery(""); setOpen(false); e.currentTarget.blur(); } }}
        placeholder={placeholder}
        aria-label={placeholder || "Search"}
        autoComplete="off"
        spellCheck={false}
      />
      {query && (
        <button type="button" onMouseDown={stay} onClick={() => { setQuery(""); setOpen(true); inputRef.current?.focus(); }} aria-label="Clear search">
          <span className="material-symbols-outlined" aria-hidden="true">close</span>
        </button>
      )}
    </div>
  );
}

Header.propTypes = {
  onMenuClick: PropTypes.func,
  showMenuButton: PropTypes.bool,
};
