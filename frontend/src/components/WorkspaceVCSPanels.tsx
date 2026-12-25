import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  AlertTriangle,
  ArrowDown,
  ArrowUp,
  Check,
  ChevronDown,
  ChevronRight,
  FileDiff,
  GitBranch,
  GitCommitHorizontal,
  Loader2,
  Lock,
  Minus,
  Plus,
  Tag,
  Trash2,
  Undo2,
} from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type {
  VCSChangeEntry,
  VCSCommitDetail,
  VCSCommitEntry,
  VCSRepoInfo,
  VCSStatusResult,
  Workspace,
} from '../types/owl';
import { formatCompactTime } from '../utils/format';
import { Badge } from './ui/badge';
import { SimpleSelect } from './ui/select';
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from './ui/context-menu';
import { FileTypeIcon } from './FileTypeIcon';
import type { VCSDiffModalState } from './WorkspaceVCSDiffModal';

const HISTORY_PAGE_SIZE = 50;

// Amber-Obsidian compatible lane palette
const GRAPH_LANE_COLORS = [
  '#f59e0b', // amber-500
  '#10b981', // emerald-500
  '#0ea5e9', // sky-500
  '#f43f5e', // rose-500
  '#14b8a6', // teal-500
  '#f97316', // orange-500
  '#eab308', // yellow-500
  '#06b6d4', // cyan-500
];

const GRAPH_ROW_HEIGHT = 30;
const GRAPH_LANE_WIDTH = 13;
const GRAPH_PAD_LEFT = 8;

interface GraphEdge {
  fromLane: number;
  toLane: number;
  color: string;
  half: 'top' | 'bottom';
}

interface GraphRowLayout {
  lane: number;
  color: string;
  maxLanes: number;
  edges: GraphEdge[];
  isMerge: boolean;
}

/**
 * Pure topological lane layout for Git commit graph rows.
 * Produces seamless per-row SVG segments (top incoming + bottom outgoing + node dot).
 */
function computeGitGraphLayout(commits: VCSCommitEntry[]): GraphRowLayout[] {
  const layouts: GraphRowLayout[] = [];
  const activeLanes: Array<string | null> = [];
  const laneColorIdx: number[] = [];
  let nextColorSeq = 0;

  const allocColor = () => {
    const c = nextColorSeq % GRAPH_LANE_COLORS.length;
    nextColorSeq += 1;
    return c;
  };

  const getLaneColor = (lane: number) =>
    GRAPH_LANE_COLORS[(laneColorIdx[lane] ?? lane) % GRAPH_LANE_COLORS.length];

  const findFreeLane = (): number => {
    const idx = activeLanes.indexOf(null);
    if (idx !== -1) return idx;
    activeLanes.push(null);
    laneColorIdx.push(allocColor());
    return activeLanes.length - 1;
  };

  for (const commit of commits) {
    const edges: GraphEdge[] = [];

    // 1. Locate existing lane(s) expecting this commit
    let lane = activeLanes.indexOf(commit.hash);
    if (lane === -1) {
      lane = findFreeLane();
      activeLanes[lane] = commit.hash;
      laneColorIdx[lane] = allocColor();
    }
    const commitColor = getLaneColor(lane);

    // 2. Top half edges: all active lanes arriving from the row above
    for (let i = 0; i < activeLanes.length; i++) {
      const expected = activeLanes[i];
      if (!expected) continue;
      if (expected === commit.hash) {
        // Converge into this commit node
        edges.push({
          fromLane: i,
          toLane: lane,
          color: getLaneColor(i),
          half: 'top',
        });
      } else {
        // Straight pass-through top half
        edges.push({
          fromLane: i,
          toLane: i,
          color: getLaneColor(i),
          half: 'top',
        });
      }
    }

    // Clear duplicate lanes that converged into this commit
    for (let i = 0; i < activeLanes.length; i++) {
      if (i !== lane && activeLanes[i] === commit.hash) {
        activeLanes[i] = null;
      }
    }

    // 3. Assign parents and draw bottom half edges
    const parents = commit.parents ?? [];
    if (parents.length === 0) {
      // Root commit: lane terminates
      activeLanes[lane] = null;
    } else {
      const firstParent = parents[0];
      const existingFirstLane = activeLanes.findIndex(
        (h, idx) => idx !== lane && h === firstParent
      );
      if (existingFirstLane !== -1) {
        // First parent already tracked on another lane -> curve into it and close current lane
        edges.push({
          fromLane: lane,
          toLane: existingFirstLane,
          color: commitColor,
          half: 'bottom',
        });
        activeLanes[lane] = null;
      } else {
        activeLanes[lane] = firstParent;
        edges.push({
          fromLane: lane,
          toLane: lane,
          color: commitColor,
          half: 'bottom',
        });
      }

      // Additional parents (merge commits)
      for (let pIdx = 1; pIdx < parents.length; pIdx++) {
        const parentHash = parents[pIdx];
        let targetLane = activeLanes.indexOf(parentHash);
        if (targetLane === -1) {
          targetLane = findFreeLane();
          activeLanes[targetLane] = parentHash;
          laneColorIdx[targetLane] = allocColor();
        }
        edges.push({
          fromLane: lane,
          toLane: targetLane,
          color: getLaneColor(targetLane),
          half: 'bottom',
        });
      }
    }

    // Straight pass-through bottom half for unrelated ongoing lanes
    for (let i = 0; i < activeLanes.length; i++) {
      if (i === lane) continue;
      const expected = activeLanes[i];
      if (!expected) continue;
      // Avoid duplicating if we already drew a merge edge from `lane` to `i` and `i` was freshly allocated
      const wasActiveBefore = edges.some((e) => e.half === 'top' && e.fromLane === i && e.toLane === i);
      if (wasActiveBefore) {
        edges.push({
          fromLane: i,
          toLane: i,
          color: getLaneColor(i),
          half: 'bottom',
        });
      }
    }

    // Trim trailing null slots
    while (activeLanes.length > 0 && activeLanes[activeLanes.length - 1] === null) {
      activeLanes.pop();
      laneColorIdx.pop();
    }

    let maxLaneIdx = lane;
    for (const e of edges) {
      if (e.fromLane > maxLaneIdx) maxLaneIdx = e.fromLane;
      if (e.toLane > maxLaneIdx) maxLaneIdx = e.toLane;
    }

    layouts.push({
      lane,
      color: commitColor,
      maxLanes: maxLaneIdx + 1,
      edges,
      isMerge: parents.length > 1,
    });
  }

  return layouts;
}

const GitGraphCell: React.FC<{ layout: GraphRowLayout; laneCount: number }> = ({
  layout,
  laneCount,
}) => {
  const clampedLanes = Math.min(Math.max(laneCount, 1), 7);
  const width = GRAPH_PAD_LEFT * 2 + (clampedLanes - 1) * GRAPH_LANE_WIDTH + 6;
  const midY = GRAPH_ROW_HEIGHT / 2;
  const xFor = (l: number) => GRAPH_PAD_LEFT + Math.min(l, 6) * GRAPH_LANE_WIDTH;

  return (
    <svg
      width={width}
      height={GRAPH_ROW_HEIGHT}
      viewBox={`0 0 ${width} ${GRAPH_ROW_HEIGHT}`}
      className="shrink-0 overflow-visible"
      aria-hidden="true"
    >
      {layout.edges.map((edge, idx) => {
        const x1 = xFor(edge.fromLane);
        const x2 = xFor(edge.toLane);
        if (edge.half === 'top') {
          if (x1 === x2) {
            return (
              <line
                key={`t-${idx}`}
                x1={x1}
                y1={0}
                x2={x2}
                y2={midY}
                stroke={edge.color}
                strokeWidth={1.6}
                strokeLinecap="round"
              />
            );
          }
          return (
            <path
              key={`t-${idx}`}
              d={`M ${x1} 0 C ${x1} ${midY * 0.65}, ${x2} ${midY * 0.35}, ${x2} ${midY}`}
              fill="none"
              stroke={edge.color}
              strokeWidth={1.6}
              strokeLinecap="round"
            />
          );
        }

        if (x1 === x2) {
          return (
            <line
              key={`b-${idx}`}
              x1={x1}
              y1={midY}
              x2={x2}
              y2={GRAPH_ROW_HEIGHT}
              stroke={edge.color}
              strokeWidth={1.6}
              strokeLinecap="round"
            />
          );
        }
        return (
          <path
            key={`b-${idx}`}
            d={`M ${x1} ${midY} C ${x1} ${midY + midY * 0.65}, ${x2} ${midY + midY * 0.35}, ${x2} ${GRAPH_ROW_HEIGHT}`}
            fill="none"
            stroke={edge.color}
            strokeWidth={1.6}
            strokeLinecap="round"
          />
        );
      })}
      <circle
        cx={xFor(layout.lane)}
        cy={midY}
        r={layout.isMerge ? 3.5 : 3}
        fill={layout.isMerge ? 'rgb(var(--owl-bg-panel))' : layout.color}
        stroke={layout.color}
        strokeWidth={layout.isMerge ? 1.8 : 1.2}
      />
    </svg>
  );
};

function statusLetterClass(status: string): string {
  switch (status) {
    case 'A':
    case '?':
      return 'text-emerald-600 dark:text-emerald-400';
    case 'D':
    case '!':
    case 'U':
      return 'text-rose-600 dark:text-rose-400';
    case 'R':
    case 'C':
      return 'text-sky-600 dark:text-sky-400';
    default:
      return 'text-amber-600 dark:text-amber-400';
  }
}

function splitFilePath(relPath: string): { name: string; dir: string } {
  const idx = relPath.lastIndexOf('/');
  if (idx === -1) return { name: relPath, dir: '' };
  return { name: relPath.slice(idx + 1), dir: relPath.slice(0, idx) };
}

export interface WorkspaceVCSState {
  repos: VCSRepoInfo[];
  reposLoading: boolean;
  selectedPathId: string;
  setSelectedPathId: (id: string) => void;
  activeRepo: VCSRepoInfo | null;
  status: VCSStatusResult | null;
  statusLoading: boolean;
  statusError: string | null;
  refreshStatus: () => Promise<void>;
  commits: VCSCommitEntry[];
  historyHasMore: boolean;
  historyLoading: boolean;
  historyLoadingMore: boolean;
  historyError: string | null;
  allBranches: boolean;
  setAllBranches: (all: boolean) => void;
  refreshHistory: () => Promise<void>;
  loadMoreHistory: () => Promise<void>;
  refreshRepos: () => Promise<void>;
  openWorkingDiff: (entry: VCSChangeEntry) => void;
  openCommitDiff: (commit: VCSCommitEntry, file?: string, status?: string) => void;
  stageFiles: (files?: string[]) => Promise<void>;
  unstageFiles: (files?: string[]) => Promise<void>;
  commitChanges: (message: string) => Promise<boolean>;
  pullChanges: () => Promise<void>;
  fetchRemote: () => Promise<void>;
  pushChanges: () => Promise<void>;
  discardFiles: (files: string[], section?: string) => Promise<void>;
  deleteFiles: (files: string[], section?: string) => Promise<void>;
  committing: boolean;
  stagingBusy: boolean;
  syncBusy: boolean;
  diffModal: VCSDiffModalState;
  closeDiffModal: () => void;
}

export function useWorkspaceVCS(
  workspace: Workspace | null,
  active: boolean
): WorkspaceVCSState {
  const { t } = useTranslation();
  const pushToast = useOwlStore((s) => s.pushToast);

  const [repos, setRepos] = useState<VCSRepoInfo[]>([]);
  const [reposLoading, setReposLoading] = useState(false);
  const [selectedPathId, setSelectedPathId] = useState('');

  const [status, setStatus] = useState<VCSStatusResult | null>(null);
  const [statusLoading, setStatusLoading] = useState(false);
  const [statusError, setStatusError] = useState<string | null>(null);

  const [commits, setCommits] = useState<VCSCommitEntry[]>([]);
  const [historyHasMore, setHistoryHasMore] = useState(false);
  const [historyLoading, setHistoryLoading] = useState(false);
  const [historyLoadingMore, setHistoryLoadingMore] = useState(false);
  const [historyError, setHistoryError] = useState<string | null>(null);
  const [allBranches, setAllBranches] = useState(true);
  const [committing, setCommitting] = useState(false);
  const [stagingBusy, setStagingBusy] = useState(false);
  const [syncBusy, setSyncBusy] = useState(false);

  const [diffModal, setDiffModal] = useState<VCSDiffModalState>({
    open: false,
    loading: false,
    title: '',
  });

  const pathsSignature = useMemo(
    () => (workspace?.paths ?? []).map((p) => `${p.id}:${p.path}`).join('|'),
    [workspace?.paths]
  );

  const workspaceId = workspace?.id ?? '';

  const refreshRepos = useCallback(async () => {
    if (!workspaceId) {
      setRepos([]);
      setSelectedPathId('');
      return;
    }
    setReposLoading(true);
    try {
      const list = await owlApi.listVCSRepos(workspaceId);
      setRepos(list);
      setSelectedPathId((prev) => {
        if (prev && list.some((r) => r.path_id === prev)) return prev;
        return list[0]?.path_id ?? '';
      });
    } catch {
      setRepos([]);
      setSelectedPathId('');
    } finally {
      setReposLoading(false);
    }
  }, [workspaceId]);

  useEffect(() => {
    setStatus(null);
    setStatusError(null);
    setCommits([]);
    setHistoryHasMore(false);
    setHistoryError(null);
    if (!active || !workspaceId) return;
    void refreshRepos();
  }, [active, workspaceId, pathsSignature, refreshRepos]);

  const activeRepo = useMemo(() => {
    if (repos.length === 0) return null;
    return repos.find((r) => r.path_id === selectedPathId) ?? repos[0];
  }, [repos, selectedPathId]);

  const refreshStatus = useCallback(async () => {
    if (!workspaceId || !activeRepo) {
      setStatus(null);
      return;
    }
    if (activeRepo.tool_missing) {
      setStatus({ repo: activeRepo, changes: [] });
      setStatusError(null);
      return;
    }
    setStatusLoading(true);
    setStatusError(null);
    try {
      const res = await owlApi.getVCSStatus(workspaceId, activeRepo.path_id);
      setStatus(res);
    } catch (err) {
      setStatusError(err instanceof Error ? err.message : String(err));
    } finally {
      setStatusLoading(false);
    }
  }, [workspaceId, activeRepo]);

  const refreshHistory = useCallback(async () => {
    if (!workspaceId || !activeRepo) {
      setCommits([]);
      setHistoryHasMore(false);
      return;
    }
    if (activeRepo.tool_missing) {
      setCommits([]);
      setHistoryHasMore(false);
      setHistoryError(null);
      return;
    }
    setHistoryLoading(true);
    setHistoryError(null);
    try {
      const res = await owlApi.getVCSHistory(workspaceId, {
        pathId: activeRepo.path_id,
        limit: HISTORY_PAGE_SIZE,
        skip: 0,
        all: allBranches,
      });
      setCommits(res.commits ?? []);
      setHistoryHasMore(Boolean(res.has_more));
    } catch (err) {
      setHistoryError(err instanceof Error ? err.message : String(err));
    } finally {
      setHistoryLoading(false);
    }
  }, [workspaceId, activeRepo, allBranches]);

  const loadMoreHistory = useCallback(async () => {
    if (!workspaceId || !activeRepo || historyLoadingMore || !historyHasMore) return;
    setHistoryLoadingMore(true);
    try {
      const last = commits[commits.length - 1];
      const res = await owlApi.getVCSHistory(workspaceId, {
        pathId: activeRepo.path_id,
        limit: HISTORY_PAGE_SIZE,
        skip: activeRepo.kind === 'git' ? commits.length : 0,
        all: allBranches,
        beforeRev: activeRepo.kind === 'svn' ? last?.hash : undefined,
      });
      setCommits((prev) => {
        const seen = new Set(prev.map((c) => c.hash));
        const next = [...prev];
        for (const item of res.commits ?? []) {
          if (!seen.has(item.hash)) {
            seen.add(item.hash);
            next.push(item);
          }
        }
        return next;
      });
      setHistoryHasMore(Boolean(res.has_more));
    } catch (err) {
      setHistoryError(err instanceof Error ? err.message : String(err));
    } finally {
      setHistoryLoadingMore(false);
    }
  }, [workspaceId, activeRepo, commits, historyLoadingMore, historyHasMore, allBranches]);

  useEffect(() => {
    if (!active || !workspaceId || !activeRepo) return;
    void refreshStatus();
  }, [active, workspaceId, activeRepo?.path_id, refreshStatus]);

  useEffect(() => {
    if (!active || !workspaceId || !activeRepo) return;
    void refreshHistory();
  }, [active, workspaceId, activeRepo?.path_id, allBranches, refreshHistory]);

  const openWorkingDiff = useCallback(
    (entry: VCSChangeEntry) => {
      if (!workspaceId || !activeRepo) return;
      setDiffModal({
        open: true,
        loading: true,
        error: null,
        kind: activeRepo.kind,
        title: entry.path,
        filePath: entry.path,
        section: entry.section,
        status: entry.status,
        result: null,
      });
      void owlApi
        .getVCSWorkingDiff(workspaceId, {
          pathId: activeRepo.path_id,
          file: entry.path,
          section: entry.section,
        })
        .then((res) => {
          setDiffModal((prev) => ({ ...prev, loading: false, result: res }));
        })
        .catch((err) => {
          setDiffModal((prev) => ({
            ...prev,
            loading: false,
            error: err instanceof Error ? err.message : String(err),
          }));
        });
    },
    [workspaceId, activeRepo]
  );

  const openCommitDiff = useCallback(
    (commit: VCSCommitEntry, file?: string, fileStatus?: string) => {
      if (!workspaceId || !activeRepo) return;
      setDiffModal({
        open: true,
        loading: true,
        error: null,
        kind: activeRepo.kind,
        title: file || `${commit.short_hash} · ${commit.subject}`,
        filePath: file,
        status: fileStatus,
        commit,
        result: null,
      });
      void owlApi
        .getVCSCommitDiff(workspaceId, {
          pathId: activeRepo.path_id,
          hash: commit.hash,
          file,
        })
        .then((res) => {
          setDiffModal((prev) => ({ ...prev, loading: false, result: res }));
        })
        .catch((err) => {
          setDiffModal((prev) => ({
            ...prev,
            loading: false,
            error: err instanceof Error ? err.message : String(err),
          }));
        });
    },
    [workspaceId, activeRepo]
  );

  const closeDiffModal = useCallback(() => {
    setDiffModal((prev) => ({ ...prev, open: false }));
  }, []);

  const stageFiles = useCallback(
    async (files?: string[]) => {
      if (!workspaceId || !activeRepo || activeRepo.readonly) return;
      setStagingBusy(true);
      try {
        await owlApi.stageVCSFiles(workspaceId, {
          path_id: activeRepo.path_id,
          files: files ?? [],
        });
        await refreshStatus();
      } catch (err) {
        pushToast({
          level: 'error',
          title: t('vcs.stageFailed'),
          description: err instanceof Error ? err.message : String(err),
        });
      } finally {
        setStagingBusy(false);
      }
    },
    [workspaceId, activeRepo, refreshStatus, pushToast, t]
  );

  const unstageFiles = useCallback(
    async (files?: string[]) => {
      if (!workspaceId || !activeRepo || activeRepo.readonly) return;
      setStagingBusy(true);
      try {
        await owlApi.unstageVCSFiles(workspaceId, {
          path_id: activeRepo.path_id,
          files: files ?? [],
        });
        await refreshStatus();
      } catch (err) {
        pushToast({
          level: 'error',
          title: t('vcs.unstageFailed'),
          description: err instanceof Error ? err.message : String(err),
        });
      } finally {
        setStagingBusy(false);
      }
    },
    [workspaceId, activeRepo, refreshStatus, pushToast, t]
  );

  const commitChanges = useCallback(
    async (message: string): Promise<boolean> => {
      if (!workspaceId || !activeRepo || activeRepo.readonly) return false;
      const trimmed = message.trim();
      if (!trimmed) return false;
      setCommitting(true);
      try {
        const res = await owlApi.commitVCS(workspaceId, {
          path_id: activeRepo.path_id,
          message: trimmed,
        });
        pushToast({
          level: 'success',
          title: t('vcs.commitSuccess'),
          description: res.hash ? `${res.hash} · ${trimmed.split('\n')[0]}` : trimmed.split('\n')[0],
        });
        await Promise.all([refreshStatus(), refreshHistory()]);
        return true;
      } catch (err) {
        pushToast({
          level: 'error',
          title: t('vcs.commitFailed'),
          description: err instanceof Error ? err.message : String(err),
        });
        return false;
      } finally {
        setCommitting(false);
      }
    },
    [workspaceId, activeRepo, refreshStatus, refreshHistory, pushToast, t]
  );

  const pullChanges = useCallback(async () => {
    if (!workspaceId || !activeRepo || activeRepo.readonly) return;
    setSyncBusy(true);
    try {
      const res = await owlApi.pullVCS(workspaceId, { path_id: activeRepo.path_id });
      pushToast({
        level: 'success',
        title: t('vcs.pullSuccess'),
        description: res.summary?.split('\n')[0] || undefined,
      });
      await Promise.all([refreshStatus(), refreshHistory()]);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('vcs.pullFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setSyncBusy(false);
    }
  }, [workspaceId, activeRepo, refreshStatus, refreshHistory, pushToast, t]);

  const fetchRemote = useCallback(async () => {
    if (!workspaceId || !activeRepo || activeRepo.kind !== 'git') return;
    setSyncBusy(true);
    try {
      const res = await owlApi.fetchVCS(workspaceId, { path_id: activeRepo.path_id });
      pushToast({
        level: 'success',
        title: t('vcs.fetchSuccess'),
        description: res.summary?.split('\n')[0] || undefined,
      });
      await Promise.all([refreshStatus(), refreshHistory()]);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('vcs.fetchFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setSyncBusy(false);
    }
  }, [workspaceId, activeRepo, refreshStatus, refreshHistory, pushToast, t]);

  const pushChanges = useCallback(async () => {
    if (!workspaceId || !activeRepo || activeRepo.readonly || activeRepo.kind !== 'git') return;
    setSyncBusy(true);
    try {
      const res = await owlApi.pushVCS(workspaceId, { path_id: activeRepo.path_id });
      pushToast({
        level: 'success',
        title: t('vcs.pushSuccess'),
        description: res.summary?.split('\n')[0] || undefined,
      });
      await Promise.all([refreshStatus(), refreshHistory()]);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('vcs.pushFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setSyncBusy(false);
    }
  }, [workspaceId, activeRepo, refreshStatus, refreshHistory, pushToast, t]);

  const discardFiles = useCallback(
    async (files: string[], section?: string) => {
      if (!workspaceId || !activeRepo || activeRepo.readonly || files.length === 0) return;
      setStagingBusy(true);
      try {
        await owlApi.discardVCSFiles(workspaceId, {
          path_id: activeRepo.path_id,
          files,
          section,
        });
        pushToast({
          level: 'success',
          title: section === 'untracked' ? t('vcs.deleteFileSuccess') : t('vcs.discardSuccess'),
        });
        await refreshStatus();
      } catch (err) {
        pushToast({
          level: 'error',
          title: section === 'untracked' ? t('vcs.deleteFileFailed') : t('vcs.discardFailed'),
          description: err instanceof Error ? err.message : String(err),
        });
      } finally {
        setStagingBusy(false);
      }
    },
    [workspaceId, activeRepo, refreshStatus, pushToast, t]
  );

  const deleteFiles = useCallback(
    async (files: string[], section?: string) => {
      if (!workspaceId || !activeRepo || activeRepo.readonly || files.length === 0) return;
      setStagingBusy(true);
      try {
        await owlApi.deleteVCSFiles(workspaceId, {
          path_id: activeRepo.path_id,
          files,
          section,
        });
        pushToast({
          level: 'success',
          title: t('vcs.deleteFileSuccess'),
        });
        await refreshStatus();
      } catch (err) {
        pushToast({
          level: 'error',
          title: t('vcs.deleteFileFailed'),
          description: err instanceof Error ? err.message : String(err),
        });
      } finally {
        setStagingBusy(false);
      }
    },
    [workspaceId, activeRepo, refreshStatus, pushToast, t]
  );

  return {
    repos,
    reposLoading,
    selectedPathId,
    setSelectedPathId,
    activeRepo,
    status,
    statusLoading,
    statusError,
    refreshStatus,
    commits,
    historyHasMore,
    historyLoading,
    historyLoadingMore,
    historyError,
    allBranches,
    setAllBranches,
    refreshHistory,
    loadMoreHistory,
    refreshRepos,
    openWorkingDiff,
    openCommitDiff,
    stageFiles,
    unstageFiles,
    commitChanges,
    pullChanges,
    fetchRemote,
    pushChanges,
    discardFiles,
    deleteFiles,
    committing,
    stagingBusy,
    syncBusy,
    diffModal,
    closeDiffModal,
  };
}

// ---------------------------------------------------------------------------
// Pane 3 Body: Working Tree Changes (Git & SVN)
// ---------------------------------------------------------------------------

export const WorkspaceVCSChangesBody: React.FC<{ vcs: WorkspaceVCSState }> = ({ vcs }) => {
  const { t } = useTranslation();
  const openModal = useOwlStore((s) => s.openModal);
  const [collapsedGroups, setCollapsedGroups] = useState<Record<string, boolean>>({});
  const [commitMsg, setCommitMsg] = useState('');

  const confirmDiscardItem = (item: VCSChangeEntry) => {
    const isUntracked = item.section === 'untracked';
    openModal({
      title: isUntracked ? t('vcs.deleteFileConfirmTitle') : t('vcs.discardConfirmTitle'),
      body: isUntracked
        ? t('vcs.deleteFileConfirmBody', { name: item.path })
        : t('vcs.discardConfirmBody', { name: item.path }),
      confirmLabel: isUntracked ? t('common.delete') : t('vcs.discardFile'),
      cancelLabel: t('common.cancel'),
      danger: true,
      onConfirm: () => {
        void vcs.discardFiles([item.path], item.section);
      },
    });
  };

  const confirmDeleteTrackedItem = (item: VCSChangeEntry) => {
    openModal({
      title: t('vcs.deleteFileConfirmTitle'),
      body: t('vcs.deleteFileConfirmBody', { name: item.path }),
      confirmLabel: t('common.delete'),
      cancelLabel: t('common.cancel'),
      danger: true,
      onConfirm: () => {
        void vcs.deleteFiles([item.path], item.section);
      },
    });
  };

  const confirmDiscardGroup = (groupKey: string, items: VCSChangeEntry[]) => {
    const isUntracked = groupKey === 'untracked';
    openModal({
      title: isUntracked ? t('vcs.deleteFileConfirmTitle') : t('vcs.discardConfirmTitle'),
      body: isUntracked
        ? t('vcs.deleteAllUntrackedConfirmBody', { count: items.length })
        : t('vcs.discardAllConfirmBody', { count: items.length }),
      confirmLabel: isUntracked ? t('common.delete') : t('vcs.discardFile'),
      cancelLabel: t('common.cancel'),
      danger: true,
      onConfirm: () => {
        void vcs.discardFiles(
          items.map((it) => it.path),
          groupKey
        );
      },
    });
  };

  const repo = vcs.status?.repo ?? vcs.activeRepo;
  const changes = vcs.status?.changes ?? [];
  const stagedCount = useMemo(
    () => changes.filter((c) => c.section === 'staged').length,
    [changes]
  );

  const handleCommitSubmit = async () => {
    if (!commitMsg.trim() || vcs.committing || changes.length === 0 || repo?.readonly) return;
    const ok = await vcs.commitChanges(commitMsg);
    if (ok) {
      setCommitMsg('');
    }
  };

  const grouped = useMemo(() => {
    const conflicted: VCSChangeEntry[] = [];
    const staged: VCSChangeEntry[] = [];
    const unstaged: VCSChangeEntry[] = [];
    const untracked: VCSChangeEntry[] = [];
    for (const ch of changes) {
      if (ch.section === 'conflicted') conflicted.push(ch);
      else if (ch.section === 'staged') staged.push(ch);
      else if (ch.section === 'untracked') untracked.push(ch);
      else unstaged.push(ch);
    }
    return [
      { key: 'conflicted', label: t('vcs.sectionConflicted'), items: conflicted },
      { key: 'staged', label: t('vcs.sectionStaged'), items: staged },
      { key: 'unstaged', label: t('vcs.sectionUnstaged'), items: unstaged },
      { key: 'untracked', label: t('vcs.sectionUntracked'), items: untracked },
    ].filter((g) => g.items.length > 0);
  }, [changes, t]);

  if (vcs.reposLoading && !repo) {
    return (
      <div className="flex items-center gap-2 px-3 py-4 text-xs text-ink-muted">
        <Loader2 className="h-3.5 w-3.5 animate-spin" />
        <span>{t('common.loading')}</span>
      </div>
    );
  }

  if (!repo) {
    return (
      <div className="px-3 py-5 text-center text-xs text-ink-muted">
        {t('vcs.noRepository')}
      </div>
    );
  }

  if (repo.tool_missing) {
    return (
      <div className="p-3">
        <div className="flex items-start gap-2 rounded-lg border border-amber-500/30 bg-amber-500/10 px-2.5 py-2 text-xs owl-text-warning">
          <AlertTriangle className="h-3.5 w-3.5 mt-0.5 shrink-0" />
          <span>{t('vcs.toolMissing', { tool: repo.kind.toUpperCase() })}</span>
        </div>
      </div>
    );
  }

  return (
    <div className="flex h-full flex-col min-h-0">
      {/* Compact Repo Info & Multi-Repo Selector Bar */}
      <div className="flex items-center justify-between gap-1.5 border-b border-hairline/70 bg-panel/50 px-2.5 py-1.5 shrink-0">
        {vcs.repos.length > 1 ? (
          <div className="min-w-0 flex-1">
            <SimpleSelect
              value={vcs.selectedPathId || repo.path_id}
              onValueChange={vcs.setSelectedPathId}
              className="h-6 px-2 text-[11px]"
              itemClassName="py-1.5 pl-2.5 pr-7 text-[11px]"
              options={vcs.repos.map((r) => ({
                value: r.path_id,
                label: `${r.name} (${r.kind.toUpperCase()}${r.branch ? ` · ${r.branch}` : ''})`,
              }))}
            />
          </div>
        ) : (
          <div className="flex items-center gap-1.5 min-w-0 flex-1">
            <Badge variant="outline" className="text-[10px] px-1.5 py-0 uppercase font-mono shrink-0">
              {repo.kind}
            </Badge>
            <GitBranch className="h-3 w-3 text-ink-muted shrink-0" />
            <span className="truncate text-[11px] font-mono text-ink" title={repo.branch || repo.revision}>
              {repo.branch || repo.revision || 'HEAD'}
            </span>
            {repo.kind === 'svn' && repo.revision && (
              <span className="text-[10px] font-mono text-ink-muted shrink-0">
                {repo.revision}
              </span>
            )}
          </div>
        )}
        <div className="flex items-center gap-1.5 text-[10px] font-mono text-ink-muted shrink-0">
          {Boolean(repo.ahead && repo.ahead > 0) && (
            <span className="inline-flex items-center gap-0.5 text-emerald-600 dark:text-emerald-400">
              <ArrowUp className="h-2.5 w-2.5" />
              {repo.ahead}
            </span>
          )}
          {Boolean(repo.behind && repo.behind > 0) && (
            <span className="inline-flex items-center gap-0.5 text-amber-600 dark:text-amber-400">
              <ArrowDown className="h-2.5 w-2.5" />
              {repo.behind}
            </span>
          )}
        </div>
      </div>

      {/* Commit Message Box & Submit Button */}
      <div className="border-b border-hairline/70 bg-panel/30 px-2.5 py-2 space-y-1.5 shrink-0">
        {repo.readonly ? (
          <div className="flex items-center gap-1.5 rounded-md border border-hairline bg-elevated/60 px-2 py-1.5 text-[11px] text-ink-muted">
            <Lock className="h-3 w-3 shrink-0 text-amber-600 dark:text-amber-400" />
            <span>{t('vcs.readonlyCommitBlocked')}</span>
          </div>
        ) : (
          <>
            <textarea
              rows={2}
              value={commitMsg}
              onChange={(e) => setCommitMsg(e.target.value)}
              onKeyDown={(e) => {
                if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                  e.preventDefault();
                  void handleCommitSubmit();
                }
              }}
              placeholder={t('vcs.commitPlaceholder')}
              disabled={vcs.committing}
              className="w-full resize-none rounded-md border border-hairline bg-canvas px-2 py-1.5 text-xs text-ink placeholder:text-ink-muted focus:border-amber-500/60 focus:outline-none disabled:opacity-50"
            />
            <button
              type="button"
              disabled={vcs.committing || !commitMsg.trim() || changes.length === 0}
              onClick={() => void handleCommitSubmit()}
              className="flex h-7 w-full items-center justify-center gap-1.5 rounded-md bg-accent px-2.5 text-xs font-medium text-accent-fg hover:bg-accent-hover transition-colors disabled:opacity-45 disabled:cursor-not-allowed"
            >
              {vcs.committing ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
              ) : (
                <Check className="h-3.5 w-3.5" />
              )}
              <span>
                {repo.kind === 'git' && stagedCount > 0
                  ? t('vcs.commitStagedBtn', { count: stagedCount })
                  : t('vcs.commitBtn')}
              </span>
            </button>
          </>
        )}
      </div>

      {/* Changes Scroll Area */}
      <div className="flex-1 overflow-y-auto py-1">
        {vcs.statusLoading && !vcs.status ? (
          <div className="flex items-center gap-2 px-3 py-4 text-xs text-ink-muted">
            <Loader2 className="h-3.5 w-3.5 animate-spin" />
            <span>{t('common.loading')}</span>
          </div>
        ) : vcs.statusError ? (
          <div className="px-3 py-2.5 text-xs owl-text-danger break-all">{vcs.statusError}</div>
        ) : grouped.length === 0 ? (
          <div className="px-3 py-5 text-center text-xs text-ink-muted">
            {t('vcs.cleanWorkingTree')}
          </div>
        ) : (
          <div className="space-y-1">
            {grouped.map((group) => {
              const isCollapsed = Boolean(collapsedGroups[group.key]);
              const canStageGroup =
                !repo.readonly &&
                repo.kind === 'git' &&
                (group.key === 'unstaged' || group.key === 'untracked');
              const canUnstageGroup = !repo.readonly && repo.kind === 'git' && group.key === 'staged';

              return (
                <div key={group.key}>
                  <div className="group/hdr flex w-full items-center justify-between gap-1.5 px-2.5 py-1 text-[11px] font-medium text-ink-muted hover:bg-hover hover:text-ink transition-colors">
                    <button
                      type="button"
                      onClick={() =>
                        setCollapsedGroups((prev) => ({ ...prev, [group.key]: !prev[group.key] }))
                      }
                      className="flex flex-1 items-center gap-1 min-w-0 text-left"
                    >
                      {isCollapsed ? (
                        <ChevronRight className="h-3 w-3 shrink-0" />
                      ) : (
                        <ChevronDown className="h-3 w-3 shrink-0" />
                      )}
                      <span className="truncate">{group.label}</span>
                    </button>
                    <div className="flex items-center gap-1 shrink-0">
                      {!repo.readonly && (
                        <button
                          type="button"
                          disabled={vcs.stagingBusy}
                          onClick={() => confirmDiscardGroup(group.key, group.items)}
                          title={
                            group.key === 'untracked'
                              ? t('vcs.deleteUntrackedAll')
                              : t('vcs.discardAll')
                          }
                          className="rounded p-0.5 text-ink-muted opacity-0 group-hover/hdr:opacity-100 hover:bg-active hover:text-rose-500 transition-opacity disabled:opacity-40"
                        >
                          {group.key === 'untracked' ? (
                            <Trash2 className="h-3 w-3" />
                          ) : (
                            <Undo2 className="h-3 w-3" />
                          )}
                        </button>
                      )}
                      {canStageGroup && (
                        <button
                          type="button"
                          disabled={vcs.stagingBusy}
                          onClick={() => void vcs.stageFiles(group.items.map((it) => it.path))}
                          title={t('vcs.stageAll')}
                          className="rounded p-0.5 text-ink-muted opacity-0 group-hover/hdr:opacity-100 hover:bg-active hover:text-ink transition-opacity disabled:opacity-40"
                        >
                          <Plus className="h-3 w-3" />
                        </button>
                      )}
                      {canUnstageGroup && (
                        <button
                          type="button"
                          disabled={vcs.stagingBusy}
                          onClick={() => void vcs.unstageFiles(group.items.map((it) => it.path))}
                          title={t('vcs.unstageAll')}
                          className="rounded p-0.5 text-ink-muted opacity-0 group-hover/hdr:opacity-100 hover:bg-active hover:text-ink transition-opacity disabled:opacity-40"
                        >
                          <Minus className="h-3 w-3" />
                        </button>
                      )}
                      <span className="rounded-full bg-elevated px-1.5 text-[10px] font-mono tabular-nums">
                        {group.items.length}
                      </span>
                    </div>
                  </div>

                  {!isCollapsed && (
                    <div>
                      {group.items.map((item) => {
                        const { name, dir } = splitFilePath(item.path);
                        const canStageItem =
                          !repo.readonly &&
                          ((repo.kind === 'git' && item.section !== 'staged') ||
                            (repo.kind === 'svn' && item.section === 'untracked'));
                        const canUnstageItem =
                          !repo.readonly && repo.kind === 'git' && item.section === 'staged';
                        const isUntrackedItem = item.section === 'untracked';

                        return (
                          <ContextMenu key={`${item.section}:${item.path}`}>
                            <ContextMenuTrigger asChild>
                              <div
                                onClick={() => vcs.openWorkingDiff(item)}
                                title={
                                  item.orig_path ? `${item.orig_path} → ${item.path}` : item.path
                                }
                                className="group flex w-full h-[26px] items-center gap-1.5 pl-6 pr-2.5 text-left text-xs text-ink-secondary hover:bg-hover hover:text-ink cursor-pointer transition-colors"
                              >
                                <FileTypeIcon filename={name} className="h-3.5 w-3.5 shrink-0" />
                                <span className="truncate font-mono text-[11.5px] text-ink">
                                  {name}
                                </span>
                                {dir && (
                                  <span className="truncate font-mono text-[10.5px] text-ink-muted flex-1">
                                    {dir}
                                  </span>
                                )}
                                {!dir && <span className="flex-1" />}
                                {!repo.readonly && (
                                  <button
                                    type="button"
                                    disabled={vcs.stagingBusy}
                                    onClick={(e) => {
                                      e.stopPropagation();
                                      confirmDiscardItem(item);
                                    }}
                                    title={
                                      isUntrackedItem
                                        ? t('vcs.deleteUntrackedFile')
                                        : t('vcs.discardFile')
                                    }
                                    className="hidden group-hover:inline-flex rounded p-0.5 text-ink-muted hover:bg-active hover:text-rose-500 shrink-0"
                                  >
                                    {isUntrackedItem ? (
                                      <Trash2 className="h-3 w-3" />
                                    ) : (
                                      <Undo2 className="h-3 w-3" />
                                    )}
                                  </button>
                                )}
                                {canStageItem && (
                                  <button
                                    type="button"
                                    disabled={vcs.stagingBusy}
                                    onClick={(e) => {
                                      e.stopPropagation();
                                      void vcs.stageFiles([item.path]);
                                    }}
                                    title={
                                      repo.kind === 'svn'
                                        ? t('vcs.svnAddFile')
                                        : t('vcs.stageFile')
                                    }
                                    className="hidden group-hover:inline-flex rounded p-0.5 text-ink-muted hover:bg-active hover:text-ink shrink-0"
                                  >
                                    <Plus className="h-3 w-3" />
                                  </button>
                                )}
                                {canUnstageItem && (
                                  <button
                                    type="button"
                                    disabled={vcs.stagingBusy}
                                    onClick={(e) => {
                                      e.stopPropagation();
                                      void vcs.unstageFiles([item.path]);
                                    }}
                                    title={t('vcs.unstageFile')}
                                    className="hidden group-hover:inline-flex rounded p-0.5 text-ink-muted hover:bg-active hover:text-ink shrink-0"
                                  >
                                    <Minus className="h-3 w-3" />
                                  </button>
                                )}
                                <span
                                  className={`font-mono text-[11px] font-semibold shrink-0 ${statusLetterClass(
                                    item.status
                                  )}`}
                                >
                                  {item.status}
                                </span>
                              </div>
                            </ContextMenuTrigger>
                            <ContextMenuContent className="w-48">
                              <ContextMenuItem onClick={() => vcs.openWorkingDiff(item)}>
                                <FileDiff className="h-3.5 w-3.5 text-ink-muted" />
                                <span>{t('vcs.viewDiff')}</span>
                              </ContextMenuItem>
                              {canStageItem && (
                                <ContextMenuItem onClick={() => void vcs.stageFiles([item.path])}>
                                  <Plus className="h-3.5 w-3.5 text-ink-muted" />
                                  <span>
                                    {repo.kind === 'svn'
                                      ? t('vcs.svnAddFile')
                                      : t('vcs.stageFile')}
                                  </span>
                                </ContextMenuItem>
                              )}
                              {canUnstageItem && (
                                <ContextMenuItem onClick={() => void vcs.unstageFiles([item.path])}>
                                  <Minus className="h-3.5 w-3.5 text-ink-muted" />
                                  <span>{t('vcs.unstageFile')}</span>
                                </ContextMenuItem>
                              )}
                              {!repo.readonly && (
                                <>
                                  <ContextMenuSeparator />
                                  <ContextMenuItem
                                    onClick={() => confirmDiscardItem(item)}
                                    className="text-rose-500 focus:text-rose-500"
                                  >
                                    {isUntrackedItem ? (
                                      <Trash2 className="h-3.5 w-3.5" />
                                    ) : (
                                      <Undo2 className="h-3.5 w-3.5" />
                                    )}
                                    <span>
                                      {isUntrackedItem
                                        ? t('vcs.deleteUntrackedFile')
                                        : t('vcs.discardFile')}
                                    </span>
                                  </ContextMenuItem>
                                  {!isUntrackedItem && item.status !== 'D' && (
                                    <ContextMenuItem
                                      onClick={() => confirmDeleteTrackedItem(item)}
                                      className="text-rose-500 focus:text-rose-500"
                                    >
                                      <Trash2 className="h-3.5 w-3.5" />
                                      <span>{t('vcs.deleteFile')}</span>
                                    </ContextMenuItem>
                                  )}
                                </>
                              )}
                            </ContextMenuContent>
                          </ContextMenu>
                        );
                      })}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
};

// ---------------------------------------------------------------------------
// Pane 4 Body: Commit History + Git SVG Graph
// ---------------------------------------------------------------------------

export const WorkspaceVCSHistoryBody: React.FC<{
  workspaceId: string;
  vcs: WorkspaceVCSState;
}> = ({ workspaceId, vcs }) => {
  const { t } = useTranslation();
  const [expandedHash, setExpandedHash] = useState<string | null>(null);
  const [commitDetails, setCommitDetails] = useState<Record<string, VCSCommitDetail>>({});
  const [detailLoadingHash, setDetailLoadingHash] = useState<string | null>(null);
  const [detailErrors, setDetailErrors] = useState<Record<string, string>>({});

  const repo = vcs.activeRepo;

  // Reset expanded commit when switching workspace or repo
  useEffect(() => {
    setExpandedHash(null);
    setCommitDetails({});
    setDetailErrors({});
  }, [workspaceId, repo?.path_id]);

  const graphLayouts = useMemo(() => {
    if (!repo || repo.kind !== 'git') return [];
    return computeGitGraphLayout(vcs.commits);
  }, [repo, vcs.commits]);

  const globalMaxLanes = useMemo(() => {
    let max = 1;
    for (const l of graphLayouts) {
      if (l.maxLanes > max) max = l.maxLanes;
    }
    return max;
  }, [graphLayouts]);

  const handleToggleCommit = (commit: VCSCommitEntry) => {
    if (expandedHash === commit.hash) {
      setExpandedHash(null);
      return;
    }
    setExpandedHash(commit.hash);
    if (!repo || commitDetails[commit.hash]) return;
    setDetailLoadingHash(commit.hash);
    void owlApi
      .getVCSCommitDetail(workspaceId, {
        pathId: repo.path_id,
        hash: commit.hash,
      })
      .then((detail) => {
        setCommitDetails((prev) => ({ ...prev, [commit.hash]: detail }));
      })
      .catch((err) => {
        setDetailErrors((prev) => ({
          ...prev,
          [commit.hash]: err instanceof Error ? err.message : String(err),
        }));
      })
      .finally(() => {
        setDetailLoadingHash((prev) => (prev === commit.hash ? null : prev));
      });
  };

  if (vcs.reposLoading && !repo) {
    return (
      <div className="flex items-center gap-2 px-3 py-4 text-xs text-ink-muted">
        <Loader2 className="h-3.5 w-3.5 animate-spin" />
        <span>{t('common.loading')}</span>
      </div>
    );
  }

  if (!repo) {
    return (
      <div className="px-3 py-5 text-center text-xs text-ink-muted">
        {t('vcs.noRepository')}
      </div>
    );
  }

  if (repo.tool_missing) {
    return (
      <div className="p-3 text-xs owl-text-warning">
        {t('vcs.toolMissing', { tool: repo.kind.toUpperCase() })}
      </div>
    );
  }

  return (
    <div className="flex h-full flex-col min-h-0">
      <div className="flex-1 overflow-y-auto">
        {vcs.historyLoading && vcs.commits.length === 0 ? (
          <div className="flex items-center gap-2 px-3 py-4 text-xs text-ink-muted">
            <Loader2 className="h-3.5 w-3.5 animate-spin" />
            <span>{t('common.loading')}</span>
          </div>
        ) : vcs.historyError && vcs.commits.length === 0 ? (
          <div className="px-3 py-2.5 text-xs owl-text-danger break-all">{vcs.historyError}</div>
        ) : vcs.commits.length === 0 ? (
          <div className="px-3 py-5 text-center text-xs text-ink-muted">
            {t('vcs.noCommits')}
          </div>
        ) : (
          <div>
            {vcs.commits.map((commit, idx) => {
              const isExpanded = expandedHash === commit.hash;
              const detail = commitDetails[commit.hash];
              const isLoadingDetail = detailLoadingHash === commit.hash;
              const detailErr = detailErrors[commit.hash];
              const layout = repo.kind === 'git' ? graphLayouts[idx] : undefined;

              return (
                <div key={commit.hash} className="border-b border-hairline/40 last:border-b-0">
                  <button
                    type="button"
                    onClick={() => handleToggleCommit(commit)}
                    title={`${commit.short_hash} · ${commit.author}\n${commit.subject}`}
                    className={`group flex w-full items-center gap-1.5 pr-2.5 text-left transition-colors ${
                      repo.kind === 'git' ? 'h-[30px] pl-1' : 'h-[30px] pl-2.5'
                    } ${
                      isExpanded
                        ? 'bg-active text-ink'
                        : 'text-ink-secondary hover:bg-hover hover:text-ink'
                    }`}
                  >
                    {repo.kind === 'git' && layout ? (
                      <GitGraphCell layout={layout} laneCount={globalMaxLanes} />
                    ) : (
                      <span className="inline-flex items-center gap-1 shrink-0 font-mono text-[10.5px] text-amber-600 dark:text-amber-400">
                        <GitCommitHorizontal className="h-3 w-3" />
                        {commit.short_hash}
                      </span>
                    )}

                    {/* Branch / Tag Ref Pills (Git) */}
                    {commit.refs && commit.refs.length > 0 && (
                      <span className="flex items-center gap-1 shrink-0 max-w-[115px] overflow-hidden">
                        {commit.refs.slice(0, 2).map((ref) => (
                          <span
                            key={`${ref.kind}:${ref.name}`}
                            className={`inline-flex items-center gap-0.5 rounded px-1 py-[1px] text-[9.5px] font-mono leading-none truncate max-w-[80px] ${
                              ref.kind === 'head'
                                ? 'bg-amber-500/20 text-amber-700 dark:text-amber-300 border border-amber-500/35'
                                : ref.kind === 'branch'
                                ? 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 border border-emerald-500/30'
                                : ref.kind === 'tag'
                                ? 'bg-elevated text-ink-secondary border border-hairline-strong'
                                : 'bg-sky-500/15 text-sky-700 dark:text-sky-300 border border-sky-500/30'
                            }`}
                          >
                            {ref.kind === 'tag' && <Tag className="h-2.5 w-2.5 shrink-0" />}
                            <span className="truncate">{ref.name}</span>
                          </span>
                        ))}
                      </span>
                    )}

                    <span className="truncate flex-1 text-[11.5px] text-ink leading-[1.35] py-0.5">
                      {commit.subject}
                    </span>

                    <span className="hidden sm:inline-block max-w-[60px] truncate text-[10px] text-ink-muted shrink-0">
                      {commit.author}
                    </span>
                    <span className="text-[10px] text-ink-muted tabular-nums shrink-0">
                      {commit.timestamp > 0 ? formatCompactTime(commit.timestamp) : ''}
                    </span>
                  </button>

                  {isExpanded && (
                    <div className="bg-rail/60 border-t border-hairline/60 px-3 py-2 space-y-2 text-xs">
                      <div className="flex items-center justify-between gap-2 text-[11px] text-ink-muted">
                        <span className="font-mono truncate">
                          {commit.short_hash} · {commit.author}
                        </span>
                        <button
                          type="button"
                          onClick={() => vcs.openCommitDiff(commit)}
                          className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-amber-600 dark:text-amber-400 hover:bg-hover shrink-0"
                        >
                          <FileDiff className="h-3 w-3" />
                          <span>{t('vcs.viewFullDiff')}</span>
                        </button>
                      </div>

                      {commit.body && (
                        <p className="whitespace-pre-wrap text-[11px] text-ink-secondary leading-relaxed">
                          {commit.body}
                        </p>
                      )}

                      {isLoadingDetail ? (
                        <div className="flex items-center gap-1.5 py-1 text-[11px] text-ink-muted">
                          <Loader2 className="h-3 w-3 animate-spin" />
                          <span>{t('common.loading')}</span>
                        </div>
                      ) : detailErr ? (
                        <p className="text-[11px] owl-text-danger break-all">{detailErr}</p>
                      ) : detail && detail.files.length > 0 ? (
                        <div className="space-y-0.5">
                          <div className="text-[10.5px] font-medium text-ink-muted">
                            {t('vcs.changedFilesCount', { count: detail.files.length })}
                          </div>
                          {detail.files.map((f) => {
                            const { name, dir } = splitFilePath(f.path);
                            return (
                              <button
                                key={`${f.status}:${f.path}`}
                                type="button"
                                onClick={() => vcs.openCommitDiff(commit, f.path, f.status)}
                                title={f.orig_path ? `${f.orig_path} → ${f.path}` : f.path}
                                className="flex w-full h-[24px] items-center gap-1.5 rounded px-1.5 text-left hover:bg-hover transition-colors"
                              >
                                <FileTypeIcon filename={name} className="h-3 w-3 shrink-0" />
                                <span className="truncate font-mono text-[11px] text-ink">
                                  {name}
                                </span>
                                {dir && (
                                  <span className="truncate font-mono text-[10px] text-ink-muted flex-1">
                                    {dir}
                                  </span>
                                )}
                                {!dir && <span className="flex-1" />}
                                <span
                                  className={`font-mono text-[10.5px] font-semibold shrink-0 ${statusLetterClass(
                                    f.status
                                  )}`}
                                >
                                  {f.status}
                                </span>
                              </button>
                            );
                          })}
                        </div>
                      ) : (
                        <p className="text-[11px] text-ink-muted">{t('vcs.noChangedFiles')}</p>
                      )}
                    </div>
                  )}
                </div>
              );
            })}

            {vcs.historyHasMore && (
              <div className="p-2 text-center">
                <button
                  type="button"
                  disabled={vcs.historyLoadingMore}
                  onClick={() => void vcs.loadMoreHistory()}
                  className="inline-flex items-center gap-1.5 rounded-md border border-hairline bg-elevated px-3 py-1 text-[11px] text-ink-secondary hover:bg-hover hover:text-ink transition-colors disabled:opacity-50"
                >
                  {vcs.historyLoadingMore && <Loader2 className="h-3 w-3 animate-spin" />}
                  <span>{t('vcs.loadMoreCommits')}</span>
                </button>
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  );
};
