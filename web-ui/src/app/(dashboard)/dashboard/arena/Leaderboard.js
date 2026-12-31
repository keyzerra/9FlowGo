"use client";

import { useState } from "react";
import PropTypes from "prop-types";
import { Button, ConfirmModal } from "@/shared/components";
import ProviderIcon from "@/shared/components/ProviderIcon";
import { modelName, seconds } from "./modelName";

const RESULT = { a: "beat", b: "lost to", tie: "tied with", bad: "and" };

function Model({ id, icon = false, dim = false }) {
  const m = modelName(id);
  return (
    <span className={`kz-arena-model ${dim ? "is-dim" : ""}`}>
      {icon && (
        <ProviderIcon src={`/providers/${m.icon}.png`} alt="" size={28} className="size-7 shrink-0 rounded-md object-contain" fallbackText={m.provider.slice(0, 2).toUpperCase()} />
      )}
      <span><b title={id}>{m.name}</b><small>{m.provider}</small></span>
    </span>
  );
}

Model.propTypes = { id: PropTypes.string.isRequired, icon: PropTypes.bool, dim: PropTypes.bool };

export default function Leaderboard({ board, onDelete, onStart, onChallenge }) {
  const [clearing, setClearing] = useState(false);
  if (!board.total) {
    return (
      <section className="lg-surface kz-arena-panel kz-arena-none">
        <h2>No battles yet</h2>
        <p>Every vote moves the two models up or down. The ranking appears after your first battle.</p>
        <Button onClick={onStart}>Start a battle</Button>
      </section>
    );
  }
  return (
    <>
      <section className="lg-surface kz-arena-panel" aria-label="Leaderboard">
        <div className="overflow-x-auto">
          <table className="kz-arena-table">
            <thead>
              <tr>
                <th>#</th><th>Model</th><th>Rating</th><th>Won</th><th>Lost</th><th>Tied</th><th>Win rate</th><th>Avg. time</th><th><span className="sr-only">Battle</span></th>
              </tr>
            </thead>
            <tbody>
              {board.standings.map((s, i) => {
                const decided = s.wins + s.losses;
                const rate = decided ? Math.round((s.wins / decided) * 100) : null;
                return (
                  <tr key={s.model}>
                    <td>{i + 1}</td>
                    <td><Model id={s.model} icon /></td>
                    <td><strong>{s.rating}</strong></td>
                    <td>{s.wins}</td>
                    <td>{s.losses}</td>
                    <td>{s.ties}</td>
                    <td>
                      {rate === null ? "—" : <span className="kz-arena-rate"><i><i style={{ width: `${rate}%` }} /></i>{rate}%</span>}
                    </td>
                    <td>{seconds(s.avgMs)}</td>
                    <td>
                      <button type="button" className="kz-icon-btn" disabled={!onChallenge} onClick={() => onChallenge(s.model)} title="Battle with this model" aria-label="Battle with this model">
                        <span className="material-symbols-outlined" aria-hidden="true">swords</span>
                      </button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
        <p className="kz-arena-note">
          Models start at 1000. Beating a higher-rated model gains more. A rating means little before ten or so battles.
        </p>
      </section>

      <section className="lg-surface kz-arena-panel" aria-label="Recent battles">
        <div className="kz-arena-head">
          <h2>Recent battles</h2>
          <Button size="sm" variant="ghost" onClick={() => setClearing(true)}>Clear all</Button>
        </div>
        <ul className="kz-arena-history">
          {board.battles.map((b) => (
            <li key={b.id}>
              <Model id={b.modelA} icon dim={b.outcome === "b" || b.outcome === "bad"} />
              <span>{RESULT[b.outcome]}</span>
              <Model id={b.modelB} icon dim={b.outcome === "a" || b.outcome === "bad"} />
              <small>{b.outcome === "bad" ? "Both bad, " : ""}{new Date(b.at).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })}</small>
              <button type="button" className="kz-icon-btn is-danger" onClick={() => onDelete(b.id)} title="Remove this battle" aria-label="Remove this battle">
                <span className="material-symbols-outlined" aria-hidden="true">delete</span>
              </button>
            </li>
          ))}
        </ul>
        {board.total > board.battles.length && <p className="kz-arena-note">Showing the latest {board.battles.length} of {board.total}.</p>}
      </section>

      <ConfirmModal
        isOpen={clearing}
        onClose={() => setClearing(false)}
        onConfirm={() => { setClearing(false); onDelete(""); }}
        title="Clear all battles"
        message={`Delete all ${board.total} battles and reset every rating? This cannot be undone.`}
        confirmText="Clear all"
      />
    </>
  );
}

Leaderboard.propTypes = { board: PropTypes.object.isRequired, onDelete: PropTypes.func.isRequired, onStart: PropTypes.func.isRequired, onChallenge: PropTypes.func };
