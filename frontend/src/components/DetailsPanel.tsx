import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Terminal,
  FileCode2,
  FolderCog,
  FolderPlus,
  Blocks,
  Sparkles,
  Plug,
  PlugZap,
  Wrench,
  ExternalLink,
  X,
  RefreshCw,
  Square,
  Bell,
  BellOff,
  Copy,
  Check,
  Trash2,
  Lock,
  Unlock,
  AlertTriangle,
  ChevronDown,
  ChevronRight,
} from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type { MemoryStorageMode, RightPanelTab, SessionCapabilities } from '../types/owl';
import { formatDurationMs } from '../utils/format';
import { Button } from './ui/button';
import { Badge } from './ui/badge';
import { Switch } from './ui/switch';
import { Input } from './ui/input';
import { SimpleSelect } from './ui/select';

const LAYER_BAR_CLASSES: Record<string, string> = {
  P0: 'bg-zinc-400',
  P1: 'bg-zinc-300',
  P2: 'bg-sky-400',
  P3: 'bg-emerald-400',
  P4: 'bg-amber-400',
};

interface DetailsPanelProps {
  width?: number;
}

export const DetailsPanel: React.FC<DetailsPanelProps> = ({ width = 380 }) => {
  const { t } = useTranslation();
  const rightPanelOpen = useOwlStore((s) => s.rightPanelOpen);
  const rightPanelTab = useOwlStore((s) => s.rightPanelTab);
  const setRightPanelOpen = useOwlStore((s) => s.setRightPanelOpen);
  const setRightPanelTab = useOwlStore((s) => s.setRightPanelTab);

  const activeSessionId = useOwlStore((s) => s.activeSessionId);
  const sessions = useOwlStore((s) => s.sessions);
  const workspaces = useOwlStore((s) => s.workspaces);
  const jobsBySession = useOwlStore((s) => s.jobsBySession);
  const jobLogsById = useOwlStore((s) => s.jobLogsById);
  const promptPreview = useOwlStore((s) => s.promptPreview);
  const promptPreviewLoading = useOwlStore((s) => s.promptPreviewLoading);

  const loadJobLog = useOwlStore((s) => s.loadJobLog);
  const setJobNotifyMode = useOwlStore((s) => s.setJobNotifyMode);
  const killJob = useOwlStore((s) => s.killJob);
  const refreshJobs = useOwlStore((s) => s.refreshJobs);
  const loadPromptPreview = useOwlStore((s) => s.loadPromptPreview);
  const refreshWorkspaces = useOwlStore((s) => s.refreshWorkspaces);
  const setActiveAppView = useOwlStore((s) => s.setActiveAppView);
  const pushToast = useOwlStore((s) => s.pushToast);

  const [capabilities, setCapabilities] = useState<SessionCapabilities | null>(null);
  const [capabilitiesLoading, setCapabilitiesLoading] = useState(false);
  const [reconnectingMcpId, setReconnectingMcpId] = useState<string | null>(null);

  const [selectedJobId, setSelectedJobId] = useState<string | null>(null);
  const [nowTick, setNowTick] = useState(() => Date.now());
  const [copiedPrompt, setCopiedPrompt] = useState(false);
  const [showRawPrompt, setShowRawPrompt] = useState(false);
  const [expandedSections, setExpandedSections] = useState<Record<number, boolean>>({
    0: true,
    1: true,
  });

  const [pickingFolder, setPickingFolder] = useState(false);
  const [showManualPath, setShowManualPath] = useState(false);
  const [manualPathInput, setManualPathInput] = useState('');
  const [newPathReadonly, setNewPathReadonly] = useState(false);
  const [wsBusy, setWsBusy] = useState(false);

  const logEndRef = useRef<HTMLDivElement | null>(null);

  const activeSession = useMemo(
    () => sessions.find((s) => s.id === activeSessionId) ?? null,
    [sessions, activeSessionId]
  );

  const activeWorkspace = useMemo(
    () =>
      activeSession?.workspace_id
        ? workspaces.find((w) => w.id === activeSession.workspace_id) ?? null
        : null,
    [workspaces, activeSession]
  );

  const sessionJobs = useMemo(
    () => (activeSessionId ? jobsBySession[activeSessionId] ?? [] : []),
    [jobsBySession, activeSessionId]
  );

  const hasRunningJobs = sessionJobs.some((j) => j.status === 'running');

  useEffect(() => {
    if (!rightPanelOpen || !hasRunningJobs) return;
    const timer = setInterval(() => setNowTick(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [rightPanelOpen, hasRunningJobs]);

  useEffect(() => {
    if (sessionJobs.length === 0) {
      setSelectedJobId(null);
      return;
    }
    if (!selectedJobId || !sessionJobs.some((j) => j.id === selectedJobId)) {
      const first = sessionJobs[0];
      setSelectedJobId(first.id);
      void loadJobLog(first.id);
    }
  }, [sessionJobs, selectedJobId, loadJobLog]);

  const activeJobLog = selectedJobId ? jobLogsById[selectedJobId] ?? '' : '';

  useEffect(() => {
    if (rightPanelOpen && rightPanelTab === 'jobs' && logEndRef.current) {
      logEndRef.current.scrollIntoView({ behavior: 'auto' });
    }
  }, [activeJobLog, rightPanelOpen, rightPanelTab]);

  const loadCapabilities = useCallback(async () => {
    if (!activeSessionId) {
      setCapabilities(null);
      return;
    }
    setCapabilitiesLoading(true);
    try {
      const res = await owlApi.getSessionCapabilities(activeSessionId);
      setCapabilities(res);
    } catch {
      // keep previous snapshot on transient error
    } finally {
      setCapabilitiesLoading(false);
    }
  }, [activeSessionId]);

  useEffect(() => {
    if (rightPanelOpen && rightPanelTab === 'capabilities' && activeSessionId) {
      void loadCapabilities();
    }
  }, [rightPanelOpen, rightPanelTab, activeSessionId, activeSession?.workspace_id, loadCapabilities]);

  if (!rightPanelOpen) return null;

  const getLayerLabel = (layer: string): string => {
    switch (layer) {
      case 'P0':
        return t('details.promptLayerP0');
      case 'P1':
        return t('details.promptLayerP1');
      case 'P2':
        return t('details.promptLayerP2');
      case 'P3':
        return t('details.promptLayerP3');
      case 'P4':
        return t('details.promptLayerP4');
      default:
        return layer;
    }
  };

  const tabs: Array<{ id: RightPanelTab; label: string; icon: React.ReactNode; badge?: number }> = [
    {
      id: 'jobs',
      label: t('details.tabJobs'),
      icon: <Terminal className="h-3.5 w-3.5" />,
      badge: sessionJobs.filter((j) => j.status === 'running').length || undefined,
    },
    {
      id: 'prompt',
      label: t('details.tabPrompt'),
      icon: <FileCode2 className="h-3.5 w-3.5" />,
    },
    {
      id: 'capabilities',
      label: t('details.tabCapabilities'),
      icon: <Blocks className="h-3.5 w-3.5" />,
      badge:
        capabilities &&
        capabilities.skills.length +
          capabilities.mcp_servers.filter((m) => m.status === 'connected').length >
          0
          ? capabilities.skills.length +
            capabilities.mcp_servers.filter((m) => m.status === 'connected').length
          : undefined,
    },
    {
      id: 'workspace',
      label: t('details.tabWorkspace'),
      icon: <FolderCog className="h-3.5 w-3.5" />,
    },
  ];

  const handleCopyPrompt = () => {
    if (!promptPreview?.full_prompt) return;
    void navigator.clipboard?.writeText(promptPreview.full_prompt).then(() => {
      setCopiedPrompt(true);
      setTimeout(() => setCopiedPrompt(false), 1500);
    });
  };

  const handlePickAndAddFolders = async () => {
    if (!activeWorkspace) return;
    setPickingFolder(true);
    try {
      const paths = await owlApi.pickDirectories({
        title: t('details.addFolderBtn'),
        multiple: true,
      });
      if (paths.length === 0) return;
      for (const p of paths) {
        await owlApi.addWorkspacePath(activeWorkspace.id, {
          path: p,
          readonly: newPathReadonly,
        });
      }
      await refreshWorkspaces();
      pushToast({ level: 'success', title: t('common.saved') });
    } catch (err) {
      setShowManualPath(true);
      pushToast({
        level: 'warn',
        title: t('sidebar.pickerUnavailable'),
        description: err instanceof Error ? err.message : undefined,
      });
    } finally {
      setPickingFolder(false);
    }
  };

  const handleAddManualPath = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeWorkspace || !manualPathInput.trim()) return;
    setWsBusy(true);
    try {
      await owlApi.addWorkspacePath(activeWorkspace.id, {
        path: manualPathInput.trim(),
        readonly: newPathReadonly,
      });
      setManualPathInput('');
      setNewPathReadonly(false);
      await refreshWorkspaces();
      pushToast({ level: 'success', title: t('common.saved') });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setWsBusy(false);
    }
  };

  const handleTogglePathReadonly = async (pathId: string, readonly: boolean) => {
    if (!activeWorkspace) return;
    try {
      await owlApi.updateWorkspacePath(activeWorkspace.id, pathId, { readonly });
      await refreshWorkspaces();
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleRemovePath = async (pathId: string) => {
    if (!activeWorkspace) return;
    try {
      await owlApi.removeWorkspacePath(activeWorkspace.id, pathId);
      await refreshWorkspaces();
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleUpdateWsMemory = async (patch: {
    memory_enabled?: boolean;
    memory_storage_mode?: MemoryStorageMode;
  }) => {
    if (!activeWorkspace) return;
    try {
      await owlApi.updateWorkspaceMemory(activeWorkspace.id, {
        memory_enabled: patch.memory_enabled ?? activeWorkspace.memory_enabled,
        memory_storage_mode:
          patch.memory_storage_mode ?? activeWorkspace.memory_storage_mode ?? 'app_data',
      });
      await refreshWorkspaces();
      pushToast({ level: 'success', title: t('memory.savedSuccess') });
      if (activeSessionId && rightPanelTab === 'prompt') {
        void loadPromptPreview(activeSessionId);
      }
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  return (
    <aside
      style={{ width }}
      className="flex h-full shrink-0 flex-col border-l border-hairline bg-panel"
    >
      {/* Panel Header */}
      <div className="flex h-12 shrink-0 items-center justify-between gap-1 border-b border-hairline px-2 select-none">
        <div className="flex items-center gap-0.5 overflow-x-auto min-w-0">
          {tabs.map((tab) => {
            const active = rightPanelTab === tab.id;
            return (
              <button
                key={tab.id}
                type="button"
                onClick={() => setRightPanelTab(tab.id)}
                className={`inline-flex shrink-0 items-center gap-1 rounded-lg px-2 py-1.5 text-xs font-medium transition-colors ${
                  active
                    ? 'bg-active text-ink'
                    : 'text-ink-secondary hover:text-ink hover:bg-hover'
                }`}
              >
                {tab.icon}
                <span>{tab.label}</span>
                {tab.badge !== undefined && (
                  <span className="rounded-full bg-ink px-1.5 text-[10px] text-accent-fg font-semibold">
                    {tab.badge}
                  </span>
                )}
              </button>
            );
          })}
        </div>
        <button
          type="button"
          onClick={() => setRightPanelOpen(false)}
          title={t('common.close')}
          className="rounded-md p-1.5 text-ink-muted hover:text-ink hover:bg-hover transition-colors"
        >
          <X className="h-4 w-4" />
        </button>
      </div>

      {/* Keep-Alive Tab Body */}
      <div className="flex-1 min-h-0 overflow-hidden relative">
        {/* TAB 1: Background Jobs */}
        <div
          className={
            rightPanelTab === 'jobs' ? 'flex h-full flex-col overflow-hidden' : 'hidden'
          }
        >
          <div className="flex items-center justify-between border-b border-hairline px-3.5 py-2 text-xs text-ink-muted">
            <span>
              {t('details.tabJobs')} ({sessionJobs.length})
            </span>
            <button
              type="button"
              onClick={() => activeSessionId && void refreshJobs(activeSessionId)}
              className="inline-flex items-center gap-1 hover:text-ink"
            >
              <RefreshCw className="h-3 w-3" />
              {t('common.refresh')}
            </button>
          </div>

          {sessionJobs.length === 0 ? (
            <div className="flex flex-1 flex-col items-center justify-center px-6 text-center text-ink-muted">
              <Terminal className="h-8 w-8 opacity-30 mb-2" />
              <p className="text-sm text-ink-secondary">{t('details.noJobs')}</p>
            </div>
          ) : (
            <div className="flex flex-1 flex-col min-h-0">
              <div className="max-h-60 overflow-y-auto border-b border-hairline p-2.5 space-y-2">
                {sessionJobs.map((job) => {
                  const selected = job.id === selectedJobId;
                  const running = job.status === 'running';
                  const elapsedMs = (job.finished_at ?? nowTick) - job.started_at;
                  const wakeUp = job.notify_mode !== 'notify_only';

                  return (
                    <div
                      key={job.id}
                      onClick={() => {
                        setSelectedJobId(job.id);
                        void loadJobLog(job.id);
                      }}
                      className={`rounded-lg border p-3 text-xs cursor-pointer transition-colors ${
                        selected
                          ? 'border-hairline-strong bg-active'
                          : 'border-hairline bg-elevated hover:border-hairline-strong'
                      }`}
                    >
                      <div className="flex items-center gap-2">
                        <span
                          className={`h-2 w-2 rounded-full shrink-0 ${
                            running
                              ? 'bg-ink animate-pulse'
                              : job.status === 'completed'
                              ? 'bg-emerald-400'
                              : job.status === 'failed'
                              ? 'bg-rose-400'
                              : 'bg-ink-muted'
                          }`}
                        />
                        <span className="font-mono uppercase text-ink-muted">{job.job_type}</span>
                        <span className="font-mono text-ink-muted">
                          {formatDurationMs(elapsedMs)}
                        </span>
                        {job.exit_code !== null && job.exit_code !== undefined && (
                          <Badge variant={job.exit_code === 0 ? 'success' : 'destructive'}>
                            exit {job.exit_code}
                          </Badge>
                        )}
                      </div>
                      <p
                        className="mt-1.5 font-mono text-xs text-ink truncate"
                        title={job.description}
                      >
                        {job.description}
                      </p>
                      <div className="mt-2.5 flex items-center justify-between gap-2 pt-2 border-t border-hairline/70">
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation();
                            void setJobNotifyMode(
                              job.id,
                              wakeUp ? 'notify_only' : 'wakeup_agent'
                            );
                          }}
                          className={`inline-flex items-center gap-1 text-xs transition-colors ${
                            wakeUp
                              ? 'text-emerald-400 hover:text-emerald-300'
                              : 'text-ink-muted hover:text-ink-secondary'
                          }`}
                        >
                          {wakeUp ? (
                            <>
                              <Bell className="h-3 w-3" />
                              <span>{t('details.notifyWakeup')}</span>
                            </>
                          ) : (
                            <>
                              <BellOff className="h-3 w-3" />
                              <span>{t('details.notifyOnly')}</span>
                            </>
                          )}
                        </button>
                        {running && (
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              void killJob(job.id, job.session_id);
                            }}
                            className="inline-flex items-center gap-1 rounded px-2 py-0.5 text-xs text-rose-400 hover:bg-rose-500/15"
                          >
                            <Square className="h-2.5 w-2.5 fill-current" />
                            {t('details.killJob')}
                          </button>
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>

              <div className="flex flex-1 flex-col min-h-0 bg-rail">
                <div className="flex items-center justify-between border-b border-hairline px-3.5 py-1.5 text-xs text-ink-muted">
                  <span className="font-mono truncate">
                    {selectedJobId ? `#${selectedJobId.slice(0, 10)}` : ''}
                  </span>
                  {selectedJobId && (
                    <button
                      type="button"
                      onClick={() => void loadJobLog(selectedJobId)}
                      className="hover:text-ink"
                    >
                      {t('common.refresh')}
                    </button>
                  )}
                </div>
                <pre className="flex-1 overflow-auto p-3.5 font-mono text-xs leading-relaxed text-ink-secondary whitespace-pre-wrap break-all">
                  {activeJobLog || '…'}
                  <div ref={logEndRef} />
                </pre>
              </div>
            </div>
          )}
        </div>

        {/* TAB 2: Prompt Composition Inspector (No raw P0-P4 jargon) */}
        <div
          className={
            rightPanelTab === 'prompt' ? 'flex h-full flex-col overflow-hidden' : 'hidden'
          }
        >
          <div className="flex items-center justify-between border-b border-hairline px-3.5 py-2">
            <span className="text-xs text-ink-secondary font-mono">
              {t('details.promptTotalTokens', {
                tokens: (promptPreview?.total_tokens ?? 0).toLocaleString(),
              })}
            </span>
            <div className="flex items-center gap-1">
              <Button
                variant="ghost"
                size="sm"
                onClick={() => setShowRawPrompt((v) => !v)}
                className="h-7 px-2 text-xs"
              >
                {showRawPrompt ? t('details.tabPrompt') : 'Raw'}
              </Button>
              <Button
                variant="ghost"
                size="icon"
                onClick={handleCopyPrompt}
                disabled={!promptPreview}
                className="h-7 w-7"
                title={t('common.copy')}
              >
                {copiedPrompt ? (
                  <Check className="h-3.5 w-3.5 text-emerald-400" />
                ) : (
                  <Copy className="h-3.5 w-3.5" />
                )}
              </Button>
              <Button
                variant="ghost"
                size="icon"
                onClick={() => activeSessionId && void loadPromptPreview(activeSessionId)}
                disabled={!activeSessionId || promptPreviewLoading}
                className="h-7 w-7"
                title={t('common.refresh')}
              >
                <RefreshCw
                  className={`h-3.5 w-3.5 ${promptPreviewLoading ? 'animate-spin' : ''}`}
                />
              </Button>
            </div>
          </div>

          {!activeSessionId ? (
            <div className="flex flex-1 items-center justify-center p-6 text-sm text-ink-muted text-center">
              {t('details.promptEmpty')}
            </div>
          ) : !promptPreview ? (
            <div className="flex flex-1 flex-col items-center justify-center p-6 text-center text-ink-muted gap-3">
              <Button
                variant="secondary"
                size="sm"
                onClick={() => void loadPromptPreview(activeSessionId)}
              >
                {t('common.refresh')}
              </Button>
            </div>
          ) : showRawPrompt ? (
            <pre className="flex-1 overflow-auto p-3.5 font-mono text-xs leading-relaxed text-ink-secondary whitespace-pre-wrap">
              {promptPreview.full_prompt}
            </pre>
          ) : (
            <div className="flex-1 overflow-y-auto p-3.5 space-y-3">
              {/* Token distribution bar */}
              {promptPreview.total_tokens > 0 && (
                <div className="flex h-2 w-full overflow-hidden rounded-full bg-rail border border-hairline">
                  {promptPreview.sections.map((sec, idx) => {
                    const pct = Math.max(
                      2,
                      Math.round((sec.tokens / Math.max(1, promptPreview.total_tokens)) * 100)
                    );
                    const barColor = LAYER_BAR_CLASSES[sec.layer] ?? 'bg-zinc-400';
                    return (
                      <div
                        key={idx}
                        style={{ width: `${pct}%` }}
                        className={`${barColor} h-full opacity-80`}
                        title={`${getLayerLabel(sec.layer)}: ~${sec.tokens} tokens`}
                      />
                    );
                  })}
                </div>
              )}

              {activeSession?.incognito && (
                <div className="rounded-lg border border-hairline-strong bg-elevated px-3 py-2 text-xs text-ink-secondary">
                  {t('chat.incognitoTooltip')}
                </div>
              )}

              {promptPreview.sections.map((sec, idx) => {
                const expanded = expandedSections[idx] ?? false;
                return (
                  <div
                    key={idx}
                    className="rounded-lg border border-hairline bg-elevated overflow-hidden"
                  >
                    <button
                      type="button"
                      onClick={() =>
                        setExpandedSections((prev) => ({ ...prev, [idx]: !expanded }))
                      }
                      className="flex w-full items-center justify-between gap-2 px-3 py-2.5 text-left hover:bg-hover transition-colors"
                    >
                      <div className="flex items-center gap-2 min-w-0">
                        {expanded ? (
                          <ChevronDown className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                        ) : (
                          <ChevronRight className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                        )}
                        <Badge variant="default">{getLayerLabel(sec.layer)}</Badge>
                        <span className="text-xs font-medium text-ink truncate">
                          {sec.title}
                        </span>
                      </div>
                      <div className="flex items-center gap-1.5 shrink-0">
                        {sec.truncated && (
                          <span title={t('details.promptTruncated')}>
                            <AlertTriangle className="h-3.5 w-3.5 text-amber-400" />
                          </span>
                        )}
                        <span className="font-mono text-xs text-ink-muted">~{sec.tokens}</span>
                      </div>
                    </button>

                    {expanded && (
                      <div className="border-t border-hairline bg-rail/70 px-3 py-2.5 space-y-1.5">
                        <div
                          className="font-mono text-xs text-ink-muted truncate"
                          title={sec.source}
                        >
                          {sec.source}
                        </div>
                        <pre className="max-h-56 overflow-auto font-mono text-xs leading-relaxed text-ink-secondary whitespace-pre-wrap">
                          {sec.content}
                        </pre>
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </div>

        {/* TAB 3: Workspace Paths (Native Picker) & Memory Governance */}
        <div
          className={
            rightPanelTab === 'workspace'
              ? 'flex h-full flex-col overflow-y-auto p-3.5 space-y-5'
              : 'hidden'
          }
        >
          {!activeWorkspace ? (
            <div className="flex flex-1 flex-col items-center justify-center text-center px-4 text-ink-muted">
              <FolderCog className="h-8 w-8 opacity-30 mb-2" />
              <p className="text-sm text-ink-secondary">{t('details.noWorkspaceBound')}</p>
            </div>
          ) : (
            <>
              <div className="rounded-lg border border-hairline bg-elevated p-3.5 space-y-1">
                <h4 className="text-sm font-semibold text-ink">{activeWorkspace.name}</h4>
                {activeWorkspace.description && (
                  <p className="text-xs text-ink-secondary">{activeWorkspace.description}</p>
                )}
              </div>

              {/* Mounted Folders */}
              <div className="space-y-2.5">
                <div className="flex items-center justify-between">
                  <span className="text-xs font-medium text-ink-muted">
                    {t('details.workspacePathsTitle')} ({activeWorkspace.paths?.length ?? 0})
                  </span>
                  <label className="inline-flex items-center gap-1.5 text-xs text-ink-secondary">
                    <Switch checked={newPathReadonly} onCheckedChange={setNewPathReadonly} />
                    <span>{t('common.readonly')}</span>
                  </label>
                </div>

                <div className="space-y-2">
                  {(activeWorkspace.paths ?? []).map((p) => (
                    <div
                      key={p.id}
                      className="flex items-center gap-2 rounded-lg border border-hairline bg-elevated px-3 py-2"
                    >
                      <div className="min-w-0 flex-1 space-y-1">
                        <Badge variant={p.readonly ? 'warning' : 'success'}>
                          {p.readonly ? t('common.readonly') : t('common.readwrite')}
                        </Badge>
                        <p className="font-mono text-xs text-ink truncate" title={p.path}>
                          {p.path}
                        </p>
                      </div>
                      <button
                        type="button"
                        onClick={() => void handleTogglePathReadonly(p.id, !p.readonly)}
                        className="p-1.5 text-ink-muted hover:text-ink rounded hover:bg-hover"
                      >
                        {p.readonly ? (
                          <Lock className="h-3.5 w-3.5 text-amber-400" />
                        ) : (
                          <Unlock className="h-3.5 w-3.5" />
                        )}
                      </button>
                      <button
                        type="button"
                        onClick={() => void handleRemovePath(p.id)}
                        className="p-1.5 text-ink-muted hover:text-rose-400 rounded hover:bg-hover"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  ))}
                </div>

                <Button
                  type="button"
                  variant="secondary"
                  disabled={pickingFolder}
                  onClick={() => void handlePickAndAddFolders()}
                  className="w-full justify-center border-dashed border-hairline-strong"
                >
                  <FolderPlus className="h-4 w-4" />
                  <span>
                    {pickingFolder ? t('sidebar.pickingFolders') : t('details.addFolderBtn')}
                  </span>
                </Button>

                <div>
                  <button
                    type="button"
                    onClick={() => setShowManualPath((v) => !v)}
                    className="text-xs text-ink-muted hover:text-ink underline-offset-2 hover:underline"
                  >
                    {t('sidebar.manualPathToggle')}
                  </button>
                  {showManualPath && (
                    <form onSubmit={handleAddManualPath} className="mt-2 flex items-center gap-2">
                      <Input
                        value={manualPathInput}
                        onChange={(e) => setManualPathInput(e.target.value)}
                        placeholder={t('sidebar.manualPathPlaceholder')}
                        className="font-mono text-xs h-8"
                      />
                      <Button
                        type="submit"
                        variant="secondary"
                        size="sm"
                        disabled={wsBusy || !manualPathInput.trim()}
                      >
                        {t('common.add')}
                      </Button>
                    </form>
                  )}
                </div>
              </div>

              {/* Project Memory Governance */}
              <div className="space-y-3 border-t border-hairline pt-4">
                <span className="text-xs font-medium text-ink-muted">
                  {t('details.workspaceMemoryTitle')}
                </span>

                <div className="flex items-center justify-between rounded-lg border border-hairline bg-elevated px-3.5 py-2.5">
                  <span className="text-sm text-ink">{t('details.workspaceMemoryEnabled')}</span>
                  <Switch
                    checked={activeWorkspace.memory_enabled}
                    onCheckedChange={(checked) =>
                      void handleUpdateWsMemory({ memory_enabled: checked })
                    }
                  />
                </div>

                <SimpleSelect
                  value={activeWorkspace.memory_storage_mode}
                  onValueChange={(v) =>
                    void handleUpdateWsMemory({
                      memory_storage_mode: v as MemoryStorageMode,
                    })
                  }
                  options={[
                    { value: 'app_data', label: t('details.storageModeAppData') },
                    { value: 'workspace_dot_owl', label: t('details.storageModeDotOwl') },
                  ]}
                />
              </div>
            </>
          )}
        </div>

        {/* TAB 4: Active Extensions & Capabilities for Current Session / Project */}
        <div
          className={`h-full overflow-y-auto p-3.5 space-y-4 ${
            rightPanelTab === 'capabilities' ? '' : 'hidden'
          }`}
        >
          {!activeSessionId ? (
            <p className="py-8 text-center text-xs text-ink-muted">
              {t('details.capabilitiesEmpty')}
            </p>
          ) : (
            <>
              <div className="flex items-center justify-between gap-2">
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() => setActiveAppView('skills')}
                  className="h-7 text-xs"
                >
                  <ExternalLink className="h-3 w-3" />
                  <span>{t('details.capabilitiesManageBtn')}</span>
                </Button>
                <Button
                  variant="ghost"
                  size="icon"
                  disabled={capabilitiesLoading}
                  onClick={() => void loadCapabilities()}
                  title={t('common.refresh')}
                  className="h-7 w-7"
                >
                  <RefreshCw
                    className={`h-3.5 w-3.5 ${capabilitiesLoading ? 'animate-spin' : ''}`}
                  />
                </Button>
              </div>

              {/* Active Skills (Global + Project) */}
              <section className="space-y-2">
                <div className="flex items-center justify-between text-xs font-medium text-ink-muted">
                  <span className="inline-flex items-center gap-1.5">
                    <Sparkles className="h-3.5 w-3.5" />
                    <span>{t('details.capabilitiesSkills')}</span>
                  </span>
                  <span className="font-mono">{capabilities?.skills.length ?? 0}</span>
                </div>

                {!capabilities || capabilities.skills.length === 0 ? (
                  <p className="rounded-lg border border-dashed border-hairline px-3 py-2.5 text-xs text-ink-muted">
                    {t('details.capabilitiesNoSkills')}
                  </p>
                ) : (
                  <div className="space-y-1.5">
                    {capabilities.skills.map((sk) => (
                      <div
                        key={`${sk.scope}:${sk.key}`}
                        className="rounded-lg border border-hairline bg-elevated px-3 py-2 space-y-1"
                      >
                        <div className="flex items-center justify-between gap-2">
                          <span className="text-xs font-medium text-ink truncate">
                            {sk.name || sk.key}
                          </span>
                          <Badge variant="secondary" className="text-[10px] shrink-0">
                            {sk.scope === 'global' ? t('common.global') : t('common.project')}
                          </Badge>
                        </div>
                        <p className="text-[11px] text-ink-secondary line-clamp-2">
                          {sk.description}
                        </p>
                        {sk.scripts && sk.scripts.length > 0 && (
                          <div className="text-[10px] font-mono text-ink-muted">
                            {t('details.capabilitiesScriptsCount', { count: sk.scripts.length })}
                          </div>
                        )}
                      </div>
                    ))}
                  </div>
                )}
              </section>

              {/* Active MCP Servers (Global + Project) */}
              <section className="space-y-2 border-t border-hairline pt-3.5">
                <div className="flex items-center justify-between text-xs font-medium text-ink-muted">
                  <span className="inline-flex items-center gap-1.5">
                    <Plug className="h-3.5 w-3.5" />
                    <span>{t('details.capabilitiesMcp')}</span>
                  </span>
                  <span className="font-mono">{capabilities?.mcp_servers.length ?? 0}</span>
                </div>

                {!capabilities || capabilities.mcp_servers.length === 0 ? (
                  <p className="rounded-lg border border-dashed border-hairline px-3 py-2.5 text-xs text-ink-muted">
                    {t('details.capabilitiesNoMcp')}
                  </p>
                ) : (
                  <div className="space-y-1.5">
                    {capabilities.mcp_servers.map((srv) => {
                      const dotClass =
                        srv.status === 'connected'
                          ? 'bg-emerald-500'
                          : srv.status === 'error'
                          ? 'bg-rose-500'
                          : 'bg-zinc-500';
                      const reconnecting = reconnectingMcpId === srv.id;
                      return (
                        <div
                          key={srv.id}
                          className="rounded-lg border border-hairline bg-elevated px-3 py-2 space-y-1"
                        >
                          <div className="flex items-center justify-between gap-2">
                            <div className="flex items-center gap-1.5 min-w-0">
                              <span className={`h-1.5 w-1.5 rounded-full shrink-0 ${dotClass}`} />
                              <span className="text-xs font-medium text-ink truncate">
                                {srv.name}
                              </span>
                              <Badge variant="secondary" className="text-[10px] shrink-0">
                                {srv.scope === 'global' ? t('common.global') : t('common.project')}
                              </Badge>
                            </div>
                            <button
                              type="button"
                              disabled={reconnecting}
                              onClick={() => {
                                setReconnectingMcpId(srv.id);
                                void owlApi
                                  .connectMCPServer(srv.id)
                                  .then(() => loadCapabilities())
                                  .finally(() => setReconnectingMcpId(null));
                              }}
                              title={t('skillsTools.mcpConnect')}
                              className="rounded p-1 text-ink-muted hover:text-ink hover:bg-hover disabled:opacity-40"
                            >
                              <PlugZap
                                className={`h-3.5 w-3.5 ${reconnecting ? 'animate-pulse' : ''}`}
                              />
                            </button>
                          </div>
                          <div className="flex items-center justify-between text-[11px] text-ink-muted">
                            <span className="font-mono">{srv.transport}</span>
                            <span>
                              {t('details.capabilitiesToolsCount', { count: srv.tool_count })}
                            </span>
                          </div>
                          {srv.last_error && (
                            <p className="text-[11px] text-rose-400 break-all">{srv.last_error}</p>
                          )}
                        </div>
                      );
                    })}
                  </div>
                )}
              </section>

              {/* Active Tools Available to This Session */}
              <section className="space-y-2 border-t border-hairline pt-3.5">
                <div className="flex items-center justify-between text-xs font-medium text-ink-muted">
                  <span className="inline-flex items-center gap-1.5">
                    <Wrench className="h-3.5 w-3.5" />
                    <span>{t('details.capabilitiesTools')}</span>
                  </span>
                  <span className="font-mono">{capabilities?.tools.length ?? 0}</span>
                </div>

                {!capabilities || capabilities.tools.length === 0 ? (
                  <p className="rounded-lg border border-dashed border-hairline px-3 py-2.5 text-xs text-ink-muted">
                    {t('details.capabilitiesNoTools')}
                  </p>
                ) : (
                  <div className="flex flex-wrap gap-1.5">
                    {capabilities.tools.map((tl) => (
                      <span
                        key={tl.name}
                        title={`${tl.source_name}: ${tl.description}`}
                        className={`inline-flex items-center gap-1 rounded-md border px-2 py-1 font-mono text-[11px] ${
                          tl.category === 'mcp'
                            ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-500 dark:text-emerald-400'
                            : 'border-hairline bg-elevated text-ink-secondary'
                        }`}
                      >
                        <span>{tl.name}</span>
                        {tl.scope === 'workspace' && (
                          <span className="text-[9px] opacity-75">[{t('common.project')}]</span>
                        )}
                      </span>
                    ))}
                  </div>
                )}
              </section>
            </>
          )}
        </div>
      </div>
    </aside>
  );
};
