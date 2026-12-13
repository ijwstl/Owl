import React from 'react';
import { useTranslation } from 'react-i18next';

interface DiffViewerProps {
  diff: string;
  maxHeightClass?: string;
}

export const DiffViewer: React.FC<DiffViewerProps> = ({
  diff,
  maxHeightClass = 'max-h-72',
}) => {
  const { t } = useTranslation();
  if (!diff || !diff.trim()) {
    return (
      <div className="owl-code-surface rounded-md border border-zinc-800/90 bg-[#14161a] px-3 py-2 font-mono text-xs text-zinc-400">
        {t('common.none')}
      </div>
    );
  }

  const lines = diff.split('\n');

  return (
    <div
      className={`owl-code-surface overflow-auto rounded-md border border-zinc-800/90 bg-[#14161a] text-zinc-200 font-mono text-[11.5px] leading-[1.45] select-text cursor-text ${maxHeightClass}`}
    >
      <div className="min-w-max py-1">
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
                className={`w-8 shrink-0 select-none pr-2 text-right text-[10px] ${gutterCls}`}
              >
                {idx + 1}
              </span>
              <span className="whitespace-pre">{line || ' '}</span>
            </div>
          );
        })}
      </div>
    </div>
  );
};
