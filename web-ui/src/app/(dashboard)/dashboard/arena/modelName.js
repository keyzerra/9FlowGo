import { AI_PROVIDERS, getProviderByAlias } from "@/shared/constants/providers";

// Splits "claude/claude-opus-5-6" for display. A combo or a
// model with injected instructions has no provider part.
export function modelName(id) {
  const at = String(id || "").indexOf("/");
  if (at < 0) return { name: id, provider: "Custom", icon: "" };
  const key = id.slice(0, at);
  const info = AI_PROVIDERS[key] || getProviderByAlias(key);
  return { name: id.slice(at + 1), provider: info?.name || key, icon: info?.id || key };
}

export function seconds(ms) {
  if (!ms) return "—";
  return ms < 1000 ? `${ms} ms` : `${(ms / 1000).toFixed(1)} s`;
}
