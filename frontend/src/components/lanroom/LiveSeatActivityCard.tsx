import React, { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Bot,
  ChevronDown,
  ChevronRight,
  Loader2,
  ShieldAlert,
  Square,
} from 'lucide-react';
import { owlApi } from '../../api/client';
import { useOwlStore } from '../../store/useOwlStore';
import type { LANSeatRecord, SessionEvent } from '../../types/owl';
import { formatTokenCount } from '../../utils/format';
import { AIReasoning } from '../ai/reasoning';
import { AISubagentTrace } from '../ai/subagent-trace';
import { AITool } from '../ai/tool';
import { buildTimelineItems } from '../ai/turn-events';
import { MarkdownRenderer } from '../MarkdownRenderer';
import { Badge } from '../ui/badge';

const EMPTY_EVENTS: SessionEvent[] = [];

interface LiveSeatActivityCardProps {
  roomId: string;
  seat: LANSeatRecord;
}

/**
 * Real-time in-flight status card shown at the bottom of the group message stream
 * whenever an Agent seat is actively thinking or waiting for approval.
 * Defaults to a clean collapsed pill showing live tool/token activity, with 1-click
 * expansion to inspect live reasoning & tool calls without waiting for completion.
 */
export const LiveSeatActivityCard: React.FC<LiveSeatActivityCardProps> = ({ roomId, seat }) => {
  const { t } = useTranslation();
  const execSid = seat.exec_session_id || '';
  const streamBuf = useOwlStore((s) => (execSid ? s.streamingBuffers[execSid] : undefined));
  const rawEvents = useOwlStore((s) => (execSid ? s.eventsBySession[execSid] ?? EMPTY_EVENTS : EMPTY_EVENTS));

  const [expanded, setExpanded] = useState(false);

  const isWaitingApproval = seat.state === 'waiting_approval';
  const canInspectLive = seat.trust_mode === 'local' && Boolean(execSid);
  const canStop =
    seat.state === 'thinking' &&
    (seat.trust_mode === 'local' || seat.trust_mode === 'managed_fleet');

  // Slice events strictly from the current in-flight turn (after the latest user_message).
  const currentTurnItems = useMemo(() => {
    if (!canInspectLive || rawEvents.length === 0) return [];
    let startIdx = 0;
    for (let i = rawEvents.length - 1; i >= 0; i--) {
      if (rawEvents[i].event_type === 'user_message') {
        startIdx = i + 1;
        break;
      }
    }
    const turnSlice = rawEvents.slice(startIdx);
    const items = buildTimelineItems(turnSlice, streamBuf?.runId);
    return items.filter(
      (it) =>
        it.kind === 'tool' ||
        it.kind === 'subagent' ||
        (it.kind === 'assistant' && Boolean(it.payload.reasoning?.trim()))
    );
  }, [canInspectLive, rawEvents, streamBuf?.runId]);

  const liveSummary = useMemo(() => {
    const toolItems = currentTurnItems.filter((it) => it.kind === 'tool');
    const runningTool = [...toolItems].reverse().find((it) => it.kind === 'tool' && !it.result);
    if (runningTool && runningTool.kind === 'tool') {
      return t('lanRoom.liveRunningTool', { tool: runningTool.call.tool_name });
    }
    if (streamBuf?.content?.trim()) {
      const toks = streamBuf.outputTokens ? ` · ${formatTokenCount(streamBuf.outputTokens)} tok` : '';
      return `${t('lanRoom.liveWritingReply')}${toks}`;
    }
    if (streamBuf?.reasoning?.trim()) {
      return t('lanRoom.liveReasoning');
    }
    if (toolItems.length > 0) {
      return t('chat.turnProcessTools', { count: toolItems.length });
    }
    return isWaitingApproval ? t('lanRoom.liveWaitingApproval') : t('lanRoom.liveThinking');
  }, [currentTurnItems, streamBuf, isWaitingApproval, t]);

  const hasExpandableDetail =
    canInspectLive &&
    (currentTurnItems.length > 0 ||
      Boolean(streamBuf?.reasoning?.trim()) ||
      Boolean(streamBuf?.content?.trim()));

  return (
    <div className="space-y-2 pt-1">
      <div
        className={`flex flex-wrap items-center gap-2 rounded-xl border px-3 py-2 text-xs transition-colors ${
          isWaitingApproval
            ? 'border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300'
            : 'border-blue-500/30 bg-blue-500/[0.06] text-ink'
        }`}
      >
        {isWaitingApproval ? (
          <ShieldAlert className="h-3.5 w-3.5 shrink-0 text-amber-500" />
        ) : (
          <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-blue-600 dark:text-blue-400" />
        )}

        <span className="inline-flex items-center gap-1 font-mono font-semibold text-blue-600 dark:text-blue-400">
          <Bot className="h-3.5 w-3.5" />@{seat.agent_handle}
        </span>

        {seat.runtime_label && (
          <Badge variant="secondary" className="h-4 px-1.5 text-[10px]">
            {seat.runtime_label}
          </Badge>
        )}

        <span className="truncate text-ink-secondary">{liveSummary}</span>

        <div className="ml-auto flex items-center gap-1.5 shrink-0">
          {canInspectLive && (
            <button
              type="button"
              onClick={() => setExpanded((v) => !v)}
              className="inline-flex items-center gap-1 rounded-md border border-hairline bg-elevated px-2 py-0.5 text-[11px] text-ink-secondary hover:border-hairline-strong hover:text-ink transition-colors select-none"
            >
              {expanded ? (
                <ChevronDown className="h-3 w-3 text-ink-muted" />
              ) : (
                <ChevronRight className="h-3 w-3 text-ink-muted" />
              )}
              <span>
                {expanded ? t('lanRoom.collapseLiveTrace') : t('lanRoom.expandLiveTrace')}
              </span>
            </button>
          )}

          {canStop && (
            <button
              type="button"
              onClick={() => void owlApi.stopLANRoomSeat(roomId, seat.seat_id)}
              className="inline-flex items-center gap-1 rounded-md bg-rose-500/10 px-2 py-0.5 text-[11px] font-medium text-rose-600 hover:bg-rose-500/20 dark:text-rose-400 transition-colors"
            >
              <Square className="h-2.5 w-2.5 fill-current" />
              <span>{t('common.stop')}</span>
            </button>
          )}
        </div>
      </div>

      {expanded && canInspectLive && (
        <div className="owl-collapse-enter ml-2 border-l border-hairline pl-3.5 space-y-2">
          {!hasExpandableDetail ? (
            <div className="rounded-lg border border-hairline bg-panel/60 px-3 py-2 text-[11.5px] text-ink-muted">
              {t('lanRoom.liveStartingHint')}
            </div>
          ) : (
            <>
              {currentTurnItems.map((item) => {
                if (item.kind === 'assistant' && item.payload.reasoning) {
                  return <AIReasoning key={item.id} text={item.payload.reasoning} compact />;
                }
                if (item.kind === 'tool') {
                  return (
                    <AITool
                      key={item.id}
                      call={item.call}
                      result={item.result}
                      timestamp={item.resultEvent?.created_at ?? item.callEvent.created_at}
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
                    />
                  );
                }
                return null;
              })}

              {streamBuf?.reasoning?.trim() && (
                <AIReasoning
                  text={streamBuf.reasoning}
                  isStreaming={!streamBuf.content}
                  compact
                />
              )}

              {streamBuf?.content?.trim() && (
                <div className="rounded-xl border border-hairline bg-panel/70 px-3 py-2 text-[12.5px] text-ink-secondary">
                  <MarkdownRenderer content={streamBuf.content} streaming />
                </div>
              )}
            </>
          )}
        </div>
      )}
    </div>
  );
};
