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
} from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type { MemoryStorageMode, Session, SessionSearchHit } from '../types/owl';
import { basename, formatCompactTime } from '../utils/format';
import { stripMessageRefTags } from '../utils/messageRefs';
import { RuntimeBrandIcon } from './RuntimeBrandIcon';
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

const PROJECT_DRAG_LONG_PRESS_MS = 220;

export const SessionSidebar: React.FC<SessionSidebarProps> = ({ width = 272 }) => {
  const { t } = useTranslation();
  const workspaces = useOwlStore((s) => s.workspaces);
  const sessions = useOwlStore((s) => s.sessions);
  const agentRuntimes = useOwlStore((s) => s.agentRuntimes);
  const lanRooms = useOwlStore((s) => s.lanRooms);
  const openLANRoomModal = useOwlStore((s) => s.openLANRoomModal);
  const pendingApprovals = useOwlStore((s) => s.pendingApprovals);
  const activeSessionId = useOwlStore((s) => s.activeSessionId);
  const selectSession = useOwlStore((s) => s.selectSession);
  const startDraftSession = useOwlStore((s) => s.startDraftSession);
  const renameSession = useOwlStore((s) => s.renameSession);
  const toggleSessionPinned = useOwlStore((s) => s.toggleSessionPinned);
  const deleteSession = useOwlStore((s) => s.deleteSession);
  const refreshWorkspaces = useOwlStore((s) => s.refreshWorkspaces);
  const reorderWorkspaces = useOwlStore((s) => s.reorderWorkspaces);
  const refreshSessions = useOwlStore((s) => s.refreshSessions);
  const revealWorkspaceSettings = useOwlStore((s) => s.revealWorkspaceSettings);
  const setPendingSearchJump = useOwlStore((s) => s.setPendingSearchJump);
  const pushToast = useOwlStore((s) => s.pushToast);
  const openModal = useOwlStore((s) => s.openModal);

  const [query, setQuery] = useState('');
  const [searchHits, setSearchHits] = useState<SessionSearchHit[] | null>(null);
  const [searching, setSearching] = useState(false);
  const [collapsedGroups, setCollapsedGroups] = useState<Record<string, boolean>>({});

  // Long-press drag-to-reorder state for project workspaces
  const [draggingWsId, setDraggingWsId] = useState<string | null>(null);
  const [dragOrderIds, setDragOrderIds] = useState<string[] | null>(null);
  const dragOrderRef = useRef<string[] | null>(null);
  const wsLongPressTimerRef = useRef<number | null>(null);
  const wsPressOriginRef = useRef<{ x: number; y: number; id: string } | null>(null);
  const suppressWsClickRef = useRef(false);
  const wsRowRefs = useRef<Record<string, HTMLDivElement | null>>({});

  // Rename Session Dialog state (from right-click context menu)
  const [renameTarget, setRenameTarget] = useState<Session | null>(null);
  const [renameDraft, setRenameDraft] = useState('');
  const [renaming, setRenaming] = useState(false);

  const openRenameDialog = (sess: Session) => {
    setRenameTarget(sess);
    setRenameDraft(sess.title || '');
  };

  const handleConfirmRename = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!renameTarget) return;
    const nextTitle = renameDraft.trim();
    if (!nextTitle) return;
    setRenaming(true);
    try {
      await renameSession(renameTarget.id, nextTitle);
      setRenameTarget(null);
      setRenameDraft('');
    } finally {
      setRenaming(false);
    }
  };

  // Create Project Dialog state
  const [projectDialogOpen, setProjectDialogOpen] = useState(false);
  const [wsName, setWsName] = useState('');
  const [wsDesc, setWsDesc] = useState('');
  const [wsFolders, setWsFolders] = useState<PendingFolder[]>([]);
  const [wsStorageMode, setWsStorageMode] = useState<MemoryStorageMode>('app_data');
  const [pickingFolders, setPickingFolders] = useState(false);
  const [showManualPath, setShowManualPath] = useState(false);
  const [manualPathInput, setManualPathInput] = useState('');
  const [creatingProject, setCreatingProject] = useState(false);

  const toggleGroup = (key: string) => {
    setCollapsedGroups((prev) => ({ ...prev, [key]: !prev[key] }));
  };

  const pendingApprovalSessionIds = useMemo(() => {
    const set = new Set<string>();
    for (const ap of pendingApprovals) {
      if (ap.status === 'pending' && ap.session_id) {
        set.add(ap.session_id);
      }
    }
    return set;
  }, [pendingApprovals]);

  const workspaceNameById = useMemo(() => {
    const map = new Map<string, string>();
    for (const ws of workspaces) {
      map.set(ws.id, ws.name);
    }
    return map;
  }, [workspaces]);

  // Debounced full-text search across both session titles and conversation message contents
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
      void owlApi
        .searchSessions(trimmed, 30)
        .then((hits) => {
          if (!cancelled) {
            setSearchHits(hits);
            setSearching(false);
          }
        })
        .catch(() => {
          if (!cancelled) {
            const lower = trimmed.toLowerCase();
            const fallback: SessionSearchHit[] = sessions
              .filter(
                (s) =>
                  !s.parent_session_id &&
                  (s.title.toLowerCase().includes(lower) || s.id.toLowerCase().includes(lower))
              )
              .map((s) => ({
                session: s,
                match_type: 'title',
                matched_at: s.updated_at,
              }));
            setSearchHits(fallback);
            setSearching(false);
          }
        });
    }, 180);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [query]);

  const sortSessionsPinnedFirst = (a: Session, b: Session): number => {
    const aPin = a.pinned ? 1 : 0;
    const bPin = b.pinned ? 1 : 0;
    if (aPin !== bPin) return bPin - aPin;
    if (aPin === 1 && (a.pinned_at ?? 0) !== (b.pinned_at ?? 0)) {
      return (b.pinned_at ?? 0) - (a.pinned_at ?? 0);
    }
    return b.updated_at - a.updated_at;
  };

  const rootSessions = useMemo(
    () => sessions.filter((s) => !s.parent_session_id).sort(sortSessionsPinnedFirst),
    [sessions]
  );

  const chatSessions = useMemo(
    () => rootSessions.filter((s) => s.mode === 'chat' || !s.workspace_id),
    [rootSessions]
  );

  const sessionsByWs = useMemo(() => {
    const map: Record<string, Session[]> = {};
    for (const s of rootSessions) {
      if (s.workspace_id) {
        if (!map[s.workspace_id]) map[s.workspace_id] = [];
        map[s.workspace_id].push(s);
      }
    }
    return map;
  }, [rootSessions]);

  const runtimeById = useMemo(() => {
    const map = new Map<string, (typeof agentRuntimes)[number]>();
    for (const rt of agentRuntimes) {
      map.set(rt.id, rt);
    }
    return map;
  }, [agentRuntimes]);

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

  const orderedWorkspaces = useMemo(() => {
    if (!dragOrderIds) return workspaces;
    const byId = new Map(workspaces.map((w) => [w.id, w]));
    const list = dragOrderIds
      .map((id) => byId.get(id))
      .filter((w): w is (typeof workspaces)[number] => Boolean(w));
    for (const w of workspaces) {
      if (!dragOrderIds.includes(w.id)) {
        list.push(w);
      }
    }
    return list;
  }, [workspaces, dragOrderIds]);

  useEffect(() => {
    if (!draggingWsId) return;

    document.body.style.cursor = 'grabbing';
    document.body.style.userSelect = 'none';

    const handleWindowPointerMove = (e: PointerEvent) => {
      const currentOrder = dragOrderRef.current;
      if (!currentOrder || currentOrder.length < 2) return;

      let closestId: string | null = null;
      let closestDist = Infinity;
      for (const id of currentOrder) {
        const el = wsRowRefs.current[id];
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
      const originalOrder = workspaces.map((w) => w.id);
      const changed =
        finalOrder &&
        finalOrder.length === originalOrder.length &&
        finalOrder.some((id, idx) => id !== originalOrder[idx]);

      setDraggingWsId(null);
      setDragOrderIds(null);
      dragOrderRef.current = null;
      document.body.style.cursor = '';
      document.body.style.userSelect = '';

      if (changed && finalOrder) {
        void reorderWorkspaces(finalOrder);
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
  }, [draggingWsId, workspaces, reorderWorkspaces]);

  const handleWsPointerDown = (wsId: string, e: React.PointerEvent<HTMLDivElement>) => {
    if (e.button !== 0 || workspaces.length < 2) return;
    // Ignore pointer downs originating inside action buttons
    if ((e.target as HTMLElement)?.closest('button')) return;
    cancelWsLongPress();
    wsPressOriginRef.current = { x: e.clientX, y: e.clientY, id: wsId };
    wsLongPressTimerRef.current = window.setTimeout(() => {
      wsLongPressTimerRef.current = null;
      suppressWsClickRef.current = true;
      const initialIds = workspaces.map((w) => w.id);
      dragOrderRef.current = initialIds;
      setDragOrderIds(initialIds);
      setDraggingWsId(wsId);
    }, PROJECT_DRAG_LONG_PRESS_MS);
  };

  const handleWsPointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
    if (draggingWsId || !wsPressOriginRef.current) return;
    const dx = e.clientX - wsPressOriginRef.current.x;
    const dy = e.clientY - wsPressOriginRef.current.y;
    if (Math.hypot(dx, dy) > 6) {
      cancelWsLongPress();
    }
  };

  const handleWsPointerUp = () => {
    cancelWsLongPress();
  };

  const filteredWorkspaces = orderedWorkspaces;

  const handleQuickNewConversation = () => {
    startDraftSession({ mode: 'chat' });
  };

  const handleNewProjectConversation = (workspaceId: string) => {
    startDraftSession({ mode: 'task', workspace_id: workspaceId });
  };

  const handleOpenProjectFolder = async (workspaceId: string) => {
    try {
      await owlApi.openWorkspaceFolder(workspaceId);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('sidebar.openFolderFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleOpenProjectSettings = async (workspaceId: string) => {
    const wsSessions = sessionsByWs[workspaceId] ?? [];
    const current = sessions.find((s) => s.id === activeSessionId);
    if (!current || current.workspace_id !== workspaceId) {
      if (wsSessions.length > 0) {
        await selectSession(wsSessions[0].id);
      } else {
        startDraftSession({ mode: 'task', workspace_id: workspaceId });
      }
    }
    revealWorkspaceSettings();
  };

  const openNewProjectDialog = () => {
    setWsName('');
    setWsDesc('');
    setWsFolders([]);
    setWsStorageMode('app_data');
    setShowManualPath(false);
    setManualPathInput('');
    setProjectDialogOpen(true);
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
    if (!wsFolders.some((f) => f.path === p)) {
      setWsFolders((prev) => [...prev, { path: p, readonly: false }]);
      if (!wsName.trim()) {
        const inferred = basename(p);
        if (inferred) setWsName(inferred);
      }
    }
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
      const ws = await owlApi.createWorkspace({
        name: wsName.trim(),
        description: wsDesc.trim(),
        paths: wsFolders,
        memory_enabled: true,
        memory_storage_mode: wsStorageMode,
      });
      await refreshWorkspaces();
      setProjectDialogOpen(false);
      pushToast({ level: 'success', title: t('sidebar.projectCreated'), description: ws.name });
      // Enter a clean project-scoped draft conversation without creating an empty sidebar row yet
      startDraftSession({ mode: 'task', workspace_id: ws.id });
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

  const confirmDeleteSession = (sess: Session) => {
    openModal({
      title: t('sidebar.deleteSessionTitle'),
      body: t('sidebar.deleteSessionBody', { title: sess.title || t('sidebar.newConversation') }),
      confirmLabel: t('common.delete'),
      cancelLabel: t('common.cancel'),
      danger: true,
      onConfirm: () => {
        void deleteSession(sess.id);
      },
    });
  };

  const confirmDeleteProject = (wsId: string, wsTitle: string) => {
    openModal({
      title: t('sidebar.deleteProjectTitle'),
      body: t('sidebar.deleteProjectBody', { name: wsTitle }),
      confirmLabel: t('common.delete'),
      cancelLabel: t('common.cancel'),
      danger: true,
      onConfirm: () => {
        void owlApi
          .deleteWorkspace(wsId)
          .then(async () => {
            await Promise.all([refreshWorkspaces(), refreshSessions()]);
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

  const lanRoomBySessionId = useMemo(() => {
    const map = new Map<string, (typeof lanRooms)[number]>();
    for (const r of lanRooms) {
      map.set(r.session_id, r);
    }
    return map;
  }, [lanRooms]);

  const renderStatusDot = (sess: Session) => {
    if (sess.session_kind === 'lan_group') {
      const room = lanRoomBySessionId.get(sess.id);
      const isEnded = room?.status === 'ended';
      const isOnline = room?.status === 'active' && room?.connected;
      return (
        <span className="relative inline-flex items-center shrink-0" title={t('lanRoom.sidebarBadge')}>
          <Users className={`h-3.5 w-3.5 ${isEnded ? 'text-ink-faint' : 'text-amber-500'}`} />
          <span
            className={`absolute -right-0.5 -bottom-0.5 h-1.5 w-1.5 rounded-full ${
              isEnded
                ? 'bg-ink-faint'
                : isOnline
                ? 'bg-emerald-500'
                : 'bg-amber-500'
            }`}
          />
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
      : '';
    const statusHint = waiting
      ? t('sidebar.statusWaitingApproval')
      : sess.status === 'running'
      ? t('sidebar.statusRunning')
      : sess.status === 'error'
      ? t('sidebar.statusError')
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

  const renderSessionRow = (sess: Session, indented = false) => {
    const active = sess.id === activeSessionId;
    const pinned = Boolean(sess.pinned);
    return (
      <ContextMenu key={sess.id}>
        <ContextMenuTrigger asChild>
          <div
            onClick={() => void selectSession(sess.id)}
            className={`group flex h-[29px] items-center gap-1.5 rounded-lg pr-2 text-[12.5px] cursor-pointer transition-colors duration-150 ${
              indented ? 'pl-5' : 'pl-2.5'
            } ${
              active
                ? 'bg-active text-ink font-medium'
                : 'text-ink-secondary hover:bg-hover hover:text-ink'
            }`}
          >
            {renderStatusDot(sess)}
            <span className="truncate flex-1 leading-none" title={sess.title}>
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
                    void toggleSessionPinned(sess.id, !pinned);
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
                    confirmDeleteSession(sess);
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
          <ContextMenuItem onClick={() => openRenameDialog(sess)}>
            <Pencil className="h-4 w-4 text-ink-muted" />
            <span>{t('sidebar.renameSession')}</span>
          </ContextMenuItem>
          <ContextMenuItem onClick={() => void toggleSessionPinned(sess.id, !pinned)}>
            {pinned ? (
              <PinOff className="h-4 w-4 text-ink-muted" />
            ) : (
              <Pin className="h-4 w-4 text-ink-muted" />
            )}
            <span>{pinned ? t('sidebar.unpinSession') : t('sidebar.pinSession')}</span>
          </ContextMenuItem>
          <ContextMenuSeparator />
          <ContextMenuItem
            onClick={() => confirmDeleteSession(sess)}
            className="text-rose-500 focus:text-rose-500 dark:text-rose-400 dark:focus:text-rose-300"
          >
            <Trash2 className="h-4 w-4" />
            <span>{t('common.delete')}</span>
          </ContextMenuItem>
        </ContextMenuContent>
      </ContextMenu>
    );
  };

  return (
    <aside
      style={{ width }}
      className="flex h-full shrink-0 flex-col border-r border-hairline bg-sidebar select-none"
    >
      {/* Top Search Bar (Titles + Conversation Content) ABOVE + New Conversation */}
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

        <Button
          variant="secondary"
          onClick={() => void handleQuickNewConversation()}
          className="w-full justify-start gap-2 rounded-xl h-9 px-3 text-sm font-medium bg-elevated hover:bg-hover border-hairline"
        >
          <Plus className="h-4 w-4 text-ink-secondary" />
          <span>{t('sidebar.newConversation')}</span>
        </Button>
      </div>

      {/* Scrollable Search Results OR Projects -> Conversations Tree + Direct Chats */}
      <div className="flex-1 overflow-y-auto px-2 py-1.5 space-y-3">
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
                  const active = sess.id === activeSessionId;
                  const wsName = sess.workspace_id
                    ? workspaceNameById.get(sess.workspace_id)
                    : null;
                  return (
                    <div
                      key={sess.id}
                      onClick={() => {
                        setPendingSearchJump({
                          sessionId: sess.id,
                          eventId: hit.event_id,
                          query: query.trim(),
                        });
                        void selectSession(sess.id);
                      }}
                      className={`rounded-lg px-2.5 py-2 cursor-pointer transition-colors space-y-1 ${
                        active
                          ? 'bg-active text-ink'
                          : 'text-ink-secondary hover:bg-hover hover:text-ink'
                      }`}
                    >
                      <div className="flex items-center gap-1.5 min-w-0">
                        {renderStatusDot(sess)}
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
                        <span className="truncate max-w-[130px]">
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
        ) : (
          <>
        {/* Projects Section */}
        <section className="space-y-1">
          <div className="flex items-center justify-between px-2 py-0.5">
            <span className="text-xs font-medium text-ink-muted tracking-wide">
              {t('sidebar.projects')}
            </span>
            <button
              type="button"
              onClick={openNewProjectDialog}
              title={t('sidebar.createProject')}
              className="rounded-md p-1 text-ink-muted hover:text-ink hover:bg-hover transition-colors"
            >
              <FolderPlus className="h-3.5 w-3.5" />
            </button>
          </div>

          {filteredWorkspaces.length === 0 ? (
            <button
              type="button"
              onClick={openNewProjectDialog}
              className="w-full rounded-xl border border-dashed border-hairline px-3 py-3 text-center text-xs text-ink-muted hover:border-hairline-strong hover:text-ink-secondary transition-colors"
            >
              {t('sidebar.noProjects')}
            </button>
          ) : (
            <div className="space-y-1">
              {filteredWorkspaces.map((ws) => {
                const wsKey = `ws:${ws.id}`;
                const collapsed = Boolean(collapsedGroups[wsKey]) || Boolean(draggingWsId);
                const wsSessions = sessionsByWs[ws.id] ?? [];
                const isDraggingThis = draggingWsId === ws.id;

                return (
                  <div
                    key={ws.id}
                    ref={(el) => {
                      wsRowRefs.current[ws.id] = el;
                    }}
                    className={`space-y-0.5 rounded-lg transition-all duration-150 ${
                      isDraggingThis
                        ? 'ring-1 ring-amber-500/60 bg-amber-500/10 shadow-sm'
                        : draggingWsId
                        ? 'opacity-80'
                        : ''
                    }`}
                  >
                    <ContextMenu>
                      <ContextMenuTrigger asChild>
                        <div
                          onPointerDown={(e) => handleWsPointerDown(ws.id, e)}
                          onPointerMove={handleWsPointerMove}
                          onPointerUp={handleWsPointerUp}
                          onPointerCancel={handleWsPointerUp}
                          onClick={() => {
                            if (suppressWsClickRef.current) return;
                            toggleGroup(wsKey);
                          }}
                          title={
                            workspaces.length > 1 ? t('sidebar.projectLongPressDragHint') : undefined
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
                          <span className="truncate flex-1 font-semibold leading-none">
                            {ws.name}
                          </span>
                          <div className="flex items-center gap-0.5 shrink-0 opacity-0 pointer-events-none group-hover:opacity-100 group-hover:pointer-events-auto focus-within:opacity-100 focus-within:pointer-events-auto transition-opacity">
                            <button
                              type="button"
                              onClick={(e) => {
                                e.stopPropagation();
                                openLANRoomModal('create', ws.id);
                              }}
                              title={t('lanRoom.startInProject')}
                              className="flex h-6 w-6 items-center justify-center rounded text-ink-muted hover:text-amber-500 hover:bg-active"
                            >
                              <Users className="h-3.5 w-3.5" />
                            </button>
                            <button
                              type="button"
                              onClick={(e) => {
                                e.stopPropagation();
                                void handleNewProjectConversation(ws.id);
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
                                confirmDeleteProject(ws.id, ws.name);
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
                        <ContextMenuItem onClick={() => void handleOpenProjectFolder(ws.id)}>
                          <FolderOpen className="h-4 w-4 text-ink-muted" />
                          <span>{t('sidebar.openFolder')}</span>
                        </ContextMenuItem>
                        <ContextMenuItem onClick={() => void handleNewProjectConversation(ws.id)}>
                          <Plus className="h-4 w-4 text-ink-muted" />
                          <span>{t('sidebar.newTaskInProject')}</span>
                        </ContextMenuItem>
                        <ContextMenuItem onClick={() => openLANRoomModal('create', ws.id)}>
                          <Users className="h-4 w-4 text-amber-500" />
                          <span>{t('lanRoom.startInProject')}</span>
                        </ContextMenuItem>
                        <ContextMenuItem onClick={() => openLANRoomModal('join', ws.id)}>
                          <Users className="h-4 w-4 text-ink-muted" />
                          <span>{t('lanRoom.joinInProject')}</span>
                        </ContextMenuItem>
                        <ContextMenuItem onClick={() => void handleOpenProjectSettings(ws.id)}>
                          <Settings2 className="h-4 w-4 text-ink-muted" />
                          <span>{t('sidebar.openProjectSettings')}</span>
                        </ContextMenuItem>
                        <ContextMenuSeparator />
                        <ContextMenuItem
                          onClick={() => confirmDeleteProject(ws.id, ws.name)}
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
                            onClick={() => void handleNewProjectConversation(ws.id)}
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

        {/* Direct Chats Section (consistent header style with Projects) */}
        <section className="space-y-1">
          <div className="flex items-center justify-between px-2 py-0.5">
            <span
              onClick={() => toggleGroup('chat')}
              className="text-xs font-medium text-ink-muted tracking-wide cursor-pointer hover:text-ink-secondary transition-colors"
            >
              {t('sidebar.directChats')}
            </span>
            <button
              type="button"
              onClick={() => void handleQuickNewConversation()}
              title={t('sidebar.newConversation')}
              className="rounded-md p-1 text-ink-muted hover:text-ink hover:bg-hover transition-colors"
            >
              <Plus className="h-3.5 w-3.5" />
            </button>
          </div>

          {!collapsedGroups['chat'] && (
            <div className="owl-collapse-enter space-y-0.5">
              {chatSessions.length === 0 ? (
                <p className="px-2.5 py-2 text-xs text-ink-muted">{t('sidebar.noDirectChats')}</p>
              ) : (
                chatSessions.map((sess) => renderSessionRow(sess, false))
              )}
            </div>
          )}
        </section>
          </>
        )}
      </div>

      {/* Create Project Dialog (Native System Directory Picker) */}
      <Dialog open={projectDialogOpen} onOpenChange={setProjectDialogOpen}>
        <DialogContent className="max-w-lg">
          <form onSubmit={handleCreateProject} className="space-y-4">
            <DialogHeader>
              <DialogTitle>{t('sidebar.createProjectTitle')}</DialogTitle>
              <DialogDescription>{t('sidebar.createProjectDesc')}</DialogDescription>
            </DialogHeader>

            <div className="space-y-4 pt-1">
              {/* Native Folder Picker first — auto-fills name from selected folder */}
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
