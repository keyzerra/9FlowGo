"use client";

import { useState, useEffect } from "react";
import PropTypes from "prop-types";
import { CardSkeleton, Button, Modal } from "@/shared/components";
import SegmentedControl from "@/shared/components/SegmentedControl";
import {
  FREE_PROVIDERS,
  FREE_TIER_PROVIDERS,
  OAUTH_PROVIDERS,
  APIKEY_PROVIDERS,
  WEB_COOKIE_PROVIDERS,
} from "@/shared/constants/providers";
import { getErrorCode, getRelativeTime } from "@/shared/utils";
import { useNotificationStore } from "@/store/notificationStore";
import { useHeaderSearchStore } from "@/store/headerSearchStore";
import { useHeaderFilterStore } from "@/store/headerFilterStore";
import AddCompatibleModal from "./components/AddCompatibleModal";
import { ProviderCard, ProviderTile } from "./components/ProviderCards";
import { STATUS_FILTER_OPTIONS, matchesStatusFilter, sortProviderCards } from "./utils";

function getConnectionErrorTag(connection) {
  if (!connection) return null;

  const explicitType = connection.lastErrorType;
  if (explicitType === "runtime_error") return "RUNTIME";
  if (
    explicitType === "upstream_auth_error" ||
    explicitType === "auth_missing" ||
    explicitType === "token_refresh_failed" ||
    explicitType === "token_expired"
  )
    return "AUTH";
  if (explicitType === "upstream_rate_limited") return "429";
  if (explicitType === "upstream_unavailable") return "5XX";
  if (explicitType === "network_error") return "NET";

  const numericCode = Number(connection.errorCode);
  if (Number.isFinite(numericCode) && numericCode >= 400)
    return String(numericCode);

  const fromMessage = getErrorCode(connection.lastError);
  if (fromMessage === "401" || fromMessage === "403") return "AUTH";
  if (fromMessage && fromMessage !== "ERR") return fromMessage;

  const msg = (connection.lastError || "").toLowerCase();
  if (
    msg.includes("runtime") ||
    msg.includes("not runnable") ||
    msg.includes("not installed")
  )
    return "RUNTIME";
  if (
    msg.includes("invalid api key") ||
    msg.includes("token invalid") ||
    msg.includes("revoked") ||
    msg.includes("unauthorized")
  )
    return "AUTH";

  return "ERR";
}

const APIKEY_INITIAL_VISIBLE = 20;

// One row of tabs steers the page: which providers show, and what "Test All" tests.
const TABS = [
  { value: "all", label: "All" },
  { value: "oauth", label: "OAuth" },
  { value: "free", label: "Free" },
  { value: "apikey", label: "API Key" },
  { value: "compatible", label: "Custom" },
];
const GROUPS = {
  oauth: { title: "OAuth", hint: "Sign in with an account you already have" },
  free: { title: "Free", hint: "Free to use, or with a free tier" },
  apikey: { title: "API Key", hint: "Paste a key from the provider" },
};

export default function ProvidersPage() {
  const [connections, setConnections] = useState([]);
  const [providerNodes, setProviderNodes] = useState([]);
  const [loading, setLoading] = useState(true);
  const [tab, setTab] = useState("all");
  const [showAllApikey, setShowAllApikey] = useState(false);
  const [showAddCompatibleModal, setShowAddCompatibleModal] = useState(false);
  const [showAddAnthropicCompatibleModal, setShowAddAnthropicCompatibleModal] =
    useState(false);
  const [testingMode, setTestingMode] = useState(null);
  const [testResults, setTestResults] = useState(null);
  const statusFilter = useHeaderFilterStore((s) => s.value);
  const registerFilter = useHeaderFilterStore((s) => s.register);
  const unregisterFilter = useHeaderFilterStore((s) => s.unregister);
  const notify = useNotificationStore();
  const searchQuery = useHeaderSearchStore((s) => s.query);
  const registerSearch = useHeaderSearchStore((s) => s.register);
  const unregisterSearch = useHeaderSearchStore((s) => s.unregister);

  useEffect(() => {
    registerSearch("Search providers...");
    return () => unregisterSearch();
  }, [registerSearch, unregisterSearch]);

  useEffect(() => {
    registerFilter(STATUS_FILTER_OPTIONS, "all");
    return () => unregisterFilter();
  }, [registerFilter, unregisterFilter]);

  const matchSearch = (name) => {
    if (!searchQuery.trim()) return true;
    if (!name) return false;
    return name.toLowerCase().includes(searchQuery.trim().toLowerCase());
  };

  useEffect(() => {
    const fetchData = async () => {
      try {
        const [connectionsRes, nodesRes] = await Promise.all([
          fetch("/api/providers"),
          fetch("/api/provider-nodes"),
        ]);
        const connectionsData = await connectionsRes.json();
        const nodesData = await nodesRes.json();
        if (connectionsRes.ok)
          setConnections(connectionsData.connections || []);
        if (nodesRes.ok) setProviderNodes(nodesData.nodes || []);
      } catch (error) {
        console.log("Error fetching data:", error);
      } finally {
        setLoading(false);
      }
    };
    fetchData();
  }, []);

  const getProviderStats = (providerId, authType) => {
    const authTypes = Array.isArray(authType) ? authType : [authType];
    const providerConnections = connections.filter(
      (c) => c.provider === providerId && authTypes.includes(c.authType),
    );

    const getEffectiveStatus = (conn) => {
      const isCooldown = Object.entries(conn).some(
        ([k, v]) =>
          k.startsWith("modelLock_") && v && new Date(v).getTime() > Date.now(),
      );
      return conn.testStatus === "unavailable" && !isCooldown
        ? "active"
        : conn.testStatus;
    };

    const connectedAccounts = providerConnections.filter((c) => {
      const status = getEffectiveStatus(c);
      return status === "active" || status === "success";
    });
    const connected = connectedAccounts.length;
    const hasActiveConnection = connectedAccounts.some((c) => c.isActive !== false);

    const errorConns = providerConnections.filter((c) => {
      const status = getEffectiveStatus(c);
      return (
        status === "error" || status === "expired" || status === "unavailable"
      );
    });

    const error = errorConns.length;
    const total = providerConnections.length;
    const allDisabled =
      total > 0 && providerConnections.every((c) => c.isActive === false);

    // One state per account, for the pips on the card.
    const accounts = providerConnections.map((c) => {
      if (c.isActive === false) return "off";
      if (errorConns.includes(c)) return "bad";
      return connectedAccounts.includes(c) ? "ok" : "idle";
    });

    const latestError = [...errorConns].sort(
      (a, b) => new Date(b.lastErrorAt || 0) - new Date(a.lastErrorAt || 0),
    )[0];
    const errorCode = latestError ? getConnectionErrorTag(latestError) : null;
    const errorTime = latestError?.lastErrorAt
      ? getRelativeTime(latestError.lastErrorAt)
      : null;

    return { connected, hasActiveConnection, error, total, errorCode, errorTime, allDisabled, accounts };
  };

  const matchStatus = (stats, isNoAuth) =>
    matchesStatusFilter(statusFilter, stats, isNoAuth);

  // Toggle all connections for a provider on/off. authType may be a single
  // string or an array (kiro counts oauth + api_key/apikey together).
  const handleToggleProvider = async (providerId, authType, newActive) => {
    const authTypes = Array.isArray(authType) ? authType : [authType];
    const matches = (c) =>
      c.provider === providerId && authTypes.includes(c.authType);
    const providerConns = connections.filter(matches);
    setConnections((prev) =>
      prev.map((c) => (matches(c) ? { ...c, isActive: newActive } : c)),
    );
    await Promise.allSettled(
      providerConns.map((c) =>
        fetch(`/api/providers/${c.id}`, {
          method: "PUT",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ isActive: newActive }),
        }),
      ),
    );
  };

  const testBatch = async (body) => {
    const res = await fetch("/api/providers/test-batch", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    return res.json();
  };

  // Tests the providers on screen. The API's own groups go by login type, which
  // is not how the tabs are split, so a tab is tested provider by provider.
  const testProviders = async (ids) => {
    const answers = await Promise.all(ids.map((providerId) => testBatch({ mode: "provider", providerId })));
    const failed = answers.find((answer) => !Array.isArray(answer.results));
    if (failed) return failed;
    const results = answers.flatMap((answer) => answer.results);
    const passed = results.filter((result) => result.valid).length;
    return { results, summary: { total: results.length, passed, failed: results.length - passed } };
  };

  // key: what shows as busy, a tab or one provider. ids: null tests everything.
  const handleTest = async (key, ids) => {
    if (testingMode) return;
    setTestingMode(key);
    setTestResults(null);
    try {
      const data = ids ? await testProviders(ids) : await testBatch({ mode: "all" });
      data.mode = TABS.some(({ value }) => value === key) ? key : "provider";
      setTestResults(data);
      if (data.summary) {
        const { passed, failed, total } = data.summary;
        if (failed === 0) notify.success(`All ${total} tests passed`);
        else notify.warning(`${passed}/${total} passed, ${failed} failed`);
      }
    } catch (error) {
      setTestResults({ error: "Test request failed" });
      notify.error("Provider test failed");
    } finally {
      setTestingMode(null);
    }
  };

  const compatibleProviders = providerNodes
    .filter((node) => node.type === "openai-compatible")
    .map((node) => ({
      id: node.id,
      name: node.name || "OpenAI Compatible",
      color: "#10A37F",
      textIcon: "OC",
      apiType: node.apiType,
    }));

  const anthropicCompatibleProviders = providerNodes
    .filter((node) => node.type === "anthropic-compatible")
    .map((node) => ({
      id: node.id,
      name: node.name || "Anthropic Compatible",
      color: "#D97757",
      textIcon: "AC",
    }));

  // Dual-auth providers (oauth + apikey) store API keys as authType "apikey"
  // (and sometimes "api_key"). Card stats must count both so totals match detail.
  // kiro has no authModes in registry but accepts both (headless uses "api_key").
  const dualAuthTypes = (info, key) => {
    if (key === "kiro") return ["oauth", "apikey", "api_key"];
    const modes = info?.authModes;
    // Free-tier and API-key providers default to supporting apikey even when the
    // registry entry omits authModes (e.g. cloudflare-ai, byteplus, ollama,
    // vertex) — otherwise their apikey connections are invisible on the grid card.
    if (!Array.isArray(modes)) {
      return key in FREE_TIER_PROVIDERS || key in APIKEY_PROVIDERS
        ? ["oauth", "apikey", "api_key"]
        : "oauth";
    }
    if (!modes.includes("apikey")) return "oauth";
    return ["oauth", "apikey", "api_key"];
  };

  const getCards = (entries, getAuthTypes, cardType, llmOnly = false) =>
    entries
      .filter(([, info]) => !info.hidden && matchSearch(info.name) &&
        (!llmOnly || (info.serviceKinds ?? ["llm"]).includes("llm")))
      .map(([key, info]) => {
        const authTypes = getAuthTypes(info, key);
        return { key, info, authTypes, cardType, stats: getProviderStats(key, authTypes) };
      })
      .filter(({ info, stats }) => matchStatus(stats, info.noAuth));

  const groups = {
    compatible: getCards(
      [...compatibleProviders, ...anthropicCompatibleProviders].map((info) => [info.id, info]),
      () => "apikey", "compatible",
    ),
    oauth: getCards(Object.entries(OAUTH_PROVIDERS), dualAuthTypes, "oauth"),
    free: [
      ...getCards(Object.entries(FREE_PROVIDERS), dualAuthTypes, "free"),
      ...getCards(Object.entries(FREE_TIER_PROVIDERS), dualAuthTypes, "freeTier", true),
    ],
    apikey: [
      ...getCards(Object.entries(APIKEY_PROVIDERS), dualAuthTypes, "apikey", true),
      ...getCards(Object.entries(WEB_COOKIE_PROVIDERS), () => "cookie", "cookie", true),
    ],
  };
  const inTab = (group) => tab === "all" || tab === group;
  const isFiltering = !!searchQuery.trim() || statusFilter !== "all";

  // In use: has an account, needs none, or was added by hand. The rest is the catalog.
  const isUsed = ({ info, stats, cardType }) => stats.total > 0 || info.noAuth || cardType === "compatible";
  const seen = new Set();
  const used = sortProviderCards(
    Object.entries(groups)
      .filter(([group]) => inTab(group))
      .flatMap(([, cards]) => cards)
      .filter((card) => isUsed(card) && !seen.has(card.key) && seen.add(card.key)),
  );
  const catalog = Object.keys(GROUPS)
    .filter(inTab)
    .map((id) => {
      const cards = sortProviderCards(groups[id].filter((card) => !isUsed(card)));
      const isCut = id === "apikey" && tab === "all" && !isFiltering && !showAllApikey && cards.length > APIKEY_INITIAL_VISIBLE;
      return { id, cards, visible: isCut ? cards.slice(0, APIKEY_INITIAL_VISIBLE) : cards };
    })
    .filter(({ cards }) => cards.length > 0);
  const testable = used.filter(({ stats }) => stats.total > 0 && !stats.allDisabled).map(({ key }) => key);
  const count = (id) => (id === "all" ? Object.values(groups).flat() : groups[id]).length;

  if (loading) {
    return (
      <div className="flex flex-col gap-8">
        <CardSkeleton />
        <CardSkeleton />
      </div>
    );
  }

  return (
    <div className="kz-prov">
      <div className="kz-prov-bar">
        <SegmentedControl
          ariaLabel="Provider type"
          value={tab}
          onChange={setTab}
          options={TABS.map(({ value, label }) => ({
            value,
            label: <><span>{label}</span><span className="kz-seg-count">{count(value)}</span></>,
          }))}
        />
        <div className="kz-add-pair">
          <Button size="sm" variant="secondary" icon="add" onClick={() => setShowAddCompatibleModal(true)}>
            Add OpenAI Compatible
          </Button>
          <Button size="sm" variant="secondary" icon="add" onClick={() => setShowAddAnthropicCompatibleModal(true)}>
            Add Anthropic Compatible
          </Button>
        </div>
      </div>

      {used.length === 0 && catalog.length === 0 && isFiltering && (
        <div className="kz-prov-empty">
          <span className="material-symbols-outlined" aria-hidden="true">search_off</span>
          <p>No providers match your search or filters</p>
        </div>
      )}

      {(used.length > 0 || !isFiltering) && (
        <section aria-label="Your providers">
          <div className="kz-prov-head">
            <h2>Your providers</h2>
            <span className="kz-seg-count">{used.length}</span>
            {testable.length > 0 && (
              <Button
                size="sm"
                variant="secondary"
                icon="play_arrow"
                loading={testingMode === tab}
                onClick={() => handleTest(tab, tab === "all" && !isFiltering ? null : testable)}
                disabled={!!testingMode}
                className="ml-auto"
              >
                {testingMode === tab ? "Testing..." : "Test All"}
              </Button>
            )}
          </div>
          {used.length > 0 ? (
            <div className="kz-prov-cards">
              {used.map(({ key, info, stats, authTypes, cardType }) => (
                <ProviderCard
                  key={key}
                  id={key}
                  provider={info}
                  kind={cardType}
                  stats={stats}
                  testing={testingMode === key}
                  testDisabled={!!testingMode}
                  onTest={() => handleTest(key, [key])}
                  onToggle={(active) => handleToggleProvider(key, authTypes, active)}
                />
              ))}
            </div>
          ) : (
            <div className="kz-prov-empty">
              <p>{tab === "compatible" ? "No custom providers yet. Add one with the buttons above." : "Nothing connected yet. Pick a provider below to start."}</p>
            </div>
          )}
        </section>
      )}

      {catalog.length > 0 && (
        <section aria-label="Add a provider">
          <div className="kz-prov-head"><h2>Add a provider</h2></div>
          <div className="kz-prov-catalog lg-surface">
            {catalog.map(({ id, cards, visible }) => (
              <div key={id} className="kz-prov-group">
                <div className="kz-prov-group-head">
                  <h3>{GROUPS[id].title}</h3>
                  <span className="kz-seg-count">{cards.length}</span>
                  <p>{GROUPS[id].hint}</p>
                </div>
                <div className="kz-prov-tiles">
                  {visible.map(({ key, info, cardType }) => (
                    <ProviderTile key={key} id={key} provider={info} kind={cardType} />
                  ))}
                </div>
                {visible.length < cards.length && (
                  <button type="button" className="kz-prov-more" onClick={() => setShowAllApikey(true)}>
                    <span className="material-symbols-outlined" aria-hidden="true">expand_more</span>
                    <span>Show all</span> <span>{cards.length}</span>
                  </button>
                )}
              </div>
            ))}
          </div>
        </section>
      )}

      <AddCompatibleModal
        variant="openai"
        isOpen={showAddCompatibleModal}
        onClose={() => setShowAddCompatibleModal(false)}
        onCreated={(node) => {
          setProviderNodes((prev) => [...prev, node]);
          setShowAddCompatibleModal(false);
        }}
      />
      <AddCompatibleModal
        variant="anthropic"
        isOpen={showAddAnthropicCompatibleModal}
        onClose={() => setShowAddAnthropicCompatibleModal(false)}
        onCreated={(node) => {
          setProviderNodes((prev) => [...prev, node]);
          setShowAddAnthropicCompatibleModal(false);
        }}
      />

      <Modal
        isOpen={!!testResults}
        onClose={() => setTestResults(null)}
        title="Test Results"
        size="xl"
      >
        {testResults && <ProviderTestResultsView results={testResults} />}
      </Modal>
    </div>
  );
}

function ProviderTestResultsView({ results }) {
  if (results.error && !results.results) {
    return (
      <div className="text-center py-6">
        <span className="material-symbols-outlined text-red-500 text-[32px] mb-2 block">
          error
        </span>
        <p className="text-sm text-red-700 dark:text-red-400">{results.error}</p>
      </div>
    );
  }

  const { summary, mode } = results;
  const items = results.results || [];
  const modeLabel =
    {
      oauth: "OAuth",
      free: "Free",
      apikey: "API Key",
      compatible: "Custom",
      provider: "Provider",
      all: "All",
    }[mode] || mode;

  return (
    <div className="flex min-w-0 flex-col gap-3">
      {summary && (
        <div className="flex flex-wrap items-center gap-2 text-xs mb-1 sm:gap-3">
          <span className="text-text-muted">{modeLabel} Test</span>
          <span className="px-2 py-0.5 rounded bg-emerald-500/15 text-emerald-700 dark:text-emerald-400 font-medium">
            {summary.passed} passed
          </span>
          {summary.failed > 0 && (
            <span className="px-2 py-0.5 rounded bg-red-500/15 text-red-700 dark:text-red-400 font-medium">
              {summary.failed} failed
            </span>
          )}
          <span className="text-text-muted sm:ml-auto">
            {summary.total} tested
          </span>
        </div>
      )}
      {items.map((r, i) => (
        <div
          key={r.connectionId || i}
          className="flex min-w-0 flex-wrap items-center gap-2 rounded-lg bg-black/[0.03] px-3 py-2 text-xs dark:bg-white/[0.03] sm:flex-nowrap"
        >
          <span
            className={`material-symbols-outlined text-[16px] ${r.valid ? "text-emerald-700 dark:text-emerald-400" : "text-red-700 dark:text-red-400"}`}
          >
            {r.valid ? "check_circle" : "error"}
          </span>
          <div className="min-w-0 flex-[1_1_160px]">
            <span className="block truncate font-medium sm:inline">
              {r.connectionName}
            </span>
            <span className="block truncate text-text-muted sm:ml-1.5 sm:inline">
              ({r.provider})
            </span>
          </div>
          {r.latencyMs !== undefined && (
            <span className="shrink-0 text-text-muted font-mono tabular-nums">
              {r.latencyMs}ms
            </span>
          )}
          <span
            className={`shrink-0 text-[10px] uppercase font-bold px-1.5 py-0.5 rounded ${
              r.valid
                ? "bg-emerald-500/15 text-emerald-700 dark:text-emerald-400"
                : "bg-red-500/15 text-red-700 dark:text-red-400"
            }`}
          >
            {r.valid ? "OK" : r.diagnosis?.type || "ERROR"}
          </span>
        </div>
      ))}
      {items.length === 0 && (
        <div className="text-center py-4 text-text-muted text-sm">
          No active connections found for this group.
        </div>
      )}
    </div>
  );
}

ProviderTestResultsView.propTypes = {
  results: PropTypes.shape({
    mode: PropTypes.string,
    results: PropTypes.array,
    summary: PropTypes.shape({
      total: PropTypes.number,
      passed: PropTypes.number,
      failed: PropTypes.number,
    }),
    error: PropTypes.string,
  }).isRequired,
};
