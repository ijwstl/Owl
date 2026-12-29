import React, { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  AlertTriangle,
  Archive,
  ArrowRight,
  Bot,
  Check,
  CheckSquare,
  ChevronDown,
  Copy,
  Eye,
  Folder,
  FolderOpen,
  Globe,
  Laptop,
  Layers,
  Loader2,
  LogOut,
  PanelRightClose,
  PanelRightOpen,
  Pause,
  Pin,
  Play,
  Plus,
  Repeat,
  Send,
  ShieldAlert,
  Terminal,
  Undo2,
  Upload,
  User,
  Users,
  WifiOff,
  X,
} from 'lucide-react';
import { isWailsRuntime, LOCAL_HOST_ID, owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type {
  ApprovalRecord,
  LANBoardCategory,
  LANBoardItem,
  LANPendingDraft,
  LANPendingTask,
  LANRoomMessage,
  LANSeatRecord,
  LANTopicRecord,
  Session,
} from '../types/owl';
import { formatTime, parseJsonSafe } from '../utils/format';
import { ApprovalCard } from './ApprovalCard';
import { FileTypeIcon } from './FileTypeIcon';
import { MarkdownRenderer } from './MarkdownRenderer';
import { ImageLightboxModal, type LightboxImageTarget } from './composer/AttachmentStrip';
import { GroupChatComposer } from './lanroom/GroupChatComposer';
import { LiveSeatActivityCard } from './lanroom/LiveSeatActivityCard';
import { SeatTraceModal } from './lanroom/SeatTraceModal';
import { Badge } from './ui/badge';
import { Button } from './ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from './ui/dialog';
import { Input } from './ui/input';
import { Popover, PopoverContent, PopoverTrigger } from './ui/popover';
import { SimpleSelect } from './ui/select';

interface LANRoomViewProps {
  session: Session;
}

const EMPTY_SEATS: LANSeatRecord[] = [];
const EMPTY_TOPICS: LANTopicRecord[] = [];
const EMPTY_BOARD: LANBoardItem[] = [];
const EMPTY_MSGS: LANRoomMessage[] = [];
const EMPTY_DRAFTS: LANPendingDraft[] = [];
const EMPTY_TASKS: LANPendingTask[] = [];

interface TopicMetaPayload {
  action?: 'create' | 'restore';
  topic_id?: string;
  topic_index?: number;
  title?: string;
  prev_topic_id?: string;
}

export const LANRoomView: React.FC<LANRoomViewProps> = ({ session }) => {
  const { t } = useTranslation();
  const detail = useOwlStore((s) => s.lanRoomDetailBySession[session.id]);
  const loadLANRoomBySession = useOwlStore((s) => s.loadLANRoomBySession);
  const refreshLANRooms = useOwlStore((s) => s.refreshLANRooms);
  const refreshApprovals = useOwlStore((s) => s.refreshApprovals);
  const pendingApprovals = useOwlStore((s) => s.pendingApprovals);
  const hostSnapshots = useOwlStore((s) => s.hostSnapshots);
  const remoteHosts = useOwlStore((s) => s.remoteHosts);
  const workspaces = useOwlStore((s) => s.workspaces);
  const activeHostId = useOwlStore((s) => s.activeHostId);
  const rightPanelOpen = useOwlStore((s) => s.rightPanelOpen);
  const rightPanelTab = useOwlStore((s) => s.rightPanelTab);
  const setRightPanelOpen = useOwlStore((s) => s.setRightPanelOpen);
  const setRightPanelTab = useOwlStore((s) => s.setRightPanelTab);
  const openLANRoomSeatTrace = useOwlStore((s) => s.openLANRoomSeatTrace);
  const openFilePreview = useOwlStore((s) => s.openFilePreview);
  const pushToast = useOwlStore((s) => s.pushToast);

  const [boardOpen, setBoardOpen] = useState(true);
  const [copiedInvite, setCopiedInvite] = useState(false);
  const [maxHopsOpen, setMaxHopsOpen] = useState(false);
  const [maxHopsDraft, setMaxHopsDraft] = useState('3');
  const [updatingMaxHops, setUpdatingMaxHops] = useState(false);
  const [draftEdits, setDraftEdits] = useState<Record<string, string>>({});
  const [lightboxImage, setLightboxImage] = useState<LightboxImageTarget | null>(null);

  // Drag-and-drop overlay state (matches standard ChatWorkspace)
  const [isDragOver, setIsDragOver] = useState(false);
  const dragDepthRef = useRef(0);
  const dropUploadFnRef = useRef<((files: File[]) => Promise<void>) | null>(null);

  // Topic Switch Strong Reminder Dialog
  const [newTopicOpen, setNewTopicOpen] = useState(false);
  const [newTopicTitle, setNewTopicTitle] = useState('');
  const [topicSubmitting, setTopicSubmitting] = useState(false);

  // Pin to Board Dialog & inline board editor
  const [pinTarget, setPinTarget] = useState<{
    seq: number;
    title: string;
    category: LANBoardCategory;
    preview: string;
  } | null>(null);
  const [newBoardItemOpen, setNewBoardItemOpen] = useState(false);
  const [newBoardCat, setNewBoardCat] = useState<LANBoardCategory>('contract');
  const [newBoardTitle, setNewBoardTitle] = useState('');
  const [newBoardContent, setNewBoardContent] = useState('');

  const listEndRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    void loadLANRoomBySession(session.id);
  }, [session.id, loadLANRoomBySession]);

  const room = detail?.room;
  const seats = detail?.seats ?? EMPTY_SEATS;
  const topics = detail?.topics ?? EMPTY_TOPICS;
  const boardItems = detail?.board_items ?? EMPTY_BOARD;
  const messages = detail?.messages ?? EMPTY_MSGS;
  const pendingDrafts = detail?.pending_drafts ?? EMPTY_DRAFTS;
  const pendingTasks = detail?.pending_tasks ?? EMPTY_TASKS;

  const isEnded = room?.status === 'ended';
  const isHost = room?.role === 'host';

  const activeBusySeats = useMemo(
    () => seats.filter((s) => s.state === 'thinking' || s.state === 'waiting_approval'),
    [seats]
  );

  const boundWorkspace = useMemo(() => {
    const wsId = room?.workspace_id || session.workspace_id;
    if (!wsId) return null;
    return workspaces.find((w) => w.id === wsId) ?? null;
  }, [workspaces, room?.workspace_id, session.workspace_id]);

  const activeTopic = useMemo(
    () => topics.find((tp) => tp.topic_id === room?.active_topic_id) || topics[topics.length - 1],
    [topics, room?.active_topic_id]
  );

  // Aggregate BOTH local bubbled approvals AND Phase 6 managed_fleet remote host approvals!
  const roomApprovals = useMemo(() => {
    const out: Array<{
      approval: ApprovalRecord;
      hostId?: string;
      hostName?: string;
      seatHandle?: string;
    }> = [];
    const seatByExec = new Map<string, LANSeatRecord>();
    for (const s of seats) {
      if (s.exec_session_id) seatByExec.set(s.exec_session_id, s);
    }

    for (const ap of pendingApprovals) {
      if (ap.status === 'pending' && ap.session_id === session.id) {
        const originSeat = ap.origin_session_id ? seatByExec.get(ap.origin_session_id) : undefined;
        out.push({ approval: ap, seatHandle: originSeat?.agent_handle });
      }
    }

    const hostNameMap = new Map(remoteHosts.map((h) => [h.id, h.name]));
    const seenIds = new Set(out.map((x) => x.approval.id));
    for (const s of seats) {
      if (s.trust_mode !== 'managed_fleet' || !s.host_id || !s.remote_session_id) continue;
      const snap = hostSnapshots[s.host_id];
      if (!snap?.pendingApprovals) continue;
      for (const ap of snap.pendingApprovals) {
        if (
          ap.status === 'pending' &&
          !seenIds.has(ap.id) &&
          (ap.session_id === s.remote_session_id || ap.origin_session_id === s.remote_session_id)
        ) {
          seenIds.add(ap.id);
          out.push({
            approval: ap,
            hostId: s.host_id,
            hostName: hostNameMap.get(s.host_id) || s.host_id,
            seatHandle: s.agent_handle,
          });
        }
      }
    }
    return out;
  }, [pendingApprovals, session.id, seats, hostSnapshots, remoteHosts]);

  const boardCatOptions = useMemo(
    () => [
      { value: 'architecture', label: t('lanRoom.boardCatArch') },
      { value: 'contract', label: t('lanRoom.boardCatContract') },
      { value: 'todo', label: t('lanRoom.boardCatTodo') },
    ],
    [t]
  );

  useEffect(() => {
    listEndRef.current?.scrollIntoView({ behavior: 'smooth' });
  }, [messages.length, activeBusySeats.length, roomApprovals.length, pendingDrafts.length]);

  const hasDragFiles = (dt: DataTransfer | null | undefined): boolean => {
    if (!dt) return false;
    if (dt.files && dt.files.length > 0) return true;
    const types = Array.from(dt.types ?? []);
    return types.includes('Files') || types.includes('public.file-url');
  };

  const handleDragEnter = (e: React.DragEvent<HTMLElement>) => {
    if (isEnded || !hasDragFiles(e.dataTransfer)) return;
    e.preventDefault();
    dragDepthRef.current += 1;
    setIsDragOver(true);
  };

  const handleDragOver = (e: React.DragEvent<HTMLElement>) => {
    if (isEnded || !hasDragFiles(e.dataTransfer)) return;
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
    if (isEnded || !hasDragFiles(e.dataTransfer)) return;
    e.preventDefault();
    dragDepthRef.current = 0;
    setIsDragOver(false);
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
      void dropUploadFnRef.current?.(dropped);
    }
  };

  const handleCopyInvite = async () => {
    if (!room?.invite_link) return;
    try {
      await navigator.clipboard.writeText(room.invite_link);
      setCopiedInvite(true);
      setTimeout(() => setCopiedInvite(false), 1800);
    } catch {
      // ignore
    }
  };

  const handleUpgradeToLAN = async () => {
    if (!room) return;
    try {
      await owlApi.upgradeLANRoomToLAN(room.room_id);
      await Promise.all([loadLANRoomBySession(session.id), refreshLANRooms()]);
      pushToast({ level: 'success', title: t('lanRoom.upgradedToLAN') });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.error'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleDowngradeToLocal = async () => {
    if (!room) return;
    try {
      await owlApi.downgradeLANRoomToLocal(room.room_id);
      await Promise.all([loadLANRoomBySession(session.id), refreshLANRooms()]);
      pushToast({ level: 'success', title: t('lanRoom.downgradedToLocal') });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.error'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleTogglePauseHops = async () => {
    if (!room) return;
    try {
      await owlApi.setLANRoomAutoHopsPaused(room.room_id, !room.auto_hops_paused);
      await loadLANRoomBySession(session.id);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.error'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleSaveMaxAutoHops = async (nextVal: number) => {
    if (!room || updatingMaxHops) return;
    const clamped = Math.max(1, Math.min(50, Math.floor(nextVal)));
    if (clamped === room.max_auto_hops) {
      setMaxHopsOpen(false);
      return;
    }
    setUpdatingMaxHops(true);
    try {
      await owlApi.updateLANRoomPolicy(room.room_id, undefined, clamped);
      await Promise.all([loadLANRoomBySession(session.id), refreshLANRooms()]);
      setMaxHopsOpen(false);
      pushToast({
        level: 'success',
        title: t('lanRoom.maxAutoHopsUpdated', { count: clamped }),
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.error'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setUpdatingMaxHops(false);
    }
  };

  const handleCreateTopicConfirm = async () => {
    if (!room || topicSubmitting) return;
    setTopicSubmitting(true);
    try {
      await owlApi.createLANRoomTopic(room.room_id, newTopicTitle.trim());
      setNewTopicOpen(false);
      setNewTopicTitle('');
      await loadLANRoomBySession(session.id);
      pushToast({ level: 'success', title: t('lanRoom.topicSwitchedToast') });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.error'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setTopicSubmitting(false);
    }
  };

  const handleRestoreTopic = async (targetTopicId?: string) => {
    if (!room) return;
    try {
      await owlApi.restoreLANRoomTopic(room.room_id, targetTopicId);
      await loadLANRoomBySession(session.id);
      pushToast({ level: 'success', title: t('lanRoom.topicRestoredToast') });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.error'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handlePinConfirm = async () => {
    if (!room || !pinTarget) return;
    try {
      const res = await owlApi.pinMessageToLANRoomBoard(room.room_id, {
        seq: pinTarget.seq,
        category: pinTarget.category,
        title: pinTarget.title.trim(),
        expected_board_rev: room.board_rev,
      });
      if (res.conflict) {
        pushToast({ level: 'warn', title: t('lanRoom.boardConflictToast') });
      } else {
        pushToast({ level: 'success', title: t('lanRoom.pinnedToBoardSuccess') });
        setPinTarget(null);
        setBoardOpen(true);
      }
      await loadLANRoomBySession(session.id);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.error'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleAddBoardItem = async () => {
    if (!room || (!newBoardTitle.trim() && !newBoardContent.trim())) return;
    try {
      const res = await owlApi.mutateLANRoomBoard(room.room_id, {
        expected_board_rev: room.board_rev,
        action: 'create',
        item: {
          category: newBoardCat,
          title: newBoardTitle.trim(),
          content: newBoardContent.trim(),
        },
      });
      if (res.conflict) {
        pushToast({ level: 'warn', title: t('lanRoom.boardConflictToast') });
      } else {
        setNewBoardTitle('');
        setNewBoardContent('');
        setNewBoardItemOpen(false);
      }
      await loadLANRoomBySession(session.id);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.error'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleToggleBoardTodo = async (item: LANBoardItem) => {
    if (!room) return;
    try {
      const res = await owlApi.mutateLANRoomBoard(room.room_id, {
        expected_board_rev: room.board_rev,
        action: 'toggle_done',
        item_id: item.item_id,
        done: !item.done,
      });
      if (res.conflict) {
        pushToast({ level: 'warn', title: t('lanRoom.boardConflictToast') });
      }
      await loadLANRoomBySession(session.id);
    } catch {
      // ignore
    }
  };

  const handleDeleteBoardItem = async (itemId: string) => {
    if (!room) return;
    try {
      const res = await owlApi.mutateLANRoomBoard(room.room_id, {
        expected_board_rev: room.board_rev,
        action: 'delete',
        item_id: itemId,
      });
      if (res.conflict) {
        pushToast({ level: 'warn', title: t('lanRoom.boardConflictToast') });
      }
      await loadLANRoomBySession(session.id);
    } catch {
      // ignore
    }
  };

  const handleResolveRoomApproval = async (
    ap: ApprovalRecord,
    approved: boolean,
    hostId?: string,
    allowSession?: boolean,
    rejectReason?: string
  ) => {
    try {
      await owlApi.resolveApproval(
        ap.id,
        { approved, allow_session: allowSession, reject_reason: rejectReason },
        hostId
      );
      await refreshApprovals(session.id);
      await loadLANRoomBySession(session.id);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.error'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleDissolveOrLeave = async () => {
    if (!room) return;
    try {
      if (isHost) {
        await owlApi.dissolveLANRoom(room.room_id);
      } else {
        await owlApi.leaveLANRoom(room.room_id);
      }
      await Promise.all([loadLANRoomBySession(session.id), refreshLANRooms()]);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.error'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleToggleRosterTab = () => {
    if (rightPanelOpen && rightPanelTab === 'roster') {
      setRightPanelOpen(false);
    } else {
      setRightPanelTab('roster');
      setRightPanelOpen(true);
    }
  };

  const handleToggleDetailsSidebar = () => {
    if (rightPanelOpen) {
      setRightPanelOpen(false);
    } else {
      setRightPanelOpen(true);
    }
  };

  const parseTopicMeta = (msg: LANRoomMessage): TopicMetaPayload | null => {
    const att = msg.attachments?.find((a) => a.kind === 'topic_meta');
    if (!att?.content) return null;
    return parseJsonSafe<TopicMetaPayload>(att.content);
  };

  const resolvePreviewPath = (relPath?: string, localPath?: string): string | null => {
    if (localPath && localPath.trim()) return localPath.trim();
    if (relPath && boundWorkspace?.paths?.length) {
      const root = boundWorkspace.paths[0].path.replace(/\/+$/, '');
      return `${root}/${relPath.replace(/^\/+/, '')}`;
    }
    return null;
  };

  if (!room) {
    return (
      <div className="flex h-full items-center justify-center text-[13px] text-ink-muted">
        <Loader2 className="mr-2 h-4 w-4 animate-spin" />
        {t('common.loading')}
      </div>
    );
  }

  return (
    <div
      data-file-drop-target="true"
      onDragEnter={handleDragEnter}
      onDragOver={handleDragOver}
      onDragLeave={handleDragLeave}
      onDrop={handleDrop}
      className="relative flex h-full min-h-0 flex-col bg-canvas"
    >
      {/* Unified Drag-and-Drop Overlay (matches standard ChatWorkspace) */}
      <div
        data-drag-active={isDragOver ? 'true' : 'false'}
        className="owl-native-drop-overlay absolute inset-3 z-40 flex flex-col items-center justify-center gap-2 rounded-2xl border-2 border-dashed border-blue-500/60 bg-canvas/90 backdrop-blur-sm select-none"
      >
        <div className="flex h-12 w-12 items-center justify-center rounded-2xl border border-blue-500/35 bg-blue-500/10 text-blue-600 dark:text-blue-400">
          <Upload className="h-6 w-6" />
        </div>
        <p className="text-sm font-medium text-ink">{t('chat.dropFilesTitle')}</p>
        <p className="text-xs text-ink-muted">{t('chat.dropFilesHint')}</p>
      </div>

      {/* Unified Minimal Breadcrumb Header (aligned with standard ChatWorkspace h-12 header) */}
      <header className="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-hairline px-5 select-none">
        <div className="flex min-w-0 items-center gap-2 text-sm">
          {boundWorkspace && (
            <>
              <button
                type="button"
                onClick={() => {
                  setRightPanelTab('workspace');
                  setRightPanelOpen(true);
                }}
                className="inline-flex shrink-0 items-center gap-1.5 text-ink-secondary hover:text-ink transition-colors"
              >
                <FolderOpen className="h-3.5 w-3.5 text-ink-muted" />
                <span className="font-medium max-w-[130px] truncate">{boundWorkspace.name}</span>
              </button>
              <span className="text-ink-muted">/</span>
            </>
          )}

          <div className="flex min-w-0 items-center gap-1.5">
            {room.scope === 'local' ? (
              <Laptop className="h-3.5 w-3.5 shrink-0 text-blue-600 dark:text-blue-400" />
            ) : (
              <Globe className="h-3.5 w-3.5 shrink-0 text-emerald-500" />
            )}
            <span className="truncate font-medium text-ink">{room.room_name}</span>
          </div>

          <Badge variant="secondary" className="hidden text-[10px] sm:inline-flex shrink-0">
            {room.scope === 'local' ? t('lanRoom.scopeLocalShort') : t('lanRoom.scopeLANShort')}
          </Badge>

          {/* Reversible Topic Switcher Popover */}
          <Popover>
            <PopoverTrigger asChild>
              <button
                type="button"
                disabled={isEnded}
                className="inline-flex shrink-0 items-center gap-1 rounded-lg border border-hairline bg-elevated px-2 py-1 text-[11.5px] font-medium text-ink-secondary hover:border-blue-500/50 hover:text-ink disabled:opacity-50 transition-colors"
              >
                <Layers className="h-3 w-3 text-blue-600 dark:text-blue-400" />
                <span className="max-w-[120px] truncate">
                  #{activeTopic?.topic_index || 1} {activeTopic?.title || t('lanRoom.defaultTopic')}
                </span>
                <ChevronDown className="h-3 w-3 text-ink-muted" />
              </button>
            </PopoverTrigger>
            <PopoverContent align="start" className="w-72 p-2">
              <div className="mb-1.5 flex items-center justify-between px-1.5">
                <span className="text-[11px] font-semibold text-ink-muted">
                  {t('lanRoom.topicsListTitle')}
                </span>
                {!isEnded && (
                  <button
                    type="button"
                    onClick={() => {
                      setNewTopicTitle('');
                      setNewTopicOpen(true);
                    }}
                    className="inline-flex items-center gap-1 text-[11px] font-medium text-blue-600 hover:underline dark:text-blue-400"
                  >
                    <Plus className="h-3 w-3" />
                    {t('lanRoom.newTopicAction')}
                  </button>
                )}
              </div>
              <div className="max-h-56 space-y-1 overflow-y-auto">
                {topics.map((tp) => {
                  const isAct = tp.topic_id === room.active_topic_id;
                  return (
                    <div
                      key={tp.topic_id}
                      className={`flex items-center justify-between rounded-lg px-2 py-1.5 text-[12px] ${
                        isAct
                          ? 'bg-blue-500/10 text-ink font-medium'
                          : 'hover:bg-hover text-ink-secondary'
                      }`}
                    >
                      <span className="truncate">
                        #{tp.topic_index} {tp.title}
                      </span>
                      {isAct ? (
                        <Badge className="bg-emerald-500/15 text-[10px] text-emerald-600 dark:text-emerald-400">
                          {t('lanRoom.topicActive')}
                        </Badge>
                      ) : (
                        !isEnded && (
                          <button
                            type="button"
                            onClick={() => void handleRestoreTopic(tp.topic_id)}
                            className="inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[10.5px] text-blue-600 hover:bg-blue-500/10 dark:text-blue-400"
                          >
                            <Undo2 className="h-3 w-3" />
                            {t('lanRoom.restoreTopicBtn')}
                          </button>
                        )
                      )}
                    </div>
                  );
                })}
              </div>
            </PopoverContent>
          </Popover>
        </div>

        {/* Right Header Actions: Group Controls + Unified Right Sidebar Controls */}
        <div className="flex shrink-0 items-center gap-1">
          {/* Pinned Board Toggle */}
          <button
            type="button"
            onClick={() => setBoardOpen((v) => !v)}
            className={`inline-flex h-7 items-center gap-1 rounded-lg border px-2 text-[11.5px] font-medium transition-colors ${
              boardOpen
                ? 'border-blue-500/50 bg-blue-500/10 text-blue-700 dark:text-blue-300'
                : 'border-hairline bg-elevated text-ink-secondary hover:text-ink'
            }`}
          >
            <Pin className="h-3 w-3" />
            <span className="hidden md:inline">
              {t('lanRoom.pinnedBoardBtn', { count: boardItems.length, rev: room.board_rev })}
            </span>
          </button>

          {/* Global Freeze Auto-Hops Switch */}
          {!isEnded && (
            <button
              type="button"
              onClick={() => void handleTogglePauseHops()}
              title={t('lanRoom.pauseAutoHopsTooltip')}
              className={`inline-flex h-7 items-center gap-1 rounded-lg border px-2 text-[11.5px] font-medium transition-colors ${
                room.auto_hops_paused
                  ? 'border-amber-500 bg-amber-500/20 text-amber-700 dark:text-amber-300'
                  : 'border-hairline bg-elevated text-ink-secondary hover:text-ink'
              }`}
            >
              {room.auto_hops_paused ? (
                <>
                  <Play className="h-3 w-3" />
                  <span className="hidden lg:inline">{t('lanRoom.resumeAutoHops')}</span>
                </>
              ) : (
                <>
                  <Pause className="h-3 w-3" />
                  <span className="hidden lg:inline">{t('lanRoom.pauseAutoHops')}</span>
                </>
              )}
            </button>
          )}

          {/* Runtime Max Auto-Hops Control (Host adjustable anytime, Peers read-only badge) */}
          {!isEnded && isHost ? (
            <Popover
              open={maxHopsOpen}
              onOpenChange={(nextOpen) => {
                setMaxHopsOpen(nextOpen);
                if (nextOpen) {
                  setMaxHopsDraft(String(room.max_auto_hops || 3));
                }
              }}
            >
              <PopoverTrigger asChild>
                <button
                  type="button"
                  title={t('lanRoom.maxAutoHopsTooltip')}
                  className="inline-flex h-7 items-center gap-1 rounded-lg border border-hairline bg-elevated px-2 text-[11.5px] font-medium text-ink-secondary hover:border-blue-500/50 hover:text-ink transition-colors"
                >
                  <Repeat className="h-3 w-3 text-blue-600 dark:text-blue-400" />
                  <span className="tabular-nums">
                    {t('lanRoom.maxAutoHopsBadge', { count: room.max_auto_hops || 3 })}
                  </span>
                </button>
              </PopoverTrigger>
              <PopoverContent align="end" className="w-64 space-y-2.5 p-3">
                <div>
                  <div className="text-[12px] font-semibold text-ink">
                    {t('lanRoom.maxAutoHops')}
                  </div>
                  <p className="mt-0.5 text-[11px] leading-snug text-ink-muted">
                    {t('lanRoom.maxAutoHopsDesc')}
                  </p>
                </div>

                <div className="grid grid-cols-6 gap-1">
                  {[1, 2, 3, 5, 8, 10].map((n) => {
                    const active = (room.max_auto_hops || 3) === n;
                    return (
                      <button
                        key={n}
                        type="button"
                        disabled={updatingMaxHops}
                        onClick={() => void handleSaveMaxAutoHops(n)}
                        className={`h-7 rounded-md border text-[11.5px] font-mono tabular-nums transition-colors ${
                          active
                            ? 'border-blue-500/60 bg-blue-500/10 font-semibold text-blue-700 dark:text-blue-300'
                            : 'border-hairline bg-elevated text-ink-secondary hover:border-hairline-strong hover:text-ink'
                        }`}
                      >
                        {n}
                      </button>
                    );
                  })}
                </div>

                <div className="flex items-center gap-1.5 pt-0.5">
                  <Input
                    type="number"
                    min={1}
                    max={50}
                    value={maxHopsDraft}
                    onChange={(e) => setMaxHopsDraft(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter') {
                        e.preventDefault();
                        const parsed = parseInt(maxHopsDraft, 10);
                        if (!Number.isNaN(parsed) && parsed >= 1) {
                          void handleSaveMaxAutoHops(parsed);
                        }
                      }
                    }}
                    className="h-7 flex-1 text-center font-mono text-xs"
                  />
                  <Button
                    size="sm"
                    disabled={updatingMaxHops}
                    className="h-7 shrink-0 px-2.5 text-[11.5px]"
                    onClick={() => {
                      const parsed = parseInt(maxHopsDraft, 10);
                      if (!Number.isNaN(parsed) && parsed >= 1) {
                        void handleSaveMaxAutoHops(parsed);
                      }
                    }}
                  >
                    {t('common.save')}
                  </Button>
                </div>
              </PopoverContent>
            </Popover>
          ) : (
            <span
              title={t('lanRoom.maxAutoHopsTooltip')}
              className="inline-flex h-7 items-center gap-1 rounded-lg border border-hairline bg-panel px-2 text-[11.5px] text-ink-muted"
            >
              <Repeat className="h-3 w-3" />
              <span className="tabular-nums">
                {t('lanRoom.maxAutoHopsBadge', { count: room.max_auto_hops || 3 })}
              </span>
            </span>
          )}

          {/* Upgrade local -> LAN */}
          {!isEnded && isHost && room.scope === 'local' && (
            <Button
              size="sm"
              variant="secondary"
              className="h-7 gap-1 px-2 text-[11.5px]"
              onClick={handleUpgradeToLAN}
            >
              <Globe className="h-3 w-3" />
              <span className="hidden xl:inline">{t('lanRoom.upgradeToLAN')}</span>
            </Button>
          )}

          {/* Copy Invite Link & Close LAN Sharing (LAN -> local) */}
          {!isEnded && isHost && room.scope === 'lan' && (
            <>
              {room.invite_link && (
                <Button
                  size="sm"
                  variant="secondary"
                  className="h-7 gap-1 px-2 text-[11.5px]"
                  onClick={handleCopyInvite}
                  title={t('lanRoom.copyInvite')}
                >
                  {copiedInvite ? (
                    <Check className="h-3 w-3 text-emerald-500" />
                  ) : (
                    <Copy className="h-3 w-3" />
                  )}
                  <span className="hidden xl:inline">
                    {copiedInvite ? t('common.copied') : t('lanRoom.copyInvite')}
                  </span>
                </Button>
              )}
              <Button
                size="sm"
                variant="secondary"
                className="h-7 gap-1 px-2 text-[11.5px]"
                onClick={() => void handleDowngradeToLocal()}
                title={t('lanRoom.downgradeToLocalTooltip')}
              >
                <WifiOff className="h-3 w-3" />
                <span className="hidden xl:inline">{t('lanRoom.downgradeToLocal')}</span>
              </Button>
            </>
          )}

          {/* Dissolve / Leave */}
          {!isEnded && (
            <Button
              size="sm"
              variant="secondary"
              title={isHost ? t('lanRoom.dissolve') : t('lanRoom.leave')}
              className="h-7 gap-1 border-red-500/30 px-2 text-[11.5px] text-red-600 hover:border-red-500/50 hover:bg-red-500/10 hover:text-red-700 dark:text-red-400 dark:hover:text-red-300"
              onClick={handleDissolveOrLeave}
            >
              <LogOut className="h-3 w-3" />
              <span className="hidden xl:inline">
                {isHost ? t('lanRoom.dissolve') : t('lanRoom.leave')}
              </span>
            </Button>
          )}

          <div className="mx-0.5 h-4 w-px bg-hairline" />

          {/* Unified Right Sidebar Quick Buttons (Terminal + Seats Roster Tab + DetailsPanel Toggle) */}
          <Button
            variant="ghost"
            size="icon"
            onClick={() => {
              setRightPanelTab('terminal');
              setRightPanelOpen(true);
            }}
            title={t('details.tabTerminal')}
            aria-label={t('details.tabTerminal')}
            className="h-7 w-7 text-ink-muted hover:text-ink"
          >
            <Terminal className="h-4 w-4" />
          </Button>

          <button
            type="button"
            onClick={handleToggleRosterTab}
            title={t('lanRoom.seatsRosterTitle')}
            className={`inline-flex h-7 items-center gap-1 rounded-lg px-2 text-[11.5px] font-medium transition-colors ${
              rightPanelOpen && rightPanelTab === 'roster'
                ? 'bg-blue-500/10 text-blue-700 dark:text-blue-300'
                : 'text-ink-muted hover:bg-hover hover:text-ink'
            }`}
          >
            <Users className="h-3.5 w-3.5" />
            <span>{seats.length}</span>
          </button>

          <Button
            variant="ghost"
            size="icon"
            onClick={handleToggleDetailsSidebar}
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

      {/* Ended Archive Banner */}
      {isEnded && (
        <div className="flex items-center gap-2 border-b border-hairline bg-panel px-4 py-2 text-[12px] text-ink-muted">
          <Archive className="h-3.5 w-3.5" />
          {t('lanRoom.endedArchiveBanner')}
        </div>
      )}

      {/* Paused Auto-Hops Banner */}
      {!isEnded && room.auto_hops_paused && (
        <div className="flex items-center justify-between border-b border-amber-500/30 bg-amber-500/10 px-4 py-1.5 text-[12px] text-amber-700 dark:text-amber-300">
          <span className="flex items-center gap-1.5">
            <Pause className="h-3.5 w-3.5" />
            {t('lanRoom.autoHopsPausedBanner')}
          </span>
          <button
            type="button"
            onClick={() => void handleTogglePauseHops()}
            className="font-medium underline"
          >
            {t('lanRoom.resumeAutoHops')}
          </button>
        </div>
      )}

      {/* Collapsible Pinned Board (SSOT - never subject to /compact loss) */}
      {boardOpen && (
        <div className="border-b border-hairline bg-panel/85 px-4 py-2.5">
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <Pin className="h-3.5 w-3.5 text-blue-600 dark:text-blue-400" />
              <span className="text-[12px] font-semibold text-ink">
                {t('lanRoom.pinnedBoardTitle')} (v{room.board_rev})
              </span>
              <span className="hidden text-[11px] text-ink-muted md:inline">
                {t('lanRoom.pinnedBoardNoCompactHint')}
              </span>
            </div>
            {!isEnded && (
              <Button
                size="sm"
                variant="secondary"
                className="h-6 gap-1 px-2 text-[11px]"
                onClick={() => setNewBoardItemOpen((v) => !v)}
              >
                <Plus className="h-3 w-3" />
                {t('lanRoom.addBoardItem')}
              </Button>
            )}
          </div>

          {newBoardItemOpen && !isEnded && (
            <div className="mt-2 space-y-2 rounded-lg border border-hairline bg-canvas p-2.5">
              <div className="grid grid-cols-3 gap-2">
                <SimpleSelect
                  value={newBoardCat}
                  onValueChange={(v) => setNewBoardCat(v as LANBoardCategory)}
                  options={boardCatOptions}
                />
                <Input
                  value={newBoardTitle}
                  onChange={(e) => setNewBoardTitle(e.target.value)}
                  placeholder={t('lanRoom.boardItemTitlePlaceholder')}
                  className="col-span-2 h-8 text-[12px]"
                />
              </div>
              <textarea
                value={newBoardContent}
                onChange={(e) => setNewBoardContent(e.target.value)}
                placeholder={t('lanRoom.boardItemContentPlaceholder')}
                rows={2}
                className="w-full rounded-lg border border-hairline bg-elevated px-2.5 py-1.5 text-[12px] text-ink outline-none focus:border-blue-500/60"
              />
              <div className="flex justify-end gap-1.5">
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-7 text-[11.5px]"
                  onClick={() => setNewBoardItemOpen(false)}
                >
                  {t('common.cancel')}
                </Button>
                <Button size="sm" className="h-7 text-[11.5px]" onClick={handleAddBoardItem}>
                  {t('common.save')}
                </Button>
              </div>
            </div>
          )}

          {boardItems.length === 0 ? (
            <div className="mt-1.5 text-[11.5px] text-ink-muted">{t('lanRoom.pinnedBoardEmpty')}</div>
          ) : (
            <div className="mt-2 grid max-h-40 grid-cols-1 gap-1.5 overflow-y-auto md:grid-cols-2">
              {boardItems.map((it) => (
                <div
                  key={it.item_id}
                  className="group flex items-start justify-between gap-2 rounded-lg border border-hairline bg-elevated px-2.5 py-1.5 text-[11.5px]"
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1.5">
                      {it.category === 'todo' && (
                        <button
                          type="button"
                          disabled={isEnded}
                          onClick={() => void handleToggleBoardTodo(it)}
                          className={it.done ? 'text-emerald-500' : 'text-ink-muted hover:text-ink'}
                        >
                          <CheckSquare className="h-3.5 w-3.5" />
                        </button>
                      )}
                      <span className="rounded bg-blue-500/10 px-1 py-0.5 text-[10px] font-medium text-blue-700 dark:text-blue-300">
                        {it.category === 'architecture'
                          ? t('lanRoom.boardCatArch')
                          : it.category === 'todo'
                          ? t('lanRoom.boardCatTodo')
                          : t('lanRoom.boardCatContract')}
                      </span>
                      <span
                        className={`truncate font-medium ${
                          it.done ? 'line-through text-ink-muted' : 'text-ink'
                        }`}
                      >
                        {it.title}
                      </span>
                    </div>
                    {it.content && (
                      <p className="mt-0.5 line-clamp-2 whitespace-pre-wrap text-[11px] text-ink-secondary">
                        {it.content}
                      </p>
                    )}
                  </div>
                  {!isEnded && (
                    <button
                      type="button"
                      onClick={() => void handleDeleteBoardItem(it.item_id)}
                      className="opacity-0 transition-opacity group-hover:opacity-100 text-ink-muted hover:text-red-500"
                    >
                      <X className="h-3.5 w-3.5" />
                    </button>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {/* Main Message Stream + Approvals + Unified Componentized Composer */}
      <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
        <div className="flex-1 overflow-y-auto px-4 sm:px-6 py-4">
          <div
            className={`mx-auto w-full max-w-[820px] owl-chat-column ${
              messages.length === 0 && activeBusySeats.length === 0
                ? 'min-h-full flex flex-col justify-center'
                : 'space-y-3'
            }`}
          >
            {messages.length === 0 ? (
              <div className="flex flex-1 flex-col items-center justify-center text-center text-ink-muted">
                <Users className="mb-2 h-8 w-8 text-blue-500/60" />
                <p className="text-[13px] font-medium text-ink">{t('lanRoom.emptyTitle')}</p>
                <p className="mt-1 max-w-md text-[12px]">{t('lanRoom.emptyHintV2')}</p>
              </div>
            ) : (
              messages.map((msg) => {
                // 1. Topic Divider with 1-click Undo / Restore button
                if (msg.msg_kind === 'topic_divider') {
                  const meta = parseTopicMeta(msg);
                  const canUndo =
                    !isEnded &&
                    meta?.action === 'create' &&
                    Boolean(meta.prev_topic_id) &&
                    meta.topic_id === room.active_topic_id;
                  return (
                    <div key={msg.seq} className="my-3 flex items-center gap-2">
                      <div className="h-px flex-1 bg-hairline" />
                      <div className="flex flex-wrap items-center gap-2 rounded-full border border-blue-500/30 bg-blue-500/10 px-3 py-1 text-[11.5px] text-blue-700 dark:text-blue-300">
                        <Layers className="h-3 w-3" />
                        <span>{msg.content}</span>
                        {canUndo && (
                          <button
                            type="button"
                            onClick={() => void handleRestoreTopic(meta?.prev_topic_id)}
                            className="inline-flex items-center gap-1 rounded-full bg-elevated px-2 py-0.5 text-[11px] font-medium text-ink shadow-sm hover:bg-hover"
                          >
                            <Undo2 className="h-3 w-3 text-blue-600 dark:text-blue-400" />
                            {t('lanRoom.undoTopicSwitch')}
                          </button>
                        )}
                      </div>
                      <div className="h-px flex-1 bg-hairline" />
                    </div>
                  );
                }

                // 2. Pinned Board Audit Trail / System Notice
                if (msg.msg_kind === 'board_notice' || msg.msg_kind === 'system_notice') {
                  const diffAtt = msg.attachments?.find((a) => a.kind === 'board_diff');
                  return (
                    <div
                      key={msg.seq}
                      className="mx-auto w-full max-w-2xl overflow-hidden rounded-lg border border-hairline bg-panel px-3 py-2 text-[11.5px] text-ink-secondary"
                    >
                      <div className="flex items-start gap-1.5">
                        {msg.msg_kind === 'board_notice' ? (
                          <Pin className="mt-0.5 h-3 w-3 shrink-0 text-blue-600 dark:text-blue-400" />
                        ) : (
                          <AlertTriangle className="mt-0.5 h-3 w-3 shrink-0 text-amber-500" />
                        )}
                        <span className="min-w-0 flex-1 break-words">{msg.content}</span>
                        <span className="shrink-0 text-[10.5px] tabular-nums text-ink-muted">
                          {formatTime(msg.timestamp)}
                        </span>
                      </div>
                      {diffAtt?.content && (
                        <pre className="mt-1.5 max-h-48 overflow-auto whitespace-pre-wrap break-words rounded-md bg-[#14161a] p-2 font-mono text-[11px] leading-relaxed text-zinc-200">
                          {diffAtt.content}
                        </pre>
                      )}
                    </div>
                  );
                }

                // 3. Regular Human / Agent Chat Bubble
                const isAgent = msg.sender_kind === 'agent';
                const senderSeat = msg.sender_seat_id
                  ? seats.find((s) => s.seat_id === msg.sender_seat_id)
                  : undefined;
                const canInspectTrace =
                  isAgent &&
                  senderSeat &&
                  (senderSeat.trust_mode === 'local' || senderSeat.trust_mode === 'managed_fleet');

                const imageAtts = (msg.attachments ?? []).filter(
                  (a) => a.kind === 'image' && Boolean(a.content)
                );
                const fileAtts = (msg.attachments ?? []).filter(
                  (a) => a.kind === 'file' || a.kind === 'folder'
                );

                // Authoritative explicit wake targets (via [[OWL_WAKE:...]])
                const wokenTargets =
                  isAgent && !msg.suppress_mentions && msg.mentions?.length
                    ? msg.mentions
                    : [];

                // Non-woken prose seat references on the latest agent messages -> 1-click safe handoff fallback!
                const suggestedRelayHandles =
                  isAgent && !isEnded
                    ? seats
                        .map((s) => s.agent_handle)
                        .filter((h) => {
                          if (!h || h === msg.sender_agent_handle) return false;
                          if (wokenTargets.includes(h)) return false;
                          const escaped = h.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
                          return new RegExp(`@${escaped}(?![A-Za-z0-9._-])`, 'i').test(
                            msg.content || ''
                          );
                        })
                    : [];

                return (
                  <div key={msg.seq} className="group flex flex-col gap-1">
                    <div className="flex items-center gap-2 text-[11.5px]">
                      {isAgent ? (
                        <span className="inline-flex items-center gap-1 font-semibold text-blue-600 dark:text-blue-400">
                          <Bot className="h-3.5 w-3.5" />@{msg.sender_agent_handle || 'agent'}
                        </span>
                      ) : (
                        <span className="inline-flex items-center gap-1 font-semibold text-ink">
                          <User className="h-3.5 w-3.5 text-emerald-500" />
                          {msg.sender_display_name || msg.sender_user_name}
                        </span>
                      )}
                      {msg.sender_user_name && (
                        <span className="text-ink-muted">({msg.sender_user_name})</span>
                      )}
                      {isAgent && msg.sender_project_name && (
                        <Badge variant="secondary" className="h-4 px-1.5 text-[10px]">
                          {msg.sender_project_name}
                        </Badge>
                      )}
                      {senderSeat?.access_mode === 'readonly' && (
                        <Badge
                          variant="secondary"
                          className="h-4 border-blue-500/35 px-1.5 text-[10px] text-blue-700 dark:text-blue-300"
                        >
                          {t('lanRoom.accessReadOnly')}
                        </Badge>
                      )}
                      <span className="text-[10.5px] text-ink-muted">
                        #{msg.seq} · {formatTime(msg.timestamp)}
                      </span>

                      <div className="ml-auto flex items-center gap-1 opacity-0 transition-opacity group-hover:opacity-100">
                        {!isEnded && (
                          <button
                            type="button"
                            onClick={() =>
                              setPinTarget({
                                seq: msg.seq,
                                title: msg.content.split('\n')[0].slice(0, 48),
                                category:
                                  isAgent && senderSeat?.access_mode === 'readonly'
                                    ? 'architecture'
                                    : 'contract',
                                preview: msg.content,
                              })
                            }
                            className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-ink-muted hover:bg-blue-500/10 hover:text-blue-600 dark:hover:text-blue-400"
                          >
                            <Pin className="h-3 w-3" />
                            {t('lanRoom.pinToBoardBtn')}
                          </button>
                        )}
                        {canInspectTrace && senderSeat && (
                          <button
                            type="button"
                            onClick={() => openLANRoomSeatTrace(room.room_id, senderSeat, msg.timestamp)}
                            className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-ink-muted hover:bg-hover hover:text-ink"
                          >
                            <Eye className="h-3 w-3" />
                            {t('lanRoom.viewSeatTrace')}
                          </button>
                        )}
                      </div>
                    </div>

                    <div
                      className={`rounded-xl border px-3.5 py-2.5 text-[13px] space-y-2 ${
                        isAgent
                          ? 'border-hairline bg-panel'
                          : 'border-emerald-500/20 bg-emerald-500/[0.05]'
                      }`}
                    >
                      {imageAtts.length > 0 && (
                        <div className="flex flex-wrap gap-2">
                          {imageAtts.map((att, idx) => {
                            const mime = att.mime_type || 'image/png';
                            const url = `data:${mime};base64,${att.content}`;
                            const label = att.name || `image_${idx + 1}`;
                            return (
                              <button
                                key={`${msg.seq}_img_${idx}`}
                                type="button"
                                title={label}
                                onClick={() => setLightboxImage({ url, name: label })}
                                className="group relative overflow-hidden rounded-xl border border-hairline bg-elevated hover:border-hairline-strong transition-colors"
                              >
                                <img
                                  src={url}
                                  alt={label}
                                  loading="lazy"
                                  className="max-h-48 max-w-[260px] object-cover block"
                                />
                              </button>
                            );
                          })}
                        </div>
                      )}

                      {fileAtts.length > 0 && (
                        <div className="flex flex-wrap items-center gap-1.5">
                          {fileAtts.map((att, idx) => {
                            const isDir = att.kind === 'folder' || Boolean(att.is_dir);
                            const display = att.rel_path || att.name || (isDir ? 'folder' : 'file');
                            const previewPath = !isDir
                              ? resolvePreviewPath(att.rel_path, att.local_path)
                              : null;
                            if (previewPath) {
                              return (
                                <button
                                  key={`${msg.seq}_att_${idx}`}
                                  type="button"
                                  title={display}
                                  onClick={() => openFilePreview({ path: previewPath })}
                                  className="inline-flex items-center gap-1.5 rounded-md border border-hairline bg-elevated px-2 py-0.5 font-mono text-[11.5px] text-ink hover:border-blue-500/45 hover:text-blue-600 dark:hover:text-blue-400 transition-colors max-w-[260px]"
                                >
                                  <FileTypeIcon filename={display} className="h-3.5 w-3.5 shrink-0" />
                                  <span className="truncate">{display}</span>
                                </button>
                              );
                            }
                            return (
                              <span
                                key={`${msg.seq}_att_${idx}`}
                                title={display}
                                className="inline-flex items-center gap-1.5 rounded-md border border-hairline bg-elevated px-2 py-0.5 font-mono text-[11.5px] text-ink-secondary max-w-[260px]"
                              >
                                {isDir ? (
                                  <Folder className="h-3.5 w-3.5 shrink-0 text-blue-600 dark:text-blue-400" />
                                ) : (
                                  <FileTypeIcon filename={display} className="h-3.5 w-3.5 shrink-0" />
                                )}
                                <span className="truncate">{display}</span>
                              </span>
                            );
                          })}
                        </div>
                      )}

                      {msg.content && <MarkdownRenderer content={msg.content} />}

                      {(wokenTargets.length > 0 || suggestedRelayHandles.length > 0) && (
                        <div className="flex flex-wrap items-center gap-1.5 border-t border-hairline/70 pt-2 text-[11px]">
                          {wokenTargets.map((h) => (
                            <span
                              key={`woke_${h}`}
                              className="inline-flex items-center gap-1 rounded-md border border-blue-500/30 bg-blue-500/10 px-2 py-0.5 font-mono text-blue-700 dark:text-blue-300"
                            >
                              <ArrowRight className="h-3 w-3" />
                              {t('lanRoom.handedOffBadge', { handle: h })}
                            </span>
                          ))}
                          {suggestedRelayHandles.map((h) => (
                            <button
                              key={`relay_${h}`}
                              type="button"
                              onClick={() =>
                                void owlApi.postLANRoomMessage(
                                  room.room_id,
                                  t('lanRoom.quickRelayMessage', {
                                    handle: h,
                                    from: msg.sender_agent_handle || 'agent',
                                  })
                                )
                              }
                              className="inline-flex items-center gap-1 rounded-md border border-hairline bg-elevated px-2 py-0.5 text-ink-secondary hover:border-blue-500/45 hover:bg-blue-500/10 hover:text-blue-600 dark:hover:text-blue-400 transition-colors"
                            >
                              <ArrowRight className="h-3 w-3" />
                              {t('lanRoom.quickRelayBtn', { handle: h })}
                            </button>
                          ))}
                        </div>
                      )}
                    </div>
                  </div>
                );
              })
            )}

            {/* Real-time in-flight Agent activity cards (collapsed by default, expandable live trace) */}
            {!isEnded &&
              activeBusySeats.map((seat) => (
                <LiveSeatActivityCard key={seat.seat_id} roomId={room.room_id} seat={seat} />
              ))}

            <div ref={listEndRef} />
          </div>
        </div>

        {/* Aggregated Local & Phase 6 Managed Fleet Approvals + Pending Tasks + Pending Drafts */}
        {(roomApprovals.length > 0 || pendingTasks.length > 0 || pendingDrafts.length > 0) && (
          <div className="max-h-64 space-y-2 overflow-y-auto border-t border-hairline bg-panel/90 px-4 py-2.5">
            {roomApprovals.map(({ approval, hostId, hostName, seatHandle }) => (
              <div key={approval.id} className="mx-auto max-w-[820px] space-y-1">
                <div className="flex items-center gap-1.5 text-[11px] font-medium text-amber-600 dark:text-amber-400">
                  <ShieldAlert className="h-3.5 w-3.5" />
                  {hostId ? (
                    <span>
                      {t('lanRoom.remoteApprovalBadge', {
                        host: hostName || hostId,
                        handle: seatHandle || 'agent',
                      })}
                    </span>
                  ) : (
                    <span>
                      {t('lanRoom.localApprovalBadge', { handle: seatHandle || 'agent' })}
                    </span>
                  )}
                </div>
                <ApprovalCard
                  approval={approval}
                  onResolve={(_id, decision) =>
                    handleResolveRoomApproval(
                      approval,
                      decision.approved,
                      hostId,
                      decision.allow_session,
                      decision.reject_reason
                    )
                  }
                />
              </div>
            ))}

            {pendingTasks.map((task) => (
              <div
                key={task.id}
                className="mx-auto flex max-w-[820px] items-center justify-between gap-3 rounded-xl border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-[12px]"
              >
                <div className="min-w-0 flex-1">
                  <div className="font-semibold text-amber-700 dark:text-amber-300">
                    {t('lanRoom.pendingTaskTitle', {
                      sender: task.message.sender_display_name || task.message.sender_user_name,
                      handle: task.agent_handle,
                    })}
                  </div>
                  <p className="truncate text-ink-secondary">{task.message.content}</p>
                </div>
                <div className="flex shrink-0 gap-1.5">
                  <Button
                    size="sm"
                    variant="secondary"
                    className="h-7 px-2 text-[11.5px]"
                    onClick={() => void owlApi.decideLANRoomTask(room.room_id, task.id, false)}
                  >
                    {t('common.reject')}
                  </Button>
                  <Button
                    size="sm"
                    className="h-7 px-2 text-[11.5px]"
                    onClick={() => void owlApi.decideLANRoomTask(room.room_id, task.id, true)}
                  >
                    {t('lanRoom.acceptTask')}
                  </Button>
                </div>
              </div>
            ))}

            {pendingDrafts.map((draft) => {
              const draftVal = draftEdits[draft.id] ?? draft.content;
              return (
                <div
                  key={draft.id}
                  className="mx-auto max-w-[820px] space-y-2 rounded-xl border border-amber-500/40 bg-canvas p-2.5 text-[12px]"
                >
                  <div className="flex items-center justify-between">
                    <span className="font-semibold text-amber-600 dark:text-amber-400">
                      @{draft.agent_handle} · {t('lanRoom.draftPendingTitle')}
                    </span>
                    <span className="text-[11px] text-ink-muted">
                      {draft.reason === 'cross_human_mutated'
                        ? t('lanRoom.draftReasonCrossMutated')
                        : t('lanRoom.draftReasonAsk')}
                    </span>
                  </div>
                  <textarea
                    value={draftVal}
                    onChange={(e) =>
                      setDraftEdits((prev) => ({ ...prev, [draft.id]: e.target.value }))
                    }
                    rows={3}
                    className="w-full rounded-lg border border-hairline bg-elevated p-2 text-[12px] text-ink outline-none focus:border-blue-500/60"
                  />
                  <div className="flex justify-end gap-1.5">
                    <Button
                      size="sm"
                      variant="ghost"
                      className="h-7 text-[11.5px] text-red-500"
                      onClick={() => void owlApi.discardLANRoomDraft(room.room_id, draft.id)}
                    >
                      {t('lanRoom.discardDraft')}
                    </Button>
                    <Button
                      size="sm"
                      className="h-7 gap-1 text-[11.5px]"
                      onClick={() =>
                        void owlApi.sendLANRoomDraft(room.room_id, draft.id, draftVal)
                      }
                    >
                      <Send className="h-3 w-3" />
                      {t('lanRoom.confirmSendDraft')}
                    </Button>
                  </div>
                </div>
              );
            })}
          </div>
        )}

        {/* Unified Componentized Group Composer */}
        <GroupChatComposer
          roomId={room.room_id}
          sessionId={session.id}
          workspace={boundWorkspace}
          seats={seats}
          disabled={isEnded}
          onPreviewImage={setLightboxImage}
          onRegisterDropHandler={(fn) => {
            dropUploadFnRef.current = fn;
          }}
        />
      </div>

      {/* Strong Reminder Confirmation Dialog for New Topic Switch */}
      <Dialog open={newTopicOpen} onOpenChange={setNewTopicOpen}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <Layers className="h-4 w-4 text-blue-600 dark:text-blue-400" />
              {t('lanRoom.newTopicDialogTitle')}
            </DialogTitle>
            <DialogDescription className="space-y-2 pt-1 text-[12.5px]">
              <span className="block rounded-lg border border-amber-500/35 bg-amber-500/10 p-2.5 text-amber-700 dark:text-amber-300">
                {t('lanRoom.newTopicReminderWarning')}
              </span>
              <span className="block text-ink-secondary">{t('lanRoom.newTopicUndoAssurance')}</span>
            </DialogDescription>
          </DialogHeader>
          <div className="py-2">
            <Input
              value={newTopicTitle}
              onChange={(e) => setNewTopicTitle(e.target.value)}
              placeholder={t('lanRoom.newTopicTitlePlaceholder')}
              onKeyDown={(e) => {
                if (e.nativeEvent.isComposing || e.keyCode === 229) return;
                if (e.key === 'Enter') {
                  void handleCreateTopicConfirm();
                }
              }}
            />
          </div>
          <DialogFooter>
            <Button variant="ghost" onClick={() => setNewTopicOpen(false)}>
              {t('common.cancel')}
            </Button>
            <Button disabled={topicSubmitting} onClick={handleCreateTopicConfirm} className="gap-1.5">
              {topicSubmitting && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {t('lanRoom.confirmSwitchTopic')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Pin Message to Board Dialog */}
      <Dialog open={Boolean(pinTarget)} onOpenChange={(o) => !o && setPinTarget(null)}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <Pin className="h-4 w-4 text-blue-600 dark:text-blue-400" />
              {t('lanRoom.pinToBoardBtn')}
            </DialogTitle>
          </DialogHeader>
          {pinTarget && (
            <div className="space-y-3 py-1">
              <SimpleSelect
                value={pinTarget.category}
                onValueChange={(v) =>
                  setPinTarget((prev) =>
                    prev ? { ...prev, category: v as LANBoardCategory } : null
                  )
                }
                options={boardCatOptions}
              />
              <Input
                value={pinTarget.title}
                onChange={(e) =>
                  setPinTarget((prev) => (prev ? { ...prev, title: e.target.value } : null))
                }
                placeholder={t('lanRoom.boardItemTitlePlaceholder')}
              />
              <div className="max-h-36 overflow-y-auto rounded-lg border border-hairline bg-canvas p-2.5 text-[12px] text-ink-secondary whitespace-pre-wrap">
                {pinTarget.preview}
              </div>
            </div>
          )}
          <DialogFooter>
            <Button variant="ghost" onClick={() => setPinTarget(null)}>
              {t('common.cancel')}
            </Button>
            <Button onClick={handlePinConfirm}>{t('lanRoom.confirmPinToBoard')}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Shared Private Seat Execution Trace Dialog */}
      <SeatTraceModal />

      {/* Reusable Image Lightbox Modal */}
      <ImageLightboxModal image={lightboxImage} onClose={() => setLightboxImage(null)} />
    </div>
  );
};
