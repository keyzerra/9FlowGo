"use client";

import { useState, useEffect, useCallback } from "react";
import { Card, Button, Input, Modal } from "@/shared/components";
import { ToolMessage, ToolSectionHeader } from "./ToolPage";

const DEFAULT_MITM_ROUTER_BASE = "http://localhost:20128";
const HOW = [
  "The app sends a request to its own maker.",
  "DNS on this computer leads it to the MITM server instead.",
  "The MITM server hands it to 9FlowGo, which asks the model you chose.",
  "The answer goes back to the app as if it came from its maker.",
];

/**
 * Shared MITM infrastructure card — manages SSL cert + server start/stop.
 * DNS per-tool is handled separately in MitmToolCard.
 */
export default function MitmServerCard({ apiKeys, cloudEnabled, onStatusChange }) {
  const [status, setStatus] = useState(null);
  const [loading, setLoading] = useState(false);
  const [showPasswordModal, setShowPasswordModal] = useState(false);
  const [sudoPassword, setSudoPassword] = useState("");
  const [selectedApiKey, setSelectedApiKey] = useState(() => apiKeys?.[0]?.key || "");
  const [pendingAction, setPendingAction] = useState(null);
  const [modalError, setModalError] = useState(null);
  const [actionError, setActionError] = useState(null);
  const [mitmRouterBaseUrl, setMitmRouterBaseUrl] = useState(DEFAULT_MITM_ROUTER_BASE);
  const [port443Conflict, setPort443Conflict] = useState(null);

  const serverIsWindows = status?.isWin === true;
  const canRunWithoutPassword = serverIsWindows || status?.hasCachedPassword || status?.needsSudoPassword === false;
  const isAdmin = status?.isAdmin !== false;
  // No privilege: not admin/root AND (Win OR no cached sudo password)
  const noPrivilege = !isAdmin && (serverIsWindows || (!status?.hasCachedPassword && status?.needsSudoPassword !== false));

  const fetchStatus = useCallback(async () => {
    try {
      const res = await fetch("/api/cli-tools/antigravity-mitm");
      if (res.ok) {
        const data = await res.json();
        setStatus(data);
        if (data.mitmRouterBaseUrl) {
          setMitmRouterBaseUrl(data.mitmRouterBaseUrl);
        }
        onStatusChange?.(data);
      }
    } catch {
      setStatus({ running: false, certExists: false, dnsStatus: {} });
    }
  }, [onStatusChange]);

  useEffect(() => {
    queueMicrotask(() => {
      fetchStatus();
    });
  }, [fetchStatus]);

  const handleAction = (action) => {
    setActionError(null);
    // Wait for status to load before deciding whether to show sudo modal
    if (!status) return;
    if (canRunWithoutPassword) {
      doAction(action, "");
    } else {
      setPendingAction(action);
      setShowPasswordModal(true);
      setModalError(null);
    }
  };

  const doAction = async (action, password, forceKillPort443 = false) => {
    setLoading(true);
    setActionError(null);
    try {
      let res;
      if (action === "trust-cert") {
        res = await fetch("/api/cli-tools/antigravity-mitm", {
          method: "PATCH",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ action: "trust-cert", sudoPassword: password }),
        });
      } else if (action === "start") {
        const keyToUse = selectedApiKey?.trim()
          || (apiKeys?.length > 0 ? apiKeys[0].key : null)
          || (!cloudEnabled ? "sk_9flowgo" : null);
        res = await fetch("/api/cli-tools/antigravity-mitm", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            apiKey: keyToUse,
            sudoPassword: password,
            mitmRouterBaseUrl: mitmRouterBaseUrl.trim() || DEFAULT_MITM_ROUTER_BASE,
            forceKillPort443,
          }),
        });
      } else {
        res = await fetch("/api/cli-tools/antigravity-mitm", {
          method: "DELETE",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ sudoPassword: password }),
        });
      }
      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        if (data.code === "PORT_443_BUSY" && data.portOwner) {
          setShowPasswordModal(false);
          setPort443Conflict({ owner: data.portOwner, password });
          return;
        }
        setActionError(data.error || `Failed to ${action} MITM server`);
        return;
      }
      setShowPasswordModal(false);
      setSudoPassword("");
      setPort443Conflict(null);
      await fetchStatus();
    } catch (e) {
      setActionError(e.message || "Network error");
    } finally {
      setLoading(false);
      setPendingAction(null);
    }
  };

  const handleKillAndStart = () => {
    const pwd = port443Conflict?.password || "";
    doAction("start", pwd, true);
  };

  const handleConfirmPassword = () => {
    if (!sudoPassword.trim()) {
      setModalError("Sudo password is required");
      return;
    }
    doAction(pendingAction, sudoPassword);
  };

  const isRunning = status?.running;

  return (
    <>
      <Card padding="sm" className="kz-tool-card">
        <ToolSectionHeader title="MITM Server">
          <span className={`kz-tag text-[11px] ${isRunning ? "kz-tag-success" : "kz-tag-neutral"}`}>{isRunning ? "Running" : "Stopped"}</span>
        </ToolSectionHeader>

        <div className="flex flex-col gap-4">
          <ul className="kz-checks">
            {[
              { label: "Certificate made", ok: status?.certExists },
              { label: "Certificate trusted", ok: status?.certTrusted },
              { label: "Server running", ok: isRunning },
            ].map(({ label, ok }) => (
              <li key={label} className={ok ? "is-ok" : ""}>
                <span className="material-symbols-outlined text-[18px]" aria-hidden="true">{ok ? "check_circle" : "radio_button_unchecked"}</span>
                <span>{label}</span>
              </li>
            ))}
          </ul>

          <div className="kz-fields">
            <label className="kz-field is-endpoint">
              <span className="kz-field-label">9FlowGo Base URL</span>
              <input
                type="text"
                value={mitmRouterBaseUrl}
                onChange={(e) => setMitmRouterBaseUrl(e.target.value)}
                placeholder={DEFAULT_MITM_ROUTER_BASE}
                disabled={isRunning}
                className="h-10 w-full min-w-0 rounded-[14px] px-3 text-sm text-text-main lg-inset focus:outline-none focus:ring-2 focus:ring-brand-500/25 disabled:opacity-50"
              />
            </label>
            {!isRunning && (
              <div className="kz-field is-key">
                <label htmlFor="mitm-api-key" className="kz-field-label">API Key</label>
                <input
                  id="mitm-api-key"
                  type="text"
                  list="mitm-api-keys"
                  value={selectedApiKey}
                  onChange={(e) => setSelectedApiKey(e.target.value)}
                  placeholder={cloudEnabled ? "Enter or pick API key" : "sk_9flowgo (default)"}
                  className="col-span-full h-10 w-full min-w-0 rounded-[14px] px-3 text-sm text-text-main lg-inset focus:outline-none focus:ring-2 focus:ring-brand-500/25"
                />
                {apiKeys?.length > 0 && (
                  <datalist id="mitm-api-keys">
                    {apiKeys.map((key) => (
                      <option key={key.id} value={key.key}>{key.name || key.key}</option>
                    ))}
                  </datalist>
                )}
              </div>
            )}
          </div>

          <details className="kz-tool-more">
            <summary>
              <span className="material-symbols-outlined text-[18px]" aria-hidden="true">info</span>
              <span>How it works</span>
              <span className="material-symbols-outlined kz-tool-more-arrow text-[18px]" aria-hidden="true">expand_more</span>
            </summary>
            <ol className="kz-steps is-small">
              {HOW.map((text, index) => (
                <li key={text}>
                  <span className="kz-step-number" aria-hidden="true">{index + 1}</span>
                  <p className="min-w-0 flex-1 text-sm text-text-muted">{text}</p>
                </li>
              ))}
            </ol>
          </details>

          {actionError && <ToolMessage message={{ type: "error", text: actionError }} />}
          {serverIsWindows && !isAdmin && (
            <ToolMessage message={{ type: "error", text: "Administrator required — restart 9FlowGo as Administrator to use MITM" }} />
          )}

          <div className="kz-actions">
            {isRunning ? (
              <Button variant="danger" size="md" icon="stop_circle" onClick={() => handleAction("stop")} disabled={loading}>Stop Server</Button>
            ) : (
              <Button
                variant="primary"
                size="md"
                icon="play_circle"
                onClick={() => handleAction("start")}
                disabled={loading || !status || (serverIsWindows && !isAdmin)}
                title={serverIsWindows && !isAdmin ? "Administrator required" : undefined}
              >
                Start Server
              </Button>
            )}
            {status?.certExists && !status?.certTrusted && (
              <Button variant="secondary" size="md" icon="verified_user" onClick={() => handleAction("trust-cert")} disabled={loading}>Trust Cert</Button>
            )}
            {isRunning && <span className="kz-actions-hint">Now turn on DNS for an app below.</span>}
          </div>
        </div>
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
            <p className="text-xs text-text-muted">Required for SSL certificate and server startup</p>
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

      <Modal
        isOpen={Boolean(port443Conflict)}
        onClose={() => { setPort443Conflict(null); setLoading(false); }}
        title="Port 443 Already In Use"
        size="md"
        footer={
          <>
            <Button variant="ghost" size="sm" onClick={() => { setPort443Conflict(null); setLoading(false); }} disabled={loading}>
              Cancel
            </Button>
            <Button variant="primary" size="sm" onClick={handleKillAndStart} loading={loading}>
              Kill & Start
            </Button>
          </>
        }
      >
        <div className="flex items-start gap-3 p-3 bg-amber-500/10 border border-amber-500/30 rounded-[12px]">
          <span aria-hidden="true" className="material-symbols-outlined text-amber-700 dark:text-amber-400 text-[20px]">warning</span>
          <div className="flex flex-col gap-1 text-xs text-text-muted">
            <p>Port 443 is currently used by another process:</p>
            <p className="font-mono text-text-main" data-i18n-skip="true">
              {port443Conflict?.owner?.name} (PID {port443Conflict?.owner?.pid})
            </p>
            <p>Kill this process to start MITM Server?</p>
          </div>
        </div>
      </Modal>
    </>
  );
}
