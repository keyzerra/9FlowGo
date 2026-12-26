"use client";

import PropTypes from "prop-types";
import ProviderIcon from "@/shared/components/ProviderIcon";
import { useCopyToClipboard } from "@/shared/hooks/useCopyToClipboard";
import { getInputTokens, getOutputTokens, getCachedTokens, getCacheCreationTokens } from "./tokenDisplay";

export function formatMs(ms) {
  const value = ms || 0;
  return value < 1000 ? `${value} ms` : `${(value / 1000).toFixed(1)} s`;
}

// One bar split into parts, with every part named and counted below it.
function SplitBar({ parts, format }) {
  const shown = parts.filter((p) => p.value > 0);
  return (
    <>
      <div className="kz-split" aria-hidden="true">
        {shown.map((p) => <i key={p.label} className={p.tone} style={{ flexGrow: p.value }} />)}
      </div>
      <dl className="kz-split-list">
        {shown.map((p) => (
          <div key={p.label}>
            <dt><i className={p.tone} aria-hidden="true" />{p.label}</dt>
            <dd>{format(p.value)}</dd>
          </div>
        ))}
      </dl>
    </>
  );
}

SplitBar.propTypes = { parts: PropTypes.array.isRequired, format: PropTypes.func.isRequired };

// The panel behind "Detail" in Usage > Details. Prompts and answers are never
// stored, so it shows what is: outcome, time, tokens and where the call went.
export default function RequestDetail({ detail, providerName }) {
  const { copied, copy } = useCopyToClipboard(2000);
  const ok = detail.status === "success";
  const total = detail.latency?.total || 0;
  const ttft = Math.min(detail.latency?.ttft || 0, total);
  const input = getInputTokens(detail.tokens);
  const output = getOutputTokens(detail.tokens);
  const cached = getCachedTokens(detail.tokens);
  const cacheWrite = getCacheCreationTokens(detail.tokens);
  const pxpipe = detail.pxpipe;

  return (
    <div className="kz-req">
      <div className="kz-req-head">
        <span className="kz-icon-tile">
          <ProviderIcon providerId={detail.provider} alt="" size={26} fallbackText={(providerName || "?").slice(0, 2).toUpperCase()} />
        </span>
        <div>
          <h3>{detail.model}</h3>
          <p>{providerName}</p>
        </div>
        <span className={`kz-tag ${ok ? "kz-tag-success" : "kz-tag-error"}`}>
          <span>{ok ? "Success" : "Failed"}</span>
          {detail.httpStatus > 0 && <span>{detail.httpStatus}</span>}
        </span>
      </div>

      <section>
        <header><h4>Time</h4><b>{formatMs(total)}</b></header>
        {ttft > 0 && ttft < total ? (
          <SplitBar format={formatMs} parts={[
            { label: "Until the first word", value: ttft, tone: "is-soft" },
            { label: "Writing the answer", value: total - ttft, tone: "is-main" },
          ]} />
        ) : (
          <p>{ok ? "The answer arrived in one piece." : "The request ended before an answer started."}</p>
        )}
      </section>

      <section>
        <header><h4>Tokens</h4><b>{(input + output).toLocaleString()}</b></header>
        {input + output > 0 ? (
          <SplitBar format={(n) => n.toLocaleString()} parts={[
            { label: "New input", value: Math.max(0, input - cached - cacheWrite), tone: "is-input" },
            { label: "Input read from cache", value: cached, tone: "is-cached" },
            { label: "Input written to cache", value: cacheWrite, tone: "is-write" },
            { label: "Output", value: output, tone: "is-output" },
          ]} />
        ) : (
          <p>No tokens were counted for this request.</p>
        )}
      </section>

      {pxpipe && (
        <section>
          <header><h4>PXPIPE</h4><b>{pxpipe.applied ? `${pxpipe.savedPct || 0}%` : "Skipped"}</b></header>
          {pxpipe.applied ? (
            <dl className="kz-req-facts">
              <div><dt>Original (est.)</dt><dd>{(pxpipe.tokensBeforeEst || 0).toLocaleString()}</dd></div>
              <div><dt>Compressed (est.)</dt><dd>{(pxpipe.tokensAfterEst || 0).toLocaleString()}</dd></div>
              <div><dt>Images</dt><dd>{pxpipe.imageCount || 0}</dd></div>
              <div><dt>Duration</dt><dd>{formatMs(pxpipe.durationMs)}</dd></div>
            </dl>
          ) : (
            <p>{pxpipe.reason}{pxpipe.detail ? `: ${pxpipe.detail}` : ""}</p>
          )}
        </section>
      )}

      <section>
        <header><h4>Request</h4></header>
        <dl className="kz-req-facts">
          <div><dt>Sent</dt><dd>{new Date(detail.timestamp).toLocaleString()}</dd></div>
          {detail.account && <div><dt>Account</dt><dd data-i18n-skip="true">{detail.account}</dd></div>}
          {detail.endpoint && <div><dt>Endpoint</dt><dd><code>{detail.endpoint}</code></dd></div>}
          <div><dt>Answer mode</dt><dd>{detail.stream ? "Streamed" : "All at once"}</dd></div>
          <div>
            <dt>ID</dt>
            <dd>
              <code>{detail.id}</code>
              <button type="button" className="kz-icon-btn" onClick={() => copy(detail.id)} aria-label="Copy request ID" title="Copy request ID">
                <span className="material-symbols-outlined" aria-hidden="true">{copied ? "check" : "content_copy"}</span>
              </button>
            </dd>
          </div>
        </dl>
      </section>

      <p className="kz-req-note">Prompts and answers are not stored, so they cannot be shown here.</p>
    </div>
  );
}

RequestDetail.propTypes = { detail: PropTypes.object.isRequired, providerName: PropTypes.string };
