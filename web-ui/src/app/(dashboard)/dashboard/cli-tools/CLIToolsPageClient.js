"use client";

import { useState, useEffect } from "react";
import { CardSkeleton } from "@/shared/components";
import { CLI_TOOLS, MITM_TOOLS } from "@/shared/constants/cliTools";
import { MitmLinkCard } from "./components";
import InstallHint from "./components/InstallHint";
import ToolSummaryCard from "./components/ToolSummaryCard";

const ALL_STATUSES_URL = "/api/cli-tools/all-statuses";
const INSTALLER_URL = "/api/cli-tools/installer";

// The tools 9FlowGo can install and that are not here. The server tells it only
// to a browser on its own computer.
async function missingTools() {
  try {
    const res = await fetch(INSTALLER_URL);
    if (!res.ok) return [];
    const { available, tools } = await res.json();
    return available ? Object.entries(tools || {}).filter(([, t]) => t.kind === "install" && !t.installed) : [];
  } catch {
    return [];
  }
}

export default function CLIToolsPageClient() {
  const [loading, setLoading] = useState(true);
  const [toolStatuses, setToolStatuses] = useState({});
  const [installable, setInstallable] = useState(false);

  useEffect(() => {
    let mounted = true;
    (async () => {
      try {
        const [res, missing] = await Promise.all([fetch(ALL_STATUSES_URL), missingTools()]);
        const statuses = res.ok ? await res.json() : {};
        if (!mounted) return;
        // Settings of an earlier installation do not make a tool installed.
        for (const [id] of missing) if (statuses[id]) statuses[id] = { ...statuses[id], installed: false };
        setToolStatuses(statuses);
        setInstallable(missing.some(([, t]) => !t.reason));
      } catch (error) {
        console.log("Error fetching tool statuses:", error);
      } finally {
        if (mounted) setLoading(false);
      }
    })();
    return () => { mounted = false; };
  }, []);

  if (loading) {
    return (
      <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2 sm:gap-4">
        <CardSkeleton />
        <CardSkeleton />
        <CardSkeleton />
        <CardSkeleton />
        <CardSkeleton />
        <CardSkeleton />
      </div>
    );
  }

  const regularTools = Object.entries(CLI_TOOLS);
  const mitmTools = Object.entries(MITM_TOOLS);

  return (
    <div className="flex w-full flex-col gap-6">
      {installable && <InstallHint />}
      <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2 sm:gap-4">
        {regularTools.map(([toolId, tool]) => (
          <ToolSummaryCard key={toolId} toolId={toolId} tool={tool} status={toolStatuses[toolId]} />
        ))}
      </div>
      <div className="flex flex-col gap-3 sm:gap-4">
        <div className="flex items-center gap-2 px-1">
          <span className="material-symbols-outlined text-[18px] text-primary">security</span>
          <h2 className="text-sm font-semibold text-text-main">MITM Tools</h2>
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2 sm:gap-4">
          {mitmTools.map(([toolId, tool]) => (
            <MitmLinkCard key={toolId} tool={tool} />
          ))}
        </div>
      </div>
    </div>
  );
}
