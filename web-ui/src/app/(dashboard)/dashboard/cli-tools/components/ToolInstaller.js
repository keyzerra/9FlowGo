"use client";

import { useState, useEffect, useCallback, useRef } from "react";
import Link from "next/link";
import { Card, Button, Modal } from "@/shared/components";
import { useCopyToClipboard } from "@/shared/hooks/useCopyToClipboard";

const API = "/api/cli-tools/installer";
const STEPS = {
  waiting: "Waiting for another installation...",
  node: "Downloading Node.js...",
  download: "Downloading...",
  install: "Installing...",
  finish: "Finishing...",
  remove: "Removing...",
  data: "Deleting your data...",
};

function sizeText(bytes) {
  if (bytes >= 1e9) return `${(bytes / 1e9).toFixed(1)} GB`;
  if (bytes >= 1e6) return `${Math.round(bytes / 1e6)} MB`;
  return `${Math.max(1, Math.round(bytes / 1e3))} KB`;
}

function Choice({ checked, onSelect, title, children }) {
  return (
    <label className={`flex cursor-pointer items-start gap-3 rounded-[14px] p-3 transition-colors lg-inset ${checked ? "ring-2 ring-brand-500/50" : ""}`}>
      <input type="radio" name="uninstall" checked={checked} onChange={onSelect} className="mt-1 shrink-0 accent-[var(--color-primary)]" />
      <span className="flex min-w-0 flex-1 flex-col gap-1">
        <span className="text-sm font-medium text-text-main">{title}</span>
        {children}
      </span>
    </label>
  );
}

// useNewer looks, once a page is opened, whether there is a newer version, and
// returns its number or "". Without an answer nothing is said.
export function useNewer(url, version) {
  const [found, setFound] = useState({ version: "", latest: "" });
  useEffect(() => {
    if (!url || !version) return undefined;
    let mounted = true;
    fetch(url)
      .then((res) => (res.ok ? res.json() : null))
      .then((data) => { if (mounted) setFound({ version, latest: data?.newer ? data.latest : "" }); })
      .catch(() => {});
    return () => { mounted = false; };
  }, [url, version]);
  return found.version === version ? found.latest : ""; // not that of before an update
}

// The Update button, golden when there is something to update to.
export function UpdateButton({ newer, ...props }) {
  return (
    <Button variant="secondary" size="sm" className={newer ? "kz-newer" : ""} {...props}>
      <span className="material-symbols-outlined text-[14px] mr-1">{newer ? "arrow_upward" : "refresh"}</span>Update
    </Button>
  );
}

// Asks before anything is downloaded.
// folder is where the program goes; inOurs marks one of 9FlowGo's own.
export function InstallModal({ name, note, extension, folder, inOurs, onClose, onConfirm }) {
  return (
    <Modal
      isOpen
      onClose={onClose}
      title="Install this app?"
      size="sm"
      footer={(
        <>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="primary" onClick={onConfirm}>Install</Button>
        </>
      )}
    >
      <div className="flex flex-col gap-2 text-sm">
        <p translate="no" className="font-medium text-text-main">{name}</p>
        <p className="text-text-muted">
          {extension
            ? "9FlowGo adds this extension to VS Code. You can remove it here again at any time."
            : "9FlowGo downloads it from its makers and installs it for your user account. You can remove it here again at any time."}
        </p>
        {note && <p className="text-yellow-600 dark:text-yellow-400">{note}</p>}
        {folder && (
          <section className="mt-2 flex flex-col gap-2 rounded-[14px] p-3 lg-inset">
            <h3 className="font-medium text-text-main">Where the program goes</h3>
            <p translate="no" className="font-mono text-xs text-text-main [overflow-wrap:anywhere]">{folder}</p>
            {inOurs ? (
              <ul className="flex list-disc flex-col gap-1 pl-4 text-xs text-text-muted">
                <li>This is 9FlowGo&apos;s own folder, not the usual one of npm or of its makers.</li>
                <li>Its command works in every terminal, as usual.</li>
                <li>Its settings and conversations stay where its makers keep them.</li>
                <li>If you remove 9FlowGo with its data, this program goes too.</li>
              </ul>
            ) : <p className="text-xs text-text-muted">It has a folder of its own, outside of 9FlowGo&apos;s.</p>}
          </section>
        )}
      </div>
    </Modal>
  );
}

// Looks up the newest version first; nothing is downloaded until the user says so.
export function UpdateModal({ name, url, note, onClose, onConfirm }) {
  const [result, setResult] = useState(null);
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let mounted = true;
    (async () => {
      try {
        const res = await fetch(url);
        const data = await res.json();
        if (mounted) setResult(res.ok ? data : { error: data.error || "Request failed" });
      } catch (e) {
        if (mounted) setResult({ error: e.message });
      }
    })();
    return () => { mounted = false; };
  }, [url, attempt]);

  const again = () => { setResult(null); setAttempt((n) => n + 1); };
  const title = !result ? "Looking for an update..." : result.error ? "Could not look for an update" : result.newer ? "An update is available" : "Already up to date";
  return (
    <Modal
      isOpen
      onClose={onClose}
      title={title}
      size="sm"
      footer={(
        <>
          <Button variant="ghost" onClick={onClose}>{result && !result.error && !result.newer ? "Close" : "Cancel"}</Button>
          {result?.error && <Button variant="secondary" onClick={again}>Try again</Button>}
          {result && !result.error && (result.newer
            ? <Button variant="secondary" className="kz-newer" onClick={onConfirm}>Update now</Button>
            : <Button variant="secondary" onClick={onConfirm}>Reinstall</Button>)}
        </>
      )}
    >
      <div className="flex flex-col gap-3 text-sm">
        <p translate="no" className="font-medium text-text-main">{name}</p>
        {!result && (
          <div className="flex items-center gap-2 text-text-muted" role="status">
            <span className="material-symbols-outlined animate-spin">progress_activity</span>
            <span>Nothing is downloaded yet.</span>
          </div>
        )}
        {result?.error && <p className="text-red-500 [overflow-wrap:anywhere]">{result.error}</p>}
        {result && !result.error && (
          <>
            <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 rounded-[14px] p-3 lg-inset">
              <dt className="text-text-muted">Installed</dt>
              <dd translate="no" className="text-right font-mono text-xs leading-5 [overflow-wrap:anywhere]">{result.current || "?"}</dd>
              <dt className="text-text-muted">Newest</dt>
              <dd translate="no" className={`text-right font-mono text-xs leading-5 [overflow-wrap:anywhere] ${result.newer ? "kz-newer-text font-semibold" : ""}`}>{result.latest}</dd>
            </dl>
            {result.newer
              ? <p className="text-text-muted">{note || "Your settings and conversations stay. Close the tool before you update it."}</p>
              : <p className="text-text-muted">You have the newest version. Reinstall it only if it does not work properly.</p>}
          </>
        )}
      </div>
    </Modal>
  );
}

// Asks what to remove: the program alone, or its settings and conversations too.
export function UninstallModal({ dataUrl, sharedWith, hasData, isOpen, onClose, onConfirm }) {
  const [withData, setWithData] = useState(false);
  const [folders, setFolders] = useState(null);

  useEffect(() => {
    if (!isOpen || !hasData) return undefined;
    let mounted = true;
    fetch(dataUrl)
      .then((res) => res.json())
      .then((data) => { if (mounted) setFolders(data.data || []); })
      .catch(() => { if (mounted) setFolders([]); });
    return () => { mounted = false; };
  }, [isOpen, hasData, dataUrl]);

  const total = (folders || []).reduce((sum, f) => sum + f.size, 0);
  return (
    <Modal
      isOpen={isOpen}
      onClose={onClose}
      title="Uninstall"
      size="md"
      footer={(
        <>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="danger" onClick={() => onConfirm(withData)} disabled={withData && folders === null}>{withData ? "Delete everything" : "Uninstall"}</Button>
        </>
      )}
    >
      <div className="flex flex-col gap-3">
        <Choice checked={!withData} onSelect={() => setWithData(false)} title="Only the program">
          <span className="text-xs text-text-muted">Your settings, sign-ins and conversations stay, so you find them again if you install it later.</span>
        </Choice>
        {hasData && (
          <Choice checked={withData} onSelect={() => setWithData(true)} title="The program and all its data">
            <span className="text-xs text-text-muted">Settings, sign-ins, API keys, conversations, and skills or memories you made. Your projects are not touched.</span>
          </Choice>
        )}
        {withData && (
          <div className="flex flex-col gap-2 text-xs">
            {folders === null && <p className="text-text-muted">Looking for its data...</p>}
            {folders?.length === 0 && <p className="text-text-muted">It has no data on this computer.</p>}
            {folders?.length > 0 && (
              <>
                <p className="text-text-muted"><span>This is deleted:</span> <span translate="no">{sizeText(total)}</span></p>
                <ul translate="no" className="flex max-h-40 flex-col gap-1 overflow-y-auto font-mono">
                  {folders.map((f) => (
                    <li key={f.path} className="flex justify-between gap-3">
                      <span className="min-w-0 [overflow-wrap:anywhere]">{f.path}</span>
                      <span className="shrink-0 text-text-muted">{sizeText(f.size)}</span>
                    </li>
                  ))}
                </ul>
                {sharedWith && (
                  <p className="text-yellow-600 dark:text-yellow-400"><span>These also use it and lose it too:</span> <span>{sharedWith}</span></p>
                )}
                <p className="text-red-500">This cannot be undone.</p>
              </>
            )}
          </div>
        )}
      </div>
    </Modal>
  );
}

function Fact({ label, value, copyable }) {
  const { copied, copy } = useCopyToClipboard();
  return (
    <div className="kz-fact">
      <dt>{label}</dt>
      <dd translate="no" title={value}>{value}</dd>
      {copyable && (
        <button type="button" onClick={() => copy(value)} aria-label="Copy" title="Copy">
          <span className="material-symbols-outlined text-[16px]" aria-hidden="true">{copied ? "check" : "content_copy"}</span>
        </button>
      )}
    </div>
  );
}

// InstallerPanel is the first card of every tool: whether it is installed, and
// what can be done about that. facts are short values, such as its command.
export function InstallerPanel({ icon, running, installed, title, version, newer, failure, actions, facts = [], children }) {
  const shown = facts.filter((fact) => fact.value);
  return (
    <Card padding="sm" className="kz-tool-card">
      <div className="kz-status">
        <span className={`kz-icon-tile ${installed && !running ? "is-good" : ""}`} aria-hidden="true">
          <span className={`material-symbols-outlined ${running ? "animate-spin" : ""}`}>{icon}</span>
        </span>
        <div className="kz-status-text">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <h3 className="text-[0.9375rem] font-medium leading-snug">{title}</h3>
            {version && <span translate="no" className="kz-tag kz-tag-neutral text-[11px]">{version}</span>}
            {newer && !running && <span className="kz-tag kz-tag-warning text-[11px]"><span>New version</span>&nbsp;<span translate="no">{newer}</span></span>}
          </div>
          <div className="mt-0.5 flex flex-col gap-0.5 text-[0.8125rem] leading-normal text-text-muted">{children}</div>
        </div>
        <div className="kz-status-actions empty:hidden">{actions}</div>
      </div>
      {shown.length > 0 && <dl className="kz-facts">{shown.map((fact) => <Fact key={fact.label} {...fact} />)}</dl>}
      {failure && (
        <div role="alert" className="mt-3 flex items-start gap-2 rounded-[10px] bg-red-500/10 px-3 py-2 text-sm text-red-600 [overflow-wrap:anywhere] dark:text-red-400">
          <span className="material-symbols-outlined mt-0.5 text-[16px]">error</span>
          <span>{failure}</span>
        </div>
      )}
    </Card>
  );
}

// Installs, updates and removes one tool. onChange runs after each change, so
// that the tool's own card looks again. onPresence tells whether the program is
// "here", "missing" or "installing"; what cannot be told counts as here.
export default function ToolInstaller({ tool, onChange, onPresence }) {
  const [state, setState] = useState(null);
  const [looked, setLooked] = useState(false);
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");
  const [asking, setAsking] = useState(""); // which question is open: install, update or uninstall
  const wasRunning = useRef(false);

  const load = useCallback(async () => {
    const res = await fetch(`${API}?tool=${encodeURIComponent(tool.id)}`);
    if (!res.ok) return null;
    const data = await res.json();
    return data.available ? data.tools?.[tool.id] || null : null;
  }, [tool.id]);

  useEffect(() => {
    let mounted = true;
    load().then((s) => { if (mounted) setState(s); }).catch(() => {}).finally(() => { if (mounted) setLooked(true); });
    return () => { mounted = false; };
  }, [load]);

  const running = !!state?.job?.running;
  useEffect(() => {
    if (!running) {
      if (wasRunning.current) onChange?.();
      wasRunning.current = false;
      return undefined;
    }
    wasRunning.current = true;
    const timer = setInterval(() => {
      load().then((s) => { if (s) setState(s); }).catch(() => {});
    }, 1000);
    return () => clearInterval(timer);
  }, [running, load, onChange]);

  const missing = state?.kind === "install" && !state.installed;
  const presence = useRef("");
  useEffect(() => {
    // An update takes the program away for a moment: its settings stay in view.
    if (!looked || (running && presence.current === "here")) return;
    presence.current = missing ? (running ? "installing" : "missing") : "here";
    onPresence?.(presence.current);
  }, [looked, missing, running, onPresence]);

  const latestUrl = `${API}?latest=${encodeURIComponent(tool.id)}`;
  const newer = useNewer(state?.managed && !running ? latestUrl : "", state?.version);

  const act = async (action, data = false) => {
    setSending(true);
    setError("");
    try {
      const res = await fetch(API, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ tool: tool.id, action, data }),
      });
      const answer = await res.json();
      if (res.ok) setState(answer.tools[tool.id]);
      else setError(answer.error || "Request failed");
    } catch (e) {
      setError(e.message);
    } finally {
      setSending(false);
    }
  };

  if (!state?.kind) return null;
  const { kind, installed, managed, version, path, folder, inOurs, commands, page, reason, note, job, sharedWith, hasData } = state;
  const failure = error || (!running && job?.error) || "";
  const busy = running || sending;

  let icon = "download";
  let title = "Not installed yet";
  let detail = "9FlowGo can install it for you. No administrator rights are needed.";
  if (kind === "retired") {
    icon = "info";
    title = "No longer offered";
    detail = "Its makers no longer offer this app, so it cannot be installed any more.";
  } else if (kind === "page") {
    icon = "desktop_windows";
    title = "Desktop app";
    detail = "Install and remove this app the way your system does. Its makers offer it on their own page.";
  } else if (running) {
    icon = "progress_activity";
    title = STEPS[job.step] || "Installing...";
    detail = "You may leave this page.";
  } else if (managed) {
    icon = "check_circle";
    title = "Installed by 9FlowGo";
    detail = inOurs ? "The program is in 9FlowGo's folder. Its settings and conversations are where its makers keep them." : "";
  } else if (installed) {
    icon = "check_circle";
    title = "Already on this computer";
    detail = "You installed it yourself, so 9FlowGo leaves it alone.";
  } else if (reason) {
    icon = "info";
    title = "Cannot be installed here";
    detail = "";
  }

  return (
    <InstallerPanel
      icon={icon}
      running={running}
      installed={installed}
      title={title}
      version={version}
      newer={managed ? newer : ""}
      failure={failure}
      facts={installed && !running ? [
        { label: "Start it with", value: commands?.[0], copyable: true },
        { label: managed ? "Program folder" : "Location", value: managed ? folder : path },
      ] : []}
      actions={(
        <>
          {kind === "retired" && page && (
            <Button variant="secondary" size="sm" onClick={() => window.open(page, "_blank", "noopener,noreferrer")}>
              <span className="material-symbols-outlined text-[14px] mr-1">open_in_new</span>Its successor
            </Button>
          )}
          {kind === "page" && (
            <Button variant="secondary" size="sm" onClick={() => window.open(page, "_blank", "noopener,noreferrer")}>
              <span className="material-symbols-outlined text-[14px] mr-1">open_in_new</span>Download page
            </Button>
          )}
          {(kind === "install" || kind === "extension") && !installed && !reason && (
            <Button variant="primary" size="sm" onClick={() => setAsking("install")} loading={busy} disabled={busy}>
              <span className="material-symbols-outlined text-[14px] mr-1">download</span>Install
            </Button>
          )}
          {managed && (
            <>
              {kind === "install" && (
                <Link href="/dashboard/terminal" className="inline-flex">
                  <Button variant="ghost" size="sm"><span className="material-symbols-outlined text-[14px] mr-1">terminal</span>Terminal</Button>
                </Link>
              )}
              <UpdateButton newer={newer} onClick={() => setAsking("update")} disabled={busy} />
              <Button variant="ghost" size="sm" onClick={() => setAsking("uninstall")} disabled={busy}>
                <span className="material-symbols-outlined text-[14px] mr-1">delete</span>Uninstall
              </Button>
            </>
          )}
        </>
      )}
    >
      {detail && <p>{detail}</p>}
      {!installed && !reason && note && <p>{note}</p>}
      {!installed && !running && reason && <p>{reason}</p>}
      {running && job.line && <p translate="no" className="truncate font-mono text-xs">{job.line}</p>}
      {asking === "install" && (
        <InstallModal
          name={tool.name}
          note={note}
          extension={kind === "extension"}
          folder={folder}
          inOurs={inOurs}
          onClose={() => setAsking("")}
          onConfirm={() => { setAsking(""); act("install"); }}
        />
      )}
      {asking === "update" && (
        <UpdateModal
          name={tool.name}
          url={latestUrl}
          onClose={() => setAsking("")}
          onConfirm={() => { setAsking(""); act("update"); }}
        />
      )}
      {asking === "uninstall" && (
        <UninstallModal
          dataUrl={`${API}?data=${encodeURIComponent(tool.id)}`}
          sharedWith={sharedWith}
          hasData={hasData}
          isOpen
          onClose={() => setAsking("")}
          onConfirm={(withData) => { setAsking(""); act("uninstall", withData); }}
        />
      )}
    </InstallerPanel>
  );
}
