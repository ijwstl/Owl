import React from 'react';
import {
  Braces,
  Database,
  FileCode2,
  FileText,
  Film,
  Image as ImageIcon,
  PenTool,
  Settings2,
  Terminal,
} from 'lucide-react';

interface FileTypeIconProps {
  filename: string;
  className?: string;
}

export function getFileExt(filename: string): string {
  const cleaned = filename
    .trim()
    .replace(/^file:\/\//i, '')
    .replace(/#L\d+(?:-L?\d+)?$/i, '')
    .replace(/:\d+(?:-\d+)?$/, '');
  const base = cleaned.split(/[\\/]/).pop() || cleaned;
  const lower = base.toLowerCase();
  if (lower === 'makefile' || lower === 'gnumakefile') return 'makefile';
  if (lower === 'dockerfile') return 'dockerfile';
  if (lower === 'go.mod' || lower === 'go.sum') return 'go';
  if (
    lower.endsWith('.excalidraw') ||
    lower.endsWith('.excalidraw.json') ||
    lower.endsWith('.excalidraw.svg') ||
    lower.endsWith('.excalidraw.png')
  ) {
    return 'excalidraw';
  }
  const dot = lower.lastIndexOf('.');
  if (dot <= 0 || dot === lower.length - 1) return '';
  return lower.slice(dot + 1);
}

/**
 * Crisp language & file-type inline icon with high contrast in both light and dark themes.
 */
export const FileTypeIcon: React.FC<FileTypeIconProps> = React.memo(({ filename, className = 'h-3.5 w-3.5' }) => {
  const ext = getFileExt(filename);

  switch (ext) {
    case 'excalidraw':
      return <PenTool className={`${className} shrink-0 text-sky-700 dark:text-sky-400`} aria-hidden="true" />;

    case 'go':
      return (
        <svg viewBox="0 0 24 24" className={`${className} shrink-0 text-cyan-700 dark:text-cyan-400`} fill="none" aria-hidden="true">
          <path
            d="M3.5 9.5h3.5M2.5 12h4M4 14.5h3"
            stroke="currentColor"
            strokeWidth="1.7"
            strokeLinecap="round"
          />
          <circle cx="11.5" cy="12" r="3.2" stroke="currentColor" strokeWidth="1.8" />
          <circle cx="18.5" cy="12" r="3.2" stroke="currentColor" strokeWidth="1.8" />
        </svg>
      );

    case 'tsx':
    case 'jsx':
      return (
        <svg viewBox="0 0 24 24" className={`${className} shrink-0 text-sky-700 dark:text-sky-400`} fill="none" aria-hidden="true">
          <circle cx="12" cy="12" r="1.9" fill="currentColor" />
          <ellipse cx="12" cy="12" rx="9" ry="3.6" stroke="currentColor" strokeWidth="1.5" />
          <ellipse
            cx="12"
            cy="12"
            rx="9"
            ry="3.6"
            stroke="currentColor"
            strokeWidth="1.5"
            transform="rotate(60 12 12)"
          />
          <ellipse
            cx="12"
            cy="12"
            rx="9"
            ry="3.6"
            stroke="currentColor"
            strokeWidth="1.5"
            transform="rotate(120 12 12)"
          />
        </svg>
      );

    case 'ts':
    case 'mts':
    case 'cts':
      return (
        <span
          className="inline-flex h-3.5 min-w-[16px] shrink-0 items-center justify-center rounded-[3px] bg-blue-600/15 dark:bg-blue-500/20 px-0.5 font-mono text-[9px] font-bold leading-none text-blue-700 dark:text-blue-400"
          aria-hidden="true"
        >
          TS
        </span>
      );

    case 'js':
    case 'mjs':
    case 'cjs':
      return (
        <span
          className="inline-flex h-3.5 min-w-[16px] shrink-0 items-center justify-center rounded-[3px] bg-amber-600/15 dark:bg-amber-400/20 px-0.5 font-mono text-[9px] font-bold leading-none text-amber-700 dark:text-amber-400"
          aria-hidden="true"
        >
          JS
        </span>
      );

    case 'py':
      return (
        <span
          className="inline-flex h-3.5 min-w-[16px] shrink-0 items-center justify-center rounded-[3px] bg-sky-600/15 dark:bg-sky-500/20 px-0.5 font-mono text-[9px] font-bold leading-none text-sky-700 dark:text-sky-400"
          aria-hidden="true"
        >
          PY
        </span>
      );

    case 'rs':
      return (
        <span
          className="inline-flex h-3.5 min-w-[16px] shrink-0 items-center justify-center rounded-[3px] bg-orange-600/15 dark:bg-orange-500/20 px-0.5 font-mono text-[9px] font-bold leading-none text-orange-700 dark:text-orange-400"
          aria-hidden="true"
        >
          RS
        </span>
      );

    case 'json':
    case 'jsonc':
      return <Braces className={`${className} shrink-0 text-amber-700 dark:text-amber-400`} aria-hidden="true" />;

    case 'sql':
      return <Database className={`${className} shrink-0 text-emerald-700 dark:text-emerald-400`} aria-hidden="true" />;

    case 'sh':
    case 'bash':
    case 'zsh':
    case 'ps1':
    case 'makefile':
      return <Terminal className={`${className} shrink-0 text-emerald-700 dark:text-emerald-400`} aria-hidden="true" />;

    case 'yaml':
    case 'yml':
    case 'toml':
    case 'ini':
    case 'env':
    case 'conf':
      return <Settings2 className={`${className} shrink-0 text-amber-700 dark:text-amber-400`} aria-hidden="true" />;

    case 'css':
    case 'scss':
    case 'less':
      return (
        <span
          className="inline-flex h-3.5 min-w-[16px] shrink-0 items-center justify-center rounded-[3px] bg-cyan-600/15 dark:bg-cyan-500/20 px-0.5 font-mono text-[9px] font-bold leading-none text-cyan-700 dark:text-cyan-400"
          aria-hidden="true"
        >
          #
        </span>
      );

    case 'html':
    case 'htm':
    case 'svg':
    case 'xml':
      return (
        <span
          className="inline-flex h-3.5 min-w-[16px] shrink-0 items-center justify-center rounded-[3px] bg-orange-600/15 dark:bg-orange-500/20 px-0.5 font-mono text-[9px] font-bold leading-none text-orange-700 dark:text-orange-400"
          aria-hidden="true"
        >
          &lt;&gt;
        </span>
      );

    case 'md':
    case 'mdx':
    case 'markdown':
    case 'txt':
      return <FileText className={`${className} shrink-0 text-sky-700 dark:text-sky-400`} aria-hidden="true" />;

    case 'png':
    case 'jpg':
    case 'jpeg':
    case 'gif':
    case 'webp':
    case 'bmp':
    case 'ico':
    case 'avif':
      return <ImageIcon className={`${className} shrink-0 text-emerald-700 dark:text-emerald-400`} aria-hidden="true" />;

    case 'mp4':
    case 'm4v':
    case 'mov':
    case 'webm':
    case 'ogv':
    case 'mkv':
    case 'avi':
      return <Film className={`${className} shrink-0 text-sky-700 dark:text-sky-400`} aria-hidden="true" />;

    default:
      return <FileCode2 className={`${className} shrink-0 text-zinc-600 dark:text-zinc-400`} aria-hidden="true" />;
  }
});

FileTypeIcon.displayName = 'FileTypeIcon';
