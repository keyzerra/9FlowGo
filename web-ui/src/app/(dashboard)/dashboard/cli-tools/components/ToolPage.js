"use client";

import Link from "next/link";
import { Button } from "@/shared/components";

// The parts every tool page is built from. The cards keep their own settings;
// how a page looks is decided here and under "Tool pages" in globals.css.

// Where its makers explain it, at the end of the page.
export function ToolDocs({ tool }) {
  if (!/^https?:/.test(tool.docsUrl || "")) return null;
  return (
    <a href={tool.docsUrl} target="_blank" rel="noopener noreferrer" className="inline-flex w-fit items-center gap-1.5 px-1 text-sm text-text-muted hover:text-text-main">
      <span className="material-symbols-outlined text-[18px]" aria-hidden="true">menu_book</span>
      <span>Documentation</span>
    </a>
  );
}

// One thing to know or do first, with its button right behind the words.
export function Notice({ icon = "flag", children, action }) {
  return (
    <div className="kz-notice">
      <span className="material-symbols-outlined text-[18px]" aria-hidden="true">{icon}</span>
      <p><span>{children}</span>{action && <> {action}</>}</p>
    </div>
  );
}

function NoticeLink({ href, children }) {
  return (
    <Link href={href} className="kz-notice-link">
      <span>{children}</span>
      <span className="material-symbols-outlined text-[16px]" aria-hidden="true">arrow_forward</span>
    </Link>
  );
}

// What is missing in 9FlowGo itself before a tool can answer.
export function BeforeYouStart({ needsProvider, needsKey }) {
  if (!needsProvider && !needsKey) return null;
  return (
    <section className="flex flex-col gap-2" aria-label="Before you start">
      {needsProvider && (
        <Notice icon="dns" action={<NoticeLink href="/dashboard/providers">Add a provider</NoticeLink>}>There are no models to choose from yet.</Notice>
      )}
      {needsKey && (
        <Notice icon="vpn_key" action={<NoticeLink href="/dashboard/endpoint">Create an API key</NoticeLink>}>9FlowGo asks for an API key.</Notice>
      )}
    </section>
  );
}

// A list of things that can be switched on or taken away: what it is on the
// left, the switch or button on the right.
export function Options({ children }) {
  return <div className="kz-options">{children}</div>;
}

export function Option({ icon, title, tag, control, children }) {
  return (
    <div className="kz-option">
      <span className="kz-icon-tile" aria-hidden="true"><span className="material-symbols-outlined">{icon}</span></span>
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <span className="text-sm font-medium text-text-main">{title}</span>
          {tag}
        </div>
        {children && <div className="text-xs leading-relaxed text-text-muted [overflow-wrap:anywhere]">{children}</div>}
      </div>
      {control}
    </div>
  );
}

export function RemoveButton({ onClick }) {
  return (
    <button type="button" onClick={onClick} className="kz-icon-btn shrink-0 hover:text-red-500" aria-label="Remove" title="Remove">
      <span className="material-symbols-outlined text-[18px]" aria-hidden="true">close</span>
    </button>
  );
}

// The heading of a card, with its state beside it.
export function ToolSectionHeader({ title = "Connect to 9FlowGo", children }) {
  return (
    <div className="flex flex-wrap items-center gap-2">
      <h2 className="text-base font-semibold text-text-main">{title}</h2>
      {children}
    </div>
  );
}

export function Checking() {
  return (
    <div className="flex items-center gap-2 text-sm text-text-muted" role="status">
      <span className="material-symbols-outlined animate-spin text-[18px]">progress_activity</span>
      <span>Looking for its settings...</span>
    </div>
  );
}

// In the place of the settings of a tool that is not here. The card above
// installs it; the settings can also be copied to another computer.
export function NotInstalled({ onManualConfig, children }) {
  return (
    <div className="flex flex-col gap-3">
      <p className="text-sm text-text-muted">Install the tool first. Then choose its model here.</p>
      {children}
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <span className="text-sm text-text-muted">Is it on another computer?</span>
        <Button variant="secondary" size="sm" onClick={onManualConfig}>
          <span className="material-symbols-outlined text-[14px] mr-1">content_copy</span>Copy the settings
        </Button>
      </div>
    </div>
  );
}

// Settings most people leave alone. used marks that one of them is set.
export function Advanced({ title = "Advanced settings", icon = "tune", used, children }) {
  return (
    <details className="kz-tool-more">
      <summary>
        <span className="material-symbols-outlined text-[18px]">{icon}</span>
        <span>{title}</span>
        {used && <span className="kz-tag kz-tag-info text-[11px]">In use</span>}
        <span className="material-symbols-outlined kz-tool-more-arrow text-[18px]">expand_more</span>
      </summary>
      <div className="kz-fields">{children}</div>
    </details>
  );
}

// Notes on a tool, quiet: what can go wrong first.
export function ToolNotes({ notes, open }) {
  if (!notes?.length) return null;
  const urgent = (note) => note.type === "warning" || note.type === "cloudCheck";
  const sorted = [...notes].sort((a, b) => urgent(b) - urgent(a));
  return (
    <details className="kz-tool-more" open={open}>
      <summary>
        <span className="material-symbols-outlined text-[18px]">info</span>
        <span>Good to know</span>
        <span className="material-symbols-outlined kz-tool-more-arrow text-[18px]">expand_more</span>
      </summary>
      <ul className="flex flex-col gap-2 text-sm text-text-muted">
        {sorted.map((note) => (
          <li key={note.text} className="flex items-start gap-2">
            <span className={`material-symbols-outlined mt-0.5 shrink-0 text-[16px] ${urgent(note) ? "kz-newer-text" : ""}`}>{urgent(note) ? "warning" : "check"}</span>
            <span className="min-w-0 [overflow-wrap:anywhere]">{note.text}</span>
          </li>
        ))}
      </ul>
    </details>
  );
}

export function ToolMessage({ message }) {
  if (!message?.text) return null;
  const good = message.type === "success";
  return (
    <div role={good ? "status" : "alert"} className={`flex items-start gap-2 rounded-[10px] px-3 py-2 text-sm [overflow-wrap:anywhere] ${good ? "bg-green-500/10 text-green-700 dark:text-green-400" : message.type === "info" ? "bg-yellow-500/10 text-yellow-700 dark:text-yellow-400" : "bg-red-500/10 text-red-600 dark:text-red-400"}`}>
      <span className="material-symbols-outlined mt-0.5 text-[16px]">{good ? "check_circle" : message.type === "info" ? "info" : "error"}</span>
      <span>{message.text}</span>
    </div>
  );
}
