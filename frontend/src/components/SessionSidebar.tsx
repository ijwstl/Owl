import React, { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Plus,
  Folder,
  FolderOpen,
  FolderPlus,
  GripVertical,
  Search,
  Pin,
  PinOff,
  Pencil,
  Trash2,
  EyeOff,
  Settings2,
  Loader2,
  Users,
  X,
  Laptop,
  Monitor,
  ChevronDown,
  ChevronRight,
  RefreshCw,
  AlertTriangle,
  ShieldAlert,
} from 'lucide-react';
import { LOCAL_HOST_ID, owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type {
  AgentRuntimeView,
  ApprovalRecord,
  LANRoomRecord,
  MemoryStorageMode,
  RemoteHostView,
  Session,
  SessionSearchHit,
  Workspace,
} from '../types/owl';
import { basename, formatCompactTime } from '../utils/format';
import { stripMessageRefTags } from '../utils/messageRefs';
import { RuntimeBrandIcon } from './RuntimeBrandIcon';
import { RemoteDirPicker } from './RemoteDirPicker';
import { Button } from './ui/button';
import { Input } from './ui/input';
import { Switch } from './ui/switch';
import { SimpleSelect } from './ui/select';
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from './ui/context-menu';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from './ui/dialog';

interface PendingFolder {
  path: string;
  readonly: boolean;
}

interface SessionSidebarProps {
  width?: number;
}

interface HostTreeData {
  hostId: string;
  workspaces: Workspace[];
  sessions: Session[];
  agentRuntimes: AgentRuntimeView[];
  pendingApprovals: ApprovalRecord[];
  lanRooms: LANRoomRecord[];
  loading?: boolean;
  error?: string | null;
}

const PROJECT_DRAG_LONG_PRESS_MS = 220;

function formatShortOS(platform?: string): string {
  const p = (platform || '').toLowerCase();
  if (p.includes('darwin') || p.includes('mac')) return 'Mac';
  if (p.includes('windows') || p.includes('win')) return 'Win';
  if (p.includes('linux')) return 'Linux';
  return '';
}

function sortSessionsPinnedFirst(a: Session, b: Session): number {
  const aPin = a.pinned ? 1 : 0;
  const bPin = b.pinned ? 1 : 0;
  if (aPin !== bPin) return bPin - aPin;
  if (aPin === 1 && (a.pinned_at ?? 0) !== (b.pinned_at ?? 0)) {
    return (b.pinned_at ?? 0) - (a.pinned_at ?? 0);
  }
  return b.updated_at - a.updated_at;
}

export const SessionSidebar: React.FC<SessionSidebarProps> = ({ width = 272 }) => {
  const { t } = useTranslation();
  const activeHostId = useOwlStore((s) => s.activeHostId);
  const remoteHosts = useOwlStore((s) => s.remoteHosts);
  const hostSnapshots = useOwlStore((s) => s.hostSnapshots);
  const localAppInfo = useOwlStore((s) => s.localAppInfo);
  const workspaces = useOwlStore((s) => s.workspaces);
  const sessions = useOwlStore((s) => s.sessions);
  const agentRuntimes = useOwlStore((s) => s.agentRuntimes);
  const lanRooms = useOwlStore((s) => s.lanRooms);
  const openLANRoomModal = useOwlStore((s) => s.openLANRoomModal);
  const openRemoteHostModal = useOwlStore((s) => s.openRemoteHostModal);
  const openSettingsTab = useOwlStore((s) => s.openSettingsTab);
  const pendingApprovals = useOwlStore((s) => s.pendingApprovals);
  const activeSessionId = useOwlStore((s) => s.activeSessionId);
  const showRecentMessages = useOwlStore((s) => s.showRecentMessages);
  const unreadSessionKeys = useOwlStore((s) => s.unreadSessionKeys);
  const selectHostSession = useOwlStore((s) => s.selectHostSession);
  const startHostDraftSession = useOwlStore((s) => s.startHostDraftSession);
  const switchActiveHost = useOwlStore((s) => s.switchActiveHost);
  const renameHostSession = useOwlStore((s) => s.renameHostSession);
  const toggleHostSessionPinned = useOwlStore((s) => s.toggleHostSessionPinned);
  const deleteHostSession = useOwlStore((s) => s.deleteHostSession);
  const refreshHostSnapshot = useOwlStore((s) => s.refreshHostSnapshot);
  const reorderHostWorkspaces = useOwlStore((s) => s.reorderHostWorkspaces);
  const probeRemoteHost = useOwlStore((s) => s.probeRemoteHost);
  const revealWorkspaceSettings = useOwlStore((s) => s.revealWorkspaceSettings);
  const setPendingSearchJump = useOwlStore((s) => s.setPendingSearchJump);
  const pushToast = useOwlStore((s) => s.pushToast);
  const openModal = useOwlStore((s) => s.openModal);

  const [query, setQuery] = useState('');
  const [searchHits, setSearchHits] = useState<
    Array<SessionSearchHit & { hostId: string; hostName?: string }> | null
  >(null);
  const [searching, setSearching] = useState(false);
  const [collapsedGroups, setCollapsedGroups] = useState<Record<string, boolean>>({});
  const [probingHostId, setProbingHostId] = useState<string | null>(null);

  // Per-host long-press drag-to-reorder state for project workspaces
  const [draggingState, setDraggingState] = useState<{ hostId: string; wsId: string } | null>(null);
  const [dragOrderIds, setDragOrderIds] = useState<string[] | null>(null);
  const dragOrderRef = useRef<string[] | null>(null);
  const dragHostWorkspacesRef = useRef<Workspace[]>([]);
  const wsLongPressTimerRef = useRef<number | null>(null);
  const wsPressOriginRef = useRef<{ x: number; y: number; hostId: string; wsId: string } | null>(
    null
  );
  const suppressWsClickRef = useRef(false);
  const wsRowRefs = useRef<Record<string, HTMLDivElement | null>>({});

  // Rename Session Dialog state (supports renaming sessions on any host)
  const [renameTarget, setRenameTarget] = useState<{ hostId: string; sess: Session } | null>(null);
  const [renameDraft, setRenameDraft] = useState('');
  const [renaming, setRenaming] = useState(false);

  // Create Project Dialog state (supports local Finder picker AND remote directory browser)
  const [projectDialogOpen, setProjectDialogOpen] = useState(false);
  const [projectDialogHostId, setProjectDialogHostId] = useState<string>(LOCAL_HOST_ID);
  const [wsName, setWsName] = useState('');
  const [wsDesc, setWsDesc] = useState('');
  const [wsFolders, setWsFolders] = useState<PendingFolder[]>([]);
  const [wsStorageMode, setWsStorageMode] = useState<MemoryStorageMode>('app_data');
  const [pickingFolders, setPickingFolders] = useState(false);
  const [showManualPath, setShowManualPath] = useState(false);
  const [manualPathInput, setManualPathInput] = useState('');
  const [creatingProject, setCreatingProject] = useState(false);

  const hasRemoteHosts = remoteHosts.length > 0;

  const getHostTreeData = (hostId: string): HostTreeData => {
    const snap = hostSnapshots[hostId];
    if (hostId === activeHostId) {
      return {
        hostId,
        workspaces,
        sessions,
        agentRuntimes,
        pendingApprovals,
        lanRooms,
        loading: snap?.loading,
        error: snap?.error,
      };
    }
    return {
      hostId,
      workspaces: snap?.workspaces ?? [],
      sessions: snap?.sessions ?? [],
      agentRuntimes: snap?.agentRuntimes ?? [],
      pendingApprovals: snap?.pendingApprovals ?? [],
      lanRooms: snap?.lanRooms ?? [],
      loading: snap?.loading,
      error: snap?.error,
    };
  };

  const hostNameById = useMemo(() => {
    const map = new Map<string, string>();
    map.set(LOCAL_HOST_ID, t('hosts.localMachine'));
    for (const h of remoteHosts) {
      map.set(h.id, h.name);
    }
    return map;
  }, [remoteHosts, t]);

  const toggleGroup = (key: string) => {
    setCollapsedGroups((prev) => ({ ...prev, [key]: !prev[key] }));
  };

  const openRenameDialog = (hostId: string, sess: Session) => {
    setRenameTarget({ hostId, sess });
    setRenameDraft(sess.title || '');
  };

  const handleConfirmRename = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!renameTarget) return;
    const nextTitle = renameDraft.trim();
    if (!nextTitle) return;
    setRenaming(true);
    try {
      await renameHostSession(renameTarget.hostId, renameTarget.sess.id, nextTitle);
      setRenameTarget(null);
      setRenameDraft('');
    } finally {
      setRenaming(false);
    }
  };

  // Debounced full-text search across active host + cross-host title fallback
  useEffect(() => {
    const trimmed = query.trim();
    if (!trimmed) {
      setSearchHits(null);
      setSearching(false);
      return;
    }
    let cancelled = false;
    setSearching(true);
    const timer = window.setTimeout(() => {
      const lower = trimmed.toLowerCase();
      const buildOtherHostTitleHits = () => {
        const extra: Array<SessionSearchHit & { hostId: string; hostName?: string }> = [];
        const allIds = [LOCAL_HOST_ID, ...remoteHosts.map((h) => h.id)].filter(
          (id) => id !== activeHostId
        );
        for (const hid of allIds) {
          const snap = hostSnapshots[hid];
          if (!snap) continue;
          const hName = hid === LOCAL_HOST_ID ? t('hosts.localMachine') : remoteHosts.find((h) => h.id === hid)?.name;
          for (const s of snap.sessions) {
            if (
              !s.parent_session_id &&
              (s.title.toLowerCase().includes(lower) || s.id.toLowerCase().includes(lower))
            ) {
              extra.push({
                session: s,
                match_type: 'title',
                matched_at: s.updated_at,
                hostId: hid,
                hostName: hName,
              });
            }
          }
        }
        return extra;
      };

      const activeName =
        activeHostId === LOCAL_HOST_ID
          ? t('hosts.localMachine')
          : remoteHosts.find((h) => h.id === activeHostId)?.name;

      void owlApi
        .searchSessions(trimmed, 30)
        .then((hits) => {
          if (!cancelled) {
            const tagged = hits.map((hit) => ({
              ...hit,
              hostId: activeHostId,
              hostName: activeName,
            }));
            setSearchHits([...tagged, ...buildOtherHostTitleHits()]);
            setSearching(false);
          }
        })
        .catch(() => {
          if (!cancelled) {
            const fallback = sessions
              .filter(
                (s) =>
                  !s.parent_session_id &&
                  (s.title.toLowerCase().includes(lower) || s.id.toLowerCase().includes(lower))
              )
              .map((s) => ({
                session: s,
                match_type: 'title' as const,
                matched_at: s.updated_at,
                hostId: activeHostId,
                hostName: activeName,
              }));
            setSearchHits([...fallback, ...buildOtherHostTitleHits()]);
            setSearching(false);
          }
        });
    }, 180);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [query, activeHostId, remoteHosts, hostSnapshots, sessions, t]);

  const cancelWsLongPress = () => {
    if (wsLongPressTimerRef.current !== null) {
      window.clearTimeout(wsLongPressTimerRef.current);
      wsLongPressTimerRef.current = null;
    }
    wsPressOriginRef.current = null;
  };

  useEffect(() => {
    return () => cancelWsLongPress();
  }, []);

  useEffect(() => {
    if (!draggingState) return;
    const { hostId, wsId: draggingWsId } = draggingState;

    document.body.style.cursor = 'grabbing';
    document.body.style.userSelect = 'none';

    const handleWindowPointerMove = (e: PointerEvent) => {
      const currentOrder = dragOrderRef.current;
      if (!currentOrder || currentOrder.length < 2) return;

      let closestId: string | null = null;
      let closestDist = Infinity;
      for (const id of currentOrder) {
        const el = wsRowRefs.current[`${hostId}:${id}`];
        if (!el) continue;
        const rect = el.getBoundingClientRect();
        const midY = rect.top + rect.height / 2;
        const dist = Math.abs(e.clientY - midY);
        if (dist < closestDist) {
          closestDist = dist;
          closestId = id;
        }
      }

      if (closestId && closestId !== draggingWsId) {
        const fromIdx = currentOrder.indexOf(draggingWsId);
        const toIdx = currentOrder.indexOf(closestId);
        if (fromIdx !== -1 && toIdx !== -1 && fromIdx !== toIdx) {
          const next = [...currentOrder];
          const [moved] = next.splice(fromIdx, 1);
          next.splice(toIdx, 0, moved);
          dragOrderRef.current = next;
          setDragOrderIds(next);
        }
      }
    };

    const finishDrag = () => {
      const finalOrder = dragOrderRef.current;
      const originalOrder = dragHostWorkspacesRef.current.map((w) => w.id);
      const changed =
        finalOrder &&
        finalOrder.length === originalOrder.length &&
        finalOrder.some((id, idx) => id !== originalOrder[idx]);

      setDraggingState(null);
      setDragOrderIds(null);
      dragOrderRef.current = null;
      document.body.style.cursor = '';
      document.body.style.userSelect = '';

      if (changed && finalOrder) {
        void reorderHostWorkspaces(hostId, finalOrder);
      }

      window.setTimeout(() => {
        suppressWsClickRef.current = false;
      }, 80);
    };

    window.addEventListener('pointermove', handleWindowPointerMove);
    window.addEventListener('pointerup', finishDrag);
    window.addEventListener('pointercancel', finishDrag);
    return () => {
      window.removeEventListener('pointermove', handleWindowPointerMove);
      window.removeEventListener('pointerup', finishDrag);
      window.removeEventListener('pointercancel', finishDrag);
      document.body.style.cursor = '';
      document.body.style.userSelect = '';
    };
  }, [draggingState, reorderHostWorkspaces]);

  const handleWsPointerDown = (
    hostId: string,
    wsId: string,
    hostWorkspaces: Workspace[],
    e: React.PointerEvent<HTMLDivElement>
  ) => {
    if (e.button !== 0 || hostWorkspaces.length < 2) return;
    if ((e.target as HTMLElement)?.closest('button')) return;
    cancelWsLongPress();
    wsPressOriginRef.current = { x: e.clientX, y: e.clientY, hostId, wsId };
    wsLongPressTimerRef.current = window.setTimeout(() => {
      wsLongPressTimerRef.current = null;
      suppressWsClickRef.current = true;
      const initialIds = hostWorkspaces.map((w) => w.id);
      dragHostWorkspacesRef.current = hostWorkspaces;
      dragOrderRef.current = initialIds;
      setDragOrderIds(initialIds);
      setDraggingState({ hostId, wsId });
    }, PROJECT_DRAG_LONG_PRESS_MS);
  };

  const handleWsPointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
    if (draggingState || !wsPressOriginRef.current) return;
    const dx = e.clientX - wsPressOriginRef.current.x;
    const dy = e.clientY - wsPressOriginRef.current.y;
    if (Math.hypot(dx, dy) > 6) {
      cancelWsLongPress();
    }
  };

  const handleWsPointerUp = () => {
    cancelWsLongPress();
  };

  const handleQuickNewConversation = (hostId: string = activeHostId) => {
    void startHostDraftSession(hostId, { mode: 'chat' });
  };

  const handleNewProjectConversation = (hostId: string, workspaceId: string) => {
    void startHostDraftSession(hostId, { mode: 'task', workspace_id: workspaceId });
  };

  const handleOpenProjectFolder = async (hostId: string, workspaceId: string) => {
    if (hostId !== LOCAL_HOST_ID) {
      pushToast({ level: 'info', title: t('hosts.openOnRemoteUnsupported') });
      return;
    }
    try {
      await owlApi.openWorkspaceFolder(workspaceId, undefined, hostId);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('sidebar.openFolderFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleOpenProjectSettings = async (
    hostId: string,
    workspaceId: string,
    wsSessions: Session[]
  ) => {
    if (hostId !== activeHostId) {
      await switchActiveHost(hostId);
    }
    const current = useOwlStore
      .getState()
      .sessions.find((s) => s.id === useOwlStore.getState().activeSessionId);
    if (!current || current.workspace_id !== workspaceId) {
      if (wsSessions.length > 0) {
        await selectHostSession(hostId, wsSessions[0].id);
      } else {
        await startHostDraftSession(hostId, { mode: 'task', workspace_id: workspaceId });
      }
    }
    revealWorkspaceSettings();
  };

  const openNewProjectDialog = (targetHostId: string = activeHostId) => {
    setProjectDialogHostId(targetHostId);
    setWsName('');
    setWsDesc('');
    setWsFolders([]);
    setWsStorageMode('app_data');
    setShowManualPath(false);
    setManualPathInput('');
    setProjectDialogOpen(true);
  };

  const addPickedFolderPath = (rawPath: string) => {
    const trimmed = rawPath.trim();
    if (!trimmed) return;
    setWsFolders((prev) => {
      if (prev.some((f) => f.path === trimmed)) return prev;
      return [...prev, { path: trimmed, readonly: false }];
    });
    if (!wsName.trim()) {
      const inferred = basename(trimmed);
      if (inferred) setWsName(inferred);
    }
  };

  const handlePickFolders = async () => {
    setPickingFolders(true);
    try {
      const picked = await owlApi.pickDirectories({
        title: t('sidebar.createProjectTitle'),
        multiple: true,
      });
      if (picked.length > 0) {
        setWsFolders((prev) => {
          const existing = new Set(prev.map((f) => f.path));
          const added: PendingFolder[] = [];
          for (const p of picked) {
            const trimmed = p.trim();
            if (trimmed && !existing.has(trimmed)) {
              existing.add(trimmed);
              added.push({ path: trimmed, readonly: false });
            }
          }
          return [...prev, ...added];
        });
        if (!wsName.trim()) {
          const inferred = basename(picked[0]);
          if (inferred) setWsName(inferred);
        }
      }
    } catch (err) {
      setShowManualPath(true);
      pushToast({
        level: 'warn',
        title: t('sidebar.pickerUnavailable'),
        description: err instanceof Error ? err.message : undefined,
      });
    } finally {
      setPickingFolders(false);
    }
  };

  const handleAddManualPath = () => {
    const p = manualPathInput.trim();
    if (!p) return;
    addPickedFolderPath(p);
    setManualPathInput('');
  };

  const handleCreateProject = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!wsName.trim()) {
      pushToast({ level: 'warn', title: t('sidebar.projectNameRequired') });
      return;
    }
    if (wsFolders.length === 0) {
      pushToast({ level: 'warn', title: t('sidebar.projectFolderRequired') });
      return;
    }
    setCreatingProject(true);
    try {
      const ws = await owlApi.createWorkspace(
        {
          name: wsName.trim(),
          description: wsDesc.trim(),
          paths: wsFolders,
          memory_enabled: true,
          memory_storage_mode: wsStorageMode,
        },
        projectDialogHostId
      );
      await refreshHostSnapshot(projectDialogHostId);
      setProjectDialogOpen(false);
      pushToast({ level: 'success', title: t('sidebar.projectCreated'), description: ws.name });
      void startHostDraftSession(projectDialogHostId, { mode: 'task', workspace_id: ws.id });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setCreatingProject(false);
    }
  };

  const confirmDeleteSession = (hostId: string, sess: Session) => {
    openModal({
      title: t('sidebar.deleteSessionTitle'),
      body: t('sidebar.deleteSessionBody', { title: sess.title || t('sidebar.newConversation') }),
      confirmLabel: t('common.delete'),
      cancelLabel: t('common.cancel'),
      danger: true,
      onConfirm: () => {
        void deleteHostSession(hostId, sess.id);
      },
    });
  };

  const confirmDeleteProject = (hostId: string, wsId: string, wsTitle: string) => {
    openModal({
      title: t('sidebar.deleteProjectTitle'),
      body: t('sidebar.deleteProjectBody', { name: wsTitle }),
      confirmLabel: t('common.delete'),
      cancelLabel: t('common.cancel'),
      danger: true,
      onConfirm: () => {
        void owlApi
          .deleteWorkspace(wsId, hostId)
          .then(async () => {
            await refreshHostSnapshot(hostId);
          })
          .catch((err) => {
            pushToast({
              level: 'error',
              title: t('toasts.configFailed'),
              description: err instanceof Error ? err.message : String(err),
            });
          });
      },
    });
  };

  const renderStatusDot = (
    sess: Session,
    runtimeById: Map<string, AgentRuntimeView>,
    pendingApprovalSessionIds: Set<string>,
    lanRoomBySessionId: Map<string, LANRoomRecord>,
    isUnread = false
  ) => {
    if (sess.session_kind === 'lan_group') {
      const room = lanRoomBySessionId.get(sess.id);
      const isEnded = room?.status === 'ended';
      const isWaiting =
        !isEnded &&
        ((room?.waiting_approval_seat_count ?? 0) > 0 || pendingApprovalSessionIds.has(sess.id));
      const isRunning = !isEnded && (room?.busy_seat_count ?? 0) > 0;
      const isDisconnected =
        !isEnded &&
        room?.scope === 'lan' &&
        room?.role === 'peer' &&
        (!room.connected || room.status === 'disconnected');

      const groupDotClass = isWaiting
        ? 'owl-dot-approval'
        : isRunning
        ? 'owl-dot-running'
        : isDisconnected
        ? 'owl-dot-error'
        : isUnread
        ? 'bg-amber-500'
        : '';
      const groupHint = isWaiting
        ? t('sidebar.statusWaitingApproval')
        : isRunning
        ? t('sidebar.statusRunning')
        : isDisconnected
        ? t('lanRoom.statusDisconnected')
        : isUnread
        ? t('sidebar.unreadReplyBadge')
        : '';

      return (
        <span
          className="relative inline-flex items-center justify-center shrink-0"
          title={groupHint ? `${t('lanRoom.sidebarBadge')} · ${groupHint}` : t('lanRoom.sidebarBadge')}
        >
          <Users
            className={`h-3.5 w-3.5 ${
              isEnded ? 'text-ink-muted' : 'text-blue-600 dark:text-blue-400'
            }`}
          />
          {groupDotClass && (
            <span
              className={`absolute -right-0.5 -bottom-0.5 h-1.5 w-1.5 rounded-full ring-1 ring-sidebar ${groupDotClass}`}
            />
          )}
        </span>
      );
    }

    const waiting =
      sess.status === 'waiting_approval' || pendingApprovalSessionIds.has(sess.id);
    const runtimeId = (sess.runtime_id || 'owl-native').trim() || 'owl-native';
    const rt = runtimeById.get(runtimeId) ?? null;

    const statusDotClass = waiting
      ? 'owl-dot-approval'
      : sess.status === 'running'
      ? 'owl-dot-running'
      : sess.status === 'error'
      ? 'owl-dot-error'
      : isUnread
      ? 'bg-amber-500'
      : '';
    const statusHint = waiting
      ? t('sidebar.statusWaitingApproval')
      : sess.status === 'running'
      ? t('sidebar.statusRunning')
      : sess.status === 'error'
      ? t('sidebar.statusError')
      : isUnread
      ? t('sidebar.unreadReplyBadge')
      : '';
    const rtLabel = rt?.name || (runtimeId === 'owl-native' ? 'Owl Native' : runtimeId);

    return (
      <span
        className="relative inline-flex items-center justify-center shrink-0"
        title={statusHint ? `${rtLabel} · ${statusHint}` : rtLabel}
      >
        <RuntimeBrandIcon runtime={rt} runtimeId={runtimeId} className="h-3.5 w-3.5" />
        {statusDotClass && (
          <span
            className={`absolute -right-0.5 -bottom-0.5 h-1.5 w-1.5 rounded-full ring-1 ring-sidebar ${statusDotClass}`}
          />
        )}
      </span>
    );
  };

  const renderHostTree = (data: HostTreeData, compactSubheaders: boolean) => {
    const { hostId } = data;
    const isLocal = hostId === LOCAL_HOST_ID;
    const isDraggingInThisHost = draggingState?.hostId === hostId;

    const orderedWorkspaces = (() => {
      if (!isDraggingInThisHost || !dragOrderIds) return data.workspaces;
      const byId = new Map(data.workspaces.map((w) => [w.id, w]));
      const list = dragOrderIds
        .map((id) => byId.get(id))
        .filter((w): w is Workspace => Boolean(w));
      for (const w of data.workspaces) {
        if (!dragOrderIds.includes(w.id)) list.push(w);
      }
      return list;
    })();

    const rootSessions = data.sessions
      .filter((s) => !s.parent_session_id)
      .sort(sortSessionsPinnedFirst);
    const chatSessions = rootSessions.filter((s) => s.mode === 'chat' || !s.workspace_id);
    const sessionsByWs: Record<string, Session[]> = {};
    for (const s of rootSessions) {
      if (s.workspace_id) {
        if (!sessionsByWs[s.workspace_id]) sessionsByWs[s.workspace_id] = [];
        sessionsByWs[s.workspace_id].push(s);
      }
    }

    const runtimeById = new Map<string, AgentRuntimeView>();
    for (const rt of data.agentRuntimes) {
      runtimeById.set(rt.id, rt);
    }

    const pendingApprovalSessionIds = new Set<string>();
    for (const ap of data.pendingApprovals) {
      if (ap.status === 'pending' && ap.session_id) {
        pendingApprovalSessionIds.add(ap.session_id);
      }
    }

    const lanRoomBySessionId = new Map<string, LANRoomRecord>();
    for (const r of data.lanRooms) {
      lanRoomBySessionId.set(r.anchor_session_id, r);
    }

    const isSessionRunningOrWaiting = (sess: Session): boolean => {
      if (sess.session_kind === 'lan_group') {
        const room = lanRoomBySessionId.get(sess.id);
        if (room?.status === 'ended') return false;
        return (
          (room?.busy_seat_count ?? 0) > 0 ||
          (room?.waiting_approval_seat_count ?? 0) > 0 ||
          pendingApprovalSessionIds.has(sess.id)
        );
      }
      return (
        sess.status === 'running' ||
        sess.status === 'waiting_approval' ||
        pendingApprovalSessionIds.has(sess.id)
      );
    };

    const recentSessions = showRecentMessages
      ? rootSessions
          .filter(
            (s) =>
              isSessionRunningOrWaiting(s) || Boolean(unreadSessionKeys[`${hostId}:${s.id}`])
          )
          .sort((a, b) => {
            const aActive = isSessionRunningOrWaiting(a) ? 1 : 0;
            const bActive = isSessionRunningOrWaiting(b) ? 1 : 0;
            if (aActive !== bActive) return bActive - aActive;
            return b.updated_at - a.updated_at;
          })
      : [];

    const renderSessionRow = (sess: Session, indented = false, keyPrefix = '') => {
      const active = hostId === activeHostId && sess.id === activeSessionId;
      const pinned = Boolean(sess.pinned);
      const unread =
        Boolean(unreadSessionKeys[`${hostId}:${sess.id}`]) && !isSessionRunningOrWaiting(sess);
      return (
        <ContextMenu key={`${keyPrefix}${hostId}:${sess.id}`}>
          <ContextMenuTrigger asChild>
            <div
              onClick={() => void selectHostSession(hostId, sess.id)}
              className={`group flex h-[31px] items-center gap-1.5 rounded-lg pr-2 text-[12.5px] cursor-pointer transition-colors duration-150 ${
                indented ? 'pl-5' : 'pl-2.5'
              } ${
                active
                  ? 'bg-active text-ink font-medium'
                  : unread
                  ? 'text-ink font-medium hover:bg-hover'
                  : 'text-ink-secondary hover:bg-hover hover:text-ink'
              }`}
            >
              {renderStatusDot(
                sess,
                runtimeById,
                pendingApprovalSessionIds,
                lanRoomBySessionId,
                unread
              )}
              <span className="truncate flex-1 leading-[1.35] py-0.5" title={sess.title}>
                {sess.title || t('sidebar.newConversation')}
              </span>
              {pinned && (
                <span
                  title={t('sidebar.pinnedBadge')}
                  className="shrink-0 text-ink-muted group-hover:hidden"
                >
                  <Pin className="h-3 w-3 rotate-45" />
                </span>
              )}
              {sess.incognito && (
                <span title={t('chat.incognito')} className="shrink-0">
                  <EyeOff className="h-3.5 w-3.5 text-ink-muted" />
                </span>
              )}
              <div className="relative flex h-6 min-w-[28px] items-center justify-end shrink-0">
                <span className="text-xs text-ink-muted tabular-nums transition-opacity group-hover:opacity-0">
                  {formatCompactTime(sess.updated_at)}
                </span>
                <div className="absolute right-0 flex items-center gap-0.5 opacity-0 pointer-events-none group-hover:opacity-100 group-hover:pointer-events-auto focus-within:opacity-100 focus-within:pointer-events-auto transition-opacity">
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      void toggleHostSessionPinned(hostId, sess.id, !pinned);
                    }}
                    title={pinned ? t('sidebar.unpinSession') : t('sidebar.pinSession')}
                    className={`inline-flex h-6 w-6 items-center justify-center rounded transition-colors ${
                      pinned
                        ? 'text-ink hover:bg-active'
                        : 'text-ink-muted hover:text-ink hover:bg-active'
                    }`}
                  >
                    {pinned ? <PinOff className="h-3.5 w-3.5" /> : <Pin className="h-3.5 w-3.5" />}
                  </button>
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      confirmDeleteSession(hostId, sess);
                    }}
                    title={t('common.delete')}
                    className="inline-flex h-6 w-6 items-center justify-center rounded text-ink-muted hover:text-rose-400 hover:bg-active transition-colors"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>
            </div>
          </ContextMenuTrigger>
          <ContextMenuContent>
            <ContextMenuItem onClick={() => openRenameDialog(hostId, sess)}>
              <Pencil className="h-4 w-4 text-ink-muted" />
              <span>{t('sidebar.renameSession')}</span>
            </ContextMenuItem>
            <ContextMenuItem onClick={() => void toggleHostSessionPinned(hostId, sess.id, !pinned)}>
              {pinned ? (
                <PinOff className="h-4 w-4 text-ink-muted" />
              ) : (
                <Pin className="h-4 w-4 text-ink-muted" />
              )}
              <span>{pinned ? t('sidebar.unpinSession') : t('sidebar.pinSession')}</span>
            </ContextMenuItem>
            <ContextMenuSeparator />
            <ContextMenuItem
              onClick={() => confirmDeleteSession(hostId, sess)}
              className="text-rose-500 focus:text-rose-500 dark:text-rose-400 dark:focus:text-rose-300"
            >
              <Trash2 className="h-4 w-4" />
              <span>{t('common.delete')}</span>
            </ContextMenuItem>
          </ContextMenuContent>
        </ContextMenu>
      );
    };

    const recentCollapseKey = `recent:${hostId}`;
    const chatCollapseKey = `chat:${hostId}`;

    return (
      <div className={compactSubheaders ? 'space-y-2 pl-1' : 'space-y-3'}>
        {/* Recent Messages Section (running & unread completed sessions) */}
        {showRecentMessages && (!compactSubheaders || recentSessions.length > 0) && (
          <section className="space-y-1">
            <div className="flex items-center justify-between px-2 py-0.5">
              <span
                onClick={() => toggleGroup(recentCollapseKey)}
                className="text-xs font-medium text-ink-muted tracking-wide cursor-pointer hover:text-ink-secondary transition-colors"
              >
                {t('sidebar.recentMessages')}
              </span>
              {recentSessions.length > 0 && (
                <span className="inline-flex h-4 min-w-[16px] items-center justify-center rounded-full bg-amber-500/15 px-1.5 font-mono text-[10px] font-medium text-amber-600 dark:text-amber-300 tabular-nums">
                  {recentSessions.length}
                </span>
              )}
            </div>

            {!collapsedGroups[recentCollapseKey] && (
              <div className="owl-collapse-enter space-y-0.5">
                {recentSessions.length === 0 ? (
                  <p className="px-2.5 py-1.5 text-xs text-ink-muted">
                    {t('sidebar.noRecentMessages')}
                  </p>
                ) : (
                  recentSessions.map((sess) => renderSessionRow(sess, false, 'recent:'))
                )}
              </div>
            )}
          </section>
        )}

        {/* Projects Section */}
        <section className="space-y-1">
          {!compactSubheaders && (
            <div className="flex items-center justify-between px-2 py-0.5">
              <span className="text-xs font-medium text-ink-muted tracking-wide">
                {t('sidebar.projects')}
              </span>
              <button
                type="button"
                onClick={() => openNewProjectDialog(hostId)}
                title={t('sidebar.createProject')}
                className="rounded-md p-1 text-ink-muted hover:text-ink hover:bg-hover transition-colors"
              >
                <FolderPlus className="h-3.5 w-3.5" />
              </button>
            </div>
          )}

          {orderedWorkspaces.length === 0 ? (
            !compactSubheaders ? (
              <button
                type="button"
                onClick={() => openNewProjectDialog(hostId)}
                className="w-full rounded-xl border border-dashed border-hairline px-3 py-3 text-center text-xs text-ink-muted hover:border-hairline-strong hover:text-ink-secondary transition-colors"
              >
                {t('sidebar.noProjects')}
              </button>
            ) : (
              <button
                type="button"
                onClick={() => openNewProjectDialog(hostId)}
                className="flex h-7 w-full items-center gap-1.5 rounded-lg px-2 text-xs text-ink-muted hover:bg-hover hover:text-ink-secondary transition-colors"
              >
                <FolderPlus className="h-3.5 w-3.5" />
                <span>{t('sidebar.createProject')}</span>
              </button>
            )
          ) : (
            <div className="space-y-1">
              {orderedWorkspaces.map((ws) => {
                const wsKey = `ws:${hostId}:${ws.id}`;
                const collapsed = Boolean(collapsedGroups[wsKey]) || isDraggingInThisHost;
                const wsSessions = sessionsByWs[ws.id] ?? [];
                const isDraggingThis =
                  isDraggingInThisHost && draggingState?.wsId === ws.id;

                return (
                  <div
                    key={`${hostId}:${ws.id}`}
                    ref={(el) => {
                      wsRowRefs.current[`${hostId}:${ws.id}`] = el;
                    }}
                    className={`space-y-0.5 rounded-lg transition-all duration-150 ${
                      isDraggingThis
                        ? 'ring-1 ring-amber-500/60 bg-amber-500/10 shadow-sm'
                        : isDraggingInThisHost
                        ? 'opacity-80'
                        : ''
                    }`}
                  >
                    <ContextMenu>
                      <ContextMenuTrigger asChild>
                        <div
                          onPointerDown={(e) =>
                            handleWsPointerDown(hostId, ws.id, data.workspaces, e)
                          }
                          onPointerMove={handleWsPointerMove}
                          onPointerUp={handleWsPointerUp}
                          onPointerCancel={handleWsPointerUp}
                          onClick={() => {
                            if (suppressWsClickRef.current) return;
                            toggleGroup(wsKey);
                          }}
                          title={
                            data.workspaces.length > 1
                              ? t('sidebar.projectLongPressDragHint')
                              : undefined
                          }
                          className={`group flex h-8 items-center gap-2 rounded-lg px-2 text-[13.5px] transition-colors duration-150 ${
                            isDraggingThis
                              ? 'cursor-grabbing text-ink bg-active/70'
                              : 'cursor-pointer text-ink hover:bg-hover'
                          }`}
                        >
                          {isDraggingThis ? (
                            <GripVertical className="h-4 w-4 text-amber-500 shrink-0" />
                          ) : collapsed ? (
                            <Folder className="h-4 w-4 text-ink-muted shrink-0" />
                          ) : (
                            <FolderOpen className="h-4 w-4 text-ink-muted shrink-0" />
                          )}
                          <span className="truncate flex-1 font-semibold leading-[1.35] py-0.5">
                            {ws.name}
                          </span>
                          <div className="flex items-center gap-0.5 shrink-0 opacity-0 pointer-events-none group-hover:opacity-100 group-hover:pointer-events-auto focus-within:opacity-100 focus-within:pointer-events-auto transition-opacity">
                            {isLocal && (
                              <button
                                type="button"
                                onClick={(e) => {
                                  e.stopPropagation();
                                  void switchActiveHost(LOCAL_HOST_ID).then(() =>
                                    openLANRoomModal('create', ws.id)
                                  );
                                }}
                                title={t('lanRoom.startInProject')}
                                className="flex h-6 w-6 items-center justify-center rounded text-ink-muted hover:text-amber-500 hover:bg-active"
                              >
                                <Users className="h-3.5 w-3.5" />
                              </button>
                            )}
                            <button
                              type="button"
                              onClick={(e) => {
                                e.stopPropagation();
                                handleNewProjectConversation(hostId, ws.id);
                              }}
                              title={t('sidebar.newTaskInProject')}
                              className="flex h-6 w-6 items-center justify-center rounded text-ink-muted hover:text-ink hover:bg-active"
                            >
                              <Plus className="h-3.5 w-3.5" />
                            </button>
                            <button
                              type="button"
                              onClick={(e) => {
                                e.stopPropagation();
                                confirmDeleteProject(hostId, ws.id, ws.name);
                              }}
                              title={t('common.delete')}
                              className="flex h-6 w-6 items-center justify-center rounded text-ink-muted hover:text-rose-400 hover:bg-active"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          </div>
                        </div>
                      </ContextMenuTrigger>
                      <ContextMenuContent>
                        {isLocal && (
                          <ContextMenuItem
                            onClick={() => void handleOpenProjectFolder(hostId, ws.id)}
                          >
                            <FolderOpen className="h-4 w-4 text-ink-muted" />
                            <span>{t('sidebar.openFolder')}</span>
                          </ContextMenuItem>
                        )}
                        <ContextMenuItem
                          onClick={() => handleNewProjectConversation(hostId, ws.id)}
                        >
                          <Plus className="h-4 w-4 text-ink-muted" />
                          <span>{t('sidebar.newTaskInProject')}</span>
                        </ContextMenuItem>
                        {isLocal && (
                          <>
                            <ContextMenuItem
                              onClick={() =>
                                void switchActiveHost(LOCAL_HOST_ID).then(() =>
                                  openLANRoomModal('create', ws.id)
                                )
                              }
                            >
                              <Users className="h-4 w-4 text-amber-500" />
                              <span>{t('lanRoom.startInProject')}</span>
                            </ContextMenuItem>
                            <ContextMenuItem
                              onClick={() =>
                                void switchActiveHost(LOCAL_HOST_ID).then(() =>
                                  openLANRoomModal('join', ws.id)
                                )
                              }
                            >
                              <Users className="h-4 w-4 text-ink-muted" />
                              <span>{t('lanRoom.joinInProject')}</span>
                            </ContextMenuItem>
                          </>
                        )}
                        <ContextMenuItem
                          onClick={() => void handleOpenProjectSettings(hostId, ws.id, wsSessions)}
                        >
                          <Settings2 className="h-4 w-4 text-ink-muted" />
                          <span>{t('sidebar.openProjectSettings')}</span>
                        </ContextMenuItem>
                        <ContextMenuSeparator />
                        <ContextMenuItem
                          onClick={() => confirmDeleteProject(hostId, ws.id, ws.name)}
                          className="text-rose-500 focus:text-rose-500 dark:text-rose-400 dark:focus:text-rose-300"
                        >
                          <Trash2 className="h-4 w-4" />
                          <span>{t('sidebar.deleteProject')}</span>
                        </ContextMenuItem>
                      </ContextMenuContent>
                    </ContextMenu>

                    {!collapsed && (
                      <div className="owl-collapse-enter space-y-0.5">
                        {wsSessions.length === 0 ? (
                          <button
                            type="button"
                            onClick={() => handleNewProjectConversation(hostId, ws.id)}
                            className="flex h-7 w-full items-center rounded-lg pl-5 pr-2.5 text-left text-xs text-ink-muted hover:bg-hover hover:text-ink-secondary transition-colors"
                          >
                            + {t('sidebar.newTaskInProject')}
                          </button>
                        ) : (
                          wsSessions.map((sess) => renderSessionRow(sess, true))
                        )}
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </section>

        {/* Direct Chats Section */}
        {(!compactSubheaders || chatSessions.length > 0) && (
          <section className="space-y-1">
            <div className="flex items-center justify-between px-2 py-0.5">
              <span
                onClick={() => toggleGroup(chatCollapseKey)}
                className="text-xs font-medium text-ink-muted tracking-wide cursor-pointer hover:text-ink-secondary transition-colors"
              >
                {t('sidebar.directChats')}
              </span>
              <button
                type="button"
                onClick={() => handleQuickNewConversation(hostId)}
                title={t('sidebar.newConversation')}
                className="rounded-md p-1 text-ink-muted hover:text-ink hover:bg-hover transition-colors"
              >
                <Plus className="h-3.5 w-3.5" />
              </button>
            </div>

            {!collapsedGroups[chatCollapseKey] && (
              <div className="owl-collapse-enter space-y-0.5">
                {chatSessions.length === 0 ? (
                  <p className="px-2.5 py-2 text-xs text-ink-muted">
                    {t('sidebar.noDirectChats')}
                  </p>
                ) : (
                  chatSessions.map((sess) => renderSessionRow(sess, false))
                )}
              </div>
            )}
          </section>
        )}
      </div>
    );
  };

  const renderRemoteHostGroup = (host: RemoteHostView) => {
    const groupKey = `host:${host.id}`;
    const collapsed = Boolean(collapsedGroups[groupKey]);
    const isActiveHost = activeHostId === host.id;
    const data = getHostTreeData(host.id);
    const osTag = formatShortOS(host.platform);
    const pendingCount = data.pendingApprovals.filter((a) => a.status === 'pending').length;

    const dotClass = !host.enabled
      ? 'bg-ink-faint'
      : host.status === 'live'
      ? 'bg-emerald-500'
      : host.status === 'connecting'
      ? 'bg-amber-500 animate-pulse'
      : host.status === 'refused'
      ? 'bg-rose-500'
      : 'bg-amber-500';

    const statusLabel = !host.enabled
      ? t('hosts.statusDisabled')
      : host.status === 'live'
      ? t('hosts.statusLive')
      : host.status === 'connecting'
      ? t('hosts.statusConnecting')
      : host.status === 'refused'
      ? t('hosts.statusRefused')
      : t('hosts.statusUnverifiable');

    return (
      <div
        key={host.id}
        className={`rounded-xl border transition-colors ${
          isActiveHost
            ? 'border-amber-500/35 bg-elevated/45'
            : 'border-hairline/70 bg-canvas/30'
        }`}
      >
        <div
          onClick={() => toggleGroup(groupKey)}
          title={`${host.name} · ${statusLabel} (${host.base_url})`}
          className="group flex h-8 items-center gap-1.5 rounded-t-xl px-2 cursor-pointer hover:bg-hover/70 transition-colors"
        >
          {collapsed ? (
            <ChevronRight className="h-3.5 w-3.5 text-ink-muted shrink-0" />
          ) : (
            <ChevronDown className="h-3.5 w-3.5 text-ink-muted shrink-0" />
          )}
          <span className="relative inline-flex items-center shrink-0">
            <Monitor className="h-3.5 w-3.5 text-ink-secondary" />
            <span
              className={`absolute -right-0.5 -bottom-0.5 h-1.5 w-1.5 rounded-full ring-1 ring-sidebar ${dotClass}`}
            />
          </span>
          <span className="truncate flex-1 text-xs font-semibold text-ink">{host.name}</span>
          {osTag && (
            <span className="rounded bg-sidebar px-1 py-0.5 text-[10px] font-mono text-ink-muted shrink-0 group-hover:hidden">
              {osTag}
            </span>
          )}
          {pendingCount > 0 && (
            <span
              title={t('sidebar.statusWaitingApproval')}
              className="inline-flex h-4 min-w-[16px] items-center justify-center rounded-full bg-amber-500/20 px-1 text-[10px] font-semibold text-amber-600 dark:text-amber-300 tabular-nums shrink-0"
            >
              {pendingCount}
            </span>
          )}
          <div className="hidden group-hover:flex items-center gap-0.5 shrink-0">
            <button
              type="button"
              onClick={(e) => {
                e.stopPropagation();
                setProbingHostId(host.id);
                void probeRemoteHost(host.id).finally(() => setProbingHostId(null));
              }}
              title={t('hosts.probeBtn')}
              className="flex h-5 w-5 items-center justify-center rounded text-ink-muted hover:text-ink hover:bg-active"
            >
              <RefreshCw
                className={`h-3 w-3 ${
                  probingHostId === host.id || data.loading ? 'animate-spin' : ''
                }`}
              />
            </button>
            {host.enabled && host.status === 'live' && (
              <>
                <button
                  type="button"
                  onClick={(e) => {
                    e.stopPropagation();
                    openNewProjectDialog(host.id);
                  }}
                  title={t('sidebar.createProject')}
                  className="flex h-5 w-5 items-center justify-center rounded text-ink-muted hover:text-ink hover:bg-active"
                >
                  <FolderPlus className="h-3 w-3" />
                </button>
                <button
                  type="button"
                  onClick={(e) => {
                    e.stopPropagation();
                    handleQuickNewConversation(host.id);
                  }}
                  title={t('sidebar.newConversation')}
                  className="flex h-5 w-5 items-center justify-center rounded text-ink-muted hover:text-ink hover:bg-active"
                >
                  <Plus className="h-3 w-3" />
                </button>
              </>
            )}
          </div>
        </div>

        {!collapsed && (
          <div className="px-1.5 pb-2 pt-1 space-y-1.5">
            {!host.enabled ? (
              <div className="flex items-center justify-between gap-2 rounded-lg bg-sidebar/70 px-2.5 py-1.5 text-[11px] text-ink-muted">
                <span>{t('hosts.sidebarDisabledHint')}</span>
                <button
                  type="button"
                  onClick={() => openSettingsTab('remote_hosts')}
                  className="text-ink-secondary hover:text-ink underline-offset-2 hover:underline shrink-0"
                >
                  {t('hosts.sidebarOpenSettings')}
                </button>
              </div>
            ) : host.status === 'refused' ? (
              <div className="flex items-center justify-between gap-2 rounded-lg border border-rose-500/25 bg-rose-500/8 px-2.5 py-1.5 text-[11px] text-rose-600 dark:text-rose-400">
                <span className="inline-flex items-center gap-1 min-w-0 truncate">
                  <ShieldAlert className="h-3 w-3 shrink-0" />
                  <span className="truncate">{t('hosts.sidebarRefusedHint')}</span>
                </span>
                <button
                  type="button"
                  onClick={() => openSettingsTab('remote_hosts')}
                  className="shrink-0 font-medium hover:underline"
                >
                  {t('hosts.sidebarOpenSettings')}
                </button>
              </div>
            ) : host.status === 'unverifiable' ? (
              <div className="flex items-center justify-between gap-2 rounded-lg border border-amber-500/25 bg-amber-500/8 px-2.5 py-1.5 text-[11px] text-amber-700 dark:text-amber-300">
                <span className="inline-flex items-center gap-1 min-w-0 truncate">
                  <AlertTriangle className="h-3 w-3 shrink-0" />
                  <span className="truncate">{t('hosts.sidebarUnverifiableHint')}</span>
                </span>
                <button
                  type="button"
                  onClick={() => {
                    setProbingHostId(host.id);
                    void probeRemoteHost(host.id).finally(() => setProbingHostId(null));
                  }}
                  className="shrink-0 font-medium hover:underline"
                >
                  {t('hosts.sidebarReconnect')}
                </button>
              </div>
            ) : null}

            {(host.enabled || data.workspaces.length > 0 || data.sessions.length > 0) &&
              renderHostTree(data, true)}
          </div>
        )}
      </div>
    );
  };

  const localTreeData = getHostTreeData(LOCAL_HOST_ID);
  const localPendingCount = localTreeData.pendingApprovals.filter(
    (a) => a.status === 'pending'
  ).length;
  const projectDialogTargetName =
    projectDialogHostId === LOCAL_HOST_ID
      ? t('hosts.localMachine')
      : remoteHosts.find((h) => h.id === projectDialogHostId)?.name ?? projectDialogHostId;
  const isProjectDialogRemote = projectDialogHostId !== LOCAL_HOST_ID;

  return (
    <aside
      style={{ width }}
      className="flex h-full shrink-0 flex-col border-r border-hairline bg-sidebar select-none"
    >
      {/* Top Search Bar + New Conversation + Add LAN Device */}
      <div className="px-2.5 pt-2.5 pb-1.5 space-y-1.5">
        <div className="relative">
          {searching ? (
            <Loader2 className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 animate-spin text-ink-muted" />
          ) : (
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-ink-muted" />
          )}
          <Input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={t('sidebar.filterPlaceholder')}
            className="h-8 pl-8 pr-7 text-xs bg-canvas rounded-lg"
          />
          {query && (
            <button
              type="button"
              onClick={() => {
                setQuery('');
                setSearchHits(null);
              }}
              aria-label={t('common.close')}
              className="absolute right-2 top-1/2 -translate-y-1/2 text-ink-muted hover:text-ink"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          )}
        </div>

        <div className="flex items-center gap-1.5">
          <Button
            variant="secondary"
            onClick={() => handleQuickNewConversation(activeHostId)}
            className="flex-1 justify-start gap-2 rounded-xl h-9 px-3 text-sm font-medium bg-elevated hover:bg-hover border-hairline"
          >
            <Plus className="h-4 w-4 text-ink-secondary" />
            <span className="truncate">{t('sidebar.newConversation')}</span>
          </Button>
          <Button
            type="button"
            variant="secondary"
            size="icon"
            onClick={() => openRemoteHostModal('add')}
            title={t('hosts.addDevice')}
            aria-label={t('hosts.addDevice')}
            className="h-9 w-9 shrink-0 rounded-xl bg-elevated hover:bg-hover border-hairline text-ink-secondary hover:text-ink"
          >
            <Monitor className="h-4 w-4" />
          </Button>
        </div>
      </div>

      {/* Scrollable Search Results OR Option B Unified Multi-Device Tree */}
      <div className="flex-1 overflow-y-auto px-2 py-1.5 space-y-2.5">
        {query.trim() ? (
          <section className="space-y-1.5">
            {searching && searchHits === null ? (
              <div className="flex items-center gap-2 px-2.5 py-4 text-xs text-ink-muted">
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
                <span>{t('sidebar.searchingConversations')}</span>
              </div>
            ) : !searchHits || searchHits.length === 0 ? (
              <p className="px-2.5 py-4 text-xs text-ink-muted text-center">
                {t('sidebar.noSearchMatches')}
              </p>
            ) : (
              <div className="space-y-1">
                {searchHits.map((hit) => {
                  const sess = hit.session;
                  const active = hit.hostId === activeHostId && sess.id === activeSessionId;
                  const hostData = getHostTreeData(hit.hostId);
                  const wsName = sess.workspace_id
                    ? hostData.workspaces.find((w) => w.id === sess.workspace_id)?.name
                    : null;
                  const rtMap = new Map(hostData.agentRuntimes.map((r) => [r.id, r]));
                  const apSet = new Set(
                    hostData.pendingApprovals
                      .filter((a) => a.status === 'pending' && a.session_id)
                      .map((a) => a.session_id)
                  );
                  const lanMap = new Map(hostData.lanRooms.map((r) => [r.anchor_session_id, r]));
                  return (
                    <div
                      key={`${hit.hostId}:${sess.id}`}
                      onClick={() => {
                        setPendingSearchJump({
                          sessionId: sess.id,
                          eventId: hit.event_id,
                          query: query.trim(),
                        });
                        void selectHostSession(hit.hostId, sess.id);
                      }}
                      className={`rounded-lg px-2.5 py-2 cursor-pointer transition-colors space-y-1 ${
                        active
                          ? 'bg-active text-ink'
                          : 'text-ink-secondary hover:bg-hover hover:text-ink'
                      }`}
                    >
                      <div className="flex items-center gap-1.5 min-w-0">
                        {renderStatusDot(sess, rtMap, apSet, lanMap)}
                        {sess.pinned && (
                          <Pin className="h-3 w-3 rotate-45 text-ink-muted shrink-0" />
                        )}
                        <span className="truncate flex-1 text-sm font-medium leading-tight">
                          {sess.title || t('sidebar.newConversation')}
                        </span>
                        <span className="text-[11px] text-ink-muted tabular-nums shrink-0">
                          {formatCompactTime(hit.matched_at || sess.updated_at)}
                        </span>
                      </div>
                      <div className="flex items-center gap-1.5 text-[11px] text-ink-muted">
                        {hasRemoteHosts && (
                          <>
                            <span className="truncate max-w-[80px] text-ink-secondary">
                              {hit.hostName ?? hostNameById.get(hit.hostId) ?? hit.hostId}
                            </span>
                            <span>·</span>
                          </>
                        )}
                        <span className="truncate max-w-[120px]">
                          {wsName ? wsName : t('sidebar.directChats')}
                        </span>
                        <span>·</span>
                        <span>
                          {hit.match_type === 'content'
                            ? t('sidebar.matchByContent')
                            : t('sidebar.matchByTitle')}
                        </span>
                      </div>
                      {hit.snippet && (
                        <p className="text-xs text-ink-muted line-clamp-2 leading-relaxed">
                          {stripMessageRefTags(hit.snippet) || hit.snippet}
                        </p>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </section>
        ) : !hasRemoteHosts ? (
          renderHostTree(localTreeData, false)
        ) : (
          /* Option B: Unified Multi-Device Tree (This Machine + Paired LAN Devices) */
          <div className="space-y-2.5">
            {/* Local Machine Group */}
            <div
              className={`rounded-xl border transition-colors ${
                activeHostId === LOCAL_HOST_ID
                  ? 'border-amber-500/35 bg-elevated/45'
                  : 'border-hairline/70 bg-canvas/30'
              }`}
            >
              <div
                onClick={() => toggleGroup(`host:${LOCAL_HOST_ID}`)}
                title={localAppInfo?.hostname || t('hosts.localMachine')}
                className="group flex h-8 items-center gap-1.5 rounded-t-xl px-2 cursor-pointer hover:bg-hover/70 transition-colors"
              >
                {collapsedGroups[`host:${LOCAL_HOST_ID}`] ? (
                  <ChevronRight className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                ) : (
                  <ChevronDown className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                )}
                <span className="relative inline-flex items-center shrink-0">
                  <Laptop className="h-3.5 w-3.5 text-amber-500" />
                  <span className="absolute -right-0.5 -bottom-0.5 h-1.5 w-1.5 rounded-full bg-emerald-500 ring-1 ring-sidebar" />
                </span>
                <span className="truncate flex-1 text-xs font-semibold text-ink">
                  {t('hosts.localMachine')}
                </span>
                {localPendingCount > 0 && activeHostId !== LOCAL_HOST_ID && (
                  <span className="inline-flex h-4 min-w-[16px] items-center justify-center rounded-full bg-amber-500/20 px-1 text-[10px] font-semibold text-amber-600 dark:text-amber-300 tabular-nums shrink-0">
                    {localPendingCount}
                  </span>
                )}
                <div className="hidden group-hover:flex items-center gap-0.5 shrink-0">
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      openNewProjectDialog(LOCAL_HOST_ID);
                    }}
                    title={t('sidebar.createProject')}
                    className="flex h-5 w-5 items-center justify-center rounded text-ink-muted hover:text-ink hover:bg-active"
                  >
                    <FolderPlus className="h-3 w-3" />
                  </button>
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      handleQuickNewConversation(LOCAL_HOST_ID);
                    }}
                    title={t('sidebar.newConversation')}
                    className="flex h-5 w-5 items-center justify-center rounded text-ink-muted hover:text-ink hover:bg-active"
                  >
                    <Plus className="h-3 w-3" />
                  </button>
                </div>
              </div>
              {!collapsedGroups[`host:${LOCAL_HOST_ID}`] && (
                <div className="px-1.5 pb-2 pt-1">
                  {renderHostTree(localTreeData, true)}
                </div>
              )}
            </div>

            {/* Paired Remote LAN Devices */}
            {remoteHosts.map((host) => renderRemoteHostGroup(host))}
          </div>
        )}
      </div>

      {/* Create Project Dialog (Native OS Picker for Local, RemoteDirPicker for Remote Hosts) */}
      <Dialog open={projectDialogOpen} onOpenChange={setProjectDialogOpen}>
        <DialogContent className="max-w-lg">
          <form onSubmit={handleCreateProject} className="space-y-4">
            <DialogHeader>
              <DialogTitle className="flex items-center gap-2">
                <span>{t('sidebar.createProjectTitle')}</span>
                {isProjectDialogRemote && (
                  <span className="inline-flex items-center gap-1 rounded-full border border-amber-500/35 bg-amber-500/12 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300">
                    <Monitor className="h-3 w-3" />
                    <span>{t('hosts.createProjectOnHost', { name: projectDialogTargetName })}</span>
                  </span>
                )}
              </DialogTitle>
              <DialogDescription>{t('sidebar.createProjectDesc')}</DialogDescription>
            </DialogHeader>

            <div className="space-y-4 pt-1">
              <div className="space-y-2">
                <div className="flex items-center justify-between">
                  <label className="text-xs font-medium text-ink-secondary">
                    {t('sidebar.projectFoldersLabel')}
                  </label>
                  {wsFolders.length > 0 && (
                    <span className="text-xs text-ink-muted">
                      {t('sidebar.selectedFoldersCount', { count: wsFolders.length })}
                    </span>
                  )}
                </div>

                {isProjectDialogRemote ? (
                  <RemoteDirPicker
                    hostId={projectDialogHostId}
                    selectedPaths={wsFolders.map((f) => f.path)}
                    onAddPath={addPickedFolderPath}
                  />
                ) : (
                  <Button
                    type="button"
                    variant="secondary"
                    disabled={pickingFolders}
                    onClick={() => void handlePickFolders()}
                    className="w-full justify-center h-10 border-dashed border-hairline-strong"
                  >
                    <FolderPlus className="h-4 w-4" />
                    <span>
                      {pickingFolders ? t('sidebar.pickingFolders') : t('sidebar.pickFoldersBtn')}
                    </span>
                  </Button>
                )}

                {wsFolders.length === 0 ? (
                  <p className="text-xs text-ink-muted">{t('sidebar.noFoldersSelected')}</p>
                ) : (
                  <div className="space-y-1.5 max-h-40 overflow-y-auto">
                    {wsFolders.map((folder, idx) => (
                      <div
                        key={folder.path}
                        className="flex items-center justify-between gap-2 rounded-lg border border-hairline bg-canvas px-3 py-2"
                      >
                        <span
                          className="font-mono text-xs text-ink truncate flex-1"
                          title={folder.path}
                        >
                          {folder.path}
                        </span>
                        <label className="inline-flex items-center gap-1.5 text-xs text-ink-secondary shrink-0">
                          <Switch
                            checked={folder.readonly}
                            onCheckedChange={(checked) =>
                              setWsFolders((prev) =>
                                prev.map((item, i) =>
                                  i === idx ? { ...item, readonly: checked } : item
                                )
                              )
                            }
                          />
                          <span>{t('sidebar.readOnlySwitch')}</span>
                        </label>
                        <button
                          type="button"
                          onClick={() =>
                            setWsFolders((prev) => prev.filter((_, i) => i !== idx))
                          }
                          className="rounded p-1 text-ink-muted hover:text-rose-400"
                        >
                          <X className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    ))}
                  </div>
                )}

                <div>
                  <button
                    type="button"
                    onClick={() => setShowManualPath((v) => !v)}
                    className="text-xs text-ink-muted hover:text-ink underline-offset-2 hover:underline"
                  >
                    {t('sidebar.manualPathToggle')}
                  </button>
                  {showManualPath && (
                    <div className="mt-2 flex items-center gap-2">
                      <Input
                        value={manualPathInput}
                        onChange={(e) => setManualPathInput(e.target.value)}
                        onKeyDown={(e) => {
                          if (e.nativeEvent.isComposing || e.keyCode === 229) return;
                          if (e.key === 'Enter') {
                            e.preventDefault();
                            handleAddManualPath();
                          }
                        }}
                        placeholder={t('sidebar.manualPathPlaceholder')}
                        className="font-mono text-xs h-8"
                      />
                      <Button
                        type="button"
                        variant="secondary"
                        size="sm"
                        onClick={handleAddManualPath}
                      >
                        {t('sidebar.addPathBtn')}
                      </Button>
                    </div>
                  )}
                </div>
              </div>

              <div className="space-y-1.5">
                <label className="block text-xs font-medium text-ink-secondary">
                  {t('sidebar.projectNameLabel')}
                </label>
                <Input
                  required
                  value={wsName}
                  onChange={(e) => setWsName(e.target.value)}
                  placeholder={t('sidebar.projectNamePlaceholder')}
                />
              </div>

              <div className="space-y-1.5">
                <label className="block text-xs font-medium text-ink-secondary">
                  {t('sidebar.projectDescLabel')}
                </label>
                <Input
                  value={wsDesc}
                  onChange={(e) => setWsDesc(e.target.value)}
                  placeholder={t('sidebar.projectDescPlaceholder')}
                />
              </div>

              <div className="space-y-1.5">
                <label className="block text-xs font-medium text-ink-secondary">
                  {t('details.workspaceMemoryTitle')}
                </label>
                <SimpleSelect
                  value={wsStorageMode}
                  onValueChange={(v) => setWsStorageMode(v as MemoryStorageMode)}
                  options={[
                    { value: 'app_data', label: t('details.storageModeAppData') },
                    { value: 'workspace_dot_owl', label: t('details.storageModeDotOwl') },
                  ]}
                />
              </div>
            </div>

            <DialogFooter>
              <Button
                type="button"
                variant="secondary"
                onClick={() => setProjectDialogOpen(false)}
              >
                {t('common.cancel')}
              </Button>
              <Button type="submit" disabled={creatingProject}>
                {creatingProject ? t('common.creating') : t('common.create')}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Rename Session Dialog */}
      <Dialog
        open={Boolean(renameTarget)}
        onOpenChange={(open) => {
          if (!open) {
            setRenameTarget(null);
            setRenameDraft('');
          }
        }}
      >
        <DialogContent className="max-w-sm">
          <form onSubmit={handleConfirmRename} className="space-y-4">
            <DialogHeader>
              <DialogTitle>{t('sidebar.renameSessionTitle')}</DialogTitle>
            </DialogHeader>
            <Input
              autoFocus
              required
              value={renameDraft}
              onChange={(e) => setRenameDraft(e.target.value)}
              onFocus={(e) => e.currentTarget.select()}
              onKeyDown={(e) => {
                if (e.nativeEvent.isComposing || e.keyCode === 229) return;
              }}
              placeholder={t('chat.renamePlaceholder')}
            />
            <DialogFooter>
              <Button
                type="button"
                variant="secondary"
                onClick={() => {
                  setRenameTarget(null);
                  setRenameDraft('');
                }}
              >
                {t('common.cancel')}
              </Button>
              <Button type="submit" disabled={renaming || !renameDraft.trim()}>
                {renaming ? t('common.saving') : t('common.save')}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </aside>
  );
};
