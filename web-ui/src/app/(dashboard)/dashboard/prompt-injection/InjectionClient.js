"use client";

import { useEffect, useState } from "react";
import PropTypes from "prop-types";
import { Button, ConfirmModal, Input, Modal, ModelSelectModal, SegmentedControl, Toggle } from "@/shared/components";
import { useCopyToClipboard } from "@/shared/hooks/useCopyToClipboard";
import { translate } from "@/i18n/runtime";
import { useNotificationStore } from "@/store/notificationStore";
import AbTest from "./AbTest";
import ModelButton from "./ModelButton";

const URL = "/api/injections";
const EMPTY = { id: "", scope: "model", name: "", model: "", prompt: "", enabled: true };
const SCOPES = [
  { value: "model", label: "One model" },
  { value: "global", label: "Every model" },
];

const toDraft = (item) => ({ ...item, scope: item.model ? "model" : "global" });
const toBody = ({ scope, name, model, prompt, enabled }) => ({ name, model: scope === "model" ? model : "", prompt, enabled });
const same = (a, b) => JSON.stringify(toBody(a)) === JSON.stringify(toBody(b));

async function call(method, path, body) {
  const res = await fetch(`${URL}${path}`, {
    method,
    cache: "no-store",
    ...(body ? { headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) } : {}),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error((data.error || `HTTP ${res.status}`).replace(/^[a-z ]+: /, ""));
  return data;
}

export default function InjectionClient() {
  const notify = useNotificationStore();
  const [items, setItems] = useState(null);
  const [draft, setDraft] = useState(EMPTY);
  const [visit, setVisit] = useState(0); // counts what was opened: the test starts empty for each
  const [picking, setPicking] = useState(false);
  const [listing, setListing] = useState(false); // the popup with every injection
  const [saving, setSaving] = useState(false);
  const [next, setNext] = useState(null); // where to go once unsaved changes are given up
  const [removing, setRemoving] = useState(null); // the injection about to be deleted
  const { copied, copy } = useCopyToClipboard();

  useEffect(() => {
    let open = true;
    call("GET", "").then(({ injections }) => {
      if (!open) return;
      setItems(injections);
      if (injections.length) setDraft(toDraft(injections[0]));
    }).catch((error) => {
      if (!open) return;
      setItems([]);
      notify.error(error.message);
    });
    return () => { open = false; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  if (!items) return null;

  const stored = items.find((item) => item.id === draft.id);
  const changed = !same(draft, stored ? toDraft(stored) : { ...EMPTY, scope: draft.scope });
  const perModel = draft.scope === "model";
  const complete = draft.name.trim() && draft.prompt.trim() && (!perModel || draft.model);
  const edit = (change) => setDraft((d) => ({ ...d, ...change }));

  const show = (target) => {
    setDraft(target);
    setVisit((n) => n + 1);
  };
  const open = (target) => {
    setListing(false);
    if (target.id && target.id === draft.id) return;
    if (changed) setNext(target);
    else show(target);
  };

  const run = async (work) => {
    setSaving(true);
    try {
      return await work();
    } catch (error) {
      notify.error(error.message);
      return null;
    } finally {
      setSaving(false);
    }
  };

  const save = (event) => {
    event.preventDefault();
    run(async () => {
      const data = await call(draft.id ? "PUT" : "POST", draft.id ? `/${draft.id}` : "", toBody(draft));
      setItems(data.injections);
      setDraft(toDraft(data.saved));
      notify.success("Saved");
    });
  };

  const remove = () => run(async () => {
    const { injections } = await call("DELETE", `/${removing.id}`);
    setItems(injections);
    // Deleting another one leaves the editor as it is.
    if (removing.id === draft.id) show(injections.length ? toDraft(injections[0]) : EMPTY);
    setRemoving(null);
    notify.success("Deleted");
  });

  // The switch counts at once and leaves other changes to the item unsaved.
  const toggle = (item, enabled) => run(async () => {
    const { injections } = await call("PUT", `/${item.id}`, { ...toBody(toDraft(item)), enabled });
    setItems(injections);
    if (item.id === draft.id) edit({ enabled });
  });

  const group = (title, list, empty) => (
    <section>
      <h3>{title}</h3>
      {list.length === 0 && <p>{empty}</p>}
      {list.map((item) => (
        <div key={item.id} className={`kz-inj-row ${item.enabled ? "" : "is-off"}`}>
          <button type="button" aria-pressed={item.id === draft.id} onClick={() => open(toDraft(item))} data-i18n-skip="true">
            <b>{item.name}</b>
            <small>{item.model || item.prompt}</small>
          </button>
          <span>
            <button type="button" className="kz-icon-btn" title="Delete" aria-label={`Delete ${item.name}`} disabled={saving} onClick={() => { setListing(false); setRemoving(item); }}>
              <span className="material-symbols-outlined" aria-hidden="true">delete</span>
            </button>
            <Toggle size="sm" checked={item.enabled} disabled={saving} onChange={(on) => toggle(item, on)} title={item.enabled ? "Turn off" : "Turn on"} />
          </span>
        </div>
      ))}
    </section>
  );

  return (
    <div className="kz-inj">
      <form className="lg-surface kz-panel" onSubmit={save}>
        <header className="kz-panel-head">
          <h2 className="kz-section-title">{draft.id ? "Edit injection" : "New injection"}</h2>
          <div className="kz-inj-tools">
            {items.length > 0 && (
              <Button size="sm" variant="secondary" icon="list" aria-haspopup="dialog" onClick={() => setListing(true)}>
                <span>Saved injections</span> <small>{items.length}</small>
              </Button>
            )}
            {draft.id && <Button size="sm" variant="secondary" icon="add" onClick={() => open(EMPTY)}>New</Button>}
          </div>
        </header>
        <div className="kz-inj-form">
          <div className={`kz-inj-fields ${perModel ? "" : "is-global"}`}>
            <div>
              <span className="kz-inj-label">Applies to</span>
              <SegmentedControl ariaLabel="Applies to" options={SCOPES} value={draft.scope} onChange={(scope) => edit({ scope })} />
            </div>
            {perModel && (
              <div>
                <span className="kz-inj-label">Base model</span>
                <ModelButton model={draft.model} onClick={() => setPicking(true)} />
              </div>
            )}
            <Input
              label={perModel ? "New model name" : "Name"}
              value={draft.name}
              maxLength={64}
              placeholder={perModel ? "my-reviewer" : "House rules"}
              onChange={(e) => edit({ name: perModel ? e.target.value.replace(/\s+/g, "-") : e.target.value })}
            />
          </div>
          <div>
            <label className="kz-inj-label" htmlFor="injection-prompt">Instructions</label>
            <textarea
              id="injection-prompt"
              className="lg-inset"
              rows={8}
              value={draft.prompt}
              placeholder="You review code. Name the bug first, then show the fix."
              onChange={(e) => edit({ prompt: e.target.value })}
            />
            <p>{perModel
              ? "Added to the system prompt when this name is used. The base model itself stays as it is."
              : "Added to the system prompt of every chat request, combos included."}</p>
          </div>
        </div>
        <footer className="kz-inj-foot">
          {stored?.model && (
            <button type="button" className="kz-inj-id" onClick={() => copy(stored.name)} title="Copy the model name">
              <code data-i18n-skip="true">{stored.name}</code>
              <span className="material-symbols-outlined" aria-hidden="true">{copied ? "check" : "content_copy"}</span>
            </button>
          )}
          <span className="ml-auto" />
          <Button size="sm" type="submit" loading={saving} disabled={!complete || !changed}>Save</Button>
        </footer>
      </form>

      <AbTest key={visit} id={draft.id} prompt={draft.prompt.trim()} baseModel={perModel ? draft.model : null} />

      <Modal isOpen={listing} title="Saved injections" onClose={() => setListing(false)}>
        <div className="kz-inj-list">
          {group("One model", items.filter((i) => i.model), "None yet. Each one becomes a model of its own.")}
          {group("Every model", items.filter((i) => !i.model), "None yet. These apply to every request.")}
        </div>
      </Modal>

      <ModelSelectModal
        isOpen={picking}
        title="Choose the base model"
        providersOnly
        selectedModel={draft.model}
        onClose={() => setPicking(false)}
        onSelect={(m) => { if (m?.value) edit({ model: m.value }); }}
      />
      <ConfirmModal
        isOpen={!!next}
        title="Leave without saving?"
        message="Your changes to this injection are not saved yet."
        confirmText="Discard changes"
        cancelText="Keep editing"
        variant="danger"
        onClose={() => setNext(null)}
        onConfirm={() => { show(next); setNext(null); }}
      />
      <ConfirmModal
        isOpen={!!removing}
        title={removing ? `${translate("Delete")} "${removing.name}"?` : ""}
        message={removing?.model
          ? "It disappears from the model picker. Apps and combos that use this name will stop working."
          : "Requests go out without these instructions from now on."}
        confirmText="Delete"
        variant="danger"
        loading={saving}
        onClose={() => setRemoving(null)}
        onConfirm={remove}
      />
    </div>
  );
}
