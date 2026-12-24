import React, { useCallback, useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Check, Copy, GitCommitHorizontal, Loader2, Search, X } from 'lucide-react';
import type { VCSCommitEntry, VCSDiffResult, VCSKind } from '../types/owl';
import { Badge } from './ui/badge';
import { Dialog, DialogContent, DialogTitle } from './ui/dialog';
import { DiffViewer } from './DiffViewer';
import { FileTypeIcon } from './FileTypeIcon';
import { CodeSearchBar } from './CodeSearchBar';

export interface VCSDiffModalState {
  open: boolean;
  loading: boolean;
  error?: string | null;
  kind?: VCSKind;
  title: string;
  filePath?: string;
  section?: string;
  status?: string;
  commit?: VCSCommitEntry;
  result?: VCSDiffResult | null;
}

interface WorkspaceVCSDiffModalProps {
  state: VCSDiffModalState;
  onClose: () => void;
}

export const WorkspaceVCSDiffModal: React.FC<WorkspaceVCSDiffModalProps> = ({
  state,
  onClose,
}) => {
  const { t } = useTranslation();
  const [copied, setCopied] = useState(false);

  // In-modal Ctrl/Cmd+F search state
  const [searchOpen, setSearchOpen] = useState(false);
  const [searchQuery, setSearchQuery] = useState('');
  const [caseSensitive, setCaseSensitive] = useState(false);
  const [matchCount, setMatchCount] = useState(0);
  const [activeMatchIndex, setActiveMatchIndex] = useState(0);
  const [focusNonce, setFocusNonce] = useState(0);

  const canSearch = Boolean(
    state.open && !state.loading && !state.error && !state.result?.is_binary && state.result?.diff?.trim()
  );

  // Reset search when switching diff target or closing
  useEffect(() => {
    if (!state.open) {
      setSearchOpen(false);
      setSearchQuery('');
      setActiveMatchIndex(0);
      setMatchCount(0);
    } else {
      setActiveMatchIndex(0);
    }
  }, [state.open, state.title, state.filePath, state.commit?.hash]);

  useEffect(() => {
    setActiveMatchIndex(0);
  }, [searchQuery, caseSensitive]);

  // Intercept Ctrl+F / Cmd+F while modal is open
  useEffect(() => {
    if (!canSearch) return;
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
  }, [canSearch]);

  const handlePrevMatch = useCallback(() => {
    if (matchCount <= 0) return;
    setActiveMatchIndex((i) => (i - 1 + matchCount) % matchCount);
  }, [matchCount]);

  const handleNextMatch = useCallback(() => {
    if (matchCount <= 0) return;
    setActiveMatchIndex((i) => (i + 1) % matchCount);
  }, [matchCount]);

  const copyTarget = state.filePath || state.commit?.hash || '';

  const handleCopy = () => {
    if (!copyTarget) return;
    void navigator.clipboard?.writeText(copyTarget).then(() => {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1400);
    });
  };

  return (
    <Dialog open={state.open} onOpenChange={(open) => !open && onClose()}>
      <DialogContent
        hideClose
        className="max-w-4xl w-[92vw] h-[82vh] flex flex-col p-0 gap-0 overflow-hidden bg-panel border-hairline-strong"
      >
        {/* Unified Top Header */}
        <div className="flex items-center justify-between gap-2 border-b border-hairline bg-panel px-4 py-2.5 shrink-0">
          <div className="flex items-center gap-2 min-w-0 flex-1">
            {state.filePath ? (
              <FileTypeIcon filename={state.filePath} className="h-4 w-4 shrink-0" />
            ) : (
              <GitCommitHorizontal className="h-4 w-4 shrink-0 text-amber-600 dark:text-amber-500" />
            )}
            <DialogTitle className="text-sm font-semibold text-ink truncate font-mono">
              {state.title}
            </DialogTitle>
            {state.status && (
              <Badge variant="secondary" className="text-[10px] px-1.5 py-0 font-mono shrink-0">
                {state.status}
              </Badge>
            )}
            {state.section && (
              <Badge variant="outline" className="text-[10px] px-1.5 py-0 shrink-0">
                {state.section === 'staged'
                  ? t('vcs.sectionStaged')
                  : state.section === 'untracked'
                  ? t('vcs.sectionUntracked')
                  : state.section === 'conflicted'
                  ? t('vcs.sectionConflicted')
                  : t('vcs.sectionUnstaged')}
              </Badge>
            )}
            {state.commit && (
              <Badge variant="outline" className="text-[10px] px-1.5 py-0 font-mono shrink-0">
                {state.commit.short_hash}
              </Badge>
            )}
          </div>
          <div className="flex items-center gap-1 shrink-0">
            {canSearch && (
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
            {copyTarget && (
              <button
                type="button"
                onClick={handleCopy}
                title={t('common.copy')}
                className="inline-flex h-7 w-7 items-center justify-center rounded-md text-ink-muted hover:bg-hover hover:text-ink transition-colors"
              >
                {copied ? (
                  <Check className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" />
                ) : (
                  <Copy className="h-3.5 w-3.5" />
                )}
              </button>
            )}
            <button
              type="button"
              onClick={onClose}
              title={t('common.close')}
              className="inline-flex h-7 w-7 items-center justify-center rounded-md text-ink-muted hover:bg-hover hover:text-ink transition-colors"
            >
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        {state.commit && (
          <div className="border-b border-hairline bg-elevated/60 px-4 py-2 text-xs space-y-0.5 shrink-0">
            <div className="font-medium text-ink">{state.commit.subject}</div>
            <div className="flex items-center gap-2 text-[11px] text-ink-muted">
              <span>{state.commit.author}</span>
              {state.commit.timestamp > 0 && (
                <>
                  <span>·</span>
                  <span className="tabular-nums">
                    {new Date(state.commit.timestamp).toLocaleString()}
                  </span>
                </>
              )}
              {state.commit.hash && (
                <>
                  <span>·</span>
                  <span className="font-mono">{state.commit.hash.slice(0, 12)}</span>
                </>
              )}
            </div>
          </div>
        )}

        {/* Unified Framed Body */}
        <div className="flex-1 min-h-0 overflow-hidden p-3 flex flex-col gap-2 bg-panel">
          {canSearch && (
            <CodeSearchBar
              open={searchOpen}
              query={searchQuery}
              onQueryChange={setSearchQuery}
              caseSensitive={caseSensitive}
              onToggleCaseSensitive={() => setCaseSensitive((v) => !v)}
              activeIndex={activeMatchIndex}
              totalMatches={matchCount}
              onPrev={handlePrevMatch}
              onNext={handleNextMatch}
              onClose={() => {
                setSearchOpen(false);
                setSearchQuery('');
              }}
              focusNonce={focusNonce}
            />
          )}

          {state.loading ? (
            <div className="flex flex-1 items-center justify-center gap-2 rounded-md border border-zinc-800/90 bg-[#14161a] text-xs text-zinc-400">
              <Loader2 className="h-4 w-4 animate-spin" />
              <span>{t('common.loading')}</span>
            </div>
          ) : state.error ? (
            <div className="rounded-lg border border-rose-500/30 bg-rose-500/[0.06] px-3 py-2.5 text-xs owl-text-danger break-all">
              {state.error}
            </div>
          ) : state.result?.is_binary ? (
            <div className="flex flex-1 items-center justify-center rounded-md border border-zinc-800/90 bg-[#14161a] text-xs text-zinc-400">
              {t('vcs.binaryDiffNotice')}
            </div>
          ) : !state.result?.diff?.trim() ? (
            <div className="flex flex-1 items-center justify-center rounded-md border border-zinc-800/90 bg-[#14161a] text-xs text-zinc-400">
              {t('vcs.emptyDiff')}
            </div>
          ) : (
            <>
              {state.result.truncated && (
                <div className="rounded-md border border-amber-500/30 bg-amber-500/10 px-2.5 py-1 text-[11px] owl-text-warning shrink-0">
                  {t('vcs.diffTruncated')}
                </div>
              )}
              <div className="flex-1 min-h-0 flex flex-col">
                <DiffViewer
                  diff={state.result.diff}
                  maxHeightClass="h-full max-h-none"
                  searchQuery={searchOpen ? searchQuery : ''}
                  caseSensitive={caseSensitive}
                  activeMatchIndex={activeMatchIndex}
                  onMatchCountChange={setMatchCount}
                />
              </div>
            </>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
};
