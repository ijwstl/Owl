import React, { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Check,
  ChevronDown,
  ChevronRight,
  Cpu,
  Eye,
  Info,
  Loader2,
  RefreshCw,
  Search,
  Server,
  Settings2,
} from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type { CanonicalThinkingEffort, ModelCapabilities } from '../types/owl';
import { formatTokenCount } from '../utils/format';
import {
  formatThinkingEffortLabel,
  normalizeThinkingEffort,
  resolveEffectiveThinkingEffort,
  resolveModelThinkingOptions,
} from '../utils/providerPresets';
import { Popover, PopoverContent, PopoverTrigger } from './ui/popover';
import { Input } from './ui/input';

interface ModelSwitcherPopoverProps {
  sessionId?: string | null;
  runtimeId?: string;
  sessionModelOverride?: string;
  sessionThinkingEffort?: string;
  onSelectDraftModel?: (providerId: string, modelId: string, thinkingEffort?: string) => void;
  compact?: boolean;
  side?: 'top' | 'bottom';
  align?: 'start' | 'end';
}

interface HoveredThinkingTarget {
  providerId: string;
  modelId: string;
  effortOptions: CanonicalThinkingEffort[];
  activeEffort: CanonicalThinkingEffort | '';
  isSelected: boolean;
  rowTopViewport: number;
  topOffset: number;
  flipLeft: boolean;
}

export interface ParsedACPModelEntry {
  raw: string;
  provider: string;
  model: string;
}

/**
 * Parses an ACP model identifier into optional provider + clean model name.
 * Supports:
 * 1. DeepSeek Harness native tuple JSON: `["deepseek-official","deepseek-v4-flash"]` (0 = provider, 1 = model)
 * 2. DeepSeek Harness ACP plugin wire value: `deepseek-official::deepseek-flash` (left = provider, right = model)
 * 3. Plain model identifiers: `claude-sonnet-4`, `gpt-5`, etc.
 */
export function parseACPModelEntry(rawValue: string): ParsedACPModelEntry {
  const trimmed = (rawValue || '').trim();
  if (!trimmed) return { raw: '', provider: '', model: '' };

  if (trimmed.startsWith('[') && trimmed.endsWith(']')) {
    try {
      const parsed: unknown = JSON.parse(trimmed);
      if (
        Array.isArray(parsed) &&
        parsed.length >= 2 &&
        typeof parsed[0] === 'string' &&
        typeof parsed[1] === 'string'
      ) {
        const provider = parsed[0].trim();
        const model = parsed[1].trim();
        if (provider && model) {
          return { raw: trimmed, provider, model };
        }
      }
    } catch {
      // fall through to other formats
    }
  }

  const sepIdx = trimmed.indexOf('::');
  if (sepIdx > 0 && sepIdx < trimmed.length - 2) {
    const provider = trimmed.slice(0, sepIdx).trim();
    const model = trimmed.slice(sepIdx + 2).trim();
    if (provider && model) {
      return { raw: trimmed, provider, model };
    }
  }

  return { raw: trimmed, provider: '', model: trimmed };
}

function formatACPProviderLabel(providerId: string): string {
  const clean = providerId.trim();
  switch (clean) {
    case 'deepseek-official':
      return 'DeepSeek API';
    case 'deepseek-account':
      return 'DeepSeek Account';
    case 'deepseek':
      return 'DeepSeek';
    default:
      return clean;
  }
}

export function resolveSessionProviderAndModel(
  modelOverride: string | undefined,
  primaryProviderId: string | undefined,
  primaryModel: string | undefined,
  providerIds: string[]
): { providerId: string; modelId: string } {
  const raw = (modelOverride || '').trim();
  if (raw) {
    const slashIdx = raw.indexOf('/');
    if (slashIdx > 0) {
      const candidateProvider = raw.slice(0, slashIdx).trim();
      const candidateModel = raw.slice(slashIdx + 1).trim();
      if (providerIds.includes(candidateProvider) && candidateModel) {
        return { providerId: candidateProvider, modelId: candidateModel };
      }
    }
    return { providerId: primaryProviderId || '', modelId: raw };
  }
  return {
    providerId: primaryProviderId || '',
    modelId: primaryModel || '',
  };
}

export const ModelSwitcherPopover: React.FC<ModelSwitcherPopoverProps> = ({
  sessionId,
  runtimeId = 'owl-native',
  sessionModelOverride,
  sessionThinkingEffort,
  onSelectDraftModel,
  compact = false,
  side = 'top',
  align = 'start',
}) => {
  const { t } = useTranslation();
  const config = useOwlStore((s) => s.config);
  const agentRuntimes = useOwlStore((s) => s.agentRuntimes);
  const refreshRuntimes = useOwlStore((s) => s.refreshRuntimes);
  const providerModelsById = useOwlStore((s) => s.providerModelsById);
  const fetchingProviderModels = useOwlStore((s) => s.fetchingProviderModels);
  const fetchProviderModels = useOwlStore((s) => s.fetchProviderModels);
  const setSessionModel = useOwlStore((s) => s.setSessionModel);
  const openSettingsTab = useOwlStore((s) => s.openSettingsTab);

  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const [probingACP, setProbingACP] = useState(false);
  const [hoveredThinking, setHoveredThinking] = useState<HoveredThinkingTarget | null>(null);

  const popoverRef = useRef<HTMLDivElement | null>(null);
  const submenuRef = useRef<HTMLDivElement | null>(null);
  const closeHoverTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const clearHoverCloseTimer = useCallback(() => {
    if (closeHoverTimerRef.current !== null) {
      clearTimeout(closeHoverTimerRef.current);
      closeHoverTimerRef.current = null;
    }
  }, []);

  const scheduleHoverClose = useCallback(() => {
    clearHoverCloseTimer();
    closeHoverTimerRef.current = setTimeout(() => {
      setHoveredThinking(null);
    }, 140);
  }, [clearHoverCloseTimer]);

  useEffect(() => {
    if (!open) {
      clearHoverCloseTimer();
      setHoveredThinking(null);
    }
    return () => clearHoverCloseTimer();
  }, [open, clearHoverCloseTimer]);

  const normalizedRuntimeId = (runtimeId || 'owl-native').trim() || 'owl-native';
  const acpRuntime = useMemo(
    () =>
      normalizedRuntimeId !== 'owl-native'
        ? agentRuntimes.find((r) => r.id === normalizedRuntimeId) ?? null
        : null,
    [agentRuntimes, normalizedRuntimeId]
  );
  const isACP = normalizedRuntimeId !== 'owl-native';

  const acpAllEntries = useMemo(() => {
    const raw = acpRuntime?.capabilities?.available_models ?? [];
    const cur = acpRuntime?.capabilities?.current_model?.trim();
    const override = (sessionModelOverride || '').trim();
    const seen = new Set<string>();
    const list: ParsedACPModelEntry[] = [];
    const add = (m?: string) => {
      const c = (m || '').trim();
      if (!c || seen.has(c)) return;
      seen.add(c);
      list.push(parseACPModelEntry(c));
    };
    for (const m of raw) add(m);
    add(cur);
    add(override);
    return list;
  }, [acpRuntime, sessionModelOverride]);

  const hasACPProviderGroups = useMemo(
    () => acpAllEntries.some((entry) => entry.provider.length > 0),
    [acpAllEntries]
  );

  const acpAvailableModels = useMemo(() => {
    const q = query.trim().toLowerCase();
    const list = acpAllEntries.map((e) => e.raw);
    return q ? list.filter((m) => m.toLowerCase().includes(q)) : list;
  }, [acpAllEntries, query]);

  const acpGroupedModels = useMemo(() => {
    if (!hasACPProviderGroups) return [];
    const q = query.trim().toLowerCase();
    const order: string[] = [];
    const byProvider = new Map<string, ParsedACPModelEntry[]>();
    for (const entry of acpAllEntries) {
      const key = entry.provider || '_other';
      let bucket = byProvider.get(key);
      if (!bucket) {
        bucket = [];
        byProvider.set(key, bucket);
        order.push(key);
      }
      bucket.push(entry);
    }
    return order
      .map((providerId) => {
        const items = byProvider.get(providerId) ?? [];
        const label =
          providerId === '_other'
            ? acpRuntime?.name || t('common.other', { defaultValue: 'Other' })
            : formatACPProviderLabel(providerId);
        const filtered = !q
          ? items
          : label.toLowerCase().includes(q) || providerId.toLowerCase().includes(q)
          ? items
          : items.filter(
              (item) =>
                item.model.toLowerCase().includes(q) || item.raw.toLowerCase().includes(q)
            );
        return {
          providerId,
          label,
          items: filtered,
        };
      })
      .filter((group) => group.items.length > 0);
  }, [hasACPProviderGroups, acpAllEntries, query, acpRuntime, t]);

  const handleProbeACPModels = async () => {
    if (!isACP || probingACP) return;
    setProbingACP(true);
    try {
      await owlApi.probeRuntime(normalizedRuntimeId);
      await refreshRuntimes();
    } catch {
      // ignore probe error here; user can inspect details in Settings -> Agent Runtimes
    } finally {
      setProbingACP(false);
    }
  };

  const enabledProviders = useMemo(
    () => (config?.models?.providers ?? []).filter((p) => p.enabled),
    [config]
  );

  const providerIds = useMemo(() => enabledProviders.map((p) => p.id), [enabledProviders]);

  const active = useMemo(
    () =>
      resolveSessionProviderAndModel(
        sessionModelOverride,
        config?.models?.roles?.primary_provider_id,
        config?.models?.roles?.primary_model,
        providerIds
      ),
    [
      sessionModelOverride,
      config?.models?.roles?.primary_provider_id,
      config?.models?.roles?.primary_model,
      providerIds,
    ]
  );

  // When opened, fetch /models for every enabled provider (Native) or probe ACP models if missing.
  useEffect(() => {
    if (!open) return;
    if (isACP) {
      if (!acpRuntime?.capabilities?.available_models?.length && !probingACP) {
        void handleProbeACPModels();
      }
      return;
    }
    for (const p of enabledProviders) {
      if (providerModelsById[p.id] === undefined) {
        void fetchProviderModels(p.id, false);
      }
    }
  }, [open, isACP, enabledProviders, providerModelsById, fetchProviderModels]);

  const groups = useMemo(() => {
    const q = query.trim().toLowerCase();
    const roles = config?.models?.roles;

    return enabledProviders
      .map((p) => {
        const seen = new Set<string>();
        const capsByModel = new Map<string, ModelCapabilities>();
        const models: string[] = [];
        const add = (m?: string, caps?: ModelCapabilities) => {
          const clean = (m || '').trim();
          if (!clean) return;
          if (caps && !capsByModel.has(clean)) {
            capsByModel.set(clean, caps);
          }
          if (!seen.has(clean)) {
            seen.add(clean);
            models.push(clean);
          }
        };

        // Prioritize explicitly configured per-model entries (respecting enabled flag)
        const configuredList = p.models ?? [];
        const disabledIds = new Set<string>();
        for (const mc of configuredList) {
          if (mc.enabled === false) {
            disabledIds.add(mc.id.trim());
            continue;
          }
          add(mc.id, mc.capabilities);
        }

        // Ensure configured default / role / active models always appear
        add(p.default_model);
        if (roles?.primary_provider_id === p.id) add(roles.primary_model);
        if (roles?.light_provider_id === p.id) add(roles.light_model);
        if (roles?.quick_ask_provider_id === p.id) add(roles.quick_ask_model);
        if (active.providerId === p.id) add(active.modelId);

        for (const remote of providerModelsById[p.id] ?? []) {
          if (disabledIds.has(remote.id.trim())) continue;
          add(remote.id, remote.capabilities);
        }

        const providerLabel = p.name || p.id;
        const filteredModels = !q
          ? models
          : providerLabel.toLowerCase().includes(q)
          ? models
          : models.filter((m) => m.toLowerCase().includes(q));

        return {
          provider: p,
          label: providerLabel,
          models: filteredModels,
          capsByModel,
          loading: Boolean(fetchingProviderModels[p.id]),
        };
      })
      .filter((g) => g.models.length > 0 || g.loading || !q);
  }, [enabledProviders, providerModelsById, fetchingProviderModels, query, config, active]);

  // Resolve active model's thinking effort badge for the trigger pill
  const activeThinkingMeta = useMemo(() => {
    if (isACP || !active.modelId) {
      return { options: [] as CanonicalThinkingEffort[], effort: '' as CanonicalThinkingEffort | '' };
    }
    const prov =
      enabledProviders.find((p) => p.id === active.providerId) ??
      enabledProviders.find((p) =>
        (p.models ?? []).some((m) => m.id.toLowerCase() === active.modelId.toLowerCase())
      );
    const configuredCaps = prov?.models?.find(
      (m) => m.id.toLowerCase() === active.modelId.toLowerCase()
    )?.capabilities;
    const remoteCaps = prov
      ? (providerModelsById[prov.id] ?? []).find(
          (rm) => rm.id.toLowerCase() === active.modelId.toLowerCase()
        )?.capabilities
      : undefined;
    const caps = configuredCaps ?? remoteCaps;
    const options = resolveModelThinkingOptions(prov, active.modelId, caps);
    const effort = resolveEffectiveThinkingEffort(
      options,
      sessionThinkingEffort,
      caps?.thinking_effort
    );
    return { options, effort };
  }, [isACP, active, enabledProviders, providerModelsById, sessionThinkingEffort]);

  const anyLoading = enabledProviders.some((p) => fetchingProviderModels[p.id]);

  const handleRefreshAll = () => {
    for (const p of enabledProviders) {
      void fetchProviderModels(p.id, true);
    }
  };

  const handleSelectModel = async (
    providerId: string,
    modelId: string,
    thinkingEffort?: string
  ) => {
    setOpen(false);
    setHoveredThinking(null);
    setQuery('');
    const nextEffort = (thinkingEffort ?? '').trim();
    const curEffort = normalizeThinkingEffort(sessionThinkingEffort);
    if (
      active.providerId === providerId &&
      active.modelId === modelId &&
      normalizeThinkingEffort(nextEffort) === curEffort
    ) {
      return;
    }
    if (onSelectDraftModel) {
      onSelectDraftModel(providerId, modelId, nextEffort);
      return;
    }
    if (!sessionId) return;
    await setSessionModel(sessionId, providerId, modelId, nextEffort);
  };

  const handleSelectACPModel = async (modelId: string) => {
    setOpen(false);
    setQuery('');
    const clean = modelId.trim();
    if ((sessionModelOverride || '').trim() === clean) return;
    if (onSelectDraftModel) {
      onSelectDraftModel('', clean, '');
      return;
    }
    if (!sessionId) return;
    await setSessionModel(sessionId, '', clean, '');
  };

  const openThinkingSubmenuForRow = (
    el: HTMLElement,
    providerId: string,
    modelId: string,
    effortOptions: CanonicalThinkingEffort[],
    activeEffort: CanonicalThinkingEffort | '',
    isSelected: boolean
  ) => {
    clearHoverCloseTimer();
    const popEl = popoverRef.current;
    const rowRect = el.getBoundingClientRect();
    let topOffset = 0;
    let flipLeft = false;
    if (popEl) {
      const popRect = popEl.getBoundingClientRect();
      const estimatedHeight = 40 + effortOptions.length * 32 + 8;
      const clampedViewportTop = Math.max(
        12,
        Math.min(rowRect.top, window.innerHeight - 12 - estimatedHeight)
      );
      topOffset = Math.round(clampedViewportTop - popRect.top);
      flipLeft = popRect.right + 196 > window.innerWidth;
    }
    setHoveredThinking({
      providerId,
      modelId,
      effortOptions,
      activeEffort,
      isSelected,
      rowTopViewport: rowRect.top,
      topOffset,
      flipLeft,
    });
  };

  useLayoutEffect(() => {
    if (!hoveredThinking || !popoverRef.current || !submenuRef.current) return;
    const popRect = popoverRef.current.getBoundingClientRect();
    const subRect = submenuRef.current.getBoundingClientRect();
    const clampedViewportTop = Math.max(
      12,
      Math.min(hoveredThinking.rowTopViewport, window.innerHeight - 12 - subRect.height)
    );
    const exactTopOffset = Math.round(clampedViewportTop - popRect.top);
    const exactFlipLeft = popRect.right + subRect.width + 12 > window.innerWidth;
    if (
      Math.abs(exactTopOffset - hoveredThinking.topOffset) >= 1 ||
      exactFlipLeft !== hoveredThinking.flipLeft
    ) {
      setHoveredThinking((prev) =>
        prev
          ? {
              ...prev,
              topOffset: exactTopOffset,
              flipLeft: exactFlipLeft,
            }
          : prev
      );
    }
  }, [hoveredThinking]);

  const activeProviderName =
    enabledProviders.find((p) => p.id === active.providerId)?.name || active.providerId;

  const effectiveACPRaw = isACP
    ? (sessionModelOverride || '').trim() || (acpRuntime?.capabilities?.current_model || '').trim()
    : '';
  const parsedEffectiveACP = useMemo(
    () => (effectiveACPRaw ? parseACPModelEntry(effectiveACPRaw) : null),
    [effectiveACPRaw]
  );

  const triggerLabel = isACP
    ? parsedEffectiveACP?.model || t('runtimes.defaultModelLabel')
    : active.modelId || t('chat.noModelConfigured');

  const acpFooterProviderLabel =
    parsedEffectiveACP?.provider
      ? formatACPProviderLabel(parsedEffectiveACP.provider)
      : acpRuntime?.name || '';

  const triggerEffortLabel =
    !isACP && activeThinkingMeta.options.length > 0 && activeThinkingMeta.effort
      ? formatThinkingEffortLabel(activeThinkingMeta.effort)
      : '';

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          title={t('chat.switchModelHint')}
          className={`inline-flex items-center gap-1.5 rounded-lg text-xs text-ink-secondary hover:bg-hover hover:text-ink transition-colors truncate ${
            compact ? 'px-1.5 py-0.5 max-w-[230px]' : 'px-2 py-1 max-w-[300px]'
          }`}
        >
          <Cpu className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
          <span className="truncate font-mono">{triggerLabel}</span>
          {triggerEffortLabel && (
            <span className="shrink-0 text-[11px] font-mono text-ink-muted">
              {triggerEffortLabel}
            </span>
          )}
          <ChevronDown className="h-3 w-3 shrink-0 text-ink-muted" />
        </button>
      </PopoverTrigger>

      <PopoverContent
        ref={popoverRef}
        side={side}
        align={align}
        className="w-[348px] p-0 overflow-visible relative"
      >
        <div className="rounded-xl overflow-hidden">
          {isACP ? (
            <>
              <div className="flex items-center gap-1.5 border-b border-hairline p-2">
                <div className="relative flex-1">
                  <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-ink-muted" />
                  <Input
                    value={query}
                    onChange={(e) => setQuery(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter' && query.trim()) {
                        e.preventDefault();
                        void handleSelectACPModel(query.trim());
                      }
                    }}
                    placeholder={
                      hasACPProviderGroups
                        ? t('chat.searchModels')
                        : t('runtimes.acpModelSearchPlaceholder')
                    }
                    className={`h-8 pl-8 text-xs bg-canvas ${hasACPProviderGroups ? '' : 'font-mono'}`}
                  />
                </div>
                <button
                  type="button"
                  onClick={() => void handleProbeACPModels()}
                  disabled={probingACP}
                  title={t('runtimes.probeBtn')}
                  className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-hairline bg-canvas text-ink-muted hover:text-ink hover:border-hairline-strong disabled:opacity-40 transition-colors"
                >
                  <RefreshCw className={`h-3.5 w-3.5 ${probingACP ? 'animate-spin' : ''}`} />
                </button>
              </div>

              {hasACPProviderGroups ? (
                <div className="max-h-72 overflow-y-auto p-1.5 space-y-2.5">
                  {acpGroupedModels.length === 0 ? (
                    <div className="px-3 py-5 text-center text-xs text-ink-muted">
                      {t('common.none')}
                    </div>
                  ) : (
                    acpGroupedModels.map((group) => (
                      <div
                        key={group.providerId}
                        className="pt-2 first:pt-0 border-t border-hairline/70 first:border-t-0"
                      >
                        <div className="flex items-center justify-between gap-2 rounded-md border border-hairline/70 bg-rail dark:bg-white/[0.055] px-2 py-1 select-none">
                          <div className="flex items-center gap-1.5 min-w-0">
                            <Server className="h-3 w-3 shrink-0 text-brand/85 dark:text-brand-ink/85" />
                            <span className="truncate text-[11px] font-semibold tracking-wide text-ink-secondary">
                              {group.label}
                            </span>
                          </div>
                          <span className="shrink-0 rounded-full border border-hairline bg-canvas/90 dark:bg-black/30 px-1.5 py-px font-mono text-[10px] leading-tight text-ink-muted">
                            {group.items.length}
                          </span>
                        </div>
                        <div className="mt-1 ml-2.5 border-l-2 border-hairline pl-2 space-y-0.5">
                          {group.items.map((item) => {
                            const isSelected = effectiveACPRaw === item.raw;
                            return (
                              <button
                                key={item.raw}
                                type="button"
                                onClick={() => void handleSelectACPModel(item.raw)}
                                className={`flex w-full items-center justify-between gap-2 rounded-lg px-2 py-1.5 text-left text-xs transition-colors ${
                                  isSelected
                                    ? 'bg-active text-ink font-medium'
                                    : 'text-ink-secondary hover:bg-hover hover:text-ink'
                                }`}
                              >
                                <span className="truncate font-mono flex-1">{item.model}</span>
                                {isSelected && <Check className="h-3.5 w-3.5 shrink-0 text-ink" />}
                              </button>
                            );
                          })}
                        </div>
                      </div>
                    ))
                  )}

                  {query.trim() && !acpAvailableModels.includes(query.trim()) && (
                    <button
                      type="button"
                      onClick={() => void handleSelectACPModel(query.trim())}
                      className="flex w-full items-center justify-between gap-2 rounded-lg border border-amber-500/30 bg-amber-500/[0.08] px-2.5 py-1.5 text-left font-mono text-xs text-amber-700 dark:text-amber-300 hover:bg-amber-500/15 transition-colors"
                    >
                      <span className="truncate">
                        {t('runtimes.useCustomModel', { model: query.trim() })}
                      </span>
                    </button>
                  )}
                </div>
              ) : (
                <div className="max-h-72 overflow-y-auto p-1.5 space-y-1">
                  <button
                    type="button"
                    onClick={() => void handleSelectACPModel('')}
                    className={`flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs transition-colors ${
                      !(sessionModelOverride || '').trim()
                        ? 'bg-active text-ink font-medium'
                        : 'text-ink-secondary hover:bg-hover hover:text-ink'
                    }`}
                  >
                    <span className="truncate">{t('runtimes.defaultModelLabel')}</span>
                    {!(sessionModelOverride || '').trim() && <Check className="h-3.5 w-3.5 shrink-0" />}
                  </button>

                  {acpAvailableModels.map((modelId) => {
                    const isSelected = (sessionModelOverride || '').trim() === modelId;
                    return (
                      <button
                        key={modelId}
                        type="button"
                        onClick={() => void handleSelectACPModel(modelId)}
                        className={`flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left font-mono text-xs transition-colors ${
                          isSelected
                            ? 'bg-active text-ink font-medium'
                            : 'text-ink-secondary hover:bg-hover hover:text-ink'
                        }`}
                      >
                        <span className="truncate flex-1">{modelId}</span>
                        {isSelected && <Check className="h-3.5 w-3.5 shrink-0 text-ink" />}
                      </button>
                    );
                  })}

                  {query.trim() && !acpAvailableModels.includes(query.trim()) && (
                    <button
                      type="button"
                      onClick={() => void handleSelectACPModel(query.trim())}
                      className="flex w-full items-center justify-between gap-2 rounded-lg border border-amber-500/30 bg-amber-500/[0.08] px-2.5 py-1.5 text-left font-mono text-xs text-amber-700 dark:text-amber-300 hover:bg-amber-500/15 transition-colors"
                    >
                      <span className="truncate">
                        {t('runtimes.useCustomModel', { model: query.trim() })}
                      </span>
                    </button>
                  )}
                </div>
              )}

              <div className="border-t border-hairline p-1.5 bg-elevated/40">
                <button
                  type="button"
                  onClick={() => {
                    setOpen(false);
                    openSettingsTab('agent_runtimes');
                  }}
                  className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-xs text-ink-secondary hover:bg-hover hover:text-ink transition-colors"
                >
                  <Settings2 className="h-3.5 w-3.5 text-ink-muted" />
                  <span>{t('runtimes.manageInSettings')}</span>
                  {acpFooterProviderLabel && (
                    <span className="ml-auto font-mono text-[11px] text-ink-muted truncate max-w-[130px]">
                      {acpFooterProviderLabel}
                    </span>
                  )}
                </button>
              </div>
            </>
          ) : (
            <>
              {/* Header: Search + Refresh */}
              <div className="flex items-center gap-1.5 border-b border-hairline p-2">
                <div className="relative flex-1">
                  <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-ink-muted" />
                  <Input
                    value={query}
                    onChange={(e) => setQuery(e.target.value)}
                    placeholder={t('chat.searchModels')}
                    className="h-8 pl-8 text-xs bg-canvas"
                  />
                </div>
                <button
                  type="button"
                  onClick={handleRefreshAll}
                  disabled={anyLoading || enabledProviders.length === 0}
                  title={t('settings.models.fetchModelsBtn')}
                  className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-hairline bg-canvas text-ink-muted hover:text-ink hover:border-hairline-strong disabled:opacity-40 transition-colors"
                >
                  <RefreshCw className={`h-3.5 w-3.5 ${anyLoading ? 'animate-spin' : ''}`} />
                </button>
              </div>

              {/* Grouped Provider -> Model List */}
              <div
                className="max-h-72 overflow-y-auto p-1.5 space-y-2.5"
                onScroll={() => setHoveredThinking(null)}
              >
                {enabledProviders.length === 0 ? (
                  <div className="px-3 py-6 text-center space-y-2">
                    <p className="text-xs text-ink-muted">{t('settings.models.noProviders')}</p>
                  </div>
                ) : groups.length === 0 ? (
                  <div className="px-3 py-5 text-center text-xs text-ink-muted">
                    {t('common.none')}
                  </div>
                ) : (
                  groups.map((group) => (
                    <div
                      key={group.provider.id}
                      className="pt-2 first:pt-0 border-t border-hairline/70 first:border-t-0"
                    >
                      <div className="flex items-center justify-between gap-2 rounded-md border border-hairline/70 bg-rail dark:bg-white/[0.055] px-2 py-1 select-none">
                        <div className="flex items-center gap-1.5 min-w-0">
                          <Server className="h-3 w-3 shrink-0 text-brand/85 dark:text-brand-ink/85" />
                          <span className="truncate text-[11px] font-semibold tracking-wide text-ink-secondary">
                            {group.label}
                          </span>
                        </div>
                        {group.loading ? (
                          <Loader2 className="h-3 w-3 animate-spin shrink-0 text-ink-muted" />
                        ) : (
                          <span className="shrink-0 rounded-full border border-hairline bg-canvas/90 dark:bg-black/30 px-1.5 py-px font-mono text-[10px] leading-tight text-ink-muted">
                            {group.models.length}
                          </span>
                        )}
                      </div>
                      <div className="mt-1 ml-2.5 border-l-2 border-hairline pl-2 space-y-0.5">
                        {group.models.length === 0 && !group.loading ? (
                          <div className="px-2 py-1 text-xs text-ink-muted/70">
                            {t('common.none')}
                          </div>
                        ) : (
                          group.models.map((modelId) => {
                            const isSelected =
                              active.modelId === modelId &&
                              (!active.providerId || active.providerId === group.provider.id);
                            const caps = group.capsByModel.get(modelId);
                            const ctx =
                              caps?.max_context || group.provider.capabilities?.max_context || 0;
                            const effortOptions = resolveModelThinkingOptions(
                              group.provider,
                              modelId,
                              caps
                            );
                            const supportsThinking = effortOptions.length > 0;
                            const rowEffort = supportsThinking
                              ? resolveEffectiveThinkingEffort(
                                  effortOptions,
                                  isSelected ? sessionThinkingEffort : undefined,
                                  caps?.thinking_effort
                                )
                              : '';
                            const rowEffortLabel = rowEffort
                              ? formatThinkingEffortLabel(rowEffort)
                              : '';
                            const isHoveredTarget =
                              hoveredThinking?.providerId === group.provider.id &&
                              hoveredThinking?.modelId === modelId;

                            return (
                              <button
                                key={`${group.provider.id}:${modelId}`}
                                type="button"
                                onMouseEnter={(e) => {
                                  if (supportsThinking) {
                                    openThinkingSubmenuForRow(
                                      e.currentTarget,
                                      group.provider.id,
                                      modelId,
                                      effortOptions,
                                      rowEffort,
                                      isSelected
                                    );
                                  } else {
                                    scheduleHoverClose();
                                  }
                                }}
                                onMouseLeave={() => {
                                  if (supportsThinking) {
                                    scheduleHoverClose();
                                  }
                                }}
                                onClick={(e) => {
                                  if (supportsThinking) {
                                    if (isSelected && !isHoveredTarget) {
                                      openThinkingSubmenuForRow(
                                        e.currentTarget,
                                        group.provider.id,
                                        modelId,
                                        effortOptions,
                                        rowEffort,
                                        isSelected
                                      );
                                      return;
                                    }
                                    void handleSelectModel(
                                      group.provider.id,
                                      modelId,
                                      rowEffort || effortOptions[0]
                                    );
                                  } else {
                                    void handleSelectModel(group.provider.id, modelId, '');
                                  }
                                }}
                                className={`flex w-full items-center justify-between gap-2 rounded-lg px-2 py-1.5 text-left text-xs transition-colors ${
                                  isSelected || isHoveredTarget
                                    ? 'bg-active text-ink font-medium'
                                    : 'text-ink-secondary hover:bg-hover hover:text-ink'
                                }`}
                              >
                                <div className="flex items-center gap-1.5 min-w-0 flex-1">
                                  <span className="truncate font-mono">{modelId}</span>
                                  {supportsThinking && rowEffortLabel && (
                                    <span className="shrink-0 font-mono text-[11px] font-normal text-ink-muted">
                                      {rowEffortLabel}
                                    </span>
                                  )}
                                </div>
                                <span className="flex items-center gap-1.5 shrink-0 text-[10px] text-ink-muted">
                                  {caps?.vision && <Eye className="h-3 w-3" />}
                                  {ctx > 0 && (
                                    <span className="font-mono">{formatTokenCount(ctx)}</span>
                                  )}
                                  {supportsThinking ? (
                                    <ChevronRight className="h-3.5 w-3.5 text-ink-muted" />
                                  ) : (
                                    isSelected && <Check className="h-3.5 w-3.5 text-ink" />
                                  )}
                                </span>
                              </button>
                            );
                          })
                        )}
                      </div>
                    </div>
                  ))
                )}
              </div>

              {/* Footer: Manage Providers shortcut */}
              <div className="border-t border-hairline p-1.5 bg-elevated/40 flex items-center justify-between gap-2">
                <button
                  type="button"
                  onClick={() => {
                    setOpen(false);
                    openSettingsTab('models');
                  }}
                  className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-xs text-ink-secondary hover:bg-hover hover:text-ink transition-colors"
                >
                  <Settings2 className="h-3.5 w-3.5 text-ink-muted" />
                  <span>{t('chat.manageProviders')}</span>
                  {activeProviderName && (
                    <span className="ml-auto font-mono text-[11px] text-ink-muted truncate max-w-[110px]">
                      {activeProviderName}
                    </span>
                  )}
                </button>
              </div>
            </>
          )}
        </div>

        {/* Floating Side Submenu: Thinking Effort (follows hovered row top edge, shifts up only if viewport bottom overflows) */}
        {!isACP && hoveredThinking && hoveredThinking.effortOptions.length > 0 && (
          <div
            ref={submenuRef}
            onMouseEnter={clearHoverCloseTimer}
            onMouseLeave={scheduleHoverClose}
            style={{ top: hoveredThinking.topOffset }}
            className={`absolute z-50 ${
              hoveredThinking.flipLeft ? 'right-full pr-1.5' : 'left-full pl-1.5'
            }`}
          >
            <div className="w-[172px] rounded-xl border border-hairline-strong bg-panel shadow-2xl overflow-hidden">
              <div className="flex items-center justify-between gap-1.5 border-b border-hairline px-3 py-2">
                <span className="text-[11px] font-medium text-ink-muted">
                  {t('settings.models.thinkingEffortPanelTitle')}
                </span>
                <span
                  title={t('settings.models.thinkingEffortPanelTip')}
                  className="text-ink-muted/80 hover:text-ink transition-colors"
                >
                  <Info className="h-3.5 w-3.5" />
                </span>
              </div>
              <div className="p-1 space-y-0.5">
                {hoveredThinking.effortOptions.map((lvl) => {
                  const isCurrent = hoveredThinking.activeEffort === lvl;
                  const label = formatThinkingEffortLabel(lvl);
                  return (
                    <button
                      key={lvl}
                      type="button"
                      onClick={() =>
                        void handleSelectModel(
                          hoveredThinking.providerId,
                          hoveredThinking.modelId,
                          lvl
                        )
                      }
                      className={`flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left font-mono text-xs transition-colors ${
                        isCurrent && hoveredThinking.isSelected
                          ? 'bg-active text-ink font-medium'
                          : isCurrent
                          ? 'text-ink hover:bg-hover'
                          : 'text-ink-secondary hover:bg-hover hover:text-ink'
                      }`}
                    >
                      <span className="truncate">{label}</span>
                      {isCurrent && hoveredThinking.isSelected ? (
                        <Check className="h-3.5 w-3.5 shrink-0 text-ink" />
                      ) : isCurrent ? (
                        <span className="h-1.5 w-1.5 rounded-full bg-ink-muted shrink-0" />
                      ) : null}
                    </button>
                  );
                })}
              </div>
            </div>
          </div>
        )}
      </PopoverContent>
    </Popover>
  );
};
