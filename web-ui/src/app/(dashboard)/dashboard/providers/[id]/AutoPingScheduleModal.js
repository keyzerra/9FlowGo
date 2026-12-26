"use client";

import { useState } from "react";
import PropTypes from "prop-types";
import { Button, Input, Modal } from "@/shared/components";
import Stepper from "@/shared/components/Stepper";
import {
  PING_SCHEDULE_DEFAULTS,
  getLocalTimezone,
  getScheduleSlotLabels,
  maxSlotsPerDay,
  parseAnchor,
} from "@/shared/services/quotaPingSchedule";

const MODE_OPTIONS = [
  { value: "off", label: "Off", hint: "A window starts with your first request." },
  { value: "reset", label: "On reset", hint: "Starts the next 5h window the moment the last one resets." },
  { value: "schedule", label: "Schedule", hint: "Starts windows at fixed times, to line them up with your workday." },
];

const DAY = 1440;

// Where each window sits on the 24h bar, in percent. One that runs past
// midnight continues from the left edge.
function windowSegments(anchor, windowHours, count) {
  const start = anchor.hour * 60 + anchor.minute;
  const length = windowHours * 60;
  return Array.from({ length: count }, (_, i) => (start + i * length) % DAY).flatMap((from, i) => {
    const end = from + length;
    const parts = end > DAY ? [[from, DAY], [0, end - DAY]] : [[from, end]];
    return parts.map(([a, b]) => ({ key: `${i}-${a}`, left: (a / DAY) * 100, width: ((b - a) / DAY) * 100 }));
  });
}

function toFormState(schedule, reactive) {
  return {
    mode: schedule?.enabled === true ? "schedule" : reactive === true ? "reset" : "off",
    anchor: schedule?.anchor || PING_SCHEDULE_DEFAULTS.anchor,
    timezone: getLocalTimezone(),
    windowHours: String(schedule?.windowHours ?? PING_SCHEDULE_DEFAULTS.windowHours),
    slotsPerDay: String(schedule?.slotsPerDay ?? PING_SCHEDULE_DEFAULTS.slotsPerDay),
  };
}

export default function AutoPingScheduleModal({ isOpen, onClose, onSave, connection, reactive = false, schedule = null }) {
  // Mounted only while the modal is open, so the initial state is always fresh.
  const [form, setForm] = useState(() => toFormState(schedule, reactive));

  const windowHours = Number(form.windowHours);
  const slotsPerDay = Number(form.slotsPerDay);
  const anchorValid = Boolean(parseAnchor(form.anchor));
  const windowValid = Number.isFinite(windowHours) && windowHours >= 0.5 && windowHours <= 24;
  const slotsMax = windowValid ? maxSlotsPerDay(windowHours) : 24;
  const slotsValid = Number.isInteger(slotsPerDay) && slotsPerDay >= 1 && slotsPerDay <= slotsMax;
  const canSaveSchedule = anchorValid && windowValid && slotsValid;
  const canSave = form.mode !== "schedule" || canSaveSchedule;

  const previewSlots = canSaveSchedule
    ? getScheduleSlotLabels({ enabled: true, ...form, windowHours, slotsPerDay })
    : [];

  // Last slot's window end — the moment coverage stops until the next anchor.
  const coverageEnd = previewSlots.length && windowValid
    ? (() => {
      const { hour, minute } = parseAnchor(form.anchor);
      const total = Math.round(hour * 60 + minute + slotsPerDay * windowHours * 60) % 1440;
      return `${String(Math.floor(total / 60)).padStart(2, "0")}:${String(total % 60).padStart(2, "0")}`;
    })()
    : "";

  const update = (patch) => setForm((prev) => ({ ...prev, ...patch }));

  const handleSave = () => {
    if (!canSave) return;
    onSave({
      reactive: form.mode === "reset",
      schedule: form.mode === "schedule"
        ? {
          enabled: true,
          anchor: form.anchor,
          timezone: form.timezone,
          windowHours,
          slotsPerDay,
        }
        : { enabled: false },
    });
    onClose();
  };

  return (
    <Modal
      isOpen={isOpen}
      onClose={onClose}
      title="Auto-ping settings"
      size="lg"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button onClick={handleSave} disabled={!canSave}>Save</Button>
        </>
      }
    >
      <div className="kz-ping">
        <p>
          A ping is one tiny request that starts the 5h quota window{connection?.name ? <> of <b>{connection.name}</b></> : null}.
        </p>

        <fieldset>
          <legend className="sr-only">Mode</legend>
          {MODE_OPTIONS.map((option) => (
            <label key={option.value}>
              <input type="radio" name="auto-ping-mode" value={option.value} checked={form.mode === option.value} onChange={() => update({ mode: option.value })} />
              <span>
                <b>{option.label}</b>
                <small>{option.hint}</small>
              </span>
            </label>
          ))}
        </fieldset>

        {form.mode === "schedule" && (
          <div className="kz-ping-plan">
            <div>
              <Input
                label="First ping"
                type="time"
                value={form.anchor}
                onChange={(e) => update({ anchor: e.target.value })}
                error={anchorValid ? "" : "Use HH:MM"}
              />
              <Stepper label="Window (hours)" min={0.5} max={24} step={0.5} value={form.windowHours} onChange={(v) => update({ windowHours: v })} error={windowValid ? "" : "0.5 – 24"} />
              <Stepper label="Pings per day" min={1} max={slotsMax} value={form.slotsPerDay} onChange={(v) => update({ slotsPerDay: v })} error={slotsValid ? "" : `1 – ${slotsMax}`} />
            </div>

            {previewSlots.length > 0 && (
              <figure>
                <div className="kz-ping-day" aria-hidden="true">
                  {windowSegments(parseAnchor(form.anchor), windowHours, slotsPerDay).map((w) => (
                    <i key={w.key} style={{ left: `${w.left}%`, width: `${w.width}%` }} />
                  ))}
                </div>
                <div className="kz-ping-hours" aria-hidden="true"><span>00</span><span>06</span><span>12</span><span>18</span><span>24</span></div>
                <figcaption>
                  Pings at <b>{previewSlots.join(", ")}</b>
                  <small>
                    {slotsPerDay * windowHours >= 24 ? "Covers the whole day" : `Covers ${previewSlots[0]} to ${coverageEnd}`}, {form.timezone} time.
                  </small>
                </figcaption>
              </figure>
            )}
          </div>
        )}
      </div>
    </Modal>
  );
}

AutoPingScheduleModal.propTypes = {
  isOpen: PropTypes.bool.isRequired,
  onClose: PropTypes.func.isRequired,
  onSave: PropTypes.func.isRequired,
  connection: PropTypes.object,
  reactive: PropTypes.bool,
  schedule: PropTypes.object,
};
