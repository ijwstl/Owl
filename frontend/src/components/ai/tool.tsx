import React, { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Check,
  CheckCircle2,
  ChevronDown,
  Copy,
  Loader2,
  Terminal,
  Wrench,
  XCircle,
} from 'lucide-react';
import type { ToolCallPayload, ToolResultPayload } from '../../types/owl';
import { formatTime, stringifyPretty } from '../../utils/format';
import { useOwlStore } from '../../store/useOwlStore';
import { FileTypeIcon } from '../FileTypeIcon';
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '../ui/collapsible';

const OUTPUT_PREVIEW_MAX_CHARS = 6000;
const OUTPUT_PREVIEW_MAX_LINES = 120;
const OUTPUT_PREVIEW_HEAD_LINES = 60;
const OUTPUT_PREVIEW_TAIL_LINES = 40;
const INPUT_PREVIEW_MAX_CHARS = 4000;

function formatByteLen(text: string): string {
  const bytes = new TextEncoder().encode(text).length;
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

function buildCompactPreview(
  text: string,
  maxChars: number,
  maxLines: number
): { text: string; truncated: boolean; totalLines: number } {
  if (!text) return { text: '', truncated: false, totalLines: 0 };
  const lines = text.split('\n');
  const totalLines = lines.length;
  if (text.length <= maxChars && totalLines <= maxLines) {
    return { text, truncated: false, totalLines };
  }
  if (totalLines > maxLines) {
    const head = lines.slice(0, OUTPUT_PREVIEW_HEAD_LINES).join('\n');
    const tail = lines.slice(-OUTPUT_PREVIEW_TAIL_LINES).join('\n');
    const omittedLines = totalLines - OUTPUT_PREVIEW_HEAD_LINES - OUTPUT_PREVIEW_TAIL_LINES;
    const combined = `${head}\n\n⋯  [${omittedLines} lines omitted in preview]  ⋯\n\n${tail}`;
    if (combined.length <= maxChars * 1.5) {
      return { text: combined, truncated: true, totalLines };
    }
  }
  const half = Math.floor(maxChars / 2);
  const omittedChars = text.length - maxChars;
  return {
    text: `${text.slice(0, half)}\n\n⋯  [${omittedChars.toLocaleString()} chars omitted in preview]  ⋯\n\n${text.slice(-half)}`,
    truncated: true,
    totalLines,
  };
}

interface AIToolProps {
  call: ToolCallPayload;
  result?: ToolResultPayload;
  timestamp?: number;
  onOpenJobs?: (jobId?: string) => void;
  compact?: boolean;
}

function summarizeArgs(toolName: string, args: unknown, toolKind?: string): string {
  if (!args || typeof args !== 'object') return '';
  const obj = args as Record<string, unknown>;
  let preview = '';
  if ((toolName === 'shell_exec' || toolKind === 'execute' || typeof obj.command === 'string') && typeof obj.command === 'string') {
    preview = obj.command.trim();
  } else {
    for (const key of ['file_path', 'filePath', 'path', 'query', 'pattern', 'role', 'task', 'job_id']) {
      if (typeof obj[key] === 'string' && (obj[key] as string).trim()) {
        preview = (obj[key] as string).trim();
        break;
      }
    }
  }
  if (!preview) return '';
  // Avoid duplicating the exact command when an ACP runtime (e.g. Codex) already puts it in tool_name.
  const normTool = (toolName || '').trim();
  if (
    normTool &&
    (normTool === preview ||
      normTool.includes(preview) ||
      (normTool.length >= 6 && preview.includes(normTool)))
  ) {
    return '';
  }
  return preview;
}

/**
 * shadcn AI Elements `Tool` primitive:
 * Consolidates a tool invocation (`tool_call`) and its outcome (`tool_result`)
 * into a single collapsible accordion showing live state, brief argument summary,
 * structured JSON parameters, and smart head+tail truncated output preview.
 */
export const AITool: React.FC<AIToolProps> = React.memo(({
  call,
  result,
  timestamp,
  onOpenJobs,
  compact = false,
}) => {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [expandFullInput, setExpandFullInput] = useState(false);
  const [expandFullOutput, setExpandFullOutput] = useState(false);
  const [copiedOutput, setCopiedOutput] = useState(false);

  const state: 'running' | 'completed' | 'error' = !result
    ? 'running'
    : result.is_error
    ? 'error'
    : 'completed';

  const argPreview = useMemo(
    () => summarizeArgs(call.tool_name, call.arguments, call.tool_kind),
    [call.tool_name, call.arguments, call.tool_kind]
  );

  // Lazy-format arguments & output previews ONLY when expanded so collapsed cards cost ~0ms
  const formattedInput = useMemo(() => {
    if (!open) return null;
    const full = stringifyPretty(call.arguments);
    const preview = buildCompactPreview(full, INPUT_PREVIEW_MAX_CHARS, 80);
    return { full, ...preview };
  }, [open, call.arguments]);

  const formattedOutput = useMemo(() => {
    if (!open || !result) return null;
    const full = result.content || '';
    const preview = buildCompactPreview(
      full,
      OUTPUT_PREVIEW_MAX_CHARS,
      OUTPUT_PREVIEW_MAX_LINES
    );
    const sizeLabel = full ? formatByteLen(full) : '';
    return { full, sizeLabel, ...preview };
  }, [open, result]);

  const isShell = call.tool_name === 'shell_exec' || call.tool_kind === 'execute';
  const isFileTool =
    call.tool_name === 'fs_read' ||
    call.tool_name === 'fs_write' ||
    call.tool_name === 'fs_edit' ||
    call.tool_name === 'fs_delete';
  const openFilePreview = useOwlStore((s) => s.openFilePreview);
  const agentRuntimes = useOwlStore((s) => s.agentRuntimes);
  const observedRuntimeLabel = useMemo(() => {
    const rtId = call.runtime_id || result?.runtime_id;
    if (!call.observed && !result?.observed) return '';
    if (!rtId) return 'ACP';
    const found = agentRuntimes.find((r) => r.id === rtId);
    return found?.name || rtId;
  }, [call.observed, call.runtime_id, result?.observed, result?.runtime_id, agentRuntimes]);

  return (
    <Collapsible
      open={open}
      onOpenChange={setOpen}
      className={`rounded-xl border ${
        compact ? 'text-[11px]' : 'text-xs'
      } ${
        state === 'error'
          ? 'border-rose-500/35 bg-rose-500/[0.04]'
          : 'border-hairline bg-panel/45'
      }`}
    >
      <CollapsibleTrigger asChild>
        <button
          type="button"
          className={`flex w-full items-center justify-between gap-2 overflow-hidden select-none leading-normal ${
            open ? 'rounded-t-xl' : 'rounded-xl'
          } ${
            compact ? 'px-3 py-1.5' : 'px-3.5 py-2'
          } hover:bg-hover transition-colors text-left`}
        >
          <div className="flex items-center gap-2 min-w-0 flex-1 overflow-hidden">
            {isShell ? (
              <Terminal className="h-3.5 w-3.5 text-ink-muted shrink-0" />
            ) : (
              <Wrench className="h-3.5 w-3.5 text-ink-muted shrink-0" />
            )}
            <span
              className={`font-mono font-medium text-ink truncate min-w-0 ${
                argPreview ? 'max-w-[45%] shrink-0' : ''
              }`}
              title={call.tool_name}
            >
              {call.tool_name}
            </span>
            {observedRuntimeLabel && (
              <span
                className="inline-flex items-center rounded-md border border-amber-500/30 bg-amber-500/10 px-1.5 py-0.5 text-[10px] font-medium text-amber-700 dark:text-amber-300 shrink-0"
                title={t('runtimes.observedBadgeTooltip')}
              >
                {observedRuntimeLabel}
              </span>
            )}
            {argPreview &&
              (isFileTool ? (
                <span
                  role="button"
                  tabIndex={0}
                  onClick={(e) => {
                    e.stopPropagation();
                    openFilePreview({ path: argPreview });
                  }}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault();
                      e.stopPropagation();
                      openFilePreview({ path: argPreview });
                    }
                  }}
                  className="inline-flex items-center gap-1 rounded-md bg-sky-500/[0.08] px-1.5 py-0.5 font-mono text-sky-700 hover:bg-sky-500/[0.16] dark:bg-sky-400/[0.10] dark:text-sky-300 dark:hover:bg-sky-400/[0.20] truncate min-w-0 max-w-[340px] transition-colors"
                  title={argPreview}
                >
                  <FileTypeIcon filename={argPreview} className="h-3 w-3 shrink-0" />
                  <span className="truncate">{argPreview}</span>
                </span>
              ) : (
                <span
                  className="font-mono text-ink-muted truncate min-w-0 max-w-[340px]"
                  title={argPreview}
                >
                  {argPreview}
                </span>
              ))}
            {result?.job_id && onOpenJobs && (
              <span
                onClick={(e) => {
                  e.stopPropagation();
                  onOpenJobs(result.job_id);
                }}
                className="rounded-md border border-hairline-strong bg-elevated px-1.5 py-0.5 font-mono text-[11px] text-ink hover:bg-hover shrink-0"
              >
                {t('chat.backgroundJob')} #{result.job_id.slice(0, 8)} ▸
              </span>
            )}
          </div>

          <div className="flex items-center gap-2 shrink-0">
            {state === 'running' && (
              <span className="inline-flex items-center gap-1 rounded-full bg-elevated border border-hairline px-2 py-0.5 text-[11px] text-ink-secondary">
                <Loader2 className="h-3 w-3 animate-spin" />
                <span>{t('chat.toolRunning')}</span>
              </span>
            )}
            {state === 'completed' && (
              <span className="inline-flex items-center gap-1 owl-text-success">
                <CheckCircle2 className="h-3.5 w-3.5" />
                <span className="hidden sm:inline">{t('chat.toolCompleted')}</span>
              </span>
            )}
            {state === 'error' && (
              <span className="inline-flex items-center gap-1 owl-text-danger">
                <XCircle className="h-3.5 w-3.5" />
                <span>{t('chat.toolError')}</span>
              </span>
            )}
            {timestamp ? (
              <span className="font-mono text-ink-muted hidden sm:inline">
                {formatTime(timestamp)}
              </span>
            ) : null}
            <ChevronDown
              className={`h-3.5 w-3.5 text-ink-muted transition-transform duration-150 ${
                open ? 'rotate-180' : ''
              }`}
            />
          </div>
        </button>
      </CollapsibleTrigger>

      <CollapsibleContent>
        {open && (
          <div className="owl-code-surface overflow-hidden rounded-b-xl border-t border-zinc-800/90 divide-y divide-zinc-800/90 bg-[#14161a] text-[#e6e8ec]">
            {formattedInput && (
              <div className="bg-[#181b21] p-3 space-y-1.5">
                <div className="flex items-center justify-between gap-2 select-none">
                  <span className="text-[11px] font-medium text-zinc-400 uppercase tracking-wide">
                    {t('chat.toolInput')}
                  </span>
                  {formattedInput.truncated && (
                    <button
                      type="button"
                      onClick={() => setExpandFullInput((v) => !v)}
                      className="text-[11px] text-sky-400 hover:text-sky-300 transition-colors"
                    >
                      {expandFullInput
                        ? t('chat.toolCollapsePreview')
                        : t('chat.toolExpandFull', {
                            lines: formattedInput.totalLines,
                          })}
                    </button>
                  )}
                </div>
                <pre className="font-mono text-xs text-zinc-200 overflow-x-auto max-h-52 whitespace-pre-wrap break-words select-text cursor-text">
                  {expandFullInput ? formattedInput.full : formattedInput.text}
                </pre>
              </div>
            )}
            {result && formattedOutput && (
              <div className="bg-[#14161a] p-3 space-y-1.5">
                <div className="flex items-center justify-between gap-2 select-none">
                  <div className="flex items-center gap-2">
                    <span className="text-[11px] font-medium text-zinc-400 uppercase tracking-wide">
                      {t('chat.toolOutput')}
                    </span>
                    {formattedOutput.sizeLabel && (
                      <span className="font-mono text-[10px] text-zinc-500">
                        {formattedOutput.sizeLabel} · {formattedOutput.totalLines}{' '}
                        {t('filePreview.lines')}
                      </span>
                    )}
                  </div>
                  <div className="flex items-center gap-2.5">
                    {formattedOutput.truncated && (
                      <button
                        type="button"
                        onClick={() => setExpandFullOutput((v) => !v)}
                        className="text-[11px] text-sky-400 hover:text-sky-300 transition-colors"
                      >
                        {expandFullOutput
                          ? t('chat.toolCollapsePreview')
                          : t('chat.toolExpandFull', {
                              lines: formattedOutput.totalLines,
                            })}
                      </button>
                    )}
                    {formattedOutput.full && (
                      <button
                        type="button"
                        onClick={() => {
                          void navigator.clipboard?.writeText(formattedOutput.full).then(() => {
                            setCopiedOutput(true);
                            window.setTimeout(() => setCopiedOutput(false), 1600);
                          });
                        }}
                        className="inline-flex items-center gap-1 text-[11px] text-zinc-400 hover:text-zinc-200 transition-colors"
                      >
                        {copiedOutput ? (
                          <>
                            <Check className="h-3 w-3 text-emerald-400" />
                            <span className="text-emerald-400">{t('common.copied')}</span>
                          </>
                        ) : (
                          <>
                            <Copy className="h-3 w-3" />
                            <span>{t('common.copy')}</span>
                          </>
                        )}
                      </button>
                    )}
                  </div>
                </div>
                <pre
                  className={`font-mono text-xs overflow-x-auto max-h-80 whitespace-pre-wrap break-words select-text cursor-text ${
                    result.is_error ? 'text-rose-400' : 'text-zinc-200'
                  }`}
                >
                  {(expandFullOutput ? formattedOutput.full : formattedOutput.text) || '—'}
                </pre>
              </div>
            )}
          </div>
        )}
      </CollapsibleContent>
    </Collapsible>
  );
});

AITool.displayName = 'AITool';
