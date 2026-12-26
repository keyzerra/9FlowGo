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

const KIND_LABELS = {
  oauth: "OAuth",
  free: "Free",
  freeTier: "Free tier",
  apikey: "API Key",
  cookie: "Cookie",
};
const MAX_PIPS = 10;

function iconSrc(id, provider) {
  if (id.startsWith(OPENAI_COMPATIBLE_PREFIX) && provider.apiType)
    return provider.apiType === "responses" ? "/providers/oai-r.png" : "/providers/oai-cc.png";
  if (id.startsWith(ANTHROPIC_COMPATIBLE_PREFIX)) return "/providers/anthropic-m.png";
  return getProviderIconSrc(provider.id);
}

function kindLabel(id, provider, kind) {
  if (id.startsWith(ANTHROPIC_COMPATIBLE_PREFIX)) return "Messages";
  if (id.startsWith(OPENAI_COMPATIBLE_PREFIX)) return provider.apiType === "responses" ? "Responses" : "Chat";
  return KIND_LABELS[kind];
}

function Logo({ id, provider, size }) {
  const color = provider.color || "#888888";
  return (
    <span className="kz-prov-logo" style={{ backgroundColor: color.length > 7 ? color : `${color}15` }}>
      <ProviderIcon
        src={iconSrc(id, provider)}
        alt=""
        size={size}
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

Logo.propTypes = { id: PropTypes.string.isRequired, provider: providerShape.isRequired, size: PropTypes.number };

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

/** A provider in use: its accounts, their state, and the switch. */
export function ProviderCard({ id, provider, kind, stats, testing, testDisabled, onTest, onToggle }) {
  const { total, allDisabled, accounts } = stats;
  return (
    <article className={`kz-prov-card lg-surface ${allDisabled ? "is-off" : ""}`}>
      <div className="kz-prov-top">
        <Logo id={id} provider={provider} size={34} />
        <div className="min-w-0 flex-1">
          <h3 title={provider.name}>
            <Link href={`/dashboard/providers/${id}`}>{provider.name}</Link>
          </h3>
          <p>{kindLabel(id, provider, kind)}</p>
        </div>
        {total > 0 && (
          <Toggle
            size="sm"
            checked={!allDisabled}
            onChange={onToggle}
            title={allDisabled ? "Enable provider" : "Disable provider"}
          />
        )}
      </div>
      <div className="kz-prov-foot">
        {total > 1 && (
          <span className="kz-prov-pips" aria-hidden="true">
            {accounts.slice(0, MAX_PIPS).map((state, i) => <i key={i} className={`is-${state}`} />)}
          </span>
        )}
        <span className="kz-prov-status"><Status stats={stats} noAuth={provider.noAuth} /></span>
        {total > 0 && !allDisabled && (
          <button type="button" onClick={onTest} disabled={testDisabled} aria-label={`Test ${provider.name}`} title="Test connections">
            <span className={`material-symbols-outlined ${testing ? "animate-spin" : ""}`} aria-hidden="true">
              {testing ? "progress_activity" : "play_arrow"}
            </span>
            <span>Test</span>
          </button>
        )}
      </div>
    </article>
  );
}

ProviderCard.propTypes = {
  id: PropTypes.string.isRequired,
  provider: providerShape.isRequired,
  kind: PropTypes.string,
  stats: PropTypes.object.isRequired,
  testing: PropTypes.bool,
  testDisabled: PropTypes.bool,
  onTest: PropTypes.func,
  onToggle: PropTypes.func,
};

/** A provider that is not set up yet: just its name, one click from setup. */
export function ProviderTile({ id, provider, kind }) {
  return (
    <Link href={`/dashboard/providers/${id}`} className="kz-prov-tile" title={provider.name}>
      <Logo id={id} provider={provider} size={26} />
      <span className="kz-prov-name">{provider.name}</span>
      {kind === "cookie" && <small>Cookie</small>}
      <span className="material-symbols-outlined" aria-hidden="true">add</span>
    </Link>
  );
}

ProviderTile.propTypes = { id: PropTypes.string.isRequired, provider: providerShape.isRequired, kind: PropTypes.string };
