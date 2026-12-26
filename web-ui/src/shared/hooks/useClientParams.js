"use client";

import { useParams, usePathname } from "next/navigation";
import { useSyncExternalStore } from "react";

// 9FlowGo: dynamic routes are exported once with the placeholder "__" and the
// Go server answers every real id with that page. useParams() would report the
// placeholder, so the real values are read from the address bar.
//
// pattern: the route as written in src/app, e.g. "/dashboard/providers/[id]".

export const ROUTE_PLACEHOLDER = "__";

const noopSubscribe = () => () => {};

function matchPattern(pattern, pathname) {
  const want = pattern.split("/").filter(Boolean);
  const got = pathname.split("/").filter(Boolean);
  if (want.length !== got.length) return null;
  const out = {};
  for (let i = 0; i < want.length; i++) {
    const m = /^\[(.+)\]$/.exec(want[i]);
    if (m) {
      try {
        out[m[1]] = decodeURIComponent(got[i]);
      } catch {
        out[m[1]] = got[i];
      }
    } else if (want[i] !== got[i]) {
      return null;
    }
  }
  return out;
}

export function useClientParams(pattern) {
  const fallback = useParams();
  const routerPath = usePathname();
  const pathname = useSyncExternalStore(
    noopSubscribe,
    () => window.location.pathname,
    () => null,
  );
  if (!pathname) return fallback; // hydration: match the exported page
  // On a client navigation the page renders before the address bar changes, so
  // the router's own path comes first; the address bar covers direct loads.
  for (const path of [routerPath, pathname]) {
    const params = path && matchPattern(pattern, path);
    if (params && !Object.values(params).includes(ROUTE_PLACEHOLDER)) return params;
  }
  return fallback;
}
