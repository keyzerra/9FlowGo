"use client";

import { useId } from "react";
import PropTypes from "prop-types";
import { cn } from "@/shared/utils/cn";

// A small number field with − and + beside it. onChange gets the text as typed,
// so a half-written value is not corrected under the cursor.
export default function Stepper({ label, value, onChange, min = 0, max = Infinity, step = 1, hint, error, disabled = false, className }) {
  const id = useId();
  const current = Number(value);
  const move = (by) => {
    const from = Number.isFinite(current) && value !== "" ? current : min;
    onChange(String(Math.min(max, Math.max(min, from + by))));
  };
  const note = error || hint;
  return (
    <div className={cn("kz-stepper", error && "is-bad", className)}>
      <label htmlFor={id}>{label}</label>
      <div className="lg-inset">
        <button type="button" tabIndex={-1} onClick={() => move(-step)} disabled={disabled || current <= min} aria-label={`Decrease ${label}`}>−</button>
        <input
          id={id}
          type="number"
          inputMode={step % 1 ? "decimal" : "numeric"}
          min={min}
          max={Number.isFinite(max) ? max : undefined}
          step={step}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          disabled={disabled}
          aria-invalid={error ? true : undefined}
          aria-describedby={note ? `${id}-note` : undefined}
        />
        <button type="button" tabIndex={-1} onClick={() => move(step)} disabled={disabled || current >= max} aria-label={`Increase ${label}`}>+</button>
      </div>
      {note && <p id={`${id}-note`} role={error ? "alert" : undefined}>{note}</p>}
    </div>
  );
}

Stepper.propTypes = {
  label: PropTypes.string.isRequired,
  value: PropTypes.oneOfType([PropTypes.string, PropTypes.number]).isRequired,
  onChange: PropTypes.func.isRequired,
  min: PropTypes.number,
  max: PropTypes.number,
  step: PropTypes.number,
  hint: PropTypes.string,
  error: PropTypes.string,
  disabled: PropTypes.bool,
  className: PropTypes.string,
};
