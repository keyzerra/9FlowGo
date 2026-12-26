"use client";

import PropTypes from "prop-types";
import RollingNumber from "./RollingNumber";

/**
 * Counts per state in one box: a small tank each, as full as its share of the total.
 * items: { key, label, count, tone, tank }; tone is ok, warn, bad or quiet,
 * tank: false leaves the tank out. With onSelect the cells are buttons that filter.
 */
export default function WaterTanks({ items, total, ariaLabel, value, onSelect, className = "" }) {
  return (
    <div role="group" aria-label={ariaLabel} className={`kz-tanks ${className}`} style={{ "--digits": String(total).length }}>
      {items.map(({ key, label, count, tone = "quiet", tank = true }) => {
        // One out of many still shows as water.
        const level = count ? 0.25 + 0.6 * (count / Math.max(total, 1)) : 0;
        const Cell = onSelect ? "button" : "div";
        return (
          <Cell
            key={key}
            className={`kz-tanks-cell is-${tone} ${count ? "" : "is-empty"}`}
            {...(onSelect && { type: "button", "aria-pressed": value === key, disabled: !count, onClick: () => onSelect(key) })}
          >
            {tank && <span className="kz-tank" style={{ "--level": level }} aria-hidden="true"><i /></span>}
            <span className="kz-tanks-count"><RollingNumber text={String(count)} amount={count} /></span>
            <span className="kz-tanks-label">{label}</span>
          </Cell>
        );
      })}
    </div>
  );
}

WaterTanks.propTypes = {
  items: PropTypes.arrayOf(PropTypes.shape({
    key: PropTypes.string.isRequired,
    label: PropTypes.string.isRequired,
    count: PropTypes.number.isRequired,
    tone: PropTypes.oneOf(["ok", "warn", "bad", "quiet"]),
    tank: PropTypes.bool,
  })).isRequired,
  total: PropTypes.number.isRequired,
  ariaLabel: PropTypes.string.isRequired,
  value: PropTypes.string,
  onSelect: PropTypes.func,
  className: PropTypes.string,
};
