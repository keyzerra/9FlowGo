"use client";

import { useRef, useState } from "react";
import { createPortal } from "react-dom";
import PropTypes from "prop-types";
import { useDialogBehavior } from "./Modal";
import { cn } from "@/shared/utils/cn";

const STEPS = [
  { icon: "download", label: "Download" },
  { icon: "verified_user", label: "Check" },
  { icon: "deployed_code", label: "Install" },
  { icon: "restart_alt", label: "Restart" },
];
const DONE = STEPS.length;

const plain = (v) => String(v || "").replace(/^v/, "");

// Which step a progress message of the server belongs to (selfupdate.go).
function progressOf(message) {
  const percent = Number(/(\d+)%$/.exec(message)?.[1] || 0);
  if (message.startsWith("Installed") || message.startsWith("Restarting")) return { step: 3, percent: 0 };
  if (message.startsWith("Verified")) return { step: 2, percent: 0 };
  return percent === 100 ? { step: 1, percent: 0 } : { step: 0, percent };
}

// Reads the progress events of POST /api/version/update.
async function installUpdate(onMessage) {
  const res = await fetch("/api/version/update", { method: "POST" });
  if (!res.ok) throw new Error((await res.json().catch(() => ({}))).error || `HTTP ${res.status}`);
  const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
  let rest = "";
  for (;;) {
    const { done, value } = await reader.read();
    if (done) throw new Error("The connection ended before the update was done.");
    const lines = (rest + value).split("\n");
    rest = lines.pop();
    for (const line of lines) {
      if (!line.startsWith("data:")) continue;
      const event = JSON.parse(line.slice(5));
      if (event.error) throw new Error(event.error);
      if (event.success) return event;
      if (event.message) onMessage(event.message);
    }
  }
}

// The new version answers once 9FlowGo has restarted.
async function waitForVersion(version) {
  for (let i = 0; i < 60; i++) {
    await new Promise((r) => setTimeout(r, 1000));
    try {
      const res = await fetch("/api/version", { cache: "no-store" });
      if (res.ok && plain((await res.json()).currentVersion) === plain(version)) return;
    } catch { /* restarting */ }
  }
  throw new Error("The new version is installed, but 9FlowGo did not come back. Start it again.");
}

// UpdatePanel installs the new version, or leads to its download when
// 9FlowGo may not replace its own file.
export default function UpdatePanel({ info, onClose }) {
  const panelRef = useRef(null);
  const [progress, setProgress] = useState(null); // { step, percent } once started
  const [error, setError] = useState("");
  const busy = progress !== null && !error;
  const close = () => { if (!busy) onClose(); };
  useDialogBehavior({ isOpen: true, onClose: close, panelRef });

  const start = async () => {
    setError("");
    setProgress({ step: 0, percent: 0 });
    try {
      const { updated, version } = await installUpdate((m) => setProgress(progressOf(m)));
      if (updated) {
        setProgress({ step: 3, percent: 0 });
        await waitForVersion(version);
      }
      setProgress({ step: DONE, percent: 0 });
      setTimeout(() => globalThis.location.reload(), 900);
    } catch (e) {
      setError(e.message);
    }
  };

  const step = progress ? progress.step : -1;
  return createPortal(
    <div className="fixed inset-0 z-[100] flex items-center justify-center p-4">
      <div className="absolute inset-0 lg-scrim fade-in" onClick={close} />
      <div ref={panelRef} role="dialog" aria-modal="true" aria-label="Update 9FlowGo" tabIndex={-1} className="kz-dialog kz-update relative lg-materialize">
        <div className="kz-dialog-head">
          <h2>
            <span className="material-symbols-outlined" aria-hidden="true">upgrade</span>
            <span>Update 9FlowGo</span>
          </h2>
          <button type="button" onClick={close} disabled={busy} className="kz-dialog-close" aria-label="Close">
            <span className="material-symbols-outlined text-[20px]" aria-hidden="true">close</span>
          </button>
        </div>

        <div className="kz-update-body">
          <div className="kz-update-versions">
            <div>
              <span>Installed</span>
              <b data-i18n-skip="true">{plain(info.currentVersion)}</b>
            </div>
            <span className="material-symbols-outlined" aria-hidden="true">arrow_forward</span>
            <div className="is-new">
              <span>New version</span>
              <b data-i18n-skip="true">{plain(info.latestVersion)}</b>
            </div>
          </div>

          {info.canSelfUpdate && (
            <ol className="kz-update-steps">
              {STEPS.map((s, i) => (
                <li
                  key={s.label}
                  className={cn(i < step && "is-done", i === step && (error ? "is-failed" : "is-now"))}
                  aria-current={i === step ? "step" : undefined}
                >
                  <i>
                    {i === 0 && step === 0 && !error && (
                      <span className="kz-update-water" style={{ "--level": progress.percent / 100 }} aria-hidden="true">
                        <b />
                        <span><i /><i /></span>
                      </span>
                    )}
                    <span className="material-symbols-outlined" aria-hidden="true">
                      {i < step ? "check" : i === step && error ? "close" : s.icon}
                    </span>
                  </i>
                  <span>{s.label}</span>
                </li>
              ))}
            </ol>
          )}

          <div role="status" className={cn("kz-update-note", error && "is-error")}>
            {error ? (
              <div>
                {step < 3 && <p>The update did not work. Nothing was changed.</p>}
                <p data-i18n-skip="true" className={step < 3 ? "kz-update-why" : undefined}>{error}</p>
              </div>
            )
              : step === DONE ? <p>Done. Loading the new version…</p>
              : step === 0 && progress.percent > 0 ? <p>Downloading… <span data-i18n-skip="true">{progress.percent}%</span></p>
              : busy ? <p>Please keep this page open.</p>
              : info.canSelfUpdate ? <p>Your data and settings stay. 9FlowGo restarts at the end.</p>
              : <p>9FlowGo cannot replace its own file here. Download the new version and start it instead.</p>}
          </div>
        </div>

        <div className="kz-update-foot">
          {info.canSelfUpdate && (
            <a href={info.releasePage} target="_blank" rel="noopener noreferrer" className="kz-update-link">
              <span>What&apos;s new</span>
              <span className="material-symbols-outlined" aria-hidden="true">open_in_new</span>
            </a>
          )}
          <button type="button" className="kz-update-later" onClick={close} disabled={busy}>Later</button>
          {info.canSelfUpdate ? (
            <button type="button" className="kz-update-go" onClick={start} disabled={busy}>
              {busy ? "Updating…" : error ? "Try again" : "Update now"}
            </button>
          ) : (
            <a href={info.releasePage} target="_blank" rel="noopener noreferrer" className="kz-update-go">Download</a>
          )}
        </div>
      </div>
    </div>,
    document.body
  );
}

UpdatePanel.propTypes = {
  info: PropTypes.shape({
    currentVersion: PropTypes.string,
    latestVersion: PropTypes.string,
    canSelfUpdate: PropTypes.bool,
    releasePage: PropTypes.string,
  }).isRequired,
  onClose: PropTypes.func.isRequired,
};
