import React, { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Search, Loader2, MessageSquare, FolderOpen, CornerDownLeft } from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type { SessionSearchHit } from '../types/owl';
import { formatRelativeTime } from '../utils/format';
import { stripMessageRefTags } from '../utils/messageRefs';
import { Dialog, DialogContent } from './ui/dialog';
import { Badge } from './ui/badge';

function highlightSnippet(text: string, query: string): React.ReactNode {
  const q = query.trim();
  if (!q || !text) return text;
  const lowerText = text.toLowerCase();
  const lowerQ = q.toLowerCase();
  const idx = lowerText.indexOf(lowerQ);
  if (idx === -1) return text;
  return (
    <>
      {text.slice(0, idx)}
      <mark className="rounded-sm bg-amber-400/35 px-0.5 text-ink dark:bg-amber-400/30 dark:text-amber-100">
        {text.slice(idx, idx + q.length)}
      </mark>
      {text.slice(idx + q.length)}
    </>
  );
}

export const GlobalSearchModal: React.FC = () => {
  const { t } = useTranslation();
  const open = useOwlStore((s) => s.globalSearchOpen);
  const setOpen = useOwlStore((s) => s.setGlobalSearchOpen);
  const selectSession = useOwlStore((s) => s.selectSession);
  const setActiveAppView = useOwlStore((s) => s.setActiveAppView);
  const setPendingSearchJump = useOwlStore((s) => s.setPendingSearchJump);
  const workspaces = useOwlStore((s) => s.workspaces);

  const [query, setQuery] = useState('');
  const [hits, setHits] = useState<SessionSearchHit[]>([]);
  const [loading, setLoading] = useState(false);
  const [selectedIdx, setSelectedIdx] = useState(0);
  const inputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    if (open) {
      setSelectedIdx(0);
      setTimeout(() => {
        inputRef.current?.focus();
        inputRef.current?.select();
      }, 20);
    }
  }, [open]);

  useEffect(() => {
    if (!open) return;
    const trimmed = query.trim();
    if (!trimmed) {
      setHits([]);
      setLoading(false);
      setSelectedIdx(0);
      return;
    }

    let cancelled = false;
    setLoading(true);
    const timer = window.setTimeout(async () => {
      try {
        const res = await owlApi.searchSessions(trimmed, 40);
        if (!cancelled) {
          setHits(res);
          setSelectedIdx(0);
        }
      } catch {
        if (!cancelled) setHits([]);
      } finally {
        if (!cancelled) setLoading(false);
      }
    }, 150);

    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [open, query]);

  const jumpToHit = async (hit: SessionSearchHit) => {
    const trimmed = query.trim();
    setOpen(false);
    setActiveAppView('workbench');
    setPendingSearchJump({
      sessionId: hit.session.id,
      eventId: hit.event_id,
      query: trimmed,
    });
    await selectSession(hit.session.id);
  };

  const handleKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      if (hits.length > 0) setSelectedIdx((i) => (i + 1) % hits.length);
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      if (hits.length > 0) setSelectedIdx((i) => (i - 1 + hits.length) % hits.length);
    } else if (e.key === 'Enter' && hits[selectedIdx]) {
      e.preventDefault();
      void jumpToHit(hits[selectedIdx]);
    } else if (e.key === 'Escape') {
      e.preventDefault();
      setOpen(false);
    }
  };

  const isMac =
    typeof navigator !== 'undefined' && /mac|darwin/i.test(navigator.platform || navigator.userAgent);
  const shortcutHint = isMac ? '⌘⇧F' : 'Ctrl+Shift+F';

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogContent hideClose className="max-w-2xl p-0 overflow-hidden gap-0">
        {/* Search Input Header */}
        <div className="flex items-center gap-2.5 border-b border-hairline px-4 py-3">
          {loading ? (
            <Loader2 className="h-4 w-4 shrink-0 animate-spin text-ink-muted" />
          ) : (
            <Search className="h-4 w-4 shrink-0 text-ink-muted" />
          )}
          <input
            ref={inputRef}
            type="text"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={handleKeyDown}
            placeholder={t('chat.globalSearchPlaceholder')}
            className="flex-1 bg-transparent text-sm text-ink placeholder:text-ink-muted focus:outline-none"
          />
          <kbd className="hidden sm:inline-flex items-center rounded border border-hairline bg-panel px-1.5 py-0.5 font-mono text-[10px] text-ink-muted shrink-0">
            {shortcutHint}
          </kbd>
        </div>

        {/* Results List */}
        <div className="max-h-[420px] overflow-y-auto p-2">
          {!query.trim() ? (
            <div className="py-12 text-center space-y-1.5 select-none">
              <p className="text-sm font-medium text-ink-secondary">
                {t('chat.globalSearchTitle')}
              </p>
              <p className="text-xs text-ink-muted">{t('chat.globalSearchHint')}</p>
            </div>
          ) : loading && hits.length === 0 ? (
            <div className="py-10 text-center text-xs text-ink-muted">
              {t('common.loading')}
            </div>
          ) : hits.length === 0 ? (
            <div className="py-10 text-center text-xs text-ink-muted">
              {t('chat.searchNoResults')}
            </div>
          ) : (
            <div className="space-y-1">
              {hits.map((hit, idx) => {
                const wsName = hit.session.workspace_id
                  ? workspaces.find((w) => w.id === hit.session.workspace_id)?.name
                  : undefined;
                const active = idx === selectedIdx;
                return (
                  <button
                    key={`${hit.session.id}-${hit.event_id ?? idx}`}
                    type="button"
                    onMouseEnter={() => setSelectedIdx(idx)}
                    onClick={() => void jumpToHit(hit)}
                    className={`w-full rounded-xl px-3 py-2.5 text-left transition-colors ${
                      active ? 'bg-selected text-ink' : 'hover:bg-hover text-ink-secondary'
                    }`}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex items-center gap-2 min-w-0">
                        {hit.session.mode === 'task' ? (
                          <FolderOpen className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
                        ) : (
                          <MessageSquare className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
                        )}
                        <span className="truncate text-sm font-medium text-ink">
                          {highlightSnippet(
                            hit.session.title || t('chat.untitled'),
                            query
                          )}
                        </span>
                        {wsName && (
                          <Badge variant="secondary" className="text-[10px] shrink-0">
                            {wsName}
                          </Badge>
                        )}
                        <Badge variant="outline" className="text-[10px] shrink-0">
                          {hit.match_type === 'title'
                            ? t('sidebar.matchByTitle')
                            : t('sidebar.matchByContent')}
                        </Badge>
                      </div>
                      <span className="shrink-0 font-mono text-[11px] text-ink-muted">
                        {formatRelativeTime(hit.matched_at || hit.session.updated_at)}
                      </span>
                    </div>
                    {hit.snippet && (
                      <p className="mt-1 pl-5.5 text-xs text-ink-muted line-clamp-2 leading-relaxed">
                        {highlightSnippet(stripMessageRefTags(hit.snippet) || hit.snippet, query)}
                      </p>
                    )}
                  </button>
                );
              })}
            </div>
          )}
        </div>

        {/* Footer keyboard legend */}
        <div className="flex items-center justify-between border-t border-hairline bg-panel/60 px-4 py-2 text-[11px] text-ink-muted select-none">
          <div className="flex items-center gap-3">
            <span className="inline-flex items-center gap-1">
              <kbd className="rounded border border-hairline bg-elevated px-1 font-mono">↑↓</kbd>
              <span>{t('chat.searchNavigate')}</span>
            </span>
            <span className="inline-flex items-center gap-1">
              <kbd className="rounded border border-hairline bg-elevated px-1 font-mono">
                <CornerDownLeft className="inline h-2.5 w-2.5" />
              </kbd>
              <span>{t('chat.searchJump')}</span>
            </span>
            <span className="inline-flex items-center gap-1">
              <kbd className="rounded border border-hairline bg-elevated px-1 font-mono">Esc</kbd>
              <span>{t('common.close')}</span>
            </span>
          </div>
          {hits.length > 0 && (
            <span className="font-mono">
              {t('chat.globalSearchCount', { count: hits.length })}
            </span>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
};
