"use client";

import { createContext, useContext, useMemo, useState, useEffect, useCallback, useRef } from "react";
import PropTypes from "prop-types";
import {
  ReactFlow,
  Controls,
  ViewportPortal,
  useStore,
  useUpdateNodeInternals,
} from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import WaterTanks from "@/shared/components/WaterTanks";
import WaterMark from "@/shared/components/WaterMark";
import { AI_PROVIDERS } from "@/shared/constants/providers";
import { getProviderIconSrc, markProviderIconMissing } from "@/shared/utils/providerIcon";
import TestResult from "./TestResult";
import TopologyEngine from "./topologyEngine";
import { CARD, POD, isCrowded, layoutProviders } from "./topologyLayout";


function getProviderConfig(providerId) {
  return AI_PROVIDERS[providerId] || { color: "#6b7280", name: providerId };
}

function getProviderImageUrl(providerId) {
  return getProviderIconSrc(providerId);
}

const EngineContext = createContext(null);
const STATUS_LABEL = { active: "Responding", error: "Failed", idle: "Idle" };
// How many providers are tested at once, and how long each is seen to work.
const TEST_AT_ONCE = 4;
const TEST_SHOWN_MS = 1400;
const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// Tests every account of one provider and answers with those that failed. Null
// when it has none that is switched on.
async function testProvider(id, signal) {
  const res = await fetch("/api/providers/test-batch", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ mode: "provider", providerId: id }),
    signal,
  });
  const data = await res.json();
  if (!Array.isArray(data.results)) throw new Error(data.error || "Test request failed");
  if (data.results.length === 0) return null;
  return data.results.filter((r) => !r.valid).map((r) => ({ name: r.connectionName, error: r.error || "Failed" }));
}

// The water inside a card; the engine sets how high it stands (--level).
function CardWater() {
  return (
    <span className="kz-node-water" aria-hidden="true">
      <span><i /><i /></span>
    </span>
  );
}

function ProviderNode({ data }) {
  const { id, label, imageUrl, textIcon, state, pod, above, problem } = data;
  const engine = useContext(EngineContext);
  const el = useRef(null);
  const time = useRef(null);
  const [imgError, setImgError] = useState(false);

  useEffect(() => {
    engine.registerCard(id, { el: el.current, time: time.current });
    return () => engine.registerCard(id, null);
  }, [engine, id]);

  const icon = imageUrl && !imgError ? (
    <img
      src={imageUrl}
      alt=""
      className={`${pod ? "size-9" : "size-6"} rounded-[6px] object-contain`}
      loading="lazy"
      decoding="async"
      onError={() => {
        const m = imageUrl?.match(/^\/providers\/([^/]+)\.png$/i);
        if (m) markProviderIconMissing(m[1]);
        setImgError(true);
      }}
    />
  ) : (
    <span className={pod ? "text-lg font-medium" : "text-xs font-medium"}>{textIcon}</span>
  );

  if (pod) {
    return (
      <div ref={el} className={`kz-pod is-${state}`} style={{ width: POD, height: POD }} title={problem || `${label}: ${STATUS_LABEL[state]}`}>
        <CardWater />
        <span className="kz-node-icon">{icon}</span>
        <span className={`kz-pod-label ${above ? "is-above" : ""}`}>
          <span className="truncate">{label}</span>
          <span ref={time} className="tabular-nums" data-i18n-skip="true" />
        </span>
      </div>
    );
  }
  return (
    <div ref={el} className={`kz-node is-${state}`} style={{ width: CARD.w, height: CARD.h }} title={problem || undefined}>
      <CardWater />
      <span className="kz-node-icon">{icon}</span>
      <span className="min-w-0 flex-1">
        <span className="kz-node-title">{label}</span>
        <span className="kz-node-status">
          <span>{STATUS_LABEL[state]}</span>
          <span ref={time} className="tabular-nums" data-i18n-skip="true" />
        </span>
      </span>
    </div>
  );
}

ProviderNode.propTypes = {
  data: PropTypes.object.isRequired,
};

// The hub is the logo's K with the logo's water, which rises with the traffic.
function RouterNode({ data }) {
  const engine = useContext(EngineContext);
  const el = useRef(null);

  useEffect(() => {
    engine.registerHub(el.current);
    return () => engine.registerHub(null);
  }, [engine]);

  return (
    <div ref={el} className={`kz-hub ${data.activeCount > 0 ? "is-active" : ""}`} role="img" aria-label="Router">
      <WaterMark small className="kz-hub-mark" />
    </div>
  );
}

RouterNode.propTypes = {
  data: PropTypes.object.isRequired,
};

// The pipes lie below the cards, the drops above them.
function PipeLayer({ pipes }) {
  const engine = useContext(EngineContext);
  // State, not refs: the portal target only exists after the first render.
  const [stage, setStage] = useState(null);
  const [drops, setDrops] = useState(null);

  useEffect(() => {
    if (!stage || !drops) return undefined;
    engine.mount(stage, drops);
    return () => engine.destroy();
  }, [engine, stage, drops]);

  useEffect(() => {
    if (stage && drops) engine.setPipes(pipes);
  }, [engine, stage, drops, pipes]);

  return (
    <ViewportPortal>
      <svg ref={setStage} className="kz-stage" aria-hidden="true" />
      <svg ref={setDrops} className="kz-stage is-above" aria-hidden="true" />
    </ViewportPortal>
  );
}

PipeLayer.propTypes = { pipes: PropTypes.array.isRequired };

const nodeTypes = { provider: ProviderNode, router: RouterNode };
const NODE_ORIGIN = [0.5, 0.5];

// Grace period before forcing a DOM re-measure of nodes xyflow lost track of.
const REMEASURE_DELAY_MS = 250;

// Ids of rendered nodes that xyflow has no handle bounds for (= not measured).
const unmeasuredNodeIds = (s) => {
  const ids = [];
  s.nodeLookup.forEach((n) => {
    if (!n.hidden && !n.internals.handleBounds) ids.push(n.id);
  });
  return ids.join(",");
};

// Safety net, rendered inside <ReactFlow>. xyflow re-measures a node only when
// its ResizeObserver reports a size change. When it drops a node's measurement
// right after that observer already reported the current size, nothing ever
// fires again: the node stays `visibility: hidden` and its edges are never
// drawn, while the DOM element itself has a perfectly good size. Seen as
// "canvas blank, only the 9Router chip comes back on a request" (the router's
// badge changes its size; provider chips never change size). If nodes are
// still unmeasured after a short grace period, measure them straight from the
// DOM instead of waiting for a resize that will not come.
function MeasurementGuard() {
  const missing = useStore(unmeasuredNodeIds);
  const updateNodeInternals = useUpdateNodeInternals();
  useEffect(() => {
    if (!missing) return undefined;
    const id = setTimeout(() => updateNodeInternals(missing.split(",")), REMEASURE_DELAY_MS);
    return () => clearTimeout(id);
  }, [missing, updateNodeInternals]);
  return null;
}

function buildLayout(providers) {
  const spots = layoutProviders(providers.length);
  return providers.map((p, i) => {
    const config = getProviderConfig(p.provider);
    const label = (config.name !== p.provider ? config.name : null) || p.nodeName || p.name || p.provider || "?";
    return {
      id: p.provider,
      position: spots[i].position,
      label,
      imageUrl: getProviderImageUrl(p.provider),
      textIcon: config.textIcon || label.slice(0, 2).toUpperCase(),
      pipe: { id: p.provider, ...spots[i].pipe },
    };
  });
}

export default function ProviderTopology({ providers = [], activeProviders = [], errorProvider = "" }) {
  const [engine] = useState(() => new TopologyEngine());
  // The last test: { running, finished, done, total, active: ids under test,
  // results: { id: failed accounts, null when nothing was tested } }
  const [test, setTest] = useState(null);
  const testRun = useRef(null);
  const crowded = isCrowded(providers.length);
  const layout = useMemo(() => buildLayout(providers), [providers]);
  const pipes = useMemo(() => layout.map((n) => n.pipe), [layout]);

  // Real traffic always wins over the test.
  const states = useMemo(() => {
    const active = new Set(activeProviders.map((id) => id.toLowerCase()));
    const failed = errorProvider.toLowerCase();
    const tested = (id) => (test?.active.includes(id) ? "active" : test?.results[id]?.length ? "error" : "idle");
    return Object.fromEntries(layout.map(({ id }) => {
      const key = id.toLowerCase();
      return [id, active.has(key) ? "active" : key === failed ? "error" : tested(id)];
    }));
  }, [layout, activeProviders, errorProvider, test]);

  useEffect(() => {
    Object.entries(states).forEach(([id, state]) => engine.setState(id, state));
  }, [engine, states]);

  const stopTest = () => {
    testRun.current?.abort();
    testRun.current = null;
    setTest((prev) => prev && { ...prev, running: false, active: [] });
  };
  // Sends a real, small request with every account that is switched on, a few
  // providers at a time. Providers without an account have nothing to test.
  // With ids only those are tested again, and the other results stay.
  const startTest = async (ids) => {
    const queue = ids ? [...ids] : providers.filter((p) => p.id).map((p) => p.provider);
    const run = new AbortController();
    testRun.current = run;
    setTest((prev) => ({ running: true, finished: !!ids, done: 0, total: queue.length, active: [], results: ids ? prev.results : {} }));
    const update = (change) => { if (testRun.current === run) setTest((prev) => ({ ...prev, ...change(prev) })); };
    const worker = async (_, slot) => {
      await wait(slot * 250);
      while (queue.length > 0 && !run.signal.aborted) {
        const id = queue.shift();
        update((prev) => ({ active: [...prev.active, id] }));
        const [result] = await Promise.all([
          testProvider(id, run.signal).catch((error) => [{ name: id, error: error.message }]),
          wait(TEST_SHOWN_MS),
        ]);
        update((prev) => ({
          active: prev.active.filter((other) => other !== id),
          done: prev.done + 1,
          results: { ...prev.results, [id]: result },
        }));
      }
    };
    await Promise.all(Array.from({ length: TEST_AT_ONCE }, worker));
    update(() => ({ running: false, finished: true }));
  };
  useEffect(() => () => { testRun.current?.abort(); testRun.current = null; }, []);

  const count = (state) => Object.values(states).filter((s) => s === state).length;
  const activeCount = Object.values(states).filter((v) => v === "active").length;
  const layoutNodes = useMemo(() => [
    ...layout.map((n) => ({
      id: `provider-${n.id}`,
      type: "provider",
      position: n.position,
      data: { id: n.id, label: n.label, imageUrl: n.imageUrl, textIcon: n.textIcon, state: states[n.id], problem: states[n.id] === "error" ? (test?.results[n.id] || []).map((p) => `${p.name}: ${p.error}`).join("\n") : "", pod: crowded, above: n.position.y < 0 },
      draggable: false,
    })),
    {
      id: "router",
      type: "router",
      position: { x: 0, y: 0 },
      data: { activeCount },
      draggable: false,
    },
  ], [layout, states, crowded, activeCount, test?.results]);

  // Carry xyflow's own measurements across layout rebuilds. buildLayout returns
  // fresh node objects on every activity change; without `measured` on them,
  // xyflow discards each node's size and handle bounds, hides the node and
  // drops its edges until a ResizeObserver re-measure that can be missed
  // (see MeasurementGuard). Persisting the reported dimensions keeps nodes
  // measured, edges drawn and fitView aware of every node.
  const [measuredById, setMeasuredById] = useState({});
  const onNodesChange = useCallback((changes) => {
    const updates = {};
    let any = false;
    for (const c of changes) {
      if (c.type === "dimensions" && c.dimensions?.width > 0 && c.dimensions?.height > 0) {
        updates[c.id] = { width: c.dimensions.width, height: c.dimensions.height };
        any = true;
      }
    }
    if (!any) return;
    setMeasuredById((prev) => {
      const changed = Object.entries(updates).some(([id, d]) => prev[id]?.width !== d.width || prev[id]?.height !== d.height);
      return changed ? { ...prev, ...updates } : prev;
    });
  }, []);
  const nodes = useMemo(
    () => layoutNodes.map((n) => (measuredById[n.id] ? { ...n, measured: measuredById[n.id] } : n)),
    [layoutNodes, measuredById]
  );

  // Stable key — only remount when provider list changes
  const providersKey = useMemo(
    () => providers.map((p) => p.provider).sort().join(","),
    [providers]
  );

  const rfInstance = useRef(null);
  const containerRef = useRef(null);
  const fitOpts = { padding: 0.07, duration: 200, maxZoom: 1.1 };
  const onInit = useCallback((instance) => {
    rfInstance.current = instance;
    setTimeout(() => instance.fitView(fitOpts), 50);
  }, []);

  // Re-fit on container resize
  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    let timer;
    const ro = new ResizeObserver(() => {
      clearTimeout(timer);
      timer = setTimeout(() => {
        if (rfInstance.current) rfInstance.current.fitView(fitOpts);
      }, 120);
    });
    ro.observe(el);
    return () => {
      clearTimeout(timer);
      ro.disconnect();
    };
  }, []);

  // Re-fit when node count/layout changes
  useEffect(() => {
    if (rfInstance.current) {
      const id = setTimeout(() => rfInstance.current.fitView(fitOpts), 50);
      return () => clearTimeout(id);
    }
  }, [nodes.length]);

  return (
    <section className={`lg-surface kz-panel w-full ${crowded ? "sm:h-[640px] lg:h-[580px]" : "sm:h-[480px]"}`} aria-label="Provider traffic">
      <header className="kz-panel-head">
        <h2 className="kz-section-title">Provider traffic</h2>
        {providers.length > 0 && (
          <div className="kz-topo-tools">
            <WaterTanks
              ariaLabel="Providers by state"
              total={layout.length}
              items={[
                { key: "active", label: "Active", count: activeCount, tone: "ok" },
                { key: "error", label: "Error", count: count("error"), tone: "bad" },
                { key: "idle", label: "Idle", count: count("idle") },
              ]}
            />
            <button
              type="button"
              className={`kz-topo-play ${test?.running ? "is-playing" : ""}`}
              style={{ "--done": test?.running ? test.done / Math.max(test.total, 1) : 0 }}
              onClick={() => (test?.running ? stopTest() : startTest())}
              disabled={!providers.some((p) => p.id)}
              title={test?.running ? undefined : "Send a small test request to every connected provider"}
            >
              <span className="material-symbols-outlined" aria-hidden="true">{test?.running ? "stop" : "play_arrow"}</span>
              <span>{test?.running ? "Stop" : "Test All"}</span>
            </button>
          </div>
        )}
      </header>
      {test?.finished && (
        <TestResult
          providers={layout}
          results={test.results}
          active={test.active}
          running={test.running}
          onRetry={startTest}
          onClose={() => { stopTest(); setTest(null); }}
        />
      )}
      <div ref={containerRef} className={`min-h-0 w-full flex-none sm:h-auto sm:flex-1 ${crowded ? "h-[360px]" : "h-[290px]"}`}>
      {providers.length === 0 ? (
        <div className="h-full flex items-center justify-center text-text-muted text-sm">
          No providers connected
        </div>
      ) : (
        <EngineContext.Provider value={engine}>
        <ReactFlow
          key={providersKey}
          nodes={nodes}
          onNodesChange={onNodesChange}
          nodeTypes={nodeTypes}
          nodeOrigin={NODE_ORIGIN}
          fitView
          fitViewOptions={fitOpts}
          minZoom={0.1}
          maxZoom={2}
          onInit={onInit}
          proOptions={{ hideAttribution: true }}
          panOnDrag
          zoomOnScroll
          zoomOnPinch
          zoomOnDoubleClick
          preventScrolling={false}
          nodesDraggable={false}
          nodesConnectable={false}
          elementsSelectable={false}
        >
          <Controls showInteractive={false} className="react-flow-controls-custom" />
          <PipeLayer pipes={pipes} />
          <MeasurementGuard />
        </ReactFlow>
        </EngineContext.Provider>
      )}
      </div>
    </section>
  );
}

ProviderTopology.propTypes = {
  providers: PropTypes.arrayOf(PropTypes.shape({
    id: PropTypes.string,
    provider: PropTypes.string,
    name: PropTypes.string,
  })),
  activeProviders: PropTypes.arrayOf(PropTypes.string),
  errorProvider: PropTypes.string,
};
