"use client";

import { useState, useMemo, useEffect, useRef } from "react";
import PropTypes from "prop-types";
import Button from "./Button";
import Modal from "./Modal";
import ProviderIcon from "./ProviderIcon";
import CapacityBadges from "./CapacityBadges";
import { useModelCaps } from "@/shared/hooks/useModelCaps";
import { getModelsByProviderId, getModelKind } from "@/shared/constants/models";
import { OAUTH_PROVIDERS, APIKEY_PROVIDERS, FREE_PROVIDERS, FREE_TIER_PROVIDERS, AI_PROVIDERS, isOpenAICompatibleProvider, isAnthropicCompatibleProvider, getProviderAlias } from "@/shared/constants/providers";
import { parseSearchQuery, matchesSearch } from "@/shared/utils/modelSearchFilter";
import { getDeactivatedProviderIds } from "@/shared/utils/connectionStatus";
import { translate } from "@/i18n/runtime";
import { cn } from "@/shared/utils/cn";
import { NO_AUTH_PROVIDER_IDS, LIVE_CATALOG_PROVIDERS, TYPED_KINDS, buildStandardProviderModels } from "@/shared/utils/selectableModels";

// Provider order: OAuth first, then Free Tier, then API Key (matches dashboard/providers)
const PROVIDER_ORDER = [
  ...Object.keys(OAUTH_PROVIDERS),
  ...Object.keys(FREE_PROVIDERS),
  ...Object.keys(FREE_TIER_PROVIDERS),
  ...Object.keys(APIKEY_PROVIDERS),
];

function ModelPicker({
  onClose,
  onSelect,
  onDeselect,
  onSelectBatch,
  onDeselectBatch,
  selectedModel,
  activeProviders = [],
  title = "Select Model",
  modelAliases = {},
  kindFilter = null,
  capFilter = null,
  addedModelValues = [],
  closeOnSelect = true,
  allowProviderWildcard = false,
  providersOnly = false,
}) {
  // Connections come from the server; until they arrive the activeProviders prop stands in.
  const [fetchedConnections, setFetchedConnections] = useState(null);
  const [liveModelsByProvider, setLiveModelsByProvider] = useState({});
  const [combos, setCombos] = useState([]);
  const [injections, setInjections] = useState([]); // models with instructions of the user's own
  const [providerNodes, setProviderNodes] = useState([]);
  const [customModels, setCustomModels] = useState([]);
  const [disabledModels, setDisabledModels] = useState({});
  const [searchQuery, setSearchQuery] = useState("");
  const [view, setView] = useState("all");
  // What was chosen when the dialog opened goes first. Later clicks do not move rows.
  const [pinned] = useState(() => new Set([...addedModelValues, selectedModel].filter(Boolean)));
  const listRef = useRef(null);
  const searchRef = useRef(null);
  const { getCaps } = useModelCaps();

  useEffect(() => {
    let open = true;
    const load = async (url, apply) => {
      let data = {};
      try {
        const res = await fetch(url, { cache: "no-store" });
        if (!res.ok) throw new Error(`${url}: ${res.status}`);
        data = await res.json();
      } catch (error) {
        console.error("Error loading the model picker:", error);
      }
      if (open) apply(data);
    };
    load("/api/providers?include=models", (d) => {
      setFetchedConnections(d.connections || []);
      setLiveModelsByProvider(d.liveModels || {});
    });
    if (!providersOnly) {
      load("/api/combos", (d) => setCombos(d.combos || []));
      load("/api/injections", (d) => setInjections((d.injections || []).filter((i) => i.model && i.enabled)));
    }
    load("/api/provider-nodes", (d) => setProviderNodes(d.nodes || []));
    load("/api/models/custom", (d) => setCustomModels(d.models || []));
    load("/api/models/disabled", (d) => setDisabledModels(d.disabled || {}));
    return () => { open = false; };
  }, [providersOnly]);

  const effectiveConnections = useMemo(() => {
    return fetchedConnections !== null ? fetchedConnections : (activeProviders || []);
  }, [fetchedConnections, activeProviders]);

  // Filter effectiveConnections by active state and serviceKinds when kindFilter set (e.g. "webSearch", "webFetch")
  const filteredActiveProviders = useMemo(() => {
    const activeOnly = effectiveConnections.filter((p) => p && p.isActive !== false);
    if (!kindFilter) return activeOnly;
    return activeOnly.filter((p) => {
      const info = AI_PROVIDERS[p.provider];
      const kinds = info?.serviceKinds || ["llm"];
      return kinds.includes(kindFilter);
    });
  }, [effectiveConnections, kindFilter]);

  // Set of provider IDs that have connections configured, but ALL of them are deactivated (isActive === false)
  const deactivatedProviderIds = useMemo(() => {
    return getDeactivatedProviderIds(effectiveConnections);
  }, [effectiveConnections]);

  // Bring the current choice into view, unless the user already started looking.
  useEffect(() => {
    const list = listRef.current;
    if (fetchedConnections === null || !list || list.scrollTop > 0) return;
    list.querySelector('[aria-pressed="true"]')?.scrollIntoView({ block: "center" });
  }, [fetchedConnections]);

  const allProviders = useMemo(() => ({ ...OAUTH_PROVIDERS, ...FREE_PROVIDERS, ...FREE_TIER_PROVIDERS, ...APIKEY_PROVIDERS }), []);

  // Group models by provider with priority order
  const groupedModels = useMemo(() => {
    const groups = {};
    // Kinds where the provider IS the model (no per-model selection needed)
    const PROVIDER_AS_MODEL_KINDS = new Set(["webSearch", "webFetch"]);
    // For these kinds, providers without hardcoded models can still be picked (provider-as-model fallback)
    const ALLOW_PROVIDER_FALLBACK_KINDS = new Set(["tts", "image", "webFetch"]);

    // Get all active provider IDs from connections (filtered by kindFilter if set)
    const activeConnectionIds = filteredActiveProviders.map(p => p.provider);

    // No-auth providers: filter by kindFilter as well
    const noAuthIds = (kindFilter
      ? NO_AUTH_PROVIDER_IDS.filter((id) => (AI_PROVIDERS[id]?.serviceKinds || ["llm"]).includes(kindFilter))
      : NO_AUTH_PROVIDER_IDS).filter((id) => !deactivatedProviderIds.has(id));

    // Compatible nodes (OpenAI/Anthropic Compatible) that already have user-added
    // custom models should be selectable even without an API-key connection. Local /
    // self-hosted endpoints (Ollama, internal relays, etc.) don't always need a stored
    // key, so gating on connections hides models the user already added. These nodes
    // are LLM-only, so only surface them when no kind filter is active.
    // See #4177, #2113, #2119, #1988.
    const existingNodeIds = new Set((providerNodes || []).map((n) => n?.id).filter(Boolean));
    const compatibleNodeIds = kindFilter
      ? []
      : customModels
          .map((m) => m.providerAlias)
          .filter((alias) =>
            (isOpenAICompatibleProvider(alias) || isAnthropicCompatibleProvider(alias)) &&
            existingNodeIds.has(alias) &&
            !deactivatedProviderIds.has(alias)
          );

    // Only show connected providers (including both standard and custom)
    const providerIdsToShow = new Set([
      ...activeConnectionIds,  // Only connected providers
      ...noAuthIds,            // No-auth providers (kind-filtered)
      ...compatibleNodeIds,    // Compatible nodes with user-added models
    ].filter((id) => !deactivatedProviderIds.has(id)));

    // Sort by PROVIDER_ORDER
    const sortedProviderIds = [...providerIdsToShow].sort((a, b) => {
      const indexA = PROVIDER_ORDER.indexOf(a);
      const indexB = PROVIDER_ORDER.indexOf(b);
      return (indexA === -1 ? 999 : indexA) - (indexB === -1 ? 999 : indexB);
    });

    sortedProviderIds.forEach((providerId) => {
      const alias = getProviderAlias(providerId);
      const providerInfo = allProviders[providerId] || { name: providerId, color: "#666" };
      const isCustomProvider = isOpenAICompatibleProvider(providerId) || isAnthropicCompatibleProvider(providerId);

      // For provider-as-model kinds (webSearch/webFetch): emit a single entry where value === providerId
      if (kindFilter && PROVIDER_AS_MODEL_KINDS.has(kindFilter)) {
        groups[providerId] = {
          name: providerInfo.name,
          alias,
          color: providerInfo.color,
          models: [{ id: providerId, name: providerInfo.name, value: providerId }],
        };
        return;
      }

      const live = LIVE_CATALOG_PROVIDERS.includes(providerId) && liveModelsByProvider[providerId];
      const catalog = live?.length ? live : getModelsByProviderId(providerId);
      if (providerInfo.passthroughModels) {
        const aliasModels = Object.entries(modelAliases)
          .filter(([, fullModel]) => fullModel.startsWith(`${alias}/`))
          .map(([aliasName, fullModel]) => ({
            id: fullModel.replace(`${alias}/`, ""),
            name: aliasName,
            value: fullModel,
          }));
        const customRegisteredModels = customModels
          .filter((m) => m.providerAlias === alias)
          .map((m) => ({
            id: m.id,
            name: m.name || m.id,
            value: `${alias}/${m.id}`,
            kind: getModelKind(m),
            isCustom: true,
          }));

        // For typed kinds, only include hardcoded typed models (aliases are typically LLM-only and lack type info)
        let combined = aliasModels;
        if (kindFilter && TYPED_KINDS.has(kindFilter)) {
          const registeredTyped = customRegisteredModels.filter((m) => getModelKind(m) === kindFilter);
          combined = [
            ...registeredTyped,
            ...catalog
            .filter((m) => getModelKind(m) === kindFilter)
            .map((m) => ({ id: m.id, name: m.name, value: `${alias}/${m.id}`, kind: getModelKind(m) }))
            .filter((m) => !registeredTyped.some((registered) => registered.value === m.value)),
          ];
          // Fallback: provider-as-model when no hardcoded models match (tts/image/webFetch only)
          if (combined.length === 0 && ALLOW_PROVIDER_FALLBACK_KINDS.has(kindFilter)) {
            const supports = (providerInfo.serviceKinds || ["llm"]).includes(kindFilter);
            if (supports) combined = [{ id: providerId, name: providerInfo.name, value: alias }];
          }
        } else {
          // LLM/null kind: merge hardcoded models (e.g. mimo-free → mimo-auto) with user-added models
          const registeredLlms = customRegisteredModels.filter((m) => !getModelKind(m) || getModelKind(m) === "llm");
          const seen = new Set([...aliasModels, ...registeredLlms].map((m) => m.value));
          const hardcoded = catalog
            .filter((m) => !getModelKind(m) || getModelKind(m) === "llm")
            .map((m) => ({ id: m.id, name: m.name, value: `${alias}/${m.id}`, kind: getModelKind(m) }))
            .filter((m) => !seen.has(m.value));
          combined = [...registeredLlms, ...aliasModels.filter((m) => !registeredLlms.some((registered) => registered.value === m.value)), ...hardcoded];
        }

        if (combined.length > 0) {
          // Check for custom name from providerNodes (for compatible providers)
          const matchedNode = providerNodes.find(node => node.id === providerId);
          const displayName = matchedNode?.name || providerInfo.name;

          groups[providerId] = {
            name: displayName,
            alias: alias,
            color: providerInfo.color,
            models: combined,
          };
        }
      } else if (isCustomProvider) {
        // Custom (openai/anthropic-compatible) providers are LLM-only — skip for typed media kinds
        if (kindFilter && TYPED_KINDS.has(kindFilter)) return;
        // Find connection object to get prefix synchronously without waiting for providerNodes fetch
        const connection = filteredActiveProviders.find(p => p.provider === providerId) || effectiveConnections.find(p => p.provider === providerId);
        const matchedNode = providerNodes.find(node => node.id === providerId);
        const displayName = matchedNode?.name || connection?.name || providerInfo.name;
        const nodePrefix = connection?.providerSpecificData?.prefix || matchedNode?.prefix || providerId;

        // Aliases are stored using the raw providerId as key (e.g. "openai-compatible-chat-<uuid>/glm-4.7"),
        // so we must filter by providerId, not by the display prefix.
        const nodeModels = Object.entries(modelAliases)
          .filter(([, fullModel]) => fullModel.startsWith(`${providerId}/`))
          .map(([aliasName, fullModel]) => ({
            id: fullModel.replace(`${providerId}/`, ""),
            name: aliasName,
            value: `${nodePrefix}/${fullModel.replace(`${providerId}/`, "")}`,
          }));

        // Merge custom models registered via /api/models/custom for this provider
        // providerAlias in DB uses the raw providerId, not the display prefix
        const registeredCustom = customModels
          .filter((m) => m.providerAlias === providerId)
          .map((m) => ({
            id: m.id,
            name: m.name || m.id,
            value: `${nodePrefix}/${m.id}`,
            isCustom: true,
          }));
        const seen = new Set(nodeModels.map((m) => m.value));
        const mergedModels = [...nodeModels, ...registeredCustom.filter((m) => !seen.has(m.value))];

        // Always show compatible providers that are connected, even with no aliases.
        // When no aliases exist, show a placeholder so users know it's available.
        const modelsToShow = mergedModels.length > 0 ? mergedModels : [{
          id: `__placeholder__${providerId}`,
          name: `${nodePrefix}/model-id`,
          value: `${nodePrefix}/model-id`,
          isPlaceholder: true,
        }];

        groups[providerId] = {
          name: displayName,
          alias: nodePrefix,
          color: providerInfo.color,
          models: modelsToShow,
          isCustom: true,
          hasModels: mergedModels.length > 0,
        };
      } else {
        let allModels = buildStandardProviderModels({
          alias, hardcodedModels: catalog, customModels: customModels, modelAliases: modelAliases, kindFilter,
        });

        // Provider-as-model fallback: providers that support the kind but have no hardcoded models
        // can still be picked (value = providerAlias). Skips embedding (always needs model).
        if (allModels.length === 0 && kindFilter && ALLOW_PROVIDER_FALLBACK_KINDS.has(kindFilter)) {
          const supports = (providerInfo.serviceKinds || ["llm"]).includes(kindFilter);
          if (supports) {
            allModels = [{ id: providerId, name: providerInfo.name, value: alias }];
          }
        }

        if (allModels.length > 0) {
          groups[providerId] = {
            name: providerInfo.name,
            alias: alias,
            color: providerInfo.color,
            models: allModels,
          };
        }
      }
    });

    // Filter out disabled models per provider (disabled keyed by storage alias OR providerId)
    Object.entries(groups).forEach(([providerId, group]) => {
      const aliasKey = getProviderAlias(providerId);
      const disabledIds = new Set([
        ...(disabledModels[aliasKey] || []),
        ...(disabledModels[providerId] || []),
      ]);
      if (disabledIds.size === 0) return;
      group.models = group.models.filter((m) => !disabledIds.has(m.id));
      if (group.models.length === 0) delete groups[providerId];
    });

    // Filter by enabledModels if explicitly configured on any active connection for this provider
    Object.entries(groups).forEach(([providerId, group]) => {
      const providerConns = filteredActiveProviders.filter((p) => p.provider === providerId);
      const explicitEnabled = [];
      for (const conn of providerConns) {
        if (Array.isArray(conn.providerSpecificData?.enabledModels) && conn.providerSpecificData.enabledModels.length > 0) {
          explicitEnabled.push(...conn.providerSpecificData.enabledModels);
        }
      }
      if (explicitEnabled.length > 0) {
        const enabledSet = new Set(explicitEnabled);
        const alias = group.alias || getProviderAlias(providerId) || providerId;
        group.models = group.models.filter((m) =>
          enabledSet.has(m.id) ||
          enabledSet.has(m.value) ||
          enabledSet.has(`${alias}/${m.id}`) ||
          (m.value && enabledSet.has(m.value.replace(`${alias}/`, "")))
        );
        if (group.models.length === 0) delete groups[providerId];
      }
    });

    return groups;
  }, [filteredActiveProviders, modelAliases, allProviders, providerNodes, customModels, disabledModels, kindFilter, effectiveConnections, deactivatedProviderIds, liveModelsByProvider]);

  // Parse search query into structured query (regex, positive tokens, negative tokens)
  const parsedQuery = useMemo(() => parseSearchQuery(searchQuery), [searchQuery]);

  // Filter combos by search query (and hide combos when kindFilter is set — combos are LLM-only by design)
  const filteredCombos = useMemo(() => {
    if (kindFilter || capFilter) return [];
    if (parsedQuery.isEmpty) return combos;
    return combos.filter(c => matchesSearch(c.name, parsedQuery));
  }, [combos, parsedQuery, kindFilter, capFilter]);

  const filteredInjections = useMemo(() => {
    if (kindFilter) return [];
    return injections.filter((i) => (!capFilter || getCaps(i.model)?.[capFilter] === true)
      && (parsedQuery.isEmpty || matchesSearch({ id: i.name, name: i.name, value: i.model }, parsedQuery)));
  }, [injections, parsedQuery, kindFilter, capFilter, getCaps]);

  // Filter models by search query (supports substring, regex, and negation !token / -token)
  const filteredGroups = useMemo(() => {
    const filtered = {};
    Object.entries(groupedModels).forEach(([providerId, group]) => {
      let models = group.models;
      // Filter by input-modality capability (vision/pdf/audioInput/videoInput).
      if (capFilter) {
        models = models.filter((m) => getCaps(m.value)?.[capFilter] === true);
        if (models.length === 0) return;
      }
      if (!parsedQuery.isEmpty) {
        const providerNameMatches = matchesSearch(group.name, parsedQuery);
        const aliasMatches = allowProviderWildcard && (
          (group.alias && matchesSearch(group.alias, parsedQuery)) ||
          (providerId && matchesSearch(providerId, parsedQuery)) ||
          matchesSearch(`${group.alias}/*`, parsedQuery)
        );

        models = models.filter((m) => {
          if (matchesSearch(m, parsedQuery)) return true;
          // If provider or alias matches, but model doesn't violate negative exclusion terms
          if (providerNameMatches || aliasMatches) {
            if (parsedQuery.negativeTerms.length > 0) {
              return matchesSearch(m, { ...parsedQuery, positiveTerms: [] });
            }
            return true;
          }
          return false;
        });

        if (models.length === 0) return;
      }
      filtered[providerId] = {
        ...group,
        models: [...models].sort((a, b) => pinned.has(b.value) - pinned.has(a.value) || a.name.localeCompare(b.name)),
      };
    });

    return filtered;
  }, [groupedModels, parsedQuery, pinned, allowProviderWildcard, capFilter, getCaps]);

  // A provider the search emptied falls back to everything that matches.
  const groups = Object.entries(filteredGroups);
  const has = { combos: filteredCombos.length > 0, injections: filteredInjections.length > 0 };
  const current = has[view] || filteredGroups[view] ? view : "all";
  const shownCombos = current === "all" || current === "combos" ? filteredCombos : [];
  const shownInjections = current === "all" || current === "injections" ? filteredInjections : [];
  const shownGroups = current === "all" ? groups : groups.filter(([id]) => id === current);
  // Web search and fetch pick the provider itself, so a provider column would only repeat the list.
  const flat = !has.combos && !has.injections && groups.length > 0
    && groups.every(([, group]) => group.models.length === 1 && group.models[0].name === group.name);
  const total = filteredCombos.length + filteredInjections.length + groups.reduce((sum, [, group]) => sum + group.models.length, 0);

  // Batch actions cover the models on screen, never placeholders or combos.
  const visibleModels = useMemo(() => Object.entries(filteredGroups)
    .filter(([id]) => current === "all" || id === current)
    .flatMap(([, group]) => group.models.filter((m) => !m.isPlaceholder)), [filteredGroups, current]);

  const visibleUnadded = useMemo(() => {
    return visibleModels.filter((m) => !addedModelValues.includes(m.value));
  }, [visibleModels, addedModelValues]);

  const visibleAdded = useMemo(() => {
    return visibleModels.filter((m) => addedModelValues.includes(m.value));
  }, [visibleModels, addedModelValues]);

  const handleSelectAllVisible = () => {
    if (visibleUnadded.length === 0) return;
    if (onSelectBatch) {
      onSelectBatch(visibleUnadded);
    } else {
      visibleUnadded.forEach((model) => onSelect(model));
    }
  };

  const handleDeselectAllVisible = () => {
    if (visibleAdded.length === 0) return;
    if (onDeselectBatch) {
      onDeselectBatch(visibleAdded);
    } else if (onDeselect) {
      visibleAdded.forEach((model) => onDeselect(model));
    }
  };

  const handleSelect = (model) => {
    const value = model?.value || model?.name || model;
    const isAdded = addedModelValues.includes(value);

    if (isAdded && onDeselect) {
      onDeselect(model);
    } else {
      onSelect(model);
    }

    if (closeOnSelect) onClose();
  };

  const isChosen = (value) => selectedModel === value || addedModelValues.includes(value);

  const changeView = (next) => {
    setView(next);
    listRef.current?.scrollTo(0, 0);
  };

  // Arrow keys walk the choices, starting from the search field.
  const moveFocus = (event) => {
    if (event.nativeEvent.isComposing) return;
    const rows = [...(listRef.current?.querySelectorAll("button") || [])];
    const at = rows.indexOf(document.activeElement);
    if (event.key === "Enter" && at < 0 && !parsedQuery.isEmpty && rows.length) {
      event.preventDefault();
      if (closeOnSelect) rows[0].click();
      else rows[0].focus();
      return;
    }
    const sideways = event.key === "ArrowRight" || event.key === "ArrowLeft";
    if (sideways ? at < 0 : event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
    event.preventDefault();
    if (sideways || at < 0) {
      if (event.key !== "ArrowUp") rows[at + (event.key === "ArrowLeft" ? -1 : 1)]?.focus();
      return;
    }
    // Up and down: the one in the next line that lies closest.
    const from = rows[at].getBoundingClientRect();
    const down = event.key === "ArrowDown";
    const boxes = rows.map((row) => ({ row, box: row.getBoundingClientRect() }))
      .filter(({ box }) => (down ? box.top > from.top + 4 : box.top < from.top - 4));
    if (!boxes.length) {
      if (!down) searchRef.current?.focus();
      return;
    }
    const line = down ? boxes[0].box.top : boxes[boxes.length - 1].box.top;
    const middle = from.left + from.width / 2;
    const off = ({ box }) => Math.max(box.left - middle, middle - box.right, 0);
    boxes.filter(({ box }) => Math.abs(box.top - line) < 4).sort((a, b) => off(a) - off(b))[0].row.focus();
  };

  const railButton = (id, icon, name, count) => (
    <button key={id} type="button" aria-pressed={current === id} onClick={() => changeView(id)}>
      {icon}
      <span>{name}</span>
      <small>{count}</small>
    </button>
  );

  return (
    <Modal
      isOpen
      onClose={onClose}
      title={title}
      className="kz-picker"
      footer={closeOnSelect ? null : (
        <>
          <span className="kz-picker-count">{addedModelValues.length} {translate("selected")}</span>
          {visibleAdded.length > 0 && (onDeselectBatch || onDeselect) && (
            <Button size="sm" variant="ghost" onClick={handleDeselectAllVisible}>
              {translate("Deselect All")} ({visibleAdded.length})
            </Button>
          )}
          {visibleUnadded.length > 0 && (
            <Button size="sm" variant="ghost" onClick={handleSelectAllVisible}>
              {translate("Select All")} ({visibleUnadded.length})
            </Button>
          )}
          <Button size="sm" onClick={onClose}>{translate("Done")}</Button>
        </>
      )}
    >
      <div className="kz-picker-search" onKeyDown={moveFocus}>
        <span className="material-symbols-outlined" aria-hidden="true">search</span>
        <input
          ref={searchRef}
          type="text"
          data-autofocus
          autoComplete="off"
          spellCheck={false}
          aria-label="Search models"
          placeholder="Search, or exclude with -haiku"
          title="Words narrow the list, -word leaves matches out, /pattern/ is a regular expression"
          value={searchQuery}
          onChange={(e) => { setSearchQuery(e.target.value); listRef.current?.scrollTo(0, 0); }}
        />
        {parsedQuery.isRegex && <small>regex</small>}
        {searchQuery && (
          <button type="button" aria-label="Clear search" onClick={() => { setSearchQuery(""); searchRef.current?.focus(); }}>
            <span className="material-symbols-outlined" aria-hidden="true">close</span>
          </button>
        )}
      </div>

      {total === 0 ? (
        <div className="kz-picker-empty" role="status">
          {fetchedConnections === null ? (
            <p>Loading models...</p>
          ) : (
            <>
              <strong>No models found</strong>
              <p>{parsedQuery.isEmpty ? "Connect a provider that offers this kind of model first." : "Try fewer words or another spelling."}</p>
            </>
          )}
        </div>
      ) : (
        <div className={`kz-picker-main ${flat ? "is-flat" : ""}`}>
          {!flat && <div className="kz-picker-rail custom-scrollbar" role="group" aria-label="Providers">
            {railButton("all", <span className="material-symbols-outlined" aria-hidden="true">apps</span>, "All", total)}
            {filteredCombos.length > 0 && railButton("combos", <span className="material-symbols-outlined" aria-hidden="true">layers</span>, "Combos", filteredCombos.length)}
            {has.injections && railButton("injections", <span className="material-symbols-outlined" aria-hidden="true">vaccines</span>, "Prompt Injection", filteredInjections.length)}
            {(has.combos || has.injections) && groups.length > 0 && <hr />}
            {groups.map(([id, group]) => railButton(id, <GroupIcon id={id} group={group} />, group.name, group.models.length))}
          </div>}

          <div ref={listRef} className="kz-picker-list custom-scrollbar" onKeyDown={moveFocus}>
            {shownCombos.length > 0 && (
              <section>
                {current === "all" && <h3><span className="material-symbols-outlined" aria-hidden="true">layers</span>Combos</h3>}
                <div>
                  {shownCombos.map((combo) => (
                    <Choice
                      key={combo.id}
                      name={combo.name}
                      detail={`${combo.models?.length || 0} ${translate("models")}`}
                      title={combo.models?.join(", ")}
                      chosen={isChosen(combo.name)}
                      multiple={!closeOnSelect}
                      onClick={() => handleSelect({ id: combo.name, name: combo.name, value: combo.name })}
                    />
                  ))}
                </div>
              </section>
            )}
            {shownInjections.length > 0 && (
              <section>
                {current === "all" && <h3><span className="material-symbols-outlined" aria-hidden="true">vaccines</span>Prompt Injection</h3>}
                <div>
                  {shownInjections.map((item) => (
                    <Choice
                      key={item.id}
                      name={item.name}
                      detail={item.model}
                      title={item.model}
                      caps={getCaps(item.model)}
                      chosen={isChosen(item.name)}
                      multiple={!closeOnSelect}
                      onClick={() => handleSelect({ id: item.name, name: item.name, value: item.name })}
                    />
                  ))}
                </div>
              </section>
            )}
            {shownGroups.map(([id, group]) => {
              const wildcard = `${group.alias || id}/*`;
              return (
                <section key={id}>
                  {current === "all" && !flat && <h3><GroupIcon id={id} group={group} />{group.name}</h3>}
                  <div>
                    {allowProviderWildcard && (
                      <Choice
                        name="Every model from this provider"
                        detail={wildcard}
                        title={wildcard}
                        chosen={isChosen(wildcard)}
                        multiple={!closeOnSelect}
                        onClick={() => handleSelect({ value: wildcard, name: wildcard })}
                      />
                    )}
                    {group.models.map((model) => (
                      <Choice
                        key={model.value}
                        icon={flat ? <GroupIcon id={id} group={group} /> : null}
                        name={model.isPlaceholder ? "Type a model ID yourself" : model.name}
                        detail={model.isPlaceholder || flat ? null : model.value}
                        title={model.value}
                        tag={model.isCustom && !model.isPlaceholder ? "custom" : null}
                        caps={flat || model.isPlaceholder ? null : getCaps(model.value)}
                        chosen={!model.isPlaceholder && isChosen(model.value)}
                        multiple={!closeOnSelect && !model.isPlaceholder}
                        outlined={model.isPlaceholder}
                        onClick={() => handleSelect(model)}
                      />
                    ))}
                  </div>
                </section>
              );
            })}
          </div>
        </div>
      )}
    </Modal>
  );
}

function GroupIcon({ id, group }) {
  return (
    <ProviderIcon
      src={`/providers/${id}.png`}
      alt=""
      size={18}
      fallbackText={(group.name || id).slice(0, 2).toUpperCase()}
      fallbackColor={group.color}
    />
  );
}

// One choice: its name, and below it the id a request would carry. Where several
// can be chosen it has a box to tick.
function Choice({ icon, name, detail, title, tag, caps, chosen, multiple, outlined, onClick }) {
  return (
    <button type="button" className={cn("kz-choice", outlined && "is-add")} aria-pressed={chosen} onClick={onClick} title={title}>
      {multiple && <i className="kz-choice-box" aria-hidden="true" />}
      {icon}
      <span>
        <b>{name}{tag && <em>{tag}</em>}</b>
        {detail && detail !== name && <small>{detail}</small>}
      </span>
      <CapacityBadges caps={caps} size={16} />
      {!multiple && chosen && <span className="material-symbols-outlined" aria-hidden="true">check</span>}
    </button>
  );
}

// Mounted per opening, so every opening starts with a clean search and fresh data.
export default function ModelSelectModal({ isOpen, ...props }) {
  return isOpen ? <ModelPicker {...props} /> : null;
}

ModelSelectModal.propTypes = {
  isOpen: PropTypes.bool.isRequired,
  onClose: PropTypes.func.isRequired,
  onSelect: PropTypes.func.isRequired,
  onDeselect: PropTypes.func,
  onSelectBatch: PropTypes.func,
  onDeselectBatch: PropTypes.func,
  selectedModel: PropTypes.string,
  activeProviders: PropTypes.arrayOf(
    PropTypes.shape({
      provider: PropTypes.string.isRequired,
    })
  ),
  title: PropTypes.string,
  modelAliases: PropTypes.object,
  kindFilter: PropTypes.string,
  capFilter: PropTypes.string,
  addedModelValues: PropTypes.arrayOf(PropTypes.string),
  closeOnSelect: PropTypes.bool,
  allowProviderWildcard: PropTypes.bool,
  providersOnly: PropTypes.bool, // no combos, no models with instructions
};
