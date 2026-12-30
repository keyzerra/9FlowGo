"use client";

import { Button } from "@/shared/components";
import { useCopyToClipboard } from "@/shared/hooks/useCopyToClipboard";
import {
  SKILLS,
  SKILLS_INSTALL,
  SKILLS_SITE_URL,
  SKILLS_TREE_URL,
  getSkillRawUrl,
  getSkillBlobUrl,
} from "@/shared/constants/skills";

const promptFor = (id) => `Read this skill and use it: ${getSkillRawUrl(id)}`;

function EntryPanel({ skill }) {
  const { copied, copy } = useCopyToClipboard(2000);
  const prompt = promptFor(skill.id);
  return (
    <section className="lg-surface kz-panel" aria-label="Start here">
      <div className="flex flex-col gap-5 p-6">
        <div className="flex items-start gap-4">
          <div className="kz-icon-tile kz-icon-tile-lg">
            <span className="material-symbols-outlined" aria-hidden="true">{skill.icon}</span>
          </div>
          <div className="min-w-0">
            <h2 className="text-xl font-medium tracking-[-0.01em]">Start with one prompt</h2>
            <p className="mt-1 max-w-2xl text-sm text-text-muted">
              Paste this into any AI agent. It covers the base URL, auth and model discovery, and links to every skill below.
            </p>
          </div>
        </div>
        <div className="kz-prompt">
          <code>{prompt}</code>
          <Button size="sm" icon={copied ? "check" : "content_copy"} onClick={() => copy(prompt)}>
            {copied ? "Copied" : "Copy prompt"}
          </Button>
        </div>
      </div>
    </section>
  );
}

function InstallPanel() {
  const { copied, copy } = useCopyToClipboard(2000);
  return (
    <section className="lg-surface kz-panel" aria-label="Install in your coding tools">
      <div className="flex flex-col gap-5 p-6">
        <div className="flex items-start gap-4">
          <div className="kz-icon-tile kz-icon-tile-lg">
            <span className="material-symbols-outlined" aria-hidden="true">download</span>
          </div>
          <div className="min-w-0">
            <h2 className="text-xl font-medium tracking-[-0.01em]">Install in your coding tools</h2>
            <p className="mt-1 max-w-2xl text-sm text-text-muted">
              Run this in a terminal and choose the skills and tools. It needs Node.js.{" "}
              <a href={SKILLS_SITE_URL} target="_blank" rel="noreferrer" className="font-medium text-text-main hover:opacity-80">About skills.sh</a>
            </p>
          </div>
        </div>
        <div className="kz-prompt">
          <code>{SKILLS_INSTALL}</code>
          <Button size="sm" icon={copied ? "check" : "content_copy"} onClick={() => copy(SKILLS_INSTALL)}>
            {copied ? "Copied" : "Copy command"}
          </Button>
        </div>
      </div>
    </section>
  );
}

function SkillCard({ skill }) {
  const { copied, copy } = useCopyToClipboard(2000);
  const url = getSkillRawUrl(skill.id);
  return (
    <article className="lg-surface kz-skill">
      <div className="flex items-start gap-3">
        <div className="kz-icon-tile">
          <span className="material-symbols-outlined" aria-hidden="true">{skill.icon}</span>
        </div>
        <div className="min-w-0">
          <h3 className="kz-section-title">{skill.name}</h3>
          {skill.endpoint && (
            <code className="block truncate text-[11px] text-text-muted">{skill.endpoint}</code>
          )}
        </div>
      </div>
      <p className="flex-1 text-[13px] leading-relaxed text-text-muted">{skill.description}</p>
      <div className="kz-skill-foot">
        <button type="button" onClick={() => copy(url)} title={url} aria-label={`Copy link: ${skill.name}`}>
          <span className="material-symbols-outlined" aria-hidden="true">{copied ? "check" : "content_copy"}</span>
          {copied ? "Copied" : "Copy link"}
        </button>
        <a href={getSkillBlobUrl(skill.id)} target="_blank" rel="noreferrer">
          View source
          <span className="material-symbols-outlined" aria-hidden="true">open_in_new</span>
        </a>
      </div>
    </article>
  );
}

export default function SkillsPage() {
  const entry = SKILLS.find((s) => s.isEntry);
  const rest = SKILLS.filter((s) => !s.isEntry);
  return (
    <div className="flex flex-col gap-8">
      {entry && <EntryPanel skill={entry} />}
      <InstallPanel />

      <section className="flex flex-col gap-4">
        <div className="flex flex-wrap items-end justify-between gap-3">
          <div>
            <h2 className="text-base font-medium">Single capabilities</h2>
            <p className="text-sm text-text-muted">Share only what the agent needs.</p>
          </div>
          <a
            href={SKILLS_TREE_URL}
            target="_blank"
            rel="noreferrer"
            className="inline-flex items-center gap-1.5 text-sm text-text-main hover:opacity-80"
          >
            View all on GitHub
            <span className="material-symbols-outlined text-[16px]" aria-hidden="true">open_in_new</span>
          </a>
        </div>
        <div className="kz-skill-grid">
          {rest.map((skill) => (
            <SkillCard key={skill.id} skill={skill} />
          ))}
        </div>
      </section>
    </div>
  );
}
