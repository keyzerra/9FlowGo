"use client";

import Link from "next/link";
import PropTypes from "prop-types";
import { Button } from "@/shared/components";
import ProviderIcon from "@/shared/components/ProviderIcon";

// "Invalid API key or base URL (Get "https://…": dial tcp …)" → the part before
// the technical tail, which stays in the tooltip.
const shortReason = (text) => text.replace(/\s*\((?:Get|Post|Head) "[\s\S]*$/, "").trim() || text;

function FailedProvider({ provider, problems, busy, disabled, onRetry }) {
  const [first, ...more] = problems;
  return (
    <li className={busy ? "is-busy" : ""}>
      <ProviderIcon
        src={provider.imageUrl}
        alt=""
        size={28}
        className="object-contain"
        fallbackText={provider.textIcon}
      />
      <div title={problems.map((p) => `${p.name}: ${p.error}`).join("\n")}>
        <Link href={`/dashboard/providers/${provider.id}`}>{provider.label}</Link>
        <p>{busy ? "Testing..." : shortReason(first.error)}</p>
      </div>
      {more.length > 0 && !busy && <small>+{more.length}</small>}
      <button type="button" onClick={onRetry} disabled={disabled} aria-label={`Test ${provider.label} again`} title="Test again">
        <span className={`material-symbols-outlined ${busy ? "animate-spin" : ""}`} aria-hidden="true">refresh</span>
      </button>
    </li>
  );
}

const providerShape = PropTypes.shape({
  id: PropTypes.string.isRequired,
  label: PropTypes.string.isRequired,
  imageUrl: PropTypes.string,
  textIcon: PropTypes.string,
});

FailedProvider.propTypes = {
  provider: providerShape.isRequired,
  problems: PropTypes.arrayOf(PropTypes.shape({ name: PropTypes.string, error: PropTypes.string })).isRequired,
  busy: PropTypes.bool,
  disabled: PropTypes.bool,
  onRetry: PropTypes.func.isRequired,
};

/** What the last test found: a mark per provider, and a card for each that failed. */
export default function TestResult({ providers, results, active, running, onRetry, onClose }) {
  const tested = providers.filter(({ id }) => results[id]);
  const failed = tested.filter(({ id }) => results[id].length > 0);
  const works = tested.length - failed.length;
  return (
    <div className="kz-result">
      <div className="kz-result-head" role="status">
        <span className="kz-result-marks" aria-hidden="true">
          {tested.map(({ id, label }) => <i key={id} className={results[id].length > 0 ? "is-bad" : ""} title={label} />)}
        </span>
        <p>
          <b>{works}</b> <span>{works === 1 ? "provider works" : "providers work"}</span>
          {failed.length > 0 && <em><b>{failed.length}</b> <span>failed</span></em>}
        </p>
        {failed.length > 1 && (
          <Button size="sm" variant="secondary" onClick={() => onRetry(failed.map(({ id }) => id))} disabled={running}>Test failed again</Button>
        )}
        <button type="button" className="kz-icon-btn" onClick={onClose} aria-label="Close" title="Close">
          <span className="material-symbols-outlined" aria-hidden="true">close</span>
        </button>
      </div>
      {failed.length > 0 && (
        <ul className="custom-scrollbar">
          {failed.map((provider) => (
            <FailedProvider
              key={provider.id}
              provider={provider}
              problems={results[provider.id]}
              busy={active.includes(provider.id)}
              disabled={running}
              onRetry={() => onRetry([provider.id])}
            />
          ))}
        </ul>
      )}
    </div>
  );
}

TestResult.propTypes = {
  providers: PropTypes.arrayOf(providerShape).isRequired,
  results: PropTypes.object.isRequired,
  active: PropTypes.arrayOf(PropTypes.string).isRequired,
  running: PropTypes.bool,
  onRetry: PropTypes.func.isRequired,
  onClose: PropTypes.func.isRequired,
};
