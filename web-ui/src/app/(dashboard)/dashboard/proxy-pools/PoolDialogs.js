"use client";

import { useMemo } from "react";
import PropTypes from "prop-types";
import { Button, Input, Modal, Toggle } from "@/shared/components";
import { readProxyList } from "@/shared/utils/proxyImport";

export function PoolFormDialog({ isOpen, editing, value, onChange, onSave, onClose, saving }) {
  const set = (patch) => onChange({ ...value, ...patch });
  const ready = value.name.trim() && value.proxyUrl.trim();
  return (
    <Modal
      isOpen={isOpen}
      title={editing ? "Edit Proxy Pool" : "Add Proxy Pool"}
      size="lg"
      onClose={onClose}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={saving}>Cancel</Button>
          <Button type="submit" form="proxy-pool-form" disabled={!ready} loading={saving}>
            {editing ? "Save changes" : "Add pool"}
          </Button>
        </>
      }
    >
      <form
        id="proxy-pool-form"
        className="kz-pool-form"
        onSubmit={(e) => { e.preventDefault(); if (ready && !saving) onSave(); }}
      >
        <Input label="Name" value={value.name} onChange={(e) => set({ name: e.target.value })} placeholder="Office Proxy" />
        <Input
          label="Proxy URL"
          value={value.proxyUrl}
          onChange={(e) => set({ proxyUrl: e.target.value })}
          placeholder="http://127.0.0.1:7897"
          hint="HTTP, HTTPS or SOCKS5. Add user:pass@ before the host if it needs a login."
          inputClassName="font-mono"
          autoCapitalize="off"
          spellCheck={false}
        />
        <Input
          label="No Proxy"
          value={value.noProxy}
          onChange={(e) => set({ noProxy: e.target.value })}
          placeholder="localhost,127.0.0.1,.internal"
          hint="Comma-separated hosts/domains to bypass proxy"
          inputClassName="font-mono"
          autoCapitalize="off"
          spellCheck={false}
        />
        <div className="kz-pool-options">
          <Option label="Active" hint="Inactive pools are ignored by runtime resolution." checked={value.isActive === true} disabled={saving} onChange={(isActive) => set({ isActive })} />
          <Option label="Strict Proxy" hint="Fail request if proxy is unreachable instead of falling back to direct." checked={value.strictProxy === true} disabled={saving} onChange={(strictProxy) => set({ strictProxy })} />
        </div>
      </form>
    </Modal>
  );
}

function Option({ label, hint, checked, onChange, disabled }) {
  return (
    <div>
      <div>
        <p>{label}</p>
        <small>{hint}</small>
      </div>
      <Toggle checked={checked} onChange={onChange} disabled={disabled} title={label} />
    </div>
  );
}

export function BatchImportDialog({ isOpen, text, onChange, pools, onImport, onClose, importing }) {
  const { fresh, invalid, duplicates } = useMemo(() => readProxyList(text, pools), [text, pools]);
  const typed = text.trim() !== "";
  return (
    <Modal
      isOpen={isOpen}
      title="Batch Import Proxies"
      size="xl"
      onClose={onClose}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={importing}>Cancel</Button>
          <Button onClick={() => onImport(fresh, duplicates)} disabled={!fresh.length || invalid.length > 0} loading={importing}>
            {fresh.length ? `Import ${fresh.length} ${fresh.length === 1 ? "proxy" : "proxies"}` : "Import"}
          </Button>
        </>
      }
    >
      <div className="kz-pool-form">
        <div>
          <label htmlFor="batch-proxy-text">Paste Proxy List (One per line)</label>
          <textarea
            id="batch-proxy-text"
            value={text}
            onChange={(e) => onChange(e.target.value)}
            disabled={importing}
            rows={9}
            spellCheck={false}
            autoCapitalize="off"
            aria-describedby="batch-proxy-result"
            placeholder={"http://user:pass@127.0.0.1:7897\n127.0.0.1:7897:user:pass"}
            className="kz-pool-paste lg-inset custom-scrollbar"
          />
        </div>
        <div id="batch-proxy-result" className="kz-pool-result" role="status">
          {!typed ? (
            <p>Each line is a full address (<code>protocol://user:pass@host:port</code>) or <code>host:port:user:pass</code>.</p>
          ) : (
            <>
              <p>
                <b>{fresh.length} new</b>
                {duplicates > 0 && <span>{duplicates} already added, skipped</span>}
                {invalid.length > 0 && <span className="is-bad">{invalid.length} to fix</span>}
              </p>
              {invalid.length > 0 && (
                <ul className="custom-scrollbar">
                  {invalid.map((e) => <li key={e.line}><b>Line {e.line}</b> {e.message}</li>)}
                </ul>
              )}
            </>
          )}
        </div>
      </div>
    </Modal>
  );
}

const dialogProps = { isOpen: PropTypes.bool.isRequired, onClose: PropTypes.func.isRequired };
PoolFormDialog.propTypes = {
  ...dialogProps, editing: PropTypes.bool, value: PropTypes.object.isRequired, onChange: PropTypes.func.isRequired,
  onSave: PropTypes.func.isRequired, saving: PropTypes.bool,
};
BatchImportDialog.propTypes = {
  ...dialogProps, text: PropTypes.string.isRequired, onChange: PropTypes.func.isRequired, pools: PropTypes.array.isRequired,
  onImport: PropTypes.func.isRequired, importing: PropTypes.bool,
};
Option.propTypes = {
  label: PropTypes.string.isRequired, hint: PropTypes.string, checked: PropTypes.bool, onChange: PropTypes.func.isRequired, disabled: PropTypes.bool,
};
