import React, { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  ArrowDown,
  ArrowUp,
  Square,
  EyeOff,
  FileCode2,
  Download,
  PanelRightOpen,
  PanelRightClose,
  Folder,
  FolderOpen,
  FolderPlus,
  FilePlus2,
  FileText,
  ChevronDown,
  Terminal,
  AlertTriangle,
  Info,
  Pencil,
  MessageSquare,
  Plus,
  Gauge,
  Zap,
  Layers,
  X,
} from 'lucide-react';
import { downloadTextFile, owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import { SlotHost } from '../slots/SlotHost';
import { MarkdownRenderer } from '../components/MarkdownRenderer';
import { ApprovalCard } from '../components/ApprovalCard';
import { ModelSwitcherPopover } from '../components/ModelSwitcherPopover';
import { ApprovalModePopover } from '../components/ApprovalModePopover';
import { AIReasoning } from '../components/ai/reasoning';
import { AITool } from '../components/ai/tool';
import { AISubagentTrace } from '../components/ai/subagent-trace';
import { buildTimelineItems } from '../components/ai/turn-events';
import { Button } from '../components/ui/button';
import { Badge } from '../components/ui/badge';
import { SimpleSelect } from '../components/ui/select';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '../components/ui/dialog';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '../components/ui/dropdown-menu';
import type {
  ApprovalEventPayload,
  ApprovalRecord,
  JobCallbackPayload,
  ModeUpgradedPayload,
  SystemNoticePayload,
  UserMessagePayload,
} from '../types/owl';
import {
  basename,
  formatDurationMs,
  formatLatencyMs,
  formatPercent,
  formatTime,
  formatTokenCount,
  parseJsonSafe,
} from '../utils/format';

const SLASH_COMMANDS = [
  { cmd: '/new', usage: '/new [chat|task] [workspace]' },
  { cmd: '/sessions', usage: '/sessions [n]' },
  { cmd: '/switch', usage: '/switch <id>' },
  { cmd: '/bind', usage: '/bind <workspace>' },
  { cmd: '/export', usage: '/export [jsonl|md]' },
  { cmd: '/cancel', usage: '/cancel' },
  { cmd: '/status', usage: '/status' },
  { cmd: '/help', usage: '/help' },
];

export const ChatWorkspace: React.FC = () => {
  const { t } = useTranslation();
  const config = useOwlStore((s) => s.config);
  const activeSessionId = useOwlStore((s) => s.activeSessionId);
  const sessions = useOwlStore((s) => s.sessions);
  const workspaces = useOwlStore((s) => s.workspaces);
  const eventsBySession = useOwlStore((s) => s.eventsBySession);
  const sessionStatsById = useOwlStore((s) => s.sessionStatsById);
  const streamingBuffers = useOwlStore((s) => s.streamingBuffers);
  const pendingApprovals = useOwlStore((s) => s.pendingApprovals);
  const rightPanelOpen = useOwlStore((s) => s.rightPanelOpen);

  const createSession = useOwlStore((s) => s.createSession);
  const renameSession = useOwlStore((s) => s.renameSession);
  const toggleSessionIncognito = useOwlStore((s) => s.toggleSessionIncognito);
  const upgradeSessionToTask = useOwlStore((s) => s.upgradeSessionToTask);
  const sendMessage = useOwlStore((s) => s.sendMessage);
  const cancelSession = useOwlStore((s) => s.cancelSession);
  const resolveApproval = useOwlStore((s) => s.resolveApproval);
  const openPromptInspector = useOwlStore((s) => s.openPromptInspector);
  const setRightPanelOpen = useOwlStore((s) => s.setRightPanelOpen);
  const setRightPanelTab = useOwlStore((s) => s.setRightPanelTab);
  const pushToast = useOwlStore((s) => s.pushToast);

  const [input, setInput] = useState('');
  const [attachedPaths, setAttachedPaths] = useState<Array<{ path: string; isDir: boolean }>>([]);
  const [sending, setSending] = useState(false);
  const [editingTitle, setEditingTitle] = useState(false);
  const [titleDraft, setTitleDraft] = useState('');
  const [showBindModal, setShowBindModal] = useState(false);
  const [bindWsId, setBindWsId] = useState('');
  const [slashSelectedIdx, setSlashSelectedIdx] = useState(0);
  const [showScrollBottom, setShowScrollBottom] = useState(false);

  const scrollRef = useRef<HTMLDivElement | null>(null);
  const stickyBottomRef = useRef(true);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const isComposingRef = useRef(false);
  const lastCompositionEndRef = useRef(0);

  const isIMEComposing = (e: React.KeyboardEvent): boolean => {
    const native = e.nativeEvent as KeyboardEvent;
    if (native.isComposing || native.keyCode === 229 || e.key === 'Process') {
      return true;
    }
    if (isComposingRef.current) return true;
    // macOS WKWebView may dispatch compositionend immediately before keydown(Enter) when committing candidates.
    if (Date.now() - lastCompositionEndRef.current < 120) return true;
    return false;
  };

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

  const events = useMemo(
    () => (activeSessionId ? eventsBySession[activeSessionId] ?? [] : []),
    [eventsBySession, activeSessionId]
  );

  const activeStats = activeSessionId ? sessionStatsById[activeSessionId] : undefined;
  const streamBuf = activeSessionId ? streamingBuffers[activeSessionId] : undefined;

  const timelineItems = useMemo(
    () => buildTimelineItems(events, streamBuf?.runId),
    [events, streamBuf?.runId]
  );

  const sessionPendingApprovals = useMemo(
    () =>
      activeSessionId
        ? pendingApprovals.filter(
            (a) => a.session_id === activeSessionId && a.status === 'pending'
          )
        : [],
    [pendingApprovals, activeSessionId]
  );

  const resolvedApprovalMap = useMemo(() => {
    const map = new Map<string, ApprovalEventPayload>();
    for (const ev of events) {
      if (ev.event_type === 'approval_resolved') {
        const p = parseJsonSafe<ApprovalEventPayload>(ev.payload);
        if (p?.approval_id) map.set(p.approval_id, p);
      }
    }
    return map;
  }, [events]);

  const slashMatches = useMemo(() => {
    if (!input.startsWith('/') || input.includes('\n')) return [];
    const firstWord = input.split(/\s+/)[0].toLowerCase();
    if (input.includes(' ')) return [];
    return SLASH_COMMANDS.filter((item) => item.cmd.startsWith(firstWord));
  }, [input]);

  useEffect(() => {
    setSlashSelectedIdx(0);
  }, [slashMatches.length]);

  const handleScroll = () => {
    const el = scrollRef.current;
    if (!el) return;
    const distanceFromBottom = el.scrollHeight - el.scrollTop - el.clientHeight;
    stickyBottomRef.current = distanceFromBottom < 90;
    setShowScrollBottom(distanceFromBottom > 180);
  };

  const scrollToBottom = () => {
    const el = scrollRef.current;
    if (!el) return;
    stickyBottomRef.current = true;
    setShowScrollBottom(false);
    el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' });
  };

  useEffect(() => {
    const el = scrollRef.current;
    if (el && stickyBottomRef.current) {
      el.scrollTop = el.scrollHeight;
    }
  }, [events.length, streamBuf?.content, streamBuf?.reasoning, sessionPendingApprovals.length]);

  useEffect(() => {
    stickyBottomRef.current = true;
    setShowScrollBottom(false);
    const el = scrollRef.current;
    if (el) el.scrollTop = el.scrollHeight;
    setEditingTitle(false);
    setAttachedPaths([]);
  }, [activeSessionId]);

  const appendAttachments = (paths: string[], isDir: boolean) => {
    if (!paths.length) return;
    setAttachedPaths((prev) => {
      const existing = new Set(prev.map((item) => item.path));
      const added: Array<{ path: string; isDir: boolean }> = [];
      for (const raw of paths) {
        const clean = raw.trim();
        if (clean && !existing.has(clean)) {
          existing.add(clean);
          added.push({ path: clean, isDir });
        }
      }
      return [...prev, ...added];
    });
    textareaRef.current?.focus();
  };

  const handleAttachFiles = async () => {
    try {
      const picked = await owlApi.pickFiles({
        title: t('chat.attachFiles'),
        multiple: true,
      });
      appendAttachments(picked, false);
    } catch (err) {
      pushToast({
        level: 'warn',
        title: t('sidebar.pickerUnavailable'),
        description: err instanceof Error ? err.message : undefined,
      });
    }
  };

  const handleAttachFolders = async () => {
    try {
      const picked = await owlApi.pickDirectories({
        title: t('chat.attachFolder'),
        multiple: true,
      });
      appendAttachments(picked, true);
    } catch (err) {
      pushToast({
        level: 'warn',
        title: t('sidebar.pickerUnavailable'),
        description: err instanceof Error ? err.message : undefined,
      });
    }
  };

  const handleSend = async () => {
    if (!activeSessionId || (!input.trim() && attachedPaths.length === 0) || sending) return;
    const attachmentPrefix = attachedPaths
      .map((item) =>
        item.isDir ? `[Attached Folder: ${item.path}]` : `[Attached File: ${item.path}]`
      )
      .join('\n');
    const text = attachmentPrefix
      ? input.trim()
        ? `${attachmentPrefix}\n\n${input}`
        : attachmentPrefix
      : input;

    setInput('');
    setAttachedPaths([]);
    if (textareaRef.current) {
      textareaRef.current.style.height = 'auto';
    }
    stickyBottomRef.current = true;
    setSending(true);
    try {
      await sendMessage(activeSessionId, text);
    } finally {
      setSending(false);
    }
  };

  const handleExport = async (format: 'jsonl' | 'md') => {
    if (!activeSession) return;
    try {
      const content = await owlApi.exportSession(activeSession.id, format);
      const safeName = (activeSession.title || 'owl-session')
        .replace(/[^\w\u4e00-\u9fa5-]+/g, '_')
        .slice(0, 40);
      downloadTextFile(
        `${safeName}_${activeSession.id.slice(0, 8)}.${format}`,
        content,
        format === 'jsonl'
          ? 'application/x-ndjson;charset=utf-8'
          : 'text/markdown;charset=utf-8'
      );
      pushToast({
        level: 'success',
        title: t('chat.exportSuccess', { format: format.toUpperCase() }),
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleComposerKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (isIMEComposing(e)) {
      return;
    }

    if (slashMatches.length > 0) {
      if (e.key === 'ArrowDown') {
        e.preventDefault();
        setSlashSelectedIdx((i) => (i + 1) % slashMatches.length);
        return;
      }
      if (e.key === 'ArrowUp') {
        e.preventDefault();
        setSlashSelectedIdx((i) => (i - 1 + slashMatches.length) % slashMatches.length);
        return;
      }
      if (e.key === 'Tab' || (e.key === 'Enter' && !e.shiftKey)) {
        const chosen = slashMatches[slashSelectedIdx];
        if (chosen && input.trim() !== chosen.cmd) {
          e.preventDefault();
          setInput(`${chosen.cmd} `);
          return;
        }
      }
    }

    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      void handleSend();
    }
  };

  const handleConfirmUpgrade = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeSession || !bindWsId) return;
    await upgradeSessionToTask(activeSession.id, bindWsId);
    setShowBindModal(false);
  };

  // Empty State (no active conversation)
  if (!activeSession) {
    return (
      <main className="flex flex-1 flex-col items-center justify-center bg-canvas px-6 text-center select-none">
        <div className="max-w-md space-y-5">
          <div className="mx-auto flex h-12 w-12 items-center justify-center rounded-2xl border border-hairline-strong bg-elevated text-ink">
            <MessageSquare className="h-6 w-6" />
          </div>
          <div className="space-y-2">
            <h2 className="text-lg font-semibold text-ink">{t('chat.emptyTitle')}</h2>
            <p className="text-sm text-ink-secondary leading-relaxed">{t('chat.emptySubtitle')}</p>
          </div>
          <div className="flex items-center justify-center gap-3 pt-1">
            <Button onClick={() => void createSession({ mode: 'chat' })}>
              {t('chat.newPureChat')}
            </Button>
            {workspaces.length > 0 && (
              <Button
                variant="secondary"
                onClick={() =>
                  void createSession({
                    mode: 'task',
                    workspace_id: workspaces[0].id,
                  })
                }
              >
                {t('chat.newTaskInProject')}
              </Button>
            )}
          </div>
        </div>
      </main>
    );
  }

  const isRunning = activeSession.status === 'running';
  const isWaitingApproval =
    activeSession.status === 'waiting_approval' || sessionPendingApprovals.length > 0;

  const defaultMaxCtx = config?.runtime?.default_max_context_tokens || 128000;
  const ctxUsed = activeStats?.context_used_tokens ?? 0;
  const ctxMax = activeStats?.context_max_tokens || defaultMaxCtx;
  const ctxRatio = ctxMax > 0 ? Math.min(1, ctxUsed / ctxMax) : 0;
  const ctxPct = Math.round(ctxRatio * 100);
  const ctxColor =
    ctxRatio >= 0.9
      ? 'text-rose-400'
      : ctxRatio >= (config?.runtime?.context_compact_ratio ?? 0.75)
      ? 'text-amber-400'
      : 'text-ink-muted';

  return (
    <main className="flex flex-1 min-w-0 flex-col bg-canvas">
      {/* Minimal Breadcrumb Header (Antigravity / Codex style) */}
      <header className="flex h-12 shrink-0 items-center justify-between gap-3 border-b border-hairline px-5 select-none">
        <div className="flex items-center gap-2 min-w-0 text-sm">
          {activeWorkspace && (
            <>
              <button
                type="button"
                onClick={() => setRightPanelTab('workspace')}
                className="inline-flex items-center gap-1.5 text-ink-secondary hover:text-ink transition-colors shrink-0"
              >
                <FolderOpen className="h-3.5 w-3.5 text-ink-muted" />
                <span className="font-medium">{activeWorkspace.name}</span>
              </button>
              <span className="text-ink-muted">/</span>
            </>
          )}

          {editingTitle ? (
            <input
              type="text"
              value={titleDraft}
              onChange={(e) => setTitleDraft(e.target.value)}
              onBlur={() => {
                setEditingTitle(false);
                if (titleDraft.trim() && titleDraft.trim() !== activeSession.title) {
                  void renameSession(activeSession.id, titleDraft.trim());
                }
              }}
              onCompositionStart={() => {
                isComposingRef.current = true;
              }}
              onCompositionEnd={() => {
                isComposingRef.current = false;
                lastCompositionEndRef.current = Date.now();
              }}
              onKeyDown={(e) => {
                if (isIMEComposing(e)) return;
                if (e.key === 'Enter') (e.target as HTMLInputElement).blur();
                else if (e.key === 'Escape') setEditingTitle(false);
              }}
              placeholder={t('chat.renamePlaceholder')}
              className="owl-input h-7 py-0.5 text-sm font-medium w-64"
              autoFocus
            />
          ) : (
            <button
              type="button"
              onClick={() => {
                setTitleDraft(activeSession.title);
                setEditingTitle(true);
              }}
              className="group inline-flex items-center gap-1.5 font-medium text-ink hover:opacity-85 transition-opacity truncate"
            >
              <span className="truncate">
                {activeSession.title || t('sidebar.newConversation')}
              </span>
              <Pencil className="h-3 w-3 opacity-0 group-hover:opacity-60 shrink-0" />
            </button>
          )}
        </div>

        {/* Right Header Actions */}
        <div className="flex items-center gap-1.5 shrink-0">
          <button
            type="button"
            onClick={() =>
              void toggleSessionIncognito(activeSession.id, !activeSession.incognito)
            }
            title={t('chat.incognitoTooltip')}
            className={`inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1 text-xs transition-colors ${
              activeSession.incognito
                ? 'border-hairline-strong bg-active text-ink font-medium'
                : 'border-transparent text-ink-muted hover:bg-hover hover:text-ink'
            }`}
          >
            <EyeOff className="h-3.5 w-3.5" />
            <span className="hidden md:inline">{t('chat.incognito')}</span>
          </button>

          <Button
            variant="ghost"
            size="sm"
            onClick={() => openPromptInspector()}
            title={t('chat.promptInspector')}
            className="h-8 px-2.5 text-xs"
          >
            <FileCode2 className="h-3.5 w-3.5" />
            <span className="hidden lg:inline">{t('chat.promptInspector')}</span>
          </Button>

          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="icon" title={t('chat.exportConversation')}>
                <Download className="h-4 w-4" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuItem onClick={() => void handleExport('jsonl')}>
                <span>{t('chat.exportJsonl')}</span>
              </DropdownMenuItem>
              <DropdownMenuItem onClick={() => void handleExport('md')}>
                <span>{t('chat.exportMarkdown')}</span>
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>

          <SlotHost
            slotId="conversation.header.actions"
            sessionId={activeSession.id}
            workspaceId={activeSession.workspace_id}
            className="flex items-center gap-1"
          />

          <Button
            variant="ghost"
            size="icon"
            onClick={() => setRightPanelOpen(!rightPanelOpen)}
            title={t('chat.toggleDetailsPanel')}
          >
            {rightPanelOpen ? (
              <PanelRightClose className="h-4 w-4" />
            ) : (
              <PanelRightOpen className="h-4 w-4" />
            )}
          </Button>
        </div>
      </header>

      {/* Subtle Incognito Banner */}
      {activeSession.incognito && (
        <div className="flex items-center justify-between border-b border-hairline bg-elevated/60 px-5 py-2 text-xs text-ink-secondary select-none">
          <div className="flex items-center gap-2">
            <EyeOff className="h-3.5 w-3.5 shrink-0 text-ink" />
            <span>{t('chat.incognitoTooltip')}</span>
          </div>
          <button
            type="button"
            onClick={() => void toggleSessionIncognito(activeSession.id, false)}
            className="text-ink underline underline-offset-2 hover:opacity-80 shrink-0 ml-3"
          >
            {t('common.close')}
          </button>
        </div>
      )}

      {/* Scrollable Reading Column with shadcn AI ConversationScrollButton */}
      <div className="relative flex-1 min-h-0 flex flex-col">
        <div
          ref={scrollRef}
          onScroll={handleScroll}
          className="flex-1 overflow-y-auto px-5 py-7"
        >
          <div className="mx-auto max-w-[820px] space-y-5 owl-chat-column">
            {timelineItems.length === 0 && !streamBuf && sessionPendingApprovals.length === 0 && (
              <div className="py-20 text-center space-y-2.5 select-none">
                <p className="text-base font-medium text-ink">
                  {activeWorkspace ? activeWorkspace.name : t('chat.modeChat')}
                </p>
                <p className="text-sm text-ink-muted max-w-md mx-auto">
                  {t('chat.emptySubtitle')}
                </p>
              </div>
            )}

            {timelineItems.map((item) => {
              if (item.kind === 'assistant') {
                const { payload: p, turnTelemetry } = item;
                const cachePct =
                  turnTelemetry && turnTelemetry.promptTokens > 0 && turnTelemetry.cachedPromptTokens > 0
                    ? formatPercent(turnTelemetry.cachedPromptTokens / turnTelemetry.promptTokens)
                    : null;

                return (
                  <div key={item.id} className="space-y-2">
                    <div>
                      {p.reasoning && <AIReasoning text={p.reasoning} />}
                      {p.content && <MarkdownRenderer content={p.content} />}
                    </div>

                    {/* Single Aggregated Consumption Footer rendered strictly ONCE at the end of a turn */}
                    {turnTelemetry && (
                      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 pt-1 text-xs text-ink-muted font-mono select-none">
                        {turnTelemetry.model && <span>{turnTelemetry.model}</span>}
                        {turnTelemetry.stepCount > 1 && (
                          <span className="opacity-80">
                            {t('chat.turnSteps', { count: turnTelemetry.stepCount })}
                          </span>
                        )}
                        {turnTelemetry.promptTokens > 0 && (
                          <span>
                            {t('telemetry.inputTokens', {
                              n: formatTokenCount(turnTelemetry.promptTokens),
                            })}
                          </span>
                        )}
                        {turnTelemetry.outputTokens > 0 && (
                          <span>
                            {t('telemetry.outputTokens', {
                              n: formatTokenCount(turnTelemetry.outputTokens),
                            })}
                          </span>
                        )}
                        {cachePct && (
                          <span className="text-emerald-500 dark:text-emerald-400/90">
                            {t('telemetry.cacheHitShort', { pct: cachePct.replace('%', '') })}
                          </span>
                        )}
                        {turnTelemetry.tokensPerSec && turnTelemetry.tokensPerSec > 0 ? (
                          <span>
                            {t('telemetry.tokPerSec', {
                              rate: turnTelemetry.tokensPerSec.toFixed(1),
                            })}
                          </span>
                        ) : null}
                        {turnTelemetry.firstTokenMs && turnTelemetry.firstTokenMs > 0 ? (
                          <span>
                            {t('telemetry.ttft', {
                              ms: formatLatencyMs(turnTelemetry.firstTokenMs),
                            })}
                          </span>
                        ) : null}
                        <span className="ml-auto">{formatTime(turnTelemetry.createdAt)}</span>
                      </div>
                    )}
                  </div>
                );
              }

              if (item.kind === 'tool') {
                return (
                  <AITool
                    key={item.id}
                    call={item.call}
                    result={item.result}
                    timestamp={item.resultEvent?.created_at ?? item.callEvent.created_at}
                    onOpenJobs={() => setRightPanelTab('jobs')}
                  />
                );
              }

              if (item.kind === 'subagent') {
                return (
                  <AISubagentTrace
                    key={item.id}
                    spawned={item.spawned}
                    completed={item.completed}
                    timestamp={item.spawnEvent.created_at}
                    onOpenJobs={() => setRightPanelTab('jobs')}
                  />
                );
              }

              const ev = item.event;
              switch (ev.event_type) {
                case 'user_message': {
                  const p = parseJsonSafe<UserMessagePayload>(ev.payload);
                  return (
                    <div key={ev.id} className="flex justify-end">
                      <div className="max-w-[85%] rounded-2xl border border-hairline bg-elevated px-4 py-3 text-[0.98rem] leading-relaxed text-ink whitespace-pre-wrap select-text cursor-text">
                        {p?.content ?? ''}
                      </div>
                    </div>
                  );
                }

                case 'approval_requested': {
                  const p = parseJsonSafe<ApprovalEventPayload>(ev.payload);
                  if (!p) return null;
                  if (sessionPendingApprovals.some((a) => a.id === p.approval_id)) return null;
                  const resolved = resolvedApprovalMap.get(p.approval_id);
                  const merged: ApprovalRecord = {
                    id: p.approval_id,
                    session_id: p.session_id,
                    origin_session_id: p.origin_session_id,
                    run_id: ev.run_id ?? '',
                    tool_call_id: p.tool_call_id,
                    source_type:
                      p.origin_session_id && p.origin_session_id !== p.session_id
                        ? 'subagent'
                        : 'agent',
                    source_id: 'core',
                    tool_name: p.tool_name,
                    risk_level: p.risk_level,
                    summary: p.summary,
                    args: {},
                    status: resolved?.status ?? p.status,
                    allow_session: resolved?.allow_session ?? p.allow_session,
                    operator_channel: resolved?.operator_channel ?? p.operator_channel,
                    operator_id: resolved?.operator_id ?? p.operator_id,
                    reject_reason: resolved?.reject_reason ?? p.reject_reason,
                    created_at: ev.created_at,
                  };
                  return <ApprovalCard key={ev.id} approval={merged} compact />;
                }

                case 'approval_resolved':
                  return null;

                case 'job_callback': {
                  const p = parseJsonSafe<JobCallbackPayload>(ev.payload);
                  if (!p) return null;
                  return (
                    <div
                      key={ev.id}
                      className="rounded-xl border border-hairline bg-panel/60 px-3.5 py-2.5 text-xs space-y-1.5"
                    >
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex items-center gap-2">
                          <Terminal className="h-3.5 w-3.5 text-ink-secondary" />
                          <span className="font-medium text-ink">{t('chat.jobCallbackTitle')}</span>
                          <Badge variant={p.status === 'completed' ? 'success' : 'destructive'}>
                            {p.status}
                          </Badge>
                          <span className="font-mono text-ink-muted">
                            {formatDurationMs(p.duration_ms)}
                          </span>
                        </div>
                        <button
                          type="button"
                          onClick={() => setRightPanelTab('jobs')}
                          className="text-ink-secondary hover:text-ink underline underline-offset-2"
                        >
                          {t('details.viewLog')}
                        </button>
                      </div>
                      <p className="font-mono text-ink-secondary truncate select-text cursor-text">
                        {p.description}
                      </p>
                      {p.result_summary && (
                        <pre className="owl-code-surface rounded-lg border border-zinc-800/90 bg-[#14161a] p-2.5 font-mono text-xs text-zinc-200 overflow-x-auto max-h-40 whitespace-pre-wrap select-text cursor-text">
                          {p.result_summary}
                        </pre>
                      )}
                    </div>
                  );
                }

                case 'mode_upgraded': {
                  const p = parseJsonSafe<ModeUpgradedPayload>(ev.payload);
                  return (
                    <div
                      key={ev.id}
                      className="flex items-center justify-center gap-2 py-1 text-xs text-ink-muted select-none"
                    >
                      <FolderOpen className="h-3.5 w-3.5" />
                      <span>
                        {t('chat.modeUpgradedNotice', { name: p?.workspace_name ?? '' })}
                      </span>
                    </div>
                  );
                }

                case 'system_notice': {
                  const p = parseJsonSafe<SystemNoticePayload>(ev.payload);
                  if (!p?.message) return null;
                  return (
                    <div
                      key={ev.id}
                      className={`flex items-start gap-2 rounded-xl border px-3.5 py-2.5 text-xs ${
                        p.level === 'error'
                          ? 'border-rose-500/30 bg-rose-500/10 text-rose-400'
                          : p.level === 'warn'
                          ? 'border-amber-500/30 bg-amber-500/10 text-amber-400'
                          : 'border-hairline bg-panel text-ink-secondary'
                      }`}
                    >
                      {p.level === 'warn' || p.level === 'error' ? (
                        <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" />
                      ) : (
                        <Info className="h-4 w-4 shrink-0 mt-0.5" />
                      )}
                      <span className="whitespace-pre-wrap select-text cursor-text">
                        {p.message}
                      </span>
                    </div>
                  );
                }

                default:
                  return null;
              }
            })}

            {/* Live Streaming Assistant Reply + Live Speed Telemetry */}
            {streamBuf && (
              <div className="space-y-2">
                {streamBuf.reasoning && (
                  <AIReasoning text={streamBuf.reasoning} isStreaming={!streamBuf.content} />
                )}
                <MarkdownRenderer content={streamBuf.content} streaming />
                <div className="flex items-center gap-3 text-xs font-mono text-ink-muted select-none">
                  <span className="inline-flex items-center gap-1.5 text-ink-secondary">
                    <Zap className="h-3.5 w-3.5 animate-pulse" />
                    <span>{t('telemetry.liveGenerating')}</span>
                  </span>
                  {streamBuf.tokensPerSec > 0 && (
                    <span>
                      {t('telemetry.tokPerSec', { rate: streamBuf.tokensPerSec.toFixed(1) })}
                    </span>
                  )}
                  {streamBuf.outputTokens > 0 && (
                    <span>
                      {t('telemetry.outputTokens', { n: formatTokenCount(streamBuf.outputTokens) })}
                    </span>
                  )}
                  {streamBuf.firstTokenMs > 0 && (
                    <span>
                      {t('telemetry.ttft', { ms: formatLatencyMs(streamBuf.firstTokenMs) })}
                    </span>
                  )}
                </div>
              </div>
            )}

            {/* Interactive Pending Approvals Tray */}
            {sessionPendingApprovals.length > 0 && (
              <div className="space-y-3 pt-2">
                {sessionPendingApprovals.map((ap) => (
                  <ApprovalCard key={ap.id} approval={ap} onResolve={resolveApproval} />
                ))}
              </div>
            )}
          </div>
        </div>

        {/* Floating Scroll-to-Bottom Button (shadcn AI ConversationScrollButton) */}
        {showScrollBottom && (
          <button
            type="button"
            onClick={scrollToBottom}
            title={t('chat.scrollToBottom')}
            aria-label={t('chat.scrollToBottom')}
            className="absolute bottom-3 left-1/2 -translate-x-1/2 z-10 inline-flex items-center gap-1.5 rounded-full border border-hairline-strong bg-elevated/95 px-3 py-1.5 text-xs font-medium text-ink shadow-lg backdrop-blur hover:bg-hover transition-colors select-none"
          >
            <ArrowDown className="h-3.5 w-3.5" />
            <span>{t('chat.scrollToBottom')}</span>
          </button>
        )}
      </div>

      {/* Floating Rounded Composer (Antigravity / Codex style) */}
      <div className="shrink-0 px-5 pb-4 pt-1 select-none">
        <div className="relative mx-auto max-w-[820px]">
          {/* Slash Command Autocomplete Popover */}
          {slashMatches.length > 0 && (
            <div className="absolute bottom-full left-0 right-0 mb-2 z-20 rounded-xl border border-hairline-strong bg-panel p-1.5 shadow-2xl">
              {slashMatches.map((item, idx) => (
                <button
                  key={item.cmd}
                  type="button"
                  onMouseDown={(e) => {
                    e.preventDefault();
                    setInput(`${item.cmd} `);
                    textareaRef.current?.focus();
                  }}
                  className={`flex w-full items-center justify-between gap-3 rounded-lg px-3 py-2 text-left text-xs transition-colors ${
                    idx === slashSelectedIdx
                      ? 'bg-active text-ink'
                      : 'text-ink-secondary hover:bg-hover'
                  }`}
                >
                  <span className="font-mono font-medium text-ink">{item.usage}</span>
                </button>
              ))}
            </div>
          )}

          {/* Two-Layer Rounded Composer Shell (Fig 4 style) */}
          <div className="rounded-2xl border border-hairline-strong bg-panel/75 p-1.5 shadow-lg">
            {/* Top Context Strip: Bound Project + Attached Files/Folders */}
            <div className="flex flex-wrap items-center gap-1.5 px-2 pt-0.5 pb-1.5 text-xs">
              {activeWorkspace ? (
                <>
                  <button
                    type="button"
                    onClick={() => setRightPanelTab('workspace')}
                    title={activeWorkspace.paths?.map((p) => p.path).join('\n')}
                    className="inline-flex items-center gap-1.5 rounded-md px-2 py-0.5 text-ink-secondary hover:bg-hover hover:text-ink transition-colors"
                  >
                    <Folder className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                    <span className="font-medium truncate max-w-[180px]">
                      {activeWorkspace.name}
                    </span>
                  </button>
                  {activeWorkspace.paths &&
                    activeWorkspace.paths.length > 0 &&
                    (activeWorkspace.paths.length > 1 ||
                      basename(activeWorkspace.paths[0].path) !== activeWorkspace.name) && (
                      <button
                        type="button"
                        onClick={() => setRightPanelTab('workspace')}
                        title={activeWorkspace.paths.map((p) => p.path).join('\n')}
                        className="inline-flex items-center gap-1.5 rounded-md px-2 py-0.5 text-ink-muted hover:bg-hover hover:text-ink-secondary transition-colors font-mono"
                      >
                        <FolderOpen className="h-3.5 w-3.5 shrink-0" />
                        <span className="truncate max-w-[200px]">
                          {basename(activeWorkspace.paths[0].path)}
                          {activeWorkspace.paths.length > 1
                            ? ` +${activeWorkspace.paths.length - 1}`
                            : ''}
                        </span>
                      </button>
                    )}
                </>
              ) : (
                <button
                  type="button"
                  disabled={isRunning || isWaitingApproval}
                  onClick={() => {
                    setBindWsId(workspaces[0]?.id ?? '');
                    setShowBindModal(true);
                  }}
                  className="inline-flex items-center gap-1.5 rounded-md px-2 py-0.5 text-ink-muted hover:bg-hover hover:text-ink disabled:opacity-40 transition-colors"
                >
                  <Folder className="h-3.5 w-3.5 shrink-0" />
                  <span>{t('chat.bindProject')}</span>
                  <ChevronDown className="h-3 w-3 opacity-60" />
                </button>
              )}

              {attachedPaths.map((item) => (
                <span
                  key={item.path}
                  title={item.path}
                  className="inline-flex items-center gap-1.5 rounded-md border border-hairline bg-elevated px-2 py-0.5 text-xs text-ink max-w-[220px]"
                >
                  {item.isDir ? (
                    <Folder className="h-3 w-3 text-ink-muted shrink-0" />
                  ) : (
                    <FileText className="h-3 w-3 text-ink-muted shrink-0" />
                  )}
                  <span className="truncate font-mono">{basename(item.path) || item.path}</span>
                  <button
                    type="button"
                    onClick={() =>
                      setAttachedPaths((prev) => prev.filter((p) => p.path !== item.path))
                    }
                    className="text-ink-muted hover:text-rose-400 transition-colors shrink-0"
                    aria-label={t('common.delete')}
                  >
                    <X className="h-3 w-3" />
                  </button>
                </span>
              ))}
            </div>

            {/* Inner Elevated Input Card */}
            <div className="rounded-xl border border-hairline bg-elevated focus-within:border-ink/35 transition-colors">
              <textarea
                ref={textareaRef}
                rows={2}
                value={input}
                onCompositionStart={() => {
                  isComposingRef.current = true;
                }}
                onCompositionEnd={() => {
                  isComposingRef.current = false;
                  lastCompositionEndRef.current = Date.now();
                }}
                onChange={(e) => {
                  setInput(e.target.value);
                  e.target.style.height = 'auto';
                  e.target.style.height = `${Math.min(e.target.scrollHeight, 220)}px`;
                }}
                onKeyDown={handleComposerKeyDown}
                placeholder={
                  isRunning
                    ? t('chat.composerPlaceholderBusy')
                    : t('chat.composerPlaceholder')
                }
                className="w-full resize-none bg-transparent px-3.5 pt-3 pb-2 text-[0.96rem] leading-relaxed text-ink placeholder:text-ink-muted focus:outline-none max-h-56 select-text"
              />

              {/* Embedded Composer Footer Toolbar */}
              <div className="flex items-center justify-between gap-2 px-2.5 pb-2 pt-1">
                <div className="flex items-center gap-1 min-w-0">
                  {/* + Attach Files / Folder Reference */}
                  <DropdownMenu>
                    <DropdownMenuTrigger asChild>
                      <button
                        type="button"
                        title={t('chat.attachHint')}
                        className="inline-flex h-7 w-7 items-center justify-center rounded-lg text-ink-muted hover:bg-hover hover:text-ink transition-colors"
                      >
                        <Plus className="h-4 w-4" />
                      </button>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent side="top" align="start" className="w-52">
                      <DropdownMenuItem onClick={() => void handleAttachFiles()}>
                        <FilePlus2 className="h-4 w-4 text-ink-muted" />
                        <span>{t('chat.attachFiles')}</span>
                      </DropdownMenuItem>
                      <DropdownMenuItem onClick={() => void handleAttachFolders()}>
                        <FolderPlus className="h-4 w-4 text-ink-muted" />
                        <span>{t('chat.attachFolder')}</span>
                      </DropdownMenuItem>
                    </DropdownMenuContent>
                  </DropdownMenu>

                  {/* In-session Model Switcher Popover (all configured providers & models) */}
                  <ModelSwitcherPopover
                    sessionId={activeSession.id}
                    sessionModelOverride={activeSession.model_override}
                  />

                  <SlotHost
                    slotId="conversation.input.dock"
                    sessionId={activeSession.id}
                    workspaceId={activeSession.workspace_id}
                    className="flex items-center gap-1"
                  />
                </div>

                <div className="flex items-center gap-1.5 shrink-0">
                  {/* Inline Context Occupancy + Cache Hit Telemetry Pill */}
                  <button
                    type="button"
                    onClick={() => openPromptInspector()}
                    className={`inline-flex items-center gap-1.5 rounded-lg px-2 py-1 text-xs font-mono tabular-nums hover:bg-hover transition-colors ${ctxColor}`}
                    title={t('telemetry.contextUsage', {
                      used: ctxUsed.toLocaleString(),
                      max: ctxMax.toLocaleString(),
                      pct: ctxPct,
                    })}
                  >
                    <Gauge className="h-3.5 w-3.5 shrink-0" />
                    <span>
                      {formatTokenCount(ctxUsed)}/{formatTokenCount(ctxMax)}
                    </span>
                    <span className="opacity-80">({ctxPct}%)</span>
                    {(activeStats?.last_prompt_tokens ?? 0) > 0 &&
                      (activeStats?.cache_hit_rate ?? 0) > 0 && (
                        <span className="hidden md:inline-flex items-center gap-0.5 text-emerald-400/90 ml-0.5">
                          <Layers className="h-3 w-3" />
                          {formatPercent(activeStats?.cache_hit_rate)}
                        </span>
                      )}
                  </button>

                  {/* Per-Session Execution / Approval Policy Switcher (Default / Smart / Allow All) */}
                  <ApprovalModePopover
                    sessionId={activeSession.id}
                    policy={activeSession.approval_policy}
                  />

                  {/* Circular Send / Stop Button */}
                  {isRunning ? (
                    <button
                      type="button"
                      onClick={() => void cancelSession(activeSession.id)}
                      title={t('chat.stop')}
                      aria-label={t('chat.stop')}
                      className="flex h-8 w-8 items-center justify-center rounded-full bg-rose-600 text-white hover:bg-rose-500 transition-colors"
                    >
                      <Square className="h-3.5 w-3.5 fill-current" />
                    </button>
                  ) : (
                    <button
                      type="button"
                      disabled={(!input.trim() && attachedPaths.length === 0) || sending}
                      onClick={() => void handleSend()}
                      title={t('chat.send')}
                      aria-label={t('chat.send')}
                      className="flex h-8 w-8 items-center justify-center rounded-full bg-send text-white hover:brightness-110 disabled:opacity-35 disabled:cursor-not-allowed transition"
                    >
                      <ArrowUp className="h-4 w-4 stroke-[2.25]" />
                    </button>
                  )}
                </div>
              </div>
            </div>
          </div>
        </div>
      </div>

      {/* Bind Project / Upgrade to Task Dialog */}
      <Dialog open={showBindModal} onOpenChange={setShowBindModal}>
        <DialogContent className="max-w-md">
          <form onSubmit={handleConfirmUpgrade} className="space-y-4">
            <DialogHeader>
              <DialogTitle>{t('chat.upgradeToTaskTitle')}</DialogTitle>
              <DialogDescription>{t('chat.upgradeToTaskDesc')}</DialogDescription>
            </DialogHeader>

            {workspaces.length === 0 ? (
              <p className="text-sm text-ink-muted py-2">{t('chat.noProjectToBind')}</p>
            ) : (
              <SimpleSelect
                value={bindWsId}
                onValueChange={setBindWsId}
                placeholder={t('chat.selectProjectPlaceholder')}
                options={workspaces.map((w) => ({
                  value: w.id,
                  label: `${w.name} (${w.paths?.length ?? 0})`,
                }))}
              />
            )}

            <DialogFooter>
              <Button
                type="button"
                variant="secondary"
                onClick={() => setShowBindModal(false)}
              >
                {t('common.cancel')}
              </Button>
              <Button type="submit" disabled={!bindWsId}>
                {t('common.confirm')}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </main>
  );
};
