"use client";

import { useId, useState } from "react";
import PropTypes from "prop-types";
import { Button, Input, Modal, SegmentedControl } from "@/shared/components";
import ProviderImageField from "@/shared/components/ProviderImageField";
import { getProviderIconSrc } from "@/shared/utils/providerIcon";

const VARIANTS = {
  openai: {
    type: "openai-compatible",
    baseUrlPlaceholder: "https://api.openai.com/v1",
    namePlaceholder: "OpenAI Compatible (Prod)",
    prefixPlaceholder: "oc-prod",
    modelIdPlaceholder: "e.g. gpt-4, claude-3-opus",
    hasApiType: true,
  },
  anthropic: {
    type: "anthropic-compatible",
    baseUrlPlaceholder: "https://api.anthropic.com/v1",
    namePlaceholder: "Anthropic Compatible (Prod)",
    prefixPlaceholder: "ac-prod",
    modelIdPlaceholder: "e.g. claude-3-opus",
    hasApiType: false,
  },
};

const API_TYPE_OPTIONS = [
  { value: "chat", label: "Chat Completions" },
  { value: "responses", label: "Responses API" },
];

// The address requests are sent to, as the server builds it from the base URL.
function endpointOf(baseUrl, variant, apiType) {
  const base = baseUrl.trim().replace(/\/+$/, "");
  let path = "/messages";
  if (variant === "openai") path = apiType === "responses" ? "/responses" : "/chat/completions";
  return base.endsWith(path) ? base : base + path;
}

/**
 * Add/edit form of an OpenAI or Anthropic compatible provider. It stays mounted
 * while closed, so closing it by accident keeps what was typed. onSubmit gets
 * the fields and resolves to an error message, or nothing when it worked.
 */
export default function CompatibleNodeModal({ variant, title, node, isOpen, onClose, onSubmit, submitLabel, busyLabel }) {
  const config = VARIANTS[variant];
  const formId = useId();
  const initial = () => ({
    name: node?.name || "",
    prefix: node?.prefix || "",
    apiType: node?.apiType || "chat",
    baseUrl: node?.baseUrl || "",
    image: undefined, // unchanged
  });
  const [form, setForm] = useState(initial);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [checkKey, setCheckKey] = useState("");
  const [checkModelId, setCheckModelId] = useState("");
  const [checking, setChecking] = useState(false);
  const [result, setResult] = useState(null);

  const set = (field) => (e) => {
    const { value } = e.target;
    setForm((prev) => ({ ...prev, [field]: value }));
    setError("");
    if (field === "baseUrl") setResult(null);
  };

  const ready = form.name.trim() && form.prefix.trim() && form.baseUrl.trim();
  const canCheck = checkKey && form.baseUrl.trim() && !checking;

  const submit = async (e) => {
    e.preventDefault();
    if (!ready || busy) return;
    setBusy(true);
    setError("");
    try {
      const { apiType, ...fields } = form;
      const failed = await onSubmit({ ...fields, ...(config.hasApiType ? { apiType } : {}), type: config.type });
      if (failed) {
        setError(failed);
      } else {
        if (!node) setForm(initial());
        setCheckKey("");
        setCheckModelId("");
        setResult(null);
      }
    } catch {
      setError("Network error");
    } finally {
      setBusy(false);
    }
  };

  const check = async () => {
    setChecking(true);
    setResult(null);
    try {
      const res = await fetch("/api/provider-nodes/validate", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          baseUrl: form.baseUrl,
          apiKey: checkKey,
          type: config.type,
          modelId: checkModelId.trim() || undefined,
        }),
      });
      setResult(await res.json());
    } catch {
      setResult({ valid: false, error: "Network error" });
    } finally {
      setChecking(false);
    }
  };

  // Enter in the test fields runs the test instead of saving.
  const checkOnEnter = (e) => {
    if (e.key !== "Enter") return;
    e.preventDefault();
    if (canCheck) check();
  };

  return (
    <Modal
      isOpen={isOpen}
      title={title}
      onClose={onClose}
      size="lg"
      footer={
        <>
          <Button onClick={onClose} variant="ghost">Cancel</Button>
          <Button type="submit" form={formId} disabled={!ready || busy}>{busy ? busyLabel : submitLabel}</Button>
        </>
      }
    >
      <form id={formId} onSubmit={submit} noValidate className="kz-node-form">
        <ProviderImageField
          value={form.image}
          current={node?.hasImage ? getProviderIconSrc(node.id) : ""}
          onChange={(image) => setForm((prev) => ({ ...prev, image }))}
        />
        <div className="kz-node-pair">
          <Input label="Name" required value={form.name} onChange={set("name")} placeholder={config.namePlaceholder} autoComplete="off" />
          <Input label="Prefix" required value={form.prefix} onChange={set("prefix")} placeholder={config.prefixPlaceholder} autoComplete="off" spellCheck={false} />
          <p className="kz-node-note">
            <span>Call its models as</span>
            <code data-i18n-skip="true">{form.prefix.trim() || config.prefixPlaceholder}/model-id</code>
          </p>
        </div>

        {config.hasApiType && (
          <div className="flex flex-col gap-1.5">
            <span className="text-sm font-medium text-text-main">API Type</span>
            <SegmentedControl
              options={API_TYPE_OPTIONS}
              value={form.apiType}
              onChange={(value) => set("apiType")({ target: { value } })}
              ariaLabel="API Type"
              className="w-full"
            />
          </div>
        )}

        <div className="flex flex-col gap-1.5">
          <Input label="Base URL" required value={form.baseUrl} onChange={set("baseUrl")} placeholder={config.baseUrlPlaceholder} inputMode="url" autoComplete="off" spellCheck={false} />
          <p className="kz-node-note">
            <span>Requests go to</span>
            <code data-i18n-skip="true">{endpointOf(form.baseUrl.trim() || config.baseUrlPlaceholder, variant, form.apiType)}</code>
          </p>
        </div>

        <section className="kz-node-test" aria-label="Test connection">
          <header>
            <h3>Test connection</h3>
            <span>Optional, the key is not saved</span>
          </header>
          <div className="kz-node-pair" onKeyDown={checkOnEnter}>
            <Input label="API Key" type="password" value={checkKey} onChange={(e) => { setCheckKey(e.target.value); setResult(null); }} autoComplete="new-password" />
            <Input label="Model ID (optional)" value={checkModelId} onChange={(e) => { setCheckModelId(e.target.value); setResult(null); }} placeholder={config.modelIdPlaceholder} autoComplete="off" spellCheck={false} />
          </div>
          <div className="kz-node-check">
            <Button onClick={check} disabled={!canCheck} variant="secondary" size="sm">
              {checking ? "Checking..." : "Check"}
            </Button>
            <div role="status" className="min-w-0">
              {!result && <p>Add a model ID if the provider has no /models endpoint.</p>}
              {result?.valid && (
                <p className="is-ok">
                  <span className="material-symbols-outlined" aria-hidden="true">check_circle</span>
                  <span>Valid</span>
                  {result.method === "chat" && <span>(via inference test)</span>}
                </p>
              )}
              {result && !result.valid && (
                <p className="is-bad">
                  <span className="material-symbols-outlined" aria-hidden="true">error</span>
                  <span>{result.error || "Invalid"}</span>
                </p>
              )}
            </div>
          </div>
        </section>

        {error && (
          <p className="kz-node-error" role="alert">
            <span className="material-symbols-outlined" aria-hidden="true">error</span>
            <span>{error}</span>
          </p>
        )}
      </form>
    </Modal>
  );
}

CompatibleNodeModal.propTypes = {
  variant: PropTypes.oneOf(["openai", "anthropic"]).isRequired,
  title: PropTypes.string.isRequired,
  node: PropTypes.shape({
    id: PropTypes.string,
    name: PropTypes.string,
    prefix: PropTypes.string,
    apiType: PropTypes.string,
    baseUrl: PropTypes.string,
    hasImage: PropTypes.bool,
  }),
  isOpen: PropTypes.bool.isRequired,
  onClose: PropTypes.func.isRequired,
  onSubmit: PropTypes.func.isRequired,
  submitLabel: PropTypes.string.isRequired,
  busyLabel: PropTypes.string.isRequired,
};
