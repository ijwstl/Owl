import React, { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Bot,
  CheckCircle2,
  ChevronDown,
  Clock,
  Loader2,
  ShieldAlert,
  XCircle,
} from 'lucide-react';
import { useOwlStore } from '../../store/useOwlStore';
import type {
  ApprovalEventPayload,
  SubagentCompletedPayload,
  SubagentSpawnedPayload,
} from '../../types/owl';
import { formatTime, parseJsonSafe } from '../../utils/format';
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '../ui/collapsible';
import { Badge } from '../ui/badge';
import { MarkdownRenderer } from '../MarkdownRenderer';
import { AIReasoning } from './reasoning';
import { AITool } from './tool';
import { buildTimelineItems } from './turn-events';

interface AISubagentTraceProps {
  spawned: SubagentSpawnedPayload;
  completed?: SubagentCompletedPayload;
  timestamp: number;
  onOpenJobs?: (jobId?: string) => void;
}

/**
 * shadcn AI Elements `ChainOfThought` / Subagent Execution Trace:
 * Pairs `subagent_spawned` + `subagent_completed` and renders the child session's
 * full live & historical execution steps (reasoning, tools, approvals, replies)
 * directly inline using the exact same `AIReasoning` and `AITool` primitives.
 */
export const AISubagentTrace: React.FC<AISubagentTraceProps> = React.memo(({
  spawned,
  completed,
  timestamp,
  onOpenJobs,
}) => {
  const { t } = useTranslation();
  const childId = spawned.child_session_id;

  const childEvents = useOwlStore((s) => s.eventsBySession[childId]);
  const childLoading = useOwlStore((s) => Boolean(s.loadingSessionEvents[childId]));
  const childStream = useOwlStore((s) => s.streamingBuffers[childId]);
  const childLiveStatus = useOwlStore((s) => s.sessionStatusById[childId]);
  const pendingApprovals = useOwlStore((s) => s.pendingApprovals);
  const loadSessionEvents = useOwlStore((s) => s.loadSessionEvents);

  const hasChildPendingApproval = useMemo(
    () =>
      pendingApprovals.some(
        (a) => a.status === 'pending' && a.origin_session_id === childId
      ),
    [pendingApprovals, childId]
  );

  const isCompleted = Boolean(completed);
  const isError = Boolean(
    completed?.error ||
      completed?.status === 'error' ||
      childLiveStatus === 'error'
  );
  const isWaitingApproval =
    hasChildPendingApproval ||
    (!isCompleted && childLiveStatus === 'waiting_approval') ||
    completed?.status === 'waiting_approval';
  const isRunning = !isCompleted && !isWaitingApproval && !isError;

  // Auto-open while actively executing or awaiting approval so users watch progress live
  const [open, setOpen] = useState(Boolean(isRunning || isWaitingApproval));

  useEffect(() => {
    if (isWaitingApproval) {
      setOpen(true);
    }
  }, [isWaitingApproval]);

  // Lazily load historical events for the child session whenever expanded
  useEffect(() => {
    if (open && childId && childEvents === undefined) {
      void loadSessionEvents(childId);
    }
  }, [open, childId, childEvents, loadSessionEvents]);

  // Also refresh once upon completion if expanded to make sure final events are synced
  useEffect(() => {
    if (open && isCompleted && childId) {
      void loadSessionEvents(childId, true);
    }
  }, [open, isCompleted, childId, loadSessionEvents]);

  // Build child timeline excluding the initial injected task user_message prompt
  const childTraceItems = useMemo(() => {
    const filtered = (childEvents ?? []).filter((ev) => ev.event_type !== 'user_message');
    return buildTimelineItems(filtered, childStream?.runId);
  }, [childEvents, childStream?.runId]);

  const stepCount = useMemo(
    () =>
      childTraceItems.filter(
        (it) => it.kind === 'tool' || it.kind === 'assistant' || it.kind === 'subagent'
      ).length,
    [childTraceItems]
  );

  const borderClass = isError
    ? 'border-rose-500/35 bg-rose-500/[0.03]'
    : isWaitingApproval
    ? 'border-amber-500/40 bg-amber-500/[0.04]'
    : isCompleted
    ? 'border-hairline bg-panel/50'
    : 'border-hairline-strong bg-panel/65';

  return (
    <Collapsible
      open={open}
      onOpenChange={setOpen}
      className={`rounded-xl border ${borderClass}`}
    >
      <CollapsibleTrigger asChild>
        <button
          type="button"
          className={`flex w-full items-start gap-2.5 px-3.5 py-2.5 text-left hover:bg-hover/70 transition-colors select-none leading-normal ${
            open || (!open && completed && (completed.error || completed.summary))
              ? 'rounded-t-xl'
              : 'rounded-xl'
          }`}
        >
          <Bot
            className={`mt-0.5 h-4 w-4 shrink-0 ${
              isError
                ? 'owl-text-danger'
                : isWaitingApproval
                ? 'owl-text-warning'
                : isCompleted
                ? 'owl-text-success'
                : 'text-ink-secondary'
            }`}
          />

          <div className="min-w-0 flex-1 space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-xs font-medium text-ink">
                {t('chat.subagentSpawned')}
              </span>
              <Badge variant="secondary" className="font-mono text-[10px] px-1.5 py-0">
                {spawned.role}
              </Badge>

              {isWaitingApproval ? (
                <span className="inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-medium owl-tag-warning">
                  <ShieldAlert className="h-3 w-3" />
                  <span>{t('chat.subagentWaitingApproval')}</span>
                </span>
              ) : isRunning ? (
                <span className="inline-flex items-center gap-1 rounded-full border border-hairline bg-elevated px-2 py-0.5 text-[11px] text-ink-secondary">
                  <Loader2 className="h-3 w-3 animate-spin" />
                  <span>{t('chat.subagentRunning')}</span>
                </span>
              ) : isError ? (
                <span className="inline-flex items-center gap-1 text-[11px] owl-text-danger">
                  <XCircle className="h-3.5 w-3.5" />
                  <span>{t('chat.toolError')}</span>
                </span>
              ) : (
                <span className="inline-flex items-center gap-1 text-[11px] owl-text-success">
                  <CheckCircle2 className="h-3.5 w-3.5" />
                  <span>{t('chat.toolCompleted')}</span>
                </span>
              )}

              {stepCount > 0 && (
                <span className="text-[11px] text-ink-muted font-mono">
                  {t('chat.subagentStepsCount', { count: stepCount })}
                </span>
              )}
            </div>

            <p className="text-xs text-ink-secondary line-clamp-2 leading-relaxed">
              {spawned.task}
            </p>
          </div>

          <div className="flex items-center gap-2 shrink-0 pt-0.5">
            <span className="text-[11px] text-ink-muted hidden sm:inline">
              {open ? t('chat.subagentCollapseTrace') : t('chat.subagentExpandTrace')}
            </span>
            <span className="font-mono text-[11px] text-ink-muted hidden md:inline">
              {formatTime(timestamp)}
            </span>
            <ChevronDown
              className={`h-3.5 w-3.5 text-ink-muted transition-transform duration-150 ${
                open ? 'rotate-180' : ''
              }`}
            />
          </div>
        </button>
      </CollapsibleTrigger>

      {/* Compact outcome preview when collapsed */}
      {!open && completed && (completed.error || completed.summary) && (
        <div className="rounded-b-xl border-t border-hairline/70 px-3.5 py-2 text-xs text-ink-secondary line-clamp-2 select-text cursor-text">
          {completed.error || completed.summary}
        </div>
      )}

      {/* Expanded Chain-of-Thought Execution Trace for the Child Subagent */}
      <CollapsibleContent>
        <div className="rounded-b-xl border-t border-hairline bg-canvas/55 px-4 py-3">
          {childLoading && childTraceItems.length === 0 ? (
            <div className="flex items-center gap-2 py-2 text-xs text-ink-muted">
              <Loader2 className="h-3.5 w-3.5 animate-spin" />
              <span>{t('chat.subagentLoadingTrace')}</span>
            </div>
          ) : childTraceItems.length === 0 && !childStream ? (
            <p className="py-1 text-xs text-ink-muted">
              {isRunning
                ? t('chat.thinkingActive')
                : completed?.error || completed?.summary || t('chat.subagentNoTrace')}
            </p>
          ) : (
            <div className="border-l-2 border-hairline pl-3.5 space-y-2.5">
              {childTraceItems.map((item) => {
                if (item.kind === 'assistant') {
                  return (
                    <div key={item.id} className="space-y-1.5">
                      {item.payload.reasoning && (
                        <AIReasoning text={item.payload.reasoning} compact />
                      )}
                      {item.payload.content && (
                        <div className="text-xs">
                          <MarkdownRenderer content={item.payload.content} />
                        </div>
                      )}
                    </div>
                  );
                }

                if (item.kind === 'tool') {
                  return (
                    <AITool
                      key={item.id}
                      call={item.call}
                      result={item.result}
                      timestamp={item.callEvent.created_at}
                      onOpenJobs={onOpenJobs}
                      compact
                    />
                  );
                }

                if (item.kind === 'subagent') {
                  return (
                    <AISubagentTrace
                      key={item.id}
                      spawned={item.spawned}
                      completed={item.completed}
                      timestamp={item.spawnEvent.created_at}
                      onOpenJobs={onOpenJobs}
                    />
                  );
                }

                if (
                  item.event.event_type === 'approval_requested' ||
                  item.event.event_type === 'approval_resolved'
                ) {
                  const ap = parseJsonSafe<ApprovalEventPayload>(item.event.payload);
                  if (!ap) return null;
                  const resolved = item.event.event_type === 'approval_resolved';
                  return (
                    <div
                      key={item.id}
                      className="flex items-center gap-2 rounded-lg border border-hairline bg-panel/60 px-2.5 py-1.5 text-[11px] text-ink-secondary"
                    >
                      <Clock className="h-3 w-3 text-ink-muted shrink-0" />
                      <span className="font-mono text-ink">{ap.tool_name}</span>
                      <span>
                        {resolved
                          ? ap.status === 'approved'
                            ? t('approval.approve')
                            : t('approval.reject')
                          : t('chat.subagentWaitingApproval')}
                      </span>
                      <span className="ml-auto font-mono text-ink-muted">
                        {formatTime(item.event.created_at)}
                      </span>
                    </div>
                  );
                }

                return null;
              })}

              {/* Live streaming buffer of the child subagent */}
              {childStream && (
                <div className="space-y-1.5">
                  {childStream.reasoning && (
                    <AIReasoning text={childStream.reasoning} isStreaming compact />
                  )}
                  {childStream.content && (
                    <div className="text-xs">
                      <MarkdownRenderer content={childStream.content} streaming />
                    </div>
                  )}
                </div>
              )}

              {completed?.error && (
                <div className="rounded-lg border owl-tag-danger px-3 py-2 text-xs select-text cursor-text">
                  {completed.error}
                </div>
              )}
            </div>
          )}
        </div>
      </CollapsibleContent>
    </Collapsible>
  );
});

AISubagentTrace.displayName = 'AISubagentTrace';
