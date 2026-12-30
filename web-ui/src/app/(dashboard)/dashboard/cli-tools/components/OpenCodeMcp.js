"use client";

import { useState, useEffect } from "react";
import { Button, ConfirmModal, Input, Modal, SegmentedControl, Toggle } from "@/shared/components";
import { translate } from "@/i18n/runtime";
import { Option, Options, ToolMessage } from "./ToolPage";

const ENDPOINT = "/api/cli-tools/opencode-mcp";
const EMPTY = { kind: "remote", name: "", url: "", command: "", extras: "" };
const KINDS = [{ value: "remote", label: "Online" }, { value: "local", label: "On this computer" }];

// One "Name: value" or NAME=value per line; null when a line is neither.
function parsePairs(text, separator) {
  const out = {};
  for (const line of text.split("\n").map((l) => l.trim()).filter(Boolean)) {
    const at = line.indexOf(separator);
    if (at < 1) return null;
    out[line.slice(0, at).trim()] = line.slice(at + 1).trim();
  }
  return out;
}

async function call(method, path = "", body) {
  const res = await fetch(ENDPOINT + path, {
    method,
    headers: body ? { "Content-Type": "application/json" } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || "Could not reach 9FlowGo");
  return data.servers || [];
}

// The MCP servers in OpenCode's own global config. Each change is saved at
// once, apart from Apply.
export default function OpenCodeMcp() {
  const [servers, setServers] = useState(null);
  const [message, setMessage] = useState(null);
  const [busy, setBusy] = useState(false);
  const [form, setForm] = useState(null);
  const [formError, setFormError] = useState("");
  const [removing, setRemoving] = useState(null);

  useEffect(() => {
    let gone = false;
    const load = () => call("GET").then(
      (list) => { if (!gone) { setServers(list); setMessage(null); } },
      (error) => { if (!gone) setMessage({ type: "error", text: error.message }); },
    );
    load();
    // OpenCode may have changed the list while the page was in the background.
    window.addEventListener("focus", load);
    return () => { gone = true; window.removeEventListener("focus", load); };
  }, []);

  const run = async (request, onError = (text) => setMessage({ type: "error", text })) => {
    setBusy(true);
    setMessage(null);
    try {
      setServers(await request());
      return true;
    } catch (error) {
      onError(error.message);
      return false;
    } finally {
      setBusy(false);
    }
  };

  const edit = (patch) => { setFormError(""); setForm((f) => ({ ...f, ...patch })); };
  const local = form?.kind === "local";
  const complete = !!form?.name.trim() && !!(local ? form.command : form?.url || "").trim();
  const save = async (e) => {
    e?.preventDefault();
    if (!complete || busy) return;
    const pairs = parsePairs(form.extras, local ? "=" : ":");
    if (!pairs) {
      setFormError(local ? "Write each variable as NAME=value" : "Write each header as Name: value");
      return;
    }
    const body = local
      ? { name: form.name, command: form.command, environment: pairs }
      : { name: form.name, url: form.url, headers: pairs };
    if (await run(() => call("POST", "", body), setFormError)) setForm(null);
  };

  return (
    <section className="kz-tool-mcp">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0 flex-[1_1_16rem]">
          <h2 className="text-base font-semibold text-text-main">MCP</h2>
          <p className="text-xs text-text-muted">Extra tools for OpenCode, in all of your projects. Saved at once, without Apply.</p>
        </div>
        {servers && (
          <div className="flex items-center gap-3">
            <a href="https://mcp.so" target="_blank" rel="noopener noreferrer" className="text-xs font-medium text-text-muted hover:text-text-main">Find MCPs →</a>
            <Button variant="secondary" size="sm" icon="add" onClick={() => { setFormError(""); setForm(EMPTY); }}>Add MCP</Button>
          </div>
        )}
      </div>

      {servers?.length === 0 && <p className="text-sm text-text-muted">No MCPs added</p>}
      {servers?.length > 0 && (
        <Options>
          {servers.map((s) => (
            <Option
              key={s.name}
              icon={s.local ? "terminal" : "link"}
              title={<span translate="no">{s.name}</span>}
              tag={s.locked && <span className="kz-tag kz-tag-neutral text-[11px]" title={translate("This file has comments, so it can only be changed by hand")}>Read only</span>}
              control={
                <span className="flex shrink-0 items-center gap-2">
                  <button type="button" className="kz-icon-btn is-danger" title={translate("Delete")} aria-label={`${translate("Delete")} ${s.name}`} disabled={busy || s.locked} onClick={() => setRemoving(s)}>
                    <span className="material-symbols-outlined text-[18px]" aria-hidden="true">delete</span>
                  </button>
                  <Toggle checked={s.enabled} disabled={busy || s.locked} title={s.name} onChange={(enabled) => run(() => call("PATCH", `/${encodeURIComponent(s.name)}`, { enabled }))} />
                </span>
              }
            >
              <span translate="no" className="break-all">{s.local ? s.command?.join(" ") : s.url}</span>
            </Option>
          ))}
        </Options>
      )}
      <ToolMessage message={message} />
      <p className="text-xs text-text-muted">
        MCPs of a single project are not shown here. Each one takes room in the model&apos;s context, so keep on only what you use. If one asks you to sign in, open OpenCode and type /mcps.
      </p>

      <Modal
        isOpen={!!form}
        onClose={() => setForm(null)}
        title="Add MCP"
        size="sm"
        footer={
          <>
            <Button variant="ghost" onClick={() => setForm(null)}>Cancel</Button>
            <Button variant="primary" disabled={!complete} loading={busy} onClick={save}>Add</Button>
          </>
        }
      >
        {form && (
          <form className="flex flex-col gap-4" onSubmit={save}>
            <SegmentedControl ariaLabel="Kind of MCP" options={KINDS} value={form.kind} onChange={(kind) => edit({ kind, extras: "" })} />
            <Input label="Name" placeholder="my-mcp" value={form.name} maxLength={64} onChange={(e) => edit({ name: e.target.value.replace(/\s+/g, "-") })} />
            {local ? (
              <Input label="Command" placeholder="npx -y @modelcontextprotocol/server-everything" value={form.command} onChange={(e) => edit({ command: e.target.value })} hint="OpenCode starts this program on your computer. Add only what you trust." />
            ) : (
              <Input label="URL" type="url" placeholder="https://mcp.context7.com/mcp" value={form.url} onChange={(e) => edit({ url: e.target.value })} />
            )}
            <div className="flex flex-col gap-1.5">
              <label htmlFor="opencode-mcp-extras" className="text-sm font-medium text-text-main">{local ? "Variables (optional)" : "Headers (optional)"}</label>
              <textarea
                id="opencode-mcp-extras"
                rows={2}
                spellCheck={false}
                className="lg-inset w-full rounded-[14px] px-3 py-2 font-mono text-sm text-text-main focus:outline-none focus:ring-2 focus:ring-brand-500/25"
                placeholder={local ? "API_KEY=..." : "Authorization: Bearer ..."}
                value={form.extras}
                onChange={(e) => edit({ extras: e.target.value })}
              />
              <p className="text-xs text-text-muted">One per line. They are saved in OpenCode&apos;s config file.</p>
            </div>
            {formError && <p role="alert" className="text-sm text-error">{formError}</p>}
            <button type="submit" hidden />
          </form>
        )}
      </Modal>

      <ConfirmModal
        isOpen={!!removing}
        title={removing ? `${translate("Delete")} "${removing.name}"?` : ""}
        message="OpenCode can no longer use its tools. Keys written with it are deleted too."
        confirmText="Delete"
        variant="danger"
        loading={busy}
        onClose={() => setRemoving(null)}
        onConfirm={async () => {
          await run(() => call("DELETE", `/${encodeURIComponent(removing.name)}`));
          setRemoving(null);
        }}
      />
    </section>
  );
}
