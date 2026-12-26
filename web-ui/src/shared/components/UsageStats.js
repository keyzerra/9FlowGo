"use client";

import { memo, useState, useEffect, useMemo, useCallback, useRef } from "react";
import { useSearchParams, useRouter } from "next/navigation";
import { FREE_PROVIDERS, AI_PROVIDERS } from "@/shared/constants/providers";

// Keep providers without serviceKinds (default LLM) or with "llm" in serviceKinds
function isLLMProvider(id) {
  const p = AI_PROVIDERS[id];
  if (!p?.serviceKinds) return true;
  return p.serviceKinds.includes("llm");
}
import Card from "./Card";
import { Skeleton } from "./Loading";
import RecentRequests from "@/app/(dashboard)/dashboard/usage/components/RecentRequests";
import SegmentedControl from "@/shared/components/SegmentedControl";
import OverviewCardsBase from "@/app/(dashboard)/dashboard/usage/components/OverviewCards";
import UsageTableBase from "@/app/(dashboard)/dashboard/usage/components/UsageTable";
import dynamic from "next/dynamic";
const TOPOLOGY_SKELETON_NODES = [
  { left: "24%", top: "24%" },
  { left: "76%", top: "24%" },
  { left: "24%", top: "76%" },
  { left: "76%", top: "76%" },
];

function TopologySkeleton() {
  return (
    <div className="relative h-[320px] w-full min-w-0 overflow-hidden rounded-[14px] lg-surface lg-pane-flow sm:h-[480px]">
      <Skeleton className="absolute left-1/2 top-1/2 h-14 w-32 -translate-x-1/2 -translate-y-1/2 rounded-[16px]" />
      {TOPOLOGY_SKELETON_NODES.map((pos, i) => (
        <Skeleton
          key={i}
          className="absolute h-11 w-24 -translate-x-1/2 -translate-y-1/2 rounded-[14px] sm:w-28"
          style={{ left: pos.left, top: pos.top }}
        />
      ))}
    </div>
  );
}

function ChartBarsSkeleton({ height = "h-[180px]", bars = 8 }) {
  const heights = [45, 72, 55, 88, 62, 78, 50, 68];
  return (
    <div className={`flex w-full items-end gap-2 px-2 pb-3 ${height}`}>
      {Array.from({ length: bars }, (_, i) => (
        <Skeleton
          key={i}
          className="flex-1 rounded-[6px]"
          style={{ height: `${heights[i % heights.length]}%` }}
        />
      ))}
    </div>
  );
}

function UsageChartSkeleton() {
  return (
    <Card className="flex min-w-0 flex-col gap-3 p-3 sm:p-4">
      <Skeleton className="h-9 w-48 rounded-full" />
      <ChartBarsSkeleton height="h-[220px]" bars={12} />
    </Card>
  );
}

function BreakdownChartSkeleton() {
  return (
    <Card className="flex min-w-0 flex-col gap-3 p-3 sm:p-4">
      <div className="flex items-center justify-between gap-2">
        <Skeleton className="h-4 w-24" />
        <Skeleton className="h-7 w-24 rounded-full" />
      </div>
      <ChartBarsSkeleton height="h-[180px]" bars={7} />
    </Card>
  );
}

function OverviewCardsSkeleton() {
  return (
    <div className="grid min-w-0 grid-cols-1 gap-3 sm:grid-cols-2 md:grid-cols-3 lg:grid-cols-5 sm:gap-4">
      {Array.from({ length: 5 }, (_, i) => (
        <Card key={i} className="flex min-w-0 flex-col items-center gap-2 px-3 py-4 text-center sm:px-4">
          <Skeleton className="h-3 w-24" />
          <Skeleton className="h-6 w-20" />
        </Card>
      ))}
    </div>
  );
}

function RecentRequestsSkeleton() {
  return (
    <Card className="flex min-w-0 flex-col overflow-hidden" padding="sm" style={{ height: 480 }}>
      <div className="shrink-0 border-b border-border px-1 py-2">
        <Skeleton className="h-3 w-28" />
      </div>
      <div className="flex flex-1 flex-col gap-3 p-2">
        {Array.from({ length: 7 }, (_, i) => (
          <div key={i} className="flex items-center gap-2">
            <Skeleton className="size-2 rounded-full" />
            <Skeleton className="h-3 flex-1" />
            <Skeleton className="h-3 w-14" />
            <Skeleton className="h-3 w-10" />
          </div>
        ))}
      </div>
    </Card>
  );
}

function UsageTableSkeleton() {
  return (
    <Card className="overflow-hidden">
      <div className="border-b border-border-subtle px-4 py-3">
        <Skeleton className="h-4 w-44" />
      </div>
      <div className="px-4 py-3">
        {Array.from({ length: 6 }, (_, i) => (
          <div key={i} className="flex items-center gap-3 border-b border-border-subtle py-1.5 last:border-0">
            <Skeleton className="size-6 rounded-full" />
            <Skeleton className="h-3 flex-1" />
            <Skeleton className="h-3 w-20" />
            <Skeleton className="h-3 w-14" />
            <Skeleton className="h-3 w-16" />
          </div>
        ))}
      </div>
    </Card>
  );
}

export function UsageStatsSkeleton() {
  return (
    <div className="flex min-w-0 flex-col gap-6">
      <OverviewCardsSkeleton />
      <div className="grid min-w-0 grid-cols-1 items-stretch gap-4 lg:grid-cols-[minmax(0,2fr)_minmax(280px,1fr)]">
        <TopologySkeleton />
        <RecentRequestsSkeleton />
      </div>
      <UsageChartSkeleton />
      <div className="grid min-w-0 grid-cols-1 gap-4 lg:grid-cols-2">
        <BreakdownChartSkeleton />
        <BreakdownChartSkeleton />
      </div>
      <UsageTableSkeleton />
    </div>
  );
}

export function UsagePageSkeleton() {
  return (
    <div className="flex min-w-0 flex-col gap-6">
      <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
        <Skeleton className="h-9 w-40 rounded-full" />
        <Skeleton className="h-9 w-56 rounded-full" />
      </div>
      <UsageStatsSkeleton />
    </div>
  );
}

// Lazy-load: keeps @xyflow/react and recharts out of the initial bundle
const ProviderTopology = dynamic(() => import("@/app/(dashboard)/dashboard/usage/components/ProviderTopology"), {
  ssr: false,
  loading: () => <TopologySkeleton />,
});
const UsageChart = dynamic(() => import("@/app/(dashboard)/dashboard/usage/components/UsageChart"), {
  ssr: false,
  loading: () => <UsageChartSkeleton />,
});
const ProviderBarChart = dynamic(() => import("@/app/(dashboard)/dashboard/usage/components/ProviderBarChart"), {
  ssr: false,
  loading: () => <BreakdownChartSkeleton />,
});
const TopModelsChart = dynamic(() => import("@/app/(dashboard)/dashboard/usage/components/TopModelsChart"), {
  ssr: false,
  loading: () => <BreakdownChartSkeleton />,
});

const OverviewCards = memo(OverviewCardsBase);
const UsageTable = memo(UsageTableBase);
const MemoProviderTopology = memo(ProviderTopology);
const MemoUsageChart = memo(UsageChart);
const MemoProviderBarChart = memo(ProviderBarChart);
const MemoTopModelsChart = memo(TopModelsChart);

// Long enough for one full pass of light along the cable.
const MIN_ACTIVITY_FLASH_MS = 1400;

// At most one refresh of the totals in this time, however busy the router is.
const TOTALS_REFRESH_MS = 1200;

const PERIODS = [
  { value: "today", label: "Today" },
  { value: "24h", label: "24h" },
  { value: "7d", label: "7D" },
  { value: "30d", label: "30D" },
  { value: "60d", label: "60D" },
  { value: "all", label: "All" },
];

export default function UsageStats({ period: periodProp, setPeriod: setPeriodProp, hidePeriodSelector = false } = {}) {
  const router = useRouter();
  const searchParams = useSearchParams();

  const sortBy = searchParams.get("sortBy") || "";
  const sortOrder = searchParams.get("sortOrder") === "asc" ? "asc" : "desc";

  const [periodStats, setPeriodStats] = useState(null);
  const [liveStats, setLiveStats] = useState(null);
  // Totals fetched again after each request; only the overview cards follow them.
  const [liveTotals, setLiveTotals] = useState(null);
  const [requestTick, setRequestTick] = useState(0);
  const totalsAt = useRef(0);
  const [activeProviders, setActiveProviders] = useState([]);
  // Keep period data stable so live pending/recent updates do not recompute tables and charts.
  const stats = periodStats;
  const [loading, setLoading] = useState(true);
  const [fetching, setFetching] = useState(false);
  const [providers, setProviders] = useState([]);
  const [periodLocal, setPeriodLocal] = useState("today");
  const isInitialLoad = useRef(true);
  const period = periodProp ?? periodLocal;
  const setPeriod = setPeriodProp ?? setPeriodLocal;
  const shownPeriod = useRef(period);

  // Fetch connected providers once, deduplicate by provider type
  // Always include noAuth free providers (e.g. opencode) regardless of connections
  useEffect(() => {
    Promise.all([
      fetch("/api/providers").then((r) => r.ok ? r.json() : null),
      fetch("/api/provider-nodes").then((r) => r.ok ? r.json() : null),
    ])
      .then(([d, nodesData]) => {
        // Build node name lookup for custom providers
        const nodeNameMap = {};
        for (const node of (nodesData?.nodes || [])) {
          nodeNameMap[node.id] = node.name;
        }
        const seen = new Set();
        const unique = (d?.connections || []).filter((c) => {
          if (c.isActive === false) return false;
          if (!isLLMProvider(c.provider)) return false;
          if (AI_PROVIDERS[c.provider]?.hidden) return false;
          if (seen.has(c.provider)) return false;
          seen.add(c.provider);
          return true;
        }).map((c) => ({
          ...c,
          nodeName: nodeNameMap[c.provider] || null,
        }));
        const noAuthProviders = Object.values(FREE_PROVIDERS)
          .filter((p) => p.noAuth && !p.hidden && !seen.has(p.id) && isLLMProvider(p.id))
          .map((p) => ({ provider: p.id, name: p.name }));
        setProviders([...unique, ...noAuthProviders]);
      })
      .catch(() => {});
  }, []);

  // Display names as the server knows them, custom providers included.
  const [providerNames, setProviderNames] = useState({});
  useEffect(() => {
    fetch("/api/usage/providers")
      .then((r) => r.ok ? r.json() : null)
      .then((d) => setProviderNames(Object.fromEntries((d?.providers || []).map((p) => [p.id, p.name]))))
      .catch(() => {});
  }, []);
  const nameOf = useCallback((id) => providerNames[id] || AI_PROVIDERS[id]?.name || id || "Unknown", [providerNames]);

  // Fetch filtered stats via REST when period changes
  useEffect(() => {
    // First load: show full spinner; subsequent: show subtle fetching indicator
    if (isInitialLoad.current) {
      isInitialLoad.current = false;
      setLoading(true);
    } else {
      setFetching(true);
    }

    shownPeriod.current = period;
    fetch(`/api/usage/stats?period=${period}`)
      .then((r) => r.ok ? r.json() : null)
      .then((data) => {
        if (data && shownPeriod.current === period) {
          setPeriodStats({ ...data, forPeriod: period });
          setLiveTotals(null);
        }
      })
      .catch(() => {})
      .finally(() => {
        setLoading(false);
        setFetching(false);
      });
  }, [period]);

  // A finished request moves the totals. Nothing is fetched for a hidden tab.
  useEffect(() => {
    if (!requestTick) return undefined;
    const refresh = () => {
      if (document.hidden) return;
      document.removeEventListener("visibilitychange", refresh);
      totalsAt.current = performance.now();
      fetch(`/api/usage/stats?period=${period}`)
        .then((r) => r.ok ? r.json() : null)
        .then((data) => {
          if (data && shownPeriod.current === period) setLiveTotals({ ...data, forPeriod: period });
        })
        .catch(() => {});
    };
    document.addEventListener("visibilitychange", refresh);
    const wait = Math.max(0, totalsAt.current + TOTALS_REFRESH_MS - performance.now());
    const timer = setTimeout(refresh, wait);
    return () => {
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, [requestTick, period]);

  // Keep live activity independent of slower period requests.
  useEffect(() => {
    const es = new EventSource("/api/usage/stream");
    const visibleUntil = new Map();
    let timer;
    let frameId = 0;
    let queued = null;
    let lastPendingKey = null;
    let lastRecentKey = null;
    let lastErrorProvider = null;

    const applyLive = () => {
      frameId = 0;
      const data = queued;
      queued = null;
      if (!data) return;

      const pendingKey = JSON.stringify(data.pending ?? {});
      const recentKey = JSON.stringify(data.recentRequests ?? []);
      const errorProvider = data.errorProvider ?? "";
      const patch = {};
      if (pendingKey !== lastPendingKey) {
        lastPendingKey = pendingKey;
        patch.pending = data.pending;
      }
      if (recentKey !== lastRecentKey) {
        if (lastRecentKey !== null) setRequestTick((n) => n + 1);
        lastRecentKey = recentKey;
        patch.recentRequests = data.recentRequests;
      }
      if (errorProvider !== lastErrorProvider) {
        lastErrorProvider = errorProvider;
        patch.errorProvider = errorProvider;
      }
      if (Object.keys(patch).length === 0) return;
      setLiveStats((prev) => ({ ...(prev || {}), ...patch }));
    };

    // Let a start and stop delivered in the same paint produce one short flash.
    const showActivity = (active) => {
      clearTimeout(timer);
      const now = performance.now();
      let next = Infinity;
      for (const id of active) {
        if (!visibleUntil.has(id)) visibleUntil.set(id, now + MIN_ACTIVITY_FLASH_MS);
      }
      for (const [id, until] of visibleUntil) {
        if (active.has(id)) continue;
        if (until <= now) visibleUntil.delete(id);
        else next = Math.min(next, until);
      }
      setActiveProviders([...visibleUntil.keys()]);
      if (next < Infinity) timer = setTimeout(() => showActivity(active), next - now);
    };

    es.addEventListener("activity", (event) => {
      try {
        const providers = JSON.parse(event.data);
        if (Array.isArray(providers) && providers.every((id) => typeof id === "string")) {
          showActivity(new Set(providers));
        }
      } catch (err) {
        console.error("[SSE CLIENT] Invalid activity:", err);
      }
    });

    es.onmessage = (e) => {
      try {
        queued = JSON.parse(e.data);
        if (!frameId) frameId = requestAnimationFrame(applyLive);
      } catch (err) {
        console.error("[SSE CLIENT] parse error:", err);
      }
    };

    es.onerror = () => {
      clearTimeout(timer);
      if (frameId) {
        cancelAnimationFrame(frameId);
        frameId = 0;
      }
      queued = null;
      visibleUntil.clear();
      setActiveProviders([]);
      lastPendingKey = "{}";
      lastErrorProvider = "";
      setLiveStats((prev) => ({ ...(prev || {}), pending: {}, errorProvider: "" }));
    };

    return () => {
      clearTimeout(timer);
      if (frameId) cancelAnimationFrame(frameId);
      es.close();
    };
  }, []);

  const setSort = useCallback((field, order) => {
    const params = new URLSearchParams(searchParams.toString());
    params.set("sortBy", field);
    params.set("sortOrder", order);
    router.replace(`?${params.toString()}`, { scroll: false });
  }, [searchParams, router]);

  const livePanel = (
    <div className="grid min-w-0 grid-cols-1 items-stretch gap-4 lg:grid-cols-[minmax(0,2fr)_minmax(280px,1fr)]">
      <MemoProviderTopology
        providers={providers}
        activeProviders={activeProviders}
        errorProvider={liveStats?.errorProvider ?? periodStats?.errorProvider ?? ""}
      />
      <RecentRequests requests={liveStats?.recentRequests ?? periodStats?.recentRequests ?? []} />
    </div>
  );

  if (loading && !stats) {
    return <UsageStatsSkeleton />;
  }

  if (!stats && !loading) {
    return (
      <div className="flex min-w-0 flex-col gap-6">
        <div className="text-text-muted">Failed to load usage statistics.</div>
        {livePanel}
      </div>
    );
  }

  const spinner = (
    <div className="flex items-center justify-center py-12 text-text-muted">
      <span className="material-symbols-outlined text-[32px] animate-spin">progress_activity</span>
    </div>
  );

  return (
    <div className="flex min-w-0 flex-col gap-6">
      {/* Period selector (hidden when controlled by parent) */}
      {!hidePeriodSelector && (
        <div className="flex w-full items-center gap-2 sm:w-auto sm:self-end">
          <div className="grid flex-1 grid-cols-6 items-center gap-1 rounded-full lg-inset p-1 sm:flex sm:flex-none">
            {PERIODS.map((p) => (
              <button
                key={p.value}
                onClick={() => setPeriod(p.value)}
                disabled={fetching}
                className={`rounded-full px-3 py-1 text-sm font-medium transition-colors ${period === p.value ? "bg-primary text-on-primary shadow-sm" : "text-text-muted hover:bg-surface-2 hover:text-text-main"}`}
              >
                {p.label}
              </button>
            ))}
          </div>
          {fetching && (
            <span className="material-symbols-outlined text-[16px] text-text-muted animate-spin">progress_activity</span>
          )}
        </div>
      )}

      {/* Overview cards */}
      {loading ? spinner : <OverviewCards stats={liveTotals ?? stats} period={period} />}

      {/* Provider topology + Recent Requests */}
      {loading && !providers.length ? spinner : livePanel}

      {/* Token / Cost chart - sync period */}
      {loading ? spinner : <MemoUsageChart period={period} />}

      {/* Provider and model breakdown charts */}
      {!loading && (stats.byProvider || stats.byModel) && (
        <div className="grid min-w-0 grid-cols-1 gap-4 lg:grid-cols-2">
          <MemoProviderBarChart byProvider={stats.byProvider} nameOf={nameOf} />
          <MemoTopModelsChart byModel={stats.byModel} nameOf={nameOf} />
        </div>
      )}

      {loading ? spinner : (
        <UsageTable
          stats={stats}
          pending={liveStats?.pending || stats.pending}
          nameOf={nameOf}
          sortBy={sortBy}
          sortOrder={sortOrder}
          onSort={setSort}
        />
      )}
    </div>
  );
}
