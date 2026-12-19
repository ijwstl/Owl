import React, { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Brain,
  Inbox,
  FileText,
  BookMarked,
  CalendarDays,
  Search,
  Save,
  Check,
  X,
  AlertTriangle,
  ExternalLink,
  RefreshCw,
  Plus,
  Pencil,
} from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type { MemoryCandidate, SearchHit } from '../types/owl';
import { estimateTokens, formatDateTime, todayISO } from '../utils/format';
import { Button } from '../components/ui/button';
import { Input } from '../components/ui/input';
import { Badge } from '../components/ui/badge';
import { Switch } from '../components/ui/switch';
import { SimpleSelect } from '../components/ui/select';
import { DatePicker } from '../components/ui/date-picker';

type MemorySubTab = 'inbox' | 'agents' | 'core' | 'daily';

export const MemoryWorkbench: React.FC = () => {
  const { t } = useTranslation();
  const config = useOwlStore((s) => s.config);
  const workspaces = useOwlStore((s) => s.workspaces);
  const memoryCandidates = useOwlStore((s) => s.memoryCandidates);
  const refreshMemoryCandidates = useOwlStore((s) => s.refreshMemoryCandidates);
  const patchConfigLive = useOwlStore((s) => s.patchConfigLive);
  const selectSession = useOwlStore((s) => s.selectSession);
  const pushToast = useOwlStore((s) => s.pushToast);

  const [tab, setTab] = useState<MemorySubTab>('inbox');

  // Search
  const [searchQ, setSearchQ] = useState('');
  const [searching, setSearching] = useState(false);
  const [searchHits, setSearchHits] = useState<SearchHit[] | null>(null);

  // Global Instructions (AGENTS.md)
  const [agentsPath, setAgentsPath] = useState('');
  const [agentsContent, setAgentsContent] = useState('');
  const [agentsDirty, setAgentsDirty] = useState(false);
  const [savingAgents, setSavingAgents] = useState(false);

  // Long-Term Memory (MEMORY.md)
  const [coreScope, setCoreScope] = useState<'global' | 'workspace'>('global');
  const [coreWsId, setCoreWsId] = useState('');
  const [corePath, setCorePath] = useState('');
  const [coreContent, setCoreContent] = useState('');
  const [coreDirty, setCoreDirty] = useState(false);
  const [savingCore, setSavingCore] = useState(false);

  // Daily Notes
  const [dailyScope, setDailyScope] = useState<'global' | 'workspace'>('global');
  const [dailyWsId, setDailyWsId] = useState('');
  const [dailyDate, setDailyDate] = useState(() => todayISO());
  const [dailyPath, setDailyPath] = useState('');
  const [dailyContent, setDailyContent] = useState('');
  const [dailyAppendText, setDailyAppendText] = useState('');
  const [appendingDaily, setAppendingDaily] = useState(false);

  // Review Inbox inline edit state
  const [editingCandId, setEditingCandId] = useState<string | null>(null);
  const [candDraft, setCandDraft] = useState('');
  const [busyCandId, setBusyCandId] = useState<string | null>(null);

  const rt = config?.runtime;
  const budget = rt?.memory_core_token_budget ?? 2000;

  useEffect(() => {
    if (!coreWsId && workspaces.length > 0) setCoreWsId(workspaces[0].id);
    if (!dailyWsId && workspaces.length > 0) setDailyWsId(workspaces[0].id);
  }, [workspaces, coreWsId, dailyWsId]);

  const loadAgents = async () => {
    try {
      const res = await owlApi.getAgentsMd();
      setAgentsPath(res.path ?? '');
      setAgentsContent(res.content ?? '');
      setAgentsDirty(false);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.loadSessionFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const loadCore = async () => {
    if (coreScope === 'workspace' && !coreWsId) {
      setCoreContent('');
      setCorePath('');
      return;
    }
    try {
      const res = await owlApi.getCoreMemory({
        scope: coreScope,
        workspace_id: coreScope === 'workspace' ? coreWsId : undefined,
      });
      setCorePath(res.path ?? '');
      setCoreContent(res.content ?? '');
      setCoreDirty(false);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.loadSessionFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const loadDaily = async () => {
    if (dailyScope === 'workspace' && !dailyWsId) {
      setDailyContent('');
      setDailyPath('');
      return;
    }
    try {
      const res = await owlApi.getDailyMemory({
        scope: dailyScope,
        workspace_id: dailyScope === 'workspace' ? dailyWsId : undefined,
        date: dailyDate,
      });
      setDailyPath(res.path ?? '');
      setDailyContent(res.content ?? '');
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.loadSessionFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  useEffect(() => {
    if (tab === 'inbox') void refreshMemoryCandidates();
    if (tab === 'agents') void loadAgents();
    if (tab === 'core') void loadCore();
    if (tab === 'daily') void loadDaily();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [tab, coreScope, coreWsId, dailyScope, dailyWsId, dailyDate]);

  const handleSaveAgents = async () => {
    setSavingAgents(true);
    try {
      await owlApi.saveAgentsMd(agentsContent);
      setAgentsDirty(false);
      pushToast({ level: 'success', title: t('memory.savedSuccess') });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setSavingAgents(false);
    }
  };

  const handleSaveCore = async () => {
    setSavingCore(true);
    try {
      await owlApi.saveCoreMemory({
        scope: coreScope,
        workspace_id: coreScope === 'workspace' ? coreWsId : undefined,
        content: coreContent,
      });
      setCoreDirty(false);
      pushToast({ level: 'success', title: t('memory.savedSuccess') });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setSavingCore(false);
    }
  };

  const handleAppendDaily = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!dailyAppendText.trim()) return;
    setAppendingDaily(true);
    try {
      const res = await owlApi.appendDailyMemory({
        scope: dailyScope,
        workspace_id: dailyScope === 'workspace' ? dailyWsId : undefined,
        date: dailyDate,
        entry: dailyAppendText.trim(),
      });
      setDailyContent(res.content ?? '');
      setDailyAppendText('');
      pushToast({ level: 'success', title: t('memory.savedSuccess') });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setAppendingDaily(false);
    }
  };

  const handleSearch = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!searchQ.trim()) {
      setSearchHits(null);
      return;
    }
    setSearching(true);
    try {
      const hits = await owlApi.searchMemory({ q: searchQ.trim(), top_k: 12 });
      setSearchHits(hits);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setSearching(false);
    }
  };

  const handleAcceptCandidate = async (cand: MemoryCandidate, edited?: string) => {
    setBusyCandId(cand.id);
    try {
      await owlApi.acceptMemoryCandidate(cand.id, edited);
      setEditingCandId(null);
      await refreshMemoryCandidates();
      pushToast({ level: 'success', title: t('memory.savedSuccess') });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setBusyCandId(null);
    }
  };

  const handleRejectCandidate = async (cand: MemoryCandidate) => {
    setBusyCandId(cand.id);
    try {
      await owlApi.rejectMemoryCandidate(cand.id);
      await refreshMemoryCandidates();
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setBusyCandId(null);
    }
  };

  const pendingCandidates = useMemo(
    () => memoryCandidates.filter((c) => c.status === 'pending'),
    [memoryCandidates]
  );

  const coreTokens = useMemo(() => estimateTokens(coreContent), [coreContent]);
  const agentsTokens = useMemo(() => estimateTokens(agentsContent), [agentsContent]);
  const coreRatio = Math.min(100, Math.round((coreTokens / Math.max(1, budget)) * 100));
  const coreMeterBar =
    coreTokens > budget
      ? 'bg-rose-500'
      : coreRatio >= 80
      ? 'bg-amber-500'
      : 'bg-emerald-500';

  const wsNameById = (id?: string) =>
    workspaces.find((w) => w.id === id)?.name ?? id?.slice(0, 10) ?? '—';

  const tierLabel = (tier: string) => {
    if (tier === 'L1_core') return t('memory.tierCore');
    if (tier === 'L2_daily') return t('memory.tierDaily');
    return t('memory.tierKnowledge');
  };

  return (
    <div className="flex flex-1 min-w-0 flex-col bg-canvas overflow-hidden">
      {/* Header & Live Switches */}
      <header className="shrink-0 border-b border-hairline bg-panel/50 px-6 py-4 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-3">
            <div className="flex h-9 w-9 items-center justify-center rounded-xl border border-hairline bg-elevated text-ink">
              <Brain className="h-4.5 w-4.5" />
            </div>
            <div>
              <h1 className="text-base font-semibold text-ink">{t('memory.title')}</h1>
              <p className="text-xs text-ink-muted">{t('memory.subtitle')}</p>
            </div>
          </div>

          <form onSubmit={handleSearch} className="flex items-center gap-2 w-full sm:w-96">
            <div className="relative flex-1">
              <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-ink-muted" />
              <Input
                value={searchQ}
                onChange={(e) => {
                  setSearchQ(e.target.value);
                  if (!e.target.value.trim()) setSearchHits(null);
                }}
                placeholder={t('memory.searchPlaceholder')}
                className="pl-9 h-9"
              />
            </div>
            <Button type="submit" variant="secondary" disabled={searching}>
              {t('memory.searchBtn')}
            </Button>
          </form>
        </div>

        {/* Live Memory Switches */}
        <div className="flex flex-wrap items-center gap-3 text-sm">
          <label className="inline-flex items-center gap-2.5 rounded-lg border border-hairline bg-elevated px-3 py-1.5 cursor-pointer">
            <Switch
              checked={rt?.memory_enabled ?? true}
              onCheckedChange={(checked) =>
                void patchConfigLive(
                  { runtime: { memory_enabled: checked } },
                  t('toasts.configSaved')
                )
              }
            />
            <span className="text-xs font-medium text-ink">{t('memory.masterSwitch')}</span>
          </label>

          <label
            className={`inline-flex items-center gap-2.5 rounded-lg border border-hairline bg-elevated px-3 py-1.5 cursor-pointer ${
              !(rt?.memory_enabled ?? true) ? 'opacity-45' : ''
            }`}
          >
            <Switch
              disabled={!(rt?.memory_enabled ?? true)}
              checked={rt?.global_memory_enabled ?? true}
              onCheckedChange={(checked) =>
                void patchConfigLive(
                  { runtime: { global_memory_enabled: checked } },
                  t('toasts.configSaved')
                )
              }
            />
            <span className="text-xs text-ink-secondary">{t('memory.globalSwitch')}</span>
          </label>

          <label
            className={`inline-flex items-center gap-2.5 rounded-lg border border-hairline bg-elevated px-3 py-1.5 cursor-pointer ${
              !(rt?.memory_enabled ?? true) ? 'opacity-45' : ''
            }`}
          >
            <Switch
              disabled={!(rt?.memory_enabled ?? true)}
              checked={rt?.workspace_memory_enabled ?? true}
              onCheckedChange={(checked) =>
                void patchConfigLive(
                  { runtime: { workspace_memory_enabled: checked } },
                  t('toasts.configSaved')
                )
              }
            />
            <span className="text-xs text-ink-secondary">{t('memory.workspaceSwitch')}</span>
          </label>

          <div className="flex items-center gap-2 ml-auto">
            <span className="text-xs text-ink-muted">{t('memory.modeLabel')}</span>
            <SimpleSelect
              value={rt?.memory_mode ?? 'gated_auto'}
              onValueChange={(v) =>
                void patchConfigLive(
                  { runtime: { memory_mode: v } },
                  t('toasts.configSaved')
                )
              }
              options={[
                { value: 'gated_auto', label: t('memory.modeGatedAuto') },
                { value: 'manual', label: t('memory.modeManual') },
              ]}
              className="h-8 w-44 text-xs"
            />
          </div>
        </div>

        {/* Sub-navigation Tabs ordered from Low (Daily Notes) to High (Global Instructions) */}
        <div className="inline-flex items-center gap-1 rounded-xl border border-hairline bg-rail p-1">
          {[
            {
              id: 'daily' as MemorySubTab,
              label: t('memory.tabDaily'),
              icon: <CalendarDays className="h-3.5 w-3.5" />,
            },
            {
              id: 'inbox' as MemorySubTab,
              label: t('memory.tabInbox'),
              icon: <Inbox className="h-3.5 w-3.5" />,
              badge: pendingCandidates.length,
            },
            {
              id: 'core' as MemorySubTab,
              label: t('memory.tabLongTerm'),
              icon: <BookMarked className="h-3.5 w-3.5" />,
            },
            {
              id: 'agents' as MemorySubTab,
              label: t('memory.tabInstructions'),
              icon: <FileText className="h-3.5 w-3.5" />,
            },
          ].map((item) => {
            const active = tab === item.id;
            return (
              <button
                key={item.id}
                type="button"
                onClick={() => {
                  setTab(item.id);
                  setSearchHits(null);
                }}
                className={`inline-flex items-center gap-1.5 rounded-lg border px-3.5 py-1.5 text-xs font-medium transition-all ${
                  active
                    ? 'border-hairline-strong bg-elevated text-ink shadow-[0_2px_6px_rgba(0,0,0,0.12),0_1px_2px_rgba(0,0,0,0.06)]'
                    : 'border-transparent text-ink-secondary hover:text-ink hover:bg-hover/70'
                }`}
              >
                {item.icon}
                <span>{item.label}</span>
                {item.badge !== undefined && item.badge > 0 && (
                  <span className="rounded-full bg-amber-500 px-1.5 text-[10px] font-semibold text-white">
                    {item.badge}
                  </span>
                )}
              </button>
            );
          })}
        </div>
      </header>

      {/* Search Results Overlay */}
      {searchHits !== null && (
        <div className="border-b border-hairline bg-panel/80 px-6 py-3.5 max-h-72 overflow-y-auto space-y-2.5">
          <div className="flex items-center justify-between text-xs">
            <span className="font-medium text-ink">
              {t('memory.tabSearch')} ({searchHits.length})
            </span>
            <button
              type="button"
              onClick={() => {
                setSearchHits(null);
                setSearchQ('');
              }}
              className="text-ink-muted hover:text-ink"
            >
              {t('common.close')}
            </button>
          </div>
          {searchHits.length === 0 ? (
            <p className="text-xs text-ink-muted">{t('memory.searchNoResults')}</p>
          ) : (
            <div className="grid gap-2.5 md:grid-cols-2">
              {searchHits.map((hit) => (
                <div
                  key={hit.chunk.id}
                  className="rounded-xl border border-hairline bg-elevated p-3 text-xs space-y-1.5"
                >
                  <div className="flex items-center justify-between gap-2">
                    <div className="flex items-center gap-1.5">
                      <Badge variant="default">{tierLabel(hit.chunk.tier)}</Badge>
                      <span className="text-ink-muted">
                        {hit.chunk.scope === 'global'
                          ? t('common.global')
                          : wsNameById(hit.chunk.workspace_id)}
                      </span>
                    </div>
                    <span className="font-mono text-ink-muted">{hit.score.toFixed(3)}</span>
                  </div>
                  <p className="text-ink whitespace-pre-wrap line-clamp-4">{hit.chunk.content}</p>
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {/* Main Content */}
      <div className="flex-1 min-h-0 overflow-y-auto p-6">
        {/* TAB: Review Inbox */}
        {tab === 'inbox' && (
          <div className="owl-view-enter mx-auto max-w-4xl space-y-4">
            <div className="flex items-center justify-between">
              <p className="text-sm text-ink-secondary">{t('memory.subtitle')}</p>
              <Button
                variant="secondary"
                size="sm"
                onClick={() => void refreshMemoryCandidates()}
              >
                <RefreshCw className="h-3.5 w-3.5" />
                {t('common.refresh')}
              </Button>
            </div>

            {pendingCandidates.length === 0 ? (
              <div className="rounded-xl border border-dashed border-hairline bg-panel/40 py-16 text-center space-y-2">
                <Inbox className="mx-auto h-8 w-8 text-ink-muted opacity-40" />
                <p className="text-sm text-ink-secondary">{t('memory.inboxEmpty')}</p>
              </div>
            ) : (
              <div className="space-y-3">
                {pendingCandidates.map((cand) => {
                  const isEditing = editingCandId === cand.id;
                  const busy = busyCandId === cand.id;
                  const hasConflict = Boolean(cand.conflict_chunk_id);

                  return (
                    <div
                      key={cand.id}
                      className={`rounded-xl border p-4 space-y-3 ${
                        hasConflict
                          ? 'border-amber-500/40 bg-amber-500/[0.04]'
                          : 'border-hairline bg-elevated'
                      }`}
                    >
                      <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                        <div className="flex flex-wrap items-center gap-2">
                          <Badge variant="secondary">
                            {cand.scope === 'global'
                              ? t('common.global')
                              : wsNameById(cand.workspace_id)}
                          </Badge>
                          <Badge variant="default">
                            {cand.target_tier === 'L1_core'
                              ? t('memory.inboxTargetLongTerm')
                              : t('memory.inboxTargetDaily')}
                          </Badge>
                          {hasConflict && (
                            <Badge variant="warning">
                              <AlertTriangle className="h-3 w-3" />
                              {t('memory.inboxConflictWarning')}
                            </Badge>
                          )}
                        </div>

                        <div className="flex items-center gap-3 text-ink-muted">
                          {cand.source_session_id && (
                            <button
                              type="button"
                              onClick={() => void selectSession(cand.source_session_id!)}
                              className="inline-flex items-center gap-1 text-ink hover:underline"
                            >
                              <span>{t('memory.inboxSourceSession')}</span>
                              <ExternalLink className="h-3 w-3" />
                            </button>
                          )}
                          <span>{formatDateTime(cand.created_at)}</span>
                        </div>
                      </div>

                      {cand.conflict_content && (
                        <div className="rounded-lg border border-amber-500/25 bg-rail px-3 py-2 text-xs space-y-1">
                          <p className="text-ink-secondary whitespace-pre-wrap">
                            {cand.conflict_content}
                          </p>
                        </div>
                      )}

                      {isEditing ? (
                        <textarea
                          rows={4}
                          value={candDraft}
                          onChange={(e) => setCandDraft(e.target.value)}
                          className="owl-input font-mono text-xs"
                        />
                      ) : (
                        <div className="rounded-lg border border-hairline bg-canvas px-3.5 py-2.5 text-sm text-ink whitespace-pre-wrap leading-relaxed">
                          {cand.proposed_content}
                        </div>
                      )}

                      <div className="flex flex-wrap items-center justify-end gap-2">
                        <Button
                          variant="secondary"
                          size="sm"
                          disabled={busy}
                          onClick={() => void handleRejectCandidate(cand)}
                          className="text-rose-400"
                        >
                          <X className="h-3.5 w-3.5" />
                          {t('memory.inboxReject')}
                        </Button>

                        {isEditing ? (
                          <>
                            <Button
                              variant="ghost"
                              size="sm"
                              onClick={() => setEditingCandId(null)}
                            >
                              {t('common.cancel')}
                            </Button>
                            <Button
                              size="sm"
                              disabled={busy || !candDraft.trim()}
                              onClick={() => void handleAcceptCandidate(cand, candDraft.trim())}
                              className="bg-emerald-600 text-white hover:bg-emerald-500"
                            >
                              <Check className="h-3.5 w-3.5" />
                              {t('memory.inboxAccept')}
                            </Button>
                          </>
                        ) : (
                          <>
                            <Button
                              variant="secondary"
                              size="sm"
                              disabled={busy}
                              onClick={() => {
                                setEditingCandId(cand.id);
                                setCandDraft(cand.proposed_content);
                              }}
                            >
                              <Pencil className="h-3.5 w-3.5" />
                              {t('common.edit')}
                            </Button>
                            <Button
                              size="sm"
                              disabled={busy}
                              onClick={() => void handleAcceptCandidate(cand)}
                              className="bg-emerald-600 text-white hover:bg-emerald-500"
                            >
                              <Check className="h-3.5 w-3.5" />
                              {t('memory.inboxAccept')}
                            </Button>
                          </>
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        )}

        {/* TAB: Global Instructions (AGENTS.md) */}
        {tab === 'agents' && (
          <div className="owl-view-enter mx-auto max-w-4xl h-full flex flex-col gap-3.5">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="space-y-1">
                <p className="text-sm text-ink-secondary">{t('memory.instructionsHint')}</p>
                <div className="font-mono text-xs text-ink-muted">
                  {agentsPath || 'AGENTS.md'} · ~{agentsTokens} tokens
                </div>
              </div>
              <Button
                disabled={savingAgents || !agentsDirty}
                onClick={() => void handleSaveAgents()}
              >
                <Save className="h-4 w-4" />
                {savingAgents
                  ? t('common.saving')
                  : agentsDirty
                  ? t('common.save')
                  : t('common.saved')}
              </Button>
            </div>
            <textarea
              value={agentsContent}
              onChange={(e) => {
                setAgentsContent(e.target.value);
                setAgentsDirty(true);
              }}
              className="owl-input flex-1 min-h-[440px] font-mono text-sm leading-relaxed p-4 resize-none"
            />
          </div>
        )}

        {/* TAB: Long-Term Memory (MEMORY.md) */}
        {tab === 'core' && (
          <div className="owl-view-enter mx-auto max-w-4xl h-full flex flex-col gap-3.5">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="flex flex-wrap items-center gap-2">
                <div className="inline-flex rounded-lg border border-hairline bg-panel p-0.5 text-xs">
                  <button
                    type="button"
                    onClick={() => setCoreScope('global')}
                    className={`rounded-md px-3 py-1.5 transition-colors ${
                      coreScope === 'global'
                        ? 'bg-active text-ink font-medium'
                        : 'text-ink-secondary hover:text-ink'
                    }`}
                  >
                    {t('memory.scopeGlobal')}
                  </button>
                  <button
                    type="button"
                    onClick={() => setCoreScope('workspace')}
                    className={`rounded-md px-3 py-1.5 transition-colors ${
                      coreScope === 'workspace'
                        ? 'bg-active text-ink font-medium'
                        : 'text-ink-secondary hover:text-ink'
                    }`}
                  >
                    {t('memory.scopeWorkspace')}
                  </button>
                </div>

                {coreScope === 'workspace' && (
                  <SimpleSelect
                    value={coreWsId}
                    onValueChange={setCoreWsId}
                    placeholder={t('memory.selectWorkspace')}
                    disabled={workspaces.length === 0}
                    options={
                      workspaces.length === 0
                        ? [{ value: '', label: t('common.none') }]
                        : workspaces.map((ws) => ({ value: ws.id, label: ws.name }))
                    }
                    className="w-56 h-9"
                  />
                )}
              </div>

              <Button
                disabled={savingCore || !coreDirty || (coreScope === 'workspace' && !coreWsId)}
                onClick={() => void handleSaveCore()}
              >
                <Save className="h-4 w-4" />
                {savingCore
                  ? t('common.saving')
                  : coreDirty
                  ? t('common.save')
                  : t('common.saved')}
              </Button>
            </div>

            <p className="text-xs text-ink-muted">{t('memory.longTermHint')}</p>

            {/* Token Budget Meter */}
            <div className="rounded-xl border border-hairline bg-panel/60 px-4 py-3 space-y-2">
              <div className="flex items-center justify-between text-xs">
                <span className="font-mono text-ink-muted truncate">
                  {corePath || 'MEMORY.md'}
                </span>
                <span className="font-mono font-medium text-ink">
                  {t('memory.tokenBudget', { used: coreTokens, budget })} ({coreRatio}%)
                </span>
              </div>
              <div className="h-1.5 w-full overflow-hidden rounded-full bg-rail">
                <div
                  className={`h-full transition-all duration-200 ${coreMeterBar}`}
                  style={{ width: `${coreRatio}%` }}
                />
              </div>
              {coreTokens > budget && (
                <p className="text-xs text-rose-400">{t('memory.overBudgetWarning')}</p>
              )}
            </div>

            <textarea
              value={coreContent}
              disabled={coreScope === 'workspace' && !coreWsId}
              onChange={(e) => {
                setCoreContent(e.target.value);
                setCoreDirty(true);
              }}
              className="owl-input flex-1 min-h-[380px] font-mono text-sm leading-relaxed p-4 resize-none"
            />
          </div>
        )}

        {/* TAB: Daily Notes */}
        {tab === 'daily' && (
          <div className="owl-view-enter mx-auto max-w-4xl space-y-4">
            <div className="flex flex-wrap items-center gap-3">
              <div className="inline-flex rounded-lg border border-hairline bg-panel p-0.5 text-xs">
                <button
                  type="button"
                  onClick={() => setDailyScope('global')}
                  className={`rounded-md px-3 py-1.5 transition-colors ${
                    dailyScope === 'global'
                      ? 'bg-active text-ink font-medium'
                      : 'text-ink-secondary hover:text-ink'
                  }`}
                >
                  {t('memory.scopeGlobal')}
                </button>
                <button
                  type="button"
                  onClick={() => setDailyScope('workspace')}
                  className={`rounded-md px-3 py-1.5 transition-colors ${
                    dailyScope === 'workspace'
                      ? 'bg-active text-ink font-medium'
                      : 'text-ink-secondary hover:text-ink'
                  }`}
                >
                  {t('memory.scopeWorkspace')}
                </button>
              </div>

              {dailyScope === 'workspace' && (
                <SimpleSelect
                  value={dailyWsId}
                  onValueChange={setDailyWsId}
                  placeholder={t('memory.selectWorkspace')}
                  disabled={workspaces.length === 0}
                  options={
                    workspaces.length === 0
                      ? [{ value: '', label: t('common.none') }]
                      : workspaces.map((ws) => ({ value: ws.id, label: ws.name }))
                  }
                  className="w-56 h-9"
                />
              )}

              <DatePicker
                value={dailyDate}
                onChange={setDailyDate}
                className="w-44 h-9"
              />
            </div>

            <form onSubmit={handleAppendDaily} className="flex items-center gap-2">
              <Input
                value={dailyAppendText}
                disabled={dailyScope === 'workspace' && !dailyWsId}
                onChange={(e) => setDailyAppendText(e.target.value)}
                placeholder={t('memory.dailyAppendPlaceholder')}
              />
              <Button
                type="submit"
                disabled={
                  appendingDaily ||
                  !dailyAppendText.trim() ||
                  (dailyScope === 'workspace' && !dailyWsId)
                }
              >
                <Plus className="h-4 w-4" />
                {t('memory.dailyAppendBtn')}
              </Button>
            </form>

            <div className="rounded-xl border border-hairline bg-panel/50 overflow-hidden">
              <div className="border-b border-hairline px-4 py-2 font-mono text-xs text-ink-muted">
                {dailyPath || `${dailyDate}.md`}
              </div>
              <pre className="min-h-[320px] p-4 font-mono text-sm leading-relaxed text-ink-secondary whitespace-pre-wrap">
                {dailyContent || t('memory.dailyEmpty')}
              </pre>
            </div>
          </div>
        )}
      </div>
    </div>
  );
};
