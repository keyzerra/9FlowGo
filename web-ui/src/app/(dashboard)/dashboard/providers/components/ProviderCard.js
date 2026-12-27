"use client";

import Link from "next/link";
import PropTypes from "prop-types";
import { Toggle } from "@/shared/components";
import ProviderIcon from "@/shared/components/ProviderIcon";
import { getProviderIconSrc } from "@/shared/utils/providerIcon";
import {
  OPENAI_COMPATIBLE_PREFIX,
  ANTHROPIC_COMPATIBLE_PREFIX,
} from "@/shared/constants/providers";

// What sets a card apart within its section; the rest is in the section's title.
function tagLabel(id, provider, kind) {
  if (id.startsWith(ANTHROPIC_COMPATIBLE_PREFIX)) return "Messages";
  if (id.startsWith(OPENAI_COMPATIBLE_PREFIX)) return provider.apiType === "responses" ? "Responses" : "Chat";
  return kind === "cookie" ? "Cookie" : null;
}

function Logo({ provider }) {
  const color = provider.color || "#888888";
  return (
    <span className="kz-prov-logo" style={{ backgroundColor: color.length > 7 ? color : `${color}15` }}>
      <ProviderIcon
        src={getProviderIconSrc(provider.id)}
        alt=""
        size={30}
        className="object-contain"
        fallbackText={provider.textIcon || provider.id.slice(0, 2).toUpperCase()}
        fallbackColor={provider.color}
      />
    </span>
  );
}

const providerShape = PropTypes.shape({
  id: PropTypes.string.isRequired,
  name: PropTypes.string.isRequired,
  color: PropTypes.string,
  textIcon: PropTypes.string,
  apiType: PropTypes.string,
  noAuth: PropTypes.bool,
});

Logo.propTypes = { provider: providerShape.isRequired };

function Status({ stats, noAuth }) {
  const { connected, error, errorCode, errorTime, allDisabled, total } = stats;
  if (allDisabled) return <span>Disabled</span>;
  if (total === 0) return noAuth ? <span className="is-ok">Ready</span> : <span>No connections</span>;
  if (!connected && !error) return <span>Not tested</span>;
  return (
    <>
      {connected > 0 && <span className="is-ok"><b>{connected}</b> <span>Connected</span></span>}
      {error > 0 && (
        <span className="is-bad" title={errorTime || undefined}>
          <b>{error}</b> <span>Error</span>{errorCode && ` (${errorCode})`}
        </span>
      )}
    </>
  );
}

Status.propTypes = { stats: PropTypes.object.isRequired, noAuth: PropTypes.bool };

/** One provider: its name, the state of its accounts, and their switch. */
export default function ProviderCard({ id, provider, kind, stats, onToggle }) {
  const { total, allDisabled } = stats;
  const tag = tagLabel(id, provider, kind);
  return (
    <article className={`kz-prov-card ${total > 0 ? "is-used" : ""} ${allDisabled ? "is-off" : ""}`}>
      <Logo provider={provider} />
      <div className="kz-prov-text">
        <h3 title={provider.name}>
          <Link href={`/dashboard/providers/${id}`}>{provider.name}</Link>
        </h3>
        <p className="kz-prov-status">
          <Status stats={stats} noAuth={provider.noAuth} />
          {tag && <span>{tag}</span>}
        </p>
      </div>
      {total > 0 && (
        <Toggle
          size="sm"
          checked={!allDisabled}
          onChange={onToggle}
          title={allDisabled ? "Enable provider" : "Disable provider"}
        />
      )}
    </article>
  );
}

ProviderCard.propTypes = {
  id: PropTypes.string.isRequired,
  provider: providerShape.isRequired,
  kind: PropTypes.string,
  stats: PropTypes.object.isRequired,
  onToggle: PropTypes.func,
};
