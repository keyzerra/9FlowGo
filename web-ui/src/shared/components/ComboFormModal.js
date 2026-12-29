"use client";

import { useState, useEffect } from "react";
import Modal from "./Modal";
import Input from "./Input";
import Button from "./Button";
import ModelSelectModal from "./ModelSelectModal";
import SegmentedControl from "./SegmentedControl";
import { translate } from "@/i18n/runtime";

const VALID_NAME_REGEX = /^[a-zA-Z0-9_.\-]+$/;

// Inline editable model item
function ModelItem({ index, model, isFirst, isLast, onEdit, onMoveUp, onMoveDown, onRemove }) {
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState(model);
  const commit = () => {
    const trimmed = draft.trim();
    if (trimmed && trimmed !== model) onEdit(trimmed);
    else setDraft(model);
    setEditing(false);
  };
  const handleKeyDown = (e) => {
    if (e.key === "Enter") commit();
    if (e.key === "Escape") { setDraft(model); setEditing(false); }
  };
  return (
    <div className="group flex min-w-0 items-center gap-1.5 rounded-md bg-black/[0.02] px-2 py-1 transition-colors hover:bg-black/[0.04] dark:bg-white/[0.02] dark:hover:bg-white/[0.04]">
      <span className="text-[10px] font-medium text-text-muted w-3 text-center shrink-0">{index + 1}</span>
      {editing ? (
        <input autoFocus value={draft} onChange={(e) => setDraft(e.target.value)} onBlur={commit} onKeyDown={handleKeyDown}
          className="min-w-0 flex-1 rounded border border-brand-500/40 bg-white px-1.5 py-0.5 font-mono text-xs text-text-main outline-none dark:bg-black/20" />
      ) : (
        <div className="min-w-0 flex-1 cursor-text truncate rounded px-1.5 py-0.5 font-mono text-xs text-text-main hover:bg-black/5 dark:hover:bg-white/5"
          onClick={() => setEditing(true)} title="Click to edit">{model}</div>
      )}
      <div className="flex shrink-0 items-center gap-0.5">
        <button onClick={onMoveUp} disabled={isFirst}
          className={`p-0.5 rounded ${isFirst ? "text-text-muted/20 cursor-not-allowed" : "text-text-muted hover:text-primary hover:bg-black/5 dark:hover:bg-white/5"}`} title="Move up">
          <span className="material-symbols-outlined text-[12px]">arrow_upward</span>
        </button>
        <button onClick={onMoveDown} disabled={isLast}
          className={`p-0.5 rounded ${isLast ? "text-text-muted/20 cursor-not-allowed" : "text-text-muted hover:text-primary hover:bg-black/5 dark:hover:bg-white/5"}`} title="Move down">
          <span className="material-symbols-outlined text-[12px]">arrow_downward</span>
        </button>
      </div>
      <button onClick={onRemove} className="p-0.5 hover:bg-red-500/10 rounded text-text-muted hover:text-red-500 transition-all" title="Remove">
        <span className="material-symbols-outlined text-[12px]">close</span>
      </button>
    </div>
  );
}

// The combos there are already. Those whose name fits can be ticked; the others
// can be copied under a name that does.
function ExistingCombos({ combos, prefix, added, onToggle, onCopy }) {
  const names = new Set(combos.map((c) => c.name));
  const fits = combos.filter((c) => c.name.startsWith(prefix));
  const others = combos.filter((c) => !c.name.startsWith(prefix) && !names.has(prefix + c.name));
  const about = (c) => (
    <span className="min-w-0 flex-1">
      <span translate="no" className="block truncate text-sm font-medium text-text-main">{c.name}</span>
      <span translate="no" className="block truncate font-mono text-xs text-text-muted">{(c.models || []).join(", ")}</span>
    </span>
  );
  return (
    <div className="custom-scrollbar flex max-h-[50vh] flex-col gap-4 overflow-y-auto">
      {fits.length > 0 && (
        <div className="kz-options">
          {fits.map((c) => (
            <label key={c.name} className="kz-option cursor-pointer">
              <input type="checkbox" checked={added.includes(c.name)} onChange={() => onToggle(c.name)} />
              {about(c)}
            </label>
          ))}
        </div>
      )}
      {others.length > 0 && (
        <section className="flex flex-col gap-2">
          <h3 className="text-[0.8125rem] font-medium">These need another name</h3>
          <p className="text-xs text-text-muted"><span>Claude Desktop only accepts names that begin with</span> <span translate="no" className="font-mono">{prefix}</span></p>
          <div className="kz-options">
            {others.map((c) => (
              <div key={c.name} className="kz-option">
                {about(c)}
                <Button variant="secondary" size="sm" onClick={() => onCopy(c)}>Make a copy</Button>
              </div>
            ))}
          </div>
        </section>
      )}
    </div>
  );
}

// Reusable Combo create/edit modal. forcePrefix auto-prepends to name.
// With onToggle it also offers the combos there are; added are those in use.
// onSave may return an error to show.
export default function ComboFormModal({ isOpen, combo, onClose, onSave, activeProviders, kindFilter = null, forcePrefix = "", title, added = [], onToggle }) {
  // Strip prefix when editing existing combo so user only edits suffix
  const initialName = combo?.name
    ? (forcePrefix && combo.name.startsWith(forcePrefix) ? combo.name.slice(forcePrefix.length) : combo.name)
    : "";
  const [name, setName] = useState(initialName);
  const [models, setModels] = useState(combo?.models || []);
  const [showModelSelect, setShowModelSelect] = useState(false);
  const [saving, setSaving] = useState(false);
  const [nameError, setNameError] = useState("");
  const [modelAliases, setModelAliases] = useState({});
  const [saveError, setSaveError] = useState("");
  const [combos, setCombos] = useState(onToggle ? null : []); // null while loading
  const [tab, setTab] = useState("existing");
  const picks = !!onToggle;
  const picking = picks && tab === "existing" && combos?.length !== 0;

  useEffect(() => {
    if (!isOpen || !picks) return undefined;
    let mounted = true;
    fetch("/api/combos")
      .then((r) => (r.ok ? r.json() : null))
      .then((d) => { if (mounted) setCombos((d?.combos || []).filter((c) => !c.kind || c.kind === "llm")); })
      .catch(() => { if (mounted) setCombos([]); });
    return () => { mounted = false; };
  }, [isOpen, picks]);

  const copyCombo = (c) => {
    setName(c.name);
    setModels(c.models || []);
    setNameError("");
    setTab("new");
  };

  useEffect(() => {
    if (!isOpen) return;
    fetch("/api/models/alias").then((r) => r.ok ? r.json() : null).then((d) => d && setModelAliases(d.aliases || {})).catch(() => {});
  }, [isOpen]);

  const validateName = (value) => {
    if (!value.trim()) { setNameError("Name is required"); return false; }
    const full = forcePrefix + value;
    if (!VALID_NAME_REGEX.test(full)) { setNameError("Only letters, numbers, -, _ and . allowed"); return false; }
    setNameError("");
    return true;
  };

  const handleNameChange = (e) => {
    let value = e.target.value;
    // If user types prefix manually, strip it (we always prepend)
    if (forcePrefix && value.startsWith(forcePrefix)) value = value.slice(forcePrefix.length);
    setName(value);
    if (value) validateName(value); else setNameError("");
  };

  const handleAddModel = (model) => {
    if (!models.includes(model.value)) setModels([...models, model.value]);
  };
  const handleDeselectModel = (model) => {
    setModels(models.filter((m) => m !== model.value));
  };
  const handleRemoveModel = (i) => setModels(models.filter((_, idx) => idx !== i));
  const handleMoveUp = (i) => {
    if (i === 0) return;
    const a = [...models]; [a[i - 1], a[i]] = [a[i], a[i - 1]]; setModels(a);
  };
  const handleMoveDown = (i) => {
    if (i === models.length - 1) return;
    const a = [...models]; [a[i], a[i + 1]] = [a[i + 1], a[i]]; setModels(a);
  };

  const handleSave = async () => {
    if (!validateName(name)) return;
    setSaving(true);
    setSaveError("");
    const error = await onSave({ name: forcePrefix + name.trim(), models });
    setSaveError(typeof error === "string" ? error : "");
    setSaving(false);
  };

  const isEdit = !!combo;

  return (
    <>
      <Modal isOpen={isOpen} onClose={onClose} title={title || (isEdit ? "Edit Combo" : "Create Combo")}>
        {combos?.length > 0 && (
          <SegmentedControl
            className="mb-4"
            ariaLabel="Combo"
            options={[{ value: "existing", label: "Choose one" }, { value: "new", label: "Create new" }]}
            value={tab}
            onChange={setTab}
          />
        )}
        {picking ? (
          <div className="flex flex-col gap-4">
            {combos === null
              ? <p className="text-sm text-text-muted" role="status">Loading...</p>
              : <ExistingCombos combos={combos} prefix={forcePrefix} added={added} onToggle={onToggle} onCopy={copyCombo} />}
            <Button onClick={onClose} variant="primary" fullWidth>Done</Button>
          </div>
        ) : (
        <div className="flex flex-col gap-4">
          <div>
            {forcePrefix ? (
              <>
                <label htmlFor="combo-name" className="mb-1.5 block text-sm font-medium">Combo Name</label>
                <div className="flex h-10 items-center rounded-[14px] px-3 lg-inset focus-within:ring-2 focus-within:ring-brand-500/25">
                  <span translate="no" className="font-mono text-sm text-text-muted">{forcePrefix}</span>
                  <input id="combo-name" value={name} onChange={handleNameChange} placeholder="my-combo" autoComplete="off" spellCheck={false}
                    className="kz-bare h-full min-w-0 flex-1 font-mono text-sm text-text-main" />
                </div>
                {nameError && <p className="mt-1 text-xs text-red-500">{nameError}</p>}
              </>
            ) : (
              <Input label="Combo Name" value={name} onChange={handleNameChange} placeholder="my-combo" error={nameError} />
            )}
            <p className="mt-1 text-xs text-text-muted">
              {forcePrefix ? `${translate("Auto-prefixed with")} "${forcePrefix}". ` : ""}{translate("Only letters, numbers, -, _ and . allowed")}
            </p>
          </div>

          <div>
            <label className="text-sm font-medium mb-1.5 block">Models</label>
            {models.length === 0 ? (
              <div className="text-center py-4 border border-dashed border-border dark:border-white/10 rounded-lg bg-black/[0.01] dark:bg-white/[0.01]">
                <span className="material-symbols-outlined text-text-muted text-xl mb-1">layers</span>
                <p className="text-xs text-text-muted">No models added yet</p>
              </div>
            ) : (
              <div className="flex max-h-[55vh] min-w-0 flex-col gap-1 overflow-y-auto sm:max-h-[350px]">
                {models.map((model, index) => (
                  <ModelItem key={index} index={index} model={model}
                    isFirst={index === 0} isLast={index === models.length - 1}
                    onEdit={(v) => { const a = [...models]; a[index] = v; setModels(a); }}
                    onMoveUp={() => handleMoveUp(index)}
                    onMoveDown={() => handleMoveDown(index)}
                    onRemove={() => handleRemoveModel(index)} />
                ))}
              </div>
            )}
            <button onClick={() => setShowModelSelect(true)}
              className="w-full mt-2 py-2 border border-dashed border-border dark:border-white/10 rounded-lg text-xs text-primary font-medium hover:text-primary hover:border-brand-500/50 transition-colors flex items-center justify-center gap-1">
              <span className="material-symbols-outlined text-[16px]">add</span>
              Add Model
            </button>
          </div>

          {saveError && <p role="alert" className="text-sm text-red-500 [overflow-wrap:anywhere]">{saveError}</p>}
          <div className="flex gap-2">
            <Button onClick={onClose} variant="ghost" fullWidth>Cancel</Button>
            <Button onClick={handleSave} fullWidth disabled={!name.trim() || !!nameError || saving}>
              {saving ? "Saving..." : isEdit ? "Save" : "Create"}
            </Button>
          </div>
        </div>
        )}
      </Modal>

      {showModelSelect && (
        <ModelSelectModal isOpen={showModelSelect} onClose={() => setShowModelSelect(false)}
          onSelect={handleAddModel} onDeselect={handleDeselectModel}
          onSelectBatch={(items) => {
            const vals = items.map((m) => m?.value || m?.name || m).filter(Boolean);
            setModels((prev) => [...new Set([...prev, ...vals])]);
          }}
          onDeselectBatch={(items) => {
            const vals = new Set(items.map((m) => m?.value || m?.name || m).filter(Boolean));
            setModels((prev) => prev.filter((m) => !vals.has(m)));
          }}
          activeProviders={activeProviders} modelAliases={modelAliases}
          title="Add Model to Combo" kindFilter={kindFilter}
          addedModelValues={models} closeOnSelect={false} />
      )}
    </>
  );
}
