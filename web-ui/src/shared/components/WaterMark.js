import { useId } from "react";
import PropTypes from "prop-types";
import { K_PATHS } from "./KeyzerraMark";

// The K of the Keyzerra website's hero (components/Hero.tsx): its outline draws
// itself, water rises to fill it and drains to an idle level, the ball bounces.
// The motion is in globals.css under "Login mark".

// Wavy-topped water: period 70.5, wide enough to slide a full period.
const K_WAVE =
  "M0 0 Q17.625 -12 35.25 0 T70.5 0 T105.75 0 T141 0 T176.25 0 T211.5 0 T246.75 0 T282 0 T317.25 0 T352.5 0 T387.75 0 T423 0 T458.25 0 T493.5 0 T528.75 0 T564 0 V420 H0 Z";

// The website's header logo (components/Header.tsx): a taller wave that still
// reads at 32px, period 141.
const K_WAVE_SMALL =
  "M0 0 Q35.25 -48 70.5 0 T141 0 T211.5 0 T282 0 T352.5 0 T423 0 T493.5 0 T564 0 V420 H0 Z";

function Glyph({ className, clipPath, pathLength }) {
  return (
    <g className={className} clipPath={clipPath}>
      {K_PATHS.map((d, i) => (
        <path key={d} d={d} pathLength={pathLength} className={i === 1 ? "kz-water-dot" : undefined} style={{ "--k": i }} />
      ))}
    </g>
  );
}

Glyph.propTypes = {
  className: PropTypes.string.isRequired,
  clipPath: PropTypes.string,
  pathLength: PropTypes.number,
};

export default function WaterMark({ className = "", small = false }) {
  const id = useId();
  const wave = small ? K_WAVE_SMALL : K_WAVE;
  return (
    <svg viewBox="0 0 282 352" className={`kz-water ${small ? "kz-water-small" : ""} ${className}`} aria-hidden="true">
      <defs>
        <clipPath id={`${id}-back`}>
          <path className="kz-wave kz-wave-back" d={wave} />
        </clipPath>
        <clipPath id={`${id}-front`}>
          <path className="kz-wave kz-wave-front" d={wave} />
        </clipPath>
      </defs>
      <Glyph className="kz-water-ghost" />
      <Glyph className="kz-water-fill kz-water-fill-back" clipPath={`url(#${id}-back)`} />
      <Glyph className="kz-water-fill" clipPath={`url(#${id}-front)`} />
      {!small && <Glyph className="kz-water-hit" />}
      {!small && <Glyph className="kz-water-line" pathLength={1} />}
    </svg>
  );
}

WaterMark.propTypes = { className: PropTypes.string, small: PropTypes.bool };
