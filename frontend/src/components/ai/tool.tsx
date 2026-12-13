import React, { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  CheckCircle2,
  ChevronDown,
  Loader2,
  Terminal,
  Wrench,
  XCircle,
} from 'lucide-react';
import type { ToolCallPayload, ToolResultPayload } from '../../types/owl';
import { formatTime, stringifyPretty } from '../../utils/format';
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '../ui/collapsible';

interface AIToolProps {
  call: ToolCallPayload;
  result?: ToolResultPayload;
  timestamp?: number;
  onOpenJobs?: () => void;
  compact?: boolean;
}

function summarizeArgs(toolName: string, args: unknown): string {
  if (!args || typeof args !== 'object') return '';
  const obj = args as Record<string, unknown>;
  if (toolName === 'shell_exec' && typeof obj.command === 'string') {
    return obj.command.trim();
  }
  for (const key of ['path', 'query', 'pattern', 'role', 'task', 'job_id']) {
    if (typeof obj[key] === 'string' && (obj[key] as string).trim()) {
      return (obj[key] as string).trim();
    }
  }
  return '';
}

/**
 * shadcn AI Elements `Tool` primitive:
 * Consolidates a tool invocation (`tool_call`) and its outcome (`tool_result`)
 * into a single collapsible accordion showing live state, brief argument summary,
 * structured JSON parameters, and output body.
 */
export const AITool: React.FC<AIToolProps> = ({
  call,
  result,
  timestamp,
  onOpenJobs,
  compact = false,
}) => {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);

  const state: 'running' | 'completed' | 'error' = !result
    ? 'running'
    : result.is_error
    ? 'error'
    : 'completed';

  const argPreview = useMemo(
    () => summarizeArgs(call.tool_name, call.arguments),
    [call.tool_name, call.arguments]
  );

  const isShell = call.tool_name === 'shell_exec';

  return (
    <Collapsible
      open={open}
      onOpenChange={setOpen}
      className={`rounded-xl border overflow-hidden ${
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
          className={`flex w-full items-center justify-between gap-2 select-none ${
            compact ? 'px-3 py-1.5' : 'px-3.5 py-2'
          } hover:bg-hover transition-colors text-left`}
        >
          <div className="flex items-center gap-2 min-w-0 flex-1">
            {isShell ? (
              <Terminal className="h-3.5 w-3.5 text-ink-muted shrink-0" />
            ) : (
              <Wrench className="h-3.5 w-3.5 text-ink-muted shrink-0" />
            )}
            <span className="font-mono font-medium text-ink shrink-0">{call.tool_name}</span>
            {argPreview && (
              <span
                className="font-mono text-ink-muted truncate max-w-[340px]"
                title={argPreview}
              >
                {argPreview}
              </span>
            )}
            {result?.job_id && onOpenJobs && (
              <span
                onClick={(e) => {
                  e.stopPropagation();
                  onOpenJobs();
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
              <span className="inline-flex items-center gap-1 text-emerald-500 dark:text-emerald-400">
                <CheckCircle2 className="h-3.5 w-3.5" />
                <span className="hidden sm:inline">{t('chat.toolCompleted')}</span>
              </span>
            )}
            {state === 'error' && (
              <span className="inline-flex items-center gap-1 text-rose-500 dark:text-rose-400">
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
        <div className="owl-code-surface border-t border-zinc-800/90 divide-y divide-zinc-800/90 bg-[#14161a] text-[#e6e8ec]">
          <div className="bg-[#181b21] p-3 space-y-1">
            <div className="text-[11px] font-medium text-zinc-400 uppercase tracking-wide select-none">
              {t('chat.toolInput')}
            </div>
            <pre className="font-mono text-xs text-zinc-200 overflow-x-auto max-h-52 whitespace-pre-wrap select-text cursor-text">
              {stringifyPretty(call.arguments)}
            </pre>
          </div>
          {result && (
            <div className="bg-[#14161a] p-3 space-y-1">
              <div className="text-[11px] font-medium text-zinc-400 uppercase tracking-wide select-none">
                {t('chat.toolOutput')}
              </div>
              <pre
                className={`font-mono text-xs overflow-x-auto max-h-72 whitespace-pre-wrap select-text cursor-text ${
                  result.is_error ? 'text-rose-400' : 'text-zinc-200'
                }`}
              >
                {result.content || '—'}
              </pre>
            </div>
          )}
        </div>
      </CollapsibleContent>
    </Collapsible>
  );
};
