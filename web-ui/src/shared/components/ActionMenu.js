"use client";

import { useEffect, useRef, useState } from "react";
import PropTypes from "prop-types";
import { cn } from "@/shared/utils/cn";

// A button that opens a list of actions. `trigger` renders the button from the
// props it is given; `items` are { icon, label, hint, onSelect, danger, disabled }.
export default function ActionMenu({ label, items, trigger, className }) {
  const [open, setOpen] = useState(false);
  const boxRef = useRef(null);
  const listRef = useRef(null);

  useEffect(() => {
    if (!open) return;
    const entries = () => Array.from(listRef.current?.querySelectorAll('[role="menuitem"]:not(:disabled)') || []);
    const frame = requestAnimationFrame(() => entries()[0]?.focus({ preventScroll: true }));
    const outside = (e) => { if (!boxRef.current?.contains(e.target)) setOpen(false); };
    const keys = (e) => {
      const all = entries();
      const at = all.indexOf(document.activeElement);
      const go = { ArrowDown: at + 1, ArrowUp: at - 1 + all.length, Home: 0, End: all.length - 1 }[e.key];
      if (go !== undefined) {
        e.preventDefault();
        all[go % all.length]?.focus();
      } else if (e.key === "Escape") {
        e.preventDefault();
        setOpen(false);
        boxRef.current?.querySelector("button")?.focus();
      } else if (e.key === "Tab") {
        setOpen(false);
      }
    };
    document.addEventListener("mousedown", outside);
    document.addEventListener("keydown", keys);
    return () => {
      cancelAnimationFrame(frame);
      document.removeEventListener("mousedown", outside);
      document.removeEventListener("keydown", keys);
    };
  }, [open]);

  return (
    <div className="relative" ref={boxRef}>
      {trigger({ open, "aria-haspopup": "menu", "aria-expanded": open, onClick: () => setOpen((v) => !v) })}
      {open && (
        <div ref={listRef} role="menu" aria-label={label} className={cn("lg-menu kz-action-menu", className)}>
          {items.map((item) => (
            <button
              key={item.label}
              type="button"
              role="menuitem"
              disabled={item.disabled}
              className={item.danger ? "is-danger" : undefined}
              onClick={() => { setOpen(false); item.onSelect(); }}
            >
              <span className="material-symbols-outlined" aria-hidden="true">{item.icon}</span>
              <span>{item.label}</span>
              {item.hint && <small>{item.hint}</small>}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

ActionMenu.propTypes = {
  label: PropTypes.string.isRequired,
  items: PropTypes.array.isRequired,
  trigger: PropTypes.func.isRequired,
  className: PropTypes.string,
};
