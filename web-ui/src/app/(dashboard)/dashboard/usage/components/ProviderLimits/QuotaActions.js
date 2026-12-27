"use client";

import { useEffect, useRef } from "react";
import PropTypes from "prop-types";

/**
 * What can be done with an account, shown in its card in place of the quotas, so
 * that nothing is covered. items: { icon, label, hint, onSelect, danger, disabled }.
 */
export default function QuotaActions({ label, items, onClose }) {
  const listRef = useRef(null);

  useEffect(() => {
    const card = listRef.current.closest("section");
    const entries = () => Array.from(listRef.current?.querySelectorAll("button:not(:disabled)") || []);
    entries()[0]?.focus({ preventScroll: true });
    const outside = (e) => { if (!card.contains(e.target)) onClose(); };
    const keys = (e) => {
      if (e.key === "Escape") {
        e.preventDefault();
        card.querySelector('[aria-haspopup="menu"]')?.focus();
        onClose();
        return;
      }
      const step = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[e.key];
      const all = entries();
      const at = all.indexOf(document.activeElement);
      if (!step || at < 0) return;
      e.preventDefault();
      all[(at + step + all.length) % all.length]?.focus();
    };
    document.addEventListener("mousedown", outside);
    document.addEventListener("keydown", keys);
    return () => {
      document.removeEventListener("mousedown", outside);
      document.removeEventListener("keydown", keys);
    };
  }, [onClose]);

  return (
    <div ref={listRef} role="menu" aria-label={label} className="kz-quota-actions">
      {items.map((item) => (
        <button key={item.label} type="button" role="menuitem" disabled={item.disabled} className={item.danger ? "is-danger" : undefined} onClick={() => { onClose(); item.onSelect(); }}>
          <span className="material-symbols-outlined" aria-hidden="true">{item.icon}</span>
          <span>
            <b>{item.label}</b>
            {item.hint && <small>{item.hint}</small>}
          </span>
        </button>
      ))}
    </div>
  );
}

QuotaActions.propTypes = { label: PropTypes.string.isRequired, items: PropTypes.array.isRequired, onClose: PropTypes.func.isRequired };
