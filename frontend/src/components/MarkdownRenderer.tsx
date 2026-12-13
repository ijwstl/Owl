import React, { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Check, Copy } from 'lucide-react';

interface CodeBlockProps {
  lang: string;
  code: string;
}

const CodeBlock: React.FC<CodeBlockProps> = ({ lang, code }) => {
  const { t } = useTranslation();
  const [copied, setCopied] = useState(false);

  const handleCopy = () => {
    void navigator.clipboard?.writeText(code).then(() => {
      setCopied(true);
      setTimeout(() => setCopied(false), 1600);
    });
  };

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
      <pre className="overflow-x-auto p-3.5 font-mono text-[0.84rem] leading-relaxed text-[#e6e8ec] select-text cursor-text">
        <code>{code}</code>
      </pre>
    </div>
  );
};

function renderInline(text: string): React.ReactNode[] {
  // Parse inline tokens: `code`, **bold**, *italic*, [label](url)
  const parts: React.ReactNode[] = [];
  const tokenRegex = /(`[^`]+`|\*\*[^*]+\*\*|\*[^*]+\*|\[[^\]]+\]\(https?:\/\/[^)]+\))/g;
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  let key = 0;

  while ((match = tokenRegex.exec(text)) !== null) {
    if (match.index > lastIndex) {
      parts.push(text.slice(lastIndex, match.index));
    }
    const token = match[0];
    if (token.startsWith('`') && token.endsWith('`')) {
      parts.push(
        <code
          key={key++}
          className="rounded-md bg-elevated border border-hairline px-1.5 py-0.5 font-mono text-[0.85em] text-ink"
        >
          {token.slice(1, -1)}
        </code>
      );
    } else if (token.startsWith('**') && token.endsWith('**')) {
      parts.push(
        <strong key={key++} className="font-semibold text-ink">
          {token.slice(2, -2)}
        </strong>
      );
    } else if (token.startsWith('*') && token.endsWith('*')) {
      parts.push(
        <em key={key++} className="italic text-ink-secondary">
          {token.slice(1, -1)}
        </em>
      );
    } else if (token.startsWith('[')) {
      const m = /^\[([^\]]+)\]\((https?:\/\/[^)]+)\)$/.exec(token);
      if (m) {
        parts.push(
          <a
            key={key++}
            href={m[2]}
            target="_blank"
            rel="noreferrer"
            className="text-accent underline decoration-accent/40 hover:decoration-accent"
          >
            {m[1]}
          </a>
        );
      } else {
        parts.push(token);
      }
    }
    lastIndex = match.index + token.length;
  }

  if (lastIndex < text.length) {
    parts.push(text.slice(lastIndex));
  }
  return parts;
}

interface MarkdownRendererProps {
  content: string;
  streaming?: boolean;
}

export const MarkdownRenderer: React.FC<MarkdownRendererProps> = ({ content, streaming }) => {
  if (!content) {
    return streaming ? <span className="owl-stream-cursor" /> : null;
  }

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

  return (
    <div className="owl-prose space-y-3 text-[0.98rem] leading-[1.72] text-ink break-words cursor-text">
      {segments.map((seg, idx) => {
        if (seg.type === 'code') {
          return <CodeBlock key={idx} lang={seg.lang ?? ''} code={seg.body} />;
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

          // Headings
          const hMatch = /^(#{1,4})\s+(.+)$/.exec(line);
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
                {renderInline(hMatch[2])}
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
            const quoteLines: string[] = [];
            while (i < lines.length && lines[i].startsWith('>')) {
              quoteLines.push(lines[i].replace(/^>\s?/, ''));
              i++;
            }
            blocks.push(
              <blockquote
                key={i}
                className="border-l-2 border-accent/50 pl-3 py-0.5 text-ink-secondary italic"
              >
                {quoteLines.map((ql, qi) => (
                  <p key={qi}>{renderInline(ql)}</p>
                ))}
              </blockquote>
            );
            continue;
          }

          // Unordered list
          if (/^\s*[-*•]\s+/.test(line)) {
            const items: string[] = [];
            while (i < lines.length && /^\s*[-*•]\s+/.test(lines[i])) {
              items.push(lines[i].replace(/^\s*[-*•]\s+/, ''));
              i++;
            }
            blocks.push(
              <ul key={i} className="list-disc pl-5 space-y-1 text-ink">
                {items.map((it, ii) => (
                  <li key={ii}>{renderInline(it)}</li>
                ))}
              </ul>
            );
            continue;
          }

          // Ordered list
          if (/^\s*\d+\.\s+/.test(line)) {
            const items: string[] = [];
            while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i])) {
              items.push(lines[i].replace(/^\s*\d+\.\s+/, ''));
              i++;
            }
            blocks.push(
              <ol key={i} className="list-decimal pl-5 space-y-1 text-ink">
                {items.map((it, ii) => (
                  <li key={ii}>{renderInline(it)}</li>
                ))}
              </ol>
            );
            continue;
          }

          // Simple Markdown table
          if (line.includes('|') && i + 1 < lines.length && /^\s*\|?[\s:-]+\|/.test(lines[i + 1])) {
            const headerCells = line
              .split('|')
              .map((c) => c.trim())
              .filter(Boolean);
            i += 2;
            const rows: string[][] = [];
            while (i < lines.length && lines[i].includes('|') && lines[i].trim()) {
              rows.push(
                lines[i]
                  .split('|')
                  .map((c) => c.trim())
                  .filter(Boolean)
              );
              i++;
            }
            blocks.push(
              <div key={i} className="overflow-x-auto my-2 rounded-lg border border-hairline">
                <table className="w-full text-left text-xs border-collapse">
                  <thead>
                    <tr className="bg-panel border-b border-hairline">
                      {headerCells.map((hc, hi) => (
                        <th key={hi} className="px-2.5 py-1.5 font-medium text-ink-secondary">
                          {renderInline(hc)}
                        </th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((r, ri) => (
                      <tr key={ri} className="border-b border-hairline last:border-0">
                        {r.map((cell, ci) => (
                          <td key={ci} className="px-2.5 py-1.5 text-ink">
                            {renderInline(cell)}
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

          // Paragraph
          const paraLines: string[] = [];
          while (
            i < lines.length &&
            lines[i].trim() !== '' &&
            !/^(#{1,4}\s+|---+$|>|\s*[-*•]\s+|\s*\d+\.\s+)/.test(lines[i])
          ) {
            paraLines.push(lines[i]);
            i++;
          }
          blocks.push(
            <p key={i} className="whitespace-pre-wrap">
              {renderInline(paraLines.join('\n'))}
            </p>
          );
        }

        return <React.Fragment key={idx}>{blocks}</React.Fragment>;
      })}
      {streaming && <span className="owl-stream-cursor" />}
    </div>
  );
};
