import React, { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  AlertCircle,
  Check,
  Copy,
  FileWarning,
  FolderOpen,
  Loader2,
  X,
} from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type { FilePreviewResult } from '../types/owl';
import { FileTypeIcon } from './FileTypeIcon';
import { Dialog, DialogContent, DialogTitle } from './ui/dialog';
import { Badge } from './ui/badge';

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

export const FilePreviewModal: React.FC = () => {
  const { t } = useTranslation();
  const target = useOwlStore((s) => s.filePreviewTarget);
  const closeFilePreview = useOwlStore((s) => s.closeFilePreview);
  const activeSessionId = useOwlStore((s) => s.activeSessionId);
  const sessions = useOwlStore((s) => s.sessions);
  const pushToast = useOwlStore((s) => s.pushToast);

  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [data, setData] = useState<FilePreviewResult | null>(null);
  const [copiedPath, setCopiedPath] = useState(false);
  const [copiedCode, setCopiedCode] = useState(false);

  const highlightLineRef = useRef<HTMLTableRowElement | null>(null);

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
      return;
    }

    let cancelled = false;
    setLoading(true);
    setError(null);
    setData(null);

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

  const lines = useMemo(() => {
    if (!data || data.is_binary) return [];
    return data.content.split('\n');
  }, [data]);

  useEffect(() => {
    if (!loading && data && effectiveStartLine > 0 && highlightLineRef.current) {
      highlightLineRef.current.scrollIntoView({ behavior: 'smooth', block: 'center' });
    }
  }, [loading, data, effectiveStartLine]);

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

  const displayName =
    data?.name ||
    (target?.path || '')
      .replace(/^file:\/\//i, '')
      .replace(/#L\d+(?:-L?\d+)?$/i, '')
      .split(/[\\/]/)
      .pop() ||
    target?.path ||
    '';

  return (
    <Dialog open={Boolean(target)} onOpenChange={(open) => !open && closeFilePreview()}>
      <DialogContent
        hideClose
        className="max-w-4xl w-[92vw] h-[82vh] p-0 gap-0 overflow-hidden flex flex-col border-hairline-strong bg-panel"
      >
        <DialogTitle className="sr-only">
          {t('filePreview.title')}: {displayName}
        </DialogTitle>

        {/* Top Header */}
        <div className="flex items-center justify-between gap-3 border-b border-hairline bg-elevated/90 px-4 py-2.5 shrink-0">
          <div className="flex items-center gap-2.5 min-w-0">
            <FileTypeIcon filename={displayName} className="h-4 w-4" />
            <div className="min-w-0">
              <div className="flex items-center gap-2">
                <span className="font-mono text-sm font-semibold text-ink truncate">
                  {displayName}
                </span>
                {effectiveStartLine > 0 && (
                  <Badge variant="outline" className="font-mono text-[10px] px-1.5 py-0">
                    {effectiveEndLine > effectiveStartLine
                      ? `L${effectiveStartLine}-${effectiveEndLine}`
                      : `L${effectiveStartLine}`}
                  </Badge>
                )}
                {data?.language && (
                  <Badge variant="secondary" className="font-mono text-[10px] px-1.5 py-0 lowercase">
                    {data.language}
                  </Badge>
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
            {data && (
              <span className="hidden sm:inline font-mono text-[11px] text-ink-muted mr-1">
                {data.is_binary
                  ? formatBytes(data.size_bytes)
                  : `${data.total_lines} ${t('filePreview.lines')} · ${formatBytes(data.size_bytes)}`}
              </span>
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

            {data && !data.is_binary && (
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

        {/* Truncated banner */}
        {data?.truncated && (
          <div className="border-b border-amber-500/30 bg-amber-500/10 px-4 py-1.5 text-xs text-amber-300 shrink-0">
            {t('filePreview.truncatedNotice')}
          </div>
        )}

        {/* Body */}
        <div className="owl-code-surface flex-1 overflow-auto bg-[#14161a] text-[#e6e8ec]">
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
          ) : data?.is_binary ? (
            <div className="flex h-full flex-col items-center justify-center gap-2 p-6 text-center">
              <FileWarning className="h-8 w-8 text-amber-400" />
              <p className="text-sm font-medium text-zinc-200">{t('filePreview.binaryTitle')}</p>
              <p className="text-xs text-zinc-400">{t('filePreview.binaryDesc')}</p>
            </div>
          ) : data ? (
            <table className="w-full border-collapse font-mono text-[12.5px] leading-[1.6]">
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
                        className={`w-[52px] select-none border-r border-zinc-800/80 px-3 py-0 text-right align-top text-[11px] ${
                          isHighlighted ? 'text-sky-300 font-semibold' : 'text-zinc-500'
                        }`}
                      >
                        {lineNo}
                      </td>
                      <td className="whitespace-pre px-4 py-0 text-[#e6e8ec] select-text cursor-text">
                        {line || ' '}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          ) : null}
        </div>
      </DialogContent>
    </Dialog>
  );
};
