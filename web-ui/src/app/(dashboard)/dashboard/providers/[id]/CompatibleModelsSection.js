"use client";

import { useState } from "react";
import PropTypes from "prop-types";
import { Button } from "@/shared/components";
import { getProviderCustomModelRows } from "@/shared/utils/providerCustomModels";
import { translate } from "@/i18n/runtime";

function CompatibleModelRow({ modelId, fullModel, copied, onCopy, onDeleteAlias, onTest, testResult, isTesting, picked, onPick }) {
  const testStatus = testResult ? (testResult.ok ? "ok" : "error") : null;
  const borderColor = testStatus === "ok"
    ? "border-green-500/40"
    : testStatus === "error"
    ? "border-red-500/40"
    : "border-border";

  const iconColor = testStatus === "ok"
    ? "#22c55e"
    : testStatus === "error"
    ? "#ef4444"
    : undefined;

  const picking = picked !== undefined;
  const Box = picking ? "label" : "div";

  return (
    <Box className={`kz-model-line flex items-center gap-3 p-3 rounded-lg border ${borderColor} hover:bg-sidebar/50 ${picking ? "is-picking" : ""} ${picked ? "is-picked" : ""}`}>
      {picking ? (
        <input type="checkbox" checked={picked} onChange={onPick} aria-label={fullModel} />
      ) : (
        <span
          className="material-symbols-outlined text-base text-text-muted"
          style={iconColor ? { color: iconColor } : undefined}
        >
          {testStatus === "ok" ? "check_circle" : testStatus === "error" ? "cancel" : "smart_toy"}
        </span>
      )}
      <div className="flex-1 min-w-0">
        <p className="text-sm font-medium truncate">{modelId}</p>
        <div className="flex items-center gap-1 mt-1">
          <code className="text-xs text-text-muted font-mono bg-sidebar px-1.5 py-0.5 rounded">{fullModel}</code>
          <div className={`relative group/btn ${picking ? "invisible" : ""}`}>
            <button
              onClick={() => onCopy(fullModel, `model-${modelId}`)}
              className="p-0.5 hover:bg-sidebar rounded text-text-muted hover:text-primary"
            >
              <span className="material-symbols-outlined text-sm">
                {copied === `model-${modelId}` ? "check" : "content_copy"}
              </span>
            </button>
            <span className="pointer-events-none absolute top-5 left-1/2 -translate-x-1/2 text-[10px] text-text-muted whitespace-nowrap opacity-0 group-hover/btn:opacity-100 transition-opacity">
              {copied === `model-${modelId}` ? "Copied!" : "Copy"}
            </span>
          </div>
          {onTest && (
            <div className={`relative group/btn ${picking ? "invisible" : ""}`}>
              <button
                onClick={onTest}
                disabled={isTesting}
                className="p-0.5 hover:bg-sidebar rounded text-text-muted hover:text-primary transition-colors"
              >
                <span className="material-symbols-outlined text-sm" style={isTesting ? { animation: "spin 1s linear infinite" } : undefined}>
                  {isTesting ? "progress_activity" : "science"}
                </span>
              </button>
              <span className="pointer-events-none absolute top-5 left-1/2 -translate-x-1/2 text-[10px] text-text-muted whitespace-nowrap opacity-0 group-hover/btn:opacity-100 transition-opacity">
                {isTesting ? "Testing..." : "Test"}
              </span>
            </div>
          )}
        </div>
        {testStatus === "error" && !isTesting && (
          <p role="status" className="mt-1 break-words text-xs text-red-500">{testResult.error}</p>
        )}
      </div>
      <button
        onClick={onDeleteAlias}
        className={`p-1 hover:bg-red-50 rounded text-red-500 ${picking ? "invisible" : ""}`}
        title="Remove model"
      >
        <span className="material-symbols-outlined text-sm">delete</span>
      </button>
    </Box>
  );
}

export default function CompatibleModelsSection({ providerStorageAlias, providerDisplayAlias, modelAliases, customModels, copied, onCopy, onDeleteAlias, onAddCustomModel, onDeleteCustomModel, connections, isAnthropic, picked, onPick }) {
  const [newModel, setNewModel] = useState("");
  const [adding, setAdding] = useState(false);
  const [importing, setImporting] = useState(false);
  const [note, setNote] = useState(null); // what came of the last try: { bad, text }
  const [testingModelId, setTestingModelId] = useState(null);
  const [modelTestResults, setModelTestResults] = useState({});

  const handleTestModel = async (modelId) => {
    if (testingModelId) return;
    setTestingModelId(modelId);
    try {
      const res = await fetch("/api/models/test", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ model: `${providerStorageAlias}/${modelId}` }),
      });
      const data = await res.json();
      const ok = res.ok && data.ok === true;
      const error = ok ? null : data.error || `Model test failed (HTTP ${res.status})`;
      setModelTestResults((prev) => ({ ...prev, [modelId]: { ok, error } }));
    } catch {
      setModelTestResults((prev) => ({ ...prev, [modelId]: { ok: false, error: "Model test failed" } }));
    } finally {
      setTestingModelId(null);
    }
  };

  const allModels = getProviderCustomModelRows({
    customModels,
    modelAliases,
    providerAlias: providerStorageAlias,
    type: "llm",
  });

  const handleAdd = async (event) => {
    event.preventDefault();
    if (!newModel.trim() || adding) return;
    const modelId = newModel.trim();
    if (allModels.some((model) => model.id === modelId)) {
      setNote({ bad: true, text: translate("This model is already in the list.") });
      return;
    }

    setAdding(true);
    setNote(null);
    try {
      await onAddCustomModel(modelId);
      setNewModel("");
    } catch (error) {
      console.log("Error adding model:", error);
    } finally {
      setAdding(false);
    }
  };

  const handleImport = async () => {
    if (importing) return;
    const activeConnection = connections.find((conn) => conn.isActive !== false);
    if (!activeConnection) return;

    setImporting(true);
    setNote(null);
    try {
      const res = await fetch(`/api/providers/${activeConnection.id}/models`);
      const data = await res.json();
      if (!res.ok) {
        setNote({ bad: true, text: data.error || translate("The models could not be imported.") });
        return;
      }
      const models = data.models || [];
      if (models.length === 0) {
        setNote({ bad: true, text: translate("The provider lists no models.") });
        return;
      }
      let importedCount = 0;
      for (const model of models) {
        const modelId = model.id || model.name || model.model;
        if (!modelId) continue;
        if (allModels.some((entry) => entry.id === modelId)) continue;
        await onAddCustomModel(modelId);
        importedCount += 1;
      }
      setNote({ atLeast: allModels.length + importedCount, text: importedCount ? `${translate("Models added:")} ${importedCount}` : translate("Every model is already in the list.") });
    } catch (error) {
      console.log("Error importing models:", error);
      setNote({ bad: true, text: translate("The models could not be imported.") });
    } finally {
      setImporting(false);
    }
  };

  const shown = note?.atLeast > allModels.length && !importing ? null : note;
  const canImport = connections.some((conn) => conn.isActive !== false);

  return (
    <div className="flex flex-col gap-4">
      <div className="kz-model-add">
        <form onSubmit={handleAdd}>
          <label htmlFor="new-compatible-model-input" data-i18n-skip="true" title={`${providerDisplayAlias}/`}>{providerDisplayAlias}/</label>
          <input
            id="new-compatible-model-input"
            type="text"
            value={newModel}
            onChange={(e) => { setNewModel(e.target.value); setNote(null); }}
            placeholder={isAnthropic ? "claude-3-opus-20240229" : "gpt-4o"}
            aria-label="Model ID"
            aria-describedby="new-compatible-model-note"
            autoComplete="off"
            spellCheck={false}
          />
          <Button type="submit" size="sm" icon="add" loading={adding} disabled={!newModel.trim() || adding}>Add</Button>
        </form>
        <Button variant="secondary" icon="download" title="Import all" aria-label="Import all" onClick={handleImport} loading={importing} disabled={!canImport || importing}>
          {importing ? "Importing..." : "Import all"}
        </Button>
        <p id="new-compatible-model-note" role="status" className={shown?.bad ? "is-bad" : ""}>
          {shown ? shown.text : canImport
            ? "Type the ID of a model, or import every model the provider lists."
            : "Type the ID of a model. To import all of them, add a connection first."}
        </p>
      </div>

      {allModels.length > 0 && (
        <div className="flex flex-col gap-3">
          {allModels.map(({ id, alias, source }) => (
            <CompatibleModelRow
              key={`${source}-${providerStorageAlias}/${id}`}
              modelId={id}
              fullModel={`${providerDisplayAlias}/${id}`}
              copied={copied}
              onCopy={onCopy}
              onDeleteAlias={() => source === "custom" ? onDeleteCustomModel(id) : onDeleteAlias(alias)}
              onTest={connections.length > 0 ? () => handleTestModel(id) : undefined}
              testResult={modelTestResults[id]}
              isTesting={testingModelId === id}
              picked={picked ? picked.has(`${source}:${id}`) : undefined}
              onPick={() => onPick(`${source}:${id}`)}
            />
          ))}
        </div>
      )}
    </div>
  );
}

CompatibleModelsSection.propTypes = {
  providerStorageAlias: PropTypes.string.isRequired,
  providerDisplayAlias: PropTypes.string.isRequired,
  modelAliases: PropTypes.object.isRequired,
  customModels: PropTypes.arrayOf(PropTypes.object),
  copied: PropTypes.string,
  onCopy: PropTypes.func.isRequired,
  onDeleteAlias: PropTypes.func.isRequired,
  onAddCustomModel: PropTypes.func.isRequired,
  onDeleteCustomModel: PropTypes.func.isRequired,
  connections: PropTypes.arrayOf(PropTypes.shape({
    id: PropTypes.string,
    isActive: PropTypes.bool,
  })).isRequired,
  isAnthropic: PropTypes.bool,
  picked: PropTypes.instanceOf(Set), // the chosen models, null outside selection mode
  onPick: PropTypes.func,
};
