"use client";

import { useState, useEffect, useCallback } from "react";
import { Card, Button, Input, ModelSelectModal, Modal } from "@/shared/components";
import { Option, Options, ToolMessage } from "./ToolPage";
import { TOOL_HOSTS } from "@/shared/constants/mitmToolHosts";
import Image from "next/image";

// "Gemini 4 Neon (High)" and its siblings become one group with a field per
// level. A model without siblings goes under the others.
function groupModels(models = []) {
  const groups = new Map();
  for (const model of models) {
    const [, family, level, rest] = model.name.match(/^(.*?) \((.+?)\)(.*)$/) || [null, model.name, "", ""];
    if (!groups.has(family)) groups.set(family, []);
    groups.get(family).push({ alias: model.alias, name: model.name, label: `${level}${rest}` });
  }
  const families = [];
  const single = [];
  for (const [name, members] of groups) {
    if (members.length > 1) families.push({ name, models: members });
    else single.push({ ...members[0], label: members[0].name });
  }
  if (single.length > 0) families.push({ name: "Other models", other: true, models: single });
  return families;
}

/**
 * Per-tool MITM card — shows DNS status + model mappings.
 * - Auto-saves model mapping on blur or modal select
 * - Skips sudo modal if password is already cached
 * - Model mappings can only be edited when DNS is active
 */
export default function MitmToolCard({
  tool,
  isExpanded,
  onToggle,
  serverRunning,
  dnsActive,
  hasCachedPassword,
  needsSudoPassword,
  isWin,
  apiKeys,
  activeProviders,
  hasActiveProviders,
  modelAliases = {},
  cloudEnabled,
  onDnsChange,
}) {
  const [loading, setLoading] = useState(false);
  const [warning, setWarning] = useState(null);
  const [showPasswordModal, setShowPasswordModal] = useState(false);
  const [sudoPassword, setSudoPassword] = useState("");
  const [pendingDnsAction, setPendingDnsAction] = useState(null);
  const [modalError, setModalError] = useState(null);
  const [modelMappings, setModelMappings] = useState({});
  const [modalOpen, setModalOpen] = useState(false);
  const [currentEditingAlias, setCurrentEditingAlias] = useState(null);

  const mitmHosts = TOOL_HOSTS[tool.id] ?? [];
  const canRunWithoutPassword = isWin || hasCachedPassword || needsSudoPassword === false;

  useEffect(() => {
    if (isExpanded) loadSavedMappings();
  }, [isExpanded]);

  const loadSavedMappings = async () => {
    try {
      const res = await fetch(`/api/cli-tools/antigravity-mitm/alias?tool=${tool.id}`);
      if (res.ok) {
        const data = await res.json();
        if (Object.keys(data.aliases || {}).length > 0) setModelMappings(data.aliases);
      }
    } catch { /* ignore */ }
  };

  const saveMappings = useCallback(async (mappings) => {
    try {
      await fetch("/api/cli-tools/antigravity-mitm/alias", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ tool: tool.id, mappings }),
      });
    } catch { /* ignore */ }
  }, [tool.id]);

  const handleMappingBlur = (alias, value) => {
    saveMappings({ ...modelMappings, [alias]: value });
  };

  const handleModelMappingChange = (alias, value) => {
    setModelMappings(prev => ({ ...prev, [alias]: value }));
  };

  const openModelSelector = (alias) => {
    setCurrentEditingAlias(alias);
    setModalOpen(true);
  };

  const handleModelSelect = (model) => {
    if (!currentEditingAlias || model.isPlaceholder) return;
    const updated = { ...modelMappings, [currentEditingAlias]: model.value };
    setModelMappings(updated);
    saveMappings(updated);
  };

  const handleDnsToggle = () => {
    if (!serverRunning) return;
    const action = dnsActive ? "disable" : "enable";
    if (canRunWithoutPassword) {
      doDnsAction(action, "");
    } else {
      setPendingDnsAction(action);
      setShowPasswordModal(true);
      setModalError(null);
    }
  };

  const doDnsAction = async (action, password) => {
    setLoading(true);
    setWarning(null);
    try {
      const res = await fetch("/api/cli-tools/antigravity-mitm", {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ tool: tool.id, action, sudoPassword: password }),
      });
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || "Failed to toggle DNS");

      if (action === "enable") {
        setWarning(`Restart ${tool.name} to apply changes`);
      }

      setShowPasswordModal(false);
      setSudoPassword("");
      onDnsChange?.(data);
    } catch { /* ignore */ } finally {
      setLoading(false);
      setPendingDnsAction(null);
    }
  };

  const handleConfirmPassword = () => {
    if (!sudoPassword.trim()) {
      setModalError("Sudo password is required");
      return;
    }
    doDnsAction(pendingDnsAction, sudoPassword);
  };

  const groups = groupModels(tool.defaultModels);
  const chosen = Object.values(modelMappings).filter(Boolean).length;
  const renderModel = ({ alias, label }) => (
    <div key={alias} className="kz-field is-half">
      <label htmlFor={`${tool.id}-${alias}`} translate="no" data-i18n-skip="true" className="kz-field-label">{label}</label>
      <div className="relative min-w-0">
        <input
          id={`${tool.id}-${alias}`}
          type="text"
          value={modelMappings[alias] || ""}
          onChange={(e) => handleModelMappingChange(alias, e.target.value)}
          onBlur={(e) => handleMappingBlur(alias, e.target.value)}
          placeholder="provider/model-id"
          disabled={!dnsActive}
          className="h-10 w-full min-w-0 rounded-[14px] pl-3 pr-9 text-sm text-text-main lg-inset focus:outline-none focus:ring-2 focus:ring-brand-500/25 disabled:cursor-not-allowed disabled:opacity-50"
        />
        {modelMappings[alias] && dnsActive && (
          <button
            type="button"
            onClick={() => {
              handleModelMappingChange(alias, "");
              saveMappings({ ...modelMappings, [alias]: "" });
            }}
            className="absolute right-1.5 top-1/2 flex size-7 -translate-y-1/2 items-center justify-center text-text-muted hover:text-red-500"
            aria-label="Clear"
            title="Clear"
          >
            <span className="material-symbols-outlined text-[16px]" aria-hidden="true">close</span>
          </button>
        )}
      </div>
      <button type="button" onClick={() => openModelSelector(alias)} disabled={!hasActiveProviders || !dnsActive} className="kz-pick">Select</button>
    </div>
  );

  return (
    <>
      <Card padding="sm" className="kz-tool-card">
        <button type="button" className="kz-app-head" aria-expanded={isExpanded} onClick={onToggle}>
          <Image
            src={tool.image}
            alt=""
            width={40}
            height={40}
            className="size-10 shrink-0 rounded-[11px] object-contain"
            sizes="40px"
            onError={(e) => { e.target.style.display = "none"; }}
          />
          <span className="min-w-0 flex-1">
            <span className="flex flex-wrap items-center gap-2">
              <span translate="no" className="text-[0.9375rem] font-medium">{tool.name}</span>
              <span className={`kz-tag text-[11px] ${!serverRunning ? "kz-tag-neutral" : dnsActive ? "kz-tag-success" : "kz-tag-warning"}`}>{!serverRunning ? "Server off" : dnsActive ? "Active" : "DNS off"}</span>
            </span>
            <span className="block text-[0.8125rem] text-text-muted">{chosen > 0 ? <><span translate="no">{chosen}</span> <span>models replaced</span></> : "Use this app with your own models"}</span>
          </span>
          <span className={`material-symbols-outlined text-[20px] text-text-muted transition-transform ${isExpanded ? "rotate-180" : ""}`} aria-hidden="true">expand_more</span>
        </button>

        {isExpanded && (
          <div className="mt-4 flex flex-col gap-4">
            <Options>
              <Option
                icon="alt_route"
                title="Send its requests to 9FlowGo"
                control={(
                  <Button variant={dnsActive ? "danger" : "primary"} size="sm" onClick={handleDnsToggle} disabled={!serverRunning || loading} loading={loading}>
                    {dnsActive ? "Stop DNS" : "Start DNS"}
                  </Button>
                )}
              >
                {!serverRunning ? "Start the MITM server above first." : dnsActive ? "Its requests go through 9FlowGo now." : "Turn on DNS, then choose the models below."}
              </Option>
            </Options>
            {warning && <ToolMessage message={{ type: "info", text: warning }} />}

            {groups.length > 0 ? (
              <section className="flex flex-col gap-2">
                <h3 className="kz-field-label">Models</h3>
                {groups.length === 1 ? <div className="kz-fields">{groups[0].models.map(renderModel)}</div> : groups.map((group) => {
                  const set = group.models.filter((model) => modelMappings[model.alias]).length;
                  return (
                    <details key={group.name} className="kz-tool-more">
                      <summary>
                        {group.other ? <span>{group.name}</span> : <span translate="no" data-i18n-skip="true">{group.name}</span>}
                        <span translate="no" className={`kz-tag text-[11px] ${set ? "kz-tag-info" : "kz-tag-neutral"}`}>{set}/{group.models.length}</span>
                        <span className="material-symbols-outlined kz-tool-more-arrow text-[18px]" aria-hidden="true">expand_more</span>
                      </summary>
                      <div className="kz-fields">{group.models.map(renderModel)}</div>
                    </details>
                  );
                })}
              </section>
            ) : (
              <p className="text-sm text-text-muted">Model mappings will be available soon.</p>
            )}

            {mitmHosts.length > 0 && (
              <details className="kz-tool-more">
                <summary>
                  <span className="material-symbols-outlined text-[18px]" aria-hidden="true">edit_note</span>
                  <span>Set the hosts file by hand</span>
                  <span className="material-symbols-outlined kz-tool-more-arrow text-[18px]" aria-hidden="true">expand_more</span>
                </summary>
                <div className="flex flex-col gap-2">
                  <p className="text-sm text-text-muted">Only needed if Start DNS does not work. Add these lines:</p>
                  <pre translate="no" className="kz-code !whitespace-pre">{mitmHosts.map((h) => `127.0.0.1 ${h}`).join("\n")}</pre>
                </div>
              </details>
            )}
          </div>
        )}
      </Card>

      <Modal
        isOpen={showPasswordModal}
        onClose={() => { setShowPasswordModal(false); setSudoPassword(""); setModalError(null); }}
        title="Sudo Password Required"
        size="sm"
        footer={
          <>
            <Button variant="ghost" size="sm" onClick={() => { setShowPasswordModal(false); setSudoPassword(""); setModalError(null); }} disabled={loading}>
              Cancel
            </Button>
            <Button variant="primary" size="sm" onClick={handleConfirmPassword} loading={loading}>
              Confirm
            </Button>
          </>
        }
      >
        <div className="flex flex-col gap-4">
          <div className="flex items-start gap-3 p-3 bg-amber-500/10 border border-amber-500/30 rounded-[12px]">
            <span aria-hidden="true" className="material-symbols-outlined text-amber-700 dark:text-amber-400 text-[20px]">warning</span>
            <p className="text-xs text-text-muted">Required to modify /etc/hosts and flush DNS cache</p>
          </div>
          <Input
            label="Sudo password"
            type="password"
            autoComplete="current-password"
            placeholder="Enter sudo password"
            value={sudoPassword}
            onChange={(e) => setSudoPassword(e.target.value)}
            onKeyDown={(e) => { if (e.key === "Enter" && !loading) handleConfirmPassword(); }}
          />
          {modalError && (
            <div role="alert" className="flex items-center gap-2 px-2 py-1.5 rounded text-xs bg-red-500/10 text-red-700 dark:text-red-400">
              <span aria-hidden="true" className="material-symbols-outlined text-[14px]">error</span>
              <span>{modalError}</span>
            </div>
          )}
        </div>
      </Modal>

      {/* Model Select Modal */}
      {modalOpen && (
        <ModelSelectModal
          isOpen={modalOpen}
          onClose={() => setModalOpen(false)}
          onSelect={handleModelSelect}
          selectedModel={currentEditingAlias ? modelMappings[currentEditingAlias] : null}
          activeProviders={activeProviders}
          modelAliases={modelAliases}
          title={`Select model for ${currentEditingAlias}`}
        />
      )}
    </>
  );
}
