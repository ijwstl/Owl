import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Plus,
  KeyRound,
  Trash2,
  Zap,
  Lock,
  CheckCircle2,
  XCircle,
  Save,
  RefreshCw,
  Loader2,
  Search,
  Database,
} from 'lucide-react';
import { owlApi } from '../../api/client';
import { useOwlStore } from '../../store/useOwlStore';
import type {
  ModelProviderConfig,
  ModelProviderView,
  ModelRoles,
  ProviderTestResult,
  RemoteModelMeta,
  RetrievalStats,
} from '../../types/owl';
import { isPathLocked } from '../../utils/format';
import { Button } from '../../components/ui/button';
import { Input } from '../../components/ui/input';
import { Badge } from '../../components/ui/badge';
import { Switch } from '../../components/ui/switch';
import { SimpleSelect } from '../../components/ui/select';
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '../../components/ui/dialog';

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
                </button>
              ))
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

  // Per-provider discovered models cache (populated via GET /models)
  const [modelsByProvider, setModelsByProvider] = useState<Record<string, RemoteModelMeta[]>>({});
  const [fetchingProviderId, setFetchingProviderId] = useState<string | null>(null);

  // Roles form
  const [roles, setRoles] = useState<ModelRoles>({
    primary_provider_id: '',
    primary_model: '',
    light_provider_id: '',
    light_model: '',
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
    enabled: true,
  });
  const [draftApiKey, setDraftApiKey] = useState('');
  const [draftModels, setDraftModels] = useState<RemoteModelMeta[]>([]);
  const [fetchingDraftModels, setFetchingDraftModels] = useState(false);
  const [draftFetchError, setDraftFetchError] = useState<string | null>(null);
  const [savingProvider, setSavingProvider] = useState(false);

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

  const fetchSavedProviderModels = useCallback(async (providerId: string, silent = true) => {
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
  }, [pushToast, t]);

  const loadProviders = useCallback(async () => {
    setLoading(true);
    try {
      const list = await owlApi.listModelProviders();
      setProviders(list);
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
  }, [loadProviders, loadRetrievalStats]);

  useEffect(() => {
    if (config?.models?.roles) {
      setRoles({
        primary_provider_id: config.models.roles.primary_provider_id ?? '',
        primary_model: config.models.roles.primary_model ?? '',
        light_provider_id: config.models.roles.light_provider_id ?? '',
        light_model: config.models.roles.light_model ?? '',
        embedding_provider_id: config.models.roles.embedding_provider_id ?? '',
        embedding_model: config.models.roles.embedding_model ?? '',
      });
    }
  }, [config]);

  // Auto-fetch models for providers selected in Role Routing when not cached yet
  useEffect(() => {
    const selectedIds = new Set(
      [roles.primary_provider_id, roles.light_provider_id, roles.embedding_provider_id].filter(
        Boolean
      ) as string[]
    );
    for (const pid of selectedIds) {
      if (modelsByProvider[pid] === undefined && providers.some((p) => p.id === pid)) {
        void fetchSavedProviderModels(pid, true);
      }
    }
  }, [
    roles.primary_provider_id,
    roles.light_provider_id,
    roles.embedding_provider_id,
    providers,
    modelsByProvider,
    fetchSavedProviderModels,
  ]);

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
    [draft.base_url, draft.id, draft.protocol, draft.proxy_url, draft.default_model, draftApiKey, editingExisting, pushToast, t]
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
      enabled: true,
    });
    setDraftApiKey('');
    setDraftModels([]);
    setDraftFetchError(null);
    setShowProviderModal(true);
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
      enabled: p.enabled,
    });
    setDraftApiKey('');
    setDraftModels(modelsByProvider[p.id] ?? []);
    setDraftFetchError(null);
    setShowProviderModal(true);
    if (!modelsByProvider[p.id] && p.has_api_key) {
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
      await owlApi.upsertModelProvider({
        ...draft,
        id,
        name: draft.name.trim() || id,
        base_url: draft.base_url.trim(),
        proxy_url: draft.proxy_url?.trim() || undefined,
        default_model: draft.default_model?.trim() || undefined,
      });
      if (draftApiKey.trim()) {
        await owlApi.setProviderApiKey(id, draftApiKey.trim());
      }
      if (draftModels.length > 0) {
        setModelsByProvider((prev) => ({ ...prev, [id]: draftModels }));
        setProviderModelsCache(id, draftModels);
      }
      // If user has no primary model configured yet, auto-bind this provider + default_model for instant usability!
      if (!roles.primary_provider_id && draft.default_model?.trim()) {
        await owlApi.updateModelRoles({
          ...roles,
          primary_provider_id: id,
          primary_model: draft.default_model.trim(),
        });
      }
      setShowProviderModal(false);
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
      // Automatically fetch /models right after updating key!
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
        setModelsByProvider((prev) => ({
          ...prev,
          [id]: res.models!.map((m) => ({ id: m.id, name: m.name })),
        }));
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

  return (
    <div className="space-y-6">
      {/* Providers Section */}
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
          <div className="space-y-3">
            {providers.map((p) => {
              const tr = testResults[p.id];
              const cachedModels = modelsByProvider[p.id];
              const isLocked = Boolean(p.locked || modelsLocked);

              return (
                <div
                  key={p.id}
                  className="rounded-xl border border-hairline bg-elevated p-4 space-y-3"
                >
                  <div className="flex flex-wrap items-start justify-between gap-3">
                    <div className="space-y-1 min-w-0">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-sm font-semibold text-ink">{p.name || p.id}</span>
                        <Badge variant="default" className="font-mono">
                          {p.protocol}
                        </Badge>
                        {p.default_model && (
                          <Badge variant="secondary" className="font-mono">
                            {p.default_model}
                          </Badge>
                        )}
                        {cachedModels && cachedModels.length > 0 && (
                          <Badge variant="success">
                            {t('settings.models.fetchedModelsCount', {
                              count: cachedModels.length,
                            })}
                          </Badge>
                        )}
                        {isLocked && (
                          <Badge variant="warning">
                            <Lock className="h-3 w-3" />
                            {t('common.locked')}
                          </Badge>
                        )}
                      </div>
                      <div className="font-mono text-xs text-ink-muted break-all">
                        {p.base_url}
                        {p.capabilities?.max_context
                          ? ` · ${p.capabilities.max_context.toLocaleString()} ctx`
                          : ''}
                      </div>
                    </div>

                    <div className="flex items-center gap-1.5 shrink-0">
                      <Button
                        variant="secondary"
                        size="sm"
                        disabled={fetchingProviderId === p.id}
                        onClick={() => void fetchSavedProviderModels(p.id, false)}
                      >
                        <RefreshCw
                          className={`h-3.5 w-3.5 ${
                            fetchingProviderId === p.id ? 'animate-spin' : ''
                          }`}
                        />
                        {t('settings.models.fetchModelsBtn')}
                      </Button>
                      <Button
                        variant="secondary"
                        size="sm"
                        disabled={testingId === p.id}
                        onClick={() => void handleTest(p.id)}
                      >
                        <Zap className="h-3.5 w-3.5 text-amber-400" />
                        {testingId === p.id
                          ? t('settings.models.testing')
                          : t('settings.models.testConnection')}
                      </Button>
                      <Button
                        variant="secondary"
                        size="sm"
                        disabled={isLocked}
                        onClick={() => openEditProviderDialog(p)}
                      >
                        {t('common.edit')}
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon"
                        disabled={isLocked}
                        onClick={() => void handleDeleteProvider(p.id)}
                        className="text-ink-muted hover:text-rose-400"
                        title={t('common.delete')}
                      >
                        <Trash2 className="h-4 w-4" />
                      </Button>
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
                        <span className="text-ink-muted">{t('settings.models.apiKeyMissing')}</span>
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
                      className={`flex items-center gap-2 rounded-lg px-3 py-2 text-xs ${
                        tr.ok
                          ? 'bg-emerald-500/10 text-emerald-300 border border-emerald-500/25'
                          : 'bg-rose-500/10 text-rose-300 border border-rose-500/25'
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
              );
            })}
          </div>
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
          <div className="grid gap-4 md:grid-cols-2">
            {/* Primary */}
            <div className="space-y-1.5">
              <label className="block text-xs font-medium text-ink">
                {t('settings.models.rolePrimary')}
              </label>
              <SimpleSelect
                disabled={rolesLocked}
                value={roles.primary_provider_id}
                onValueChange={(pid) => {
                  const prov = providers.find((x) => x.id === pid);
                  setRoles({
                    ...roles,
                    primary_provider_id: pid,
                    primary_model: prov?.default_model || roles.primary_model,
                  });
                }}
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
                models={modelsByProvider[roles.primary_provider_id] ?? []}
                loading={fetchingProviderId === roles.primary_provider_id}
              />
            </div>

            {/* Light */}
            <div className="space-y-1.5">
              <label className="block text-xs font-medium text-ink">
                {t('settings.models.roleLight')}
              </label>
              <SimpleSelect
                disabled={rolesLocked}
                value={roles.light_provider_id ?? ''}
                onValueChange={(pid) => setRoles({ ...roles, light_provider_id: pid })}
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
                models={
                  roles.light_provider_id
                    ? modelsByProvider[roles.light_provider_id] ?? []
                    : []
                }
                loading={Boolean(
                  roles.light_provider_id && fetchingProviderId === roles.light_provider_id
                )}
              />
            </div>

            {/* Embedding */}
            <div className="space-y-1.5">
              <label className="block text-xs font-medium text-ink">
                {t('settings.models.roleEmbedding')}
              </label>
              <SimpleSelect
                disabled={rolesLocked}
                value={roles.embedding_provider_id ?? ''}
                onValueChange={(pid) => setRoles({ ...roles, embedding_provider_id: pid })}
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
                models={
                  roles.embedding_provider_id
                    ? modelsByProvider[roles.embedding_provider_id] ?? []
                    : []
                }
                loading={Boolean(
                  roles.embedding_provider_id &&
                    fetchingProviderId === roles.embedding_provider_id
                )}
              />
            </div>
          </div>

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

      {/* Dialog: Add / Edit Provider with Auto /models Fetch */}
      <Dialog open={showProviderModal} onOpenChange={setShowProviderModal}>
        <DialogContent className="max-w-lg">
          <form onSubmit={handleSaveProvider} className="space-y-4">
            <DialogHeader>
              <DialogTitle>
                {editingExisting
                  ? t('settings.models.editProvider')
                  : t('settings.models.newProvider')}
              </DialogTitle>
            </DialogHeader>

            <div className="space-y-3.5 pt-1">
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
                    {t('settings.models.maxContextTokens')}
                  </label>
                  <Input
                    type="number"
                    min={0}
                    step={4096}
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

              <div className="flex flex-wrap gap-5 pt-1 text-xs text-ink-secondary">
                <label className="inline-flex items-center gap-2 cursor-pointer">
                  <Switch
                    checked={draft.capabilities.tool_calling}
                    onCheckedChange={(checked) =>
                      setDraft({
                        ...draft,
                        capabilities: { ...draft.capabilities, tool_calling: checked },
                      })
                    }
                  />
                  <span>{t('settings.models.capTools')}</span>
                </label>
                <label className="inline-flex items-center gap-2 cursor-pointer">
                  <Switch
                    checked={draft.capabilities.reasoning}
                    onCheckedChange={(checked) =>
                      setDraft({
                        ...draft,
                        capabilities: { ...draft.capabilities, reasoning: checked },
                      })
                    }
                  />
                  <span>{t('settings.models.capReasoning')}</span>
                </label>
                <label className="inline-flex items-center gap-2 cursor-pointer">
                  <Switch
                    checked={draft.capabilities.vision}
                    onCheckedChange={(checked) =>
                      setDraft({
                        ...draft,
                        capabilities: { ...draft.capabilities, vision: checked },
                      })
                    }
                  />
                  <span>{t('settings.models.capVision')}</span>
                </label>
              </div>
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
