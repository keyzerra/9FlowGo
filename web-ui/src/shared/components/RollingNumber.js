"use client";

import { useState } from "react";
import PropTypes from "prop-types";

// The digits passed on the way from one to the other, as on a water meter.
function reel(from, to, up) {
  const strip = [from];
  for (let d = from; d !== to; ) {
    d = (d + (up ? 1 : 9)) % 10;
    strip.push(d);
  }
  return strip;
}

function Digit({ value, up, place }) {
  const [state, setState] = useState({ value, strip: [value], up, run: 0 });
  if (state.value !== value) setState({ value, strip: reel(state.value, value, up), up, run: state.run + 1 });

  const { strip, run } = state;
  const steps = strip.length - 1;
  return (
    <span className="kz-digit">
      {/* holds the place, and is what shows without motion */}
      <span className={steps ? "kz-digit-rest" : undefined}>{value}</span>
      {steps > 0 && (
        <span
          key={run}
          className={`kz-digit-reel ${state.up ? "" : "is-down"}`}
          style={{ "--steps": steps, "--place": place }}
        >
          {(state.up ? strip : [...strip].reverse()).map((d, i) => <span key={i}>{d}</span>)}
        </span>
      )}
    </span>
  );
}

Digit.propTypes = { value: PropTypes.number.isRequired, up: PropTypes.bool, place: PropTypes.number };

/**
 * A formatted number whose digits roll to their new value when it changes.
 * amount is the plain number behind the text: it decides the direction.
 */
export default function RollingNumber({ text, amount }) {
  const [last, setLast] = useState({ amount, up: true });
  if (last.amount !== amount) setLast({ amount, up: amount > last.amount });

  const chars = [...text];
  return (
    <span className="kz-rolling">
      <span className="sr-only">{text}</span>
      <span aria-hidden="true">
        {chars.map((char, i) => {
          // Counted from the right, so a digit keeps its place as the number grows.
          const place = chars.length - 1 - i;
          return /\d/.test(char)
            ? <Digit key={`d${place}`} value={Number(char)} up={last.up} place={place} />
            : <span key={`c${place}`}>{char}</span>;
        })}
      </span>
    </span>
  );
}

RollingNumber.propTypes = { text: PropTypes.string.isRequired, amount: PropTypes.number.isRequired };
