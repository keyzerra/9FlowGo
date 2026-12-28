"use client";

import { useState, useEffect } from "react";
import { Card, Button, Input, Modal, ManualConfigModal, ComboFormModal, McpMarketplaceModal, ModelSelectModal, Toggle } from "@/shared/components";
import { Advanced, Checking, NotInstalled, Option, Options, RemoveButton, ToolMessage, ToolSectionHeader } from "./ToolPage";
import BaseUrlSelect from "./BaseUrlSelect";
import { rememberEndpoint } from "./cliEndpointPresets";
import ApiKeySelect from "./ApiKeySelect";

const ENDPOINT = "/api/cli-tools/cowork-settings";

const stripV1 = (url) => (url || "").replace(/\/v1\/?$/, "");
const ensureV1 = (url) => {
  const trimmed = (url || "").replace(/\/+$/, "");
  if (!trimmed) return "";
  return /\/v1$/.test(trimmed) ? trimmed : `${trimmed}/v1`;
};

export default function CoworkToolCard({
  tool,
  isExpanded,
  baseUrl,
  apiKeys,
  activeProviders,
  hasActiveProviders,
  cloudEnabled,
  cloudUrl,
  tunnelEnabled,
  tunnelPublicUrl,
  tailscaleEnabled,
  tailscaleUrl,
  initialStatus,
}) {
  const [status, setStatus] = useState(initialStatus || null);
  const [checking, setChecking] = useState(false);
  const [applying, setApplying] = useState(false);
  const [restoring, setRestoring] = useState(false);
  const [message, setMessage] = useState(null);
  const [selectedApiKey, setSelectedApiKey] = useState("");
  const [selectedModels, setSelectedModels] = useState([]);
  const [showManualConfigModal, setShowManualConfigModal] = useState(false);
  const [customBaseUrl, setCustomBaseUrl] = useState("");
  const [plugins, setPlugins] = useState([]);
  const [localPlugins, setLocalPlugins] = useState([]);
  const [customPlugins, setCustomPlugins] = useState([]);
  const [modelAliases, setModelAliases] = useState({});
  const [comboModalOpen, setComboModalOpen] = useState(false);
  const [modelSelectOpen, setModelSelectOpen] = useState(false);
  const [marketplaceOpen, setMarketplaceOpen] = useState(false);
  const [addMcpOpen, setAddMcpOpen] = useState(false);
  const [addMcpForm, setAddMcpForm] = useState({ name: "", url: "" });

  useEffect(() => {
    if (apiKeys?.length > 0 && !selectedApiKey) {
      setSelectedApiKey(apiKeys[0].key);
    }
  }, [apiKeys, selectedApiKey]);

  useEffect(() => {
    if (initialStatus) setStatus(initialStatus);
  }, [initialStatus]);

  useEffect(() => {
    if (isExpanded && !status) checkStatus();
  }, [isExpanded]);

  useEffect(() => {
    if (!isExpanded) return;
    fetch("/api/models/alias")
      .then((r) => r.ok ? r.json() : null)
      .then((data) => {
        if (data) setModelAliases(data.aliases || {});
      })
      .catch(() => {});
  }, [isExpanded]);

  useEffect(() => {
    if (status?.cowork?.models?.length) {
      setSelectedModels(status.cowork.models);
    }
    if (status?.cowork?.baseUrl && !customBaseUrl) {
      setCustomBaseUrl(stripV1(status.cowork.baseUrl));
    }
    // Initialize plugins: from current config, fallback to defaultPlugins
    if (Array.isArray(status?.cowork?.plugins) && status.cowork.plugins.length > 0) {
      setPlugins(status.cowork.plugins);
    } else if (plugins.length === 0 && Array.isArray(status?.defaultPlugins)) {
      setPlugins(status.defaultPlugins);
    }
    if (Array.isArray(status?.cowork?.localPlugins)) {
      setLocalPlugins(status.cowork.localPlugins);
    }
    if (Array.isArray(status?.cowork?.customPlugins) && status.cowork.customPlugins.length > 0) {
      setCustomPlugins(status.cowork.customPlugins);
    }
  }, [status]);

  const checkStatus = async () => {
    setChecking(true);
    try {
      const res = await fetch(ENDPOINT);
      const data = await res.json();
      setStatus(data);
    } catch (error) {
      setStatus({ installed: false, error: error.message });
    } finally {
      setChecking(false);
    }
  };

  const getEffectiveBaseUrl = () => ensureV1(customBaseUrl);

  const currentBaseUrl = status?.cowork?.baseUrl || "";

  const getConfigStatus = () => {
    if (!status?.installed) return null;
    const url = status?.cowork?.baseUrl;
    if (!url) return "not_configured";
    return status.has9Router ? "configured" : "other";
  };

  const configStatus = getConfigStatus();

  const handleApply = async () => {
    setMessage(null);
    const effectiveUrl = getEffectiveBaseUrl();

    if (selectedModels.length === 0) {
      setMessage({ type: "error", text: "Please select at least one model" });
      return;
    }

    setApplying(true);
    try {
      const keyToUse = selectedApiKey?.trim()
        || (apiKeys?.length > 0 ? apiKeys[0].key : null)
        || (!cloudEnabled ? "sk_9flowgo" : null);

      const res = await fetch(ENDPOINT, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          baseUrl: effectiveUrl,
          apiKey: keyToUse,
          models: selectedModels,
          plugins,
          localPlugins,
          customPlugins,
        }),
      });
      const data = await res.json();
      if (res.ok) {
        // Remember the endpoint so it stays selectable next time
        rememberEndpoint(getEffectiveBaseUrl(), { tunnelPublicUrl, tailscaleUrl });
        setMessage({ type: "success", text: "Settings applied. Quit & reopen Claude Desktop to load." });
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

  const handleCreateCombo = async ({ name, models }) => {
    try {
      const res = await fetch("/api/combos", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name, models }),
      });
      if (!res.ok) {
        const err = await res.json().catch(() => ({}));
        return err.error || "Failed to create combo";
      }
      if (!selectedModels.includes(name)) {
        setSelectedModels([...selectedModels, name]);
      }
      setComboModalOpen(false);
      setMessage({ type: "success", text: `Combo "${name}" created and added.` });
      return "";
    } catch (error) {
      return error.message;
    }
  };

  const handleAddModel = (model) => {
    const value = model?.value || model?.name || model;
    if (!value || selectedModels.includes(value)) return;
    setSelectedModels((prev) => [...prev, value]);
  };

  const handleRemoveModel = (model) => {
    const value = model?.value || model?.name || model;
    setSelectedModels((prev) => prev.filter((item) => item !== value));
  };

  const handleReset = async () => {
    setRestoring(true);
    setMessage(null);
    try {
      const res = await fetch(ENDPOINT, { method: "DELETE" });
      const data = await res.json();
      if (res.ok) {
        setMessage({ type: "success", text: "Settings reset successfully" });
        setSelectedModels([]);
        setPlugins(status?.defaultPlugins || []);
        setLocalPlugins([]);
        setCustomPlugins([]);
        checkStatus();
      } else {
        setMessage({ type: "error", text: data.error || "Failed to reset" });
      }
    } catch (error) {
      setMessage({ type: "error", text: error.message });
    } finally {
      setRestoring(false);
    }
  };

  const addPlugin = (p) => {
    if (plugins.some((x) => x.name === p.name)) return;
    setPlugins([...plugins, p]);
  };

  const removePlugin = (name) => {
    setPlugins(plugins.filter((p) => p.name !== name));
  };

  const getManualConfigs = () => {
    const keyToUse = (selectedApiKey && selectedApiKey.trim())
      ? selectedApiKey
      : (!cloudEnabled ? "sk_9flowgo" : "<API_KEY_FROM_DASHBOARD>");

    const modelsToShow = selectedModels.length > 0 ? selectedModels : ["provider/model-id"];
    const cfg = {
      inferenceProvider: "gateway",
      inferenceGatewayBaseUrl: getEffectiveBaseUrl() || "https://your-public-host/v1",
      inferenceGatewayApiKey: keyToUse,
      inferenceModels: modelsToShow.map((name) => ({ name })),
    };

    return [{
      filename: "~/Library/Application Support/Claude-3p/configLibrary/<appliedId>.json",
      content: JSON.stringify(cfg, null, 2),
    }];
  };

  const servers = plugins.filter((p) => p.name !== "exa");
  const exaEnabled = plugins.some((p) => p.name === "exa");
  const setExa = (on) => {
    const exa = (status?.defaultPlugins || []).find((d) => d.name === "exa");
    setPlugins(on && exa ? [...servers, exa] : servers);
  };
  const localDefs = Array.isArray(status?.localStdioPlugins) ? status.localStdioPlugins : [];
  const browserDef = localDefs.find((p) => p.name === "browsermcp");
  const otherLocal = localDefs.filter((p) => p.name !== "browsermcp");
  const setLocal = (name, on) => setLocalPlugins(on ? [...localPlugins, name] : localPlugins.filter((n) => n !== name));

  return (
    <Card padding="sm" className="kz-tool-card">
      <ToolSectionHeader>
        {configStatus === "configured" && <span className="kz-tag kz-tag-success text-[11px]">Connected</span>}
        {configStatus === "not_configured" && <span className="kz-tag kz-tag-warning text-[11px]">Not configured</span>}
        {configStatus === "other" && <span className="kz-tag kz-tag-info text-[11px]">Other</span>}
      </ToolSectionHeader>

      {isExpanded && (
        <div className="flex flex-col gap-4">
          {checking && (
            <Checking />
          )}

          {!checking && status && !status.installed && (
            <NotInstalled onManualConfig={() => setShowManualConfigModal(true)}>
              <p className="text-sm text-text-muted">Open Claude Desktop → Help → Troubleshooting → Enable Developer mode → Configure third-party inference, then return here.</p>
            </NotInstalled>
          )}

          {!checking && status?.installed && (
            <>
              <div className="kz-fields">
                <div className="kz-field is-endpoint">
                  <span className="kz-field-label">Address</span>
                  <BaseUrlSelect
                    value={getEffectiveBaseUrl()}
                    onChange={(url) => setCustomBaseUrl(stripV1(url))}
                    tunnelEnabled={tunnelEnabled}
                    tunnelPublicUrl={tunnelPublicUrl}
                    tailscaleEnabled={tailscaleEnabled}
                    tailscaleUrl={tailscaleUrl}
                    cloudEnabled={cloudEnabled}
                    cloudUrl={cloudUrl}
                    currentUrl={currentBaseUrl}
                  />
                </div>

                {status?.cowork?.baseUrl && (
                  <div className="kz-field is-current">
                    <span>The tool uses now</span>
                    <span translate="no" className="truncate font-mono">
                      {status.cowork.baseUrl}
                    </span>
                  </div>
                )}

                <div className="kz-field is-key">
                  <span className="kz-field-label">API Key</span>
                  <ApiKeySelect value={selectedApiKey} onChange={setSelectedApiKey} apiKeys={apiKeys} cloudEnabled={cloudEnabled} />
                </div>

                <div className="kz-field">
                  <span className="kz-field-label">Models</span>
                  <div className="flex-1 flex items-center gap-2">
                    <div className="flex-1 flex flex-wrap items-center gap-1.5 min-h-9 px-3 py-1.5 lg-inset rounded-[18px]">
                      {selectedModels.length === 0 ? (
                        <span className="text-xs text-text-muted">No models selected</span>
                      ) : (
                        selectedModels.map((m) => (
                          <span key={m} className="kz-tag kz-tag-neutral text-xs">
                            {m}
                            <button aria-label="Remove" title="Remove" onClick={() => handleRemoveModel(m)} className="ml-0.5 hover:text-red-500">
                              <span className="material-symbols-outlined text-[12px]">close</span>
                            </button>
                          </span>
                        ))
                      )}
                    </div>
                    <button onClick={() => setComboModalOpen(true)} disabled={!hasActiveProviders} className="kz-pick">+ Combo</button>
                  </div>
                </div>
              </div>

              <Advanced title="MCP and tools" used={customPlugins.length + localPlugins.length > 0}>
                <section className="flex flex-col gap-2">
                  <h3 className="kz-field-label">MCP</h3>
                  {servers.length === 0 && customPlugins.length === 0 ? (
                    <p className="text-xs text-text-muted">No MCPs added</p>
                  ) : (
                    <Options>
                      {servers.map((p) => (
                        <Option
                          key={p.name}
                          icon="extension"
                          title={<span translate="no">{p.title || p.name}</span>}
                          tag={p.oauth && <span className="kz-tag kz-tag-neutral text-[11px]">OAuth</span>}
                          control={<RemoveButton onClick={() => removePlugin(p.name)} />}
                        >
                          {p.toolNames?.length > 0 && <span translate="no">{p.toolNames.slice(0, 6).join(", ")}{p.toolNames.length > 6 && ` +${p.toolNames.length - 6}`}</span>}
                        </Option>
                      ))}
                      {customPlugins.map((p) => (
                        <Option
                          key={p.name}
                          icon="link"
                          title={<span translate="no">{p.name}</span>}
                          tag={<span className="kz-tag kz-tag-neutral text-[11px]">custom</span>}
                          control={<RemoveButton onClick={() => setCustomPlugins(customPlugins.filter((x) => x.name !== p.name))} />}
                        >
                          <span translate="no">{p.url}</span>
                        </Option>
                      ))}
                    </Options>
                  )}
                  <div className="flex flex-wrap items-center gap-2">
                    <Button variant="secondary" size="sm" onClick={() => setMarketplaceOpen(true)}>+ Browse</Button>
                    <Button variant="secondary" size="sm" onClick={() => { setAddMcpForm({ name: "", url: "" }); setAddMcpOpen(true); }}>+ Custom</Button>
                    <a href="https://mcp.so" target="_blank" rel="noopener noreferrer" className="px-1 text-xs text-text-muted underline underline-offset-2 hover:text-text-main">Find MCPs →</a>
                  </div>
                </section>

                <section className="flex flex-col gap-2">
                  <h3 className="kz-field-label">Tools</h3>
                  <Options>
                    <Option
                      icon="travel_explore"
                      title="Web Search & Fetch (Exa)"
                      control={<Toggle checked={exaEnabled} title="Web Search & Fetch (Exa)" onChange={setExa} />}
                    >
                      Replaces built-in WebSearch/WebFetch. Auto-strips duplicates from tool list.
                    </Option>
                    {browserDef && (
                      <Option
                        icon="web"
                        title="Browser Control (Browser MCP)"
                        control={<Toggle checked={localPlugins.includes("browsermcp")} title="Browser Control (Browser MCP)" onChange={(on) => setLocal("browsermcp", on)} />}
                      >
                        <span>Works in the Chrome you have open, in place of Cowork&apos;s own browser tools.</span>{" "}
                        <a href={browserDef.extensionUrl} target="_blank" rel="noopener noreferrer" className="underline underline-offset-2 hover:text-text-main">Install Chrome extension</a>
                      </Option>
                    )}
                  </Options>
                </section>

                {otherLocal.length > 0 && (
                  <section className="flex flex-col gap-2">
                    <h3 className="kz-field-label">Local Plugins</h3>
                    <Options>
                      {otherLocal.map((p) => (
                        <Option
                          key={p.name}
                          icon="terminal"
                          title={<span translate="no">{p.title}</span>}
                          tag={<span className="kz-tag kz-tag-neutral text-[11px]">stdio</span>}
                          control={<Toggle checked={localPlugins.includes(p.name)} title={p.title} onChange={(on) => setLocal(p.name, on)} />}
                        >
                          <span>{p.description}</span>{" "}
                          {p.extensionUrl && <a href={p.extensionUrl} target="_blank" rel="noopener noreferrer" className="underline underline-offset-2 hover:text-text-main">Install Chrome extension</a>}
                        </Option>
                      ))}
                    </Options>
                    <p className="text-xs text-text-muted">These run on this computer with npx, so Node.js has to be installed.</p>
                  </section>
                )}
              </Advanced>

              <ToolMessage message={message} />

              <div className="kz-actions">
                <Button variant="primary" size="md" onClick={handleApply} disabled={selectedModels.length === 0} loading={applying}>
                  <span className="material-symbols-outlined text-[14px] mr-1">save</span>Apply
                </Button>
                <Button variant="secondary" size="md" onClick={handleReset} disabled={!status.has9Router} loading={restoring}>
                  <span className="material-symbols-outlined text-[14px] mr-1">restore</span>Reset
                </Button>
                <Button variant="ghost" size="md" onClick={() => setShowManualConfigModal(true)}>
                  <span className="material-symbols-outlined text-[14px] mr-1">content_copy</span>Manual Config
                </Button>
                {selectedModels.length === 0 && <span className="kz-actions-hint">Choose a model first.</span>}
              </div>
            </>
          )}
        </div>
      )}

      <ManualConfigModal
        isOpen={showManualConfigModal}
        onClose={() => setShowManualConfigModal(false)}
        title="Claude Cowork - Manual Configuration"
        configs={getManualConfigs()}
      />

      {comboModalOpen && (
        <ComboFormModal
          isOpen={comboModalOpen}
          combo={null}
          onClose={() => setComboModalOpen(false)}
          onSave={handleCreateCombo}
          activeProviders={activeProviders}
          forcePrefix="claude-"
          title="Combo for Cowork"
          added={selectedModels}
          onToggle={(name) => (selectedModels.includes(name) ? handleRemoveModel(name) : handleAddModel(name))}
        />
      )}

      {modelSelectOpen && (
        <ModelSelectModal
          isOpen={modelSelectOpen}
          onClose={() => setModelSelectOpen(false)}
          onSelect={handleAddModel}
          onDeselect={handleRemoveModel}
          activeProviders={activeProviders}
          modelAliases={modelAliases}
          title="Select Cowork Model"
          addedModelValues={selectedModels}
          closeOnSelect={false}
        />
      )}

      <McpMarketplaceModal
        isOpen={marketplaceOpen}
        onClose={() => setMarketplaceOpen(false)}
        onAdd={addPlugin}
        addedNames={plugins.map((p) => p.name)}
      />

      <Modal
        isOpen={addMcpOpen}
        onClose={() => setAddMcpOpen(false)}
        title="Add Custom MCP"
        size="sm"
        footer={
          <>
            <Button variant="ghost" onClick={() => setAddMcpOpen(false)}>Cancel</Button>
            <Button
              variant="primary"
              disabled={!addMcpForm.name.trim() || !addMcpForm.url.trim()}
              onClick={() => {
                const name = addMcpForm.name.trim();
                if (!name || !addMcpForm.url.trim()) return;
                setCustomPlugins((prev) => [...prev.filter((x) => x.name !== name), { name, url: addMcpForm.url.trim(), transport: "sse", custom: true }]);
                setAddMcpOpen(false);
              }}
            >
              Add
            </Button>
          </>
        }
      >
        <div className="flex flex-col gap-4">
          <Input
            label="Name"
            placeholder="my-mcp"
            value={addMcpForm.name}
            onChange={(e) => setAddMcpForm((f) => ({ ...f, name: e.target.value.replace(/\s+/g, "-").toLowerCase() }))}
          />
          <Input
            label="SSE URL"
            placeholder="https://your-mcp-server.com/sse"
            value={addMcpForm.url}
            onChange={(e) => setAddMcpForm((f) => ({ ...f, url: e.target.value }))}
          />
        </div>
      </Modal>
    </Card>
  );
}
