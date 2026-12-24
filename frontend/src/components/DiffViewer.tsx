import React, { useEffect, useMemo, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { computeLineMatches, renderHighlightedLine } from './CodeSearchBar';

interface DiffViewerProps {
  diff: string;
  maxHeightClass?: string;
  searchQuery?: string;
  caseSensitive?: boolean;
  activeMatchIndex?: number;
  onMatchCountChange?: (count: number) => void;
}

export const DiffViewer: React.FC<DiffViewerProps> = ({
  diff,
  maxHeightClass = 'max-h-72',
  searchQuery = '',
  caseSensitive = false,
  activeMatchIndex = 0,
  onMatchCountChange,
}) => {
  const { t } = useTranslation();
  const activeMarkRef = useRef<HTMLElement | null>(null);

  const lines = useMemo(() => (diff ? diff.split('\n') : []), [diff]);
  const { matchesByLine, totalMatches } = useMemo(
    () => computeLineMatches(lines, searchQuery, caseSensitive),
    [lines, searchQuery, caseSensitive]
  );

  useEffect(() => {
    onMatchCountChange?.(totalMatches);
  }, [totalMatches, onMatchCountChange]);

  useEffect(() => {
    if (searchQuery && totalMatches > 0 && activeMarkRef.current) {
      activeMarkRef.current.scrollIntoView({ behavior: 'smooth', block: 'center', inline: 'nearest' });
    }
  }, [searchQuery, totalMatches, activeMatchIndex]);

  if (!diff || !diff.trim()) {
    return (
      <div className="owl-code-surface rounded-md border border-zinc-800/90 bg-[#14161a] px-3 py-2 font-mono text-xs text-zinc-400">
        {t('common.none')}
      </div>
    );
  }

  return (
    <div
      className={`owl-code-surface overflow-auto rounded-md border border-zinc-800/90 bg-[#14161a] text-zinc-200 font-mono text-[12px] leading-[1.55] select-text cursor-text ${maxHeightClass}`}
    >
      <div className="min-w-max py-1.5">
        {lines.map((line, idx) => {
          let rowCls = 'text-zinc-300';
          let gutterCls = 'text-zinc-500';

          if (line.startsWith('+++') || line.startsWith('---')) {
            rowCls = 'text-zinc-400 font-medium bg-zinc-800/50';
          } else if (line.startsWith('@@')) {
            rowCls = 'text-sky-300 bg-sky-500/15';
            gutterCls = 'text-sky-400/70';
          } else if (line.startsWith('+')) {
            rowCls = 'text-emerald-300 bg-emerald-500/15';
            gutterCls = 'text-emerald-400/70';
          } else if (line.startsWith('-')) {
            rowCls = 'text-rose-300 bg-rose-500/15';
            gutterCls = 'text-rose-400/70';
          }

          return (
            <div key={idx} className={`flex px-2 hover:brightness-110 ${rowCls}`}>
              <span
                className={`w-9 shrink-0 select-none pr-2.5 text-right text-[10.5px] ${gutterCls}`}
              >
                {idx + 1}
              </span>
              <span className="whitespace-pre">
                {renderHighlightedLine(line, matchesByLine.get(idx), activeMatchIndex, activeMarkRef)}
              </span>
            </div>
          );
        })}
      </div>
    </div>
  );
};
