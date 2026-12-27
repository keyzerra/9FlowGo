"use client";

import { useId } from "react";
import PropTypes from "prop-types";
import { Button, Select, Toggle } from "@/shared/components";
import { EMPTY } from "./request";

const EFFORTS = [
  { value: "auto", label: "The model's own" },
  { value: "low", label: "Low" },
  { value: "medium", label: "Medium" },
  { value: "high", label: "High" },
];

export default function SettingsPanel({ settings, onChange }) {
  const id = useId();
  const set = (key) => (value) => onChange({ ...settings, [key]: value });
  const changed = JSON.stringify(settings) !== JSON.stringify(EMPTY);
  return (
    <div className="kz-play-settings">
      <div>
        <label htmlFor={`${id}-system`}>System instructions</label>
        <textarea
          id={`${id}-system`}
          rows={5}
          value={settings.system}
          placeholder="How the model should behave, for example: answer in one short paragraph."
          onChange={(e) => set("system")(e.target.value)}
        />
      </div>
      <Range label="Temperature" hint="Low is predictable, high is varied" max={2} step={0.1} start={1} value={settings.temperature} onChange={set("temperature")} />
      <Range label="Top P" hint="Leaves out unlikely words" max={1} step={0.05} start={1} value={settings.topP} onChange={set("topP")} />
      <div>
        <label htmlFor={`${id}-max`}>Longest answer</label>
        <input
          id={`${id}-max`}
          type="number"
          min={1}
          step={1}
          inputMode="numeric"
          value={settings.maxTokens}
          placeholder="In tokens. Empty: no limit"
          onChange={(e) => set("maxTokens")(e.target.value.replace(/\D/g, ""))}
        />
      </div>
      <Select label="Thinking" options={EFFORTS} value={settings.effort || "auto"} onChange={(e) => set("effort")(e.target.value === "auto" ? "" : e.target.value)} />
      <Toggle size="sm" checked={settings.stream} onChange={set("stream")} label="Show the answer while it is written" />
      <Button size="sm" variant="secondary" disabled={!changed} onClick={() => onChange(EMPTY)}>Reset settings</Button>
      <p>Not every model accepts every setting: an answer fails with a message when one is refused. Thinking and images are left out for models not known to support them.</p>
    </div>
  );
}

SettingsPanel.propTypes = { settings: PropTypes.object.isRequired, onChange: PropTypes.func.isRequired };

function Range({ label, hint, max, step, start, value, onChange }) {
  const id = useId();
  return (
    <div className={value === null ? "is-unset" : ""}>
      <div className="kz-play-range">
        <label htmlFor={id}>{label}</label>
        {value === null ? <span>The model&apos;s own</span> : (
          <button type="button" onClick={() => onChange(null)} title="Back to the model's own" aria-label={`${label}: back to the model's own`}>
            <b>{value}</b>
            <span className="material-symbols-outlined" aria-hidden="true">close</span>
          </button>
        )}
      </div>
      <input
        id={id}
        type="range"
        min={0}
        max={max}
        step={step}
        value={value ?? start}
        aria-valuetext={value === null ? "The model's own" : String(value)}
        onChange={(e) => onChange(Number(e.target.value))}
      />
      <small>{hint}</small>
    </div>
  );
}

Range.propTypes = {
  label: PropTypes.string.isRequired, hint: PropTypes.string.isRequired, max: PropTypes.number.isRequired, step: PropTypes.number.isRequired,
  start: PropTypes.number.isRequired, value: PropTypes.number, onChange: PropTypes.func.isRequired,
};
