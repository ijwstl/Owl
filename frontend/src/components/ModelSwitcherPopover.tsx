import React, { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Check,
  ChevronDown,
  Cpu,
  Eye,
  Loader2,
  RefreshCw,
  Search,
  Settings2,
  Sparkles,
} from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type { ModelCapabilities } from '../types/owl';
import { formatTokenCount } from '../utils/format';
import { Popover, PopoverContent, PopoverTrigger } from './ui/popover';
import { Input } from './ui/input';

interface ModelSwitcherPopoverProps {
  sessionId?: string | null;
  runtimeId?: string;
  sessionModelOverride?: string;
  onSelectDraftModel?: (providerId: string, modelId: string) => void;
  compact?: boolean;
  side?: 'top' | 'bottom';
  align?: 'start' | 'end';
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

  const normalizedRuntimeId = (runtimeId || 'owl-native').trim() || 'owl-native';
  const acpRuntime = useMemo(
    () =>
      normalizedRuntimeId !== 'owl-native'
        ? agentRuntimes.find((r) => r.id === normalizedRuntimeId) ?? null
        : null,
    [agentRuntimes, normalizedRuntimeId]
  );
  const isACP = normalizedRuntimeId !== 'owl-native';

  const acpAvailableModels = useMemo(() => {
    const raw = acpRuntime?.capabilities?.available_models ?? [];
    const cur = acpRuntime?.capabilities?.current_model?.trim();
    const override = (sessionModelOverride || '').trim();
    const seen = new Set<string>();
    const list: string[] = [];
    const add = (m?: string) => {
      const c = (m || '').trim();
      if (!c || seen.has(c)) return;
      seen.add(c);
      list.push(c);
    };
    add(override);
    add(cur);
    for (const m of raw) add(m);
    const q = query.trim().toLowerCase();
    return q ? list.filter((m) => m.toLowerCase().includes(q)) : list;
  }, [acpRuntime, sessionModelOverride, query]);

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

  const anyLoading = enabledProviders.some((p) => fetchingProviderModels[p.id]);

  const handleRefreshAll = () => {
    for (const p of enabledProviders) {
      void fetchProviderModels(p.id, true);
    }
  };

  const handleSelectModel = async (providerId: string, modelId: string) => {
    setOpen(false);
    setQuery('');
    if (active.providerId === providerId && active.modelId === modelId) return;
    if (onSelectDraftModel) {
      onSelectDraftModel(providerId, modelId);
      return;
    }
    if (!sessionId) return;
    await setSessionModel(sessionId, providerId, modelId);
  };

  const handleSelectACPModel = async (modelId: string) => {
    setOpen(false);
    setQuery('');
    const clean = modelId.trim();
    if ((sessionModelOverride || '').trim() === clean) return;
    if (onSelectDraftModel) {
      onSelectDraftModel('', clean);
      return;
    }
    if (!sessionId) return;
    await setSessionModel(sessionId, '', clean);
  };

  const activeProviderName =
    enabledProviders.find((p) => p.id === active.providerId)?.name || active.providerId;

  const triggerLabel = isACP
    ? (sessionModelOverride || '').trim() ||
      acpRuntime?.capabilities?.current_model ||
      t('runtimes.defaultModelLabel')
    : active.modelId || t('chat.noModelConfigured');

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          title={t('chat.switchModelHint')}
          className={`inline-flex items-center gap-1.5 rounded-lg text-xs text-ink-secondary hover:bg-hover hover:text-ink transition-colors truncate ${
            compact ? 'px-1.5 py-0.5 max-w-[200px]' : 'px-2 py-1 max-w-[260px]'
          }`}
        >
          <Cpu className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
          <span className="truncate font-mono">{triggerLabel}</span>
          <ChevronDown className="h-3 w-3 shrink-0 text-ink-muted" />
        </button>
      </PopoverTrigger>

      <PopoverContent side={side} align={align} className="w-[340px] p-0 overflow-hidden">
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
                  placeholder={t('runtimes.acpModelSearchPlaceholder')}
                  className="h-8 pl-8 text-xs bg-canvas font-mono"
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
                {acpRuntime?.name && (
                  <span className="ml-auto font-mono text-[11px] text-ink-muted truncate max-w-[110px]">
                    {acpRuntime.name}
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
        <div className="max-h-72 overflow-y-auto p-1.5 space-y-2">
          {enabledProviders.length === 0 ? (
            <div className="px-3 py-6 text-center space-y-2">
              <p className="text-xs text-ink-muted">{t('settings.models.noProviders')}</p>
            </div>
          ) : groups.length === 0 ? (
            <div className="px-3 py-5 text-center text-xs text-ink-muted">{t('common.none')}</div>
          ) : (
            groups.map((group) => (
              <div key={group.provider.id} className="space-y-0.5">
                <div className="flex items-center justify-between px-2.5 py-1 text-[11px] font-medium text-ink-muted">
                  <span className="truncate">{group.label}</span>
                  {group.loading ? (
                    <Loader2 className="h-3 w-3 animate-spin shrink-0" />
                  ) : (
                    <span className="font-mono opacity-70">{group.models.length}</span>
                  )}
                </div>
                {group.models.length === 0 && !group.loading ? (
                  <div className="px-2.5 py-1 text-xs text-ink-muted/70">
                    {t('common.none')}
                  </div>
                ) : (
                  group.models.map((modelId) => {
                    const isSelected =
                      active.modelId === modelId &&
                      (!active.providerId || active.providerId === group.provider.id);
                    const caps = group.capsByModel.get(modelId);
                    const ctx = caps?.max_context || group.provider.capabilities?.max_context || 0;
                    return (
                      <button
                        key={`${group.provider.id}:${modelId}`}
                        type="button"
                        onClick={() => void handleSelectModel(group.provider.id, modelId)}
                        className={`flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left font-mono text-xs transition-colors ${
                          isSelected
                            ? 'bg-active text-ink font-medium'
                            : 'text-ink-secondary hover:bg-hover hover:text-ink'
                        }`}
                      >
                        <span className="truncate flex-1">{modelId}</span>
                        <span className="flex items-center gap-1 shrink-0 text-[10px] text-ink-muted">
                          {caps?.vision && <Eye className="h-3 w-3" />}
                          {caps?.reasoning && <Sparkles className="h-3 w-3" />}
                          {ctx > 0 && <span>{formatTokenCount(ctx)}</span>}
                          {isSelected && <Check className="h-3.5 w-3.5 text-ink ml-0.5" />}
                        </span>
                      </button>
                    );
                  })
                )}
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
      </PopoverContent>
    </Popover>
  );
};
