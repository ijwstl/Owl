import React, { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Check, Copy } from 'lucide-react';
import { FileTypeIcon } from './FileTypeIcon';
import { useOwlStore } from '../store/useOwlStore';

const KNOWN_FILE_EXTS = new Set([
  'go',
  'ts',
  'tsx',
  'mts',
  'cts',
  'js',
  'jsx',
  'mjs',
  'cjs',
  'json',
  'jsonc',
  'md',
  'mdx',
  'markdown',
  'sql',
  'yaml',
  'yml',
  'toml',
  'sh',
  'bash',
  'zsh',
  'ps1',
  'css',
  'scss',
  'less',
  'html',
  'htm',
  'svg',
  'xml',
  'py',
  'rs',
  'java',
  'c',
  'h',
  'cc',
  'cpp',
  'cxx',
  'hpp',
  'rb',
  'php',
  'ini',
  'conf',
  'env',
  'txt',
  'mod',
  'sum',
  'png',
  'jpg',
  'jpeg',
  'gif',
  'webp',
  'bmp',
  'ico',
  'avif',
  'mp4',
  'm4v',
  'mov',
  'webm',
  'ogv',
  'mkv',
  'avi',
]);

const EXACT_FILENAMES = new Set(['makefile', 'gnumakefile', 'dockerfile', 'go.mod', 'go.sum']);

interface ParsedFileRef {
  path: string;
  display: string;
  startLine?: number;
  endLine?: number;
}

function parseLineSuffix(raw: string): { clean: string; startLine?: number; endLine?: number } {
  const hashMatch = /#L(\d+)(?:-L?(\d+))?$/i.exec(raw);
  if (hashMatch) {
    return {
      clean: raw.slice(0, raw.length - hashMatch[0].length),
      startLine: Number(hashMatch[1]),
      endLine: hashMatch[2] ? Number(hashMatch[2]) : undefined,
    };
  }
  const colonMatch = /:(\d+)(?:-(\d+))?$/.exec(raw);
  if (colonMatch && raw.length - colonMatch[0].length > 1) {
    return {
      clean: raw.slice(0, raw.length - colonMatch[0].length),
      startLine: Number(colonMatch[1]),
      endLine: colonMatch[2] ? Number(colonMatch[2]) : undefined,
    };
  }
  return { clean: raw };
}

function parseInlineFileRef(token: string): ParsedFileRef | null {
  const trimmed = token.trim();
  if (
    trimmed.length < 3 ||
    trimmed.length > 260 ||
    /\s/.test(trimmed) ||
    trimmed.startsWith('http://') ||
    trimmed.startsWith('https://') ||
    trimmed.startsWith('-') ||
    trimmed.startsWith('$') ||
    /[()[\]{}=<>|;,*?"']/.test(trimmed)
  ) {
    return null;
  }

  const { clean, startLine, endLine } = parseLineSuffix(trimmed);
  if (!clean || clean.endsWith('/') || clean.endsWith('\\')) return null;

  const base = clean.split(/[\\/]/).pop() || clean;
  const lowerBase = base.toLowerCase();
  if (EXACT_FILENAMES.has(lowerBase)) {
    return { path: clean, display: trimmed, startLine, endLine };
  }

  const dot = lowerBase.lastIndexOf('.');
  if (dot <= 0 || dot === lowerBase.length - 1) return null;
  const ext = lowerBase.slice(dot + 1);
  if (!KNOWN_FILE_EXTS.has(ext)) return null;

  // Avoid treating plain runtime/brand words like "node.js" or "vue.js" as workspace files unless they have a path separator
  if (!clean.includes('/') && !clean.includes('\\')) {
    if (lowerBase === 'node.js' || lowerBase === 'next.js' || lowerBase === 'vue.js' || lowerBase === 'react.js') {
      return null;
    }
  }

  return { path: clean, display: trimmed, startLine, endLine };
}

function parseFileLinkTarget(rawHref: string): ParsedFileRef | null {
  if (!rawHref.startsWith('file://')) return null;
  const { clean, startLine, endLine } = parseLineSuffix(rawHref);
  return { path: clean, display: clean, startLine, endLine };
}

interface InlineFileChipProps {
  fileRef: ParsedFileRef;
  label: React.ReactNode;
}

const InlineFileChip: React.FC<InlineFileChipProps> = React.memo(({ fileRef, label }) => {
  const openFilePreview = useOwlStore((s) => s.openFilePreview);
  return (
    <button
      type="button"
      onClick={(e) => {
        e.preventDefault();
        e.stopPropagation();
        openFilePreview({
          path: fileRef.path,
          startLine: fileRef.startLine,
          endLine: fileRef.endLine,
        });
      }}
      title={fileRef.path}
      className="relative -top-[0.08em] mx-0.5 my-0 box-border inline-flex max-w-full items-center gap-1 rounded-md border border-blue-600/30 bg-blue-600/[0.15] px-1.5 py-[1px] align-middle font-mono text-[0.86em] font-medium leading-[1.35] text-blue-900 hover:border-blue-700/50 hover:bg-blue-600/[0.24] dark:border-sky-400/35 dark:bg-sky-500/[0.24] dark:text-sky-100 dark:hover:border-sky-300/55 dark:hover:bg-sky-500/[0.34] transition-colors cursor-pointer"
    >
      <FileTypeIcon filename={fileRef.path} className="h-3.5 w-3.5" />
      <span className="truncate">{label}</span>
    </button>
  );
});

InlineFileChip.displayName = 'InlineFileChip';

function highlightTextFragment(text: string, query: string, keyPrefix: string): React.ReactNode {
  const q = query.trim();
  if (!q || !text) return text;
  const lowerText = text.toLowerCase();
  const lowerQ = q.toLowerCase();
  let idx = lowerText.indexOf(lowerQ);
  if (idx === -1) return text;

  const nodes: React.ReactNode[] = [];
  let cursor = 0;
  let hit = 0;
  while (idx !== -1) {
    if (idx > cursor) {
      nodes.push(text.slice(cursor, idx));
    }
    nodes.push(
      <mark
        key={`${keyPrefix}-h-${hit++}`}
        className="rounded-sm bg-amber-400/35 px-0.5 text-ink dark:bg-amber-400/30 dark:text-amber-100"
      >
        {text.slice(idx, idx + q.length)}
      </mark>
    );
    cursor = idx + q.length;
    idx = lowerText.indexOf(lowerQ, cursor);
  }
  if (cursor < text.length) {
    nodes.push(text.slice(cursor));
  }
  return nodes;
}

interface CodeBlockProps {
  lang: string;
  code: string;
  highlightQuery?: string;
}

const CodeBlock: React.FC<CodeBlockProps> = React.memo(({ lang, code, highlightQuery }) => {
  const { t } = useTranslation();
  const [copied, setCopied] = useState(false);

  const handleCopy = () => {
    void navigator.clipboard?.writeText(code).then(() => {
      setCopied(true);
      setTimeout(() => setCopied(false), 1600);
    });
  };

  const renderedCode = useMemo(() => {
    if (!highlightQuery?.trim()) return code;
    return highlightTextFragment(code, highlightQuery, 'code');
  }, [code, highlightQuery]);

  return (
    <div className="owl-code-surface my-3 overflow-hidden rounded-xl border border-zinc-800/90 bg-[#14161a] text-[#e6e8ec] shadow-sm">
      <div className="flex items-center justify-between border-b border-zinc-800/90 bg-[#1c1f26] px-3.5 py-1.5 select-none">
        <span className="font-mono text-xs text-zinc-400 lowercase">{lang || 'text'}</span>
        <button
          type="button"
          onClick={handleCopy}
          className="inline-flex items-center gap-1.5 text-xs text-zinc-400 hover:text-zinc-100 transition-colors"
        >
          {copied ? (
            <>
              <Check className="h-3.5 w-3.5 text-emerald-400" />
              <span className="text-emerald-400">{t('common.copied')}</span>
            </>
          ) : (
            <>
              <Copy className="h-3.5 w-3.5" />
              <span>{t('common.copy')}</span>
            </>
          )}
        </button>
      </div>
      <pre className="overflow-x-auto p-3.5 font-mono text-[0.8125rem] leading-relaxed text-[#e6e8ec] select-text cursor-text">
        <code>{renderedCode}</code>
      </pre>
    </div>
  );
});

CodeBlock.displayName = 'CodeBlock';

function renderInline(text: string, highlightQuery = '', enableFileChips = true): React.ReactNode[] {
  // Parse inline tokens: `code`, **bold**, *italic*, [label](http(s)://... | file://...)
  const parts: React.ReactNode[] = [];
  const tokenRegex = /(`[^`]+`|\*\*[^*]+\*\*|\*[^*]+\*|\[[^\]]+\]\((?:https?|file):\/\/[^)]+\))/g;
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  let key = 0;

  while ((match = tokenRegex.exec(text)) !== null) {
    if (match.index > lastIndex) {
      const plain = text.slice(lastIndex, match.index);
      parts.push(
        highlightQuery ? (
          <React.Fragment key={key++}>{highlightTextFragment(plain, highlightQuery, `p${key}`)}</React.Fragment>
        ) : (
          plain
        )
      );
    }
    const token = match[0];
    if (token.startsWith('`') && token.endsWith('`')) {
      const inner = token.slice(1, -1);
      const fileRef = enableFileChips ? parseInlineFileRef(inner) : null;
      if (fileRef) {
        parts.push(
          <InlineFileChip
            key={key++}
            fileRef={fileRef}
            label={highlightQuery ? highlightTextFragment(inner, highlightQuery, `fc${key}`) : inner}
          />
        );
      } else {
        parts.push(
          <code
            key={key++}
            className="rounded-md bg-elevated border border-hairline px-1.5 py-0.5 font-mono text-[0.85em] text-ink"
          >
            {highlightQuery ? highlightTextFragment(inner, highlightQuery, `c${key}`) : inner}
          </code>
        );
      }
    } else if (token.startsWith('**') && token.endsWith('**')) {
      const inner = token.slice(2, -2);
      parts.push(
        <strong key={key++} className="font-semibold text-ink">
          {highlightQuery ? highlightTextFragment(inner, highlightQuery, `b${key}`) : inner}
        </strong>
      );
    } else if (token.startsWith('*') && token.endsWith('*')) {
      const inner = token.slice(1, -1);
      parts.push(
        <em key={key++} className="italic text-ink-secondary">
          {highlightQuery ? highlightTextFragment(inner, highlightQuery, `i${key}`) : inner}
        </em>
      );
    } else if (token.startsWith('[')) {
      const m = /^\[([^\]]+)\]\(((?:https?|file):\/\/[^)]+)\)$/.exec(token);
      if (m) {
        const href = m[2];
        const fileRef = enableFileChips ? parseFileLinkTarget(href) : null;
        if (fileRef) {
          parts.push(
            <InlineFileChip
              key={key++}
              fileRef={fileRef}
              label={highlightQuery ? highlightTextFragment(m[1], highlightQuery, `fl${key}`) : m[1]}
            />
          );
        } else {
          parts.push(
            <a
              key={key++}
              href={href}
              target="_blank"
              rel="noreferrer"
              className="text-accent underline decoration-accent/40 hover:decoration-accent"
            >
              {highlightQuery ? highlightTextFragment(m[1], highlightQuery, `a${key}`) : m[1]}
            </a>
          );
        }
      } else {
        parts.push(token);
      }
    }
    lastIndex = match.index + token.length;
  }

  if (lastIndex < text.length) {
    const tail = text.slice(lastIndex);
    parts.push(
      highlightQuery ? (
        <React.Fragment key={key++}>{highlightTextFragment(tail, highlightQuery, `t${key}`)}</React.Fragment>
      ) : (
        tail
      )
    );
  }
  return parts;
}

const BLOCK_START_REGEX = /^(#{1,6}\s+|---+$|>|\s*[-*•]\s+|\s*\d+\.\s+)/;

function isTableSeparatorLine(line: string): boolean {
  const trimmed = line.trim();
  if (!trimmed || !trimmed.includes('-')) return false;
  // Require at least one pipe or a multi-column dash separator; only allow |, :, -, and spaces.
  if (!trimmed.includes('|')) return false;
  if (!/^\|?(?:\s*:?-{1,}:?\s*\|)+\s*(?::?-{1,}:?\s*\|?)?$/.test(trimmed)) {
    return false;
  }
  return true;
}

function isTableStart(lines: string[], idx: number): boolean {
  if (idx < 0 || idx + 1 >= lines.length) return false;
  const header = lines[idx].trim();
  if (!header || !header.includes('|')) return false;
  return isTableSeparatorLine(lines[idx + 1]);
}

function splitTableRow(line: string): string[] {
  let s = line.trim();
  if (s.startsWith('|')) s = s.slice(1);
  if (s.endsWith('|') && !s.endsWith('\\|')) s = s.slice(0, -1);
  const cells: string[] = [];
  let cur = '';
  for (let i = 0; i < s.length; i++) {
    if (s[i] === '\\' && i + 1 < s.length && s[i + 1] === '|') {
      cur += '|';
      i++;
      continue;
    }
    if (s[i] === '|') {
      cells.push(cur.trim());
      cur = '';
      continue;
    }
    cur += s[i];
  }
  cells.push(cur.trim());
  return cells;
}

function parseTableAlignments(sepLine: string): Array<'left' | 'center' | 'right'> {
  return splitTableRow(sepLine).map((cell) => {
    const left = cell.startsWith(':');
    const right = cell.endsWith(':');
    if (left && right) return 'center';
    if (right) return 'right';
    return 'left';
  });
}

function parseMarkdownToNodes(rawContent: string, highlightQuery = ''): React.ReactNode[] {
  // Normalize CRLF/CR line endings so block and table regexes behave identically on Windows & macOS
  const content = rawContent.replace(/\r\n?/g, '\n');

  // Split by fenced code blocks first so code is preserved verbatim
  const segments: Array<{ type: 'text' | 'code'; lang?: string; body: string }> = [];
  const fenceRegex = /```([a-zA-Z0-9_+-]*)\n([\s\S]*?)(?:```|$)/g;
  let last = 0;
  let m: RegExpExecArray | null;

  while ((m = fenceRegex.exec(content)) !== null) {
    if (m.index > last) {
      segments.push({ type: 'text', body: content.slice(last, m.index) });
    }
    segments.push({ type: 'code', lang: m[1] || '', body: m[2].replace(/\n$/, '') });
    last = m.index + m[0].length;
  }
  if (last < content.length) {
    segments.push({ type: 'text', body: content.slice(last) });
  }

  return segments.map((seg, idx) => {
    if (seg.type === 'code') {
      return <CodeBlock key={idx} lang={seg.lang ?? ''} code={seg.body} highlightQuery={highlightQuery} />;
    }

    const lines = seg.body.split('\n');
    const blocks: React.ReactNode[] = [];
    let i = 0;

    while (i < lines.length) {
      const line = lines[i];

      if (!line.trim()) {
        i++;
        continue;
      }

      // Headings (allow empty heading text during streaming e.g. "## " to never loop infinitely)
      const hMatch = /^(#{1,6})\s+(.*)$/.exec(line);
      if (hMatch) {
        const level = hMatch[1].length;
        const cls =
          level === 1
            ? 'text-base font-semibold mt-3 mb-1'
            : level === 2
            ? 'text-sm font-semibold mt-2.5 mb-1'
            : 'text-xs font-semibold uppercase tracking-wide text-ink-secondary mt-2';
        blocks.push(
          <div key={i} className={cls}>
            {renderInline(hMatch[2], highlightQuery)}
          </div>
        );
        i++;
        continue;
      }

      // Horizontal rule
      if (/^---+$/.test(line.trim())) {
        blocks.push(<hr key={i} className="my-2 border-hairline" />);
        i++;
        continue;
      }

      // Blockquote
      if (line.startsWith('>')) {
        const startIdx = i;
        const quoteLines: string[] = [];
        while (i < lines.length && lines[i].startsWith('>')) {
          quoteLines.push(lines[i].replace(/^>\s?/, ''));
          i++;
        }
        blocks.push(
          <blockquote
            key={startIdx}
            className="border-l-2 border-accent/50 pl-3 py-0.5 text-ink-secondary italic"
          >
            {quoteLines.map((ql, qi) => (
              <p key={qi}>{renderInline(ql, highlightQuery)}</p>
            ))}
          </blockquote>
        );
        continue;
      }

      // Unordered list
      if (/^\s*[-*•]\s+/.test(line)) {
        const startIdx = i;
        const items: string[] = [];
        while (i < lines.length && /^\s*[-*•]\s+/.test(lines[i])) {
          items.push(lines[i].replace(/^\s*[-*•]\s+/, ''));
          i++;
        }
        blocks.push(
          <ul key={startIdx} className="list-disc pl-5 space-y-1 text-ink">
            {items.map((it, ii) => (
              <li key={ii}>{renderInline(it, highlightQuery)}</li>
            ))}
          </ul>
        );
        continue;
      }

      // Ordered list
      if (/^\s*\d+\.\s+/.test(line)) {
        const startIdx = i;
        const items: string[] = [];
        while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i])) {
          items.push(lines[i].replace(/^\s*\d+\.\s+/, ''));
          i++;
        }
        blocks.push(
          <ol key={startIdx} className="list-decimal pl-5 space-y-1 text-ink">
            {items.map((it, ii) => (
              <li key={ii}>{renderInline(it, highlightQuery)}</li>
            ))}
          </ol>
        );
        continue;
      }

      // GFM Markdown table (works with or without a blank line before the header row)
      if (isTableStart(lines, i)) {
        const startIdx = i;
        const headerCells = splitTableRow(lines[i]);
        const alignments = parseTableAlignments(lines[i + 1]);
        i += 2;
        const rows: string[][] = [];
        while (i < lines.length && lines[i].trim() !== '' && lines[i].includes('|')) {
          const parsedRow = splitTableRow(lines[i]);
          while (parsedRow.length < headerCells.length) {
            parsedRow.push('');
          }
          rows.push(parsedRow.slice(0, Math.max(headerCells.length, parsedRow.length)));
          i++;
        }
        const alignCls = (colIdx: number) =>
          alignments[colIdx] === 'right'
            ? 'text-right'
            : alignments[colIdx] === 'center'
            ? 'text-center'
            : 'text-left';
        blocks.push(
          <div key={startIdx} className="overflow-x-auto my-2 rounded-lg border border-hairline">
            <table className="w-full text-left text-xs border-collapse">
              <thead>
                <tr className="bg-panel border-b border-hairline">
                  {headerCells.map((hc, hi) => (
                    <th key={hi} className={`px-2.5 py-1.5 font-medium text-ink-secondary ${alignCls(hi)}`}>
                      {renderInline(hc, highlightQuery)}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {rows.map((r, ri) => (
                  <tr key={ri} className="border-b border-hairline last:border-0">
                    {r.map((cell, ci) => (
                      <td key={ci} className={`px-2.5 py-1.5 text-ink ${alignCls(ci)}`}>
                        {renderInline(cell, highlightQuery)}
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        );
        continue;
      }

      // Paragraph (stop before block starters AND GFM table starts even when no blank line separates them)
      const startIdx = i;
      const paraLines: string[] = [];
      while (
        i < lines.length &&
        lines[i].trim() !== '' &&
        !BLOCK_START_REGEX.test(lines[i]) &&
        !isTableStart(lines, i)
      ) {
        paraLines.push(lines[i]);
        i++;
      }
      if (paraLines.length === 0) {
        paraLines.push(lines[i]);
        i++;
      }
      blocks.push(
        <p key={startIdx} className="whitespace-pre-wrap">
          {renderInline(paraLines.join('\n'), highlightQuery)}
        </p>
      );
    }

    return <React.Fragment key={idx}>{blocks}</React.Fragment>;
  });
}

interface MarkdownRendererProps {
  content: string;
  streaming?: boolean;
  highlightQuery?: string;
}

export const MarkdownRenderer: React.FC<MarkdownRendererProps> = React.memo(
  ({ content, streaming, highlightQuery = '' }) => {
    const rendered = useMemo(() => {
      if (!content) return null;
      return parseMarkdownToNodes(content, highlightQuery);
    }, [content, highlightQuery]);

    if (!content) {
      return streaming ? <span className="owl-stream-cursor" /> : null;
    }

    return (
      <div className="owl-prose space-y-2.5 text-[0.9375rem] leading-[1.68] text-ink break-words cursor-text">
        {rendered}
        {streaming && <span className="owl-stream-cursor" />}
      </div>
    );
  }
);

MarkdownRenderer.displayName = 'MarkdownRenderer';
