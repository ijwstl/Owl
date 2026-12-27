import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Activity,
  Terminal,
  FileCode2,
  FolderCog,
  FolderOpen,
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
  CheckCircle2,
  XCircle,
  Ban,
  Trash2,
  Lock,
  Unlock,
  AlertTriangle,
  ArrowDownToLine,
  ArrowUpFromLine,
  ChevronDown,
  ChevronRight,
  ChevronsDownUp,
  CloudDownload,
  GitBranch,
  GitFork,
  History,
  Pencil,
  Puzzle,
  Search,
  Users,
} from 'lucide-react';
import { LOCAL_HOST_ID, owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import { useSlotEntries } from '../slots/registry';
import { SandboxedIframeView, SlotHost } from '../slots/SlotHost';
import type { MemoryStorageMode, RightPanelTab, SessionCapabilities } from '../types/owl';
import { formatDurationMs } from '../utils/format';
import { Button } from './ui/button';
import { Badge } from './ui/badge';
import { Switch } from './ui/switch';
import { Input } from './ui/input';
import { SimpleSelect } from './ui/select';
import { TerminalPanel } from './TerminalPanel';
import { WorkspaceFileTree } from './WorkspaceFileTree';
import {
  useWorkspaceVCS,
  WorkspaceVCSChangesBody,
  WorkspaceVCSHistoryBody,
} from './WorkspaceVCSPanels';
import { WorkspaceVCSDiffModal } from './WorkspaceVCSDiffModal';
import { RemoteDirPicker } from './RemoteDirPicker';
import { GroupRosterPanel } from './lanroom/GroupRosterPanel';

type ProjectPaneId = 'settings' | 'files' | 'changes' | 'history';

const PROJECT_PANE_IDS: ProjectPaneId[] = ['settings', 'files', 'changes', 'history'];
const PROJECT_PANES_STORAGE_KEY = 'owl.projectPanes.v1';
const MIN_PROJECT_PANE_PX = 84;

const DEFAULT_PANE_OPEN: Record<ProjectPaneId, boolean> = {
  settings: false,
  files: true,
  changes: true,
  history: true,
};

const DEFAULT_PANE_WEIGHTS: Record<ProjectPaneId, number> = {
  settings: 28,
  files: 42,
  changes: 24,
  history: 32,
};

function readPersistedProjectPanes(): {
  open: Record<ProjectPaneId, boolean>;
  weights: Record<ProjectPaneId, number>;
} {
  try {
    const raw = window.localStorage.getItem(PROJECT_PANES_STORAGE_KEY);
    if (!raw) return { open: { ...DEFAULT_PANE_OPEN }, weights: { ...DEFAULT_PANE_WEIGHTS } };
    const parsed = JSON.parse(raw) as {
      open?: Partial<Record<ProjectPaneId, boolean>>;
      weights?: Partial<Record<ProjectPaneId, number>>;
    };
    const open: Record<ProjectPaneId, boolean> = { ...DEFAULT_PANE_OPEN };
    const weights: Record<ProjectPaneId, number> = { ...DEFAULT_PANE_WEIGHTS };
    for (const id of PROJECT_PANE_IDS) {
      if (typeof parsed.open?.[id] === 'boolean') {
        open[id] = parsed.open[id]!;
      }
      const w = parsed.weights?.[id];
      if (typeof w === 'number' && Number.isFinite(w) && w > 1) {
        weights[id] = w;
      }
    }
    return { open, weights };
  } catch {
    return { open: { ...DEFAULT_PANE_OPEN }, weights: { ...DEFAULT_PANE_WEIGHTS } };
  }
}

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
  const selectedJobId = useOwlStore((s) => s.selectedJobId);
  const setRightPanelOpen = useOwlStore((s) => s.setRightPanelOpen);
  const setRightPanelTab = useOwlStore((s) => s.setRightPanelTab);
  const setSelectedJobId = useOwlStore((s) => s.setSelectedJobId);

  const activeSessionId = useOwlStore((s) => s.activeSessionId);
  const draftWorkspaceId = useOwlStore((s) => s.draftWorkspaceId);
  const sessions = useOwlStore((s) => s.sessions);
  const workspaces = useOwlStore((s) => s.workspaces);
  const jobsBySession = useOwlStore((s) => s.jobsBySession);
  const jobLogsById = useOwlStore((s) => s.jobLogsById);
  const terminals = useOwlStore((s) => s.terminals);
  const promptPreview = useOwlStore((s) => s.promptPreview);
  const promptPreviewLoading = useOwlStore((s) => s.promptPreviewLoading);
  const lanRoomDetailBySession = useOwlStore((s) => s.lanRoomDetailBySession);

  const loadJobLog = useOwlStore((s) => s.loadJobLog);
  const setJobNotifyMode = useOwlStore((s) => s.setJobNotifyMode);
  const killJob = useOwlStore((s) => s.killJob);
  const refreshJobs = useOwlStore((s) => s.refreshJobs);
  const loadPromptPreview = useOwlStore((s) => s.loadPromptPreview);
  const refreshWorkspaces = useOwlStore((s) => s.refreshWorkspaces);
  const setActiveAppView = useOwlStore((s) => s.setActiveAppView);
  const pushToast = useOwlStore((s) => s.pushToast);
  const workspaceSettingsRevealTick = useOwlStore((s) => s.workspaceSettingsRevealTick);
  const activeHostId = useOwlStore((s) => s.activeHostId);
  const isRemoteHost = activeHostId !== LOCAL_HOST_ID;

  const [capabilities, setCapabilities] = useState<SessionCapabilities | null>(null);
  const [capabilitiesLoading, setCapabilitiesLoading] = useState(false);
  const [reconnectingMcpId, setReconnectingMcpId] = useState<string | null>(null);

  const [nowTick, setNowTick] = useState(() => Date.now());
  const [copiedPrompt, setCopiedPrompt] = useState(false);
  const [showRawPrompt, setShowRawPrompt] = useState(false);
  const [expandedSections, setExpandedSections] = useState<Record<number, boolean>>({
    0: true,
    1: true,
  });

  const [pickingFolder, setPickingFolder] = useState(false);
  const [showRemoteDirPicker, setShowRemoteDirPicker] = useState(false);
  const [showManualPath, setShowManualPath] = useState(false);
  const [manualPathInput, setManualPathInput] = useState('');
  const [newPathReadonly, setNewPathReadonly] = useState(false);
  const [wsBusy, setWsBusy] = useState(false);
  const [editingWsMeta, setEditingWsMeta] = useState(false);
  const [wsNameDraft, setWsNameDraft] = useState('');
  const [wsDescDraft, setWsDescDraft] = useState('');

  const pluginDetailSlots = useSlotEntries('details.tabs').filter(
    (entry) => (entry.tier === 'iframe' && entry.iframe) || (entry.tier === 'declarative' && entry.declarative)
  );

  // Draggable vertical split ratio between background jobs list (top) and log output (bottom)
  const [jobsSplitRatio, setJobsSplitRatio] = useState<number>(() => {
    try {
      const raw = window.localStorage.getItem('owl.jobsSplitRatio');
      const parsed = raw ? parseFloat(raw) : NaN;
      if (!Number.isNaN(parsed)) return Math.min(0.82, Math.max(0.18, parsed));
    } catch {
      // ignore
    }
    return 0.42;
  });
  const [draggingJobsSplit, setDraggingJobsSplit] = useState(false);
  const jobsContainerRef = useRef<HTMLDivElement | null>(null);
  const logContainerRef = useRef<HTMLPreElement | null>(null);
  const stickyLogBottomRef = useRef(true);

  // VS Code-style 4-pane vertical accordion state for the Project tab
  const initialProjectPanes = useMemo(() => readPersistedProjectPanes(), []);
  const [paneOpen, setPaneOpen] = useState<Record<ProjectPaneId, boolean>>(
    initialProjectPanes.open
  );
  const [paneWeights, setPaneWeights] = useState<Record<ProjectPaneId, number>>(
    initialProjectPanes.weights
  );
  const [draggingPaneSash, setDraggingPaneSash] = useState<ProjectPaneId | null>(null);
  const paneElRefs = useRef<Record<ProjectPaneId, HTMLDivElement | null>>({
    settings: null,
    files: null,
    changes: null,
    history: null,
  });
  const paneDragStateRef = useRef<{
    upperId: ProjectPaneId;
    lowerId: ProjectPaneId;
    startY: number;
    startUpperH: number;
    startLowerH: number;
    startUpperW: number;
    startLowerW: number;
  } | null>(null);
  const paneWeightsRef = useRef(paneWeights);
  paneWeightsRef.current = paneWeights;
  const paneOpenRef = useRef(paneOpen);
  paneOpenRef.current = paneOpen;

  // Embedded WorkspaceFileTree controls hosted in the Files pane header
  const [fileTreeSearchOpen, setFileTreeSearchOpen] = useState(false);
  const [fileTreeCollapseSignal, setFileTreeCollapseSignal] = useState(0);
  const [fileTreeRefreshSignal, setFileTreeRefreshSignal] = useState(0);
  const [fileTreeLoading, setFileTreeLoading] = useState(false);

  const persistProjectPanes = useCallback(
    (nextOpen: Record<ProjectPaneId, boolean>, nextWeights: Record<ProjectPaneId, number>) => {
      try {
        window.localStorage.setItem(
          PROJECT_PANES_STORAGE_KEY,
          JSON.stringify({ open: nextOpen, weights: nextWeights })
        );
      } catch {
        // ignore storage errors
      }
    },
    []
  );

  const toggleProjectPane = useCallback(
    (id: ProjectPaneId) => {
      setPaneOpen((prev) => {
        const next = { ...prev, [id]: !prev[id] };
        persistProjectPanes(next, paneWeightsRef.current);
        return next;
      });
    },
    [persistProjectPanes]
  );

  // Auto-expand the Project Settings pane when triggered via sidebar "Project Settings" context menu
  useEffect(() => {
    if (workspaceSettingsRevealTick > 0) {
      setPaneOpen((prev) => {
        if (prev.settings) return prev;
        const next = { ...prev, settings: true };
        persistProjectPanes(next, paneWeightsRef.current);
        return next;
      });
    }
  }, [workspaceSettingsRevealTick, persistProjectPanes]);

  const activeSession = useMemo(
    () => sessions.find((s) => s.id === activeSessionId) ?? null,
    [sessions, activeSessionId]
  );

  const effectiveWorkspaceId = activeSession?.workspace_id ?? draftWorkspaceId ?? undefined;
  const activeWorkspace = useMemo(
    () =>
      effectiveWorkspaceId
        ? workspaces.find((w) => w.id === effectiveWorkspaceId) ?? null
        : null,
    [workspaces, effectiveWorkspaceId]
  );

  const vcs = useWorkspaceVCS(activeWorkspace, rightPanelOpen && rightPanelTab === 'workspace');

  useEffect(() => {
    setEditingWsMeta(false);
    setWsNameDraft(activeWorkspace?.name ?? '');
    setWsDescDraft(activeWorkspace?.description ?? '');
  }, [activeWorkspace?.id, activeWorkspace?.name, activeWorkspace?.description]);

  const handleSaveWsMeta = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeWorkspace) return;
    const nextName = wsNameDraft.trim();
    if (!nextName) return;
    setWsBusy(true);
    try {
      await owlApi.updateWorkspace(activeWorkspace.id, {
        name: nextName,
        description: wsDescDraft.trim(),
      });
      await refreshWorkspaces();
      setEditingWsMeta(false);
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
      return;
    }
    if (!selectedJobId) {
      const first = sessionJobs[0];
      setSelectedJobId(first.id);
      void loadJobLog(first.id);
    }
  }, [sessionJobs, selectedJobId, setSelectedJobId, loadJobLog]);

  const activeJobLog = selectedJobId ? jobLogsById[selectedJobId] ?? '' : '';

  useEffect(() => {
    const el = logContainerRef.current;
    if (rightPanelOpen && rightPanelTab === 'jobs' && el && stickyLogBottomRef.current) {
      el.scrollTop = el.scrollHeight;
    }
  }, [activeJobLog, rightPanelOpen, rightPanelTab]);

  const handleJobsSplitPointerDown = useCallback((e: React.PointerEvent<HTMLDivElement>) => {
    const container = jobsContainerRef.current;
    if (!container) return;
    e.preventDefault();
    e.currentTarget.setPointerCapture(e.pointerId);
    setDraggingJobsSplit(true);
    document.body.style.cursor = 'row-resize';
    document.body.style.userSelect = 'none';
  }, []);

  const handleJobsSplitPointerMove = useCallback(
    (e: React.PointerEvent<HTMLDivElement>) => {
      if (!draggingJobsSplit || !jobsContainerRef.current) return;
      const rect = jobsContainerRef.current.getBoundingClientRect();
      if (rect.height <= 0) return;
      const next = Math.min(0.82, Math.max(0.18, (e.clientY - rect.top) / rect.height));
      setJobsSplitRatio(next);
      try {
        window.localStorage.setItem('owl.jobsSplitRatio', next.toFixed(3));
      } catch {
        // ignore
      }
    },
    [draggingJobsSplit]
  );

  const handleJobsSplitPointerUp = useCallback(
    (e: React.PointerEvent<HTMLDivElement>) => {
      if (!draggingJobsSplit) return;
      setDraggingJobsSplit(false);
      document.body.style.cursor = '';
      document.body.style.userSelect = '';
      try {
        e.currentTarget.releasePointerCapture(e.pointerId);
      } catch {
        // ignore
      }
    },
    [draggingJobsSplit]
  );

  const handlePaneSashPointerDown = useCallback(
    (upperId: ProjectPaneId, lowerId: ProjectPaneId, e: React.PointerEvent<HTMLDivElement>) => {
      const upperEl = paneElRefs.current[upperId];
      const lowerEl = paneElRefs.current[lowerId];
      if (!upperEl || !lowerEl) return;
      e.preventDefault();
      e.stopPropagation();
      e.currentTarget.setPointerCapture(e.pointerId);
      const startUpperH = upperEl.getBoundingClientRect().height;
      const startLowerH = lowerEl.getBoundingClientRect().height;
      paneDragStateRef.current = {
        upperId,
        lowerId,
        startY: e.clientY,
        startUpperH,
        startLowerH,
        startUpperW: paneWeightsRef.current[upperId],
        startLowerW: paneWeightsRef.current[lowerId],
      };
      setDraggingPaneSash(lowerId);
      document.body.style.cursor = 'row-resize';
      document.body.style.userSelect = 'none';
    },
    []
  );

  const handlePaneSashPointerMove = useCallback((e: React.PointerEvent<HTMLDivElement>) => {
    const st = paneDragStateRef.current;
    if (!st) return;
    const totalH = st.startUpperH + st.startLowerH;
    if (totalH <= MIN_PROJECT_PANE_PX * 2) return;
    const deltaY = e.clientY - st.startY;
    const nextUpperH = Math.min(
      totalH - MIN_PROJECT_PANE_PX,
      Math.max(MIN_PROJECT_PANE_PX, st.startUpperH + deltaY)
    );
    const totalW = st.startUpperW + st.startLowerW;
    const nextUpperW = Math.max(4, (totalW * nextUpperH) / totalH);
    const nextLowerW = Math.max(4, totalW - nextUpperW);
    setPaneWeights((prev) => ({
      ...prev,
      [st.upperId]: nextUpperW,
      [st.lowerId]: nextLowerW,
    }));
  }, []);

  const handlePaneSashPointerUp = useCallback(
    (e: React.PointerEvent<HTMLDivElement>) => {
      if (!paneDragStateRef.current) return;
      paneDragStateRef.current = null;
      setDraggingPaneSash(null);
      document.body.style.cursor = '';
      document.body.style.userSelect = '';
      persistProjectPanes(paneOpenRef.current, paneWeightsRef.current);
      try {
        e.currentTarget.releasePointerCapture(e.pointerId);
      } catch {
        // ignore
      }
    },
    [persistProjectPanes]
  );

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

  const isGroupSession = activeSession?.session_kind === 'lan_group';
  const activeGroupDetail =
    isGroupSession && activeSessionId ? lanRoomDetailBySession[activeSessionId] : undefined;

  useEffect(() => {
    if (!isGroupSession && rightPanelTab === 'roster') {
      setRightPanelTab('workspace');
    }
  }, [isGroupSession, rightPanelTab, setRightPanelTab]);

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
    ...(isGroupSession
      ? [
          {
            id: 'roster' as RightPanelTab,
            label: t('lanRoom.tabRoster'),
            icon: <Users className="h-3.5 w-3.5" />,
            badge: activeGroupDetail?.seats.length || undefined,
          },
        ]
      : []),
    {
      id: 'jobs',
      label: t('details.tabJobs'),
      icon: <Activity className="h-3.5 w-3.5" />,
      badge: sessionJobs.filter((j) => j.status === 'running').length || undefined,
    },
    {
      id: 'terminal',
      label: t('details.tabTerminal'),
      icon: <Terminal className="h-3.5 w-3.5" />,
      badge: terminals.filter((term) => term.status === 'running').length || undefined,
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
    ...pluginDetailSlots.map((reg) => ({
      id: `plugin:${reg.id}` as RightPanelTab,
      label: reg.title || reg.iframe?.title || reg.declarative?.label || reg.pluginId,
      icon: <Puzzle className="h-3.5 w-3.5 text-sky-400" />,
    })),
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
    if (isRemoteHost) {
      setShowRemoteDirPicker((v) => !v);
      return;
    }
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

  const handleAddRemotePickedPath = async (remotePath: string) => {
    if (!activeWorkspace || !remotePath.trim()) return;
    setWsBusy(true);
    try {
      await owlApi.addWorkspacePath(activeWorkspace.id, {
        path: remotePath.trim(),
        readonly: newPathReadonly,
      });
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

  const handleOpenPathFolder = async (pathId: string) => {
    if (!activeWorkspace) return;
    if (isRemoteHost) {
      pushToast({
        level: 'info',
        title: t('hosts.openOnRemoteUnsupported'),
      });
      return;
    }
    try {
      await owlApi.openWorkspaceFolder(activeWorkspace.id, pathId);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('sidebar.openFolderFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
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
      className="owl-panel-enter-right flex h-full shrink-0 flex-col border-l border-hairline bg-panel"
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
        {/* TAB 0 (Group Chat Only): Multi-Agent Seat Roster & Participants */}
        {isGroupSession && activeSessionId && (
          <div
            className={
              rightPanelTab === 'roster'
                ? 'owl-view-enter flex h-full flex-col overflow-hidden'
                : 'hidden'
            }
          >
            <GroupRosterPanel sessionId={activeSessionId} />
          </div>
        )}

        {/* TAB 1: Background Jobs */}
        <div
          className={
            rightPanelTab === 'jobs'
              ? 'owl-view-enter flex h-full flex-col overflow-hidden'
              : 'hidden'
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
            <div ref={jobsContainerRef} className="flex flex-1 flex-col min-h-0">
              <div
                style={{ flexBasis: `${Math.round(jobsSplitRatio * 100)}%` }}
                className="min-h-[84px] shrink-0 overflow-y-auto p-2.5 space-y-2"
              >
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
                        stickyLogBottomRef.current = true;
                        void loadJobLog(job.id);
                      }}
                      className={`rounded-lg border p-3 text-xs cursor-pointer transition-colors ${
                        selected
                          ? 'border-hairline-strong bg-active'
                          : 'border-hairline bg-elevated hover:border-hairline-strong'
                      }`}
                    >
                      <div className="flex items-center gap-2">
                        {running ? (
                          <span
                            className="owl-dot-running h-2 w-2 rounded-full bg-emerald-500 shrink-0"
                            title={t('details.jobStatusRunning')}
                          />
                        ) : job.status === 'completed' ? (
                          <CheckCircle2
                            className="h-3.5 w-3.5 text-ink-muted shrink-0"
                            aria-label={t('details.jobStatusCompleted')}
                          />
                        ) : job.status === 'failed' ? (
                          <XCircle
                            className="h-3.5 w-3.5 text-rose-400 shrink-0"
                            aria-label={t('details.jobStatusFailed')}
                          />
                        ) : (
                          <Ban
                            className="h-3.5 w-3.5 text-ink-muted shrink-0"
                            aria-label={job.status}
                          />
                        )}
                        <span className="font-mono uppercase text-ink-muted">{job.job_type}</span>
                        <Badge
                          variant={
                            running
                              ? 'success'
                              : job.status === 'failed'
                              ? 'destructive'
                              : 'secondary'
                          }
                          className="text-[10px] px-1.5 py-0"
                        >
                          {running
                            ? t('details.jobStatusRunning')
                            : job.status === 'completed'
                            ? t('details.jobStatusCompleted')
                            : job.status === 'failed'
                            ? t('details.jobStatusFailed')
                            : t('details.jobStatusStopped')}
                        </Badge>
                        <span className="font-mono text-ink-muted">
                          {formatDurationMs(elapsedMs)}
                        </span>
                        {job.exit_code !== null && job.exit_code !== undefined && (
                          <Badge
                            variant={job.exit_code === 0 ? 'outline' : 'destructive'}
                            className="text-[10px] px-1.5 py-0 font-mono"
                          >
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
                          disabled={!running}
                          title={
                            running
                              ? undefined
                              : t('details.jobNotifyLockedHint')
                          }
                          onClick={(e) => {
                            e.stopPropagation();
                            if (!running) return;
                            void setJobNotifyMode(
                              job.id,
                              wakeUp ? 'notify_only' : 'wakeup_agent'
                            );
                          }}
                          className={`inline-flex items-center gap-1 text-xs transition-colors ${
                            !running
                              ? 'text-ink-muted/60 cursor-not-allowed opacity-65'
                              : wakeUp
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

              {/* Draggable Horizontal Splitter between Jobs List and Log Output */}
              <div
                role="separator"
                aria-orientation="horizontal"
                aria-label={t('details.resizeJobsSplit')}
                onPointerDown={handleJobsSplitPointerDown}
                onPointerMove={handleJobsSplitPointerMove}
                onPointerUp={handleJobsSplitPointerUp}
                onPointerCancel={handleJobsSplitPointerUp}
                className={`group relative flex h-2 shrink-0 cursor-row-resize items-center justify-center border-y border-hairline transition-colors select-none ${
                  draggingJobsSplit ? 'bg-active' : 'bg-panel hover:bg-hover'
                }`}
              >
                <span
                  className={`h-0.5 w-10 rounded-full transition-colors ${
                    draggingJobsSplit
                      ? 'bg-ink'
                      : 'bg-ink-muted/40 group-hover:bg-ink-muted'
                  }`}
                />
              </div>

              <div className="flex flex-1 flex-col min-h-[100px] bg-rail">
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
                <pre
                  ref={logContainerRef}
                  onScroll={() => {
                    const el = logContainerRef.current;
                    if (!el) return;
                    stickyLogBottomRef.current =
                      el.scrollHeight - el.scrollTop - el.clientHeight < 48;
                  }}
                  className="owl-code-surface flex-1 overflow-auto bg-[#14161a] p-3.5 font-mono text-xs leading-relaxed text-[#e6e8ec] whitespace-pre-wrap break-all select-text cursor-text"
                >
                  {activeJobLog || '…'}
                </pre>
              </div>
            </div>
          )}
        </div>

        {/* TAB 1.5: Interactive Multi-Tab Terminal */}
        <div
          className={
            rightPanelTab === 'terminal'
              ? 'owl-view-enter flex h-full flex-col overflow-hidden'
              : 'hidden'
          }
        >
          <TerminalPanel activeWorkspace={activeWorkspace} />
        </div>

        {/* TAB 2: Prompt Composition Inspector (No raw P0-P4 jargon) */}
        <div
          className={
            rightPanelTab === 'prompt'
              ? 'owl-view-enter flex h-full flex-col overflow-hidden'
              : 'hidden'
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

        {/* TAB 3: VS Code-Style 4-Pane Collapsible & Resizable Project View */}
        <div
          className={
            rightPanelTab === 'workspace'
              ? 'owl-view-enter flex h-full flex-col overflow-hidden'
              : 'hidden'
          }
        >
          {!activeWorkspace ? (
            <div className="flex flex-1 flex-col items-center justify-center text-center px-4 text-ink-muted">
              <FolderCog className="h-8 w-8 opacity-30 mb-2" />
              <p className="text-sm text-ink-secondary">{t('details.noWorkspaceBound')}</p>
            </div>
          ) : (
            (() => {
              const findPrevOpenPane = (id: ProjectPaneId): ProjectPaneId | null => {
                const idx = PROJECT_PANE_IDS.indexOf(id);
                for (let i = idx - 1; i >= 0; i--) {
                  if (paneOpen[PROJECT_PANE_IDS[i]]) return PROJECT_PANE_IDS[i];
                }
                return null;
              };

              const renderPaneSash = (paneId: ProjectPaneId) => {
                if (!paneOpen[paneId]) return null;
                const prevOpen = findPrevOpenPane(paneId);
                if (!prevOpen) return null;
                const isDragging = draggingPaneSash === paneId;
                return (
                  <div
                    role="separator"
                    aria-orientation="horizontal"
                    aria-label={t('details.resizeWorkspaceSplit')}
                    onPointerDown={(e) => handlePaneSashPointerDown(prevOpen, paneId, e)}
                    onPointerMove={handlePaneSashPointerMove}
                    onPointerUp={handlePaneSashPointerUp}
                    onPointerCancel={handlePaneSashPointerUp}
                    className={`group relative flex h-1.5 shrink-0 cursor-row-resize items-center justify-center transition-colors select-none ${
                      isDragging ? 'bg-amber-500/40' : 'bg-hairline/40 hover:bg-amber-500/30'
                    }`}
                  >
                    <span
                      className={`h-0.5 w-8 rounded-full transition-colors ${
                        isDragging
                          ? 'bg-amber-500'
                          : 'bg-ink-muted/30 group-hover:bg-amber-500/80'
                      }`}
                    />
                  </div>
                );
              };

              const openPaneCount = PROJECT_PANE_IDS.filter((id) => paneOpen[id]).length;
              const paneFlexStyle = (id: ProjectPaneId): React.CSSProperties | undefined => {
                if (!paneOpen[id]) return undefined;
                if (openPaneCount === 1) return { flex: '1 1 0%', minHeight: 0 };
                return {
                  flexGrow: paneWeights[id],
                  flexShrink: 1,
                  flexBasis: 0,
                  minHeight: MIN_PROJECT_PANE_PX,
                };
              };

              const changesCount = vcs.status?.changes.length ?? 0;

              return (
                <div className="flex flex-1 flex-col min-h-0 overflow-hidden">
                  {/* PANE 1: Project Settings */}
                  <div
                    ref={(el) => {
                      paneElRefs.current.settings = el;
                    }}
                    style={paneFlexStyle('settings')}
                    className={`flex flex-col overflow-hidden ${
                      paneOpen.settings ? '' : 'shrink-0'
                    }`}
                  >
                    <div
                      onClick={() => toggleProjectPane('settings')}
                      className="flex h-[28px] shrink-0 cursor-pointer items-center justify-between gap-1.5 border-b border-hairline-strong/70 bg-rail dark:bg-elevated px-2.5 select-none hover:bg-hover transition-colors"
                    >
                      <div className="flex items-center gap-1.5 min-w-0">
                        {paneOpen.settings ? (
                          <ChevronDown className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                        ) : (
                          <ChevronRight className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                        )}
                        <span className="text-[11px] font-semibold uppercase tracking-wider text-ink-secondary truncate">
                          {t('details.paneProjectSettings')}
                        </span>
                        <span className="truncate text-[11px] text-ink-muted">
                          {activeWorkspace.name}
                        </span>
                      </div>
                      <span className="text-[10px] font-mono text-ink-muted shrink-0">
                        {activeWorkspace.paths?.length ?? 0}
                      </span>
                    </div>

                    {paneOpen.settings && (
                      <div className="flex-1 min-h-0 overflow-y-auto bg-canvas/85 dark:bg-sidebar/40 p-3 space-y-3.5">
                        <div className="rounded-lg border border-hairline bg-elevated p-3 space-y-2">
                          {editingWsMeta ? (
                            <form onSubmit={handleSaveWsMeta} className="space-y-2.5">
                              <div className="space-y-1">
                                <label className="block text-[11px] text-ink-muted">
                                  {t('sidebar.projectNameLabel')}
                                </label>
                                <Input
                                  autoFocus
                                  required
                                  value={wsNameDraft}
                                  onChange={(e) => setWsNameDraft(e.target.value)}
                                  placeholder={t('sidebar.projectNamePlaceholder')}
                                  className="h-8 text-xs"
                                />
                              </div>
                              <div className="space-y-1">
                                <label className="block text-[11px] text-ink-muted">
                                  {t('sidebar.projectDescLabel')}
                                </label>
                                <Input
                                  value={wsDescDraft}
                                  onChange={(e) => setWsDescDraft(e.target.value)}
                                  placeholder={t('sidebar.projectDescPlaceholder')}
                                  className="h-8 text-xs"
                                />
                              </div>
                              <div className="flex items-center justify-end gap-1.5 pt-0.5">
                                <Button
                                  type="button"
                                  variant="ghost"
                                  size="sm"
                                  disabled={wsBusy}
                                  onClick={() => {
                                    setEditingWsMeta(false);
                                    setWsNameDraft(activeWorkspace.name);
                                    setWsDescDraft(activeWorkspace.description ?? '');
                                  }}
                                  className="h-7 px-2.5 text-xs"
                                >
                                  {t('common.cancel')}
                                </Button>
                                <Button
                                  type="submit"
                                  size="sm"
                                  disabled={wsBusy || !wsNameDraft.trim()}
                                  className="h-7 px-2.5 text-xs"
                                >
                                  {wsBusy ? t('common.saving') : t('common.save')}
                                </Button>
                              </div>
                            </form>
                          ) : (
                            <div className="flex items-start justify-between gap-2">
                              <div className="min-w-0 space-y-1">
                                <h4 className="text-sm font-semibold text-ink truncate">
                                  {activeWorkspace.name}
                                </h4>
                                {activeWorkspace.description && (
                                  <p className="text-xs text-ink-secondary">
                                    {activeWorkspace.description}
                                  </p>
                                )}
                              </div>
                              <button
                                type="button"
                                onClick={() => {
                                  setWsNameDraft(activeWorkspace.name);
                                  setWsDescDraft(activeWorkspace.description ?? '');
                                  setEditingWsMeta(true);
                                }}
                                title={t('details.editWorkspaceMeta')}
                                className="rounded-md p-1.5 text-ink-muted hover:bg-hover hover:text-ink transition-colors shrink-0"
                              >
                                <Pencil className="h-3.5 w-3.5" />
                              </button>
                            </div>
                          )}
                        </div>

                        {/* Mounted Folders */}
                        <div className="space-y-2">
                          <div className="flex items-center justify-between">
                            <span className="text-xs font-medium text-ink-muted">
                              {t('details.workspacePathsTitle')} ({activeWorkspace.paths?.length ?? 0})
                            </span>
                            <label className="inline-flex items-center gap-1.5 text-xs text-ink-secondary">
                              <Switch checked={newPathReadonly} onCheckedChange={setNewPathReadonly} />
                              <span>{t('common.readonly')}</span>
                            </label>
                          </div>

                          <div className="space-y-1.5">
                            {(activeWorkspace.paths ?? []).map((p) => (
                              <div
                                key={p.id}
                                className="flex items-center gap-2 rounded-lg border border-hairline bg-elevated px-2.5 py-1.5"
                              >
                                <div className="min-w-0 flex-1 space-y-0.5">
                                  <Badge variant={p.readonly ? 'warning' : 'success'}>
                                    {p.readonly ? t('common.readonly') : t('common.readwrite')}
                                  </Badge>
                                  <p className="font-mono text-xs text-ink truncate" title={p.path}>
                                    {p.path}
                                  </p>
                                </div>
                                <button
                                  type="button"
                                  onClick={() => void handleOpenPathFolder(p.id)}
                                  title={t('sidebar.openFolder')}
                                  className="p-1.5 text-ink-muted hover:text-ink rounded hover:bg-hover transition-colors"
                                >
                                  <FolderOpen className="h-3.5 w-3.5" />
                                </button>
                                <button
                                  type="button"
                                  onClick={() => void handleTogglePathReadonly(p.id, !p.readonly)}
                                  title={p.readonly ? t('common.readwrite') : t('common.readonly')}
                                  className="p-1.5 text-ink-muted hover:text-ink rounded hover:bg-hover"
                                >
                                  {p.readonly ? (
                                    <Lock className="h-3.5 w-3.5 text-amber-600 dark:text-amber-400" />
                                  ) : (
                                    <Unlock className="h-3.5 w-3.5" />
                                  )}
                                </button>
                                <button
                                  type="button"
                                  onClick={() => void handleRemovePath(p.id)}
                                  title={t('common.delete')}
                                  className="p-1.5 text-ink-muted hover:text-rose-600 dark:hover:text-rose-400 rounded hover:bg-hover"
                                >
                                  <Trash2 className="h-3.5 w-3.5" />
                                </button>
                              </div>
                            ))}
                          </div>

                          <Button
                            type="button"
                            variant="secondary"
                            size="sm"
                            disabled={pickingFolder}
                            onClick={() => void handlePickAndAddFolders()}
                            className="w-full justify-center border-dashed border-hairline-strong"
                          >
                            <FolderPlus className="h-3.5 w-3.5" />
                            <span>
                              {isRemoteHost
                                ? t('hosts.remoteDirTitle')
                                : pickingFolder
                                ? t('sidebar.pickingFolders')
                                : t('details.addFolderBtn')}
                            </span>
                          </Button>

                          {isRemoteHost && showRemoteDirPicker && (
                            <RemoteDirPicker
                              hostId={activeHostId}
                              selectedPaths={(activeWorkspace.paths ?? []).map((p) => p.path)}
                              onAddPath={(p) => void handleAddRemotePickedPath(p)}
                              compact
                            />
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
                        <div className="space-y-2 border-t border-hairline pt-3">
                          <span className="text-xs font-medium text-ink-muted">
                            {t('details.workspaceMemoryTitle')}
                          </span>

                          <div className="flex items-center justify-between rounded-lg border border-hairline bg-elevated px-3 py-2">
                            <span className="text-xs text-ink">{t('details.workspaceMemoryEnabled')}</span>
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
                            className="h-8 text-xs"
                            options={[
                              { value: 'app_data', label: t('details.storageModeAppData') },
                              { value: 'workspace_dot_owl', label: t('details.storageModeDotOwl') },
                            ]}
                          />
                        </div>
                      </div>
                    )}
                  </div>

                  {renderPaneSash('files')}

                  {/* PANE 2: File Explorer */}
                  <div
                    ref={(el) => {
                      paneElRefs.current.files = el;
                    }}
                    style={paneFlexStyle('files')}
                    className={`flex flex-col overflow-hidden ${paneOpen.files ? '' : 'shrink-0'}`}
                  >
                    <div
                      onClick={() => toggleProjectPane('files')}
                      className="flex h-[28px] shrink-0 cursor-pointer items-center justify-between gap-1.5 border-b border-hairline-strong/70 bg-rail dark:bg-elevated px-2.5 select-none hover:bg-hover transition-colors"
                    >
                      <div className="flex items-center gap-1.5 min-w-0">
                        {paneOpen.files ? (
                          <ChevronDown className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                        ) : (
                          <ChevronRight className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                        )}
                        <span className="text-[11px] font-semibold uppercase tracking-wider text-ink-secondary truncate">
                          {t('details.fileTreeTitle')}
                        </span>
                      </div>
                      {paneOpen.files && (
                        <div
                          className="flex items-center gap-0.5 shrink-0"
                          onClick={(e) => e.stopPropagation()}
                        >
                          <button
                            type="button"
                            onClick={() => setFileTreeSearchOpen((v) => !v)}
                            title={t('details.fileTreeFilter')}
                            className={`rounded p-1 transition-colors ${
                              fileTreeSearchOpen
                                ? 'bg-active text-ink'
                                : 'text-ink-muted hover:bg-hover hover:text-ink'
                            }`}
                          >
                            <Search className="h-3 w-3" />
                          </button>
                          <button
                            type="button"
                            onClick={() => setFileTreeCollapseSignal((n) => n + 1)}
                            title={t('details.fileTreeCollapseAll')}
                            className="rounded p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors"
                          >
                            <ChevronsDownUp className="h-3 w-3" />
                          </button>
                          <button
                            type="button"
                            disabled={fileTreeLoading}
                            onClick={() => setFileTreeRefreshSignal((n) => n + 1)}
                            title={t('common.refresh')}
                            className="rounded p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors disabled:opacity-40"
                          >
                            <RefreshCw
                              className={`h-3 w-3 ${fileTreeLoading ? 'animate-spin' : ''}`}
                            />
                          </button>
                        </div>
                      )}
                    </div>

                    {paneOpen.files && (
                      <WorkspaceFileTree
                        workspace={activeWorkspace}
                        sessionId={activeSessionId}
                        hideHeader
                        externalSearchOpen={fileTreeSearchOpen}
                        collapseSignal={fileTreeCollapseSignal}
                        refreshSignal={fileTreeRefreshSignal}
                        onLoadingChange={setFileTreeLoading}
                      />
                    )}
                  </div>

                  {renderPaneSash('changes')}

                  {/* PANE 3: Version Control Changes (Git & SVN) */}
                  <div
                    ref={(el) => {
                      paneElRefs.current.changes = el;
                    }}
                    style={paneFlexStyle('changes')}
                    className={`flex flex-col overflow-hidden ${paneOpen.changes ? '' : 'shrink-0'}`}
                  >
                    <div
                      onClick={() => toggleProjectPane('changes')}
                      className="flex h-[28px] shrink-0 cursor-pointer items-center justify-between gap-1.5 border-b border-hairline-strong/70 bg-rail dark:bg-elevated px-2.5 select-none hover:bg-hover transition-colors"
                    >
                      <div className="flex items-center gap-1.5 min-w-0">
                        {paneOpen.changes ? (
                          <ChevronDown className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                        ) : (
                          <ChevronRight className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                        )}
                        <GitBranch className="h-3 w-3 text-ink-muted shrink-0" />
                        <span className="text-[11px] font-semibold uppercase tracking-wider text-ink-secondary truncate">
                          {t('vcs.paneChanges')}
                        </span>
                        {changesCount > 0 && (
                          <span className="rounded-full bg-amber-500/20 px-1.5 text-[10px] font-mono font-semibold text-amber-700 dark:text-amber-300 tabular-nums shrink-0">
                            {changesCount}
                          </span>
                        )}
                      </div>
                      <div
                        className="flex items-center gap-1 shrink-0"
                        onClick={(e) => e.stopPropagation()}
                      >
                        {vcs.activeRepo && !paneOpen.changes && (
                          <span className="text-[10px] font-mono text-ink-muted truncate max-w-[90px]">
                            {vcs.activeRepo.branch || vcs.activeRepo.revision}
                          </span>
                        )}
                        {vcs.activeRepo && !vcs.activeRepo.readonly && !vcs.activeRepo.tool_missing && (
                          <>
                            <button
                              type="button"
                              disabled={vcs.syncBusy || vcs.statusLoading}
                              onClick={() => void vcs.pullChanges()}
                              title={
                                vcs.activeRepo.kind === 'svn'
                                  ? t('vcs.svnUpdateBtn')
                                  : t('vcs.pullBtn')
                              }
                              className="rounded p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors disabled:opacity-40"
                            >
                              <ArrowDownToLine className="h-3 w-3" />
                            </button>
                            {vcs.activeRepo.kind === 'git' && (
                              <button
                                type="button"
                                disabled={vcs.syncBusy || vcs.statusLoading}
                                onClick={() => void vcs.pushChanges()}
                                title={t('vcs.pushBtn')}
                                className="rounded p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors disabled:opacity-40"
                              >
                                <ArrowUpFromLine className="h-3 w-3" />
                              </button>
                            )}
                          </>
                        )}
                        <button
                          type="button"
                          disabled={vcs.statusLoading || vcs.reposLoading || vcs.syncBusy}
                          onClick={() => {
                            if (vcs.repos.length === 0) {
                              void vcs.refreshRepos();
                            } else {
                              void vcs.refreshStatus();
                            }
                          }}
                          title={t('common.refresh')}
                          className="rounded p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors disabled:opacity-40"
                        >
                          <RefreshCw
                            className={`h-3 w-3 ${
                              vcs.statusLoading || vcs.reposLoading ? 'animate-spin' : ''
                            }`}
                          />
                        </button>
                      </div>
                    </div>

                    {paneOpen.changes && (
                      <div className="flex-1 min-h-0 overflow-hidden bg-canvas/85 dark:bg-sidebar/40">
                        <WorkspaceVCSChangesBody vcs={vcs} />
                      </div>
                    )}
                  </div>

                  {renderPaneSash('history')}

                  {/* PANE 4: Commit History & Git Graph */}
                  <div
                    ref={(el) => {
                      paneElRefs.current.history = el;
                    }}
                    style={paneFlexStyle('history')}
                    className={`flex flex-col overflow-hidden ${paneOpen.history ? '' : 'shrink-0'}`}
                  >
                    <div
                      onClick={() => toggleProjectPane('history')}
                      className="flex h-[28px] shrink-0 cursor-pointer items-center justify-between gap-1.5 border-b border-hairline-strong/70 bg-rail dark:bg-elevated px-2.5 select-none hover:bg-hover transition-colors"
                    >
                      <div className="flex items-center gap-1.5 min-w-0">
                        {paneOpen.history ? (
                          <ChevronDown className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                        ) : (
                          <ChevronRight className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                        )}
                        <History className="h-3 w-3 text-ink-muted shrink-0" />
                        <span className="text-[11px] font-semibold uppercase tracking-wider text-ink-secondary truncate">
                          {t('vcs.paneHistory')}
                        </span>
                      </div>
                      <div
                        className="flex items-center gap-1 shrink-0"
                        onClick={(e) => e.stopPropagation()}
                      >
                        {vcs.activeRepo?.kind === 'git' && paneOpen.history && (
                          <>
                            <button
                              type="button"
                              disabled={vcs.syncBusy || vcs.historyLoading}
                              onClick={() => void vcs.fetchRemote()}
                              title={t('vcs.fetchBtn')}
                              className="rounded p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors disabled:opacity-40"
                            >
                              <CloudDownload className="h-3 w-3" />
                            </button>
                            <button
                              type="button"
                              onClick={() => vcs.setAllBranches(!vcs.allBranches)}
                              title={
                                vcs.allBranches
                                  ? t('vcs.scopeAllBranchesHint')
                                  : t('vcs.scopeCurrentBranchHint')
                              }
                              aria-label={
                                vcs.allBranches
                                  ? t('vcs.scopeAllBranches')
                                  : t('vcs.scopeCurrentBranch')
                              }
                              className={`rounded p-1 transition-colors ${
                                vcs.allBranches
                                  ? 'bg-active text-ink'
                                  : 'text-ink-muted hover:bg-hover hover:text-ink'
                              }`}
                            >
                              {vcs.allBranches ? (
                                <GitFork className="h-3 w-3" />
                              ) : (
                                <GitBranch className="h-3 w-3" />
                              )}
                            </button>
                          </>
                        )}
                        <button
                          type="button"
                          disabled={vcs.historyLoading || vcs.reposLoading}
                          onClick={() => {
                            if (vcs.repos.length === 0) {
                              void vcs.refreshRepos();
                            } else {
                              void vcs.refreshHistory();
                            }
                          }}
                          title={t('common.refresh')}
                          className="rounded p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors disabled:opacity-40"
                        >
                          <RefreshCw
                            className={`h-3 w-3 ${
                              vcs.historyLoading || vcs.reposLoading ? 'animate-spin' : ''
                            }`}
                          />
                        </button>
                      </div>
                    </div>

                    {paneOpen.history && (
                      <div className="flex-1 min-h-0 overflow-hidden bg-canvas/85 dark:bg-sidebar/40">
                        <WorkspaceVCSHistoryBody workspaceId={activeWorkspace.id} vcs={vcs} />
                      </div>
                    )}
                  </div>

                  {/* Unified Read-Only Diff Preview Modal for both Changes & History */}
                  <WorkspaceVCSDiffModal state={vcs.diffModal} onClose={vcs.closeDiffModal} />
                </div>
              );
            })()
          )}
        </div>

        {/* TAB 4: Active Extensions & Capabilities for Current Session / Project */}
        <div
          className={`h-full overflow-y-auto p-3.5 space-y-4 ${
            rightPanelTab === 'capabilities' ? 'owl-view-enter' : 'hidden'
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
                              disabled={reconnecting || !srv.enabled}
                              onClick={() => {
                                if (!srv.enabled) return;
                                setReconnectingMcpId(srv.id);
                                void owlApi
                                  .connectMCPServer(srv.id)
                                  .then(() => loadCapabilities())
                                  .finally(() => setReconnectingMcpId(null));
                              }}
                              title={
                                !srv.enabled
                                  ? t('skillsTools.mcpEnableFirstHint')
                                  : t('skillsTools.mcpConnect')
                              }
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
                            ? 'owl-tag-success'
                            : tl.category === 'plugin'
                            ? 'owl-tag-info'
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

        {/* Dynamic Keep-Alive Plugin Details Tabs (L2 Declarative & L3 Sandboxed iframe) */}
        {pluginDetailSlots.map((reg) => {
          const tabId = `plugin:${reg.id}`;
          const active = rightPanelTab === tabId;
          return (
            <div
              key={reg.id}
              className={active ? 'flex h-full flex-col overflow-hidden' : 'hidden'}
            >
              {reg.tier === 'iframe' && reg.iframe ? (
                <SandboxedIframeView reg={reg} visible={active} />
              ) : (
                <div className="h-full overflow-y-auto p-3.5">
                  <SlotHost
                    slotId="details.tabs"
                    activeKey={reg.key}
                    sessionId={activeSessionId}
                    workspaceId={activeWorkspace?.id}
                  />
                </div>
              )}
            </div>
          );
        })}
      </div>
    </aside>
  );
};
