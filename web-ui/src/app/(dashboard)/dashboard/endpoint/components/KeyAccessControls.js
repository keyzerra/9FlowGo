"use client";

import { useState } from "react";
import { createPortal } from "react-dom";
import PropTypes from "prop-types";
import { ModelSelectModal, SegmentedControl } from "@/shared/components";
import { updateSelection } from "./keyAccessDraft";
import EditorRow from "./EditorRow";
import styles from "./KeyEditor.module.css";

const SCOPES = [
  { value: "all", label: "All models" },
  { value: "selected", label: "Selected only" },
];

export function KeyAccessSummary({ access, onEdit }) {
  const count = access?.allow?.length || 0;
  const denied = access?.restricted && count === 0;
  return (
    <button
      type="button"
      className={`kz-key-fact ${denied ? "is-bad" : ""}`}
      onClick={onEdit}
      title={count ? access.allow.join(", ") : "Edit model access"}
    >
      <span className="material-symbols-outlined" aria-hidden="true">{denied ? "block" : "layers"}</span>
      <span>{!access?.restricted ? "All models" : denied ? "No models allowed" : `Selected only · ${count}`}</span>
    </button>
  );
}

// Draft only. Nothing changes on the server until the key editor is saved.
export default function KeyAccessControls({ access, onChange, pickerOpen, setPickerOpen }) {
  const [activeProviders, setActiveProviders] = useState([]);
  const [modelAliases, setModelAliases] = useState({});

  const openPicker = async () => {
    setPickerOpen(true);
    // Same sources the combo editor feeds the picker with.
    try {
      const [providersRes, aliasRes] = await Promise.all([fetch("/api/providers"), fetch("/api/models/alias")]);
      if (providersRes.ok) setActiveProviders((await providersRes.json()).connections || []);
      if (aliasRes.ok) setModelAliases((await aliasRes.json()).aliases || {});
    } catch (error) {
      console.log("Error loading picker data:", error);
    }
  };

  const select = (models, selected) => {
    onChange({ restricted: true, allow: updateSelection(access.allow, models, selected) });
  };

  return (
    <>
      <EditorRow
        data-testid="key-access"
        icon="layers"
        label="Model access"
        hint="Which combos and models it may use"
        control={
          <SegmentedControl
            size="sm"
            ariaLabel="Model access"
            options={SCOPES}
            value={access.restricted ? "selected" : "all"}
            onChange={(scope) => onChange({ ...access, restricted: scope === "selected" })}
            className={styles.segments}
          />
        }
      >
        {access.restricted && (
          <div className="flex flex-wrap items-center gap-2">
            {access.allow.length === 0 && (
              <p role="status" className="w-full text-xs text-warning">
                Nothing chosen yet. This key cannot make requests.
              </p>
            )}
            {access.allow.map((entry) => (
              <span key={entry} className="kz-pill is-static">
                <b data-i18n-skip="true">{entry}</b>
                <button type="button" onClick={() => select([{ value: entry }], false)} aria-label={`Remove ${entry}`}>
                  <span aria-hidden="true" className="material-symbols-outlined">close</span>
                </button>
              </span>
            ))}
            <button type="button" className="kz-pill is-add" onClick={openPicker}>
              <span aria-hidden="true" className="material-symbols-outlined">add</span>
              <b>Add combo or model</b>
            </button>
          </div>
        )}
      </EditorRow>
      {/* The picker must be outside the inert, scrollable parent dialog. */}
      {pickerOpen && createPortal(
        <ModelSelectModal
          isOpen
          onClose={() => setPickerOpen(false)}
          onSelect={(model) => select([model], true)}
          onDeselect={(model) => select([model], false)}
          onSelectBatch={(models) => select(models, true)}
          onDeselectBatch={(models) => select(models, false)}
          activeProviders={activeProviders}
          modelAliases={modelAliases}
          title="Allowed combos and models"
          addedModelValues={access.allow}
          closeOnSelect={false}
        />,
        document.body
      )}
    </>
  );
}

const accessShape = PropTypes.shape({
  restricted: PropTypes.bool.isRequired,
  allow: PropTypes.arrayOf(PropTypes.string).isRequired,
});
KeyAccessSummary.propTypes = { access: accessShape, onEdit: PropTypes.func.isRequired };
KeyAccessControls.propTypes = {
  access: accessShape.isRequired,
  onChange: PropTypes.func.isRequired,
  pickerOpen: PropTypes.bool.isRequired,
  setPickerOpen: PropTypes.func.isRequired,
};
