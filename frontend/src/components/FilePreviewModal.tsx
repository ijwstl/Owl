import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  AlertCircle,
  Check,
  Code2,
  Copy,
  Eye,
  FileWarning,
  FolderOpen,
  Loader2,
  PenTool,
  Save,
  Search,
  X,
  ZoomIn,
  ZoomOut,
} from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type { FilePreviewResult } from '../types/owl';
import { FileEditorHost, matchFileEditorForPath } from './FileEditorHost';
import { FileTypeIcon } from './FileTypeIcon';
import { Dialog, DialogContent, DialogTitle } from './ui/dialog';
import { Badge } from './ui/badge';
import {
  CodeSearchBar,
  computeLineMatches,
  renderHighlightedLine,
} from './CodeSearchBar';

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

function formatDuration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return '';
  const total = Math.floor(seconds);
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  if (h > 0) {
    return `${h}:${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`;
  }
  return `${m}:${String(s).padStart(2, '0')}`;
}

export const FilePreviewModal: React.FC = () => {
  const { t } = useTranslation();
  const target = useOwlStore((s) => s.filePreviewTarget);
  const closeFilePreview = useOwlStore((s) => s.closeFilePreview);
  const activeSessionId = useOwlStore((s) => s.activeSessionId);
  const sessions = useOwlStore((s) => s.sessions);
  const activeFileEditors = useOwlStore((s) => s.activeFileEditors);
  const pushToast = useOwlStore((s) => s.pushToast);

  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [data, setData] = useState<FilePreviewResult | null>(null);
  const [copiedPath, setCopiedPath] = useState(false);
  const [copiedCode, setCopiedCode] = useState(false);

  // Custom file editor plugin states (e.g. built-in Excalidraw or third-party iframe editors)
  const [editorViewMode, setEditorViewMode] = useState<'editor' | 'source'>('editor');
  const [editorDirty, setEditorDirty] = useState(false);
  const [editorReadOnly, setEditorReadOnly] = useState(false);
  const [editorSaving, setEditorSaving] = useState(false);
  const [editorSaveSignal, setEditorSaveSignal] = useState(0);

  // Media preview states (images & videos)
  const [imageZoom, setImageZoom] = useState<'fit' | number>('fit');
  const [imageDims, setImageDims] = useState<{ w: number; h: number } | null>(null);
  const [videoMeta, setVideoMeta] = useState<{ w: number; h: number; duration: number } | null>(null);
  const [mediaLoadError, setMediaLoadError] = useState(false);
  const [svgViewMode, setSvgViewMode] = useState<'preview' | 'source'>('preview');

  // In-modal Ctrl/Cmd+F search state
  const [searchOpen, setSearchOpen] = useState(false);
  const [searchQuery, setSearchQuery] = useState('');
  const [caseSensitive, setCaseSensitive] = useState(false);
  const [activeMatchIndex, setActiveMatchIndex] = useState(0);
  const [focusNonce, setFocusNonce] = useState(0);

  const highlightLineRef = useRef<HTMLTableRowElement | null>(null);
  const activeMarkRef = useRef<HTMLElement | null>(null);

  const resolvedSessionId = target?.sessionId || activeSessionId || undefined;
  const resolvedWorkspaceId = useMemo(() => {
    if (target?.workspaceId) return target.workspaceId;
    if (resolvedSessionId) {
      const s = sessions.find((item) => item.id === resolvedSessionId);
      if (s?.workspace_id) return s.workspace_id;
    }
    return undefined;
  }, [target?.workspaceId, resolvedSessionId, sessions]);

  useEffect(() => {
    if (!target?.path) {
      setData(null);
      setError(null);
      setLoading(false);
      setImageZoom('fit');
      setImageDims(null);
      setVideoMeta(null);
      setMediaLoadError(false);
      setSvgViewMode('preview');
      return;
    }

    let cancelled = false;
    setLoading(true);
    setError(null);
    setData(null);
    setImageZoom('fit');
    setImageDims(null);
    setVideoMeta(null);
    setMediaLoadError(false);
    setSvgViewMode('preview');
    setEditorViewMode('editor');
    setEditorDirty(false);
    setEditorReadOnly(false);
    setEditorSaving(false);

    void owlApi
      .previewFile({
        path: target.path,
        session_id: resolvedSessionId,
        workspace_id: resolvedWorkspaceId,
      })
      .then((res) => {
        if (!cancelled) {
          setData(res);
          setLoading(false);
        }
      })
      .catch((err) => {
        if (!cancelled) {
          setError(err instanceof Error ? err.message : String(err));
          setLoading(false);
        }
      });

    return () => {
      cancelled = true;
    };
  }, [target?.path, resolvedSessionId, resolvedWorkspaceId]);

  const effectiveStartLine = target?.startLine || data?.start_line || 0;
  const effectiveEndLine = target?.endLine || data?.end_line || effectiveStartLine;

  const matchedEditor = useMemo(
    () => matchFileEditorForPath(data?.path || target?.path, activeFileEditors),
    [data?.path, target?.path, activeFileEditors]
  );
  const isCustomEditorActive = Boolean(
    matchedEditor && editorViewMode === 'editor' && !loading && !error && data
  );

  const isSvgDual = Boolean(
    !isCustomEditorActive && data && data.ext === '.svg' && !data.is_binary && data.content
  );
  const isImagePreview = Boolean(
    !isCustomEditorActive &&
      data &&
      data.media_kind === 'image' &&
      (!isSvgDual || svgViewMode === 'preview')
  );
  const isVideoPreview = Boolean(!isCustomEditorActive && data && data.media_kind === 'video');
  const showTextCode = Boolean(
    !isCustomEditorActive && data && !isImagePreview && !isVideoPreview && !data.is_binary
  );

  const rawMediaUrl = useMemo(() => {
    if (!data?.path) return '';
    return owlApi.rawFileUrl({
      path: data.path,
      session_id: resolvedSessionId,
      workspace_id: resolvedWorkspaceId,
    });
  }, [data?.path, resolvedSessionId, resolvedWorkspaceId]);

  const lines = useMemo(() => {
    if (!showTextCode || !data) return [];
    return data.content.split('\n');
  }, [showTextCode, data]);

  const { matchesByLine, totalMatches } = useMemo(
    () => computeLineMatches(lines, searchOpen ? searchQuery : '', caseSensitive),
    [lines, searchOpen, searchQuery, caseSensitive]
  );

  // Reset search when switching files or closing modal
  useEffect(() => {
    if (!target?.path) {
      setSearchOpen(false);
      setSearchQuery('');
      setActiveMatchIndex(0);
    } else {
      setActiveMatchIndex(0);
    }
  }, [target?.path]);

  useEffect(() => {
    setActiveMatchIndex(0);
  }, [searchQuery, caseSensitive]);

  // Intercept Ctrl+S / Cmd+S while editing in a custom file editor plugin
  useEffect(() => {
    if (!target?.path || !isCustomEditorActive || !matchedEditor?.can_edit || editorReadOnly) {
      return;
    }
    const handleSaveKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 's') {
        e.preventDefault();
        e.stopPropagation();
        setEditorSaveSignal((n) => n + 1);
      }
    };
    window.addEventListener('keydown', handleSaveKey, true);
    return () => window.removeEventListener('keydown', handleSaveKey, true);
  }, [target?.path, isCustomEditorActive, matchedEditor?.can_edit, editorReadOnly]);

  // Intercept Ctrl+F / Cmd+F while previewing text code
  useEffect(() => {
    if (!target?.path || !showTextCode || loading) return;
    const handleKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'f') {
        e.preventDefault();
        e.stopPropagation();
        setSearchOpen(true);
        setFocusNonce((n) => n + 1);
      }
    };
    window.addEventListener('keydown', handleKeyDown, true);
    return () => window.removeEventListener('keydown', handleKeyDown, true);
  }, [target?.path, showTextCode, loading]);

  useEffect(() => {
    if (searchOpen && searchQuery && totalMatches > 0 && activeMarkRef.current) {
      activeMarkRef.current.scrollIntoView({ behavior: 'smooth', block: 'center', inline: 'nearest' });
    }
  }, [searchOpen, searchQuery, totalMatches, activeMatchIndex]);

  const handlePrevMatch = useCallback(() => {
    if (totalMatches <= 0) return;
    setActiveMatchIndex((i) => (i - 1 + totalMatches) % totalMatches);
  }, [totalMatches]);

  const handleNextMatch = useCallback(() => {
    if (totalMatches <= 0) return;
    setActiveMatchIndex((i) => (i + 1) % totalMatches);
  }, [totalMatches]);

  useEffect(() => {
    if (!loading && showTextCode && effectiveStartLine > 0 && highlightLineRef.current) {
      highlightLineRef.current.scrollIntoView({ behavior: 'smooth', block: 'center' });
    }
  }, [loading, showTextCode, effectiveStartLine]);

  const handleCopyPath = () => {
    const p = data?.path || target?.path || '';
    if (!p) return;
    void navigator.clipboard?.writeText(p).then(() => {
      setCopiedPath(true);
      setTimeout(() => setCopiedPath(false), 1500);
    });
  };

  const handleCopyCode = () => {
    if (!data?.content) return;
    void navigator.clipboard?.writeText(data.content).then(() => {
      setCopiedCode(true);
      setTimeout(() => setCopiedCode(false), 1500);
    });
  };

  const handleReveal = async () => {
    const p = data?.path || target?.path || '';
    if (!p) return;
    try {
      await owlApi.revealFile({
        path: p,
        session_id: resolvedSessionId,
        workspace_id: resolvedWorkspaceId,
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('filePreview.revealFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const adjustImageZoom = (delta: number) => {
    setImageZoom((prev) => {
      const base = prev === 'fit' ? 1 : prev;
      return Math.min(4, Math.max(0.25, +(base + delta).toFixed(2)));
    });
  };

  const displayName =
    data?.name ||
    (target?.path || '')
      .replace(/^file:\/\//i, '')
      .replace(/#L\d+(?:-L?\d+)?$/i, '')
      .split(/[\\/]/)
      .pop() ||
    target?.path ||
    '';

  const headerMetaText = useMemo(() => {
    if (!data) return '';
    if (isImagePreview) {
      const parts: string[] = [];
      if (imageDims) parts.push(`${imageDims.w} × ${imageDims.h}`);
      parts.push(formatBytes(data.size_bytes));
      return parts.join(' · ');
    }
    if (isVideoPreview) {
      const parts: string[] = [];
      if (videoMeta && videoMeta.w > 0 && videoMeta.h > 0) {
        parts.push(`${videoMeta.w} × ${videoMeta.h}`);
      }
      if (videoMeta && videoMeta.duration > 0) {
        parts.push(formatDuration(videoMeta.duration));
      }
      parts.push(formatBytes(data.size_bytes));
      return parts.join(' · ');
    }
    if (data.is_binary) return formatBytes(data.size_bytes);
    return `${data.total_lines} ${t('filePreview.lines')} · ${formatBytes(data.size_bytes)}`;
  }, [data, isImagePreview, isVideoPreview, imageDims, videoMeta, t]);

  return (
    <Dialog open={Boolean(target)} onOpenChange={(open) => !open && closeFilePreview()}>
      <DialogContent
        hideClose
        className={`${
          isCustomEditorActive ? 'max-w-[94vw] w-[94vw] h-[88vh]' : 'max-w-4xl w-[92vw] h-[82vh]'
        } p-0 gap-0 overflow-hidden flex flex-col border-hairline-strong bg-panel transition-[max-width,height] duration-150`}
      >
        <DialogTitle className="sr-only">
          {t('filePreview.title')}: {displayName}
        </DialogTitle>

        {/* Unified Top Header */}
        <div className="flex items-center justify-between gap-3 border-b border-hairline bg-panel px-4 py-2.5 shrink-0">
          <div className="flex items-center gap-2.5 min-w-0">
            <FileTypeIcon filename={displayName} className="h-4 w-4" />
            <div className="min-w-0">
              <div className="flex items-center gap-2">
                <span className="font-mono text-sm font-semibold text-ink truncate">
                  {displayName}
                </span>
                {showTextCode && effectiveStartLine > 0 && (
                  <Badge variant="outline" className="font-mono text-[10px] px-1.5 py-0">
                    {effectiveEndLine > effectiveStartLine
                      ? `L${effectiveStartLine}-${effectiveEndLine}`
                      : `L${effectiveStartLine}`}
                  </Badge>
                )}
                {(data?.mime_type || data?.language) && !isCustomEditorActive && (
                  <Badge variant="secondary" className="font-mono text-[10px] px-1.5 py-0 lowercase">
                    {isImagePreview || isVideoPreview
                      ? (data.ext || '').replace(/^\./, '') || data.media_kind
                      : data.language}
                  </Badge>
                )}
                {matchedEditor && (
                  <Badge variant="secondary" className="text-[10px] px-1.5 py-0 gap-1">
                    <PenTool className="h-2.5 w-2.5" />
                    <span>{matchedEditor.title}</span>
                  </Badge>
                )}
                {isCustomEditorActive && editorReadOnly && (
                  <Badge variant="outline" className="text-[10px] px-1.5 py-0 text-ink-muted">
                    {t('filePreview.editorReadOnly')}
                  </Badge>
                )}
                {isCustomEditorActive && editorDirty && !editorReadOnly && (
                  <span className="inline-flex items-center gap-1 rounded-full bg-amber-500/15 px-2 py-0.5 text-[10px] font-medium text-amber-700 dark:text-amber-300">
                    <span className="h-1.5 w-1.5 rounded-full bg-amber-500" />
                    <span>{t('filePreview.editorUnsaved')}</span>
                  </span>
                )}
              </div>
              <p
                className="font-mono text-[11px] text-ink-muted truncate"
                title={data?.path || target?.path}
              >
                {data?.relative_path || data?.path || target?.path}
              </p>
            </div>
          </div>

          <div className="flex items-center gap-1.5 shrink-0">
            {headerMetaText && (
              <span className="hidden sm:inline font-mono text-[11px] text-ink-muted mr-1 tabular-nums">
                {headerMetaText}
              </span>
            )}

            {/* Custom File Editor Plugin / Source (or Image) switcher */}
            {matchedEditor && data && (
              <div className="inline-flex items-center rounded-md border border-hairline bg-panel p-0.5 text-[11px]">
                <button
                  type="button"
                  onClick={() => setEditorViewMode('editor')}
                  className={`inline-flex items-center gap-1 rounded px-1.5 py-0.5 transition-colors ${
                    editorViewMode === 'editor'
                      ? 'bg-active text-ink font-medium'
                      : 'text-ink-muted hover:text-ink'
                  }`}
                >
                  <PenTool className="h-3 w-3" />
                  <span>{matchedEditor.title}</span>
                </button>
                <button
                  type="button"
                  onClick={() => setEditorViewMode('source')}
                  className={`inline-flex items-center gap-1 rounded px-1.5 py-0.5 transition-colors ${
                    editorViewMode === 'source'
                      ? 'bg-active text-ink font-medium'
                      : 'text-ink-muted hover:text-ink'
                  }`}
                >
                  {data.is_binary && data.media_kind === 'image' ? (
                    <>
                      <Eye className="h-3 w-3" />
                      <span>{t('filePreview.viewPreview')}</span>
                    </>
                  ) : (
                    <>
                      <Code2 className="h-3 w-3" />
                      <span>{t('filePreview.viewSource')}</span>
                    </>
                  )}
                </button>
              </div>
            )}

            {/* Save button for editable custom file editors */}
            {isCustomEditorActive && matchedEditor?.can_edit && !editorReadOnly && (
              <button
                type="button"
                disabled={editorSaving || !editorDirty}
                onClick={() => setEditorSaveSignal((n) => n + 1)}
                title={t('filePreview.editorSaveShortcut')}
                className={`inline-flex items-center gap-1 rounded-md border px-2 py-1 text-xs font-medium transition-colors disabled:opacity-45 ${
                  editorDirty
                    ? 'border-amber-500/40 bg-amber-500/15 text-amber-800 dark:text-amber-200 hover:bg-amber-500/25'
                    : 'border-hairline bg-panel text-ink-secondary hover:bg-hover hover:text-ink'
                }`}
              >
                {editorSaving ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                ) : (
                  <Save className="h-3.5 w-3.5" />
                )}
                <span className="hidden md:inline">{t('common.save')}</span>
              </button>
            )}

            {/* SVG Image / Source switcher */}
            {isSvgDual && (
              <div className="inline-flex items-center rounded-md border border-hairline bg-panel p-0.5 text-[11px]">
                <button
                  type="button"
                  onClick={() => setSvgViewMode('preview')}
                  className={`inline-flex items-center gap-1 rounded px-1.5 py-0.5 transition-colors ${
                    svgViewMode === 'preview'
                      ? 'bg-active text-ink font-medium'
                      : 'text-ink-muted hover:text-ink'
                  }`}
                >
                  <Eye className="h-3 w-3" />
                  <span>{t('filePreview.viewPreview')}</span>
                </button>
                <button
                  type="button"
                  onClick={() => setSvgViewMode('source')}
                  className={`inline-flex items-center gap-1 rounded px-1.5 py-0.5 transition-colors ${
                    svgViewMode === 'source'
                      ? 'bg-active text-ink font-medium'
                      : 'text-ink-muted hover:text-ink'
                  }`}
                >
                  <Code2 className="h-3 w-3" />
                  <span>{t('filePreview.viewSource')}</span>
                </button>
              </div>
            )}

            {/* Image zoom toolbar */}
            {isImagePreview && !mediaLoadError && (
              <div className="inline-flex items-center gap-0.5 rounded-md border border-hairline bg-panel px-1 py-0.5">
                <button
                  type="button"
                  onClick={() => adjustImageZoom(-0.25)}
                  title={t('filePreview.zoomOut')}
                  className="rounded p-0.5 text-ink-muted hover:bg-hover hover:text-ink transition-colors"
                >
                  <ZoomOut className="h-3.5 w-3.5" />
                </button>
                <button
                  type="button"
                  onClick={() => setImageZoom((z) => (z === 'fit' ? 1 : 'fit'))}
                  title={imageZoom === 'fit' ? t('filePreview.zoomActual') : t('filePreview.zoomFit')}
                  className="min-w-[42px] rounded px-1 py-0.5 font-mono text-[11px] text-ink-secondary hover:bg-hover hover:text-ink tabular-nums transition-colors"
                >
                  {imageZoom === 'fit' ? t('filePreview.zoomFit') : `${Math.round(imageZoom * 100)}%`}
                </button>
                <button
                  type="button"
                  onClick={() => adjustImageZoom(0.25)}
                  title={t('filePreview.zoomIn')}
                  className="rounded p-0.5 text-ink-muted hover:bg-hover hover:text-ink transition-colors"
                >
                  <ZoomIn className="h-3.5 w-3.5" />
                </button>
              </div>
            )}

            {showTextCode && data && (
              <button
                type="button"
                onClick={() => {
                  setSearchOpen((v) => !v);
                  setFocusNonce((n) => n + 1);
                }}
                title={t('filePreview.searchShortcut')}
                className={`inline-flex h-7 w-7 items-center justify-center rounded-md transition-colors ${
                  searchOpen
                    ? 'bg-active text-ink'
                    : 'text-ink-muted hover:bg-hover hover:text-ink'
                }`}
              >
                <Search className="h-3.5 w-3.5" />
              </button>
            )}

            <button
              type="button"
              onClick={handleCopyPath}
              title={t('filePreview.copyPath')}
              className="inline-flex items-center gap-1 rounded-md border border-hairline bg-panel px-2 py-1 text-xs text-ink-secondary hover:bg-hover hover:text-ink transition-colors"
            >
              {copiedPath ? (
                <>
                  <Check className="h-3.5 w-3.5 text-emerald-400" />
                  <span className="text-emerald-400">{t('common.copied')}</span>
                </>
              ) : (
                <>
                  <Copy className="h-3.5 w-3.5" />
                  <span className="hidden md:inline">{t('filePreview.copyPath')}</span>
                </>
              )}
            </button>

            {showTextCode && data && (
              <button
                type="button"
                onClick={handleCopyCode}
                title={t('filePreview.copyContent')}
                className="inline-flex items-center gap-1 rounded-md border border-hairline bg-panel px-2 py-1 text-xs text-ink-secondary hover:bg-hover hover:text-ink transition-colors"
              >
                {copiedCode ? (
                  <>
                    <Check className="h-3.5 w-3.5 text-emerald-400" />
                    <span className="text-emerald-400">{t('common.copied')}</span>
                  </>
                ) : (
                  <>
                    <Copy className="h-3.5 w-3.5" />
                    <span className="hidden md:inline">{t('common.copy')}</span>
                  </>
                )}
              </button>
            )}

            {data && (
              <button
                type="button"
                onClick={() => void handleReveal()}
                title={t('filePreview.revealInFolder')}
                className="inline-flex items-center gap-1 rounded-md border border-hairline bg-panel px-2 py-1 text-xs text-ink-secondary hover:bg-hover hover:text-ink transition-colors"
              >
                <FolderOpen className="h-3.5 w-3.5" />
              </button>
            )}

            <button
              type="button"
              onClick={closeFilePreview}
              aria-label={t('common.close')}
              className="inline-flex h-7 w-7 items-center justify-center rounded-md text-ink-muted hover:bg-hover hover:text-ink transition-colors"
            >
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        {/* Unified Framed Body (matches VCS Diff Modal white/themed outer frame) */}
        <div className="flex-1 min-h-0 overflow-hidden p-3 flex flex-col gap-2 bg-panel">
          {showTextCode && data && (
            <CodeSearchBar
              open={searchOpen}
              query={searchQuery}
              onQueryChange={setSearchQuery}
              caseSensitive={caseSensitive}
              onToggleCaseSensitive={() => setCaseSensitive((v) => !v)}
              activeIndex={activeMatchIndex}
              totalMatches={totalMatches}
              onPrev={handlePrevMatch}
              onNext={handleNextMatch}
              onClose={() => {
                setSearchOpen(false);
                setSearchQuery('');
              }}
              focusNonce={focusNonce}
            />
          )}

          {/* Truncated banner (text files only) */}
          {showTextCode && data?.truncated && (
            <div className="rounded-md border border-amber-500/30 bg-amber-500/10 px-2.5 py-1 text-[11px] owl-text-warning shrink-0">
              {t('filePreview.truncatedNotice')}
            </div>
          )}

          <div
            className={
              isCustomEditorActive
                ? 'flex-1 min-h-0 overflow-hidden rounded-md border border-hairline bg-canvas'
                : `owl-code-surface flex-1 min-h-0 overflow-auto rounded-md border border-zinc-800/90 text-[#e6e8ec] ${
                    isImagePreview ? 'owl-media-checkerboard' : 'bg-[#14161a]'
                  }`
            }
          >
            {loading ? (
              <div className="flex h-full items-center justify-center gap-2 text-sm text-zinc-400">
                <Loader2 className="h-4 w-4 animate-spin" />
                <span>{t('filePreview.loading')}</span>
              </div>
            ) : error ? (
              <div className="flex h-full flex-col items-center justify-center gap-2 p-6 text-center">
                <AlertCircle className="h-8 w-8 text-rose-400" />
                <p className="text-sm font-medium text-zinc-200">{t('filePreview.loadFailed')}</p>
                <p className="max-w-lg font-mono text-xs text-zinc-400 break-all">{error}</p>
              </div>
            ) : isCustomEditorActive && matchedEditor && data ? (
              <FileEditorHost
                key={`${matchedEditor.plugin_id}:${matchedEditor.id}:${data.path}`}
                editor={matchedEditor}
                filePath={data.path}
                sessionId={resolvedSessionId}
                workspaceId={resolvedWorkspaceId}
                saveSignal={editorSaveSignal}
                onDirtyChange={setEditorDirty}
                onReadOnlyChange={setEditorReadOnly}
                onSavingChange={setEditorSaving}
                onSaved={() => {
                  const targetPath = data.path || target?.path;
                  if (!targetPath) return;
                  void owlApi
                    .previewFile({
                      path: targetPath,
                      session_id: resolvedSessionId,
                      workspace_id: resolvedWorkspaceId,
                    })
                    .then((fresh) => {
                      setData(fresh);
                    })
                    .catch(() => {});
                }}
              />
            ) : isImagePreview ? (
              mediaLoadError ? (
                <div className="flex h-full flex-col items-center justify-center gap-2.5 p-6 text-center">
                  <FileWarning className="h-8 w-8 text-amber-400" />
                  <p className="text-sm font-medium text-zinc-200">{t('filePreview.imageLoadFailed')}</p>
                  <button
                    type="button"
                    onClick={() => void handleReveal()}
                    className="inline-flex items-center gap-1.5 rounded-md border border-zinc-700 bg-zinc-800 px-3 py-1.5 text-xs text-zinc-200 hover:bg-zinc-700 transition-colors"
                  >
                    <FolderOpen className="h-3.5 w-3.5" />
                    <span>{t('filePreview.revealInFolder')}</span>
                  </button>
                </div>
              ) : (
                <div className="flex min-h-full min-w-full items-center justify-center p-6">
                  <img
                    src={rawMediaUrl}
                    alt={displayName}
                    onLoad={(e) => {
                      const img = e.currentTarget;
                      if (img.naturalWidth > 0 && img.naturalHeight > 0) {
                        setImageDims({ w: img.naturalWidth, h: img.naturalHeight });
                      }
                    }}
                    onError={() => setMediaLoadError(true)}
                    onClick={() => setImageZoom((z) => (z === 'fit' ? 1 : 'fit'))}
                    style={
                      imageZoom === 'fit'
                        ? undefined
                        : {
                            width: imageDims ? `${Math.round(imageDims.w * imageZoom)}px` : `${Math.round(imageZoom * 100)}%`,
                            maxWidth: 'none',
                            maxHeight: 'none',
                          }
                    }
                    className={`rounded-md shadow-2xl transition-all duration-150 ${
                      imageZoom === 'fit'
                        ? 'max-h-[calc(82vh-130px)] max-w-full object-contain cursor-zoom-in'
                        : 'object-contain cursor-zoom-out'
                    }`}
                  />
                </div>
              )
            ) : isVideoPreview ? (
              mediaLoadError ? (
                <div className="flex h-full flex-col items-center justify-center gap-2.5 p-6 text-center">
                  <FileWarning className="h-8 w-8 text-amber-400" />
                  <p className="text-sm font-medium text-zinc-200">{t('filePreview.videoLoadFailed')}</p>
                  <p className="text-xs text-zinc-400">{t('filePreview.binaryDesc')}</p>
                  <button
                    type="button"
                    onClick={() => void handleReveal()}
                    className="inline-flex items-center gap-1.5 rounded-md border border-zinc-700 bg-zinc-800 px-3 py-1.5 text-xs text-zinc-200 hover:bg-zinc-700 transition-colors"
                  >
                    <FolderOpen className="h-3.5 w-3.5" />
                    <span>{t('filePreview.revealInFolder')}</span>
                  </button>
                </div>
              ) : (
                <div className="flex h-full w-full items-center justify-center p-5 bg-[#0d0f12]">
                  <video
                    key={rawMediaUrl}
                    src={rawMediaUrl}
                    controls
                    playsInline
                    preload="metadata"
                    onLoadedMetadata={(e) => {
                      const v = e.currentTarget;
                      setVideoMeta({
                        w: v.videoWidth || 0,
                        h: v.videoHeight || 0,
                        duration: v.duration || 0,
                      });
                    }}
                    onError={() => setMediaLoadError(true)}
                    className="max-h-full max-w-full rounded-lg bg-black shadow-2xl outline-none"
                  />
                </div>
              )
            ) : data?.is_binary ? (
              <div className="flex h-full flex-col items-center justify-center gap-2 p-6 text-center">
                <FileWarning className="h-8 w-8 text-amber-400" />
                <p className="text-sm font-medium text-zinc-200">{t('filePreview.binaryTitle')}</p>
                <p className="text-xs text-zinc-400">{t('filePreview.binaryDesc')}</p>
              </div>
            ) : data ? (
              <table className="w-full border-collapse font-mono text-[12px] leading-[1.55]">
                <tbody>
                  {lines.map((line, idx) => {
                    const lineNo = idx + 1;
                    const isHighlighted =
                      effectiveStartLine > 0 &&
                      lineNo >= effectiveStartLine &&
                      lineNo <= effectiveEndLine;
                    const isScrollTarget = effectiveStartLine > 0 && lineNo === effectiveStartLine;
                    return (
                      <tr
                        key={lineNo}
                        ref={isScrollTarget ? highlightLineRef : undefined}
                        className={
                          isHighlighted
                            ? 'bg-sky-500/15 border-l-2 border-sky-400'
                            : 'hover:bg-white/[0.03]'
                        }
                      >
                        <td
                          className={`w-[50px] select-none border-r border-zinc-800/80 px-2.5 py-0 text-right align-top text-[10.5px] ${
                            isHighlighted ? 'text-sky-300 font-semibold' : 'text-zinc-500'
                          }`}
                        >
                          {lineNo}
                        </td>
                        <td className="whitespace-pre px-3.5 py-0 text-[#e6e8ec] select-text cursor-text">
                          {renderHighlightedLine(
                            line,
                            matchesByLine.get(idx),
                            activeMatchIndex,
                            activeMarkRef
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            ) : null}
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
};
