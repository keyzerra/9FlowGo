"use client";

import { useState, useEffect, useRef, useCallback } from "react";
import { Card, Button, ModelSelectModal, ManualConfigModal } from "@/shared/components";
import { useModelCaps } from "@/shared/hooks/useModelCaps";
import { Advanced, Checking, NotInstalled, ToolMessage, ToolNotes, ToolSectionHeader } from "./ToolPage";
import BaseUrlSelect from "./BaseUrlSelect";
import { rememberEndpoint } from "./cliEndpointPresets";
import ApiKeySelect from "./ApiKeySelect";
import { matchKnownEndpoint } from "./cliEndpointMatch";

const ENDPOINT = "/api/cli-tools/grok-build-settings";
const MODEL_SLOT = "9flowgo";
const SUBAGENT_TYPES = [
  { id: "general-purpose", label: "General-purpose", help: "Implementation, testing, and full-capability delegated tasks" },
  { id: "explore", label: "Explore", help: "Read-only codebase research and investigation" },
  { id: "plan", label: "Plan", help: "Architecture and implementation planning" },
];

function ModelField({ label, value, placeholder, onChange, onSelect, disabled, help }) {
  return (
    <div className="kz-field">
      <span className="kz-field-label">{label}{help && <span className="kz-field-help">{help}</span>}</span>
      <div className="relative w-full min-w-0">
        <input
          type="text"
          value={value}
          onChange={(event) => onChange(event.target.value)}
          placeholder={placeholder}
          className="h-10 w-full min-w-0 rounded-[14px] pl-3 pr-8 text-sm text-text-main lg-inset focus:outline-none focus:ring-2 focus:ring-brand-500/25"
        />
        {value && (
          <button
            type="button"
            onClick={() => onChange("")}
            className="absolute right-2 top-1/2 flex size-7 -translate-y-1/2 items-center justify-center rounded-full text-text-muted transition-colors hover:bg-red-500/10 hover:text-red-500"
            title="Clear (inherit main model for subagents)"
          >
            <span className="material-symbols-outlined" style={{ fontSize: "14px" }}>close</span>
          </button>
        )}
      </div>
      <button
        type="button"
        onClick={onSelect}
        disabled={disabled}
        className="kz-pick"
      >
        Select
      </button>
    </div>
  );
}

export default function GrokBuildToolCard({
  tool,
  isExpanded,
  hasActiveProviders,
  apiKeys,
  activeProviders,
  cloudEnabled,
  initialStatus,
  tunnelEnabled,
  tunnelPublicUrl,
  tailscaleEnabled,
  tailscaleUrl,
}) {
  const { getCaps } = useModelCaps();
  const getContextWindow = (model) => getCaps(model)?.contextWindow || null;
  const initialModel = initialStatus?.settings?.model?.model || "";
  const initialSubagents = Object.fromEntries(
    SUBAGENT_TYPES
      .map((type) => [type.id, initialStatus?.settings?.subagentModels?.[type.id]?.model])
      .filter(([, model]) => Boolean(model)),
  );
  const [grokStatus, setGrokStatus] = useState(initialStatus || null);
  const [checking, setChecking] = useState(false);
  const [applying, setApplying] = useState(false);
  const [restoring, setRestoring] = useState(false);
  const [message, setMessage] = useState(null);
  const [selectedApiKey, setSelectedApiKey] = useState(apiKeys?.[0]?.key || "");
  const [selectedModel, setSelectedModel] = useState(initialModel);
  const [subagentModels, setSubagentModels] = useState(initialSubagents);
  const [modelTarget, setModelTarget] = useState(null); // "main" or subagent type
  const [modelAliases, setModelAliases] = useState({});
  const [showManualConfigModal, setShowManualConfigModal] = useState(false);
  const [customBaseUrl, setCustomBaseUrl] = useState("");
  const hasFetchedStatus = useRef(Boolean(initialStatus));

  const configuredModel = grokStatus?.settings?.model;
  const currentBaseUrl = configuredModel?.base_url || "";
  const configStatus = !grokStatus?.installed
    ? null
    : !configuredModel?.base_url
      ? "not_configured"
      : matchKnownEndpoint(configuredModel.base_url, { tunnelPublicUrl, tailscaleUrl })
        ? "configured"
        : "other";

  const hydrateForm = useCallback((status) => {
    const mainModel = status?.settings?.model?.model || "";
    const configuredSubagents = Object.fromEntries(
      SUBAGENT_TYPES
        .map((type) => [type.id, status?.settings?.subagentModels?.[type.id]?.model])
        .filter(([, model]) => Boolean(model)),
    );
    setSelectedModel(mainModel);
    setSubagentModels(configuredSubagents);
  }, []);

  const fetchModelAliases = useCallback(async () => {
    try {
      const res = await fetch("/api/models/alias");
      const data = await res.json();
      if (res.ok) setModelAliases(data.aliases || {});
    } catch (error) {
      console.log("Error fetching model aliases:", error);
    }
  }, []);

  const checkStatus = useCallback(async ({ hydrate = false } = {}) => {
    setChecking(true);
    try {
      const res = await fetch(ENDPOINT);
      const status = await res.json();
      setGrokStatus(status);
      hasFetchedStatus.current = true;
      if (hydrate) hydrateForm(status);
    } catch (error) {
      setGrokStatus({ installed: false, error: error.message });
    } finally {
      setChecking(false);
    }
  }, [hydrateForm]);

  useEffect(() => {
    if (!isExpanded) return;
    let cancelled = false;
    const synchronize = async () => {
      if (!hasFetchedStatus.current) await checkStatus({ hydrate: true });
      if (!cancelled) await fetchModelAliases();
    };
    synchronize();
    return () => { cancelled = true; };
  }, [isExpanded, checkStatus, fetchModelAliases]);

  const getEffectiveBaseUrl = () => {
    const url = customBaseUrl || (typeof window !== "undefined"
      ? window.location.origin.replace("://localhost", "://127.0.0.1")
      : "http://127.0.0.1:20128");
    return url.endsWith("/v1") ? url : `${url}/v1`;
  };

  const handleApply = async () => {
    setApplying(true);
    setMessage(null);
    try {
      const keyToUse = selectedApiKey?.trim()
        || (apiKeys?.length > 0 ? apiKeys[0].key : null)
        || (!cloudEnabled ? "sk_9flowgo" : null);
      const mappedSubagents = {};
      for (const type of SUBAGENT_TYPES) {
        const model = subagentModels[type.id]?.trim();
        if (model) mappedSubagents[type.id] = { model, contextWindow: getContextWindow(model) };
      }

      const res = await fetch(ENDPOINT, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          baseUrl: getEffectiveBaseUrl(),
          apiKey: keyToUse,
          model: selectedModel,
          contextWindow: getContextWindow(selectedModel),
          subagentModels: mappedSubagents,
        }),
      });
      const data = await res.json();
      if (res.ok) {
        // Remember the endpoint so it stays selectable next time
        rememberEndpoint(getEffectiveBaseUrl(), { tunnelPublicUrl, tailscaleUrl });
        setMessage({ type: "success", text: "Main and subagent models applied successfully!" });
        checkStatus();
      } else {
        setMessage({ type: "error", text: data.error || "Failed to apply settings" });
      }
    } catch (error) {
      setMessage({ type: "error", text: error.message });
    } finally {
      setApplying(false);
    }
  };

  const handleReset = async () => {
    setRestoring(true);
    setMessage(null);
    try {
      const res = await fetch(ENDPOINT, { method: "DELETE" });
      const data = await res.json();
      if (res.ok) {
        setMessage({ type: "success", text: "Settings reset successfully!" });
        setSelectedModel("");
        setSubagentModels({});
        checkStatus();
      } else {
        setMessage({ type: "error", text: data.error || "Failed to reset settings" });
      }
    } catch (error) {
      setMessage({ type: "error", text: error.message });
    } finally {
      setRestoring(false);
    }
  };

  const handleModelSelect = (model) => {
    if (modelTarget === "main") {
      setSelectedModel(model.value);
    } else if (modelTarget) {
      setSubagentModels((current) => ({ ...current, [modelTarget]: model.value }));
    }
    setModelTarget(null);
  };

  const getManualConfigs = () => {
    const keyToUse = selectedApiKey?.trim()
      || (!cloudEnabled ? "sk_9flowgo" : "<API_KEY_FROM_DASHBOARD>");
    const baseUrl = getEffectiveBaseUrl();
    const mainModel = selectedModel || "provider/model-id";
    const blocks = [
      `[models]\ndefault = "${MODEL_SLOT}"`,
      `[model.${MODEL_SLOT}]\nmodel = "${mainModel}"\nbase_url = "${baseUrl}"\nname = "9FlowGo"\ndescription = "Routed via 9FlowGo gateway"\napi_backend = "chat_completions"\napi_key = "${keyToUse}"\ncontext_window = ${getContextWindow(mainModel) || 200000}`,
    ];
    const mappings = [];
    for (const type of SUBAGENT_TYPES) {
      const model = subagentModels[type.id]?.trim();
      if (!model) continue;
      const slot = `${MODEL_SLOT}-${type.id}`;
      mappings.push(`${type.id} = "${slot}"`);
      blocks.push(`[model.${slot}]\nmodel = "${model}"\nbase_url = "${baseUrl}"\nname = "9FlowGo ${type.id}"\ndescription = "Routed via 9FlowGo gateway"\napi_backend = "chat_completions"\napi_key = "${keyToUse}"\ncontext_window = ${getContextWindow(model) || 200000}`);
    }
    if (mappings.length) blocks.splice(1, 0, `[subagents.models]\n${mappings.join("\n")}`);
    return [{ filename: "~/.grok/config.toml", content: `${blocks.join("\n\n")}\n` }];
  };

  return (
    <Card padding="sm" className="kz-tool-card">
      <ToolSectionHeader>
        {configStatus === "configured" && <span className="kz-tag kz-tag-success text-[11px]">Connected</span>}
        {configStatus === "not_configured" && <span className="kz-tag kz-tag-warning text-[11px]">Not configured</span>}
        {configStatus === "other" && <span className="kz-tag kz-tag-info text-[11px]">Other</span>}
      </ToolSectionHeader>

      {isExpanded && (
        <div className="flex flex-col gap-4">
          {checking && <Checking />}

          {!checking && grokStatus && !grokStatus.installed && <NotInstalled onManualConfig={() => setShowManualConfigModal(true)} />}

          {!checking && grokStatus?.installed && (
            <>
              <div className="kz-fields">
                <div className="kz-field is-endpoint">
                  <span className="kz-field-label">Address</span>
                  <BaseUrlSelect value={customBaseUrl || getEffectiveBaseUrl()} onChange={setCustomBaseUrl} requiresExternalUrl={tool.requiresExternalUrl} tunnelEnabled={tunnelEnabled} tunnelPublicUrl={tunnelPublicUrl} tailscaleEnabled={tailscaleEnabled} tailscaleUrl={tailscaleUrl} currentUrl={currentBaseUrl} />
                </div>

                {configuredModel?.base_url && (
                  <div className="kz-field is-current">
                    <span>The tool uses now</span>
                    <span translate="no" className="truncate font-mono">{configuredModel.base_url} · {configuredModel.model}{configuredModel.context_window ? ` · ${(configuredModel.context_window / 1000).toLocaleString()}K ctx` : ""}</span>
                  </div>
                )}

                <div className="kz-field is-key">
                  <span className="kz-field-label">API Key</span>
                  <ApiKeySelect value={selectedApiKey} onChange={setSelectedApiKey} apiKeys={apiKeys} cloudEnabled={cloudEnabled} />
                </div>

                <ModelField label="Main Model" value={selectedModel} onChange={setSelectedModel} placeholder="provider/model-id" onSelect={() => setModelTarget("main")} disabled={!hasActiveProviders} />
              </div>

              <Advanced title="Models for subagents" used={Object.values(subagentModels).some(Boolean)}>
                <p className="kz-field text-sm text-text-muted">Leave blank to inherit Main Model. Each override keeps its own context window.</p>
                {SUBAGENT_TYPES.map((type) => (
                  <ModelField
                    key={type.id}
                    label={type.label}
                    help={type.help}
                    value={subagentModels[type.id] || ""}
                    onChange={(value) => setSubagentModels((current) => ({ ...current, [type.id]: value }))}
                    placeholder={`${selectedModel || "Main Model"} (inherit)`}
                    onSelect={() => setModelTarget(type.id)}
                    disabled={!hasActiveProviders}
                  />
                ))}
              </Advanced>

              <ToolNotes notes={tool.notes} />

              <ToolMessage message={message} />

              <div className="kz-actions">
                <Button variant="primary" size="md" onClick={handleApply} disabled={!selectedModel} loading={applying}><span className="material-symbols-outlined text-[14px] mr-1">save</span>Apply</Button>
                <Button variant="secondary" size="md" onClick={handleReset} disabled={!grokStatus?.has9Router} loading={restoring}><span className="material-symbols-outlined text-[14px] mr-1">restore</span>Reset</Button>
                <Button variant="ghost" size="md" onClick={() => setShowManualConfigModal(true)}><span className="material-symbols-outlined text-[14px] mr-1">content_copy</span>Manual Config</Button>
                {!selectedModel && <span className="kz-actions-hint">Choose a model first.</span>}
              </div>
            </>
          )}
        </div>
      )}

      {modelTarget && (
        <ModelSelectModal
          isOpen={Boolean(modelTarget)}
          onClose={() => setModelTarget(null)}
          onSelect={handleModelSelect}
          selectedModel={modelTarget === "main" ? selectedModel : subagentModels[modelTarget] || ""}
          activeProviders={activeProviders}
          modelAliases={modelAliases}
          title={modelTarget === "main" ? "Select Main Model for Grok Build" : `Select ${SUBAGENT_TYPES.find((type) => type.id === modelTarget)?.label || "Subagent"} Model`}
        />
      )}

      <ManualConfigModal isOpen={showManualConfigModal} onClose={() => setShowManualConfigModal(false)} title="Grok Build - Manual Configuration" configs={getManualConfigs()} />
    </Card>
  );
}
