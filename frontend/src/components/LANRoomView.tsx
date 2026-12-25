import React, { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  AlertTriangle,
  Archive,
  AtSign,
  Bot,
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  FolderGit2,
  Loader2,
  Lock,
  LogOut,
  Send,
  ShieldAlert,
  Sparkles,
  Trash2,
  User,
  Users,
  Wrench,
  X,
} from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type {
  AssistantMessagePayload,
  LANApprovalPolicy,
  LANMessageMeta,
  LANPeerCard,
  LANPendingDraft,
  LANPendingTask,
  Session,
  SessionEvent,
  SystemNoticePayload,
  ToolCallPayload,
  ToolResultPayload,
  UserMessagePayload,
} from '../types/owl';
import { formatTime, parseJsonSafe } from '../utils/format';
import { ApprovalCard } from './ApprovalCard';
import { MarkdownRenderer } from './MarkdownRenderer';
import { ModelSwitcherPopover } from './ModelSwitcherPopover';
import { RuntimeSwitcherPopover } from './RuntimeSwitcherPopover';
import { AITool } from './ai/tool';
import { Badge } from './ui/badge';
import { Button } from './ui/button';
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from './ui/collapsible';
import { Popover, PopoverContent, PopoverTrigger } from './ui/popover';

interface LANRoomViewProps {
  session: Session;
}

const EMPTY_EVENTS: SessionEvent[] = [];
const EMPTY_PEERS: LANPeerCard[] = [];
const EMPTY_DRAFTS: LANPendingDraft[] = [];
const EMPTY_TASKS: LANPendingTask[] = [];

type LocalTraceStep =
  | {
      kind: 'thought';
      id: string;
      reasoning?: string;
      text?: string;
      createdAt: number;
    }
  | {
      kind: 'tool';
      id: string;
      call: ToolCallPayload;
      result?: ToolResultPayload;
      createdAt: number;
    };

type LANTimelineItem =
  | {
      kind: 'notice';
      id: string;
      message: string;
      createdAt: number;
    }
  | {
      kind: 'message';
      id: string;
      event: SessionEvent;
      body: string;
      isAgent: boolean;
      meta?: LANMessageMeta;
    }
  | {
      kind: 'local_trace';
      id: string;
      runId: string;
      steps: LocalTraceStep[];
      toolCount: number;
      thoughtCount: number;
      createdAt: number;
    };

function stripProjectedPrefix(raw: string, meta?: LANMessageMeta): string {
  if (!meta) return raw;
  const idx = raw.indexOf(']: ');
  if (raw.startsWith('[') && idx > 0 && idx < 160) {
    return raw.slice(idx + 3);
  }
  return raw;
}

function buildLANTimeline(events: SessionEvent[]): LANTimelineItem[] {
  // Index tool_results by tool_call_id so paired tool calls collapse cleanly inside local traces.
  const toolResultMap = new Map<string, ToolResultPayload>();
  for (const ev of events) {
    if (ev.event_type === 'tool_result') {
      const p = parseJsonSafe<ToolResultPayload>(ev.payload);
      if (p?.tool_call_id) {
        toolResultMap.set(p.tool_call_id, p);
      }
    }
  }

  const items: LANTimelineItem[] = [];
  let activeTrace: Extract<LANTimelineItem, { kind: 'local_trace' }> | null = null;
  const consumedToolResults = new Set<string>();

  const flushTrace = () => {
    if (activeTrace && activeTrace.steps.length > 0) {
      items.push(activeTrace);
    }
    activeTrace = null;
  };

  const ensureTrace = (ev: SessionEvent) => {
    const key = ev.run_id || ev.id;
    if (!activeTrace || (ev.run_id && activeTrace.runId && activeTrace.runId !== key)) {
      flushTrace();
      activeTrace = {
        kind: 'local_trace',
        id: `trace-${ev.id}`,
        runId: key,
        steps: [],
        toolCount: 0,
        thoughtCount: 0,
        createdAt: ev.created_at,
      };
    }
    return activeTrace;
  };

  for (const ev of events) {
    switch (ev.event_type) {
      case 'system_notice': {
        const p = parseJsonSafe<SystemNoticePayload>(ev.payload);
        if (!p?.message) break;
        flushTrace();
        items.push({
          kind: 'notice',
          id: ev.id,
          message: p.message,
          createdAt: ev.created_at,
        });
        break;
      }

      case 'user_message': {
        const up = parseJsonSafe<UserMessagePayload>(ev.payload);
        if (!up?.content?.trim()) break;
        flushTrace();
        items.push({
          kind: 'message',
          id: ev.id,
          event: ev,
          body: stripProjectedPrefix(up.content, up.lan_meta),
          isAgent: up.lan_meta?.sender_kind === 'agent',
          meta: up.lan_meta,
        });
        break;
      }

      case 'assistant_message': {
        const ap = parseJsonSafe<AssistantMessagePayload>(ev.payload);
        if (!ap) break;
        // Official room-broadcast agent replies always carry lan_meta -> render as group chat bubbles.
        if (ap.lan_meta) {
          if (!ap.content?.trim()) break;
          flushTrace();
          items.push({
            kind: 'message',
            id: ev.id,
            event: ev,
            body: stripProjectedPrefix(ap.content, ap.lan_meta),
            isAgent: true,
            meta: ap.lan_meta,
          });
          break;
        }
        // Local intermediate ReAct steps / reasoning / pre-broadcast draft generation -> fold into local trace!
        if (ap.reasoning?.trim() || ap.content?.trim()) {
          const trace = ensureTrace(ev);
          trace.thoughtCount += 1;
          trace.steps.push({
            kind: 'thought',
            id: ev.id,
            reasoning: ap.reasoning?.trim() || undefined,
            text: ap.content?.trim() || undefined,
            createdAt: ev.created_at,
          });
        }
        break;
      }

      case 'tool_call': {
        const call = parseJsonSafe<ToolCallPayload>(ev.payload);
        if (!call) break;
        consumedToolResults.add(call.tool_call_id);
        const trace = ensureTrace(ev);
        trace.toolCount += 1;
        trace.steps.push({
          kind: 'tool',
          id: ev.id,
          call,
          result: toolResultMap.get(call.tool_call_id),
          createdAt: ev.created_at,
        });
        break;
      }

      case 'tool_result': {
        const res = parseJsonSafe<ToolResultPayload>(ev.payload);
        if (!res || consumedToolResults.has(res.tool_call_id)) break;
        const trace = ensureTrace(ev);
        trace.toolCount += 1;
        trace.steps.push({
          kind: 'tool',
          id: ev.id,
          call: { tool_call_id: res.tool_call_id, tool_name: res.tool_name, arguments: {} },
          result: res,
          createdAt: ev.created_at,
        });
        break;
      }
    }
  }

  flushTrace();
  return items;
}

const LocalExecutionTraceCard: React.FC<{
  trace: Extract<LANTimelineItem, { kind: 'local_trace' }>;
}> = React.memo(({ trace }) => {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);

  return (
    <div className="mx-auto max-w-3xl">
      <Collapsible
        open={open}
        onOpenChange={setOpen}
        className="rounded-xl border border-hairline bg-panel/50 overflow-hidden"
      >
        <CollapsibleTrigger asChild>
          <button
            type="button"
            className="flex w-full items-center justify-between gap-2 px-3.5 py-2 text-left text-xs text-ink-secondary hover:bg-hover transition-colors"
          >
            <div className="flex items-center gap-2 min-w-0">
              {open ? (
                <ChevronDown className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
              ) : (
                <ChevronRight className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
              )}
              <Wrench className="h-3.5 w-3.5 shrink-0 text-amber-500" />
              <span className="font-medium text-ink truncate">
                {t('lanRoom.localTraceTitle', {
                  steps: trace.steps.length,
                  tools: trace.toolCount,
                })}
              </span>
              <span className="rounded-md border border-hairline bg-elevated px-1.5 py-0.5 text-[10px] text-ink-muted shrink-0">
                {t('lanRoom.localOnlyBadge')}
              </span>
            </div>
            <span className="text-[11px] font-mono text-ink-faint shrink-0">
              {formatTime(trace.createdAt)}
            </span>
          </button>
        </CollapsibleTrigger>

        <CollapsibleContent className="border-t border-hairline bg-canvas/60 px-3.5 py-2.5 space-y-2">
          {trace.steps.map((step) => {
            if (step.kind === 'tool') {
              return (
                <AITool
                  key={step.id}
                  call={step.call}
                  result={step.result}
                  timestamp={step.createdAt}
                  compact
                />
              );
            }
            return (
              <div
                key={step.id}
                className="rounded-lg border border-hairline bg-panel/70 px-3 py-2 text-xs space-y-1.5"
              >
                {step.reasoning && (
                  <div className="text-[11px] text-ink-muted whitespace-pre-wrap leading-relaxed">
                    {step.reasoning}
                  </div>
                )}
                {step.text && (
                  <div className="text-xs text-ink-secondary">
                    <MarkdownRenderer content={step.text} />
                  </div>
                )}
              </div>
            );
          })}
        </CollapsibleContent>
      </Collapsible>
    </div>
  );
});
LocalExecutionTraceCard.displayName = 'LocalExecutionTraceCard';

export const LANRoomView: React.FC<LANRoomViewProps> = ({ session }) => {
  const { t } = useTranslation();
  const detail = useOwlStore((s) => s.lanRoomDetailBySession[session.id]);
  const loadLANRoomBySession = useOwlStore((s) => s.loadLANRoomBySession);
  const events = useOwlStore((s) => s.eventsBySession[session.id]) ?? EMPTY_EVENTS;
  const streamingBuf = useOwlStore((s) => s.streamingBuffers[session.id]);
  const pendingApprovals = useOwlStore((s) => s.pendingApprovals);
  const resolveApproval = useOwlStore((s) => s.resolveApproval);
  const pushToast = useOwlStore((s) => s.pushToast);
  const activeHostId = useOwlStore((s) => s.activeHostId);
  const saveComposerDraft = useOwlStore((s) => s.saveComposerDraft);
  const clearComposerDraft = useOwlStore((s) => s.clearComposerDraft);

  const lanDraftKey = `${activeHostId}:lan:${session.id}`;
  const [rosterOpen, setRosterOpen] = useState(true);
  const [policyOpen, setPolicyOpen] = useState(false);
  const [copiedInvite, setCopiedInvite] = useState(false);
  const [input, setInput] = useState(
    () => useOwlStore.getState().composerDrafts[lanDraftKey]?.input ?? ''
  );
  const [sending, setSending] = useState(false);
  const [draftEdits, setDraftEdits] = useState<Record<string, string>>({});
  const [busyAction, setBusyAction] = useState(false);

  const scrollRef = useRef<HTMLDivElement | null>(null);
  const inputRef = useRef<HTMLTextAreaElement | null>(null);
  const lanDraftKeyRef = useRef(lanDraftKey);
  const lanInputRef = useRef(input);
  lanInputRef.current = input;

  useEffect(() => {
    const prevKey = lanDraftKeyRef.current;
    if (prevKey !== lanDraftKey) {
      saveComposerDraft(prevKey, {
        input: lanInputRef.current,
        attachedPaths: [],
        selectedSkills: [],
        pendingDraftFiles: [],
      });
      lanDraftKeyRef.current = lanDraftKey;
      const saved = useOwlStore.getState().composerDrafts[lanDraftKey];
      setInput(saved?.input ?? '');
    }
  }, [lanDraftKey, saveComposerDraft]);

  useEffect(() => {
    return () => {
      saveComposerDraft(lanDraftKeyRef.current, {
        input: lanInputRef.current,
        attachedPaths: [],
        selectedSkills: [],
        pendingDraftFiles: [],
      });
    };
  }, [saveComposerDraft]);

  useEffect(() => {
    void loadLANRoomBySession(session.id);
  }, [session.id, loadLANRoomBySession]);

  const timeline = useMemo(() => buildLANTimeline(events), [events]);

  useEffect(() => {
    if (scrollRef.current) {
      scrollRef.current.scrollTop = scrollRef.current.scrollHeight;
    }
  }, [timeline.length, streamingBuf?.content?.length, streamingBuf?.reasoning?.length]);

  const room = detail?.room;
  const peers = Array.isArray(detail?.peers) ? detail.peers : EMPTY_PEERS;
  const pendingDrafts = Array.isArray(detail?.pending_drafts)
    ? detail.pending_drafts
    : EMPTY_DRAFTS;
  const pendingTasks = Array.isArray(detail?.pending_tasks) ? detail.pending_tasks : EMPTY_TASKS;
  const isEnded = room?.status === 'ended';
  const isLocalRunning = session.status === 'running' || Boolean(streamingBuf);

  const sessionApprovals = useMemo(
    () =>
      pendingApprovals.filter(
        (a) =>
          a.status === 'pending' &&
          (a.session_id === session.id || a.origin_session_id === session.id)
      ),
    [pendingApprovals, session.id]
  );

  // @mention autocomplete detection
  const mentionQuery = useMemo(() => {
    const match = input.match(/(?:^|\s)@([a-zA-Z0-9._-]*)$/);
    return match ? match[1].toLowerCase() : null;
  }, [input]);

  const mentionCandidates = useMemo(() => {
    if (mentionQuery === null) return [];
    const list: Array<{ handle: string; label: string; project: string }> = [
      { handle: 'all', label: t('lanRoom.mentionAll'), project: '' },
      ...peers.map((p) => ({
        handle: p.agent_handle,
        label:
          p.user?.user_name && p.user.user_name !== p.user?.display_name
            ? `${p.user?.display_name ?? ''} (${p.user.user_name})`
            : p.user?.display_name || p.user?.user_id || p.agent_handle,
        project: p.project_name || '',
      })),
    ];
    return list.filter(
      (item) =>
        item.handle.toLowerCase().includes(mentionQuery) ||
        item.label.toLowerCase().includes(mentionQuery)
    );
  }, [mentionQuery, peers, t]);

  const insertMention = (handle: string) => {
    if (mentionQuery !== null) {
      setInput((prev) => prev.replace(/@[a-zA-Z0-9._-]*$/, `@${handle} `));
    } else {
      setInput((prev) => `${prev}${prev && !prev.endsWith(' ') ? ' ' : ''}@${handle} `);
    }
    inputRef.current?.focus();
  };

  const handleSend = async () => {
    if (!room || isEnded || !input.trim() || sending) return;
    const text = input.trim();
    setSending(true);
    try {
      await owlApi.postLANRoomMessage(room.room_id, text);
      lanInputRef.current = '';
      clearComposerDraft(lanDraftKeyRef.current, false);
      setInput('');
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('lanRoom.sendFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setSending(false);
    }
  };

  const handleCopyInvite = async () => {
    if (!room?.invite_link) return;
    try {
      await navigator.clipboard.writeText(room.invite_link);
      setCopiedInvite(true);
      pushToast({ level: 'success', title: t('lanRoom.inviteCopied') });
      setTimeout(() => setCopiedInvite(false), 1800);
    } catch {
      // ignore
    }
  };

  const handlePolicyChange = async (policy: LANApprovalPolicy) => {
    if (!room) return;
    setPolicyOpen(false);
    try {
      await owlApi.updateLANRoomPolicy(room.room_id, policy);
      await loadLANRoomBySession(session.id);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleDissolveOrLeave = async () => {
    if (!room || busyAction) return;
    setBusyAction(true);
    try {
      if (room.role === 'host') {
        await owlApi.dissolveLANRoom(room.room_id);
        pushToast({ level: 'info', title: t('lanRoom.dissolvedToast') });
      } else {
        await owlApi.leaveLANRoom(room.room_id);
        pushToast({ level: 'info', title: t('lanRoom.leftToast') });
      }
      await loadLANRoomBySession(session.id);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('lanRoom.actionFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setBusyAction(false);
    }
  };

  const handleSendDraft = async (draftId: string, original: string) => {
    if (!room) return;
    const content = draftEdits[draftId] ?? original;
    try {
      await owlApi.sendLANRoomDraft(room.room_id, draftId, content);
      await loadLANRoomBySession(session.id);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('lanRoom.actionFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleDiscardDraft = async (draftId: string) => {
    if (!room) return;
    try {
      await owlApi.discardLANRoomDraft(room.room_id, draftId);
      await loadLANRoomBySession(session.id);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('lanRoom.actionFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleDecideTask = async (taskId: string, approve: boolean) => {
    if (!room) return;
    try {
      await owlApi.decideLANRoomTask(room.room_id, taskId, approve);
      await loadLANRoomBySession(session.id);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('lanRoom.actionFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const policyOptions: Array<{
    value: LANApprovalPolicy;
    label: string;
    desc: string;
    icon: React.ReactNode;
    tone?: string;
  }> = [
    {
      value: 'ask',
      label: t('lanRoom.policyAsk'),
      desc: t('lanRoom.policyAskDesc'),
      icon: <Lock className="h-3.5 w-3.5 shrink-0" />,
    },
    {
      value: 'smart_deny',
      label: t('lanRoom.policySmart'),
      desc: t('lanRoom.policySmartDesc'),
      icon: <Sparkles className="h-3.5 w-3.5 shrink-0" />,
      tone: 'owl-text-success',
    },
    {
      value: 'allow_all',
      label: t('lanRoom.policyAllowAll'),
      desc: t('lanRoom.policyAllowAllDesc'),
      icon: <ShieldAlert className="h-3.5 w-3.5 shrink-0" />,
      tone: 'owl-text-warning',
    },
  ];

  const activePolicyOpt =
    policyOptions.find((o) => o.value === (room?.approval_policy ?? 'smart_deny')) ??
    policyOptions[1];

  const peerStateBadge = (peer: LANPeerCard) => {
    switch (peer.state) {
      case 'online':
        return { label: t('lanRoom.stateOnline'), cls: 'bg-emerald-500/15 owl-text-success border-emerald-500/30' };
      case 'thinking':
        return { label: t('lanRoom.stateThinking'), cls: 'bg-amber-500/15 owl-text-warning border-amber-500/30' };
      case 'waiting_approval':
        return { label: t('lanRoom.stateWaitingApproval'), cls: 'bg-rose-500/15 owl-text-danger border-rose-500/30' };
      case 'draft_pending':
        return { label: t('lanRoom.stateDraftPending'), cls: 'bg-amber-500/15 owl-text-warning border-amber-500/30' };
      default:
        return { label: t('lanRoom.stateOffline'), cls: 'bg-elevated text-ink-muted border-hairline' };
    }
  };

  return (
    <div className="flex h-full w-full flex-col overflow-hidden bg-canvas">
      {/* Top Room Header */}
      <header className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline bg-panel/70 px-4 py-2.5 shrink-0">
        <div className="flex items-center gap-2.5 min-w-0">
          <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-amber-500/30 bg-amber-500/10 text-amber-500">
            <Users className="h-4 w-4" />
          </div>
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <h2 className="text-sm font-semibold text-ink truncate">
                {room?.room_name || session.title}
              </h2>
              <Badge variant={isEnded ? 'secondary' : room?.connected ? 'success' : 'warning'}>
                {isEnded
                  ? t('lanRoom.statusEnded')
                  : room?.connected
                  ? t('lanRoom.statusConnected')
                  : t('lanRoom.statusReconnecting')}
              </Badge>
              {room && (
                <span className="text-xs text-ink-muted font-mono">
                  @{room.local_agent_handle}
                </span>
              )}
            </div>
            <div className="flex items-center gap-2 text-[11px] text-ink-muted">
              <span className="inline-flex items-center gap-1">
                <FolderGit2 className="h-3 w-3" />
                {room?.workspace_name || session.workspace_id}
              </span>
              <span>·</span>
              <span>{t('lanRoom.memberCount', { count: peers.length })}</span>
            </div>
          </div>
        </div>

        <div className="flex items-center gap-1.5 shrink-0">
          {/* Local Three-Tier Policy Switcher */}
          {room && !isEnded && (
            <Popover open={policyOpen} onOpenChange={setPolicyOpen}>
              <PopoverTrigger asChild>
                <button
                  type="button"
                  className={`inline-flex items-center gap-1.5 rounded-lg border border-hairline bg-elevated/70 px-2.5 py-1.5 text-xs hover:bg-hover transition-colors ${
                    activePolicyOpt.tone ?? 'text-ink-secondary'
                  }`}
                >
                  {activePolicyOpt.icon}
                  <span className="font-medium">{activePolicyOpt.label}</span>
                  <ChevronDown className="h-3 w-3 opacity-70" />
                </button>
              </PopoverTrigger>
              <PopoverContent side="bottom" align="end" className="w-[300px] p-1.5">
                <div className="space-y-0.5">
                  {policyOptions.map((opt) => {
                    const selected = opt.value === room.approval_policy;
                    return (
                      <button
                        key={opt.value}
                        type="button"
                        onClick={() => void handlePolicyChange(opt.value)}
                        className={`flex w-full items-start gap-2.5 rounded-lg px-2.5 py-2 text-left transition-colors ${
                          selected
                            ? 'bg-active text-ink'
                            : 'text-ink-secondary hover:bg-hover hover:text-ink'
                        }`}
                      >
                        <span className={`mt-0.5 ${opt.tone ?? 'text-ink-muted'}`}>{opt.icon}</span>
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center justify-between gap-2">
                            <span className="text-xs font-medium text-ink">{opt.label}</span>
                            {selected && <Check className="h-3.5 w-3.5 text-ink" />}
                          </div>
                          <p className="mt-0.5 text-[11px] leading-snug text-ink-muted">{opt.desc}</p>
                        </div>
                      </button>
                    );
                  })}
                </div>
              </PopoverContent>
            </Popover>
          )}

          {room?.role === 'host' && !isEnded && room.invite_link && (
            <Button variant="secondary" size="sm" onClick={() => void handleCopyInvite()}>
              {copiedInvite ? <Check className="h-3.5 w-3.5 owl-text-success" /> : <Copy className="h-3.5 w-3.5" />}
              <span>{t('lanRoom.copyInviteBtn')}</span>
            </Button>
          )}

          <Button
            variant="secondary"
            size="sm"
            onClick={() => setRosterOpen((v) => !v)}
          >
            <Users className="h-3.5 w-3.5" />
            <span>{peers.length}</span>
          </Button>

          {room && !isEnded && (
            <Button
              variant="ghost"
              size="sm"
              disabled={busyAction}
              onClick={() => void handleDissolveOrLeave()}
              className="owl-text-danger"
              title={room.role === 'host' ? t('lanRoom.dissolveBtn') : t('lanRoom.leaveBtn')}
            >
              <LogOut className="h-3.5 w-3.5" />
              <span>{room.role === 'host' ? t('lanRoom.dissolveBtn') : t('lanRoom.leaveBtn')}</span>
            </Button>
          )}
        </div>
      </header>

      {/* Read-only Dissolved Archive Banner */}
      {isEnded && (
        <div className="flex items-center gap-2 border-b border-amber-500/30 bg-amber-500/[0.08] px-4 py-2 text-xs text-amber-700 dark:text-amber-300 shrink-0">
          <Archive className="h-3.5 w-3.5 shrink-0" />
          <span>{t('lanRoom.endedArchiveBanner')}</span>
        </div>
      )}

      {/* Main Content + Right Peer Roster Drawer */}
      <div className="flex flex-1 min-h-0 overflow-hidden">
        {/* Chat Stream & Composer */}
        <div className="flex flex-1 flex-col min-w-0 overflow-hidden">
          <div ref={scrollRef} className="flex-1 overflow-y-auto px-4 py-4 space-y-3">
            {timeline.length === 0 && !isLocalRunning ? (
              <div className="mx-auto max-w-md py-12 text-center space-y-2">
                <Users className="mx-auto h-8 w-8 text-amber-500/70" />
                <p className="text-sm font-medium text-ink">{t('lanRoom.emptyTitle')}</p>
                <p className="text-xs text-ink-muted">{t('lanRoom.emptyDesc')}</p>
              </div>
            ) : (
              timeline.map((item) => {
                if (item.kind === 'notice') {
                  return (
                    <div
                      key={item.id}
                      className="mx-auto max-w-2xl rounded-xl border border-amber-500/30 bg-amber-500/[0.06] px-3.5 py-2 text-xs text-ink-secondary flex items-start gap-2"
                    >
                      <AlertTriangle className="h-3.5 w-3.5 shrink-0 mt-0.5 owl-text-warning" />
                      <span>{item.message}</span>
                    </div>
                  );
                }

                if (item.kind === 'local_trace') {
                  return <LocalExecutionTraceCard key={item.id} trace={item} />;
                }

                const { event: ev, body, isAgent, meta } = item;
                const isSelf = Boolean(
                  meta?.local_self ||
                    (room && meta?.sender_peer_id === room.local_peer_id && !isAgent)
                );
                const senderName = meta
                  ? meta.sender_user_name && meta.sender_user_name !== meta.sender_display_name
                    ? `${meta.sender_display_name} (${meta.sender_user_name})`
                    : meta.sender_display_name || meta.sender_user_id
                  : isAgent
                  ? `@${room?.local_agent_handle || 'owl'}`
                  : t('lanRoom.localUserFallback');

                return (
                  <div
                    key={item.id}
                    className={`mx-auto max-w-3xl rounded-xl border p-3.5 space-y-2 ${
                      isAgent
                        ? 'border-amber-500/25 bg-panel'
                        : isSelf
                        ? 'border-hairline-strong bg-elevated/70'
                        : 'border-hairline bg-panel/60'
                    }`}
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                      <div className="flex flex-wrap items-center gap-1.5 min-w-0">
                        {isAgent ? (
                          <Bot className="h-3.5 w-3.5 text-amber-500 shrink-0" />
                        ) : (
                          <User className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                        )}
                        <span className="font-semibold text-ink">{senderName}</span>
                        {isAgent && meta?.sender_agent_handle && (
                          <Badge variant="warning">@{meta.sender_agent_handle}</Badge>
                        )}
                        {meta?.sender_project_name && (
                          <span className="rounded-md bg-elevated px-1.5 py-0.5 font-mono text-[11px] text-ink-muted">
                            {meta.sender_project_name}
                          </span>
                        )}
                        <Badge variant={isAgent ? 'default' : 'secondary'}>
                          {isAgent ? 'Agent' : 'Human'}
                        </Badge>
                      </div>
                      <span className="text-[11px] text-ink-faint font-mono">
                        {meta?.room_seq ? `#${meta.room_seq} · ` : ''}
                        {formatTime(ev.created_at)}
                      </span>
                    </div>
                    <div className="text-sm text-ink leading-relaxed">
                      <MarkdownRenderer content={body} />
                    </div>
                  </div>
                );
              })
            )}

            {/* Live compact local running indicator (only visible on this machine) */}
            {isLocalRunning && (
              <div className="mx-auto max-w-3xl rounded-xl border border-amber-500/30 bg-amber-500/[0.05] px-3.5 py-2 text-xs text-ink-secondary flex items-center gap-2">
                <Loader2 className="h-3.5 w-3.5 animate-spin text-amber-500 shrink-0" />
                <span className="truncate">
                  {t('lanRoom.localRunningHint')}
                </span>
              </div>
            )}

            {/* Local-only HITL Approval Cards */}
            {sessionApprovals.map((app) => (
              <div key={app.id} className="mx-auto max-w-3xl">
                <ApprovalCard approval={app} onResolve={resolveApproval} />
              </div>
            ))}
          </div>

          {/* Pending `ask` mode inbound task confirmation bars */}
          {pendingTasks.length > 0 && !isEnded && (
            <div className="border-t border-amber-500/30 bg-amber-500/[0.06] px-4 py-3 space-y-2 shrink-0">
              {pendingTasks.map((task) => (
                <div
                  key={task.id}
                  className="mx-auto max-w-3xl flex flex-wrap items-center justify-between gap-3 rounded-xl border border-amber-500/35 bg-panel p-3"
                >
                  <div className="min-w-0 flex-1 space-y-0.5">
                    <div className="text-xs font-semibold owl-text-warning">
                      {t('lanRoom.pendingTaskTitle', {
                        sender: task.message.sender_display_name || task.message.sender_user_name,
                      })}
                    </div>
                    <p className="text-xs text-ink-secondary line-clamp-2">
                      {task.message.content}
                    </p>
                  </div>
                  <div className="flex items-center gap-2 shrink-0">
                    <Button
                      size="sm"
                      variant="secondary"
                      onClick={() => void handleDecideTask(task.id, false)}
                    >
                      <X className="h-3.5 w-3.5" />
                      <span>{t('lanRoom.taskIgnoreBtn')}</span>
                    </Button>
                    <Button size="sm" onClick={() => void handleDecideTask(task.id, true)}>
                      <Check className="h-3.5 w-3.5" />
                      <span>{t('lanRoom.taskApproveBtn')}</span>
                    </Button>
                  </div>
                </div>
              ))}
            </div>
          )}

          {/* Editable Outbound Draft Confirmation Bar (`draft_pending`) */}
          {pendingDrafts.length > 0 && !isEnded && (
            <div className="border-t border-amber-500/35 bg-amber-500/[0.08] px-4 py-3 space-y-2.5 shrink-0 max-h-[42vh] overflow-y-auto">
              {pendingDrafts.map((draft) => {
                const value = draftEdits[draft.id] ?? draft.content;
                const hasMentions = Array.isArray(draft.mentions) && draft.mentions.length > 0;
                return (
                  <div
                    key={draft.id}
                    className="mx-auto max-w-3xl rounded-xl border border-amber-500/40 bg-panel p-3.5 space-y-2.5"
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="text-xs font-semibold owl-text-warning">
                          {draft.mutated_local
                            ? t('lanRoom.draftMutatedTitle')
                            : t('lanRoom.draftPendingTitle')}
                        </span>
                        {hasMentions ? (
                          <Badge variant="warning">
                            {t('lanRoom.draftTriggersTargets', {
                              targets: draft.mentions!.map((m) => `@${m}`).join(' '),
                            })}
                          </Badge>
                        ) : (
                          <Badge variant="secondary">{t('lanRoom.draftHumanOnly')}</Badge>
                        )}
                      </div>
                      <span className="text-[11px] text-ink-muted">
                        {t('lanRoom.draftHint')}
                      </span>
                    </div>
                    <textarea
                      rows={3}
                      value={value}
                      onChange={(e) =>
                        setDraftEdits((prev) => ({ ...prev, [draft.id]: e.target.value }))
                      }
                      className="w-full rounded-lg border border-hairline bg-canvas px-3 py-2 text-xs text-ink focus:outline-none focus:border-amber-500/60"
                    />
                    <div className="flex items-center justify-end gap-2">
                      <Button
                        size="sm"
                        variant="secondary"
                        onClick={() => void handleDiscardDraft(draft.id)}
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                        <span>{t('lanRoom.draftDiscardBtn')}</span>
                      </Button>
                      <Button
                        size="sm"
                        onClick={() => void handleSendDraft(draft.id, draft.content)}
                      >
                        <Send className="h-3.5 w-3.5" />
                        <span>{t('lanRoom.draftSendBtn')}</span>
                      </Button>
                    </div>
                  </div>
                );
              })}
            </div>
          )}

          {/* Composer with @handle Autocomplete + Runtime & Model Switchers */}
          <div className="border-t border-hairline bg-panel/60 px-4 py-3 shrink-0">
            <div className="relative mx-auto max-w-3xl space-y-2">
              {mentionCandidates.length > 0 && !isEnded && (
                <div className="absolute bottom-full left-0 mb-2 w-72 rounded-xl border border-hairline-strong bg-panel p-1.5 shadow-xl z-20">
                  {mentionCandidates.map((cand) => (
                    <button
                      key={cand.handle}
                      type="button"
                      onClick={() => insertMention(cand.handle)}
                      className="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs hover:bg-hover transition-colors"
                    >
                      <span className="font-mono font-medium text-amber-600 dark:text-amber-400">
                        @{cand.handle}
                      </span>
                      <span className="text-ink-muted truncate">
                        {cand.label}
                        {cand.project ? ` · ${cand.project}` : ''}
                      </span>
                    </button>
                  ))}
                </div>
              )}

              <div className="rounded-xl border border-hairline bg-canvas px-3 py-2 focus-within:border-amber-500/50 space-y-2">
                <textarea
                  ref={inputRef}
                  rows={2}
                  disabled={isEnded || sending}
                  value={input}
                  onChange={(e) => setInput(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
                      e.preventDefault();
                      void handleSend();
                    }
                  }}
                  placeholder={
                    isEnded
                      ? t('lanRoom.endedInputPlaceholder')
                      : t('lanRoom.inputPlaceholder')
                  }
                  className="w-full resize-none bg-transparent text-sm text-ink placeholder:text-ink-faint focus:outline-none disabled:opacity-50"
                />
                <div className="flex items-center justify-between gap-2 pt-1 border-t border-hairline/70">
                  <div className="flex items-center gap-1 min-w-0">
                    {!isEnded && (
                      <>
                        <RuntimeSwitcherPopover
                          sessionId={session.id}
                          runtimeId={session.runtime_id}
                          side="top"
                        />
                        <ModelSwitcherPopover
                          sessionId={session.id}
                          runtimeId={session.runtime_id}
                          sessionModelOverride={session.model_override}
                          side="top"
                        />
                      </>
                    )}
                  </div>
                  <Button
                    type="button"
                    size="sm"
                    disabled={isEnded || sending || !input.trim()}
                    onClick={() => void handleSend()}
                  >
                    <Send className="h-3.5 w-3.5" />
                    <span>{t('chat.send')}</span>
                  </Button>
                </div>
              </div>
            </div>
          </div>
        </div>

        {/* Right Peer Roster Drawer */}
        {rosterOpen && (
          <aside className="w-72 shrink-0 border-l border-hairline bg-sidebar/70 flex flex-col overflow-hidden">
            <div className="flex items-center justify-between border-b border-hairline px-3.5 py-2.5">
              <span className="text-xs font-semibold text-ink">
                {t('lanRoom.rosterTitle')} ({peers.length})
              </span>
              <button
                type="button"
                onClick={() => setRosterOpen(false)}
                className="rounded-md p-1 text-ink-muted hover:bg-hover hover:text-ink"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            </div>
            <div className="flex-1 overflow-y-auto p-2.5 space-y-2">
              {peers.map((peer) => {
                const badge = peerStateBadge(peer);
                const isLocalPeer = room?.local_peer_id === peer.peer_id;
                const displayLabel =
                  peer.user?.user_name && peer.user.user_name !== peer.user?.display_name
                    ? `${peer.user?.display_name ?? ''} (${peer.user.user_name})`
                    : peer.user?.display_name || peer.user?.user_id || peer.agent_handle;

                return (
                  <div
                    key={peer.peer_id}
                    className="rounded-xl border border-hairline bg-panel/80 p-2.5 space-y-1.5"
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0">
                        <div className="text-xs font-medium text-ink truncate">
                          {displayLabel}
                          {isLocalPeer && (
                            <span className="ml-1 text-[10px] text-amber-500">
                              ({t('lanRoom.youBadge')})
                            </span>
                          )}
                        </div>
                        {peer.user?.department && (
                          <div className="text-[11px] text-ink-faint truncate">
                            {peer.user.department}
                          </div>
                        )}
                      </div>
                      <span
                        className={`shrink-0 rounded-md border px-1.5 py-0.5 text-[10px] font-medium ${badge.cls}`}
                      >
                        {badge.label}
                      </span>
                    </div>

                    <div className="flex flex-wrap items-center gap-1.5 text-[11px]">
                      <button
                        type="button"
                        disabled={isEnded}
                        onClick={() => insertMention(peer.agent_handle)}
                        className="inline-flex items-center gap-0.5 rounded-md bg-amber-500/10 px-1.5 py-0.5 font-mono text-amber-700 dark:text-amber-300 hover:bg-amber-500/20 disabled:opacity-50"
                        title={t('lanRoom.clickToMention')}
                      >
                        <AtSign className="h-2.5 w-2.5" />
                        <span>{peer.agent_handle}</span>
                      </button>
                      <span className="rounded-md bg-elevated px-1.5 py-0.5 text-ink-secondary truncate max-w-[140px]">
                        {peer.project_name}
                      </span>
                    </div>

                    {peer.runtime_label && (
                      <div className="text-[10px] font-mono text-ink-muted truncate">
                        {peer.runtime_label}
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          </aside>
        )}
      </div>
    </div>
  );
};
