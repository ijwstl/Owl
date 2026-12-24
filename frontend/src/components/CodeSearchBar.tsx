import React, { useEffect, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronDown, ChevronUp, Search, X } from 'lucide-react';

export interface LineMatchRange {
  start: number;
  end: number;
  globalIndex: number;
}

/**
 * Computes all occurrence ranges of `query` across `lines` and returns per-line
 * match ranges along with total count and the line index for each global match.
 */
export function computeLineMatches(
  lines: string[],
  query: string,
  caseSensitive: boolean
): {
  matchesByLine: Map<number, LineMatchRange[]>;
  matchLineIndices: number[];
  totalMatches: number;
} {
  const matchesByLine = new Map<number, LineMatchRange[]>();
  const matchLineIndices: number[] = [];
  if (!query) {
    return { matchesByLine, matchLineIndices, totalMatches: 0 };
  }

  const needle = caseSensitive ? query : query.toLowerCase();
  const needleLen = needle.length;
  let globalIndex = 0;

  for (let lineIdx = 0; lineIdx < lines.length; lineIdx++) {
    const rawLine = lines[lineIdx];
    const haystack = caseSensitive ? rawLine : rawLine.toLowerCase();
    let pos = 0;
    let lineRanges: LineMatchRange[] | null = null;

    while (pos <= haystack.length - needleLen) {
      const found = haystack.indexOf(needle, pos);
      if (found === -1) break;
      if (!lineRanges) lineRanges = [];
      lineRanges.push({ start: found, end: found + needleLen, globalIndex });
      matchLineIndices.push(lineIdx);
      globalIndex += 1;
      pos = found + Math.max(1, needleLen);
    }

    if (lineRanges) {
      matchesByLine.set(lineIdx, lineRanges);
    }
  }

  return { matchesByLine, matchLineIndices, totalMatches: globalIndex };
}

/**
 * Renders a single code/diff line with highlighted search match spans.
 */
export function renderHighlightedLine(
  line: string,
  ranges: LineMatchRange[] | undefined,
  activeMatchIndex: number,
  activeRef?: React.Ref<HTMLElement>
): React.ReactNode {
  if (!ranges || ranges.length === 0) {
    return line || ' ';
  }

  const parts: React.ReactNode[] = [];
  let cursor = 0;
  for (const r of ranges) {
    if (r.start > cursor) {
      parts.push(line.slice(cursor, r.start));
    }
    const isActive = r.globalIndex === activeMatchIndex;
    parts.push(
      <mark
        key={r.globalIndex}
        ref={isActive ? (activeRef as React.Ref<HTMLElement>) : undefined}
        className={
          isActive
            ? 'rounded-[2px] bg-amber-500 text-zinc-950 font-semibold px-[1px]'
            : 'rounded-[2px] bg-amber-400/30 text-amber-100'
        }
      >
        {line.slice(r.start, r.end)}
      </mark>
    );
    cursor = r.end;
  }
  if (cursor < line.length) {
    parts.push(line.slice(cursor));
  }
  return parts;
}

interface CodeSearchBarProps {
  open: boolean;
  query: string;
  onQueryChange: (q: string) => void;
  caseSensitive: boolean;
  onToggleCaseSensitive: () => void;
  activeIndex: number;
  totalMatches: number;
  onPrev: () => void;
  onNext: () => void;
  onClose: () => void;
  focusNonce?: number;
}

export const CodeSearchBar: React.FC<CodeSearchBarProps> = ({
  open,
  query,
  onQueryChange,
  caseSensitive,
  onToggleCaseSensitive,
  activeIndex,
  totalMatches,
  onPrev,
  onNext,
  onClose,
  focusNonce = 0,
}) => {
  const { t } = useTranslation();
  const inputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    if (open) {
      const el = inputRef.current;
      if (el) {
        el.focus();
        el.select();
      }
    }
  }, [open, focusNonce]);

  if (!open) return null;

  return (
    <div className="flex items-center gap-1.5 rounded-md border border-hairline-strong bg-elevated px-2 py-1 text-xs shadow-sm shrink-0">
      <Search className="h-3.5 w-3.5 text-ink-muted shrink-0" />
      <input
        ref={inputRef}
        type="text"
        value={query}
        onChange={(e) => onQueryChange(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter') {
            e.preventDefault();
            if (e.shiftKey) onPrev();
            else onNext();
          } else if (e.key === 'Escape') {
            e.preventDefault();
            e.stopPropagation();
            onClose();
          }
        }}
        placeholder={t('filePreview.searchPlaceholder')}
        className="w-48 sm:w-64 flex-1 min-w-0 bg-transparent text-xs text-ink placeholder:text-ink-muted focus:outline-none"
      />
      <span className="font-mono text-[11px] text-ink-muted tabular-nums shrink-0 min-w-[46px] text-right">
        {query
          ? totalMatches > 0
            ? `${activeIndex + 1} / ${totalMatches}`
            : t('filePreview.searchNoResults')
          : ''}
      </span>
      <button
        type="button"
        onClick={onToggleCaseSensitive}
        title={t('filePreview.searchMatchCase')}
        className={`rounded px-1.5 py-0.5 font-mono text-[11px] font-medium transition-colors shrink-0 ${
          caseSensitive
            ? 'bg-active text-ink border border-hairline-strong'
            : 'text-ink-muted hover:bg-hover hover:text-ink border border-transparent'
        }`}
      >
        Aa
      </button>
      <div className="flex items-center gap-0.5 shrink-0">
        <button
          type="button"
          disabled={totalMatches === 0}
          onClick={onPrev}
          title={t('filePreview.searchPrev')}
          className="rounded p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors disabled:opacity-35"
        >
          <ChevronUp className="h-3.5 w-3.5" />
        </button>
        <button
          type="button"
          disabled={totalMatches === 0}
          onClick={onNext}
          title={t('filePreview.searchNext')}
          className="rounded p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors disabled:opacity-35"
        >
          <ChevronDown className="h-3.5 w-3.5" />
        </button>
      </div>
      <button
        type="button"
        onClick={onClose}
        title={t('common.close')}
        className="rounded p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors shrink-0"
      >
        <X className="h-3.5 w-3.5" />
      </button>
    </div>
  );
};
