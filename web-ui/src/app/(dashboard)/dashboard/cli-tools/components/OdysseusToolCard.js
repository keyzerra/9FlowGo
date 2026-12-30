"use client";

import { useState, useEffect, useCallback } from "react";
import { Card, Button, Input, ModelSelectModal } from "@/shared/components";
import BaseUrlSelect from "./BaseUrlSelect";
import { rememberEndpoint } from "./cliEndpointPresets";
import ApiKeySelect from "./ApiKeySelect";
import { ToolMessage, ToolSectionHeader } from "./ToolPage";
import { InstallerPanel, InstallModal, UninstallModal, UpdateButton, UpdateModal, useNewer } from "./ToolInstaller";

const SETTINGS = "/api/cli-tools/odysseus-settings";
const CONNECTION = "/api/cli-tools/odysseus-connection";
const LOCAL = "/api/cli-tools/odysseus-local";
const MIN_PASSWORD = 8;
const STEPS = {
  install: [
    ["download", "Download Odysseus"],
    ["packages", "Install its packages"],
    ["account", "Create the admin account"],
    ["start", "Start and connect"],
  ],
  update: [
    ["download", "Download the new version"],
    ["packages", "Install its packages"],
    ["data", "Move your chats and settings over"],
    ["start", "Start it and check that it answers"],
  ],
};

function Row({ label, kind = "", children }) {
  return (
    <div className={`kz-field ${kind}`}>
      <span className="kz-field-label">{label}</span>
      {children}
    </div>
  );
}

function InstallProgress({ job }) {
  const steps = STEPS[job.action] || STEPS.install;
  const current = steps.findIndex(([id]) => id === job.step);
  return (
    <div className="flex flex-col gap-3" role="status">
      <p className="text-sm text-text-muted">
        {job.action === "update"
          ? "Updating Odysseus. It is away for a few minutes. If the new version does not start, the former one comes back."
          : "Installing Odysseus. This takes a few minutes, and you may leave this page."}
      </p>
      <ol className="flex flex-col gap-2 text-sm">
        {steps.map(([id, label], i) => (
          <li key={id} className={`flex items-center gap-2 ${i <= current ? "text-text-main" : "text-text-muted"}`}>
            <span className={`material-symbols-outlined text-[18px] ${i < current ? "text-green-500" : i === current ? "animate-spin" : ""}`}>
              {i < current ? "check_circle" : i === current ? "progress_activity" : "radio_button_unchecked"}
            </span>
            <span>{label}</span>
          </li>
        ))}
      </ol>
      {job.line && <code translate="no" className="block truncate rounded-lg px-3 py-2 font-mono text-xs text-text-muted lg-inset">{job.line}</code>}
    </div>
  );
}

// Odysseus keeps its model servers in its own database, so its admin signs in
// once here; after that it is a model and Apply, as for the other tools.
export default function OdysseusToolCard({ tool, baseUrl, apiKeys, activeProviders, cloudEnabled, tunnelEnabled, tunnelPublicUrl, tailscaleEnabled, tailscaleUrl }) {
  const [status, setStatus] = useState(null);
  const [busy, setBusy] = useState("");
  const [message, setMessage] = useState(null);
  const [url, setUrl] = useState("");
  const [username, setUsername] = useState("admin");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [needsCode, setNeedsCode] = useState(false);
  const [showGuide, setShowGuide] = useState(false);
  const [elsewhere, setElsewhere] = useState(false);
  const [confirm, setConfirm] = useState("");
  const [asking, setAsking] = useState(""); // which question is open: install, update or uninstall
  const [here, setHere] = useState(false); // install one here although another runs
  const [customBaseUrl, setCustomBaseUrl] = useState("");
  const [selectedApiKey, setSelectedApiKey] = useState("");
  const [model, setModel] = useState("");
  const [modalOpen, setModalOpen] = useState(false);
  const [modelAliases, setModelAliases] = useState({});

  const show = useCallback((data) => {
    setStatus(data);
    setUrl(data.url || "");
    if (data.user) setUsername(data.user);
    if (data.activeModel) setModel(data.activeModel);
  }, []);

  useEffect(() => {
    let mounted = true;
    (async () => {
      const load = async (path) => {
        const res = await fetch(path);
        const data = await res.json();
        if (!res.ok) throw new Error(data.error || "Request failed");
        return data;
      };
      try {
        const data = await load(SETTINGS);
        if (mounted) show(data);
      } catch (error) {
        if (mounted) show({ installed: false, url: "", error: error.message });
      }
      try {
        const data = await load("/api/models/alias");
        if (mounted) setModelAliases(data.aliases || {});
      } catch (error) {
        console.log("Error fetching model aliases:", error);
      }
    })();
    return () => { mounted = false; };
  }, [show]);

  const local = status?.local;
  const installing = !!local?.job?.running;
  const action = local?.job?.action;
  // An update can leave the version number as it is, so its end counts too.
  const newer = useNewer(local?.installed && !installing ? `${LOCAL}?latest=1` : "", local?.installed ? `${local.version}/${action || ""}` : "");

  useEffect(() => {
    if (!installing) return undefined;
    const timer = setInterval(async () => {
      try {
        const res = await fetch(SETTINGS);
        const data = await res.json();
        if (!res.ok) return;
        show(data);
        if (data.local?.job?.running) return;
        setHere(false);
        if (data.local?.job?.error) return; // the panel shows it
        setMessage({
          type: "success",
          text: action === "update" ? "Odysseus is up to date." : "Odysseus is installed and connected. Choose a model and press Apply.",
        });
      } catch (error) {
        console.log("Error following the installation:", error);
      }
    }, 1500);
    return () => clearInterval(timer);
  }, [installing, action, show]);

  const apiKey = selectedApiKey || apiKeys?.[0]?.key || "";
  const routerUrl = customBaseUrl || `${baseUrl}/v1`;

  const send = async (name, path, method, body, done) => {
    setBusy(name);
    setMessage(null);
    try {
      const res = await fetch(path, {
        method,
        ...(body && { headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) }),
      });
      const data = await res.json();
      if (res.ok) {
        show(data);
        setNeedsCode(false);
        setCode("");
        setPassword("");
        setConfirm("");
        if (done) setMessage({ type: "success", text: done });
        return true;
      }
      if (data.needsCode) setNeedsCode(true);
      if (data.needsSignIn) setStatus((s) => ({ ...s, connected: false, running: true }));
      setMessage({ type: data.needsCode ? "info" : "error", text: data.error || "Request failed" });
    } catch (error) {
      setMessage({ type: "error", text: error.message });
    } finally {
      setBusy("");
    }
    return false;
  };

  const connect = (e) => {
    e.preventDefault();
    send("connect", CONNECTION, "POST", { url, username, password, code }, "Connected. Choose a model and press Apply.");
  };

  const install = (e) => {
    e.preventDefault();
    if (password !== confirm) {
      setMessage({ type: "error", text: "The two passwords are not the same." });
      return;
    }
    setMessage(null);
    setAsking("install");
  };
  const start = () => send("start", LOCAL, "POST", { action: "start" }, "Odysseus is running.");
  const stop = () => send("stop", LOCAL, "POST", { action: "stop" }, "Odysseus was stopped.");

  const installNow = () => {
    setAsking("");
    send("install", LOCAL, "POST", { action: "install", username, password }, "");
  };
  const update = () => {
    setAsking("");
    send("update", LOCAL, "POST", { action: "update" }, "");
  };
  const uninstall = (data) => {
    setAsking("");
    send("uninstall", LOCAL, "POST", { action: "uninstall", data }, "Odysseus was removed from this computer.");
  };

  const apply = async () => {
    const ok = await send("apply", SETTINGS, "POST", { baseUrl: routerUrl, apiKey, model }, "Applied. New chats in Odysseus use this model.");
    if (ok) rememberEndpoint(routerUrl, { tunnelPublicUrl, tailscaleUrl });
  };

  const openOdysseus = () => window.open(status.url, "_blank", "noopener,noreferrer");

  const reset = async () => {
    if (await send("reset", SETTINGS, "DELETE", null, "9FlowGo was removed from Odysseus.")) setModel("");
  };

  const tag = !status ? null
    : installing ? [action === "update" ? "Updating" : "Installing", "kz-tag-info"]
    : status.connected && status.has9Router ? ["Connected", "kz-tag-success"]
      : status.connected ? ["Not configured", "kz-tag-warning"]
        : status.running ? ["Sign-in needed", "kz-tag-warning"]
          : local && !local.installed ? ["Not installed", "kz-tag-neutral"]
            : ["Not running", "kz-tag-neutral"];
  // What to show: the installation, a stopped Odysseus, its sign-in, or the model.
  const view = !status ? "loading"
    : installing ? "installing"
      : here ? "install" : status.connected ? "model"
        : elsewhere || status.running || !local ? "connect"
          : local.installed ? "stopped" : "install";
  let panel = null;
  if (local?.installed || installing) {
    panel = {
      icon: installing ? "progress_activity" : "check_circle",
      title: installing ? (action === "update" ? "Updating..." : "Installing...") : "Installed on this computer",
      detail: installing ? "You may leave this page." : status.running ? "It is running." : "It is not running.",
    };
  } else if (local && status.running) {
    panel = { icon: "info", title: "Runs outside of 9FlowGo", detail: "This Odysseus was not installed in the folder 9FlowGo uses, so it cannot be updated or removed from here. You can still connect to it below." };
  } else if (local) {
    panel = { icon: "download", title: "Not installed yet", detail: "9FlowGo can install it for you. No administrator rights are needed." };
  } else if (status) {
    panel = { icon: "info", title: "Cannot be installed from here", detail: "To install, update or remove Odysseus, open this page on the computer where 9FlowGo runs." };
  }

  return (
    <>
    {panel && (
      <InstallerPanel
        icon={panel.icon}
        running={installing}
        installed={!!local?.installed}
        title={panel.title}
        version={local?.version}
        newer={newer}
        failure={!installing && local?.job?.error}
        facts={[{ label: "Location", value: local?.installed && !installing ? local.dir : "" }]}
        actions={!installing && (
          <>
            {local?.installed && (status.running ? (
              <Button variant="ghost" size="sm" onClick={stop} disabled={!!busy} loading={busy === "stop"}>
                <span className="material-symbols-outlined text-[14px] mr-1">stop</span>Stop
              </Button>
            ) : (
              <Button variant="primary" size="sm" onClick={start} disabled={!!busy} loading={busy === "start"}>
                <span className="material-symbols-outlined text-[14px] mr-1">play_arrow</span>Start
              </Button>
            ))}
            {local?.installed && (
              <>
                <UpdateButton newer={newer} onClick={() => setAsking("update")} disabled={!!busy} loading={busy === "update"} />
                <Button variant="ghost" size="sm" onClick={() => setAsking("uninstall")} disabled={!!busy} loading={busy === "uninstall"}>
                  <span className="material-symbols-outlined text-[14px] mr-1">delete</span>Uninstall
                </Button>
              </>
            )}
            {local && !local.installed && status.running && (
              <Button variant="secondary" size="sm" onClick={() => setHere(!here)} disabled={!!busy}>
                <span className="material-symbols-outlined text-[14px] mr-1">{here ? "close" : "download"}</span>{here ? "Cancel" : "Install one here"}
              </Button>
            )}
          </>
        )}
      >
        <p>{panel.detail}</p>
      </InstallerPanel>
    )}
    <Card padding="sm" className="kz-tool-card">
      <ToolSectionHeader>{tag && <span className={`kz-tag text-[11px] ${tag[1]}`}>{tag[0]}</span>}</ToolSectionHeader>

      <div className="flex flex-col gap-4">
        {!status && (
          <div className="flex items-center gap-2 text-text-muted">
            <span className="material-symbols-outlined animate-spin">progress_activity</span>
            <span>Looking for Odysseus...</span>
          </div>
        )}

        {view === "installing" && <InstallProgress job={local.job} />}

        {view === "install" && (
          <form onSubmit={install} className="flex flex-col gap-4">
            <p className="text-sm text-text-muted">Choose the username and password you will sign in with, and 9FlowGo installs it. It needs Python 3.11 or later and about 1 GB of space.</p>
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <Input label="Username" value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="off" />
              <Input label="Password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} placeholder="At least 8 characters" autoComplete="new-password" />
              <Input label="Confirm password" type="password" value={confirm} onChange={(e) => setConfirm(e.target.value)} autoComplete="new-password" />
            </div>
            {local.kept && <p className="text-xs text-yellow-600 dark:text-yellow-400">Your earlier chats are still here. Enter the username and password you had before.</p>}
            <p className="text-xs text-text-muted">Folder: <span translate="no">{local.dir}</span></p>
            <div className="grid grid-cols-1 gap-2 sm:flex sm:items-center">
              <Button type="submit" variant="primary" size="md" loading={busy === "install"} disabled={!username.trim() || password.length < MIN_PASSWORD || !confirm || !!busy}>
                <span className="material-symbols-outlined text-[14px] mr-1">download</span>Install Odysseus
              </Button>
              {!here && <Button type="button" variant="ghost" size="md" onClick={() => setElsewhere(true)}>It runs somewhere else</Button>}
            </div>
          </form>
        )}

        {view === "stopped" && (
          <>
            <p className="text-sm text-text-muted">Press Start above, then choose a model here.</p>
            <Button variant="ghost" size="md" onClick={() => setElsewhere(true)} className="w-fit">It runs somewhere else</Button>
          </>
        )}

        {view === "connect" && (
          <form onSubmit={connect} className="flex flex-col gap-4">
            <p className="text-sm text-text-muted">
              {status.running
                ? "Sign in once with the admin account of Odysseus. After that you only choose a model and press Apply. The password is not stored."
                : "Odysseus does not answer. Start it, or enter the address where it runs."}
            </p>
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <Input label="Odysseus address" value={url} onChange={(e) => setUrl(e.target.value)} placeholder="http://127.0.0.1:7000" autoComplete="off" />
              <Input label="Username" value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="off" />
              <Input label="Password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="off" />
              {needsCode && <Input label="Two-factor code" value={code} onChange={(e) => setCode(e.target.value)} inputMode="numeric" autoComplete="one-time-code" autoFocus />}
            </div>
            <div className="grid grid-cols-1 gap-2 sm:flex sm:items-center">
              <Button type="submit" variant="primary" size="md" loading={busy === "connect"} disabled={!url || !!busy}>
                <span className="material-symbols-outlined text-[14px] mr-1">link</span>Connect
              </Button>
              {elsewhere && !status.running && <Button type="button" variant="ghost" size="md" onClick={() => setElsewhere(false)}>Back</Button>}
              {status.running && (
                <Button type="button" variant="ghost" size="md" onClick={openOdysseus}>
                  <span className="material-symbols-outlined text-[14px] mr-1">open_in_new</span>Open Odysseus
                </Button>
              )}
              <Button type="button" variant="ghost" size="md" onClick={() => setShowGuide(!showGuide)}>
                <span className="material-symbols-outlined text-[14px] mr-1">{showGuide ? "expand_less" : "help"}</span>{showGuide ? "Hide" : "How to Install"}
              </Button>
            </div>
            {showGuide && (
              <div className="flex flex-col gap-2 text-sm">
                <p className="text-text-muted">With Docker:</p>
                <code className="block whitespace-pre-wrap rounded-lg px-3 py-2 font-mono text-xs lg-inset [overflow-wrap:anywhere]">{"git clone https://github.com/odysseus-dev/odysseus.git\ncd odysseus\ncp .env.example .env\ndocker compose up -d"}</code>
                <a href={tool.docsUrl} target="_blank" rel="noopener noreferrer" className="w-fit text-xs text-primary hover:opacity-80">Setup guide for other systems</a>
              </div>
            )}
          </form>
        )}

        {view === "model" && (
          <>
            <div className="kz-fields">
              <Row label="Odysseus">
                <span className="flex h-10 min-w-0 items-center justify-between gap-2 rounded-[14px] px-3 text-sm text-text-muted lg-inset">
                  <span className="truncate">{status.user ? `${status.user} · ${status.url}` : status.url}</span>
                  <span className="flex shrink-0 items-center gap-3">
                    <button type="button" onClick={() => send("disconnect", CONNECTION, "DELETE", null, "")} disabled={!!busy} className="cursor-pointer hover:text-red-500">Disconnect</button>
                  </span>
                </span>
              </Row>
              <Row label="Address" kind="is-half">
                <BaseUrlSelect
                  value={routerUrl}
                  onChange={setCustomBaseUrl}
                  tunnelEnabled={tunnelEnabled}
                  tunnelPublicUrl={tunnelPublicUrl}
                  tailscaleEnabled={tailscaleEnabled}
                  tailscaleUrl={tailscaleUrl}
                  currentUrl={status.baseUrl || ""}
                />
              </Row>
              <Row label="API Key" kind="is-half">
                <ApiKeySelect value={apiKey} onChange={setSelectedApiKey} apiKeys={apiKeys} cloudEnabled={cloudEnabled} />
              </Row>
              <Row label="Model">
                  <input
                    type="text"
                    aria-label="Model"
                    value={model}
                    onChange={(e) => setModel(e.target.value)}
                    placeholder="provider/model-id"
                    className="h-10 w-full min-w-0 rounded-[14px] px-3 text-sm text-text-main lg-inset focus:outline-none focus:ring-2 focus:ring-brand-500/25"
                  />
                  <button type="button" onClick={() => setModalOpen(true)} disabled={!activeProviders?.length} className="kz-pick">Select Model</button>
              </Row>
            </div>
            <div className="kz-actions">
              <Button variant="primary" size="md" onClick={apply} disabled={!model.trim() || !!busy} loading={busy === "apply"}>
                <span className="material-symbols-outlined text-[14px] mr-1">save</span>Apply
              </Button>
              <Button variant="secondary" size="md" onClick={reset} disabled={!status.has9Router || !!busy} loading={busy === "reset"}>
                <span className="material-symbols-outlined text-[14px] mr-1">restore</span>Reset
              </Button>
              <Button variant="ghost" size="md" onClick={openOdysseus}>
                <span className="material-symbols-outlined text-[14px] mr-1">open_in_new</span>Open Odysseus
              </Button>
              {!model.trim() && <span className="kz-actions-hint">Choose a model first.</span>}
            </div>
          </>
        )}

        <ToolMessage message={message} />
      </div>

      {asking === "install" && (
        <InstallModal name={tool.name} note="It takes about 1 GB and a few minutes." folder={local?.dir} onClose={() => setAsking("")} onConfirm={installNow} />
      )}
      {asking === "update" && (
        <UpdateModal
          name={tool.name}
          url={`${LOCAL}?latest=1`}
          note="Your chats, account and settings stay. Odysseus is away for a few minutes, and the former version comes back if the new one does not start."
          onClose={() => setAsking("")}
          onConfirm={update}
        />
      )}
      {asking === "uninstall" && (
        <UninstallModal
          dataUrl={LOCAL}
          hasData
          isOpen
          onClose={() => setAsking("")}
          onConfirm={uninstall}
        />
      )}

      {modalOpen && (
        <ModelSelectModal
          isOpen={modalOpen}
          onClose={() => setModalOpen(false)}
          onSelect={(m) => { setModel(m.value); setModalOpen(false); }}
          selectedModel={model}
          activeProviders={activeProviders}
          modelAliases={modelAliases}
          title="Select Model for Odysseus"
        />
      )}
    </Card>
    </>
  );
}
