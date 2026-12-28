import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Activity,
  Check,
  Edit3,
  Plus,
  HelpCircle,
  KeyRound,
  Trash2,
  Lock,
  CheckCircle2,
  X,
  XCircle,
  Save,
  RefreshCw,
  Loader2,
  Search,
  Database,
  ChevronDown,
  ChevronRight,
  SlidersHorizontal,
  Eye,
  Sparkles,
  Wrench,
  Star,
  Radar,
} from 'lucide-react';
import { owlApi } from '../../api/client';
import { useOwlStore } from '../../store/useOwlStore';
import type {
  CanonicalThinkingEffort,
  ModelCapabilities,
  ModelConfig,
  ModelProbeResult,
  ModelProviderConfig,
  ModelProviderView,
  ModelRoles,
  ProviderTestResult,
  RemoteModelMeta,
  RetrievalStats,
  ThinkingEffort,
} from '../../types/owl';
import { formatTokenCount, isPathLocked } from '../../utils/format';
import { Button } from '../../components/ui/button';
import { Input } from '../../components/ui/input';
import { Badge } from '../../components/ui/badge';
import { Switch } from '../../components/ui/switch';
import { SimpleSelect } from '../../components/ui/select';
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '../../components/ui/tooltip';
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '../../components/ui/dialog';

import {
  PROVIDER_PRESETS,
  THINKING_EFFORT_LEVELS,
  formatThinkingEffortLabel,
  matchBuiltinModelPreset,
  normalizeThinkingEffort,
  normalizeThinkingEffortOptions,
  resolveEffectiveThinkingEffort,
  resolveModelThinkingOptions,
  type ProviderPreset,
  type ProviderPresetCategory,
} from '../../utils/providerPresets';

const CONTEXT_PRESETS = [
  { label: '32K', value: 32000 },
  { label: '128K', value: 128000 },
  { label: '200K', value: 200000 },
  { label: '400K', value: 400000 },
  { label: '1M', value: 1000000 },
  { label: '2M', value: 2000000 },
];

function stripProviderViewFields(p: ModelProviderView): ModelProviderConfig {
  return {
    id: p.id,
    name: p.name,
    protocol: p.protocol,
    base_url: p.base_url,
    proxy_url: p.proxy_url,
    extra_headers: p.extra_headers,
    default_model: p.default_model,
    capabilities: p.capabilities,
    models: p.models,
    enabled: p.enabled,
  };
}

function mergeProviderModelList(
  configured: ModelConfig[] | undefined,
  remote: RemoteModelMeta[] | undefined,
  fallbackCaps: ModelCapabilities
): { configured: ModelConfig[]; unconfiguredRemote: RemoteModelMeta[] } {
  const cfgList = configured ?? [];
  const cfgById = new Map<string, ModelConfig>();
  for (const m of cfgList) {
    cfgById.set(m.id.toLowerCase(), m);
  }
  const unconfiguredRemote: RemoteModelMeta[] = [];
  for (const r of remote ?? []) {
    if (!cfgById.has(r.id.toLowerCase())) {
      unconfiguredRemote.push({
        ...r,
        capabilities: r.capabilities ?? fallbackCaps,
      });
    }
  }
  return { configured: cfgList, unconfiguredRemote };
}

interface ModelPickerFieldProps {
  value: string;
  onChange: (val: string) => void;
  models: RemoteModelMeta[];
  loading?: boolean;
  disabled?: boolean;
  placeholder?: string;
}

const ModelPickerField: React.FC<ModelPickerFieldProps> = ({
  value,
  onChange,
  models,
  loading,
  disabled,
  placeholder,
}) => {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [filter, setFilter] = useState('');
  const containerRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    const onDocClick = (e: MouseEvent) => {
      if (containerRef.current && !containerRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    document.addEventListener('mousedown', onDocClick);
    return () => document.removeEventListener('mousedown', onDocClick);
  }, []);

  const filtered = useMemo(() => {
    const q = filter.trim().toLowerCase();
    if (!q) return models;
    return models.filter(
      (m) => m.id.toLowerCase().includes(q) || (m.name?.toLowerCase().includes(q) ?? false)
    );
  }, [models, filter]);

  return (
    <div ref={containerRef} className="relative">
      <div className="relative">
        <Input
          disabled={disabled}
          value={value}
          onFocus={() => models.length > 0 && setOpen(true)}
          onChange={(e) => {
            onChange(e.target.value);
            if (models.length > 0) setOpen(true);
          }}
          placeholder={placeholder || t('settings.models.selectOrTypeModel')}
          className="font-mono pr-8"
        />
        {loading && (
          <Loader2 className="pointer-events-none absolute right-2.5 top-1/2 h-4 w-4 -translate-y-1/2 animate-spin text-ink-muted" />
        )}
      </div>

      {open && models.length > 0 && !disabled && (
        <div className="absolute left-0 right-0 top-full mt-1 z-40 rounded-xl border border-hairline-strong bg-panel shadow-2xl overflow-hidden">
          {models.length > 8 && (
            <div className="border-b border-hairline p-2">
              <div className="relative">
                <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-ink-muted" />
                <Input
                  value={filter}
                  onChange={(e) => setFilter(e.target.value)}
                  placeholder={t('settings.models.searchModelsPlaceholder')}
                  className="h-8 pl-8 text-xs font-mono"
                />
              </div>
            </div>
          )}
          <div className="max-h-56 overflow-y-auto p-1">
            {filtered.length === 0 ? (
              <div className="px-3 py-2 text-xs text-ink-muted">{t('common.none')}</div>
            ) : (
              filtered.map((m) => (
                <button
                  key={m.id}
                  type="button"
                  onMouseDown={(e) => {
                    e.preventDefault();
                    onChange(m.id);
                    setOpen(false);
                    setFilter('');
                  }}
                  className={`flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left font-mono text-xs transition-colors ${
                    value === m.id
                      ? 'bg-active text-ink font-medium'
                      : 'text-ink-secondary hover:bg-hover hover:text-ink'
                  }`}
                >
                  <span className="truncate">{m.id}</span>
                  {m.capabilities?.max_context ? (
                    <span className="text-[10px] text-ink-muted shrink-0">
                      {formatTokenCount(m.capabilities.max_context)}
                    </span>
                  ) : null}
                </button>
              ))
            )}
          </div>
        </div>
      )}
    </div>
  );
};

interface ThinkingEffortMultiSelectProps {
  selected: CanonicalThinkingEffort[];
  onChange: (next: CanonicalThinkingEffort[]) => void;
  presetOptions?: CanonicalThinkingEffort[];
  disabled?: boolean;
}

const ThinkingEffortMultiSelect: React.FC<ThinkingEffortMultiSelectProps> = ({
  selected,
  onChange,
  presetOptions = [],
  disabled = false,
}) => {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState('');
  const containerRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    const onDocMouseDown = (e: MouseEvent) => {
      if (containerRef.current && !containerRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    document.addEventListener('mousedown', onDocMouseDown);
    return () => document.removeEventListener('mousedown', onDocMouseDown);
  }, []);

  const selectedSet = useMemo(() => new Set(selected), [selected]);
  const filteredLevels = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return THINKING_EFFORT_LEVELS;
    return THINKING_EFFORT_LEVELS.filter((lvl) => lvl.includes(q));
  }, [search]);

  const toggleLevel = (lvl: CanonicalThinkingEffort) => {
    if (disabled) return;
    if (selectedSet.has(lvl)) {
      onChange(selected.filter((item) => item !== lvl));
    } else {
      onChange(normalizeThinkingEffortOptions([...selected, lvl]));
    }
  };

  return (
    <div ref={containerRef} className="relative">
      <div
        role="button"
        tabIndex={disabled ? -1 : 0}
        onClick={() => !disabled && setOpen((prev) => !prev)}
        onKeyDown={(e) => {
          if (!disabled && (e.key === 'Enter' || e.key === ' ')) {
            e.preventDefault();
            setOpen((prev) => !prev);
          }
        }}
        className={`flex min-h-[36px] w-full flex-wrap items-center gap-1.5 rounded-lg border border-hairline bg-canvas px-2.5 py-1.5 text-xs transition-colors ${
          disabled
            ? 'opacity-50 cursor-not-allowed'
            : 'cursor-pointer hover:border-hairline-strong focus:outline-none focus:border-hairline-strong'
        }`}
      >
        {selected.length === 0 ? (
          <span className="text-ink-muted flex-1 truncate">
            {t('settings.models.thinkingEffortOptionsEmpty')}
          </span>
        ) : (
          <div className="flex flex-1 flex-wrap items-center gap-1">
            {selected.map((lvl) => (
              <span
                key={lvl}
                className="inline-flex items-center gap-1 rounded-md border border-hairline bg-elevated px-1.5 py-0.5 font-mono text-[11px] text-ink"
              >
                <span>{lvl}</span>
                {!disabled && (
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      toggleLevel(lvl);
                    }}
                    className="rounded text-ink-muted hover:text-ink"
                    aria-label={`Remove ${lvl}`}
                  >
                    <X className="h-2.5 w-2.5" />
                  </button>
                )}
              </span>
            ))}
          </div>
        )}
        <ChevronDown
          className={`h-3.5 w-3.5 shrink-0 text-ink-muted transition-transform ${
            open ? 'rotate-180' : ''
          }`}
        />
      </div>

      {open && !disabled && (
        <div className="absolute left-0 right-0 top-full mt-1 z-50 rounded-xl border border-hairline-strong bg-panel shadow-2xl overflow-hidden">
          <div className="border-b border-hairline p-2">
            <div className="relative">
              <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-ink-muted" />
              <Input
                autoFocus
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder={t('settings.models.thinkingEffortSearchPlaceholder')}
                className="h-8 pl-8 text-xs bg-canvas"
              />
            </div>
          </div>

          <div className="max-h-56 overflow-y-auto p-1 space-y-0.5">
            {filteredLevels.length === 0 ? (
              <div className="px-3 py-2 text-xs text-ink-muted">{t('common.none')}</div>
            ) : (
              filteredLevels.map((lvl) => {
                const checked = selectedSet.has(lvl);
                return (
                  <button
                    key={lvl}
                    type="button"
                    onClick={() => toggleLevel(lvl)}
                    className={`flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs transition-colors ${
                      checked
                        ? 'bg-active text-ink font-medium'
                        : 'text-ink-secondary hover:bg-hover hover:text-ink'
                    }`}
                  >
                    <span className="font-mono truncate">{lvl}</span>
                    {checked && <Check className="h-3.5 w-3.5 shrink-0 text-ink" />}
                  </button>
                );
              })
            )}
          </div>

          <div className="flex items-center justify-between gap-2 border-t border-hairline bg-elevated/40 px-2.5 py-1.5 text-[11px]">
            <button
              type="button"
              onClick={() => onChange([])}
              disabled={selected.length === 0}
              className="text-ink-muted hover:text-ink disabled:opacity-40 transition-colors"
            >
              {t('settings.models.thinkingEffortClear')}
            </button>
            {presetOptions.length > 0 && (
              <button
                type="button"
                onClick={() => onChange(normalizeThinkingEffortOptions(presetOptions))}
                className="text-ink-secondary hover:text-ink transition-colors"
              >
                {t('settings.models.thinkingEffortRestorePreset')} ({presetOptions.length})
              </button>
            )}
          </div>
        </div>
      )}
    </div>
  );
};

export const ModelsSettingsTab: React.FC = () => {
  const { t } = useTranslation();
  const config = useOwlStore((s) => s.config);
  const refreshConfig = useOwlStore((s) => s.refreshConfig);
  const setProviderModelsCache = useOwlStore((s) => s.setProviderModelsCache);
  const pushToast = useOwlStore((s) => s.pushToast);

  const [providers, setProviders] = useState<ModelProviderView[]>([]);
  const [loading, setLoading] = useState(false);
  const [testResults, setTestResults] = useState<Record<string, ProviderTestResult>>({});
  const [testingId, setTestingId] = useState<string | null>(null);

  // Expanded provider model drawers & per-provider search filter
  const [expandedProviders, setExpandedProviders] = useState<Record<string, boolean>>({});
  const [modelSearchByProvider, setModelSearchByProvider] = useState<Record<string, string>>({});
  const [customModelInputByProvider, setCustomModelInputByProvider] = useState<
    Record<string, string>
  >({});

  // Per-provider discovered remote models cache (populated via GET /models)
  const [modelsByProvider, setModelsByProvider] = useState<Record<string, RemoteModelMeta[]>>({});
  const [fetchingProviderId, setFetchingProviderId] = useState<string | null>(null);
  const [probingModelKey, setProbingModelKey] = useState<string | null>(null);
  const [mutatingProviderId, setMutatingProviderId] = useState<string | null>(null);

  // Per-model config editor modal state
  const [editingModelTarget, setEditingModelTarget] = useState<{
    provider: ModelProviderView;
    model: ModelConfig;
    isDefault: boolean;
  } | null>(null);
  const [modelProbeResult, setModelProbeResult] = useState<ModelProbeResult | null>(null);
  const [probingInModal, setProbingInModal] = useState(false);
  const [savingModelConfig, setSavingModelConfig] = useState(false);

  // Roles form
  const [roles, setRoles] = useState<ModelRoles>({
    primary_provider_id: '',
    primary_model: '',
    light_provider_id: '',
    light_model: '',
    quick_ask_provider_id: '',
    quick_ask_model: '',
    embedding_provider_id: '',
    embedding_model: '',
  });
  const [savingRoles, setSavingRoles] = useState(false);

  // Hybrid retrieval live status & vector backfill
  const [retrievalStats, setRetrievalStats] = useState<RetrievalStats | null>(null);
  const [reindexing, setReindexing] = useState(false);

  // Add/Edit Provider Dialog state
  const [showProviderModal, setShowProviderModal] = useState(false);
  const [editingExisting, setEditingExisting] = useState(false);
  const [draft, setDraft] = useState<ModelProviderConfig>({
    id: '',
    name: '',
    protocol: 'openai_compatible',
    base_url: 'https://api.openai.com/v1',
    proxy_url: '',
    default_model: '',
    capabilities: { tool_calling: true, vision: false, reasoning: false, max_context: 128000 },
    models: [],
    enabled: true,
  });
  const [draftApiKey, setDraftApiKey] = useState('');
  const [draftModels, setDraftModels] = useState<RemoteModelMeta[]>([]);
  const [fetchingDraftModels, setFetchingDraftModels] = useState(false);
  const [draftFetchError, setDraftFetchError] = useState<string | null>(null);
  const [savingProvider, setSavingProvider] = useState(false);
  const [presetCategory, setPresetCategory] = useState<'all' | ProviderPresetCategory>('all');
  const [selectedPresetKey, setSelectedPresetKey] = useState<string | null>(null);
  const [seedPresetModels, setSeedPresetModels] = useState(true);

  // Standalone Update Key Dialog
  const [keyTargetId, setKeyTargetId] = useState<string | null>(null);
  const [keyInput, setKeyInput] = useState('');
  const [savingKey, setSavingKey] = useState(false);

  const lockedPaths = config?.locked_paths ?? [];
  const modelsLocked =
    isPathLocked(lockedPaths, 'models') ||
    isPathLocked(lockedPaths, 'models.allow_custom_providers') ||
    config?.models?.allow_custom_providers === false;
  const rolesLocked = isPathLocked(lockedPaths, 'models.roles');
  const defaultCtxFallback = config?.runtime?.default_max_context_tokens || 128000;

  const fetchSavedProviderModels = useCallback(
    async (providerId: string, silent = true) => {
      if (!providerId) return;
      setFetchingProviderId(providerId);
      try {
        const list = await owlApi.listProviderModels(providerId);
        setModelsByProvider((prev) => ({ ...prev, [providerId]: list }));
        setProviderModelsCache(providerId, list);
        if (!silent) {
          pushToast({
            level: 'success',
            title: t('settings.models.fetchedModelsCount', { count: list.length }),
          });
        }
      } catch (err) {
        if (!silent) {
          pushToast({
            level: 'error',
            title: t('settings.models.fetchModelsFailed', {
              error: err instanceof Error ? err.message : String(err),
            }),
          });
        }
      } finally {
        setFetchingProviderId((cur) => (cur === providerId ? null : cur));
      }
    },
    [pushToast, setProviderModelsCache, t]
  );

  const loadProviders = useCallback(async () => {
    setLoading(true);
    try {
      const list = await owlApi.listModelProviders();
      setProviders(list);
      // Auto-expand the first enabled provider on initial load for immediate discoverability
      setExpandedProviders((prev) => {
        if (Object.keys(prev).length > 0 || list.length === 0) return prev;
        return { [list[0].id]: true };
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.loadSessionFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setLoading(false);
    }
  }, [pushToast, t]);

  const loadRetrievalStats = useCallback(async () => {
    try {
      const st = await owlApi.getRetrievalStats();
      setRetrievalStats(st);
    } catch {
      // ignore if offline
    }
  }, []);

  useEffect(() => {
    void loadProviders();
    void loadRetrievalStats();
  }, [loadProviders, loadRetrievalStats, config?.models?.providers]);

  useEffect(() => {
    if (config?.models?.roles) {
      setRoles({
        primary_provider_id: config.models.roles.primary_provider_id ?? '',
        primary_model: config.models.roles.primary_model ?? '',
        light_provider_id: config.models.roles.light_provider_id ?? '',
        light_model: config.models.roles.light_model ?? '',
        quick_ask_provider_id: config.models.roles.quick_ask_provider_id ?? '',
        quick_ask_model: config.models.roles.quick_ask_model ?? '',
        embedding_provider_id: config.models.roles.embedding_provider_id ?? '',
        embedding_model: config.models.roles.embedding_model ?? '',
      });
    }
  }, [config]);

  // Auto-fetch models for expanded providers (when they have credentials or use local Ollama)
  useEffect(() => {
    for (const p of providers) {
      const isExpanded = Boolean(expandedProviders[p.id]);
      const isRoleBound =
        roles.primary_provider_id === p.id ||
        roles.light_provider_id === p.id ||
        roles.quick_ask_provider_id === p.id ||
        roles.embedding_provider_id === p.id;
      if (
        (isExpanded || isRoleBound) &&
        modelsByProvider[p.id] === undefined &&
        (p.has_api_key || p.protocol === 'ollama')
      ) {
        void fetchSavedProviderModels(p.id, true);
      }
    }
  }, [
    expandedProviders,
    providers,
    modelsByProvider,
    roles.primary_provider_id,
    roles.light_provider_id,
    roles.quick_ask_provider_id,
    roles.embedding_provider_id,
    fetchSavedProviderModels,
  ]);

  const persistProviderUpdate = useCallback(
    async (updated: ModelProviderConfig, toastTitle?: string) => {
      setMutatingProviderId(updated.id);
      try {
        await owlApi.upsertModelProvider(updated);
        await Promise.all([loadProviders(), refreshConfig()]);
        if (toastTitle) {
          pushToast({ level: 'success', title: toastTitle });
        }
      } catch (err) {
        pushToast({
          level: 'error',
          title: t('toasts.configFailed'),
          description: err instanceof Error ? err.message : String(err),
        });
      } finally {
        setMutatingProviderId((cur) => (cur === updated.id ? null : cur));
      }
    },
    [loadProviders, pushToast, refreshConfig, t]
  );

  const handleToggleProviderEnabled = (p: ModelProviderView, enabled: boolean) => {
    const base = stripProviderViewFields(p);
    void persistProviderUpdate({ ...base, enabled });
  };

  const handleAddModelToProvider = (p: ModelProviderView, meta: RemoteModelMeta | string) => {
    const id = (typeof meta === 'string' ? meta : meta.id).trim();
    if (!id) return;
    const base = stripProviderViewFields(p);
    const existing = base.models ?? [];
    if (existing.some((m) => m.id.toLowerCase() === id.toLowerCase())) {
      return;
    }
    const presetMatch = matchBuiltinModelPreset(base, id);
    const remoteCaps = typeof meta !== 'string' ? meta.capabilities : undefined;
    const presetCaps = presetMatch?.capabilities;

    const matchedOptions = normalizeThinkingEffortOptions(
      Array.isArray(remoteCaps?.thinking_effort_options) && remoteCaps.thinking_effort_options.length > 0
        ? remoteCaps.thinking_effort_options
        : presetCaps?.thinking_effort_options
    );
    const defaultEffort = resolveEffectiveThinkingEffort(
      matchedOptions,
      undefined,
      remoteCaps?.thinking_effort || presetCaps?.thinking_effort
    );
    const caps: ModelCapabilities = {
      tool_calling:
        remoteCaps?.tool_calling ?? presetCaps?.tool_calling ?? base.capabilities?.tool_calling ?? true,
      vision: Boolean(remoteCaps?.vision || presetCaps?.vision || base.capabilities?.vision),
      reasoning: Boolean(
        remoteCaps?.reasoning ||
          presetCaps?.reasoning ||
          matchedOptions.some((lvl) => lvl !== 'none') ||
          base.capabilities?.reasoning
      ),
      max_context:
        remoteCaps?.max_context ||
        presetCaps?.max_context ||
        base.capabilities?.max_context ||
        defaultCtxFallback,
      ...(remoteCaps?.max_output_tokens || presetCaps?.max_output_tokens
        ? { max_output_tokens: remoteCaps?.max_output_tokens || presetCaps?.max_output_tokens }
        : {}),
      thinking_effort: defaultEffort,
      thinking_effort_options: matchedOptions,
    };
    const nextModels: ModelConfig[] = [
      ...existing,
      {
        id,
        name: (typeof meta !== 'string' ? meta.name : undefined) || presetMatch?.name || id,
        enabled: true,
        capabilities: caps,
      },
    ];
    void persistProviderUpdate(
      {
        ...base,
        default_model: base.default_model || id,
        models: nextModels,
      },
      t('settings.models.modelAddedToast', { model: id })
    );
  };

  const handleToggleModelEnabled = (p: ModelProviderView, modelId: string, enabled: boolean) => {
    const base = stripProviderViewFields(p);
    const nextModels = (base.models ?? []).map((m) =>
      m.id === modelId ? { ...m, enabled } : m
    );
    void persistProviderUpdate({ ...base, models: nextModels });
  };

  const handleSetDefaultModel = (p: ModelProviderView, modelId: string) => {
    const base = stripProviderViewFields(p);
    void persistProviderUpdate(
      { ...base, default_model: modelId },
      t('settings.models.defaultModelUpdated', { model: modelId })
    );
  };

  const handleRemoveModel = (p: ModelProviderView, modelId: string) => {
    const base = stripProviderViewFields(p);
    const nextModels = (base.models ?? []).filter((m) => m.id !== modelId);
    const nextDefault =
      base.default_model === modelId ? nextModels[0]?.id ?? '' : base.default_model;
    void persistProviderUpdate({
      ...base,
      default_model: nextDefault,
      models: nextModels,
    });
  };

  const handleQuickChangeThinkingEffort = (
    p: ModelProviderView,
    model: ModelConfig,
    effortValue: string
  ) => {
    const base = stripProviderViewFields(p);
    const nextEffort = normalizeThinkingEffort(effortValue) as ThinkingEffort;
    const resolvedOptions = resolveModelThinkingOptions(p, model.id, model.capabilities);
    const nextModels = (base.models ?? []).map((m) =>
      m.id.toLowerCase() === model.id.toLowerCase()
        ? {
            ...m,
            capabilities: {
              ...m.capabilities,
              thinking_effort: nextEffort,
              thinking_effort_options: resolvedOptions,
              reasoning:
                nextEffort && nextEffort !== 'none'
                  ? true
                  : m.capabilities.reasoning,
            },
          }
        : m
    );
    void persistProviderUpdate(
      { ...base, models: nextModels },
      t('settings.models.modelConfigSaved', { model: model.id })
    );
  };

  const handleQuickProbeModel = async (p: ModelProviderView, model: ModelConfig) => {
    const key = `${p.id}:${model.id}`;
    setProbingModelKey(key);
    try {
      const res = await owlApi.probeModel({
        provider_id: p.id,
        model_id: model.id,
      });
      const base = stripProviderViewFields(p);
      const nextCaps: ModelCapabilities = {
        ...model.capabilities,
        vision: res.vision,
        reasoning: res.detected_by === 'ollama_show' ? res.reasoning : model.capabilities.reasoning || res.reasoning,
        tool_calling:
          res.detected_by === 'ollama_show' ? res.tool_calling : model.capabilities.tool_calling,
        max_context:
          res.detected_by === 'ollama_show' && res.max_context
            ? res.max_context
            : model.capabilities.max_context || res.max_context || defaultCtxFallback,
      };
      const existing = base.models ?? [];
      const found = existing.some((m) => m.id.toLowerCase() === model.id.toLowerCase());
      const nextModels = found
        ? existing.map((m) =>
            m.id.toLowerCase() === model.id.toLowerCase()
              ? { ...m, capabilities: nextCaps }
              : m
          )
        : [...existing, { ...model, capabilities: nextCaps }];

      await persistProviderUpdate({ ...base, models: nextModels });
      pushToast({
        level: res.vision ? 'success' : 'info',
        title: res.vision
          ? t('settings.models.probeVisionSupported', { model: model.id, ms: res.latency_ms })
          : t('settings.models.probeVisionUnsupported', { model: model.id }),
        description: res.vision_error || undefined,
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('settings.models.probeFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setProbingModelKey((cur) => (cur === key ? null : cur));
    }
  };

  const openEditModelDialog = (p: ModelProviderView, model: ModelConfig) => {
    setModelProbeResult(null);
    const presetMatch = matchBuiltinModelPreset(p, model.id);
    const resolvedOptions = resolveModelThinkingOptions(p, model.id, model.capabilities);
    const resolvedEffort = resolveEffectiveThinkingEffort(
      resolvedOptions,
      undefined,
      model.capabilities?.thinking_effort || presetMatch?.capabilities?.thinking_effort
    );
    setEditingModelTarget({
      provider: p,
      isDefault: p.default_model === model.id,
      model: {
        ...model,
        capabilities: {
          tool_calling: model.capabilities?.tool_calling ?? true,
          vision: model.capabilities?.vision ?? false,
          reasoning:
            model.capabilities?.reasoning ??
            resolvedOptions.some((lvl) => lvl !== 'none'),
          max_context:
            model.capabilities?.max_context ||
            presetMatch?.capabilities?.max_context ||
            p.capabilities?.max_context ||
            defaultCtxFallback,
          max_output_tokens:
            model.capabilities?.max_output_tokens ||
            presetMatch?.capabilities?.max_output_tokens ||
            0,
          thinking_effort: resolvedEffort,
          thinking_effort_options: resolvedOptions,
        },
      },
    });
  };

  const handleProbeInModal = async () => {
    if (!editingModelTarget) return;
    setProbingInModal(true);
    setModelProbeResult(null);
    try {
      const res = await owlApi.probeModel({
        provider_id: editingModelTarget.provider.id,
        model_id: editingModelTarget.model.id,
      });
      setModelProbeResult(res);
      setEditingModelTarget((prev) =>
        prev
          ? {
              ...prev,
              model: {
                ...prev.model,
                capabilities: {
                  ...prev.model.capabilities,
                  vision: res.vision,
                  reasoning:
                    res.detected_by === 'ollama_show'
                      ? res.reasoning
                      : prev.model.capabilities.reasoning || res.reasoning,
                  tool_calling:
                    res.detected_by === 'ollama_show'
                      ? res.tool_calling
                      : prev.model.capabilities.tool_calling,
                  max_context:
                    res.detected_by === 'ollama_show' && res.max_context
                      ? res.max_context
                      : prev.model.capabilities.max_context || res.max_context || defaultCtxFallback,
                },
              },
            }
          : prev
      );
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('settings.models.probeFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setProbingInModal(false);
    }
  };

  const handleSaveModelConfig = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!editingModelTarget) return;
    setSavingModelConfig(true);
    try {
      const { provider, model, isDefault } = editingModelTarget;
      const base = stripProviderViewFields(provider);
      const cleanOptions = normalizeThinkingEffortOptions(
        model.capabilities.thinking_effort_options
      );
      const cleanEffort = resolveEffectiveThinkingEffort(
        cleanOptions,
        undefined,
        model.capabilities.thinking_effort
      );
      const cleanModel: ModelConfig = {
        ...model,
        id: model.id.trim(),
        name: model.name?.trim() || model.id.trim(),
        capabilities: {
          ...model.capabilities,
          max_context: Math.max(0, Number(model.capabilities.max_context) || 0),
          max_output_tokens:
            Number(model.capabilities.max_output_tokens) > 0
              ? Number(model.capabilities.max_output_tokens)
              : undefined,
          thinking_effort: cleanEffort,
          thinking_effort_options: cleanOptions,
        },
      };
      const existing = base.models ?? [];
      const found = existing.some((m) => m.id.toLowerCase() === cleanModel.id.toLowerCase());
      const nextModels = found
        ? existing.map((m) =>
            m.id.toLowerCase() === cleanModel.id.toLowerCase() ? cleanModel : m
          )
        : [...existing, cleanModel];

      await persistProviderUpdate(
        {
          ...base,
          default_model: isDefault ? cleanModel.id : base.default_model,
          models: nextModels,
        },
        t('settings.models.modelConfigSaved', { model: cleanModel.id })
      );
      setEditingModelTarget(null);
    } finally {
      setSavingModelConfig(false);
    }
  };

  const fetchDraftModels = useCallback(
    async (opts?: { silent?: boolean }) => {
      const baseURL = draft.base_url.trim();
      if (!baseURL) return;
      setFetchingDraftModels(true);
      setDraftFetchError(null);
      try {
        const list = await owlApi.fetchModels({
          provider_id: editingExisting ? draft.id : undefined,
          protocol: draft.protocol,
          base_url: baseURL,
          api_key: draftApiKey.trim() || undefined,
          proxy_url: draft.proxy_url?.trim() || undefined,
        });
        setDraftModels(list);
        if (list.length > 0 && !draft.default_model?.trim()) {
          setDraft((prev) => ({ ...prev, default_model: list[0].id }));
        }
        if (!opts?.silent) {
          pushToast({
            level: 'success',
            title: t('settings.models.fetchedModelsCount', { count: list.length }),
          });
        }
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        setDraftFetchError(msg);
        if (!opts?.silent) {
          pushToast({
            level: 'error',
            title: t('settings.models.fetchModelsFailed', { error: msg }),
          });
        }
      } finally {
        setFetchingDraftModels(false);
      }
    },
    [
      draft.base_url,
      draft.id,
      draft.protocol,
      draft.proxy_url,
      draft.default_model,
      draftApiKey,
      editingExisting,
      pushToast,
      t,
    ]
  );

  // Auto-fetch /models shortly after entering API key (or immediately for local Ollama)
  useEffect(() => {
    if (!showProviderModal) return;
    const key = draftApiKey.trim();
    const url = draft.base_url.trim();
    if (!url) return;
    if (draft.protocol !== 'ollama' && key.length < 8) return;
    const timer = setTimeout(() => {
      void fetchDraftModels({ silent: true });
    }, 600);
    return () => clearTimeout(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [draftApiKey, draft.base_url, draft.protocol, showProviderModal]);

  const openNewProviderDialog = () => {
    setEditingExisting(false);
    setDraft({
      id: `provider-${Date.now().toString(36)}`,
      name: '',
      protocol: 'openai_compatible',
      base_url: config?.models?.default_base_url || 'https://api.openai.com/v1',
      proxy_url: '',
      default_model: '',
      capabilities: {
        tool_calling: true,
        vision: false,
        reasoning: false,
        max_context: defaultCtxFallback,
      },
      models: [],
      enabled: true,
    });
    setDraftApiKey('');
    setDraftModels([]);
    setDraftFetchError(null);
    setPresetCategory('all');
    setSelectedPresetKey(null);
    setSeedPresetModels(true);
    setShowProviderModal(true);
  };

  const applyProviderPreset = (preset: ProviderPreset) => {
    setSelectedPresetKey(preset.key);
    setDraft((prev) => ({
      ...prev,
      name: preset.label,
      protocol: preset.protocol,
      base_url: preset.base_url,
      default_model: preset.default_model,
      capabilities: {
        ...prev.capabilities,
        max_context: preset.default_context,
      },
      models: seedPresetModels ? preset.models : [],
    }));
    setDraftModels(
      preset.models.map((pm) => ({
        id: pm.id,
        name: pm.name,
        capabilities: pm.capabilities,
      }))
    );
    setDraftFetchError(null);
  };

  const openEditProviderDialog = (p: ModelProviderView) => {
    setEditingExisting(true);
    setDraft({
      id: p.id,
      name: p.name,
      protocol: p.protocol,
      base_url: p.base_url,
      proxy_url: p.proxy_url ?? '',
      extra_headers: p.extra_headers,
      default_model: p.default_model ?? '',
      capabilities: {
        tool_calling: p.capabilities?.tool_calling ?? true,
        vision: p.capabilities?.vision ?? false,
        reasoning: p.capabilities?.reasoning ?? false,
        max_context: p.capabilities?.max_context ?? defaultCtxFallback,
      },
      models: p.models ?? [],
      enabled: p.enabled,
    });
    setDraftApiKey('');
    setDraftModels(modelsByProvider[p.id] ?? []);
    setDraftFetchError(null);
    setShowProviderModal(true);
    if (!modelsByProvider[p.id] && (p.has_api_key || p.protocol === 'ollama')) {
      void owlApi
        .listProviderModels(p.id)
        .then((list) => {
          setDraftModels(list);
          setModelsByProvider((prev) => ({ ...prev, [p.id]: list }));
        })
        .catch(() => undefined);
    }
  };

  const handleSaveProvider = async (e: React.FormEvent) => {
    e.preventDefault();
    const id = draft.id.trim();
    if (!id || !draft.base_url.trim()) return;
    setSavingProvider(true);
    try {
      // Seed default_model into per-model models[] if it's not already configured
      const presetObj = !editingExisting && selectedPresetKey
        ? PROVIDER_PRESETS.find((pr) => pr.key === selectedPresetKey)
        : undefined;
      const baseModels =
        !editingExisting && presetObj && seedPresetModels && (draft.models?.length ?? 0) === 0
          ? presetObj.models
          : draft.models ?? [];
      const nextModels = [...baseModels];
      const defModelId = draft.default_model?.trim();
      if (defModelId && !nextModels.some((m) => m.id.toLowerCase() === defModelId.toLowerCase())) {
        const matchedRemote = draftModels.find(
          (rm) => rm.id.toLowerCase() === defModelId.toLowerCase()
        );
        const matchedPreset = matchBuiltinModelPreset(draft, defModelId);
        const matchedOptions = normalizeThinkingEffortOptions(
          matchedRemote?.capabilities?.thinking_effort_options ??
            matchedPreset?.capabilities?.thinking_effort_options
        );
        nextModels.push({
          id: defModelId,
          name: matchedRemote?.name || matchedPreset?.name || defModelId,
          enabled: true,
          capabilities: {
            tool_calling:
              matchedRemote?.capabilities?.tool_calling ??
              matchedPreset?.capabilities?.tool_calling ??
              draft.capabilities.tool_calling ??
              true,
            vision: Boolean(
              matchedRemote?.capabilities?.vision ||
                matchedPreset?.capabilities?.vision ||
                draft.capabilities.vision
            ),
            reasoning: Boolean(
              matchedRemote?.capabilities?.reasoning ||
                matchedPreset?.capabilities?.reasoning ||
                matchedOptions.some((l) => l !== 'none') ||
                draft.capabilities.reasoning
            ),
            max_context:
              matchedRemote?.capabilities?.max_context ||
              matchedPreset?.capabilities?.max_context ||
              draft.capabilities.max_context ||
              defaultCtxFallback,
            ...(matchedRemote?.capabilities?.max_output_tokens ||
            matchedPreset?.capabilities?.max_output_tokens
              ? {
                  max_output_tokens:
                    matchedRemote?.capabilities?.max_output_tokens ||
                    matchedPreset?.capabilities?.max_output_tokens,
                }
              : {}),
            thinking_effort: resolveEffectiveThinkingEffort(
              matchedOptions,
              undefined,
              matchedRemote?.capabilities?.thinking_effort ||
                matchedPreset?.capabilities?.thinking_effort
            ),
            thinking_effort_options: matchedOptions,
          },
        });
      }

      await owlApi.upsertModelProvider({
        ...draft,
        id,
        name: draft.name.trim() || id,
        base_url: draft.base_url.trim(),
        proxy_url: draft.proxy_url?.trim() || undefined,
        default_model: defModelId || undefined,
        models: nextModels,
      });
      if (draftApiKey.trim()) {
        await owlApi.setProviderApiKey(id, draftApiKey.trim());
      }
      if (draftModels.length > 0) {
        setModelsByProvider((prev) => ({ ...prev, [id]: draftModels }));
        setProviderModelsCache(id, draftModels);
      }
      if (!roles.primary_provider_id && defModelId) {
        await owlApi.updateModelRoles({
          ...roles,
          primary_provider_id: id,
          primary_model: defModelId,
        });
      }
      setShowProviderModal(false);
      setExpandedProviders((prev) => ({ ...prev, [id]: true }));
      await Promise.all([loadProviders(), refreshConfig()]);
      pushToast({ level: 'success', title: t('settings.models.providerSaved') });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setSavingProvider(false);
    }
  };

  const handleDeleteProvider = async (id: string) => {
    try {
      await owlApi.deleteModelProvider(id);
      await Promise.all([loadProviders(), refreshConfig()]);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleSaveApiKey = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!keyTargetId || !keyInput.trim()) return;
    setSavingKey(true);
    try {
      await owlApi.setProviderApiKey(keyTargetId, keyInput.trim());
      const pid = keyTargetId;
      setKeyTargetId(null);
      setKeyInput('');
      await loadProviders();
      pushToast({ level: 'success', title: t('common.saved') });
      void fetchSavedProviderModels(pid, false);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setSavingKey(false);
    }
  };

  const handleClearApiKey = async (id: string) => {
    try {
      await owlApi.deleteProviderApiKey(id);
      await loadProviders();
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleTest = async (id: string) => {
    setTestingId(id);
    try {
      const res = await owlApi.testModelProvider(id);
      setTestResults((prev) => ({ ...prev, [id]: res }));
      if (res.ok && res.models?.length) {
        const metas = res.models.map((m) => ({
          id: m.id,
          name: m.name,
          capabilities: m.capabilities,
        }));
        setModelsByProvider((prev) => ({ ...prev, [id]: metas }));
        setProviderModelsCache(id, metas);
      }
      pushToast({
        level: res.ok ? 'success' : 'error',
        title: res.ok
          ? t('settings.models.testPassed', {
              ms: res.latency_ms ?? 0,
              count: res.models?.length ?? 0,
            })
          : t('settings.models.testFailed', { error: res.error || '' }),
      });
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setTestResults((prev) => ({ ...prev, [id]: { ok: false, error: msg } }));
      pushToast({ level: 'error', title: t('settings.models.testFailed', { error: msg }) });
    } finally {
      setTestingId(null);
    }
  };

  const handleSaveRoles = async (e: React.FormEvent) => {
    e.preventDefault();
    setSavingRoles(true);
    try {
      await owlApi.updateModelRoles(roles);
      await refreshConfig();
      await loadRetrievalStats();
      pushToast({ level: 'success', title: t('settings.models.rolesSaved') });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setSavingRoles(false);
    }
  };

  const getCombinedModelsForRole = (providerId?: string): RemoteModelMeta[] => {
    if (!providerId) return [];
    const prov = providers.find((p) => p.id === providerId);
    const map = new Map<string, RemoteModelMeta>();
    for (const m of prov?.models ?? []) {
      if (m.enabled !== false) {
        map.set(m.id, { id: m.id, name: m.name || m.id, capabilities: m.capabilities });
      }
    }
    for (const r of modelsByProvider[providerId] ?? []) {
      if (!map.has(r.id)) map.set(r.id, r);
    }
    return Array.from(map.values());
  };

  const thinkingLabel = (effort?: string) => {
    const label = formatThinkingEffortLabel(effort);
    return label || t('settings.models.thinkingAuto');
  };

  const handleRoleProviderChange = (
    role: 'primary' | 'light' | 'quick_ask' | 'embedding',
    nextProviderId: string
  ) => {
    setRoles((prev) => {
      switch (role) {
        case 'primary':
          if (prev.primary_provider_id === nextProviderId) return prev;
          return { ...prev, primary_provider_id: nextProviderId, primary_model: '' };
        case 'light':
          if ((prev.light_provider_id ?? '') === nextProviderId) return prev;
          return { ...prev, light_provider_id: nextProviderId, light_model: '' };
        case 'quick_ask':
          if ((prev.quick_ask_provider_id ?? '') === nextProviderId) return prev;
          return { ...prev, quick_ask_provider_id: nextProviderId, quick_ask_model: '' };
        case 'embedding':
          if ((prev.embedding_provider_id ?? '') === nextProviderId) return prev;
          return { ...prev, embedding_provider_id: nextProviderId, embedding_model: '' };
      }
    });
  };

  return (
    <div className="space-y-6">
      {/* Providers & Per-Model Management Section */}
      <section className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h2 className="text-base font-semibold text-ink">
              {t('settings.models.providersTitle')}
            </h2>
            <p className="text-xs text-ink-muted mt-0.5">
              {t('settings.models.providersDesc')}
            </p>
          </div>
          <div className="flex items-center gap-2">
            {modelsLocked && (
              <Badge variant="warning">
                <Lock className="h-3 w-3" />
                {t('common.lockedByEnterprise')}
              </Badge>
            )}
            <Button disabled={modelsLocked} onClick={openNewProviderDialog}>
              <Plus className="h-4 w-4" />
              {t('settings.models.addProvider')}
            </Button>
          </div>
        </div>

        {loading && providers.length === 0 ? (
          <div className="rounded-xl border border-hairline bg-panel/40 p-8 text-center text-sm text-ink-muted">
            {t('common.loading')}
          </div>
        ) : providers.length === 0 ? (
          <div className="rounded-xl border border-dashed border-hairline bg-panel/40 p-10 text-center space-y-2">
            <p className="text-sm text-ink-secondary">{t('settings.models.noProviders')}</p>
          </div>
        ) : (
          <TooltipProvider delayDuration={150}>
          <div className="space-y-3">
            {providers.map((p) => {
              const tr = testResults[p.id];
              const remoteModels = modelsByProvider[p.id] ?? [];
              const isLocked = Boolean(p.locked || modelsLocked);
              const isExpanded = Boolean(expandedProviders[p.id]);
              const searchQ = (modelSearchByProvider[p.id] ?? '').trim().toLowerCase();
              const customDraft = customModelInputByProvider[p.id] ?? '';

              const { configured, unconfiguredRemote } = mergeProviderModelList(
                p.models,
                remoteModels,
                p.capabilities ?? {
                  tool_calling: true,
                  vision: false,
                  reasoning: false,
                  max_context: defaultCtxFallback,
                }
              );

              const filteredConfigured = searchQ
                ? configured.filter(
                    (m) =>
                      m.id.toLowerCase().includes(searchQ) ||
                      (m.name?.toLowerCase().includes(searchQ) ?? false)
                  )
                : configured;

              const filteredRemote = searchQ
                ? unconfiguredRemote.filter(
                    (m) =>
                      m.id.toLowerCase().includes(searchQ) ||
                      (m.name?.toLowerCase().includes(searchQ) ?? false)
                  )
                : unconfiguredRemote;

              return (
                <div
                  key={p.id}
                  className="rounded-xl border border-hairline bg-elevated overflow-hidden"
                >
                  {/* Provider Header (compact single-row title + borderless icon actions & switch) */}
                  <div className="p-4 space-y-2.5">
                    <div className="flex items-center justify-between gap-3">
                      <div className="flex items-center gap-2 min-w-0 flex-1">
                        <button
                          type="button"
                          onClick={() =>
                            setExpandedProviders((prev) => ({ ...prev, [p.id]: !prev[p.id] }))
                          }
                          className="shrink-0 rounded-md p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors"
                          title={t('settings.models.toggleModelsList')}
                        >
                          {isExpanded ? (
                            <ChevronDown className="h-4 w-4" />
                          ) : (
                            <ChevronRight className="h-4 w-4" />
                          )}
                        </button>
                        <span
                          className="text-sm font-semibold text-ink truncate"
                          title={p.name || p.id}
                        >
                          {p.name || p.id}
                        </span>
                        <Badge variant="default" className="shrink-0 font-mono text-[10.5px]">
                          {p.protocol}
                        </Badge>
                        {isLocked && (
                          <Badge variant="warning" className="shrink-0">
                            <Lock className="h-3 w-3" />
                            {t('common.locked')}
                          </Badge>
                        )}
                      </div>

                      <div className="flex items-center gap-1 shrink-0 whitespace-nowrap">
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <Button
                              variant="ghost"
                              size="icon"
                              disabled={testingId === p.id}
                              onClick={() => void handleTest(p.id)}
                              className="h-7 w-7 text-ink-muted hover:text-ink"
                              aria-label={t('settings.models.testConnection')}
                            >
                              {testingId === p.id ? (
                                <Loader2 className="h-3.5 w-3.5 animate-spin" />
                              ) : (
                                <Activity className="h-3.5 w-3.5" />
                              )}
                            </Button>
                          </TooltipTrigger>
                          <TooltipContent side="top">
                            {testingId === p.id
                              ? t('settings.models.testing')
                              : t('settings.models.testConnection')}
                          </TooltipContent>
                        </Tooltip>

                        <Tooltip>
                          <TooltipTrigger asChild>
                            <Button
                              variant="ghost"
                              size="icon"
                              disabled={isLocked}
                              onClick={() => openEditProviderDialog(p)}
                              className="h-7 w-7 text-ink-muted hover:text-ink"
                              aria-label={t('common.edit')}
                            >
                              <Edit3 className="h-3.5 w-3.5" />
                            </Button>
                          </TooltipTrigger>
                          <TooltipContent side="top">{t('common.edit')}</TooltipContent>
                        </Tooltip>

                        <Tooltip>
                          <TooltipTrigger asChild>
                            <Button
                              variant="ghost"
                              size="icon"
                              disabled={isLocked}
                              onClick={() => void handleDeleteProvider(p.id)}
                              className="h-7 w-7 text-ink-muted hover:text-rose-400"
                              aria-label={t('common.delete')}
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </Button>
                          </TooltipTrigger>
                          <TooltipContent side="top">{t('common.delete')}</TooltipContent>
                        </Tooltip>

                        <Tooltip>
                          <TooltipTrigger asChild>
                            <div className="ml-1 inline-flex items-center">
                              <Switch
                                disabled={isLocked || mutatingProviderId === p.id}
                                checked={p.enabled}
                                onCheckedChange={(checked) => handleToggleProviderEnabled(p, checked)}
                              />
                            </div>
                          </TooltipTrigger>
                          <TooltipContent side="top">
                            {p.enabled
                              ? t('settings.models.disableProviderTip')
                              : t('settings.models.enableProviderTip')}
                          </TooltipContent>
                        </Tooltip>
                      </div>
                    </div>

                    {/* Masked Keychain Row */}
                    <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-hairline bg-panel/60 px-3.5 py-2 text-xs">
                      <div className="flex items-center gap-2 font-mono">
                        <KeyRound className="h-3.5 w-3.5 text-ink-muted" />
                        {p.has_api_key || p.api_key_mask ? (
                          <span className="text-emerald-400">
                            {t('settings.models.apiKeySaved', {
                              mask: p.api_key_mask || '••••••••',
                            })}
                          </span>
                        ) : (
                          <span className="text-ink-muted">
                            {p.protocol === 'ollama'
                              ? t('settings.models.apiKeyOptionalOllama')
                              : t('settings.models.apiKeyMissing')}
                          </span>
                        )}
                      </div>
                      <div className="flex items-center gap-3">
                        <button
                          type="button"
                          onClick={() => {
                            setKeyTargetId(p.id);
                            setKeyInput('');
                          }}
                          className="text-ink hover:underline"
                        >
                          {t('settings.models.apiKey')}
                        </button>
                        {p.has_api_key && (
                          <button
                            type="button"
                            onClick={() => void handleClearApiKey(p.id)}
                            className="text-rose-400 hover:underline"
                          >
                            {t('settings.models.clearApiKey')}
                          </button>
                        )}
                      </div>
                    </div>

                    {tr && (
                      <div
                        className={`flex items-center gap-2 rounded-lg border px-3 py-2 text-xs ${
                          tr.ok
                            ? 'owl-tag-success'
                            : 'owl-tag-danger'
                        }`}
                      >
                        {tr.ok ? (
                          <CheckCircle2 className="h-4 w-4 shrink-0" />
                        ) : (
                          <XCircle className="h-4 w-4 shrink-0" />
                        )}
                        <span>
                          {tr.ok
                            ? t('settings.models.testPassed', {
                                ms: tr.latency_ms ?? 0,
                                count: tr.models?.length ?? 0,
                              })
                            : tr.error}
                        </span>
                      </div>
                    )}
                  </div>

                  {/* Expandable Per-Model Studio Drawer (QwenPaw-inspired) */}
                  {isExpanded && (
                    <div className="border-t border-hairline bg-canvas/55 p-4 space-y-3.5">
                      {/* Model Toolbar: Search + Add Custom Model */}
                      <div className="flex flex-wrap items-center gap-2">
                        <div className="relative flex-1 min-w-[180px]">
                          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-ink-muted" />
                          <Input
                            value={modelSearchByProvider[p.id] ?? ''}
                            onChange={(e) =>
                              setModelSearchByProvider((prev) => ({
                                ...prev,
                                [p.id]: e.target.value,
                              }))
                            }
                            placeholder={t('settings.models.searchModelsPlaceholder')}
                            className="h-8 pl-8 text-xs font-mono"
                          />
                        </div>
                        <div className="flex items-center gap-1.5">
                          <Input
                            disabled={isLocked}
                            value={customDraft}
                            onChange={(e) =>
                              setCustomModelInputByProvider((prev) => ({
                                ...prev,
                                [p.id]: e.target.value,
                              }))
                            }
                            onKeyDown={(e) => {
                              if (e.key === 'Enter' && customDraft.trim()) {
                                e.preventDefault();
                                handleAddModelToProvider(p, customDraft.trim());
                                setCustomModelInputByProvider((prev) => ({
                                  ...prev,
                                  [p.id]: '',
                                }));
                              }
                            }}
                            placeholder={t('settings.models.addCustomModelPlaceholder')}
                            className="h-8 w-44 text-xs font-mono"
                          />
                          <Button
                            type="button"
                            size="sm"
                            variant="secondary"
                            disabled={isLocked || !customDraft.trim()}
                            onClick={() => {
                              handleAddModelToProvider(p, customDraft.trim());
                              setCustomModelInputByProvider((prev) => ({
                                ...prev,
                                [p.id]: '',
                              }));
                            }}
                            className="h-8 whitespace-nowrap"
                          >
                            <Plus className="h-3.5 w-3.5" />
                            {t('settings.models.addModelBtn')}
                          </Button>
                          <Button
                            type="button"
                            size="sm"
                            variant="secondary"
                            disabled={fetchingProviderId === p.id}
                            onClick={() => void fetchSavedProviderModels(p.id, false)}
                            className="h-8 whitespace-nowrap"
                          >
                            <RefreshCw
                              className={`h-3.5 w-3.5 shrink-0 ${
                                fetchingProviderId === p.id ? 'animate-spin' : ''
                              }`}
                            />
                            <span>{t('settings.models.fetchModelsBtn')}</span>
                          </Button>
                        </div>
                      </div>

                      {/* Configured Per-Model Cards */}
                      <div className="space-y-2">
                        <div className="flex items-center justify-between text-[11px] font-medium text-ink-muted">
                          <span>
                            {t('settings.models.configuredModelsHeading')} ({filteredConfigured.length})
                          </span>
                          <span>{t('settings.models.perModelHint')}</span>
                        </div>

                        {filteredConfigured.length === 0 ? (
                          <div className="rounded-lg border border-dashed border-hairline px-3 py-4 text-center text-xs text-ink-muted">
                            {t('settings.models.noConfiguredModels')}
                          </div>
                        ) : (
                          <div className="space-y-1.5">
                            {(() => {
                              const providerHasAnyThinking = filteredConfigured.some(
                                (item) =>
                                  resolveModelThinkingOptions(
                                    p,
                                    item.id,
                                    item.capabilities ?? p.capabilities
                                  ).length > 0
                              );
                              return filteredConfigured.map((m) => {
                              const caps = m.capabilities ?? p.capabilities;
                              const isDefault = p.default_model === m.id;
                              const isProbing = probingModelKey === `${p.id}:${m.id}`;
                              const ctxTokens = caps?.max_context || p.capabilities?.max_context || defaultCtxFallback;
                              const rowThinkingOptions = resolveModelThinkingOptions(p, m.id, caps);
                              const rowDefaultEffort = resolveEffectiveThinkingEffort(
                                rowThinkingOptions,
                                undefined,
                                caps?.thinking_effort
                              );
                              const hasThinkingTiers = rowThinkingOptions.length > 0;

                              return (
                                <div
                                  key={m.id}
                                  className={`flex flex-wrap sm:flex-nowrap items-center justify-between gap-2 rounded-lg border px-3 py-2 text-xs transition-colors ${
                                    m.enabled === false
                                      ? 'border-hairline/60 bg-panel/30 opacity-60'
                                      : 'border-hairline bg-elevated hover:border-hairline-strong'
                                  }`}
                                >
                                  <div className="flex flex-wrap items-center gap-2 min-w-0 flex-1">
                                    <span className="font-mono font-medium text-ink truncate">
                                      {m.id}
                                    </span>
                                    {isDefault && (
                                      <Badge variant="secondary" className="text-[10px] px-1.5 py-0">
                                        {t('settings.models.defaultTag')}
                                      </Badge>
                                    )}
                                    <Badge variant="outline" className="font-mono text-[10px] px-1.5 py-0">
                                      {formatTokenCount(ctxTokens)} ctx
                                    </Badge>
                                    {caps?.vision && (
                                      <Badge variant="success" className="text-[10px] px-1.5 py-0">
                                        <Eye className="h-2.5 w-2.5 mr-0.5" />
                                        {t('settings.models.capVisionShort')}
                                      </Badge>
                                    )}
                                    {(hasThinkingTiers || caps?.reasoning) && (
                                      <Badge
                                        variant="secondary"
                                        className="text-[10px] px-1.5 py-0"
                                        title={
                                          hasThinkingTiers
                                            ? rowThinkingOptions.join(' / ')
                                            : undefined
                                        }
                                      >
                                        <Sparkles className="h-2.5 w-2.5 mr-0.5" />
                                        {t('settings.models.capReasoningShort')}
                                        {hasThinkingTiers
                                          ? ` · ${t('settings.models.thinkingEffortLevelsCount', {
                                              count: rowThinkingOptions.length,
                                            })}`
                                          : ''}
                                      </Badge>
                                    )}
                                    {caps?.tool_calling && (
                                      <Badge variant="outline" className="text-[10px] px-1.5 py-0">
                                        <Wrench className="h-2.5 w-2.5 mr-0.5" />
                                        {t('settings.models.capToolsShort')}
                                      </Badge>
                                    )}
                                  </div>

                                  <div className="flex items-center gap-1.5 shrink-0">
                                    {providerHasAnyThinking && (
                                      <div
                                        className="w-24 shrink-0"
                                        title={
                                          hasThinkingTiers
                                            ? t('settings.models.thinkingEffortLabel')
                                            : undefined
                                        }
                                      >
                                        {hasThinkingTiers ? (
                                          <SimpleSelect
                                            disabled={isLocked}
                                            value={rowDefaultEffort || rowThinkingOptions[0]}
                                            onValueChange={(v) =>
                                              handleQuickChangeThinkingEffort(p, m, v)
                                            }
                                            className="h-7 px-2 font-mono text-[11px]"
                                            options={rowThinkingOptions.map((lvl) => ({
                                              value: lvl,
                                              label: thinkingLabel(lvl),
                                            }))}
                                          />
                                        ) : null}
                                      </div>
                                    )}
                                    <div className="flex h-7 w-7 shrink-0 items-center justify-center">
                                      {!isDefault && (
                                        <button
                                          type="button"
                                          disabled={isLocked}
                                          onClick={() => handleSetDefaultModel(p, m.id)}
                                          title={t('settings.models.setDefaultModel')}
                                          className="flex h-7 w-7 items-center justify-center rounded-md text-ink-muted hover:bg-hover hover:text-amber-400 transition-colors"
                                        >
                                          <Star className="h-3.5 w-3.5" />
                                        </button>
                                      )}
                                    </div>
                                    <Button
                                      type="button"
                                      size="sm"
                                      variant="ghost"
                                      disabled={isLocked || isProbing}
                                      onClick={() => void handleQuickProbeModel(p, m)}
                                      title={t('settings.models.probeMultimodalTooltip')}
                                      className="h-7 px-2 text-[11px] shrink-0"
                                    >
                                      {isProbing ? (
                                        <Loader2 className="h-3 w-3 animate-spin" />
                                      ) : (
                                        <Radar className="h-3 w-3" />
                                      )}
                                      <span className="hidden sm:inline">
                                        {t('settings.models.probeBtn')}
                                      </span>
                                    </Button>
                                    <Button
                                      type="button"
                                      size="sm"
                                      variant="ghost"
                                      disabled={isLocked}
                                      onClick={() => openEditModelDialog(p, m)}
                                      className="h-7 px-2 text-[11px] shrink-0"
                                    >
                                      <SlidersHorizontal className="h-3 w-3" />
                                      <span>{t('settings.models.configureModelBtn')}</span>
                                    </Button>
                                    <div className="inline-flex shrink-0 items-center">
                                      <Switch
                                        disabled={isLocked}
                                        checked={m.enabled !== false}
                                        onCheckedChange={(checked) =>
                                          handleToggleModelEnabled(p, m.id, checked)
                                        }
                                      />
                                    </div>
                                    <button
                                      type="button"
                                      disabled={isLocked}
                                      onClick={() => handleRemoveModel(p, m.id)}
                                      title={t('common.delete')}
                                      className="flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-ink-muted hover:bg-hover hover:text-rose-400 transition-colors"
                                    >
                                      <Trash2 className="h-3.5 w-3.5" />
                                    </button>
                                  </div>
                                </div>
                              );
                            });
                            })()}
                          </div>
                        )}
                      </div>

                      {/* Auto-Discovered Remote Models Catalog (one-click add + configure) */}
                      {(fetchingProviderId === p.id || filteredRemote.length > 0) && (
                        <div className="space-y-2 pt-2 border-t border-hairline/70">
                          <div className="flex items-center justify-between text-[11px] font-medium text-ink-muted">
                            <span>
                              {t('settings.models.discoveredModelsHeading')} ({filteredRemote.length})
                            </span>
                            {fetchingProviderId === p.id && (
                              <span className="inline-flex items-center gap-1">
                                <Loader2 className="h-3 w-3 animate-spin" />
                                {t('settings.models.fetchingModels')}
                              </span>
                            )}
                          </div>
                          <div className="max-h-48 overflow-y-auto grid gap-1.5 sm:grid-cols-2">
                            {filteredRemote.slice(0, 60).map((rm) => (
                              <div
                                key={rm.id}
                                className="flex items-center justify-between gap-2 rounded-lg border border-hairline/80 bg-panel/45 px-2.5 py-1.5 text-xs"
                              >
                                <div className="min-w-0 flex-1">
                                  <div className="font-mono text-ink truncate" title={rm.id}>
                                    {rm.id}
                                  </div>
                                  <div className="flex items-center gap-1.5 text-[10px] text-ink-muted font-mono">
                                    {rm.capabilities?.max_context ? (
                                      <span>{formatTokenCount(rm.capabilities.max_context)}</span>
                                    ) : null}
                                    {rm.capabilities?.vision && (
                                      <span>· {t('settings.models.capVisionShort')}</span>
                                    )}
                                    {rm.capabilities?.reasoning && (
                                      <span>· {t('settings.models.capReasoningShort')}</span>
                                    )}
                                  </div>
                                </div>
                                <Button
                                  type="button"
                                  size="sm"
                                  variant="ghost"
                                  disabled={isLocked}
                                  onClick={() => handleAddModelToProvider(p, rm)}
                                  className="h-6 px-2 text-[11px] shrink-0"
                                >
                                  <Plus className="h-3 w-3" />
                                  {t('settings.models.addModelBtn')}
                                </Button>
                              </div>
                            ))}
                          </div>
                        </div>
                      )}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
          </TooltipProvider>
        )}
      </section>

      {/* Role Routing Section */}
      <section className="rounded-xl border border-hairline bg-elevated p-5 space-y-4">
        <div className="flex items-center justify-between gap-2">
          <div>
            <h2 className="text-base font-semibold text-ink">{t('settings.models.rolesTitle')}</h2>
            <p className="text-xs text-ink-muted mt-0.5">{t('settings.models.rolesDesc')}</p>
          </div>
          {rolesLocked && (
            <Badge variant="warning">
              <Lock className="h-3 w-3" />
              {t('common.locked')}
            </Badge>
          )}
        </div>

        <form onSubmit={handleSaveRoles} className="space-y-4">
          <TooltipProvider delayDuration={150}>
          <div className="hidden md:grid md:grid-cols-2 gap-4 pb-1 border-b border-hairline/70 text-[11px] font-medium text-ink-muted">
            <span>{t('settings.models.rolesColChannel')}</span>
            <span>{t('settings.models.rolesColModel')}</span>
          </div>
          <div className="grid gap-4 md:grid-cols-2">
            {/* Primary */}
            <div className="space-y-1.5">
              <div className="flex items-center gap-1.5">
                <label className="block text-xs font-medium text-ink">
                  {t('settings.models.rolePrimary')}
                </label>
                <Tooltip>
                  <TooltipTrigger asChild>
                    <span
                      tabIndex={0}
                      className="inline-flex items-center text-ink-muted hover:text-ink cursor-help transition-colors"
                    >
                      <HelpCircle className="h-3.5 w-3.5" />
                    </span>
                  </TooltipTrigger>
                  <TooltipContent side="top" align="start">
                    {t('settings.models.rolePrimaryDesc')}
                  </TooltipContent>
                </Tooltip>
              </div>
              <SimpleSelect
                disabled={rolesLocked}
                value={roles.primary_provider_id}
                onValueChange={(pid) => handleRoleProviderChange('primary', pid)}
                placeholder={t('settings.models.selectProvider')}
                options={[
                  { value: '', label: t('settings.models.selectProvider') },
                  ...providers.map((p) => ({ value: p.id, label: p.name || p.id })),
                ]}
              />
            </div>
            <div className="space-y-1.5">
              <label className="block text-xs font-medium text-ink-secondary">
                {t('settings.models.defaultModel')}
              </label>
              <ModelPickerField
                disabled={rolesLocked}
                value={roles.primary_model}
                onChange={(v) => setRoles({ ...roles, primary_model: v })}
                models={getCombinedModelsForRole(roles.primary_provider_id)}
                loading={fetchingProviderId === roles.primary_provider_id}
              />
            </div>

            {/* Light */}
            <div className="space-y-1.5">
              <div className="flex items-center gap-1.5">
                <label className="block text-xs font-medium text-ink">
                  {t('settings.models.roleLight')}
                </label>
                <Tooltip>
                  <TooltipTrigger asChild>
                    <span
                      tabIndex={0}
                      className="inline-flex items-center text-ink-muted hover:text-ink cursor-help transition-colors"
                    >
                      <HelpCircle className="h-3.5 w-3.5" />
                    </span>
                  </TooltipTrigger>
                  <TooltipContent side="top" align="start">
                    {t('settings.models.roleLightDesc')}
                  </TooltipContent>
                </Tooltip>
              </div>
              <SimpleSelect
                disabled={rolesLocked}
                value={roles.light_provider_id ?? ''}
                onValueChange={(pid) => handleRoleProviderChange('light', pid)}
                placeholder={t('common.optional')}
                options={[
                  { value: '', label: t('common.optional') },
                  ...providers.map((p) => ({ value: p.id, label: p.name || p.id })),
                ]}
              />
            </div>
            <div className="space-y-1.5">
              <label className="block text-xs font-medium text-ink-secondary">
                {t('settings.models.defaultModel')}
              </label>
              <ModelPickerField
                disabled={rolesLocked}
                value={roles.light_model ?? ''}
                onChange={(v) => setRoles({ ...roles, light_model: v })}
                models={getCombinedModelsForRole(roles.light_provider_id)}
                loading={Boolean(
                  roles.light_provider_id && fetchingProviderId === roles.light_provider_id
                )}
              />
            </div>

            {/* Quick Ask */}
            <div className="space-y-1.5">
              <div className="flex items-center gap-1.5">
                <label className="block text-xs font-medium text-ink">
                  {t('settings.models.roleQuickAsk')}
                </label>
                <Tooltip>
                  <TooltipTrigger asChild>
                    <span
                      tabIndex={0}
                      className="inline-flex items-center text-ink-muted hover:text-ink cursor-help transition-colors"
                    >
                      <HelpCircle className="h-3.5 w-3.5" />
                    </span>
                  </TooltipTrigger>
                  <TooltipContent side="top" align="start">
                    {t('settings.models.roleQuickAskDesc')}
                  </TooltipContent>
                </Tooltip>
              </div>
              <SimpleSelect
                disabled={rolesLocked}
                value={roles.quick_ask_provider_id ?? ''}
                onValueChange={(pid) => handleRoleProviderChange('quick_ask', pid)}
                placeholder={t('common.optional')}
                options={[
                  { value: '', label: t('common.optional') },
                  ...providers.map((p) => ({ value: p.id, label: p.name || p.id })),
                ]}
              />
            </div>
            <div className="space-y-1.5">
              <label className="block text-xs font-medium text-ink-secondary">
                {t('settings.models.defaultModel')}
              </label>
              <ModelPickerField
                disabled={rolesLocked}
                value={roles.quick_ask_model ?? ''}
                onChange={(v) => setRoles({ ...roles, quick_ask_model: v })}
                models={getCombinedModelsForRole(roles.quick_ask_provider_id)}
                loading={Boolean(
                  roles.quick_ask_provider_id && fetchingProviderId === roles.quick_ask_provider_id
                )}
              />
            </div>

            {/* Embedding */}
            <div className="space-y-1.5">
              <div className="flex items-center gap-1.5">
                <label className="block text-xs font-medium text-ink">
                  {t('settings.models.roleEmbedding')}
                </label>
                <Tooltip>
                  <TooltipTrigger asChild>
                    <span
                      tabIndex={0}
                      className="inline-flex items-center text-ink-muted hover:text-ink cursor-help transition-colors"
                    >
                      <HelpCircle className="h-3.5 w-3.5" />
                    </span>
                  </TooltipTrigger>
                  <TooltipContent side="top" align="start">
                    {t('settings.models.roleEmbeddingDesc')}
                  </TooltipContent>
                </Tooltip>
              </div>
              <SimpleSelect
                disabled={rolesLocked}
                value={roles.embedding_provider_id ?? ''}
                onValueChange={(pid) => handleRoleProviderChange('embedding', pid)}
                placeholder={t('common.optional')}
                options={[
                  { value: '', label: t('common.optional') },
                  ...providers.map((p) => ({ value: p.id, label: p.name || p.id })),
                ]}
              />
            </div>
            <div className="space-y-1.5">
              <label className="block text-xs font-medium text-ink-secondary">
                {t('settings.models.defaultModel')}
              </label>
              <ModelPickerField
                disabled={rolesLocked}
                value={roles.embedding_model ?? ''}
                onChange={(v) => setRoles({ ...roles, embedding_model: v })}
                models={getCombinedModelsForRole(roles.embedding_provider_id)}
                loading={Boolean(
                  roles.embedding_provider_id &&
                    fetchingProviderId === roles.embedding_provider_id
                )}
              />
            </div>
          </div>
          </TooltipProvider>

          <div className="flex flex-wrap items-center justify-between gap-3 pt-2 border-t border-hairline">
            <div className="flex items-center gap-2.5 text-xs">
              <Database className="h-4 w-4 text-ink-muted shrink-0" />
              <div className="space-y-0.5">
                <div className="font-medium text-ink">
                  {retrievalStats?.mode === 'hybrid_rrf'
                    ? t('settings.models.retrievalModeHybrid')
                    : t('settings.models.retrievalModeBm25')}
                </div>
                {retrievalStats && (
                  <div className="text-[11px] text-ink-muted font-mono">
                    {t('settings.models.retrievalChunksProgress', {
                      embedded: retrievalStats.embedded_chunks,
                      total: retrievalStats.total_chunks,
                    })}
                    {retrievalStats.embedding_model ? ` · ${retrievalStats.embedding_model}` : ''}
                  </div>
                )}
              </div>
            </div>

            <div className="flex items-center gap-2">
              {roles.embedding_provider_id && roles.embedding_model && (
                <Button
                  type="button"
                  variant="secondary"
                  size="sm"
                  disabled={reindexing}
                  onClick={() => {
                    setReindexing(true);
                    void owlApi
                      .reindexRetrieval()
                      .then((res) => {
                        setRetrievalStats(res.stats);
                        pushToast({
                          level: 'success',
                          title: t('settings.models.retrievalReindexedToast', {
                            count: res.embedded_count,
                          }),
                        });
                      })
                      .catch((err) => {
                        pushToast({
                          level: 'error',
                          title: t('toasts.configFailed'),
                          description: err instanceof Error ? err.message : String(err),
                        });
                      })
                      .finally(() => setReindexing(false));
                  }}
                >
                  <RefreshCw className={`h-3.5 w-3.5 ${reindexing ? 'animate-spin' : ''}`} />
                  <span>
                    {reindexing
                      ? t('settings.models.retrievalReindexing')
                      : t('settings.models.retrievalReindexBtn')}
                  </span>
                </Button>
              )}

              <Button type="submit" disabled={savingRoles || rolesLocked}>
                <Save className="h-4 w-4" />
                {savingRoles ? t('common.saving') : t('settings.models.saveRoles')}
              </Button>
            </div>
          </div>
        </form>
      </section>

      {/* Dialog: Per-Model Detailed Configuration (Context Window, Multimodal Probe, Thinking Effort) */}
      <Dialog
        open={Boolean(editingModelTarget)}
        onOpenChange={(open) => {
          if (!open) {
            setEditingModelTarget(null);
            setModelProbeResult(null);
          }
        }}
      >
        <DialogContent className="max-w-lg">
          {editingModelTarget && (
            <form onSubmit={handleSaveModelConfig} className="space-y-4">
              <DialogHeader>
                <DialogTitle className="flex items-center gap-2 font-mono text-sm">
                  <SlidersHorizontal className="h-4 w-4 text-ink-muted" />
                  <span className="truncate">{editingModelTarget.model.id}</span>
                </DialogTitle>
              </DialogHeader>

              <div className="space-y-4 pt-1">
                {/* Context Window (NO 4096 divisibility restriction — accepts 1000000 etc.) */}
                <div className="space-y-1.5">
                  <div className="flex items-center justify-between gap-2">
                    <label className="text-xs font-medium text-ink">
                      {t('settings.models.maxContextTokens')}
                    </label>
                    <div className="flex flex-wrap gap-1">
                      {CONTEXT_PRESETS.map((preset) => (
                        <button
                          key={preset.value}
                          type="button"
                          onClick={() =>
                            setEditingModelTarget((prev) =>
                              prev
                                ? {
                                    ...prev,
                                    model: {
                                      ...prev.model,
                                      capabilities: {
                                        ...prev.model.capabilities,
                                        max_context: preset.value,
                                      },
                                    },
                                  }
                                : prev
                            )
                          }
                          className={`rounded-md border px-1.5 py-0.5 font-mono text-[10px] transition-colors ${
                            editingModelTarget.model.capabilities.max_context === preset.value
                              ? 'border-hairline-strong bg-active text-ink font-medium'
                              : 'border-hairline bg-panel text-ink-muted hover:text-ink'
                          }`}
                        >
                          {preset.label}
                        </button>
                      ))}
                    </div>
                  </div>
                  <Input
                    type="number"
                    min={1000}
                    max={10000000}
                    step={1}
                    value={editingModelTarget.model.capabilities.max_context}
                    onChange={(e) => {
                      const val = Math.max(0, parseInt(e.target.value, 10) || 0);
                      setEditingModelTarget((prev) =>
                        prev
                          ? {
                              ...prev,
                              model: {
                                ...prev.model,
                                capabilities: { ...prev.model.capabilities, max_context: val },
                              },
                            }
                          : prev
                      );
                    }}
                    className="font-mono"
                  />
                  <p className="text-[11px] text-ink-muted">
                    {t('settings.models.perModelContextHint')}
                  </p>
                </div>

                {/* Max Output Tokens + Default Thinking Effort */}
                {(() => {
                  const presetMatch = matchBuiltinModelPreset(
                    editingModelTarget.provider,
                    editingModelTarget.model.id
                  );
                  const presetOptions = normalizeThinkingEffortOptions(
                    presetMatch?.capabilities?.thinking_effort_options
                  );
                  const selectedOptions = normalizeThinkingEffortOptions(
                    editingModelTarget.model.capabilities.thinking_effort_options
                  );
                  const currentDefaultEffort = resolveEffectiveThinkingEffort(
                    selectedOptions,
                    undefined,
                    editingModelTarget.model.capabilities.thinking_effort
                  );

                  return (
                    <>
                      <div className="space-y-1.5">
                        <div className="flex items-center justify-between gap-2">
                          <label className="block text-xs font-medium text-ink">
                            {t('settings.models.thinkingEffortOptionsLabel')}
                          </label>
                          {presetOptions.length > 0 && (
                            <span className="text-[11px] text-ink-muted">
                              {t('settings.models.thinkingEffortMatchedPreset', {
                                count: presetOptions.length,
                              })}
                            </span>
                          )}
                        </div>
                        <ThinkingEffortMultiSelect
                          selected={selectedOptions}
                          presetOptions={presetOptions}
                          onChange={(nextOptions) =>
                            setEditingModelTarget((prev) => {
                              if (!prev) return prev;
                              const nextDefault = resolveEffectiveThinkingEffort(
                                nextOptions,
                                undefined,
                                prev.model.capabilities.thinking_effort
                              );
                              return {
                                ...prev,
                                model: {
                                  ...prev.model,
                                  capabilities: {
                                    ...prev.model.capabilities,
                                    thinking_effort_options: nextOptions,
                                    thinking_effort: nextDefault,
                                    reasoning:
                                      nextOptions.some((lvl) => lvl !== 'none')
                                        ? true
                                        : nextOptions.length === 0
                                        ? false
                                        : prev.model.capabilities.reasoning,
                                  },
                                },
                              };
                            })
                          }
                        />
                        <p className="text-[11px] text-ink-muted">
                          {t('settings.models.thinkingEffortOptionsHint')}
                        </p>
                      </div>

                      <div className="grid grid-cols-2 gap-3">
                        <div className="space-y-1.5">
                          <label className="block text-xs font-medium text-ink">
                            {t('settings.models.maxOutputTokens')}
                          </label>
                          <Input
                            type="number"
                            min={0}
                            max={2000000}
                            step={1}
                            value={editingModelTarget.model.capabilities.max_output_tokens ?? 0}
                            onChange={(e) => {
                              const val = Math.max(0, parseInt(e.target.value, 10) || 0);
                              setEditingModelTarget((prev) =>
                                prev
                                  ? {
                                      ...prev,
                                      model: {
                                        ...prev.model,
                                        capabilities: {
                                          ...prev.model.capabilities,
                                          max_output_tokens: val,
                                        },
                                      },
                                    }
                                  : prev
                              );
                            }}
                            placeholder="0 (Auto)"
                            className="font-mono"
                          />
                        </div>
                        <div className="space-y-1.5">
                          <label className="block text-xs font-medium text-ink">
                            {t('settings.models.thinkingEffortLabel')}
                          </label>
                          <SimpleSelect
                            disabled={selectedOptions.length === 0}
                            value={selectedOptions.length > 0 ? currentDefaultEffort : ''}
                            className="font-mono"
                            onValueChange={(v) =>
                              setEditingModelTarget((prev) =>
                                prev
                                  ? {
                                      ...prev,
                                      model: {
                                        ...prev.model,
                                        capabilities: {
                                          ...prev.model.capabilities,
                                          thinking_effort: v as ThinkingEffort,
                                        },
                                      },
                                    }
                                  : prev
                              )
                            }
                            placeholder={t('settings.models.thinkingEffortOptionsEmpty')}
                            options={
                              selectedOptions.length > 0
                                ? selectedOptions.map((lvl) => ({
                                    value: lvl,
                                    label: thinkingLabel(lvl),
                                  }))
                                : [{ value: '', label: t('settings.models.thinkingAuto') }]
                            }
                          />
                        </div>
                      </div>
                    </>
                  );
                })()}

                {/* Multimodal / Capability Switches + Active Vision Probe */}
                <div className="rounded-xl border border-hairline bg-panel/50 p-3.5 space-y-3">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-xs font-medium text-ink">
                      {t('settings.models.capabilitiesSection')}
                    </span>
                    <Button
                      type="button"
                      size="sm"
                      variant="secondary"
                      disabled={probingInModal}
                      onClick={() => void handleProbeInModal()}
                    >
                      {probingInModal ? (
                        <Loader2 className="h-3.5 w-3.5 animate-spin" />
                      ) : (
                        <Radar className="h-3.5 w-3.5" />
                      )}
                      <span>
                        {probingInModal
                          ? t('settings.models.probing')
                          : t('settings.models.probeMultimodalBtn')}
                      </span>
                    </Button>
                  </div>

                  {modelProbeResult && (
                    <div
                      className={`rounded-lg border px-3 py-2 text-xs space-y-0.5 ${
                        modelProbeResult.vision
                          ? 'owl-tag-success'
                          : 'owl-tag-warning'
                      }`}
                    >
                      <div className="font-medium">
                        {modelProbeResult.vision
                          ? t('settings.models.probeVisionSupported', {
                              model: modelProbeResult.model_id,
                              ms: modelProbeResult.latency_ms,
                            })
                          : t('settings.models.probeVisionUnsupported', {
                              model: modelProbeResult.model_id,
                            })}
                      </div>
                      {modelProbeResult.vision_error && (
                        <div className="font-mono text-[11px] opacity-80 break-all">
                          {modelProbeResult.vision_error}
                        </div>
                      )}
                    </div>
                  )}

                  <div className="grid grid-cols-1 sm:grid-cols-3 gap-3 text-xs text-ink-secondary">
                    <label className="flex items-center justify-between rounded-lg border border-hairline bg-elevated px-3 py-2 cursor-pointer">
                      <span>{t('settings.models.capVision')}</span>
                      <Switch
                        checked={editingModelTarget.model.capabilities.vision}
                        onCheckedChange={(checked) =>
                          setEditingModelTarget((prev) =>
                            prev
                              ? {
                                  ...prev,
                                  model: {
                                    ...prev.model,
                                    capabilities: { ...prev.model.capabilities, vision: checked },
                                  },
                                }
                              : prev
                          )
                        }
                      />
                    </label>
                    <label className="flex items-center justify-between rounded-lg border border-hairline bg-elevated px-3 py-2 cursor-pointer">
                      <span>{t('settings.models.capReasoning')}</span>
                      <Switch
                        checked={editingModelTarget.model.capabilities.reasoning}
                        onCheckedChange={(checked) =>
                          setEditingModelTarget((prev) =>
                            prev
                              ? {
                                  ...prev,
                                  model: {
                                    ...prev.model,
                                    capabilities: {
                                      ...prev.model.capabilities,
                                      reasoning: checked,
                                    },
                                  },
                                }
                              : prev
                          )
                        }
                      />
                    </label>
                    <label className="flex items-center justify-between rounded-lg border border-hairline bg-elevated px-3 py-2 cursor-pointer">
                      <span>{t('settings.models.capTools')}</span>
                      <Switch
                        checked={editingModelTarget.model.capabilities.tool_calling}
                        onCheckedChange={(checked) =>
                          setEditingModelTarget((prev) =>
                            prev
                              ? {
                                  ...prev,
                                  model: {
                                    ...prev.model,
                                    capabilities: {
                                      ...prev.model.capabilities,
                                      tool_calling: checked,
                                    },
                                  },
                                }
                              : prev
                          )
                        }
                      />
                    </label>
                  </div>
                </div>

                {/* Set as default model toggle */}
                <label className="flex items-center justify-between rounded-lg border border-hairline bg-panel/40 px-3.5 py-2.5 text-xs text-ink-secondary cursor-pointer">
                  <span>{t('settings.models.setDefaultModel')}</span>
                  <Switch
                    checked={editingModelTarget.isDefault}
                    onCheckedChange={(checked) =>
                      setEditingModelTarget((prev) => (prev ? { ...prev, isDefault: checked } : prev))
                    }
                  />
                </label>
              </div>

              <DialogFooter>
                <Button
                  type="button"
                  variant="secondary"
                  onClick={() => setEditingModelTarget(null)}
                >
                  {t('common.cancel')}
                </Button>
                <Button type="submit" disabled={savingModelConfig}>
                  <Save className="h-3.5 w-3.5" />
                  {savingModelConfig ? t('common.saving') : t('common.save')}
                </Button>
              </DialogFooter>
            </form>
          )}
        </DialogContent>
      </Dialog>

      {/* Dialog: Add / Edit Provider with Quick Presets & Auto /models Fetch */}
      <Dialog open={showProviderModal} onOpenChange={setShowProviderModal}>
        <DialogContent className="max-w-2xl max-h-[88vh] overflow-y-auto">
          <form onSubmit={handleSaveProvider} className="space-y-4">
            <DialogHeader>
              <DialogTitle>
                {editingExisting
                  ? t('settings.models.editProvider')
                  : t('settings.models.newProvider')}
              </DialogTitle>
            </DialogHeader>

            <div className="space-y-3.5 pt-1">
              {/* Quick Presets (when adding a new provider) */}
              {!editingExisting && (() => {
                const visiblePresets =
                  presetCategory === 'all'
                    ? PROVIDER_PRESETS
                    : PROVIDER_PRESETS.filter((pr) => pr.category === presetCategory);
                const activePreset = selectedPresetKey
                  ? PROVIDER_PRESETS.find((pr) => pr.key === selectedPresetKey)
                  : undefined;
                return (
                  <div className="space-y-2 rounded-xl border border-hairline bg-panel/45 p-3">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="text-xs font-medium text-ink">
                        {t('settings.models.quickPresets')}
                      </span>
                      <div className="inline-flex items-center rounded-lg border border-hairline bg-canvas p-0.5 text-[11px]">
                        {(
                          [
                            ['all', t('settings.models.presetCatAll')],
                            ['domestic', t('settings.models.presetCatDomestic')],
                            ['global', t('settings.models.presetCatGlobal')],
                            ['local', t('settings.models.presetCatLocal')],
                          ] as const
                        ).map(([cat, label]) => (
                          <button
                            key={cat}
                            type="button"
                            onClick={() => setPresetCategory(cat)}
                            className={`rounded-md px-2 py-0.5 transition-colors ${
                              presetCategory === cat
                                ? 'bg-active text-ink font-medium'
                                : 'text-ink-muted hover:text-ink'
                            }`}
                          >
                            {label}
                          </button>
                        ))}
                      </div>
                    </div>

                    <div className="flex flex-wrap gap-1.5 max-h-36 overflow-y-auto pr-0.5">
                      {visiblePresets.map((preset) => (
                        <button
                          key={preset.key}
                          type="button"
                          onClick={() => applyProviderPreset(preset)}
                          className={`rounded-lg border px-2.5 py-1 text-xs transition-colors ${
                            selectedPresetKey === preset.key || draft.base_url === preset.base_url
                              ? 'border-hairline-strong bg-active text-ink font-medium'
                              : 'border-hairline bg-elevated text-ink-secondary hover:bg-hover hover:text-ink'
                          }`}
                        >
                          {preset.label}
                        </button>
                      ))}
                    </div>

                    {activePreset && activePreset.models.length > 0 && (
                      <label className="flex items-center justify-between gap-2 border-t border-hairline/70 pt-2 text-[11px] text-ink-secondary cursor-pointer">
                        <span>
                          {t('settings.models.seedPresetModelsHint', {
                            count: activePreset.models.length,
                          })}
                        </span>
                        <Switch
                          checked={seedPresetModels}
                          onCheckedChange={(checked) => {
                            setSeedPresetModels(checked);
                            setDraft((prev) => ({
                              ...prev,
                              models: checked ? activePreset.models : [],
                            }));
                          }}
                        />
                      </label>
                    )}
                  </div>
                );
              })()}

              <div className="grid grid-cols-2 gap-3">
                <div className="space-y-1">
                  <label className="block text-xs text-ink-secondary">
                    {t('settings.models.providerName')}
                  </label>
                  <Input
                    required
                    value={draft.name}
                    onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                    placeholder={t('settings.models.providerNamePlaceholder')}
                  />
                </div>
                <div className="space-y-1">
                  <label className="block text-xs text-ink-secondary">
                    {t('settings.models.protocol')}
                  </label>
                  <SimpleSelect
                    value={draft.protocol}
                    onValueChange={(v) => {
                      const defaultUrls: Record<string, string> = {
                        openai_compatible: 'https://api.openai.com/v1',
                        anthropic: 'https://api.anthropic.com',
                        gemini: 'https://generativelanguage.googleapis.com',
                        ollama: 'http://127.0.0.1:11434',
                      };
                      const knownDefaults = new Set(Object.values(defaultUrls));
                      const nextUrl =
                        !draft.base_url.trim() || knownDefaults.has(draft.base_url.trim())
                          ? defaultUrls[v] ?? draft.base_url
                          : draft.base_url;
                      setDraft({ ...draft, protocol: v, base_url: nextUrl });
                      setDraftModels([]);
                      setDraftFetchError(null);
                    }}
                    options={[
                      { value: 'openai_compatible', label: t('settings.models.protocolOpenAI') },
                      { value: 'anthropic', label: t('settings.models.protocolAnthropic') },
                      { value: 'gemini', label: t('settings.models.protocolGemini') },
                      { value: 'ollama', label: t('settings.models.protocolOllama') },
                    ]}
                  />
                </div>
              </div>

              <div className="space-y-1">
                <label className="block text-xs text-ink-secondary">
                  {t('settings.models.baseUrl')}
                </label>
                <Input
                  type="url"
                  required
                  value={draft.base_url}
                  onChange={(e) => setDraft({ ...draft, base_url: e.target.value })}
                  placeholder={t('settings.models.baseUrlPlaceholder')}
                  className="font-mono"
                />
              </div>

              {/* API Key (auto-triggers /models discovery!) */}
              <div className="space-y-1">
                <div className="flex items-center justify-between">
                  <label className="block text-xs text-ink-secondary">
                    {t('settings.models.apiKey')}
                  </label>
                  <button
                    type="button"
                    disabled={fetchingDraftModels || !draft.base_url.trim()}
                    onClick={() => void fetchDraftModels({ silent: false })}
                    className="inline-flex items-center gap-1 text-xs text-ink hover:underline disabled:opacity-45"
                  >
                    {fetchingDraftModels ? (
                      <Loader2 className="h-3 w-3 animate-spin" />
                    ) : (
                      <RefreshCw className="h-3 w-3" />
                    )}
                    <span>
                      {fetchingDraftModels
                        ? t('settings.models.fetchingModels')
                        : t('settings.models.fetchModelsBtn')}
                    </span>
                  </button>
                </div>
                <Input
                  type="password"
                  value={draftApiKey}
                  onChange={(e) => setDraftApiKey(e.target.value)}
                  onBlur={() => {
                    if (draftApiKey.trim().length >= 8 && draftModels.length === 0) {
                      void fetchDraftModels({ silent: true });
                    }
                  }}
                  placeholder={
                    draft.protocol === 'ollama'
                      ? t('settings.models.apiKeyOptionalOllama')
                      : t('settings.models.apiKeyPlaceholder')
                  }
                  className="font-mono"
                />
                {draftModels.length > 0 && (
                  <p className="text-xs text-emerald-400">
                    {t('settings.models.fetchedModelsCount', { count: draftModels.length })}
                  </p>
                )}
                {draftFetchError && (
                  <p className="text-xs text-amber-400 truncate" title={draftFetchError}>
                    {t('settings.models.fetchModelsFailed', { error: draftFetchError })}
                  </p>
                )}
              </div>

              {/* Default Model Picker (searchable dropdown + custom ID fallback) */}
              <div className="space-y-1">
                <label className="block text-xs text-ink-secondary">
                  {t('settings.models.defaultModel')}
                </label>
                <ModelPickerField
                  value={draft.default_model ?? ''}
                  onChange={(val) => setDraft({ ...draft, default_model: val })}
                  models={draftModels}
                  loading={fetchingDraftModels}
                />
              </div>

              <div className="grid grid-cols-2 gap-3">
                <div className="space-y-1">
                  <label className="block text-xs text-ink-secondary">
                    {t('settings.models.fallbackContextTokens')}
                  </label>
                  <Input
                    type="number"
                    min={0}
                    max={10000000}
                    step={1}
                    value={draft.capabilities.max_context}
                    onChange={(e) =>
                      setDraft({
                        ...draft,
                        capabilities: {
                          ...draft.capabilities,
                          max_context: Math.max(0, parseInt(e.target.value, 10) || 0),
                        },
                      })
                    }
                    className="font-mono"
                  />
                </div>
                <div className="space-y-1">
                  <label className="block text-xs text-ink-secondary">
                    {t('settings.models.proxyUrl')}
                  </label>
                  <Input
                    value={draft.proxy_url ?? ''}
                    onChange={(e) => setDraft({ ...draft, proxy_url: e.target.value })}
                    placeholder={t('settings.models.proxyUrlPlaceholder')}
                    className="font-mono"
                  />
                </div>
              </div>
              <p className="text-xs text-ink-muted">
                {t('settings.models.maxContextHint', {
                  fallback: defaultCtxFallback.toLocaleString(),
                })}
              </p>
            </div>

            <DialogFooter>
              <Button
                type="button"
                variant="secondary"
                onClick={() => setShowProviderModal(false)}
              >
                {t('common.cancel')}
              </Button>
              <Button type="submit" disabled={savingProvider}>
                {savingProvider ? t('common.saving') : t('settings.models.saveProvider')}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Dialog: Quick Update API Key */}
      <Dialog open={Boolean(keyTargetId)} onOpenChange={(open) => !open && setKeyTargetId(null)}>
        <DialogContent className="max-w-sm">
          <form onSubmit={handleSaveApiKey} className="space-y-4">
            <DialogHeader>
              <DialogTitle>{t('settings.models.apiKey')}</DialogTitle>
            </DialogHeader>
            <Input
              type="password"
              required
              autoFocus
              value={keyInput}
              onChange={(e) => setKeyInput(e.target.value)}
              placeholder="sk-…"
              className="font-mono"
            />
            <DialogFooter>
              <Button type="button" variant="secondary" onClick={() => setKeyTargetId(null)}>
                {t('common.cancel')}
              </Button>
              <Button type="submit" disabled={savingKey}>
                {savingKey ? t('common.saving') : t('common.save')}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </div>
  );
};
