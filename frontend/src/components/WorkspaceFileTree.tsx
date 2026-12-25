import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  ChevronRight,
  ChevronsDownUp,
  Copy,
  Eye,
  Folder,
  FolderOpen,
  Loader2,
  Paperclip,
  RefreshCw,
  Search,
  X,
} from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type { Workspace, WorkspaceFileEntry, WorkspaceTreeEntry } from '../types/owl';
import { isImageFilePath } from '../utils/messageRefs';
import { FileTypeIcon } from './FileTypeIcon';
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from './ui/context-menu';

const DIMMED_DIR_NAMES = new Set([
  '.git',
  'node_modules',
  'dist',
  'build',
  'bin',
  '.next',
  '.turbo',
  'vendor',
  '__pycache__',
  '.venv',
  'target',
  '.cache',
]);

function formatCompactSize(bytes?: number): string {
  if (!bytes || bytes <= 0) return '';
  if (bytes < 1024) return `${bytes}B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)}K`;
  return `${(bytes / (1024 * 1024)).toFixed(1)}M`;
}

interface WorkspaceFileTreeProps {
  workspace: Workspace;
  sessionId?: string | null;
  hideHeader?: boolean;
  externalSearchOpen?: boolean;
  collapseSignal?: number;
  refreshSignal?: number;
  onLoadingChange?: (loading: boolean) => void;
}

export const WorkspaceFileTree: React.FC<WorkspaceFileTreeProps> = ({
  workspace,
  sessionId,
  hideHeader = false,
  externalSearchOpen,
  collapseSignal = 0,
  refreshSignal = 0,
  onLoadingChange,
}) => {
  const { t } = useTranslation();
  const openFilePreview = useOwlStore((s) => s.openFilePreview);
  const attachDroppedFiles = useOwlStore((s) => s.attachDroppedFiles);
  const pushToast = useOwlStore((s) => s.pushToast);

  const [rootEntries, setRootEntries] = useState<WorkspaceTreeEntry[]>([]);
  const [rootLoading, setRootLoading] = useState(false);
  const [rootError, setRootError] = useState<string | null>(null);

  const [expandedDirs, setExpandedDirs] = useState<Record<string, boolean>>({});
  const [childrenByDir, setChildrenByDir] = useState<Record<string, WorkspaceTreeEntry[]>>({});
  const [loadingDirs, setLoadingDirs] = useState<Record<string, boolean>>({});
  const [selectedPath, setSelectedPath] = useState<string | null>(null);

  const [internalSearchOpen, setInternalSearchOpen] = useState(false);
  const searchOpen = externalSearchOpen !== undefined ? externalSearchOpen : internalSearchOpen;
  const setSearchOpen = (updater: (prev: boolean) => boolean) => {
    setInternalSearchOpen(updater);
  };
  const [searchQuery, setSearchQuery] = useState('');
  const [searchResults, setSearchResults] = useState<WorkspaceFileEntry[]>([]);
  const [searching, setSearching] = useState(false);

  useEffect(() => {
    if (!searchOpen) {
      setSearchQuery('');
    }
  }, [searchOpen]);

  useEffect(() => {
    onLoadingChange?.(rootLoading);
  }, [rootLoading, onLoadingChange]);

  const pathsSignature = useMemo(
    () => (workspace.paths ?? []).map((p) => `${p.id}:${p.path}:${p.readonly}`).join('|'),
    [workspace.paths]
  );

  const loadRoot = useCallback(async () => {
    setRootLoading(true);
    setRootError(null);
    try {
      const list = await owlApi.listWorkspaceTree(workspace.id);
      setRootEntries(list);
    } catch (err) {
      setRootError(err instanceof Error ? err.message : String(err));
      setRootEntries([]);
    } finally {
      setRootLoading(false);
    }
  }, [workspace.id]);

  // Reset tree state when switching workspace or modifying mounted folders
  useEffect(() => {
    setExpandedDirs({});
    setChildrenByDir({});
    setLoadingDirs({});
    setSelectedPath(null);
    setSearchQuery('');
    setSearchResults([]);
    void loadRoot();
  }, [workspace.id, pathsSignature, loadRoot]);

  // Debounced workspace-wide filename filter
  useEffect(() => {
    const q = searchQuery.trim();
    if (!searchOpen || !q) {
      setSearchResults([]);
      setSearching(false);
      return;
    }
    let cancelled = false;
    setSearching(true);
    const timer = window.setTimeout(() => {
      void owlApi
        .searchWorkspaceFiles(workspace.id, q, 60)
        .then((res) => {
          if (!cancelled) setSearchResults(res);
        })
        .catch(() => {
          if (!cancelled) setSearchResults([]);
        })
        .finally(() => {
          if (!cancelled) setSearching(false);
        });
    }, 120);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [workspace.id, searchOpen, searchQuery]);

  const loadDirectoryChildren = useCallback(
    async (dirPath: string) => {
      setLoadingDirs((prev) => ({ ...prev, [dirPath]: true }));
      try {
        const list = await owlApi.listWorkspaceTree(workspace.id, dirPath);
        setChildrenByDir((prev) => ({ ...prev, [dirPath]: list }));
      } catch (err) {
        pushToast({
          level: 'error',
          title: t('details.fileTreeLoadFailed'),
          description: err instanceof Error ? err.message : String(err),
        });
      } finally {
        setLoadingDirs((prev) => ({ ...prev, [dirPath]: false }));
      }
    },
    [workspace.id, pushToast, t]
  );

  const handleToggleDir = (entry: WorkspaceTreeEntry) => {
    setSelectedPath(entry.path);
    const isCurrentlyOpen = Boolean(expandedDirs[entry.path]);
    if (isCurrentlyOpen) {
      setExpandedDirs((prev) => ({ ...prev, [entry.path]: false }));
      return;
    }
    setExpandedDirs((prev) => ({ ...prev, [entry.path]: true }));
    if (childrenByDir[entry.path] === undefined) {
      void loadDirectoryChildren(entry.path);
    }
  };

  const handleRefreshAll = async () => {
    await loadRoot();
    const openDirs = Object.entries(expandedDirs)
      .filter(([, open]) => open)
      .map(([dirPath]) => dirPath);
    if (openDirs.length > 0) {
      await Promise.all(openDirs.map((dirPath) => loadDirectoryChildren(dirPath)));
    }
  };

  const handleCollapseAll = () => {
    setExpandedDirs({});
  };

  useEffect(() => {
    if (collapseSignal > 0) {
      setExpandedDirs({});
    }
  }, [collapseSignal]);

  useEffect(() => {
    if (refreshSignal > 0) {
      void handleRefreshAll();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [refreshSignal]);

  const handlePreviewFile = (filePath: string) => {
    setSelectedPath(filePath);
    openFilePreview({
      path: filePath,
      sessionId: sessionId || undefined,
      workspaceId: workspace.id,
    });
  };

  const handleAttachToChat = (entry: { path: string; name: string; is_dir: boolean }) => {
    attachDroppedFiles([
      {
        path: entry.path,
        name: entry.name,
        is_dir: entry.is_dir,
        is_image: !entry.is_dir && isImageFilePath(entry.path),
      },
    ]);
    pushToast({
      level: 'info',
      title: t('details.fileTreeAttached'),
      description: entry.name,
    });
  };

  const handleCopyPath = (rawPath: string) => {
    void navigator.clipboard?.writeText(rawPath).then(() => {
      pushToast({ level: 'success', title: t('common.copied'), description: rawPath });
    });
  };

  const handleRevealInOS = async (rawPath: string) => {
    try {
      await owlApi.revealFile({
        path: rawPath,
        session_id: sessionId || undefined,
        workspace_id: workspace.id,
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('filePreview.revealFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const renderTreeNodes = (entries: WorkspaceTreeEntry[], depth: number): React.ReactNode => {
    return entries.map((entry) => {
      const isExpanded = Boolean(expandedDirs[entry.path]);
      const isLoading = Boolean(loadingDirs[entry.path]);
      const isSelected = selectedPath === entry.path;
      const isDimmed = entry.is_dir && DIMMED_DIR_NAMES.has(entry.name);
      const children = childrenByDir[entry.path];

      return (
        <div key={entry.path}>
          <ContextMenu>
            <ContextMenuTrigger asChild>
              <div
                role="treeitem"
                aria-expanded={entry.is_dir ? isExpanded : undefined}
                aria-selected={isSelected}
                onClick={() => {
                  if (entry.is_dir) {
                    handleToggleDir(entry);
                  } else {
                    handlePreviewFile(entry.path);
                  }
                }}
                style={{ paddingLeft: `${depth * 13 + 8}px` }}
                title={entry.relative_path || entry.path}
                className={`group relative flex h-[28px] items-center gap-1.5 pr-2 text-xs cursor-pointer select-none transition-colors duration-100 ${
                  isSelected
                    ? 'bg-active text-ink font-medium'
                    : isDimmed
                    ? 'text-ink-muted hover:bg-hover hover:text-ink-secondary'
                    : 'text-ink-secondary hover:bg-hover hover:text-ink'
                }`}
              >
                {/* VS Code-style subtle vertical indent guides */}
                {depth > 0 &&
                  Array.from({ length: depth }).map((_, lvl) => (
                    <span
                      key={lvl}
                      aria-hidden="true"
                      style={{ left: `${lvl * 13 + 13}px` }}
                      className="pointer-events-none absolute top-0 bottom-0 w-px bg-hairline/75"
                    />
                  ))}

                {entry.is_dir ? (
                  <span className="flex h-3.5 w-3.5 shrink-0 items-center justify-center text-ink-muted">
                    {isLoading ? (
                      <Loader2 className="h-3 w-3 animate-spin" />
                    ) : (
                      <ChevronRight
                        className={`h-3 w-3 transition-transform duration-150 ${
                          isExpanded ? 'rotate-90' : ''
                        }`}
                      />
                    )}
                  </span>
                ) : (
                  <span className="h-3.5 w-3.5 shrink-0" />
                )}

                {entry.is_dir ? (
                  isExpanded ? (
                    <FolderOpen className="h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400/90" />
                  ) : (
                    <Folder className="h-3.5 w-3.5 shrink-0 text-amber-600/85 dark:text-amber-400/80" />
                  )
                ) : (
                  <FileTypeIcon filename={entry.name} className="h-3.5 w-3.5 shrink-0" />
                )}

                <span className="truncate flex-1 leading-[1.45] py-[1px] font-mono text-[11.5px]">
                  {entry.name}
                </span>

                {!entry.is_dir && entry.size_bytes !== undefined && entry.size_bytes > 0 && (
                  <span className="text-[10px] font-mono text-ink-muted/80 tabular-nums shrink-0 group-hover:hidden">
                    {formatCompactSize(entry.size_bytes)}
                  </span>
                )}

                {/* Quick hover actions */}
                <div className="hidden group-hover:flex items-center gap-0.5 shrink-0">
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      handleAttachToChat(entry);
                    }}
                    title={t('details.fileTreeAttachToChat')}
                    className="rounded p-0.5 text-ink-muted hover:bg-active hover:text-ink transition-colors"
                  >
                    <Paperclip className="h-3 w-3" />
                  </button>
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      handleCopyPath(entry.path);
                    }}
                    title={t('filePreview.copyPath')}
                    className="rounded p-0.5 text-ink-muted hover:bg-active hover:text-ink transition-colors"
                  >
                    <Copy className="h-3 w-3" />
                  </button>
                </div>
              </div>
            </ContextMenuTrigger>
            <ContextMenuContent>
              {!entry.is_dir && (
                <ContextMenuItem onClick={() => handlePreviewFile(entry.path)}>
                  <Eye className="h-3.5 w-3.5 text-ink-muted" />
                  <span>{t('details.fileTreePreview')}</span>
                </ContextMenuItem>
              )}
              <ContextMenuItem onClick={() => handleAttachToChat(entry)}>
                <Paperclip className="h-3.5 w-3.5 text-ink-muted" />
                <span>{t('details.fileTreeAttachToChat')}</span>
              </ContextMenuItem>
              <ContextMenuItem onClick={() => handleCopyPath(entry.path)}>
                <Copy className="h-3.5 w-3.5 text-ink-muted" />
                <span>{t('filePreview.copyPath')}</span>
              </ContextMenuItem>
              <ContextMenuSeparator />
              <ContextMenuItem onClick={() => void handleRevealInOS(entry.path)}>
                <FolderOpen className="h-3.5 w-3.5 text-ink-muted" />
                <span>
                  {entry.is_dir
                    ? t('filePreview.openInFileManager')
                    : t('filePreview.revealInFolder')}
                </span>
              </ContextMenuItem>
            </ContextMenuContent>
          </ContextMenu>

          {entry.is_dir && isExpanded && (
            <div className="owl-collapse-enter">
              {isLoading && children === undefined ? (
                <div
                  style={{ paddingLeft: `${(depth + 1) * 13 + 22}px` }}
                  className="py-1 text-[11px] text-ink-muted"
                >
                  {t('common.loading')}
                </div>
              ) : children && children.length === 0 ? (
                <div
                  style={{ paddingLeft: `${(depth + 1) * 13 + 22}px` }}
                  className="py-1 text-[11px] italic text-ink-muted"
                >
                  {t('details.fileTreeEmptyDir')}
                </div>
              ) : children ? (
                renderTreeNodes(children, depth + 1)
              ) : null}
            </div>
          )}
        </div>
      );
    });
  };

  return (
    <div className="flex flex-1 min-h-0 flex-col bg-canvas/85 dark:bg-sidebar/50">
      {/* VS Code Explorer Header Bar (hidden when hosted inside collapsible pane header) */}
      {!hideHeader && (
        <div className="flex items-center justify-between gap-1.5 border-b border-hairline bg-panel/80 px-3 py-1.5 select-none shrink-0">
          <div className="flex items-center gap-1.5 min-w-0">
            <span className="text-[11px] font-semibold uppercase tracking-wider text-ink-secondary truncate">
              {t('details.fileTreeTitle')}
            </span>
          </div>
          <div className="flex items-center gap-0.5 shrink-0">
            <button
              type="button"
              onClick={() => {
                setSearchOpen((v) => {
                  if (v) setSearchQuery('');
                  return !v;
                });
              }}
              title={t('details.fileTreeFilter')}
              className={`rounded p-1 transition-colors ${
                searchOpen
                  ? 'bg-active text-ink'
                  : 'text-ink-muted hover:bg-hover hover:text-ink'
              }`}
            >
              <Search className="h-3.5 w-3.5" />
            </button>
            <button
              type="button"
              onClick={handleCollapseAll}
              title={t('details.fileTreeCollapseAll')}
              className="rounded p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors"
            >
              <ChevronsDownUp className="h-3.5 w-3.5" />
            </button>
            <button
              type="button"
              disabled={rootLoading}
              onClick={() => void handleRefreshAll()}
              title={t('common.refresh')}
              className="rounded p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors disabled:opacity-40"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${rootLoading ? 'animate-spin' : ''}`} />
            </button>
          </div>
        </div>
      )}

      {/* Optional Quick Filter Bar */}
      {searchOpen && (
        <div className="owl-collapse-enter flex items-center gap-1.5 border-b border-hairline bg-canvas px-2.5 py-1.5 shrink-0">
          <Search className="h-3.5 w-3.5 text-ink-muted shrink-0" />
          <input
            type="text"
            autoFocus
            value={searchQuery}
            onChange={(e) => setSearchQuery(e.target.value)}
            placeholder={t('details.fileTreeFilterPlaceholder')}
            className="flex-1 min-w-0 bg-transparent text-xs text-ink placeholder:text-ink-muted focus:outline-none"
          />
          {searching && <Loader2 className="h-3 w-3 animate-spin text-ink-muted shrink-0" />}
          {searchQuery && (
            <button
              type="button"
              onClick={() => setSearchQuery('')}
              className="rounded p-0.5 text-ink-muted hover:text-ink"
            >
              <X className="h-3 w-3" />
            </button>
          )}
        </div>
      )}

      {/* Explorer Scroll Viewport */}
      <div role="tree" className="flex-1 overflow-y-auto py-1">
        {searchOpen && searchQuery.trim() ? (
          searching && searchResults.length === 0 ? (
            <div className="flex items-center gap-2 px-3 py-4 text-xs text-ink-muted">
              <Loader2 className="h-3.5 w-3.5 animate-spin" />
              <span>{t('common.loading')}</span>
            </div>
          ) : searchResults.length === 0 ? (
            <p className="px-3 py-6 text-center text-xs text-ink-muted">
              {t('details.fileTreeNoMatches')}
            </p>
          ) : (
            <div className="space-y-0.5">
              {searchResults.map((entry) => (
                <ContextMenu key={entry.path}>
                  <ContextMenuTrigger asChild>
                    <div
                      onClick={() => {
                        if (!entry.is_dir) {
                          handlePreviewFile(entry.path);
                        } else {
                          handleAttachToChat(entry);
                        }
                      }}
                      title={entry.relative_path}
                      className="group flex items-center gap-1.5 px-2.5 py-1.5 text-xs text-ink-secondary hover:bg-hover hover:text-ink cursor-pointer transition-colors"
                    >
                      {entry.is_dir ? (
                        <Folder className="h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400/80" />
                      ) : (
                        <FileTypeIcon filename={entry.name} className="h-3.5 w-3.5 shrink-0" />
                      )}
                      <div className="min-w-0 flex-1">
                        <div className="truncate font-mono text-[11.5px] text-ink leading-[1.45]">
                          {entry.name}
                        </div>
                        <div className="truncate font-mono text-[10px] text-ink-muted leading-[1.45]">
                          {entry.relative_path}
                        </div>
                      </div>
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          handleAttachToChat(entry);
                        }}
                        title={t('details.fileTreeAttachToChat')}
                        className="opacity-0 group-hover:opacity-100 rounded p-1 text-ink-muted hover:bg-active hover:text-ink transition-all shrink-0"
                      >
                        <Paperclip className="h-3 w-3" />
                      </button>
                    </div>
                  </ContextMenuTrigger>
                  <ContextMenuContent>
                    {!entry.is_dir && (
                      <ContextMenuItem onClick={() => handlePreviewFile(entry.path)}>
                        <Eye className="h-3.5 w-3.5 text-ink-muted" />
                        <span>{t('details.fileTreePreview')}</span>
                      </ContextMenuItem>
                    )}
                    <ContextMenuItem onClick={() => handleAttachToChat(entry)}>
                      <Paperclip className="h-3.5 w-3.5 text-ink-muted" />
                      <span>{t('details.fileTreeAttachToChat')}</span>
                    </ContextMenuItem>
                    <ContextMenuItem onClick={() => handleCopyPath(entry.path)}>
                      <Copy className="h-3.5 w-3.5 text-ink-muted" />
                      <span>{t('filePreview.copyPath')}</span>
                    </ContextMenuItem>
                    <ContextMenuSeparator />
                    <ContextMenuItem onClick={() => void handleRevealInOS(entry.path)}>
                      <FolderOpen className="h-3.5 w-3.5 text-ink-muted" />
                      <span>
                        {entry.is_dir
                          ? t('filePreview.openInFileManager')
                          : t('filePreview.revealInFolder')}
                      </span>
                    </ContextMenuItem>
                  </ContextMenuContent>
                </ContextMenu>
              ))}
            </div>
          )
        ) : rootLoading && rootEntries.length === 0 ? (
          <div className="flex items-center gap-2 px-3 py-5 text-xs text-ink-muted">
            <Loader2 className="h-3.5 w-3.5 animate-spin" />
            <span>{t('common.loading')}</span>
          </div>
        ) : rootError ? (
          <div className="px-3 py-4 text-xs text-rose-600 dark:text-rose-400 break-all">
            {rootError}
          </div>
        ) : rootEntries.length === 0 ? (
          <p className="px-3 py-6 text-center text-xs text-ink-muted">
            {t('details.fileTreeEmptyDir')}
          </p>
        ) : (
          renderTreeNodes(rootEntries, 0)
        )}
      </div>
    </div>
  );
};
