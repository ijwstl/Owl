import React, { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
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
  ChevronDown,
  ChevronRight,
  ChevronUp,
  Terminal,
  AlertTriangle,
  Info,
  Pencil,
  Plus,
  Gauge,
  Zap,
  Layers,
  Search,
  Sparkles,
  Copy,
  Check,
  GitFork,
  Undo2,
  X,
  Upload,
  Minimize2,
  Loader2,
  MessageCircleQuestion,
  Monitor,
  RefreshCw,
} from 'lucide-react';
import { isWailsRuntime, LOCAL_HOST_ID, owlApi, saveTextFile } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import { SlotHost } from '../slots/SlotHost';
import { MarkdownRenderer } from '../components/MarkdownRenderer';
import { FileTypeIcon } from '../components/FileTypeIcon';
import { ApprovalCard } from '../components/ApprovalCard';
import { ModelSwitcherPopover } from '../components/ModelSwitcherPopover';
import { ApprovalModePopover } from '../components/ApprovalModePopover';
import { RuntimeSwitcherPopover } from '../components/RuntimeSwitcherPopover';
import { LANRoomView } from '../components/LANRoomView';
import { ChatNavRail, type ChatNavMarker } from '../components/ChatNavRail';
import { QuickAskPanel } from '../components/QuickAskPanel';
import { AIReasoning } from '../components/ai/reasoning';
import { AITool } from '../components/ai/tool';
import { AISubagentTrace } from '../components/ai/subagent-trace';
import {
  buildTimelineItems,
  groupTimelineForRender,
  type TimelineItem,
} from '../components/ai/turn-events';
import { Button } from '../components/ui/button';
import { Badge } from '../components/ui/badge';
import { Popover, PopoverContent, PopoverTrigger } from '../components/ui/popover';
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
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from '../components/ui/context-menu';
import type {
  ApprovalEventPayload,
  ApprovalRecord,
  ContextCompactedPayload,
  JobCallbackPayload,
  ModeUpgradedPayload,
  RuntimeCommand,
  SkillRecord,
  SystemNoticePayload,
  UserMessagePayload,
  WorkspaceFileEntry,
} from '../types/owl';
import {
  buildUserMessageContent,
  isImageFilePath,
  parseUserMessageContent,
  summarizeUserMessagePreview,
  type AttachedPathRef,
  type InvokedSkillRef,
} from '../utils/messageRefs';
import {
  basename,
  formatDurationMs,
  formatLatencyMs,
  formatPercent,
  formatTime,
  formatTokenCount,
  parseJsonSafe,
} from '../utils/format';
import { useWindowsIMEFocusRecovery } from '../utils/useWindowsIMEFocusRecovery';

interface SlashCommandSpec {
  cmd: string;
  usage: string;
  descKey: string;
  takesArgs?: boolean;
}

const SLASH_COMMANDS: SlashCommandSpec[] = [
  { cmd: '/new', usage: '/new [chat|task] [workspace]', descKey: 'chat.cmdDescNew', takesArgs: true },
  { cmd: '/sessions', usage: '/sessions [n]', descKey: 'chat.cmdDescSessions' },
  { cmd: '/switch', usage: '/switch <id|index>', descKey: 'chat.cmdDescSwitch', takesArgs: true },
  { cmd: '/bind', usage: '/bind <workspace>', descKey: 'chat.cmdDescBind', takesArgs: true },
  { cmd: '/export', usage: '/export [jsonl|md]', descKey: 'chat.cmdDescExport', takesArgs: true },
  { cmd: '/compact', usage: '/compact [focus]', descKey: 'chat.cmdDescCompact', takesArgs: true },
  { cmd: '/cancel', usage: '/cancel', descKey: 'chat.cmdDescCancel' },
  { cmd: '/status', usage: '/status', descKey: 'chat.cmdDescStatus' },
  { cmd: '/help', usage: '/help', descKey: 'chat.cmdDescHelp' },
];

type ComposerTrigger =
  | { kind: 'slash'; start: number; end: number; query: string; atStart: boolean }
  | { kind: 'at'; start: number; end: number; query: string };

function detectComposerTrigger(value: string, cursor: number): ComposerTrigger | null {
  const safeCursor = Math.max(0, Math.min(cursor, value.length));
  const before = value.slice(0, safeCursor);

  // Find the nearest trigger token (`/` or `@`) preceded by start-of-string or whitespace, with no whitespace inside query.
  let idx = before.length - 1;
  while (idx >= 0) {
    const ch = before[idx];
    if (ch === ' ' || ch === '\t' || ch === '\n' || ch === '\r') {
      return null;
    }
    if (ch === '/' || ch === '@') {
      if (idx === 0 || /\s/.test(before[idx - 1])) {
        const query = before.slice(idx + 1);
        if (ch === '/') {
          return { kind: 'slash', start: idx, end: safeCursor, query, atStart: idx === 0 };
        }
        return { kind: 'at', start: idx, end: safeCursor, query };
      }
      return null;
    }
    idx--;
  }
  return null;
}

function highlightPlainText(text: string, query: string): React.ReactNode {
  const q = query.trim();
  if (!q || !text) return text;
  const lowerText = text.toLowerCase();
  const lowerQ = q.toLowerCase();
  let idx = lowerText.indexOf(lowerQ);
  if (idx === -1) return text;
  const out: React.ReactNode[] = [];
  let cursor = 0;
  let k = 0;
  while (idx !== -1) {
    if (idx > cursor) out.push(text.slice(cursor, idx));
    out.push(
      <mark
        key={`u-${k++}`}
        className="rounded-sm bg-amber-400/35 px-0.5 text-ink dark:bg-amber-400/30 dark:text-amber-100"
      >
        {text.slice(idx, idx + q.length)}
      </mark>
    );
    cursor = idx + q.length;
    idx = lowerText.indexOf(lowerQ, cursor);
  }
  if (cursor < text.length) out.push(text.slice(cursor));
  return out;
}

function extractTimelineSearchText(item: TimelineItem): string {
  if (item.kind === 'assistant') {
    return `${item.payload.reasoning ?? ''}\n${item.payload.content ?? ''}`;
  }
  if (item.kind === 'tool') {
    return `${item.call.tool_name} ${item.result?.content ?? ''}`;
  }
  if (item.kind === 'subagent') {
    return `${item.spawned.role} ${item.spawned.task} ${item.completed?.summary ?? ''} ${item.completed?.error ?? ''}`;
  }
  const ev = item.event;
  if (ev.event_type === 'user_message') {
    const raw = parseJsonSafe<UserMessagePayload>(ev.payload)?.content ?? '';
    return parseUserMessageContent(raw).text || raw;
  }
  if (ev.event_type === 'job_callback') {
    const p = parseJsonSafe<JobCallbackPayload>(ev.payload);
    return `${p?.description ?? ''} ${p?.result_summary ?? ''}`;
  }
  if (ev.event_type === 'system_notice') {
    return parseJsonSafe<SystemNoticePayload>(ev.payload)?.message ?? '';
  }
  return '';
}

/**
 * Isolated streaming reply component so high-frequency token updates NEVER re-render
 * historical messages or the surrounding ChatWorkspace tree.
 */
const LiveStreamingReply: React.FC<{
  sessionId: string;
  onContentUpdate: () => void;
}> = React.memo(({ sessionId, onContentUpdate }) => {
  const { t } = useTranslation();
  const streamBuf = useOwlStore((s) => s.streamingBuffers[sessionId]);

  useEffect(() => {
    if (streamBuf) {
      onContentUpdate();
    }
  }, [streamBuf?.content.length, streamBuf?.reasoning.length, streamBuf, onContentUpdate]);

  if (!streamBuf) return null;

  return (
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
          <span>{t('telemetry.tokPerSec', { rate: streamBuf.tokensPerSec.toFixed(1) })}</span>
        )}
        {streamBuf.outputTokens > 0 && (
          <span>{t('telemetry.outputTokens', { n: formatTokenCount(streamBuf.outputTokens) })}</span>
        )}
        {streamBuf.firstTokenMs > 0 && (
          <span>{t('telemetry.ttft', { ms: formatLatencyMs(streamBuf.firstTokenMs) })}</span>
        )}
      </div>
    </div>
  );
});

LiveStreamingReply.displayName = 'LiveStreamingReply';

const USER_MSG_COLLAPSE_MAX_PX = 154;

interface CollapsibleUserMessageTextProps {
  text: string;
  highlightQuery: string;
  expanded: boolean;
  onToggleExpand: () => void;
  onOverflowChange: (overflowing: boolean) => void;
  expandLabel: string;
}

const CollapsibleUserMessageText: React.FC<CollapsibleUserMessageTextProps> = React.memo(
  ({ text, highlightQuery, expanded, onToggleExpand, onOverflowChange, expandLabel }) => {
    const contentRef = useRef<HTMLDivElement>(null);
    const [overflowing, setOverflowing] = useState(false);

    useLayoutEffect(() => {
      const el = contentRef.current;
      if (!el) return;
      const measure = () => {
        const next = el.scrollHeight > USER_MSG_COLLAPSE_MAX_PX + 12;
        setOverflowing((prev) => {
          if (prev !== next) onOverflowChange(next);
          return next;
        });
      };
      measure();
      if (typeof ResizeObserver === 'undefined') return;
      const ro = new ResizeObserver(measure);
      ro.observe(el);
      return () => ro.disconnect();
    }, [text, onOverflowChange]);

    // Auto-reveal when active search query matches inside this message
    const matchesSearch = Boolean(
      highlightQuery && text.toLowerCase().includes(highlightQuery.toLowerCase())
    );
    const isCollapsed = overflowing && !expanded && !matchesSearch;

    return (
      <div className="relative">
        <div
          ref={contentRef}
          style={isCollapsed ? { maxHeight: `${USER_MSG_COLLAPSE_MAX_PX}px` } : undefined}
          className={`whitespace-pre-wrap break-words transition-[max-height] duration-200 ${
            isCollapsed ? 'overflow-hidden' : ''
          }`}
        >
          {highlightQuery ? highlightPlainText(text, highlightQuery) : text}
        </div>
        {isCollapsed && (
          <button
            type="button"
            onClick={onToggleExpand}
            aria-label={expandLabel}
            title={expandLabel}
            className="group/fade absolute inset-x-0 bottom-0 flex h-14 items-end justify-center bg-gradient-to-t from-elevated via-elevated/85 to-transparent pb-0.5 cursor-pointer select-none focus:outline-none"
          >
            <span className="inline-flex items-center gap-1 rounded-full border border-transparent px-2 py-0.5 text-[11px] font-medium text-ink-muted opacity-0 group-hover:opacity-100 group-hover/fade:opacity-100 group-hover/fade:border-hairline group-hover/fade:bg-panel/90 group-hover/fade:text-ink transition-all duration-150">
              <ChevronDown className="h-3 w-3" />
              <span>{expandLabel}</span>
            </span>
          </button>
        )}
      </div>
    );
  }
);
CollapsibleUserMessageText.displayName = 'CollapsibleUserMessageText';

export const ChatWorkspace: React.FC = () => {
  const { t } = useTranslation();
  const appInfo = useOwlStore((s) => s.appInfo);
  const config = useOwlStore((s) => s.config);
  const activeAppView = useOwlStore((s) => s.activeAppView);
  const activeSessionId = useOwlStore((s) => s.activeSessionId);
  const draftWorkspaceId = useOwlStore((s) => s.draftWorkspaceId);
  const draftIncognito = useOwlStore((s) => s.draftIncognito);
  const draftModelOverride = useOwlStore((s) => s.draftModelOverride);
  const draftThinkingEffort = useOwlStore((s) => s.draftThinkingEffort);
  const draftApprovalPolicy = useOwlStore((s) => s.draftApprovalPolicy);
  const draftRuntimeId = useOwlStore((s) => s.draftRuntimeId);
  const agentRuntimes = useOwlStore((s) => s.agentRuntimes);
  const refreshRuntimes = useOwlStore((s) => s.refreshRuntimes);
  const sessions = useOwlStore((s) => s.sessions);
  const workspaces = useOwlStore((s) => s.workspaces);
  const eventsBySession = useOwlStore((s) => s.eventsBySession);
  const sessionStatsById = useOwlStore((s) => s.sessionStatsById);
  const streamRunId = useOwlStore((s) =>
    s.activeSessionId ? s.streamingBuffers[s.activeSessionId]?.runId : undefined
  );
  const pendingApprovals = useOwlStore((s) => s.pendingApprovals);
  const rightPanelOpen = useOwlStore((s) => s.rightPanelOpen);
  const pendingSearchJump = useOwlStore((s) => s.pendingSearchJump);
  const commandNoticesBySession = useOwlStore((s) => s.commandNoticesBySession);
  const pendingDroppedFiles = useOwlStore((s) => s.pendingDroppedFiles);
  const compactingBySession = useOwlStore((s) => s.compactingBySession);

  const createSession = useOwlStore((s) => s.createSession);
  const setDraftWorkspace = useOwlStore((s) => s.setDraftWorkspace);
  const setDraftIncognito = useOwlStore((s) => s.setDraftIncognito);
  const setDraftModelOverride = useOwlStore((s) => s.setDraftModelOverride);
  const setDraftApprovalPolicy = useOwlStore((s) => s.setDraftApprovalPolicy);
  const setDraftRuntimeId = useOwlStore((s) => s.setDraftRuntimeId);
  const setSessionModel = useOwlStore((s) => s.setSessionModel);
  const setSessionApprovalPolicy = useOwlStore((s) => s.setSessionApprovalPolicy);
  const renameSession = useOwlStore((s) => s.renameSession);
  const toggleSessionIncognito = useOwlStore((s) => s.toggleSessionIncognito);
  const upgradeSessionToTask = useOwlStore((s) => s.upgradeSessionToTask);
  const forkSession = useOwlStore((s) => s.forkSession);
  const rewindSession = useOwlStore((s) => s.rewindSession);
  const sendMessage = useOwlStore((s) => s.sendMessage);
  const dismissCommandNotice = useOwlStore((s) => s.dismissCommandNotice);
  const consumePendingDroppedFiles = useOwlStore((s) => s.consumePendingDroppedFiles);
  const cancelSession = useOwlStore((s) => s.cancelSession);
  const openPromptInspector = useOwlStore((s) => s.openPromptInspector);
  const openFilePreview = useOwlStore((s) => s.openFilePreview);
  const setRightPanelOpen = useOwlStore((s) => s.setRightPanelOpen);
  const setRightPanelTab = useOwlStore((s) => s.setRightPanelTab);
  const openJobDetails = useOwlStore((s) => s.openJobDetails);
  const setPendingSearchJump = useOwlStore((s) => s.setPendingSearchJump);
  const pushToast = useOwlStore((s) => s.pushToast);
  const saveComposerDraft = useOwlStore((s) => s.saveComposerDraft);
  const clearComposerDraft = useOwlStore((s) => s.clearComposerDraft);
  const activeHostId = useOwlStore((s) => s.activeHostId);
  const remoteHosts = useOwlStore((s) => s.remoteHosts);
  const switchActiveHost = useOwlStore((s) => s.switchActiveHost);
  const probeRemoteHost = useOwlStore((s) => s.probeRemoteHost);
  const openSettingsTab = useOwlStore((s) => s.openSettingsTab);

  const activeRemoteHost =
    activeHostId !== LOCAL_HOST_ID
      ? remoteHosts.find((h) => h.id === activeHostId) ?? null
      : null;

  const composerKey = activeSessionId
    ? `${activeHostId}:session:${activeSessionId}`
    : draftWorkspaceId
    ? `${activeHostId}:draft:task:${draftWorkspaceId}`
    : `${activeHostId}:draft:chat`;

  const initialDraft = useOwlStore.getState().composerDrafts[composerKey];
  const [input, setInput] = useState(() => initialDraft?.input ?? '');
  const [cursorPos, setCursorPos] = useState(() => initialDraft?.input.length ?? 0);
  const [attachedPaths, setAttachedPaths] = useState<AttachedPathRef[]>(
    () => initialDraft?.attachedPaths ?? []
  );
  const [pendingDraftFiles, setPendingDraftFiles] = useState<
    Array<{ id: string; file: File; isImage: boolean; previewUrl?: string }>
  >(() => initialDraft?.pendingDraftFiles ?? []);
  const [selectedSkills, setSelectedSkills] = useState<InvokedSkillRef[]>(
    () => initialDraft?.selectedSkills ?? []
  );

  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const isComposingRef = useRef(false);
  const lastCompositionEndRef = useRef(0);
  const titleComposingRef = useRef(false);
  const sendingDraftRef = useRef(false);

  // Live snapshot ref so session switches and view unmounts persist unsent drafts accurately.
  const composerKeyRef = useRef(composerKey);
  const draftStateRef = useRef({
    input,
    attachedPaths,
    selectedSkills,
    pendingDraftFiles,
  });
  draftStateRef.current = {
    input: isComposingRef.current && textareaRef.current ? textareaRef.current.value : input,
    attachedPaths,
    selectedSkills,
    pendingDraftFiles,
  };
  const [composerHeight, setComposerHeight] = useState(148);
  const [sessionSkills, setSessionSkills] = useState<SkillRecord[]>([]);
  const [atFiles, setAtFiles] = useState<WorkspaceFileEntry[]>([]);
  const [loadingAtFiles, setLoadingAtFiles] = useState(false);
  const [menuDismissedAtKey, setMenuDismissedAtKey] = useState<string | null>(null);
  const [sending, setSending] = useState(false);
  const [editingTitle, setEditingTitle] = useState(false);
  const [titleDraft, setTitleDraft] = useState('');
  const [showBindModal, setShowBindModal] = useState(false);
  const [bindWsId, setBindWsId] = useState('');
  const [autocompleteIdx, setAutocompleteIdx] = useState(0);
  const [showScrollBottom, setShowScrollBottom] = useState(false);
  const [activeNavMarkerId, setActiveNavMarkerId] = useState<string | null>(null);
  const [focusedEventId, setFocusedEventId] = useState<string | null>(null);
  const [copiedMsgId, setCopiedMsgId] = useState<string | null>(null);
  const [forkingMsgId, setForkingMsgId] = useState<string | null>(null);
  const [expandedProcessIds, setExpandedProcessIds] = useState<Record<string, boolean>>({});
  const [expandedUserMsgIds, setExpandedUserMsgIds] = useState<Record<string, boolean>>({});
  const [overflowUserMsgIds, setOverflowUserMsgIds] = useState<Record<string, boolean>>({});
  const [recallPopoverEventId, setRecallPopoverEventId] = useState<string | null>(null);
  const [recallingEventId, setRecallingEventId] = useState<string | null>(null);
  const [uploadingAttachments, setUploadingAttachments] = useState(false);
  const [isDragOver, setIsDragOver] = useState(false);
  const [lightboxImage, setLightboxImage] = useState<{
    url: string;
    name: string;
    path: string;
  } | null>(null);
  const [expandedCompactIds, setExpandedCompactIds] = useState<Record<string, boolean>>({});
  const dragDepthRef = useRef(0);

  // In-conversation search state (Cmd/Ctrl + F)
  const [chatSearchOpen, setChatSearchOpen] = useState(false);
  const [chatSearchQuery, setChatSearchQuery] = useState('');
  const [chatSearchMatchIdx, setChatSearchMatchIdx] = useState(0);
  const chatSearchInputRef = useRef<HTMLInputElement | null>(null);

  // Ephemeral Quick Ask ("随时问") floating side dialog state — strictly in-memory, destroyed on close or session switch
  const [quickAskOpen, setQuickAskOpen] = useState(false);
  const [quickAskQuote, setQuickAskQuote] = useState('');
  const [quickAskFocusNonce, setQuickAskFocusNonce] = useState(0);
  const [contextSelectedText, setContextSelectedText] = useState('');

  const conversationViewportRef = useRef<HTMLDivElement | null>(null);
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const composerShellRef = useRef<HTMLDivElement | null>(null);
  const autocompleteMenuRef = useRef<HTMLDivElement | null>(null);
  const stickyBottomRef = useRef(true);
  const scrollRafRef = useRef<number | null>(null);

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

  const effectiveRuntimeId =
    (activeSession ? activeSession.runtime_id : draftRuntimeId) || 'owl-native';
  const activeACPRuntime = useMemo(
    () =>
      effectiveRuntimeId !== 'owl-native'
        ? agentRuntimes.find((r) => r.id === effectiveRuntimeId) ?? null
        : null,
    [agentRuntimes, effectiveRuntimeId]
  );
  const acpCommands = useMemo<RuntimeCommand[]>(
    () => activeACPRuntime?.capabilities?.available_commands ?? [],
    [activeACPRuntime]
  );
  const autoProbedRuntimeRef = useRef<Set<string>>(new Set());

  const effectiveWorkspaceId = activeSession?.workspace_id ?? draftWorkspaceId ?? undefined;
  const activeWorkspace = useMemo(
    () =>
      effectiveWorkspaceId
        ? workspaces.find((w) => w.id === effectiveWorkspaceId) ?? null
        : null,
    [workspaces, effectiveWorkspaceId]
  );

  // Close & destroy ephemeral Quick Ask whenever switching main sessions
  const prevQuickAskSessionRef = useRef<string | null>(activeSessionId);
  useEffect(() => {
    if (prevQuickAskSessionRef.current !== activeSessionId) {
      prevQuickAskSessionRef.current = activeSessionId;
      setQuickAskOpen(false);
      setQuickAskQuote('');
    }
  }, [activeSessionId]);

  const openQuickAsk = useCallback((selectedExcerpt: string) => {
    const trimmed = selectedExcerpt.trim();
    if (trimmed) {
      setQuickAskQuote(trimmed);
    }
    setQuickAskOpen(true);
    setQuickAskFocusNonce((n) => n + 1);
  }, []);

  // Track live floating composer height so scrolled messages always clear the bottom floating bar.
  // Skip updates during active IME composition so Windows WebView2 never reflows mid-composition.
  useLayoutEffect(() => {
    const el = composerShellRef.current;
    if (!el) return;
    const update = () => {
      if (isComposingRef.current) return;
      const h = Math.ceil(el.getBoundingClientRect().height);
      if (h > 0) setComposerHeight((prev) => (prev === h ? prev : h));
    };
    update();
    if (typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(update);
    ro.observe(el);
    return () => ro.disconnect();
  }, [activeSessionId]);

  const isLanGroupSession = activeSession?.session_kind === 'lan_group';

  useWindowsIMEFocusRecovery({
    textareaRef,
    isComposingRef,
    visible: activeAppView === 'workbench' && !isLanGroupSession,
  });

  // Composition-safe DOM sync: never overwrite textarea.value while Windows/macOS IME composition is active.
  useLayoutEffect(() => {
    const el = textareaRef.current;
    if (!el || isComposingRef.current) return;
    if (el.value !== input) {
      el.value = input;
    }
  }, [input, isLanGroupSession]);

  const events = useMemo(
    () => (activeSessionId ? eventsBySession[activeSessionId] ?? [] : []),
    [eventsBySession, activeSessionId]
  );

  const activeStats = activeSessionId ? sessionStatsById[activeSessionId] : undefined;

  const timelineItems = useMemo(
    () => buildTimelineItems(events, streamRunId),
    [events, streamRunId]
  );

  // In-conversation keyword matches (returns matching TimelineItem IDs)
  const effectiveSearchQuery = chatSearchOpen ? chatSearchQuery.trim() : '';
  const matchedItemIds = useMemo(() => {
    if (!effectiveSearchQuery) return [];
    const lowerQ = effectiveSearchQuery.toLowerCase();
    const ids: string[] = [];
    for (const item of timelineItems) {
      const txt = extractTimelineSearchText(item);
      if (txt && txt.toLowerCase().includes(lowerQ)) {
        ids.push(item.id);
      }
    }
    return ids;
  }, [timelineItems, effectiveSearchQuery]);

  const matchedItemIdSet = useMemo(() => new Set(matchedItemIds), [matchedItemIds]);
  const activeSearchMatchId =
    matchedItemIds.length > 0
      ? matchedItemIds[Math.min(chatSearchMatchIdx, matchedItemIds.length - 1)]
      : null;

  // Quick-jump navigation rail markers: strictly user inputs only (stripped of raw attachment/skill headers)
  const navMarkers = useMemo<ChatNavMarker[]>(() => {
    const out: ChatNavMarker[] = [];
    let userIdx = 0;
    for (const item of timelineItems) {
      if (item.kind !== 'event' || item.event.event_type !== 'user_message') continue;
      userIdx++;
      const p = parseJsonSafe<UserMessagePayload>(item.event.payload);
      const preview = summarizeUserMessagePreview(p?.content ?? '', 90);
      out.push({
        id: item.id,
        index: userIdx,
        preview,
        timestamp: item.event.created_at,
        isSearchMatch: matchedItemIdSet.has(item.id),
        isActiveSearchMatch: item.id === activeSearchMatchId,
      });
    }
    return out;
  }, [timelineItems, matchedItemIdSet, activeSearchMatchId]);

  const sessionPendingApprovals = useMemo(
    () =>
      activeSessionId
        ? pendingApprovals.filter(
            (a) => a.session_id === activeSessionId && a.status === 'pending'
          )
        : [],
    [pendingApprovals, activeSessionId]
  );

  const isSessionActiveForGrouping =
    activeSession?.status === 'running' ||
    activeSession?.status === 'waiting_approval' ||
    sessionPendingApprovals.length > 0 ||
    Boolean(streamRunId);

  const renderBlocks = useMemo(
    () => groupTimelineForRender(timelineItems, { isSessionActive: isSessionActiveForGrouping }),
    [timelineItems, isSessionActiveForGrouping]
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

  // Load active enabled skills for the current session or draft (Global + bound Project) for `/` autocomplete
  useEffect(() => {
    let cancelled = false;
    if (activeSessionId) {
      void owlApi
        .getSessionCapabilities(activeSessionId)
        .then((caps) => {
          if (!cancelled) {
            setSessionSkills((caps.skills ?? []).filter((s) => s.enabled));
          }
        })
        .catch(() => {
          if (!cancelled) setSessionSkills([]);
        });
    } else {
      const reqs = [owlApi.listSkills({ scope: 'global' }).catch(() => [] as SkillRecord[])];
      if (draftWorkspaceId) {
        reqs.push(
          owlApi
            .listSkills({ scope: 'workspace', workspace_id: draftWorkspaceId })
            .catch(() => [] as SkillRecord[])
        );
      }
      void Promise.all(reqs).then((lists) => {
        if (cancelled) return;
        const byKey = new Map<string, SkillRecord>();
        for (const list of lists) {
          for (const sk of list) {
            if (sk.enabled) byKey.set(sk.key, sk);
          }
        }
        setSessionSkills(Array.from(byKey.values()));
      });
    }
    return () => {
      cancelled = true;
    };
  }, [activeSessionId, activeSession?.mode, activeSession?.workspace_id, draftWorkspaceId]);

  // Detect active `/` (skills + slash commands) or `@` (workspace / local files) trigger at cursor
  const rawTrigger = useMemo(() => detectComposerTrigger(input, cursorPos), [input, cursorPos]);
  const triggerKey = rawTrigger
    ? `${rawTrigger.kind}:${rawTrigger.start}:${rawTrigger.query}`
    : null;
  const activeTrigger =
    rawTrigger && triggerKey !== menuDismissedAtKey ? rawTrigger : null;

  // Live workspace file search when `@` trigger is open
  useEffect(() => {
    if (!activeTrigger || activeTrigger.kind !== 'at' || !activeWorkspace) {
      setAtFiles([]);
      setLoadingAtFiles(false);
      return;
    }
    let cancelled = false;
    setLoadingAtFiles(true);
    const timer = window.setTimeout(() => {
      void owlApi
        .searchWorkspaceFiles(activeWorkspace.id, activeTrigger.query, 24)
        .then((list) => {
          if (!cancelled) {
            setAtFiles(list);
          }
        })
        .catch(() => {
          if (!cancelled) setAtFiles([]);
        })
        .finally(() => {
          if (!cancelled) setLoadingAtFiles(false);
        });
    }, 90);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [activeTrigger?.kind, activeTrigger?.kind === 'at' ? activeTrigger.query : '', activeWorkspace]);

  // Lazily probe an active ACP runtime once when the user opens `/` before any turn has run,
  // so native ACP slash commands (e.g. Claude /compact, /code-review, /usage) appear immediately.
  useEffect(() => {
    if (
      activeTrigger?.kind !== 'slash' ||
      !activeACPRuntime ||
      activeACPRuntime.kind !== 'acp' ||
      !activeACPRuntime.command_available ||
      acpCommands.length > 0 ||
      autoProbedRuntimeRef.current.has(activeACPRuntime.id)
    ) {
      return;
    }
    autoProbedRuntimeRef.current.add(activeACPRuntime.id);
    void owlApi
      .probeRuntime(activeACPRuntime.id)
      .then(() => refreshRuntimes())
      .catch(() => {});
  }, [activeTrigger?.kind, activeACPRuntime, acpCommands.length, refreshRuntimes]);

  type AutocompleteOption =
    | { kind: 'acp_command'; id: string; command: RuntimeCommand; runtimeLabel: string }
    | { kind: 'skill'; id: string; skill: SkillRecord }
    | { kind: 'command'; id: string; command: SlashCommandSpec }
    | { kind: 'file'; id: string; entry: WorkspaceFileEntry }
    | { kind: 'browse_files'; id: string }
    | { kind: 'browse_folders'; id: string };

  const autocompleteOptions = useMemo<AutocompleteOption[]>(() => {
    if (!activeTrigger) return [];
    const q = activeTrigger.query.toLowerCase();

    if (activeTrigger.kind === 'slash') {
      const opts: AutocompleteOption[] = [];
      const acpCmdNameSet = new Set<string>();
      if (activeACPRuntime && activeTrigger.atStart) {
        const rtLabel = activeACPRuntime.name || activeACPRuntime.id;
        for (const cmd of acpCommands) {
          acpCmdNameSet.add(cmd.name.toLowerCase());
          if (
            !q ||
            cmd.name.toLowerCase().includes(q) ||
            (cmd.description || '').toLowerCase().includes(q)
          ) {
            opts.push({
              kind: 'acp_command',
              id: `acp_cmd:${cmd.name}`,
              command: cmd,
              runtimeLabel: rtLabel,
            });
          }
        }
      }
      for (const sk of sessionSkills) {
        if (
          !q ||
          sk.key.toLowerCase().includes(q) ||
          (sk.name || '').toLowerCase().includes(q) ||
          (sk.description || '').toLowerCase().includes(q)
        ) {
          opts.push({ kind: 'skill', id: `skill:${sk.key}`, skill: sk });
        }
      }
      if (activeTrigger.atStart) {
        for (const cmd of SLASH_COMMANDS) {
          // On external ACP runtimes, /compact is executed natively by the ACP agent rather than Owl host.
          if (activeACPRuntime && cmd.cmd === '/compact' && acpCmdNameSet.has('compact')) {
            continue;
          }
          if (!q || cmd.cmd.slice(1).startsWith(q) || cmd.cmd.toLowerCase().includes(q)) {
            opts.push({ kind: 'command', id: `cmd:${cmd.cmd}`, command: cmd });
          }
        }
      }
      return opts;
    }

    // `@` file/folder trigger
    const opts: AutocompleteOption[] = atFiles.map((entry) => ({
      kind: 'file',
      id: `file:${entry.path}`,
      entry,
    }));
    opts.push({ kind: 'browse_files', id: 'action:browse_files' });
    opts.push({ kind: 'browse_folders', id: 'action:browse_folders' });
    return opts;
  }, [activeTrigger, activeACPRuntime, acpCommands, sessionSkills, atFiles]);

  useEffect(() => {
    setAutocompleteIdx(0);
  }, [autocompleteOptions.length, triggerKey]);

  // Keep active keyboard-selected item inside `@` / `/` popover visible when navigating with ArrowUp / ArrowDown.
  useEffect(() => {
    if (!activeTrigger || autocompleteOptions.length === 0) return;
    const menu = autocompleteMenuRef.current;
    if (!menu) return;
    const activeEl = menu.querySelector<HTMLElement>(
      `[data-autocomplete-idx="${autocompleteIdx}"]`
    );
    if (activeEl) {
      activeEl.scrollIntoView({ block: 'nearest' });
    }
  }, [autocompleteIdx, activeTrigger?.kind, triggerKey, autocompleteOptions.length]);

  const scheduleStickToBottom = useCallback(() => {
    if (!stickyBottomRef.current) return;
    if (scrollRafRef.current !== null) return;
    scrollRafRef.current = window.requestAnimationFrame(() => {
      scrollRafRef.current = null;
      const el = scrollRef.current;
      if (el && stickyBottomRef.current) {
        el.scrollTop = el.scrollHeight;
      }
    });
  }, []);

  const jumpToEventId = useCallback(
    (eventId: string, pulse = true) => {
      // Auto-expand any collapsed turn_process containing the target event before scrolling
      const containingBlock = renderBlocks.find(
        (b) => b.kind === 'turn_process' && b.items.some((it) => it.id === eventId)
      );
      if (containingBlock && containingBlock.kind === 'turn_process') {
        setExpandedProcessIds((prev) =>
          prev[containingBlock.id] ? prev : { ...prev, [containingBlock.id]: true }
        );
      }

      const scrollNow = () => {
        const container = scrollRef.current;
        if (!container) return false;
        const escaped = eventId.replace(/"/g, '\\"');
        const node = container.querySelector<HTMLElement>(`[data-event-id="${escaped}"]`);
        if (!node) return false;
        stickyBottomRef.current = false;
        node.scrollIntoView({ behavior: 'smooth', block: 'center' });
        setActiveNavMarkerId(eventId);
        if (pulse) {
          setFocusedEventId(eventId);
          window.setTimeout(() => {
            setFocusedEventId((cur) => (cur === eventId ? null : cur));
          }, 1600);
        }
        return true;
      };

      if (!scrollNow()) {
        window.requestAnimationFrame(() => {
          scrollNow();
        });
      }
    },
    [renderBlocks]
  );

  const handleScroll = useCallback(() => {
    const el = scrollRef.current;
    if (!el) return;
    const maxScroll = Math.max(0, el.scrollHeight - el.clientHeight);
    const distanceFromBottom = maxScroll - el.scrollTop;
    stickyBottomRef.current = distanceFromBottom < 90;
    setShowScrollBottom(distanceFromBottom > 180);

    // Highlight the user prompt closest to the top third of the scroll viewport
    const userNodes = el.querySelectorAll<HTMLElement>('[data-user-event-id]');
    if (userNodes.length > 0) {
      const containerTop = el.getBoundingClientRect().top;
      const anchorY = containerTop + el.clientHeight * 0.35;
      let chosen: string | null = userNodes[0].dataset.userEventId ?? null;
      for (const node of userNodes) {
        if (node.getBoundingClientRect().top <= anchorY) {
          chosen = node.dataset.userEventId ?? chosen;
        } else {
          break;
        }
      }
      setActiveNavMarkerId((prev) => (prev === chosen ? prev : chosen));
    }
  }, []);

  const scrollToTop = useCallback(() => {
    const el = scrollRef.current;
    if (!el) return;
    stickyBottomRef.current = false;
    el.scrollTo({ top: 0, behavior: 'smooth' });
  }, []);

  const scrollToBottom = useCallback(() => {
    const el = scrollRef.current;
    if (!el) return;
    stickyBottomRef.current = true;
    setShowScrollBottom(false);
    el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' });
  }, []);

  useEffect(() => {
    scheduleStickToBottom();
  }, [events.length, scheduleStickToBottom]);

  useEffect(() => {
    return () => {
      if (scrollRafRef.current !== null) {
        window.cancelAnimationFrame(scrollRafRef.current);
      }
    };
  }, []);

  // Keyboard shortcut: Cmd/Ctrl + F opens in-conversation search when viewing workbench
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (activeAppView !== 'workbench') return;
      if ((e.metaKey || e.ctrlKey) && !e.shiftKey && e.key.toLowerCase() === 'f') {
        e.preventDefault();
        setChatSearchOpen(true);
        window.setTimeout(() => {
          chatSearchInputRef.current?.focus();
          chatSearchInputRef.current?.select();
        }, 10);
      } else if (e.key === 'Escape' && chatSearchOpen) {
        setChatSearchOpen(false);
        setChatSearchQuery('');
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [activeAppView, chatSearchOpen]);

  // Reset search match index & jump to first hit when query changes
  useEffect(() => {
    setChatSearchMatchIdx(0);
    if (matchedItemIds.length > 0) {
      jumpToEventId(matchedItemIds[0], false);
    }
  }, [effectiveSearchQuery, matchedItemIds, jumpToEventId]);

  // Execute pending cross-session jump triggered by GlobalSearchModal (Cmd/Ctrl+Shift+F)
  useEffect(() => {
    if (!pendingSearchJump || !activeSessionId || pendingSearchJump.sessionId !== activeSessionId) {
      return;
    }
    if (events.length === 0 && pendingSearchJump.eventId) return;
    const targetEventId = pendingSearchJump.eventId;
    const jumpQuery = pendingSearchJump.query ?? '';
    setPendingSearchJump(null);
    if (jumpQuery) {
      setChatSearchOpen(true);
      setChatSearchQuery(jumpQuery);
    }
    if (targetEventId) {
      window.setTimeout(() => jumpToEventId(targetEventId, true), 60);
    }
  }, [pendingSearchJump, activeSessionId, events.length, setPendingSearchJump, jumpToEventId]);

  const navigateSearchMatch = useCallback(
    (delta: 1 | -1) => {
      if (matchedItemIds.length === 0) return;
      setChatSearchMatchIdx((prev) => {
        const next = (prev + delta + matchedItemIds.length) % matchedItemIds.length;
        jumpToEventId(matchedItemIds[next], true);
        return next;
      });
    },
    [matchedItemIds, jumpToEventId]
  );

  // Persist outgoing session's unsent draft & restore incoming session's isolated draft.
  useEffect(() => {
    const prevKey = composerKeyRef.current;
    if (prevKey !== composerKey) {
      if (!sendingDraftRef.current) {
        saveComposerDraft(prevKey, draftStateRef.current);
      }
      composerKeyRef.current = composerKey;
      isComposingRef.current = false;
      const saved = useOwlStore.getState().composerDrafts[composerKey];
      const nextInput = saved?.input ?? '';
      setInput(nextInput);
      setCursorPos(nextInput.length);
      setAttachedPaths(saved?.attachedPaths ?? []);
      setPendingDraftFiles(saved?.pendingDraftFiles ?? []);
      setSelectedSkills(saved?.selectedSkills ?? []);
      if (textareaRef.current) {
        textareaRef.current.value = nextInput;
      }
    }
  }, [composerKey, saveComposerDraft]);

  // Also save the current session's draft when navigating away from Workbench (e.g. to Settings).
  useEffect(() => {
    return () => {
      saveComposerDraft(composerKeyRef.current, draftStateRef.current);
    };
  }, [saveComposerDraft]);

  useEffect(() => {
    stickyBottomRef.current = true;
    setShowScrollBottom(false);
    setActiveNavMarkerId(null);
    if (!pendingSearchJump || pendingSearchJump.sessionId !== activeSessionId) {
      setChatSearchOpen(false);
      setChatSearchQuery('');
      const el = scrollRef.current;
      if (el) el.scrollTop = el.scrollHeight;
    }
    setEditingTitle(false);
    setMenuDismissedAtKey(null);
    setExpandedProcessIds({});
    setExpandedUserMsgIds({});
    setOverflowUserMsgIds({});
    setRecallPopoverEventId(null);
    if (!activeSessionId && activeAppView === 'workbench') {
      window.requestAnimationFrame(() => textareaRef.current?.focus());
    }
  }, [activeSessionId, draftWorkspaceId]);

  const handleConfirmRecall = async (eventId: string) => {
    if (!activeSession || recallingEventId) return;
    setRecallingEventId(eventId);
    try {
      const restored = await rewindSession(activeSession.id, eventId);
      setRecallPopoverEventId(null);
      if (restored !== null) {
        const parsed = parseUserMessageContent(restored);
        isComposingRef.current = false;
        setAttachedPaths(parsed.attachments);
        setSelectedSkills(parsed.skills);
        setInput(parsed.text);
        setCursorPos(parsed.text.length);
        window.requestAnimationFrame(() => {
          const el = textareaRef.current;
          if (el) {
            if (el.value !== parsed.text) el.value = parsed.text;
            el.focus();
            el.setSelectionRange(parsed.text.length, parsed.text.length);
          }
        });
      }
    } finally {
      setRecallingEventId(null);
    }
  };

  const appendAttachmentItems = useCallback((items: AttachedPathRef[]) => {
    if (!items.length) return;
    setAttachedPaths((prev) => {
      const existing = new Set(prev.map((item) => item.path));
      const added: AttachedPathRef[] = [];
      for (const raw of items) {
        const clean = (raw.path || '').trim();
        if (clean && !existing.has(clean)) {
          existing.add(clean);
          added.push({
            path: clean,
            isDir: Boolean(raw.isDir),
            isImage: raw.isImage ?? (!raw.isDir && isImageFilePath(clean)),
          });
        }
      }
      return added.length > 0 ? [...prev, ...added] : prev;
    });
    textareaRef.current?.focus();
  }, []);

  const appendAttachments = (paths: string[], isDir: boolean) => {
    appendAttachmentItems(
      paths.map((p) => ({ path: p, isDir, isImage: !isDir && isImageFilePath(p) }))
    );
  };

  // Consume native OS drag-and-drop file paths pushed by Wails desktop window (or attached from File Tree).
  // Skip when the active session is a group chat so GroupChatComposer consumes them instead.
  useEffect(() => {
    if (
      activeAppView !== 'workbench' ||
      pendingDroppedFiles.length === 0 ||
      activeSession?.session_kind === 'lan_group'
    ) {
      return;
    }
    const items = consumePendingDroppedFiles();
    if (items.length === 0) return;
    dragDepthRef.current = 0;
    setIsDragOver(false);
    appendAttachmentItems(
      items.map((it) => ({
        path: it.path,
        isDir: it.is_dir,
        isImage: it.is_image,
      }))
    );
  }, [
    activeAppView,
    activeSession?.session_kind,
    pendingDroppedFiles,
    consumePendingDroppedFiles,
    appendAttachmentItems,
  ]);

  const readFileAsBase64 = (file: File): Promise<string> =>
    new Promise((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => {
        const result = typeof reader.result === 'string' ? reader.result : '';
        const commaIdx = result.indexOf(',');
        resolve(commaIdx >= 0 ? result.slice(commaIdx + 1) : result);
      };
      reader.onerror = () => reject(reader.error ?? new Error('Failed to read file'));
      reader.readAsDataURL(file);
    });

  const stageDraftFiles = (files: File[]) => {
    const maxBytes = 15 * 1024 * 1024;
    const staged: Array<{ id: string; file: File; isImage: boolean; previewUrl?: string }> = [];
    for (const file of files) {
      if (file.size === 0) continue;
      if (file.size > maxBytes) {
        pushToast({
          level: 'warn',
          title: t('chat.attachmentTooLargeTitle'),
          description: t('chat.attachmentTooLargeDesc', { name: file.name || 'image' }),
        });
        continue;
      }
      const isImg =
        file.type.startsWith('image/') || isImageFilePath(file.name || '');
      staged.push({
        id: `draft-file-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
        file,
        isImage: isImg,
        previewUrl: isImg ? URL.createObjectURL(file) : undefined,
      });
    }
    if (staged.length > 0) {
      setPendingDraftFiles((prev) => [...prev, ...staged]);
      textareaRef.current?.focus();
    }
  };

  const removePendingDraftFile = (id: string) => {
    setPendingDraftFiles((prev) => {
      const target = prev.find((item) => item.id === id);
      if (target?.previewUrl) URL.revokeObjectURL(target.previewUrl);
      return prev.filter((item) => item.id !== id);
    });
  };

  const uploadFilesToSession = async (
    targetSessionId: string,
    files: File[]
  ): Promise<AttachedPathRef[]> => {
    const maxBytes = 15 * 1024 * 1024;
    const uploaded: AttachedPathRef[] = [];
    for (const file of files) {
      if (file.size === 0) continue;
      if (file.size > maxBytes) {
        pushToast({
          level: 'warn',
          title: t('chat.attachmentTooLargeTitle'),
          description: t('chat.attachmentTooLargeDesc', { name: file.name || 'image' }),
        });
        continue;
      }
      try {
        const dataBase64 = await readFileAsBase64(file);
        const fallbackExt =
          file.type === 'image/png'
            ? '.png'
            : file.type === 'image/jpeg'
            ? '.jpg'
            : file.type === 'image/webp'
            ? '.webp'
            : file.type === 'image/gif'
            ? '.gif'
            : '';
        const filename = file.name?.trim() || `pasted_${Date.now()}${fallbackExt || '.bin'}`;
        const saved = await owlApi.uploadAttachment({
          session_id: targetSessionId,
          filename,
          mime_type: file.type || undefined,
          data_base64: dataBase64,
        });
        uploaded.push({
          path: saved.path,
          isDir: false,
          isImage: saved.is_image,
        });
      } catch (err) {
        pushToast({
          level: 'error',
          title: t('chat.attachmentUploadFailed'),
          description: err instanceof Error ? err.message : String(err),
        });
      }
    }
    return uploaded;
  };

  const uploadAndAttachFiles = async (files: File[]) => {
    if (!files.length) return;
    if (!activeSessionId) {
      stageDraftFiles(files);
      return;
    }
    setUploadingAttachments(true);
    try {
      const uploaded = await uploadFilesToSession(activeSessionId, files);
      if (uploaded.length > 0) {
        appendAttachmentItems(uploaded);
      }
    } finally {
      setUploadingAttachments(false);
    }
  };

  const handleComposerPaste = (e: React.ClipboardEvent<HTMLTextAreaElement>) => {
    const dt = e.clipboardData;
    if (!dt) return;
    const pastedFiles: File[] = [];
    if (dt.items && dt.items.length > 0) {
      for (const item of Array.from(dt.items)) {
        if (item.kind === 'file') {
          const f = item.getAsFile();
          if (f) pastedFiles.push(f);
        }
      }
    } else if (dt.files && dt.files.length > 0) {
      pastedFiles.push(...Array.from(dt.files));
    }
    if (pastedFiles.length > 0) {
      e.preventDefault();
      void uploadAndAttachFiles(pastedFiles);
    }
  };

  const hasDragFiles = (dt: DataTransfer | null | undefined): boolean => {
    if (!dt) return false;
    if (dt.files && dt.files.length > 0) return true;
    const types = Array.from(dt.types ?? []);
    return types.includes('Files') || types.includes('public.file-url');
  };

  const handleDragEnter = (e: React.DragEvent<HTMLElement>) => {
    if (!hasDragFiles(e.dataTransfer)) return;
    e.preventDefault();
    dragDepthRef.current += 1;
    setIsDragOver(true);
  };

  const handleDragOver = (e: React.DragEvent<HTMLElement>) => {
    if (!hasDragFiles(e.dataTransfer)) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'copy';
  };

  const handleDragLeave = (e: React.DragEvent<HTMLElement>) => {
    if (!hasDragFiles(e.dataTransfer)) return;
    e.preventDefault();
    dragDepthRef.current = Math.max(0, dragDepthRef.current - 1);
    if (dragDepthRef.current === 0) {
      setIsDragOver(false);
    }
  };

  const handleDrop = (e: React.DragEvent<HTMLElement>) => {
    if (!hasDragFiles(e.dataTransfer)) return;
    e.preventDefault();
    dragDepthRef.current = 0;
    setIsDragOver(false);
    // In native Wails desktop on the local host, OS file drags are already delivered via
    // WindowFilesDropped -> StageDroppedPaths (preserving workspace paths without copying).
    // Skipping HTML5 upload here prevents duplicate attachments for dragged workspace files.
    if (isWailsRuntime() && activeHostId === LOCAL_HOST_ID) {
      return;
    }
    const dropped: File[] = [];
    if (e.dataTransfer.files && e.dataTransfer.files.length > 0) {
      dropped.push(...Array.from(e.dataTransfer.files));
    } else if (e.dataTransfer.items && e.dataTransfer.items.length > 0) {
      for (const item of Array.from(e.dataTransfer.items)) {
        if (item.kind === 'file') {
          const f = item.getAsFile();
          if (f) dropped.push(f);
        }
      }
    }
    if (dropped.length > 0) {
      void uploadAndAttachFiles(dropped);
    }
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

  const stripActiveTrigger = (trigger: ComposerTrigger): { nextInput: string; nextCursor: number } => {
    const before = input.slice(0, trigger.start);
    const after = input.slice(trigger.end);
    const nextInput = before + after;
    return { nextInput, nextCursor: before.length };
  };

  const applyAutocompleteOption = (opt: AutocompleteOption) => {
    if (!activeTrigger) return;
    isComposingRef.current = false;

    if (opt.kind === 'acp_command') {
      const nextVal = opt.command.input_hint ? `/${opt.command.name} ` : `/${opt.command.name}`;
      setInput(nextVal);
      setCursorPos(nextVal.length);
      setMenuDismissedAtKey(`slash:0:${opt.command.name}`);
      window.requestAnimationFrame(() => {
        const el = textareaRef.current;
        if (el) {
          el.focus();
          el.setSelectionRange(nextVal.length, nextVal.length);
        }
      });
      return;
    }

    if (opt.kind === 'skill') {
      const { nextInput, nextCursor } = stripActiveTrigger(activeTrigger);
      setSelectedSkills((prev) =>
        prev.some((s) => s.key === opt.skill.key)
          ? prev
          : [...prev, { key: opt.skill.key, name: opt.skill.name || opt.skill.key }]
      );
      setInput(nextInput);
      setCursorPos(nextCursor);
      setMenuDismissedAtKey(null);
      window.requestAnimationFrame(() => {
        const el = textareaRef.current;
        if (el) {
          el.focus();
          el.setSelectionRange(nextCursor, nextCursor);
        }
      });
      return;
    }

    if (opt.kind === 'command') {
      const nextVal = opt.command.takesArgs ? `${opt.command.cmd} ` : opt.command.cmd;
      setInput(nextVal);
      setCursorPos(nextVal.length);
      setMenuDismissedAtKey(`slash:0:${opt.command.cmd.slice(1)}`);
      window.requestAnimationFrame(() => {
        const el = textareaRef.current;
        if (el) {
          el.focus();
          el.setSelectionRange(nextVal.length, nextVal.length);
        }
      });
      return;
    }

    if (opt.kind === 'file') {
      const { nextInput, nextCursor } = stripActiveTrigger(activeTrigger);
      appendAttachments([opt.entry.path], opt.entry.is_dir);
      setInput(nextInput);
      setCursorPos(nextCursor);
      setMenuDismissedAtKey(null);
      window.requestAnimationFrame(() => {
        const el = textareaRef.current;
        if (el) {
          el.focus();
          el.setSelectionRange(nextCursor, nextCursor);
        }
      });
      return;
    }

    if (opt.kind === 'browse_files') {
      const { nextInput, nextCursor } = stripActiveTrigger(activeTrigger);
      setInput(nextInput);
      setCursorPos(nextCursor);
      setMenuDismissedAtKey(null);
      void handleAttachFiles();
      return;
    }

    if (opt.kind === 'browse_folders') {
      const { nextInput, nextCursor } = stripActiveTrigger(activeTrigger);
      setInput(nextInput);
      setCursorPos(nextCursor);
      setMenuDismissedAtKey(null);
      void handleAttachFolders();
    }
  };

  const isCompacting = Boolean(activeSessionId && compactingBySession[activeSessionId]);
  const isSubmitBusy = sending || isCompacting;

  const handleSend = async () => {
    const liveInput = textareaRef.current?.value ?? input;
    if (
      (!liveInput.trim() &&
        attachedPaths.length === 0 &&
        pendingDraftFiles.length === 0 &&
        selectedSkills.length === 0) ||
      sending ||
      isCompacting
    ) {
      return;
    }

    const initialSentKey = composerKeyRef.current;
    const inputSnapshot = liveInput;
    const attachedSnapshot = [...attachedPaths];
    const draftFilesSnapshot = [...pendingDraftFiles];
    const skillsSnapshot = [...selectedSkills];

    stickyBottomRef.current = true;
    sendingDraftRef.current = true;
    setSending(true);
    try {
      let targetSessionId = activeSessionId;
      if (!targetSessionId) {
        const created = await createSession({
          mode: draftWorkspaceId ? 'task' : 'chat',
          workspace_id: draftWorkspaceId ?? undefined,
          incognito: draftIncognito,
          runtime_id: draftRuntimeId || 'owl-native',
          force: true,
        });
        if (!created) {
          return;
        }
        targetSessionId = created.id;
        if (draftModelOverride || draftThinkingEffort) {
          const override = draftModelOverride || '';
          const slashIdx = override.indexOf('/');
          if (slashIdx > 0) {
            await setSessionModel(
              created.id,
              override.slice(0, slashIdx),
              override.slice(slashIdx + 1),
              draftThinkingEffort ?? ''
            );
          } else {
            await setSessionModel(created.id, '', override, draftThinkingEffort ?? '');
          }
        }
        if (draftApprovalPolicy !== 'default') {
          await setSessionApprovalPolicy(created.id, draftApprovalPolicy);
        }
      }

      let finalAttached = attachedSnapshot;
      if (draftFilesSnapshot.length > 0) {
        setUploadingAttachments(true);
        try {
          const uploaded = await uploadFilesToSession(
            targetSessionId,
            draftFilesSnapshot.map((item) => item.file)
          );
          if (uploaded.length > 0) {
            finalAttached = [...finalAttached, ...uploaded];
          }
        } finally {
          setUploadingAttachments(false);
        }
      }

      const text = buildUserMessageContent(inputSnapshot, finalAttached, skillsSnapshot);
      if (!text.trim()) return;

      const sentKey = composerKeyRef.current;
      clearComposerDraft(initialSentKey, false);
      clearComposerDraft(sentKey, false);
      clearComposerDraft(`${activeHostId}:session:${targetSessionId}`, false);
      isComposingRef.current = false;
      draftStateRef.current = {
        input: '',
        attachedPaths: [],
        selectedSkills: [],
        pendingDraftFiles: [],
      };
      setInput('');
      setCursorPos(0);
      setAttachedPaths([]);
      setPendingDraftFiles((prev) => {
        for (const item of prev) {
          if (item.previewUrl) URL.revokeObjectURL(item.previewUrl);
        }
        return [];
      });
      setSelectedSkills([]);
      setMenuDismissedAtKey(null);
      if (textareaRef.current) {
        textareaRef.current.value = '';
      }

      await sendMessage(targetSessionId, text);
    } finally {
      sendingDraftRef.current = false;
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
      const res = await saveTextFile(
        `${safeName}_${activeSession.id.slice(0, 8)}.${format}`,
        content,
        {
          title: t('chat.exportTitle'),
          mimeType:
            format === 'jsonl'
              ? 'application/x-ndjson;charset=utf-8'
              : 'text/markdown;charset=utf-8',
        }
      );
      if (res.cancelled || !res.saved) return;
      pushToast({
        level: 'success',
        title: t('chat.exportSuccess', { format: format.toUpperCase() }),
        description: res.path,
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
    if (isCompacting) {
      if (e.key === 'Enter') e.preventDefault();
      return;
    }
    if (isIMEComposing(e)) {
      return;
    }

    if (activeTrigger && autocompleteOptions.length > 0) {
      if (e.key === 'ArrowDown') {
        e.preventDefault();
        setAutocompleteIdx((i) => (i + 1) % autocompleteOptions.length);
        return;
      }
      if (e.key === 'ArrowUp') {
        e.preventDefault();
        setAutocompleteIdx((i) => (i - 1 + autocompleteOptions.length) % autocompleteOptions.length);
        return;
      }
      if (e.key === 'Escape') {
        e.preventDefault();
        if (triggerKey) setMenuDismissedAtKey(triggerKey);
        return;
      }
      if (e.key === 'Tab' || (e.key === 'Enter' && !e.shiftKey)) {
        const chosen = autocompleteOptions[autocompleteIdx];
        if (chosen) {
          // If the user already typed an exact zero-arg command (e.g. "/help") and hits Enter, execute it directly!
          if (
            e.key === 'Enter' &&
            chosen.kind === 'command' &&
            !chosen.command.takesArgs &&
            input.trim().toLowerCase() === chosen.command.cmd
          ) {
            e.preventDefault();
            void handleSend();
            return;
          }
          e.preventDefault();
          applyAutocompleteOption(chosen);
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
    if (!bindWsId) return;
    if (!activeSession) {
      setDraftWorkspace(bindWsId);
      setShowBindModal(false);
      return;
    }
    await upgradeSessionToTask(activeSession.id, bindWsId);
    setShowBindModal(false);
  };

  const isDraft = !activeSession;
  const effectiveIncognito = activeSession ? activeSession.incognito : draftIncognito;
  const isRunning = activeSession?.status === 'running';
  const isWaitingApproval =
    activeSession?.status === 'waiting_approval' || sessionPendingApprovals.length > 0;
  const isEmptyConversation =
    isDraft ||
    (timelineItems.length === 0 &&
      !streamRunId &&
      sessionPendingApprovals.length === 0 &&
      (commandNoticesBySession[activeSession.id]?.length ?? 0) === 0);

  const defaultMaxCtx = config?.runtime?.default_max_context_tokens || 128000;
  const ctxUsed = activeStats?.context_used_tokens ?? 0;
  const ctxMax = activeStats?.context_max_tokens || defaultMaxCtx;
  const ctxRatio = ctxMax > 0 ? Math.min(1, ctxUsed / ctxMax) : 0;
  const ctxPct = Math.round(ctxRatio * 100);
  const ctxColor =
    ctxRatio >= 0.9
      ? 'owl-text-danger'
      : ctxRatio >= (config?.runtime?.context_compact_ratio ?? 0.75)
      ? 'owl-text-warning'
      : ctxUsed > 0
      ? 'owl-text-success'
      : 'text-ink-muted';

  if (activeSession?.session_kind === 'lan_group') {
    return (
      <main className="relative flex flex-1 min-w-0 flex-col bg-canvas">
        <LANRoomView session={activeSession} />
      </main>
    );
  }

  return (
    <main
      data-file-drop-target="true"
      onDragEnter={handleDragEnter}
      onDragOver={handleDragOver}
      onDragLeave={handleDragLeave}
      onDrop={handleDrop}
      className="relative flex flex-1 min-w-0 flex-col bg-canvas"
    >
      {/* Unified Drag-and-Drop Overlay (activated by both Wails native .file-drop-target-active and HTML5 dragover) */}
      <div
        data-drag-active={isDragOver ? 'true' : 'false'}
        className="owl-native-drop-overlay absolute inset-3 z-40 flex flex-col items-center justify-center gap-2 rounded-2xl border-2 border-dashed border-brand/65 bg-canvas/90 backdrop-blur-sm select-none"
      >
        <div className="flex h-12 w-12 items-center justify-center rounded-2xl border owl-tag-brand">
          <Upload className="h-6 w-6" />
        </div>
        <p className="text-sm font-medium text-ink">{t('chat.dropFilesTitle')}</p>
        <p className="text-xs text-ink-muted">{t('chat.dropFilesHint')}</p>
      </div>
      {/* Minimal Breadcrumb Header (Antigravity / Codex style) */}
      <header className="flex h-12 shrink-0 items-center justify-between gap-3 border-b border-hairline px-5 select-none">
        <div className="flex items-center gap-2 min-w-0 text-sm">
          {activeRemoteHost && (
            <>
              <div
                className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs font-medium shrink-0 ${
                  activeRemoteHost.status === 'live'
                    ? 'border-amber-500/35 bg-amber-500/12 text-amber-800 dark:text-amber-200'
                    : activeRemoteHost.status === 'refused'
                    ? 'border-rose-500/35 bg-rose-500/12 text-rose-700 dark:text-rose-300'
                    : 'border-amber-500/40 bg-amber-500/15 text-amber-800 dark:text-amber-200'
                }`}
                title={`${activeRemoteHost.name} (${activeRemoteHost.base_url})`}
              >
                <span
                  className={`h-1.5 w-1.5 rounded-full ${
                    activeRemoteHost.status === 'live'
                      ? 'bg-emerald-500'
                      : activeRemoteHost.status === 'refused'
                      ? 'bg-rose-500'
                      : 'bg-amber-500'
                  }`}
                />
                <Monitor className="h-3 w-3 shrink-0" />
                <span className="max-w-[120px] truncate">{activeRemoteHost.name}</span>
                <button
                  type="button"
                  onClick={() => void switchActiveHost(LOCAL_HOST_ID)}
                  title={t('hosts.backToLocal')}
                  className="ml-0.5 rounded px-1 py-0.2 text-[10px] opacity-80 hover:opacity-100 hover:bg-canvas/50 transition-colors"
                >
                  {t('hosts.backToLocal')}
                </button>
              </div>
              <span className="text-ink-muted">/</span>
            </>
          )}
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

          {activeSession && editingTitle ? (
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
                titleComposingRef.current = true;
              }}
              onCompositionEnd={() => {
                titleComposingRef.current = false;
                lastCompositionEndRef.current = Date.now();
              }}
              onKeyDown={(e) => {
                const native = e.nativeEvent as KeyboardEvent;
                if (
                  native.isComposing ||
                  native.keyCode === 229 ||
                  e.key === 'Process' ||
                  titleComposingRef.current ||
                  Date.now() - lastCompositionEndRef.current < 120
                ) {
                  return;
                }
                if (e.key === 'Enter') (e.target as HTMLInputElement).blur();
                else if (e.key === 'Escape') setEditingTitle(false);
              }}
              placeholder={t('chat.renamePlaceholder')}
              className="owl-input h-7 py-0.5 text-sm font-medium w-64"
              autoFocus
            />
          ) : activeSession ? (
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
          ) : (
            <span className="font-medium text-ink truncate">
              {t('sidebar.newConversation')}
            </span>
          )}
        </div>

        {/* Right Header Actions — unified compact pure-icon buttons with tight spacing (2.2) */}
        <div className="flex items-center gap-0.5 shrink-0">
          {activeSession && (
            <Button
              variant="ghost"
              size="icon"
              onClick={() => {
                setChatSearchOpen((prev) => !prev);
                window.setTimeout(() => chatSearchInputRef.current?.focus(), 10);
              }}
              title={t('chat.findInChatTooltip')}
              aria-label={t('chat.findInChatTooltip')}
              className={`h-7 w-7 ${
                chatSearchOpen ? 'bg-active text-ink' : 'text-ink-muted hover:text-ink'
              }`}
            >
              <Search className="h-4 w-4" />
            </Button>
          )}

          <Button
            variant="ghost"
            size="icon"
            onClick={() => {
              if (activeSession) {
                void toggleSessionIncognito(activeSession.id, !activeSession.incognito);
              } else {
                setDraftIncognito(!draftIncognito);
              }
            }}
            title={t('chat.incognitoTooltip')}
            aria-label={t('chat.incognito')}
            className={`h-7 w-7 ${
              effectiveIncognito
                ? 'border border-hairline-strong bg-active text-ink'
                : 'text-ink-muted hover:text-ink'
            }`}
          >
            <EyeOff className="h-4 w-4" />
          </Button>

          <Button
            variant="ghost"
            size="icon"
            onClick={() => setRightPanelTab('terminal')}
            title={t('details.tabTerminal')}
            aria-label={t('details.tabTerminal')}
            className="h-7 w-7 text-ink-muted hover:text-ink"
          >
            <Terminal className="h-4 w-4" />
          </Button>

          {activeSession && (
            <>
              <Button
                variant="ghost"
                size="icon"
                onClick={() => openPromptInspector()}
                title={t('chat.promptInspector')}
                aria-label={t('chat.promptInspector')}
                className="h-7 w-7 text-ink-muted hover:text-ink"
              >
                <FileCode2 className="h-4 w-4" />
              </Button>

              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button
                    variant="ghost"
                    size="icon"
                    title={t('chat.exportConversation')}
                    aria-label={t('chat.exportConversation')}
                    className="h-7 w-7 text-ink-muted hover:text-ink"
                  >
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
                className="flex items-center gap-0.5"
              />
            </>
          )}

          <Button
            variant="ghost"
            size="icon"
            onClick={() => setRightPanelOpen(!rightPanelOpen)}
            title={t('chat.toggleDetailsPanel')}
            aria-label={t('chat.toggleDetailsPanel')}
            className={`h-7 w-7 ${
              rightPanelOpen ? 'bg-active text-ink' : 'text-ink-muted hover:text-ink'
            }`}
          >
            {rightPanelOpen ? (
              <PanelRightClose className="h-4 w-4" />
            ) : (
              <PanelRightOpen className="h-4 w-4" />
            )}
          </Button>
        </div>
      </header>

      {/* Remote Host Disconnected / Auth Refused Banner (strict host boundary: never falls back to local) */}
      {activeRemoteHost && activeRemoteHost.status !== 'live' && (
        <div
          className={`flex items-center justify-between gap-3 border-b px-5 py-2 text-xs select-none ${
            activeRemoteHost.status === 'refused'
              ? 'border-rose-500/30 bg-rose-500/10 text-rose-700 dark:text-rose-300'
              : 'border-amber-500/35 bg-amber-500/12 text-amber-800 dark:text-amber-200'
          }`}
        >
          <div className="flex items-center gap-2 min-w-0">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
            <span className="truncate">
              {activeRemoteHost.status === 'refused'
                ? t('hosts.remoteBannerRefused', { name: activeRemoteHost.name })
                : t('hosts.remoteBannerUnverifiable', { name: activeRemoteHost.name })}
            </span>
          </div>
          <div className="flex items-center gap-1.5 shrink-0">
            {activeRemoteHost.status === 'refused' ? (
              <button
                type="button"
                onClick={() => openSettingsTab('remote_hosts')}
                className="rounded border border-current/30 px-2 py-0.5 text-[11px] hover:bg-canvas/40 transition-colors"
              >
                {t('hosts.sidebarOpenSettings')}
              </button>
            ) : (
              <button
                type="button"
                onClick={() => void probeRemoteHost(activeRemoteHost.id)}
                className="inline-flex items-center gap-1 rounded border border-current/30 px-2 py-0.5 text-[11px] hover:bg-canvas/40 transition-colors"
              >
                <RefreshCw className="h-3 w-3" />
                <span>{t('hosts.sidebarReconnect')}</span>
              </button>
            )}
            <button
              type="button"
              onClick={() => void switchActiveHost(LOCAL_HOST_ID)}
              className="rounded border border-current/30 px-2 py-0.5 text-[11px] hover:bg-canvas/40 transition-colors"
            >
              {t('hosts.backToLocal')}
            </button>
          </div>
        </div>
      )}

      {/* Subtle Incognito Banner */}
      {effectiveIncognito && (
        <div className="flex items-center justify-between border-b border-hairline bg-elevated/60 px-5 py-2 text-xs text-ink-secondary select-none">
          <div className="flex items-center gap-2">
            <EyeOff className="h-3.5 w-3.5 shrink-0 text-ink" />
            <span>{t('chat.incognitoTooltip')}</span>
          </div>
          <button
            type="button"
            onClick={() => {
              if (activeSession) {
                void toggleSessionIncognito(activeSession.id, false);
              } else {
                setDraftIncognito(false);
              }
            }}
            className="text-ink underline underline-offset-2 hover:opacity-80 shrink-0 ml-3"
          >
            {t('common.close')}
          </button>
        </div>
      )}

      {/* Full-Height Scroll Canvas with Floating Composer Overlay */}
      <div
        ref={conversationViewportRef}
        className="relative flex-1 min-h-0 overflow-hidden"
      >
        {/* In-Conversation Search Bar (Cmd/Ctrl + F) */}
        {chatSearchOpen && (
          <div className="absolute right-10 top-3 z-30 flex items-center gap-1.5 rounded-xl border border-hairline-strong bg-elevated px-2.5 py-1.5 shadow-xl select-none">
            <Search className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
            <input
              ref={chatSearchInputRef}
              type="text"
              value={chatSearchQuery}
              onChange={(e) => setChatSearchQuery(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault();
                  navigateSearchMatch(e.shiftKey ? -1 : 1);
                } else if (e.key === 'Escape') {
                  e.preventDefault();
                  setChatSearchOpen(false);
                  setChatSearchQuery('');
                }
              }}
              placeholder={t('chat.findInChatPlaceholder')}
              className="w-44 sm:w-56 bg-transparent text-xs text-ink placeholder:text-ink-muted focus:outline-none"
            />
            <span className="font-mono text-[11px] text-ink-muted tabular-nums min-w-[3.2rem] text-center">
              {effectiveSearchQuery
                ? matchedItemIds.length > 0
                  ? `${Math.min(chatSearchMatchIdx + 1, matchedItemIds.length)}/${matchedItemIds.length}`
                  : '0/0'
                : ''}
            </span>
            <button
              type="button"
              disabled={matchedItemIds.length === 0}
              onClick={() => navigateSearchMatch(-1)}
              title={t('chat.searchPrev')}
              className="rounded-md p-1 text-ink-muted hover:bg-hover hover:text-ink disabled:opacity-30"
            >
              <ChevronUp className="h-3.5 w-3.5" />
            </button>
            <button
              type="button"
              disabled={matchedItemIds.length === 0}
              onClick={() => navigateSearchMatch(1)}
              title={t('chat.searchNext')}
              className="rounded-md p-1 text-ink-muted hover:bg-hover hover:text-ink disabled:opacity-30"
            >
              <ChevronDown className="h-3.5 w-3.5" />
            </button>
            <button
              type="button"
              onClick={() => {
                setChatSearchOpen(false);
                setChatSearchQuery('');
              }}
              title={t('common.close')}
              className="rounded-md p-1 text-ink-muted hover:bg-hover hover:text-ink"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        )}

        <ContextMenu>
          <ContextMenuTrigger asChild>
            <div
              ref={scrollRef}
              onScroll={handleScroll}
              onContextMenu={() => {
                const selected = window.getSelection()?.toString().trim() ?? '';
                setContextSelectedText(selected);
              }}
              className="h-full w-full overflow-y-scroll px-8 sm:px-10 pt-5"
            >
          <div
            style={{ paddingBottom: `${composerHeight + 28}px` }}
            className={`mx-auto w-full max-w-[820px] owl-chat-column ${
              isEmptyConversation
                ? 'min-h-full flex flex-col justify-center'
                : 'space-y-3.5'
            }`}
          >
            {isEmptyConversation && (
              <div className="flex flex-col items-center justify-center py-10 text-center select-none owl-view-enter">
                <div className="relative mb-5">
                  <div className="pointer-events-none absolute -inset-3 rounded-3xl bg-ink/[0.04] blur-xl dark:bg-white/[0.07]" />
                  <div className="relative flex h-14 w-14 items-center justify-center overflow-hidden rounded-2xl bg-elevated shadow-md ring-1 ring-black/10 dark:ring-white/15">
                    <img
                      src="/owl-icon.png"
                      alt={appInfo?.app_name ?? 'Owl'}
                      draggable={false}
                      className="h-full w-full object-cover"
                    />
                  </div>
                </div>
                <h1 className="text-xl sm:text-2xl font-semibold tracking-tight text-ink">
                  {t('chat.welcomeHeading')}
                </h1>
                <p className="mt-2.5 max-w-lg text-xs sm:text-sm text-ink-muted leading-relaxed">
                  {activeWorkspace
                    ? t('chat.welcomeProjectHint', { name: activeWorkspace.name })
                    : t('chat.welcomeSubtitle')}
                </p>
              </div>
            )}

            {(() => {
              const renderTimelineItem = (item: TimelineItem) => {
                const isHighlightedCard =
                  item.id === activeSearchMatchId || item.id === focusedEventId;
                const highlightRing = isHighlightedCard
                  ? 'rounded-xl ring-1 ring-amber-400/70 bg-amber-500/[0.04] transition-all'
                  : '';

                if (item.kind === 'assistant') {
                const { payload: p, turnTelemetry } = item;
                const cachePct =
                  turnTelemetry && turnTelemetry.promptTokens > 0 && turnTelemetry.cachedPromptTokens > 0
                    ? formatPercent(turnTelemetry.cachedPromptTokens / turnTelemetry.promptTokens)
                    : null;

                return (
                  <div
                    key={item.id}
                    data-event-id={item.id}
                    className={`space-y-2 ${highlightRing ? `${highlightRing} p-2 -mx-2` : ''}`}
                  >
                    <div>
                      {p.reasoning && <AIReasoning text={p.reasoning} />}
                      {p.content && (
                        <MarkdownRenderer
                          content={p.content}
                          highlightQuery={effectiveSearchQuery}
                        />
                      )}
                    </div>

                    {/* Action Bar (Copy + Fork) + Aggregated Consumption Footer — shown strictly ONCE at the end of a turn */}
                    {turnTelemetry && (
                      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 pt-1 text-xs text-ink-muted select-none">
                        <div className="inline-flex items-center gap-1">
                          {(turnTelemetry.copyText || p.content) && (
                            <button
                              type="button"
                              onClick={() => {
                                const textToCopy = turnTelemetry.copyText || p.content || '';
                                void navigator.clipboard?.writeText(textToCopy).then(() => {
                                  setCopiedMsgId(item.id);
                                  window.setTimeout(() => {
                                    setCopiedMsgId((cur) => (cur === item.id ? null : cur));
                                  }, 1600);
                                });
                              }}
                              title={t('common.copy')}
                              className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-xs text-ink-muted hover:bg-hover hover:text-ink transition-colors"
                            >
                              {copiedMsgId === item.id ? (
                                <>
                                  <Check className="h-3.5 w-3.5 owl-text-success" />
                                  <span className="owl-text-success">{t('common.copied')}</span>
                                </>
                              ) : (
                                <>
                                  <Copy className="h-3.5 w-3.5" />
                                  <span>{t('common.copy')}</span>
                                </>
                              )}
                            </button>
                          )}
                          <button
                            type="button"
                            disabled={forkingMsgId === item.id}
                            onClick={async () => {
                              if (!activeSession) return;
                              setForkingMsgId(item.id);
                              try {
                                await forkSession(activeSession.id, item.event.id);
                              } finally {
                                setForkingMsgId((cur) => (cur === item.id ? null : cur));
                              }
                            }}
                            title={t('chat.forkFromHereTooltip')}
                            className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-xs text-ink-muted hover:bg-hover hover:text-ink disabled:opacity-40 transition-colors"
                          >
                            <GitFork className="h-3.5 w-3.5" />
                            <span>{t('chat.forkBtn')}</span>
                          </button>
                        </div>

                        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 font-mono flex-1 min-w-0">
                          <span className="text-hairline-strong">·</span>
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
                            <span className="owl-text-success">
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
                      </div>
                    )}
                  </div>
                );
              }

              if (item.kind === 'tool') {
                return (
                  <div key={item.id} data-event-id={item.id} className={highlightRing}>
                    <AITool
                      call={item.call}
                      result={item.result}
                      timestamp={item.resultEvent?.created_at ?? item.callEvent.created_at}
                      onOpenJobs={(jobId) =>
                        jobId && activeSession
                          ? openJobDetails(jobId, activeSession.id)
                          : setRightPanelTab('jobs')
                      }
                    />
                  </div>
                );
              }

              if (item.kind === 'subagent') {
                return (
                  <div key={item.id} data-event-id={item.id} className={highlightRing}>
                    <AISubagentTrace
                      spawned={item.spawned}
                      completed={item.completed}
                      timestamp={item.spawnEvent.created_at}
                      onOpenJobs={(jobId) =>
                        jobId && activeSession
                          ? openJobDetails(jobId, activeSession.id)
                          : setRightPanelTab('jobs')
                      }
                    />
                  </div>
                );
              }

              const ev = item.event;
              switch (ev.event_type) {
                case 'user_message': {
                  const p = parseJsonSafe<UserMessagePayload>(ev.payload);
                  const parsedMsg = parseUserMessageContent(p?.content ?? '');
                  const hasRefs =
                    parsedMsg.skills.length > 0 || parsedMsg.attachments.length > 0;
                  const popoverOpen = recallPopoverEventId === ev.id;
                  const isRecalling = recallingEventId === ev.id;
                  const isExpandedMsg = Boolean(expandedUserMsgIds[ev.id]);
                  const isOverflowMsg = Boolean(overflowUserMsgIds[ev.id]);
                  return (
                    <div
                      key={ev.id}
                      data-event-id={ev.id}
                      data-user-event-id={ev.id}
                      className="group flex flex-col items-end gap-1"
                    >
                      <div
                        className={`max-w-[85%] rounded-2xl border border-hairline bg-elevated px-3.5 py-2.5 text-[0.96rem] leading-relaxed text-ink select-text cursor-text space-y-1.5 ${
                          isHighlightedCard ? 'ring-1 ring-amber-400/80' : ''
                        }`}
                      >
                        {hasRefs && (() => {
                          const imageAtts = parsedMsg.attachments.filter(
                            (a) => !a.isDir && (a.isImage || isImageFilePath(a.path))
                          );
                          const otherAtts = parsedMsg.attachments.filter(
                            (a) => a.isDir || !(a.isImage || isImageFilePath(a.path))
                          );
                          return (
                            <div className="space-y-2 select-none">
                              {imageAtts.length > 0 && (
                                <div className="flex flex-wrap gap-2">
                                  {imageAtts.map((img) => {
                                    const imgUrl = owlApi.attachmentFileUrl(img.path, {
                                      sessionId: activeSession?.id,
                                      workspaceId: activeSession?.workspace_id,
                                    });
                                    const label = basename(img.path) || img.path;
                                    return (
                                      <button
                                        key={`img:${img.path}`}
                                        type="button"
                                        title={label}
                                        onClick={() =>
                                          setLightboxImage({
                                            url: imgUrl,
                                            name: label,
                                            path: img.path,
                                          })
                                        }
                                        className="group relative overflow-hidden rounded-xl border border-hairline bg-panel hover:border-hairline-strong transition-colors"
                                      >
                                        <img
                                          src={imgUrl}
                                          alt={label}
                                          loading="lazy"
                                          className="max-h-40 max-w-[220px] object-cover block"
                                        />
                                      </button>
                                    );
                                  })}
                                </div>
                              )}
                              {(parsedMsg.skills.length > 0 || otherAtts.length > 0) && (
                                <div className="flex flex-wrap items-center gap-1.5">
                                  {parsedMsg.skills.map((sk) => (
                                    <span
                                      key={`sk:${sk.key}`}
                                      title={`/${sk.key}`}
                                      className="inline-flex items-center gap-1 rounded-md border border-teal-500/30 bg-teal-500/10 px-2 py-0.5 text-xs font-medium text-teal-600 dark:text-teal-300"
                                    >
                                      <Sparkles className="h-3 w-3 shrink-0" />
                                      <span className="truncate max-w-[180px]">{sk.name}</span>
                                    </span>
                                  ))}
                                  {otherAtts.map((att) =>
                                    att.isDir ? (
                                      <span
                                        key={`dir:${att.path}`}
                                        title={att.path}
                                        className="inline-flex items-center gap-1.5 rounded-md border border-hairline bg-panel px-2 py-0.5 text-xs text-ink-secondary max-w-[240px]"
                                      >
                                        <Folder className="h-3.5 w-3.5 shrink-0 text-amber-500/80" />
                                        <span className="truncate font-mono">
                                          {basename(att.path) || att.path}
                                        </span>
                                      </span>
                                    ) : (
                                      <button
                                        key={`file:${att.path}`}
                                        type="button"
                                        title={att.path}
                                        onClick={() =>
                                          openFilePreview({
                                            path: att.path,
                                            sessionId: activeSession?.id,
                                            workspaceId: activeSession?.workspace_id,
                                          })
                                        }
                                        className="inline-flex items-center gap-1.5 rounded-md border border-hairline bg-panel px-2 py-0.5 text-xs text-ink hover:border-hairline-strong hover:bg-hover transition-colors max-w-[240px]"
                                      >
                                        <FileTypeIcon
                                          filename={basename(att.path) || att.path}
                                          className="h-3.5 w-3.5 shrink-0"
                                        />
                                        <span className="truncate font-mono">
                                          {basename(att.path) || att.path}
                                        </span>
                                      </button>
                                    )
                                  )}
                                </div>
                              )}
                            </div>
                          );
                        })()}
                        {parsedMsg.text && (
                          <CollapsibleUserMessageText
                            text={parsedMsg.text}
                            highlightQuery={effectiveSearchQuery}
                            expanded={isExpandedMsg}
                            onToggleExpand={() =>
                              setExpandedUserMsgIds((prev) => ({
                                ...prev,
                                [ev.id]: !prev[ev.id],
                              }))
                            }
                            onOverflowChange={(overflowing) =>
                              setOverflowUserMsgIds((prev) =>
                                prev[ev.id] === overflowing
                                  ? prev
                                  : { ...prev, [ev.id]: overflowing }
                              )
                            }
                            expandLabel={t('chat.expandMessage')}
                          />
                        )}
                      </div>

                      {/* Bottom-right action strip beneath the user bubble: Collapse/Expand (when long) + Recall */}
                      <div
                        className={`flex items-center justify-end gap-1 px-1 select-none transition-opacity duration-150 ${
                          popoverOpen || (isOverflowMsg && isExpandedMsg)
                            ? 'opacity-100'
                            : 'opacity-0 group-hover:opacity-100 focus-within:opacity-100'
                        }`}
                      >
                        {isOverflowMsg && (
                          <button
                            type="button"
                            onClick={() =>
                              setExpandedUserMsgIds((prev) => ({
                                ...prev,
                                [ev.id]: !prev[ev.id],
                              }))
                            }
                            className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[11px] text-ink-muted hover:bg-hover hover:text-ink transition-colors"
                          >
                            {isExpandedMsg ? (
                              <>
                                <ChevronUp className="h-3 w-3" />
                                <span>{t('chat.collapseMessage')}</span>
                              </>
                            ) : (
                              <>
                                <ChevronDown className="h-3 w-3" />
                                <span>{t('chat.expandMessage')}</span>
                              </>
                            )}
                          </button>
                        )}

                        <Popover
                          open={popoverOpen}
                          onOpenChange={(open) => setRecallPopoverEventId(open ? ev.id : null)}
                        >
                          <PopoverTrigger asChild>
                            <button
                              type="button"
                              title={t('chat.recallBtn')}
                              aria-label={t('chat.recallBtn')}
                              className={`inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[11px] transition-colors ${
                                popoverOpen
                                  ? 'bg-hover text-ink'
                                  : 'text-ink-muted hover:bg-hover hover:text-ink'
                              }`}
                            >
                              <Undo2 className="h-3 w-3" />
                              <span>{t('chat.recallBtn')}</span>
                            </button>
                          </PopoverTrigger>
                          <PopoverContent
                            align="end"
                            side="top"
                            className="w-64 p-3 space-y-2.5 select-none"
                          >
                            <div className="flex items-center gap-1.5 text-xs font-semibold text-ink">
                              <Undo2 className="h-3.5 w-3.5 text-amber-400 shrink-0" />
                              <span>{t('chat.recallConfirmTitle')}</span>
                            </div>
                            <p className="text-[11px] leading-relaxed text-ink-secondary">
                              {t('chat.recallConfirmDesc')}
                            </p>
                            <div className="flex items-center justify-end gap-1.5 pt-0.5">
                              <Button
                                type="button"
                                variant="ghost"
                                size="sm"
                                onClick={() => setRecallPopoverEventId(null)}
                                className="h-7 px-2.5 text-xs"
                              >
                                {t('common.cancel')}
                              </Button>
                              <Button
                                type="button"
                                variant="destructive"
                                size="sm"
                                disabled={isRecalling}
                                onClick={() => void handleConfirmRecall(ev.id)}
                                className="h-7 px-2.5 text-xs"
                              >
                                {isRecalling ? t('common.loading') : t('chat.recallConfirmAction')}
                              </Button>
                            </div>
                          </PopoverContent>
                        </Popover>
                      </div>
                    </div>
                  );
                }

                case 'approval_requested': {
                  const p = parseJsonSafe<ApprovalEventPayload>(ev.payload);
                  if (!p) return null;
                  // Pending approvals are displayed exclusively in the bottom-right popup stack & notification center.
                  const resolved = resolvedApprovalMap.get(p.approval_id);
                  const effectiveStatus = resolved?.status ?? p.status;
                  if (
                    effectiveStatus === 'pending' ||
                    sessionPendingApprovals.some((a) => a.id === p.approval_id)
                  ) {
                    return null;
                  }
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
                    status: effectiveStatus,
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
                          onClick={() =>
                            p.job_id && activeSession
                              ? openJobDetails(p.job_id, activeSession.id)
                              : setRightPanelTab('jobs')
                          }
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

                case 'context_compacted': {
                  const p = parseJsonSafe<ContextCompactedPayload>(ev.payload);
                  if (!p) return null;
                  const isOpen = Boolean(expandedCompactIds[ev.id]);
                  return (
                    <div
                      key={ev.id}
                      data-event-id={ev.id}
                      className="rounded-xl border border-teal-500/30 bg-teal-500/5 px-3.5 py-2.5 text-xs space-y-2"
                    >
                      <button
                        type="button"
                        onClick={() =>
                          setExpandedCompactIds((prev) => ({ ...prev, [ev.id]: !isOpen }))
                        }
                        className="flex w-full items-center justify-between gap-2 text-left select-none"
                      >
                        <div className="flex items-center gap-2 min-w-0">
                          <Minimize2 className="h-3.5 w-3.5 shrink-0 text-teal-500" />
                          <span className="font-medium text-ink">
                            {t('chat.contextCompactedTitle')}
                          </span>
                          <span className="font-mono text-[11px] text-ink-muted truncate">
                            {formatTokenCount(p.estimated_before_tokens)} →{' '}
                            {formatTokenCount(p.estimated_after_tokens)}
                          </span>
                        </div>
                        <span className="inline-flex items-center gap-1 text-[11px] text-ink-muted shrink-0">
                          {isOpen ? (
                            <ChevronDown className="h-3.5 w-3.5" />
                          ) : (
                            <ChevronRight className="h-3.5 w-3.5" />
                          )}
                        </span>
                      </button>
                      {isOpen && p.summary && (
                        <div className="rounded-lg border border-hairline bg-panel/80 p-2.5 text-xs text-ink-secondary whitespace-pre-wrap select-text cursor-text leading-relaxed">
                          {p.summary}
                        </div>
                      )}
                    </div>
                  );
                }

                case 'system_notice': {
                  const cp = parseJsonSafe<ContextCompactedPayload & { kind?: string }>(ev.payload);
                  if (cp?.kind === 'context_compacted' && cp.summary) {
                    const isOpen = Boolean(expandedCompactIds[ev.id]);
                    return (
                      <div
                        key={ev.id}
                        data-event-id={ev.id}
                        className="rounded-xl border border-teal-500/30 bg-teal-500/5 px-3.5 py-2.5 text-xs space-y-2"
                      >
                        <button
                          type="button"
                          onClick={() =>
                            setExpandedCompactIds((prev) => ({ ...prev, [ev.id]: !isOpen }))
                          }
                          className="flex w-full items-center justify-between gap-2 text-left select-none"
                        >
                          <div className="flex items-center gap-2 min-w-0">
                            <Minimize2 className="h-3.5 w-3.5 shrink-0 text-teal-500" />
                            <span className="font-medium text-ink">
                              {t('chat.contextCompactedTitle')}
                            </span>
                            <span className="font-mono text-[11px] text-ink-muted truncate">
                              {formatTokenCount(cp.estimated_before_tokens)} →{' '}
                              {formatTokenCount(cp.estimated_after_tokens)}
                            </span>
                          </div>
                          <span className="inline-flex items-center gap-1 text-[11px] text-ink-muted shrink-0">
                            {isOpen ? (
                              <ChevronDown className="h-3.5 w-3.5" />
                            ) : (
                              <ChevronRight className="h-3.5 w-3.5" />
                            )}
                          </span>
                        </button>
                        {isOpen && (
                          <div className="rounded-lg border border-hairline bg-panel/80 p-2.5 text-xs text-ink-secondary whitespace-pre-wrap select-text cursor-text leading-relaxed">
                            {cp.summary}
                          </div>
                        )}
                      </div>
                    );
                  }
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
              };

              return renderBlocks.map((block) => {
                if (block.kind === 'single') {
                  return renderTimelineItem(block.item);
                }

                const hasSearchOrFocusInside = block.items.some(
                  (it) =>
                    matchedItemIdSet.has(it.id) ||
                    it.id === focusedEventId ||
                    it.id === activeSearchMatchId
                );
                const isExpanded =
                  block.isActive ||
                  hasSearchOrFocusInside ||
                  Boolean(expandedProcessIds[block.id]);

                const parts: string[] = [];
                if (block.summary.toolCount > 0) {
                  parts.push(t('chat.turnProcessTools', { count: block.summary.toolCount }));
                }
                if (block.summary.subagentCount > 0) {
                  parts.push(
                    t('chat.turnProcessSubagents', { count: block.summary.subagentCount })
                  );
                }
                if (block.summary.intermediateCount > 0) {
                  parts.push(
                    t('chat.turnProcessSteps', { count: block.summary.intermediateCount })
                  );
                }

                return (
                  <div key={block.id} className="space-y-2">
                    <button
                      type="button"
                      onClick={() =>
                        setExpandedProcessIds((prev) => ({
                          ...prev,
                          [block.id]: !isExpanded,
                        }))
                      }
                      className="group inline-flex max-w-full items-center gap-2 rounded-xl border border-hairline bg-panel/55 px-3 py-1.5 text-xs text-ink-secondary hover:border-hairline-strong hover:bg-hover/80 hover:text-ink transition-colors select-none"
                    >
                      {isExpanded ? (
                        <ChevronDown className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
                      ) : (
                        <ChevronRight className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
                      )}
                      <Layers className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
                      <span className="font-medium text-ink">{t('chat.turnProcessLabel')}</span>
                      {parts.length > 0 && (
                        <span className="text-ink-muted truncate">· {parts.join(' · ')}</span>
                      )}
                      {block.summary.hasError && (
                        <span
                          className="h-1.5 w-1.5 rounded-full bg-rose-400 shrink-0"
                          title={t('common.error')}
                        />
                      )}
                    </button>

                    {isExpanded && (
                      <div className="owl-collapse-enter ml-2 border-l border-hairline pl-3.5 space-y-2">
                        {block.items.map((subItem) => renderTimelineItem(subItem))}
                      </div>
                    )}
                  </div>
                );
              });
            })()}

            {/* Local Slash Command Outputs (/help, /status, /sessions, etc.) */}
            {activeSession &&
              (commandNoticesBySession[activeSession.id] ?? []).map((notice) => (
                <div
                  key={notice.id}
                  className="rounded-xl border border-hairline bg-panel/75 p-3 space-y-2"
                >
                  <div className="flex items-center justify-between gap-2 text-xs">
                    <div className="flex items-center gap-1.5 font-mono text-ink-secondary">
                      <Terminal className="h-3.5 w-3.5 text-ink-muted" />
                      <span className="font-medium text-ink">{notice.command}</span>
                      <span className="text-ink-muted">· {formatTime(notice.timestamp)}</span>
                    </div>
                    <div className="flex items-center gap-1">
                      <button
                        type="button"
                        onClick={() => void navigator.clipboard?.writeText(notice.reply)}
                        title={t('common.copy')}
                        className="rounded p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors"
                      >
                        <Copy className="h-3 w-3" />
                      </button>
                      <button
                        type="button"
                        onClick={() => dismissCommandNotice(activeSession.id, notice.id)}
                        title={t('common.close')}
                        className="rounded p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors"
                      >
                        <X className="h-3 w-3" />
                      </button>
                    </div>
                  </div>
                  <pre className="owl-code-surface rounded-lg border border-zinc-800/90 bg-[#14161a] p-3 font-mono text-xs leading-relaxed text-zinc-200 overflow-x-auto whitespace-pre-wrap select-text cursor-text">
                    {notice.reply}
                  </pre>
                </div>
              ))}

            {/* Isolated Live Streaming Assistant Reply + Live Speed Telemetry */}
            {activeSession && (
              <LiveStreamingReply
                sessionId={activeSession.id}
                onContentUpdate={scheduleStickToBottom}
              />
            )}

            {/* Context Compaction Loading Banner (locks new messages until complete) */}
            {isCompacting && (
              <div className="owl-collapse-enter flex items-center gap-2.5 rounded-xl border px-3.5 py-2.5 text-xs owl-tag-brand select-none">
                <Loader2 className="h-4 w-4 shrink-0 animate-spin" />
                <span className="font-medium">{t('chat.compactingNotice')}</span>
              </div>
            )}
          </div>
            </div>
          </ContextMenuTrigger>
          <ContextMenuContent className="min-w-[12.5rem]">
            <ContextMenuItem
              onSelect={() => {
                openQuickAsk(contextSelectedText);
              }}
            >
              <MessageCircleQuestion className="h-4 w-4 text-teal-600 dark:text-teal-400 shrink-0" />
              <span>
                {contextSelectedText
                  ? t('chat.quickAskContextMenuSelected')
                  : t('chat.quickAskContextMenu')}
              </span>
            </ContextMenuItem>
            {contextSelectedText && (
              <>
                <ContextMenuSeparator />
                <ContextMenuItem
                  onSelect={() => {
                    void navigator.clipboard.writeText(contextSelectedText).catch(() => {});
                  }}
                >
                  <Copy className="h-4 w-4 text-ink-muted shrink-0" />
                  <span>{t('common.copy')}</span>
                </ContextMenuItem>
              </>
            )}
          </ContextMenuContent>
        </ContextMenu>

        {/* Ephemeral Quick Ask ("随时问") Floating Side Dialog — uses dedicated QuickAsk/Light/Primary model */}
        <QuickAskPanel
          open={quickAskOpen}
          sessionId={activeSession?.id}
          quotedText={quickAskQuote}
          focusNonce={quickAskFocusNonce}
          containerRef={conversationViewportRef}
          onClearQuote={() => setQuickAskQuote('')}
          onClose={() => {
            setQuickAskOpen(false);
            setQuickAskQuote('');
          }}
        />

        {/* Centered User-Input Quick-Jump Navigation Rail */}
        <ChatNavRail
          markers={navMarkers}
          activeMarkerId={activeNavMarkerId}
          onJumpToMarker={(id) => jumpToEventId(id, true)}
          onScrollToTop={scrollToTop}
          onScrollToBottom={scrollToBottom}
        />

        {/* Floating Rounded Composer (aligned pixel-for-pixel with message column above; right-[6px] clears scrollbar) */}
        <div className="pointer-events-none absolute bottom-0 left-0 right-[6px] z-20 px-8 sm:px-10 pb-4 pt-8 bg-gradient-to-t from-canvas via-canvas/90 to-transparent">
          <div ref={composerShellRef} className="pointer-events-auto relative mx-auto w-full max-w-[820px]">
            {/* Floating Scroll-to-Bottom Button hovering cleanly above the floating composer (flex centered, no -translate-x-1/2 subpixel shift) */}
            {showScrollBottom && (
              <div className="pointer-events-none absolute bottom-full inset-x-0 mb-2.5 z-10 flex justify-center">
                <button
                  type="button"
                  onClick={scrollToBottom}
                  title={t('chat.scrollToBottom')}
                  aria-label={t('chat.scrollToBottom')}
                  className="pointer-events-auto inline-flex items-center gap-1.5 rounded-full border border-hairline-strong bg-elevated px-3 py-1.5 text-xs font-medium text-ink shadow-lg hover:bg-hover transition-colors select-none"
                >
                  <ArrowDown className="h-3.5 w-3.5" />
                  <span>{t('chat.scrollToBottom')}</span>
                </button>
              </div>
            )}
          {/* Unified `/` (Skills + Slash Commands) & `@` (Workspace/Local Files) Autocomplete Popover */}
          {activeTrigger && (autocompleteOptions.length > 0 || loadingAtFiles) && (
            <div
              ref={autocompleteMenuRef}
              className="absolute bottom-full left-0 right-0 mb-2 z-20 max-h-72 overflow-y-auto rounded-xl border border-hairline-strong bg-panel p-1.5 shadow-2xl space-y-1"
            >
              {activeTrigger.kind === 'slash' ? (
                <>
                  {autocompleteOptions.map((opt, idx) => {
                    const prevKind = idx > 0 ? autocompleteOptions[idx - 1].kind : null;
                    const isFirstAcp = opt.kind === 'acp_command' && prevKind !== 'acp_command';
                    const isFirstSkill = opt.kind === 'skill' && prevKind !== 'skill';
                    const isFirstCmd = opt.kind === 'command' && prevKind !== 'command';
                    return (
                      <React.Fragment key={opt.id}>
                        {isFirstAcp && (
                          <div className="px-2.5 pt-1 pb-0.5 text-[10px] font-medium uppercase tracking-wider text-amber-600 dark:text-amber-400">
                            {t('chat.slashGroupAcpCommands', {
                              runtime: activeACPRuntime?.name || 'ACP',
                            })}
                          </div>
                        )}
                        {isFirstSkill && (
                          <div
                            className={`px-2.5 pb-0.5 text-[10px] font-medium uppercase tracking-wider text-ink-muted ${
                              idx > 0 ? 'pt-1.5 border-t border-hairline/60 mt-1' : 'pt-1'
                            }`}
                          >
                            {t('chat.slashGroupSkills')}
                          </div>
                        )}
                        {isFirstCmd && (
                          <div
                            className={`px-2.5 pb-0.5 text-[10px] font-medium uppercase tracking-wider text-ink-muted ${
                              idx > 0 ? 'pt-1.5 border-t border-hairline/60 mt-1' : 'pt-1'
                            }`}
                          >
                            {t('chat.slashGroupCommands')}
                          </div>
                        )}
                        {opt.kind === 'acp_command' ? (
                          <button
                            type="button"
                            data-autocomplete-idx={idx}
                            onMouseEnter={() => setAutocompleteIdx(idx)}
                            onMouseDown={(e) => {
                              e.preventDefault();
                              applyAutocompleteOption(opt);
                            }}
                            className={`flex w-full items-center justify-between gap-3 rounded-lg px-2.5 py-2 text-left text-xs transition-colors ${
                              idx === autocompleteIdx
                                ? 'bg-active text-ink'
                                : 'text-ink-secondary hover:bg-hover'
                            }`}
                          >
                            <div className="flex items-center gap-2 min-w-0">
                              <Terminal className="h-3.5 w-3.5 shrink-0 text-amber-500" />
                              <span className="font-mono font-medium text-ink shrink-0">
                                /{opt.command.name}
                              </span>
                              {opt.command.input_hint && (
                                <span className="font-mono text-[11px] text-ink-faint truncate max-w-[140px]">
                                  {opt.command.input_hint}
                                </span>
                              )}
                              {opt.command.description && (
                                <span className="text-ink-secondary truncate">
                                  — {opt.command.description}
                                </span>
                              )}
                            </div>
                            <Badge variant="secondary" className="text-[10px] shrink-0">
                              {opt.runtimeLabel}
                            </Badge>
                          </button>
                        ) : opt.kind === 'skill' ? (
                          <button
                            type="button"
                            data-autocomplete-idx={idx}
                            onMouseEnter={() => setAutocompleteIdx(idx)}
                            onMouseDown={(e) => {
                              e.preventDefault();
                              applyAutocompleteOption(opt);
                            }}
                            className={`flex w-full items-center justify-between gap-3 rounded-lg px-2.5 py-2 text-left text-xs transition-colors ${
                              idx === autocompleteIdx
                                ? 'bg-active text-ink'
                                : 'text-ink-secondary hover:bg-hover'
                            }`}
                          >
                            <div className="flex items-center gap-2 min-w-0">
                              <Sparkles className="h-3.5 w-3.5 shrink-0 text-teal-500" />
                              <span className="font-mono font-medium text-ink shrink-0">
                                /{opt.skill.key}
                              </span>
                              <span className="text-ink-secondary truncate">
                                {opt.skill.name !== opt.skill.key ? opt.skill.name : ''}
                                {opt.skill.description ? ` — ${opt.skill.description}` : ''}
                              </span>
                            </div>
                            <Badge variant="secondary" className="text-[10px] shrink-0">
                              {opt.skill.scope === 'global'
                                ? t('common.global')
                                : t('common.project')}
                            </Badge>
                          </button>
                        ) : opt.kind === 'command' ? (
                          <button
                            type="button"
                            data-autocomplete-idx={idx}
                            onMouseEnter={() => setAutocompleteIdx(idx)}
                            onMouseDown={(e) => {
                              e.preventDefault();
                              applyAutocompleteOption(opt);
                            }}
                            className={`flex w-full items-center justify-between gap-3 rounded-lg px-2.5 py-2 text-left text-xs transition-colors ${
                              idx === autocompleteIdx
                                ? 'bg-active text-ink'
                                : 'text-ink-secondary hover:bg-hover'
                            }`}
                          >
                            <span className="font-mono font-medium text-ink shrink-0">
                              {opt.command.usage}
                            </span>
                            <span className="text-[11px] text-ink-muted truncate">
                              {t(opt.command.descKey)}
                            </span>
                          </button>
                        ) : null}
                      </React.Fragment>
                    );
                  })}
                </>
              ) : (
                <>
                  <div className="flex items-center justify-between px-2.5 pt-1 pb-0.5 text-[10px] font-medium uppercase tracking-wider text-ink-muted">
                    <span>
                      {activeWorkspace
                        ? t('chat.atGroupWorkspaceFiles', { name: activeWorkspace.name })
                        : t('chat.atGroupLocalFiles')}
                    </span>
                    {loadingAtFiles && <span className="font-normal">{t('common.loading')}</span>}
                  </div>
                  {autocompleteOptions.map((opt, idx) => {
                    const isFirstBrowse =
                      opt.kind === 'browse_files' &&
                      idx > 0 &&
                      autocompleteOptions[idx - 1].kind === 'file';
                    if (opt.kind === 'file') {
                      return (
                        <button
                          key={opt.id}
                          type="button"
                          data-autocomplete-idx={idx}
                          onMouseEnter={() => setAutocompleteIdx(idx)}
                          onMouseDown={(e) => {
                            e.preventDefault();
                            applyAutocompleteOption(opt);
                          }}
                          className={`flex w-full items-center justify-between gap-3 rounded-lg px-2.5 py-1.5 text-left text-xs transition-colors ${
                            idx === autocompleteIdx
                              ? 'bg-active text-ink'
                              : 'text-ink-secondary hover:bg-hover'
                          }`}
                        >
                          <div className="flex items-center gap-2 min-w-0">
                            {opt.entry.is_dir ? (
                              <Folder className="h-3.5 w-3.5 shrink-0 text-amber-500/80" />
                            ) : (
                              <FileTypeIcon
                                filename={opt.entry.name}
                                className="h-3.5 w-3.5 shrink-0"
                              />
                            )}
                            <span className="font-medium text-ink truncate shrink-0 max-w-[200px]">
                              {opt.entry.name}
                            </span>
                            <span className="font-mono text-[11px] text-ink-muted truncate">
                              {opt.entry.relative_path}
                            </span>
                          </div>
                        </button>
                      );
                    }
                    if (opt.kind === 'browse_files' || opt.kind === 'browse_folders') {
                      return (
                        <React.Fragment key={opt.id}>
                          {isFirstBrowse && <div className="border-t border-hairline/60 my-1" />}
                          <button
                            type="button"
                            data-autocomplete-idx={idx}
                            onMouseEnter={() => setAutocompleteIdx(idx)}
                            onMouseDown={(e) => {
                              e.preventDefault();
                              applyAutocompleteOption(opt);
                            }}
                            className={`flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs transition-colors ${
                              idx === autocompleteIdx
                                ? 'bg-active text-ink'
                                : 'text-ink-secondary hover:bg-hover'
                            }`}
                          >
                            {opt.kind === 'browse_files' ? (
                              <>
                                <FilePlus2 className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                                <span>{t('chat.atBrowseLocalFiles')}</span>
                              </>
                            ) : (
                              <>
                                <FolderPlus className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                                <span>{t('chat.atBrowseLocalFolders')}</span>
                              </>
                            )}
                          </button>
                        </React.Fragment>
                      );
                    }
                    return null;
                  })}
                </>
              )}
            </div>
          )}

          {/* Two-Layer Rounded Floating Composer Shell */}
          <div className="owl-composer-shell rounded-2xl border border-hairline-strong bg-panel/90 p-1.5 shadow-xl backdrop-blur-md">
            {/* Top Context Strip: Bound Project + Selected Skills + Attached Files/Folders */}
            <div className="flex flex-wrap items-center gap-1.5 px-2 pt-0.5 pb-1.5 text-xs select-none">
              {activeWorkspace ? (
                <>
                  <span className="inline-flex items-center rounded-md text-ink-secondary">
                    <button
                      type="button"
                      onClick={() => setRightPanelTab('workspace')}
                      title={activeWorkspace.paths?.map((p) => p.path).join('\n')}
                      className="inline-flex items-center gap-1.5 rounded-md px-2 py-0.5 hover:bg-hover hover:text-ink transition-colors"
                    >
                      <Folder className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                      <span className="font-medium truncate max-w-[180px]">
                        {activeWorkspace.name}
                      </span>
                    </button>
                    {isDraft && (
                      <button
                        type="button"
                        onClick={() => setDraftWorkspace(null)}
                        title={t('common.close')}
                        aria-label={t('common.close')}
                        className="rounded p-0.5 text-ink-muted hover:bg-hover hover:text-ink transition-colors"
                      >
                        <X className="h-3 w-3" />
                      </button>
                    )}
                  </span>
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

              {selectedSkills.map((sk) => (
                <span
                  key={`sel-sk:${sk.key}`}
                  title={`/${sk.key}`}
                  className="inline-flex items-center gap-1.5 rounded-md border border-teal-500/35 bg-teal-500/10 px-2 py-0.5 text-xs text-teal-600 dark:text-teal-300 max-w-[200px]"
                >
                  <Sparkles className="h-3 w-3 shrink-0" />
                  <span className="truncate font-medium">{sk.name}</span>
                  <button
                    type="button"
                    onClick={() =>
                      setSelectedSkills((prev) => prev.filter((item) => item.key !== sk.key))
                    }
                    className="text-teal-500/80 hover:text-rose-400 transition-colors shrink-0"
                    aria-label={t('common.delete')}
                  >
                    <X className="h-3 w-3" />
                  </button>
                </span>
              ))}

              {attachedPaths.map((item) => {
                const isImg = !item.isDir && (item.isImage || isImageFilePath(item.path));
                const label = basename(item.path) || item.path;
                if (isImg) {
                  const thumbUrl = owlApi.attachmentFileUrl(item.path, {
                    sessionId: activeSession?.id,
                    workspaceId: effectiveWorkspaceId,
                  });
                  return (
                    <span
                      key={item.path}
                      title={item.path}
                      className="group relative inline-flex items-center gap-1.5 rounded-lg border border-hairline bg-elevated pl-1 pr-1.5 py-0.5 text-xs text-ink max-w-[220px]"
                    >
                      <button
                        type="button"
                        onClick={() =>
                          setLightboxImage({ url: thumbUrl, name: label, path: item.path })
                        }
                        className="h-7 w-7 overflow-hidden rounded border border-hairline/70 shrink-0 bg-panel"
                      >
                        <img
                          src={thumbUrl}
                          alt={label}
                          className="h-full w-full object-cover block"
                        />
                      </button>
                      <span className="truncate font-mono text-[11px]">{label}</span>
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
                  );
                }
                return (
                  <span
                    key={item.path}
                    title={item.path}
                    className="inline-flex items-center gap-1.5 rounded-md border border-hairline bg-elevated px-2 py-0.5 text-xs text-ink max-w-[220px]"
                  >
                    {item.isDir ? (
                      <Folder className="h-3 w-3 text-amber-500/80 shrink-0" />
                    ) : (
                      <FileTypeIcon filename={label} className="h-3 w-3 shrink-0" />
                    )}
                    <span className="truncate font-mono">{label}</span>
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
                );
              })}

              {pendingDraftFiles.map((item) => {
                const label = item.file.name || 'pasted-file';
                if (item.isImage && item.previewUrl) {
                  return (
                    <span
                      key={item.id}
                      title={label}
                      className="group relative inline-flex items-center gap-1.5 rounded-lg border border-hairline bg-elevated pl-1 pr-1.5 py-0.5 text-xs text-ink max-w-[220px]"
                    >
                      <button
                        type="button"
                        onClick={() =>
                          setLightboxImage({
                            url: item.previewUrl!,
                            name: label,
                            path: label,
                          })
                        }
                        className="h-7 w-7 overflow-hidden rounded border border-hairline/70 shrink-0 bg-panel"
                      >
                        <img
                          src={item.previewUrl}
                          alt={label}
                          className="h-full w-full object-cover block"
                        />
                      </button>
                      <span className="truncate font-mono text-[11px]">{label}</span>
                      <button
                        type="button"
                        onClick={() => removePendingDraftFile(item.id)}
                        className="text-ink-muted hover:text-rose-400 transition-colors shrink-0"
                        aria-label={t('common.delete')}
                      >
                        <X className="h-3 w-3" />
                      </button>
                    </span>
                  );
                }
                return (
                  <span
                    key={item.id}
                    title={label}
                    className="inline-flex items-center gap-1.5 rounded-md border border-hairline bg-elevated px-2 py-0.5 text-xs text-ink max-w-[220px]"
                  >
                    <FileTypeIcon filename={label} className="h-3 w-3 shrink-0" />
                    <span className="truncate font-mono">{label}</span>
                    <button
                      type="button"
                      onClick={() => removePendingDraftFile(item.id)}
                      className="text-ink-muted hover:text-rose-400 transition-colors shrink-0"
                      aria-label={t('common.delete')}
                    >
                      <X className="h-3 w-3" />
                    </button>
                  </span>
                );
              })}

              {uploadingAttachments && (
                <span className="inline-flex items-center gap-1 rounded-md border border-hairline bg-elevated px-2 py-0.5 text-[11px] text-ink-muted">
                  {t('chat.uploadingAttachment')}
                </span>
              )}
            </div>

            {/* Inner Elevated Input Card */}
            <div
              className={`rounded-xl border border-hairline bg-elevated focus-within:border-ink/35 transition-colors ${
                isCompacting ? 'opacity-75' : ''
              }`}
            >
              {/* Zero-collapse CSS Grid auto-grow sizer: never resets textarea.style.height = 'auto',
                  preserving Windows WebView2 / TSF IME caret coordinates across multi-line edits. */}
              <div className="grid grid-cols-[minmax(0,1fr)]">
                <div
                  aria-hidden="true"
                  className="col-start-1 row-start-1 min-w-0 invisible pointer-events-none whitespace-pre-wrap break-words px-3.5 pt-3 pb-2 text-[0.96rem] leading-relaxed min-h-[4.375rem] max-h-56 overflow-hidden"
                >
                  {input ? `${input}\u200b` : ' \n '}
                </div>
                <textarea
                  ref={textareaRef}
                  rows={2}
                  defaultValue={input}
                  disabled={isCompacting}
                  onCompositionStart={() => {
                    isComposingRef.current = true;
                  }}
                  onCompositionEnd={(e) => {
                    isComposingRef.current = false;
                    lastCompositionEndRef.current = Date.now();
                    const el = e.currentTarget;
                    const val = el.value;
                    draftStateRef.current.input = val;
                    setInput(val);
                    setCursorPos(el.selectionStart ?? val.length);
                    setMenuDismissedAtKey(null);
                    window.requestAnimationFrame(() => {
                      const shell = composerShellRef.current;
                      if (!shell || isComposingRef.current) return;
                      const h = Math.ceil(shell.getBoundingClientRect().height);
                      if (h > 0) setComposerHeight((prev) => (prev === h ? prev : h));
                    });
                  }}
                  onBlur={(e) => {
                    const el = e.currentTarget;
                    if (isComposingRef.current) {
                      isComposingRef.current = false;
                      const val = el.value;
                      draftStateRef.current.input = val;
                      setInput(val);
                      setCursorPos(el.selectionStart ?? val.length);
                    }
                  }}
                  onChange={(e) => {
                    const el = e.target;
                    const val = el.value;
                    draftStateRef.current.input = val;
                    const composing =
                      isComposingRef.current ||
                      Boolean((e.nativeEvent as InputEvent | undefined)?.isComposing);
                    if (composing) {
                      // Avoid React re-renders & layout reflows while IME composition is active
                      // so Windows WebView2 / TSF never loses caret coordinates.
                      return;
                    }
                    setInput(val);
                    setCursorPos(el.selectionStart ?? val.length);
                    setMenuDismissedAtKey(null);
                  }}
                  onSelect={(e) => {
                    if (isComposingRef.current) return;
                    const target = e.target as HTMLTextAreaElement;
                    setCursorPos(target.selectionStart ?? target.value.length);
                  }}
                  onKeyUp={(e) => {
                    if (isComposingRef.current) return;
                    const target = e.target as HTMLTextAreaElement;
                    setCursorPos(target.selectionStart ?? target.value.length);
                  }}
                  onKeyDown={handleComposerKeyDown}
                  onPaste={handleComposerPaste}
                  placeholder={
                    isCompacting
                      ? t('chat.compactingPlaceholder')
                      : isRunning
                      ? t('chat.composerPlaceholderBusy')
                      : t('chat.composerPlaceholder')
                  }
                  className="col-start-1 row-start-1 min-w-0 w-full h-full resize-none bg-transparent px-3.5 pt-3 pb-2 text-[0.96rem] leading-relaxed text-ink placeholder:text-ink-muted focus:outline-none min-h-[4.375rem] max-h-56 overflow-y-auto whitespace-pre-wrap break-words select-text disabled:cursor-not-allowed"
                />
              </div>

              {/* Embedded Composer Footer Toolbar */}
              <div className="flex items-center justify-between gap-2 px-2.5 pb-2 pt-1 select-none">
                <div className="flex items-center gap-1 min-w-0">
                  {/* + Attach Files / Folder Reference */}
                  <DropdownMenu>
                    <DropdownMenuTrigger asChild>
                      <button
                        type="button"
                        disabled={isCompacting}
                        title={t('chat.attachHint')}
                        className="inline-flex h-7 w-7 items-center justify-center rounded-lg text-ink-muted hover:bg-hover hover:text-ink disabled:opacity-40 disabled:cursor-not-allowed transition-colors"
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

                  {/* Pluggable Agent Runtime Switcher (Owl Native / ACP) */}
                  <RuntimeSwitcherPopover
                    sessionId={activeSession?.id}
                    runtimeId={activeSession ? activeSession.runtime_id : draftRuntimeId}
                    onSelectDraftRuntime={isDraft ? setDraftRuntimeId : undefined}
                  />

                  {/* In-session Model Switcher Popover (supports both Owl Native providers & ACP models) */}
                  <ModelSwitcherPopover
                    sessionId={activeSession?.id}
                    runtimeId={activeSession ? activeSession.runtime_id : draftRuntimeId}
                    sessionModelOverride={
                      activeSession ? activeSession.model_override : draftModelOverride
                    }
                    sessionThinkingEffort={
                      activeSession ? activeSession.thinking_effort : draftThinkingEffort
                    }
                    onSelectDraftModel={isDraft ? setDraftModelOverride : undefined}
                  />

                  {activeSession && (
                    <SlotHost
                      slotId="conversation.input.dock"
                      sessionId={activeSession.id}
                      workspaceId={activeSession.workspace_id}
                      className="flex items-center gap-1"
                    />
                  )}
                </div>

                <div className="flex items-center gap-1.5 shrink-0">
                  {/* Inline Context Occupancy + Cache Hit Telemetry Pill */}
                  {activeSession && (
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
                          <span className="hidden md:inline-flex items-center gap-0.5 owl-text-success ml-0.5">
                            <Layers className="h-3 w-3" />
                            {formatPercent(activeStats?.cache_hit_rate)}
                          </span>
                        )}
                    </button>
                  )}

                  {/* Per-Session Execution / Approval Policy Switcher (Default / Smart / Allow All) */}
                  <ApprovalModePopover
                    sessionId={activeSession?.id}
                    policy={activeSession ? activeSession.approval_policy : draftApprovalPolicy}
                    onSelectDraftPolicy={isDraft ? setDraftApprovalPolicy : undefined}
                  />

                  {/* Circular Send / Stop / Compacting Loading Button */}
                  {activeSession && isRunning && !isCompacting ? (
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
                      disabled={
                        isSubmitBusy ||
                        (!input.trim() &&
                          attachedPaths.length === 0 &&
                          pendingDraftFiles.length === 0 &&
                          selectedSkills.length === 0)
                      }
                      onClick={() => void handleSend()}
                      title={isCompacting ? t('chat.compactingNotice') : t('chat.send')}
                      aria-label={isCompacting ? t('chat.compactingNotice') : t('chat.send')}
                      className="flex h-8 w-8 items-center justify-center rounded-full bg-send text-white hover:brightness-110 disabled:opacity-45 disabled:cursor-not-allowed transition"
                    >
                      {isSubmitBusy ? (
                        <Loader2 className="h-4 w-4 animate-spin" />
                      ) : (
                        <ArrowUp className="h-4 w-4 stroke-[2.25]" />
                      )}
                    </button>
                  )}
                </div>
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

      {/* Image Attachment Lightbox Preview */}
      <Dialog
        open={Boolean(lightboxImage)}
        onOpenChange={(open) => {
          if (!open) setLightboxImage(null);
        }}
      >
        <DialogContent className="max-w-3xl p-4">
          <DialogHeader>
            <DialogTitle className="truncate pr-6 text-sm font-mono">
              {lightboxImage?.name}
            </DialogTitle>
            <DialogDescription className="truncate font-mono text-xs">
              {lightboxImage?.path}
            </DialogDescription>
          </DialogHeader>
          {lightboxImage && (
            <div className="flex items-center justify-center overflow-auto rounded-xl border border-hairline bg-canvas p-2 max-h-[70vh]">
              <img
                src={lightboxImage.url}
                alt={lightboxImage.name}
                className="max-h-[65vh] max-w-full object-contain rounded-lg"
              />
            </div>
          )}
        </DialogContent>
      </Dialog>
    </main>
  );
};
