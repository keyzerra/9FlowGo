"use client";

import { useState, useEffect } from "react";
import { Card, Button, ModelSelectModal, ManualConfigModal } from "@/shared/components";
import { Checking, NotInstalled, ToolMessage, ToolNotes, ToolSectionHeader } from "./ToolPage";
import BaseUrlSelect from "./BaseUrlSelect";
import { rememberEndpoint } from "./cliEndpointPresets";
import ApiKeySelect from "./ApiKeySelect";
import { matchKnownEndpoint } from "./cliEndpointMatch";
import { buildModelGroups, collectModelValues } from "@/shared/utils/selectableModels";
import {
  PI_CONTEXT_WINDOWS,
  PI_MAX_TOKENS,
  PI_THINKING_LEVELS,
  PI_DEFAULT_THINKING_LEVELS,
  PI_DEFAULT_CAPS,
  PI_CAP_LIMITS,
  formatTokens,
  sanitizeCap,
  capOptions,
  piModelCaps,
  capsFromModelInfo,
  buildPiModelEntry,
  readPiModels,
  piInputHasImage,
} from "@/shared/utils/piModels";

export default function GenericCliToolCard({
  tool,
  isExpanded,
  baseUrl,
  apiKeys,
  activeProviders = [],
  cloudEnabled,
  initialStatus,
  tunnelEnabled,
  tunnelPublicUrl,
  tailscaleEnabled,
  tailscaleUrl,
}) {
  const [status, setStatus] = useState(() => initialStatus || null);
  const [checking, setChecking] = useState(false);
  const [applying, setApplying] = useState(false);
  const [restoring, setRestoring] = useState(false);
  const [message, setMessage] = useState(null);
  const [selectedApiKey, setSelectedApiKey] = useState(() => apiKeys?.[0]?.key || "");
  const [selectedModel, setSelectedModel] = useState(() => {
    const cfg = initialStatus?.config;
    return cfg?.model || cfg?.openai?.model || cfg?.providers?.["9flowgo"]?.models?.[0]?.id || "";
  });
  const initialPi = readPiModels(initialStatus?.config);
  const [selectedModels, setSelectedModels] = useState(() => initialPi?.ids || []);
  const [modelCaps, setModelCaps] = useState(() => initialPi?.caps || {});
  const [modelInfo, setModelInfo] = useState({});
  const [addingAll, setAddingAll] = useState(false);
  const [modalOpen, setModalOpen] = useState(false);
  const [showManualConfigModal, setShowManualConfigModal] = useState(false);
  const [customBaseUrl, setCustomBaseUrl] = useState("");

  const endpointUrl = `/api/cli-tools/${tool.id}-settings`;

  useEffect(() => {
    let active = true;
    if (isExpanded && !initialStatus) {
      fetch(endpointUrl)
        .then((res) => res.json())
        .then((data) => {
          if (active) {
            setStatus(data);
            const cfg = data?.config;
            if (tool.id === "pi") {
              const pi = readPiModels(cfg);
              if (pi) {
                setSelectedModels(pi.ids);
                setModelCaps(pi.caps);
              }
            } else {
              const mod = cfg?.model || cfg?.openai?.model || cfg?.providers?.["9flowgo"]?.models?.[0]?.id;
              if (mod) setSelectedModel((prev) => prev || mod);
            }
          }
        })
        .catch((error) => {
          if (active) setStatus({ installed: false, error: error.message });
        });
    }
    return () => {
      active = false;
    };
  }, [isExpanded, initialStatus, endpointUrl, tool.id]);

  // Model capability metadata from the picker's own endpoint, keyed by the routed
  // model value this card stores. Adding a model then starts from the catalog's
  // vision / reasoning / context values instead of hardcoded defaults.
  useEffect(() => {
    if (tool.id !== "pi" || !isExpanded) return;
    let active = true;
    fetch("/api/models", { cache: "no-store" })
      .then((res) => (res.ok ? res.json() : null))
      .then((data) => {
        if (!active) return;
        const info = {};
        for (const model of data?.models || []) {
          const key = model.routedModel || model.fullModel;
          if (key) info[key] = { ...(model.caps || {}), thinking_levels: model.thinking_levels };
        }
        setModelInfo(info);
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, [tool.id, isExpanded]);

  const checkStatus = async () => {
    setChecking(true);
    try {
      const res = await fetch(endpointUrl);
      const data = await res.json();
      setStatus(data);
      const cfg = data?.config;
      if (tool.id === "pi") {
        const pi = readPiModels(cfg);
        if (pi) {
          setSelectedModels(pi.ids);
          setModelCaps(pi.caps);
        }
      } else {
        const mod = cfg?.model || cfg?.openai?.model || cfg?.providers?.["9flowgo"]?.models?.[0]?.id;
        if (mod && !selectedModel) setSelectedModel(mod);
      }
    } catch (error) {
      setStatus({ installed: false, error: error.message });
    } finally {
      setChecking(false);
    }
  };

  const getEffectiveBaseUrl = () => {
    const url = customBaseUrl || `${baseUrl}/v1`;
    return url.endsWith("/v1") ? url : `${url}/v1`;
  };

  const getCurrentBaseUrl = () => {
    if (!status?.config) return "";
    const cfg = status.config;
    if (typeof cfg.baseUrl === "string") return cfg.baseUrl;
    if (typeof cfg.openai?.base_url === "string") return cfg.openai.base_url;
    if (typeof cfg.providers?.["9flowgo"]?.base_url === "string") return cfg.providers["9flowgo"].base_url;
    if (typeof cfg.providers?.["9flowgo"]?.baseUrl === "string") return cfg.providers["9flowgo"].baseUrl;
    return "";
  };

  const currentBaseUrl = getCurrentBaseUrl();

  const getConfigStatus = () => {
    if (!status?.installed) return null;
    if (!status.has9Router) return "not_configured";
    if (currentBaseUrl && matchKnownEndpoint(currentBaseUrl, { tunnelPublicUrl, tailscaleUrl })) {
      return "configured";
    }
    return "configured";
  };

  const configStatus = getConfigStatus();

  const handleApply = async () => {
    setApplying(true);
    setMessage(null);
    try {
      const keyToUse = (selectedApiKey && selectedApiKey.trim())
        ? selectedApiKey
        : (!cloudEnabled ? "sk_9flowgo" : selectedApiKey);

      const payload = {
        baseUrl: getEffectiveBaseUrl(),
        apiKey: keyToUse,
      };

      if (tool.id === "pi") {
        payload.models = (selectedModels.length > 0 ? selectedModels : ["provider/model-id"]).map((id) =>
          buildPiModelEntry(id, modelCaps[id])
        );
      } else {
        payload.model = selectedModel;
      }

      const res = await fetch(endpointUrl, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
      const data = await res.json();
      if (res.ok) {
        rememberEndpoint(getEffectiveBaseUrl());
        setMessage({ type: "success", text: data.message || "Settings applied successfully!" });
        await checkStatus();
      } else {
        setMessage({ type: "error", text: data.error?.message || "Failed to apply settings." });
      }
    } catch (error) {
      setMessage({ type: "error", text: error.message });
    } finally {
      setApplying(false);
    }
  };

  const handleRestore = async () => {
    setRestoring(true);
    setMessage(null);
    try {
      const res = await fetch(endpointUrl, { method: "DELETE" });
      const data = await res.json();
      if (res.ok) {
        setMessage({ type: "success", text: data.message || "Settings removed successfully." });
        await checkStatus();
      } else {
        setMessage({ type: "error", text: data.error?.message || "Failed to reset settings." });
      }
    } catch (error) {
      setMessage({ type: "error", text: error.message });
    } finally {
      setRestoring(false);
    }
  };

  const handleSelectModel = (model) => {
    if (tool.id === "pi") {
      if (!selectedModels.includes(model.value)) {
        setSelectedModels((prev) => [...prev, model.value]);
        // /api/models knows nothing about live-catalog-only models (commandcode,
        // cursor…), so the picker hands over the caps its rows carry.
        const info = { ...model.caps, ...modelInfo[model.value] };
        setModelCaps((prev) => ({ ...prev, [model.value]: prev[model.value] || capsFromModelInfo(info) }));
      }
    } else {
      setSelectedModel(model.value);
    }
    setModalOpen(false);
  };

  // Resolve every model a user can currently route to, using the same rules as the
  // model picker (shared builder). Walking the static registry alone missed
  // anything the picker knows from other sources: no-auth free providers never own
  // a connection row (OpenCode Free), models registered through /api/models/custom
  // live outside PROVIDER_MODELS, user aliases and live per-account catalogs are
  // runtime data, and disabled models must not be re-added.
  const loadActiveModelValues = async () => {
    const readJson = async (url) => {
      try {
        const res = await fetch(url, { cache: "no-store" });
        return res.ok ? await res.json() : null;
      } catch {
        return null;
      }
    };

    const [providersData, aliasData, customData, disabledData] = await Promise.all([
      readJson("/api/providers?include=models"),
      readJson("/api/models/alias"),
      readJson("/api/models/custom"),
      readJson("/api/models/disabled"),
    ]);

    const allConnections = providersData?.connections ?? activeProviders ?? [];
    const connections = allConnections.filter((conn) => conn && conn.isActive !== false);

    const liveModels = providersData?.liveModels || {};

    const groups = buildModelGroups({
      connections,
      allConnections,
      modelAliases: aliasData?.aliases || {},
      customModels: customData?.models || [],
      disabledModels: disabledData?.disabled || {},
      liveModels,
    });

    // Seeds for every model being added: the picker's own row when it carries
    // capability fields (live catalogs), otherwise the /api/models entry. Doing it
    // here keeps "Add All" and "Add Model" from disagreeing about the same model.
    const caps = {};
    for (const group of Object.values(groups)) {
      for (const model of group.models) {
        if (!model?.value) continue;
        if (!model.caps && !modelInfo[model.value]) continue;
        caps[model.value] = capsFromModelInfo({ ...model.caps, ...modelInfo[model.value] });
      }
    }

    return { values: collectModelValues(groups), caps };
  };

  const handleAddAllActiveModels = async () => {
    setAddingAll(true);
    setMessage(null);
    try {
      const { values: allModels, caps } = await loadActiveModelValues();
      if (allModels.length === 0) {
        setMessage({ type: "error", text: "No active models found to add." });
        return;
      }
      setSelectedModels((prev) => Array.from(new Set([...prev, ...allModels])));
      setModelCaps((prev) => {
        const next = { ...prev };
        allModels.forEach((id) => { next[id] ||= caps[id] || capsFromModelInfo(modelInfo[id]); });
        return next;
      });
    } catch (error) {
      setMessage({ type: "error", text: error.message });
    } finally {
      setAddingAll(false);
    }
  };

  const handleRemoveModel = (modelToRemove) => {
    setSelectedModels((prev) => prev.filter((m) => m !== modelToRemove));
    setModelCaps((prev) => {
      const next = { ...prev };
      delete next[modelToRemove];
      return next;
    });
  };

  const setModelCap = (modelId, key, value) => {
    setModelCaps((prev) => ({
      ...prev,
      [modelId]: {
        ...PI_DEFAULT_CAPS,
        ...prev[modelId],
        [key]: sanitizeCap(value, PI_DEFAULT_CAPS[key], PI_CAP_LIMITS[key]),
      },
    }));
  };

  const setModelInput = (modelId, mode) => {
    setModelCaps((prev) => ({
      ...prev,
      [modelId]: { ...piModelCaps(prev[modelId]), input: mode === "text+image" ? ["text", "image"] : ["text"] },
    }));
  };

  const setModelReasoning = (modelId, enabled) => {
    setModelCaps((prev) => ({ ...prev, [modelId]: { ...piModelCaps(prev[modelId]), reasoning: enabled } }));
  };

  // Keep at least one supported level: a model with every level nulled leaves Pi no
  // thinking state it can select.
  const toggleThinkingLevel = (modelId, level) => {
    setModelCaps((prev) => {
      const caps = piModelCaps(prev[modelId]);
      const supported = caps.thinkingLevels ?? PI_DEFAULT_THINKING_LEVELS;
      const enabled = supported.includes(level);
      const next = enabled ? supported.filter((l) => l !== level) : [...supported, level];
      if (next.length === 0) return prev;
      return { ...prev, [modelId]: { ...caps, thinkingLevels: PI_THINKING_LEVELS.filter((l) => next.includes(l)) } };
    });
  };

  const getManualConfigContent = () => {
    const effectiveUrl = getEffectiveBaseUrl();
    const key = selectedApiKey || "sk_9flowgo";
    const mod = selectedModel || "provider/model-id";

    switch (tool.id) {
      case "pi": {
        const modelsList = selectedModels.length > 0 ? selectedModels : [mod];
        return [
          {
            filename: "~/.pi/agent/models.json",
            content: JSON.stringify(
              {
                providers: {
                  "9flowgo": {
                    baseUrl: effectiveUrl,
                    apiKey: key,
                    api: "openai-completions",
                    models: modelsList.map((id) => buildPiModelEntry(id, modelCaps[id])),
                  },
                },
              },
              null,
              2
            ),
          },
        ];
      }
      case "omp":
        return [
          {
            filename: "~/.omp/agent/models.yml",
            content: `providers:\n  9flowgo:\n    baseUrl: ${effectiveUrl}\n    apiKey: ${key}\n    api: openai-completions\n    authHeader: true\n    disableStrictTools: true\n    discovery:\n      type: proxy`,
          },
        ];
      case "crush":
        return [
          {
            filename: "~/.config/crush/crush.json",
            content: JSON.stringify(
              {
                providers: {
                  "9flowgo": {
                    type: "openai-compat",
                    base_url: effectiveUrl,
                    api_key: key,
                    models: [{ id: mod, name: mod, context_window: 128000 }],
                  },
                },
              },
              null,
              2
            ),
          },
        ];
      case "forge":
        return [
          {
            filename: "~/.forge/.forge.toml",
            content: `[session]\nprovider_id = "9flowgo"\nmodel_id = "${mod}"\n\n[[providers]]\nid = "9flowgo"\nurl = "${effectiveUrl}/chat/completions"\nmodels = "${effectiveUrl}/models"\nresponse_type = "OpenAI"\nauth_methods = ["api_key"]`,
          },
          {
            filename: "~/.forge/.credentials.json",
            content: JSON.stringify([{ id: "9flowgo", auth_details: { api_key: key } }], null, 2),
          },
        ];
      case "smelt":
        return [
          {
            filename: "~/.config/smelt/init.lua",
            content: `smelt.os.setenv("SMELT_9FLOWGO_API_KEY", "${key}")\nsmelt.provider.register("9flowgo", {\n  type = "openai-compatible",\n  api_base = "${effectiveUrl}",\n  api_key_env = "SMELT_9FLOWGO_API_KEY",\n  models = { { name = "${mod}", input_modalities = { "text", "image" } } },\n})\nsmelt.settings.defaults.model = "9flowgo/${mod}"\nsmelt.settings.remember.model = false`,
          },
        ];
      case "codewhale":
        return [
          {
            filename: "~/.codewhale/config.toml",
            content: `provider = "9flowgo"\n\n[providers.9flowgo]\nkind = "openai-compatible"\nbase_url = "${effectiveUrl}"\napi_key = "${key}"\nmodel = "${mod}"`,
          },
        ];
      default:
        return [];
    }
  };

  return (
    <Card padding="sm" className="kz-tool-card">
      <ToolSectionHeader>
        {configStatus === "configured" && (
          <span className="kz-tag kz-tag-success text-[11px]">
            Connected
          </span>
        )}
        {configStatus === "not_configured" && (
          <span className="kz-tag kz-tag-warning text-[11px]">
            Not configured
          </span>
        )}
        {configStatus === "other" && (
          <span className="kz-tag kz-tag-info text-[11px]">
            Other
          </span>
        )}
      </ToolSectionHeader>

      {isExpanded && (
        <div className="flex flex-col gap-4">
          {checking && (
            <Checking />
          )}

          {!checking && status && !status.installed && <NotInstalled onManualConfig={() => setShowManualConfigModal(true)} />}

          {!checking && status?.installed && (
            <>
              <div className="kz-fields">
                {/* Endpoint (selector) */}
                <div className="kz-field is-endpoint">
                  <span className="kz-field-label">Address</span>
                  <BaseUrlSelect
                    value={customBaseUrl || getEffectiveBaseUrl()}
                    onChange={setCustomBaseUrl}
                    requiresExternalUrl={tool.requiresExternalUrl}
                    tunnelEnabled={tunnelEnabled}
                    tunnelPublicUrl={tunnelPublicUrl}
                    tailscaleEnabled={tailscaleEnabled}
                    tailscaleUrl={tailscaleUrl}
                    currentUrl={currentBaseUrl}
                  />
                </div>

                {/* Current configured */}
                {currentBaseUrl ? (
                  <div className="kz-field is-current">
                    <span>The tool uses now</span>
                    <span translate="no" className="truncate font-mono">
                      {currentBaseUrl}
                    </span>
                  </div>
                ) : null}

                {/* API Key */}
                <div className="kz-field is-key">
                  <span className="kz-field-label">API Key</span>
                  <ApiKeySelect value={selectedApiKey} onChange={setSelectedApiKey} apiKeys={apiKeys} cloudEnabled={cloudEnabled} />
                </div>

                {/* Models selector cho Pi (multi-models) */}
                {tool.id === "pi" && (
                  <div className="kz-field">
                    <span className="kz-field-label">Models</span>
                    <div className="flex-1 flex flex-col gap-2">
                      <div className="flex flex-wrap items-center gap-1.5 min-h-9 px-3 py-1.5 lg-inset rounded-[18px]">
                        {selectedModels.length === 0 ? (
                          <span className="text-xs text-text-muted italic">No models selected. Add models to use in Pi.</span>
                        ) : (
                          selectedModels.map((modelId) => {
                            const caps = piModelCaps(modelCaps[modelId]);
                            return (
                              <div
                                key={modelId}
                                className="flex w-full flex-wrap items-center gap-1.5 rounded-[14px] lg-inset px-3 py-1.5 text-xs text-text-main"
                              >
                                <span className="min-w-0 flex-1 basis-40 truncate">{modelId}</span>
                                <select
                                  value={caps.contextWindow}
                                  onChange={(e) => setModelCap(modelId, "contextWindow", e.target.value)}
                                  title="Context window"
                                  className="lg-select-compact shrink-0 rounded-full border border-border bg-surface px-2 py-0.5 text-[11px] focus:outline-none focus:ring-1 focus:ring-primary/50"
                                >
                                  {capOptions(PI_CONTEXT_WINDOWS, caps.contextWindow).map((n) => (
                                    <option key={n} value={n}>{formatTokens(n)} ctx</option>
                                  ))}
                                </select>
                                <select
                                  value={caps.maxTokens}
                                  onChange={(e) => setModelCap(modelId, "maxTokens", e.target.value)}
                                  title="Max output tokens"
                                  className="lg-select-compact rounded-full border border-border bg-surface px-2 py-0.5 text-[11px] focus:outline-none focus:ring-1 focus:ring-primary/50"
                                >
                                  {capOptions(PI_MAX_TOKENS, caps.maxTokens).map((n) => (
                                    <option key={n} value={n}>{formatTokens(n)} out</option>
                                  ))}
                                </select>
                                <select
                                  value={piInputHasImage(caps) ? "text+image" : "text"}
                                  onChange={(e) => setModelInput(modelId, e.target.value)}
                                  title="Model input"
                                  className="lg-select-compact rounded-full border border-border bg-surface px-2 py-0.5 text-[11px] focus:outline-none focus:ring-1 focus:ring-primary/50"
                                >
                                  <option value="text">Text</option>
                                  <option value="text+image">Text+Vision</option>
                                </select>
                                <select
                                  value={caps.reasoning ? "on" : "off"}
                                  onChange={(e) => setModelReasoning(modelId, e.target.value === "on")}
                                  title="Thinking support"
                                  className="lg-select-compact rounded-full border border-border bg-surface px-2 py-0.5 text-[11px] focus:outline-none focus:ring-1 focus:ring-primary/50"
                                >
                                  <option value="off">No thinking</option>
                                  <option value="on">Thinking</option>
                                </select>
                                <button
                                  type="button"
                                  onClick={() => handleRemoveModel(modelId)}
                                  className="text-text-muted hover:text-red-500 rounded p-0.5"
                                >
                                  <span className="material-symbols-outlined text-[12px]">close</span>
                                </button>
                                {caps.reasoning && (
                                  <span className="flex w-full flex-wrap items-center gap-1 border-t border-border/60 pt-1">
                                    <span className="text-[10px] text-text-muted">Levels</span>
                                    {PI_THINKING_LEVELS.map((level) => {
                                      const enabled = (caps.thinkingLevels ?? PI_DEFAULT_THINKING_LEVELS).includes(level);
                                      return (
                                        <button
                                          key={level}
                                          type="button"
                                          onClick={() => toggleThinkingLevel(modelId, level)}
                                          title={enabled ? `${level}: supported` : `${level}: unsupported`}
                                          className={`rounded border px-1 py-0.5 text-[10px] ${
                                            enabled ? "border-brand-500 text-primary" : "border-border text-text-muted hover:text-text-main"
                                          }`}
                                        >
                                          {level}
                                        </button>
                                      );
                                    })}
                                  </span>
                                )}
                              </div>
                            );
                          })
                        )}
                      </div>
                      <div className="flex flex-wrap items-center gap-2">
                        <Button
                          type="button"
                          size="sm"
                          variant="secondary"
                          onClick={() => setModalOpen(true)}
                          disabled={!activeProviders?.length}
                        >
                          <span className="material-symbols-outlined text-[14px] mr-1">add</span>
                          Add Model
                        </Button>
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          onClick={handleAddAllActiveModels}
                          disabled={addingAll}
                          className="text-xs text-primary hover:text-primary-hover"
                        >
                          {addingAll ? "Adding..." : "+ Add All Active Models"}
                        </Button>
                        {selectedModels.length > 0 && (
                          <button
                            type="button"
                            onClick={() => setSelectedModels([])}
                            className="text-xs text-text-muted hover:text-red-500 ml-auto"
                          >
                            Clear all
                          </button>
                        )}
                      </div>
                    </div>
                  </div>
                )}

                {/* Model (one model for other tools except omp) */}
                {tool.id !== "omp" && tool.id !== "pi" && (
                  <div className="kz-field">
                    <span className="kz-field-label">Model</span>
                    <div className="relative w-full min-w-0">
                      <input
                        type="text"
                        value={selectedModel}
                        onChange={(e) => setSelectedModel(e.target.value)}
                        placeholder="provider/model-id"
                        className="h-10 w-full min-w-0 rounded-[14px] pl-3 pr-8 text-sm text-text-main lg-inset focus:outline-none focus:ring-2 focus:ring-brand-500/25"
                      />
                      {selectedModel && (
                        <button
                          onClick={() => setSelectedModel("")}
                          className="absolute right-2 top-1/2 flex size-7 -translate-y-1/2 items-center justify-center rounded-full text-text-muted transition-colors hover:bg-red-500/10 hover:text-red-500"
                          title="Clear"
                        >
                          <span className="material-symbols-outlined" style={{ fontSize: "14px" }}>close</span>
                        </button>
                      )}
                    </div>
                    <button
                      onClick={() => setModalOpen(true)}
                      disabled={!activeProviders?.length}
                      className="kz-pick"
                    >
                      Select Model
                    </button>
                  </div>
                )}
              </div>

              <ToolMessage message={message} />

              {/* Action Buttons */}
              <ToolNotes notes={tool.notes} />

              <div className="kz-actions">
                <div className="contents">
                  <Button
                    variant="primary"
                    size="md"
                    onClick={handleApply}
                    disabled={applying || checking}
                  >
                    <span className="material-symbols-outlined text-[14px] mr-1">save</span>{applying ? "Applying..." : "Apply"}
                  </Button>
                  {status?.has9Router && (
                    <Button
                      variant="secondary"
                      size="md"
                      onClick={handleRestore}
                      disabled={restoring || checking}
                    >
                      <span className="material-symbols-outlined text-[14px] mr-1">restore</span>Reset
                    </Button>
                  )}
                </div>
                <Button
                  variant="ghost"
                  size="md"
                  onClick={() => setShowManualConfigModal(true)}
                >
                  <span className="material-symbols-outlined text-[14px] mr-1">content_copy</span>
                  Manual Config
                </Button>
              </div>
            </>
          )}
        </div>
      )}

      <ModelSelectModal
        isOpen={modalOpen}
        onClose={() => setModalOpen(false)}
        onSelect={handleSelectModel}
        activeProviders={activeProviders}
      />

      <ManualConfigModal
        isOpen={showManualConfigModal}
        onClose={() => setShowManualConfigModal(false)}
        title={`${tool.name} Configuration`}
        configs={getManualConfigContent()}
      />
    </Card>
  );
}
