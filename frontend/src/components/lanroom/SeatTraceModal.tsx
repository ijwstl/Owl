import React, { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronDown, ChevronRight, Layers, Loader2, Wrench } from 'lucide-react';
import { owlApi } from '../../api/client';
import { useOwlStore } from '../../store/useOwlStore';
import type { SessionEvent } from '../../types/owl';
import { formatTime } from '../../utils/format';
import { AIReasoning } from '../ai/reasoning';
import { AISubagentTrace } from '../ai/subagent-trace';
import { AITool } from '../ai/tool';
import { buildTimelineItems, type TimelineItem } from '../ai/turn-events';
import { Dialog, DialogContent, DialogHeader, DialogTitle } from '../ui/dialog';

/**
 * Shared private seat execution trace viewer modal, triggerable from either
 * LANRoomView message bubbles or DetailsPanel's GroupRosterPanel.
 */
export const SeatTraceModal: React.FC = () => {
  const { t } = useTranslation();
  const target = useOwlStore((s) => s.lanRoomTraceTarget);
  const closeTrace = useOwlStore((s) => s.closeLANRoomSeatTrace);

  const [events, setEvents] = useState<SessionEvent[]>([]);
  const [loading, setLoading] = useState(false);
  const [expandedTurns, setExpandedTurns] = useState<Record<string, boolean>>({});

  useEffect(() => {
    if (!target) {
      setEvents([]);
      setExpandedTurns({});
      return;
    }
    let cancelled = false;
    setLoading(true);
    setEvents([]);
    setExpandedTurns({});
    void owlApi
      .getLANRoomSeatTrace(target.roomId, target.seat.seat_id)
      .then((evs) => {
        if (!cancelled) setEvents(evs);
      })
      .catch(() => {
        if (!cancelled) setEvents([]);
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [target]);

  const traceTurns = useMemo(() => {
    const timeline = buildTimelineItems(events);
    const turns: Array<{
      id: string;
      timestamp: number;
      items: TimelineItem[];
      toolCount: number;
      subagentCount: number;
      reasoningCount: number;
      hasError: boolean;
    }> = [];
    let currentItems: TimelineItem[] = [];
    let currentTs = 0;

    const flush = () => {
      if (currentItems.length === 0) return;
      let toolCount = 0;
      let subagentCount = 0;
      let reasoningCount = 0;
      let hasError = false;
      for (const it of currentItems) {
        if (it.kind === 'tool') {
          toolCount += 1;
          if (it.result?.is_error) hasError = true;
        } else if (it.kind === 'subagent') {
          subagentCount += 1;
          if (it.completed?.error) hasError = true;
        } else if (it.kind === 'assistant' && it.payload.reasoning?.trim()) {
          reasoningCount += 1;
        }
      }
      turns.push({
        id: currentItems[0].id,
        timestamp: currentTs,
        items: currentItems,
        toolCount,
        subagentCount,
        reasoningCount,
        hasError,
      });
      currentItems = [];
      currentTs = 0;
    };

    for (const item of timeline) {
      if (item.kind === 'event' && item.event.event_type === 'user_message') {
        flush();
        continue;
      }
      if (item.kind === 'tool') {
        if (!currentTs) currentTs = item.callEvent.created_at;
        currentItems.push(item);
      } else if (item.kind === 'subagent') {
        if (!currentTs) currentTs = item.spawnEvent.created_at;
        currentItems.push(item);
      } else if (item.kind === 'assistant' && item.payload.reasoning?.trim()) {
        if (!currentTs) currentTs = item.event.created_at;
        currentItems.push(item);
      }
    }
    flush();
    return turns;
  }, [events]);

  const defaultExpandedTurnId = useMemo(() => {
    if (traceTurns.length === 0) return null;
    if (target?.targetTimestamp != null) {
      let bestId = traceTurns[traceTurns.length - 1].id;
      let bestDiff = Number.POSITIVE_INFINITY;
      for (const turn of traceTurns) {
        if (turn.timestamp <= 0) continue;
        const diff = Math.abs(target.targetTimestamp - turn.timestamp);
        if (diff < bestDiff) {
          bestDiff = diff;
          bestId = turn.id;
        }
      }
      return bestId;
    }
    return traceTurns[traceTurns.length - 1].id;
  }, [traceTurns, target?.targetTimestamp]);

  return (
    <Dialog open={Boolean(target)} onOpenChange={(open) => !open && closeTrace()}>
      <DialogContent className="max-w-2xl space-y-3">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2 pr-6">
            <Wrench className="h-4 w-4 text-blue-600 dark:text-blue-400" />
            @{target?.seat.agent_handle} · {t('lanRoom.seatTraceTitle')}
          </DialogTitle>
        </DialogHeader>
        <div className="max-h-[62vh] space-y-2.5 overflow-y-auto pr-0.5">
          {loading ? (
            <div className="flex items-center justify-center rounded-xl border border-hairline bg-canvas/60 py-10 text-[12.5px] text-ink-muted">
              <Loader2 className="mr-2 h-4 w-4 animate-spin" />
              {t('common.loading')}
            </div>
          ) : traceTurns.length === 0 ? (
            <div className="flex flex-col items-center justify-center gap-1.5 rounded-xl border border-dashed border-hairline bg-canvas/50 py-10 text-center text-[12.5px] text-ink-muted">
              <Wrench className="h-5 w-5 opacity-45" />
              <span>{t('lanRoom.seatTraceEmpty')}</span>
            </div>
          ) : (
            traceTurns.map((turn, idx) => {
              const isExpanded = expandedTurns[turn.id] ?? turn.id === defaultExpandedTurnId;

              const parts: string[] = [];
              if (turn.toolCount > 0) {
                parts.push(t('chat.turnProcessTools', { count: turn.toolCount }));
              }
              if (turn.subagentCount > 0) {
                parts.push(t('chat.turnProcessSubagents', { count: turn.subagentCount }));
              }
              if (turn.reasoningCount > 0) {
                parts.push(t('chat.turnProcessSteps', { count: turn.reasoningCount }));
              }

              return (
                <div key={turn.id} className="space-y-2">
                  <button
                    type="button"
                    onClick={() =>
                      setExpandedTurns((prev) => ({
                        ...prev,
                        [turn.id]: !isExpanded,
                      }))
                    }
                    className="group inline-flex max-w-full items-center gap-2 rounded-xl border border-hairline bg-elevated/80 px-3 py-1.5 text-xs text-ink-secondary hover:border-hairline-strong hover:bg-hover hover:text-ink transition-colors select-none"
                  >
                    {isExpanded ? (
                      <ChevronDown className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
                    ) : (
                      <ChevronRight className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
                    )}
                    <Layers className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
                    <span className="font-medium text-ink">
                      #{idx + 1} {t('chat.turnProcessLabel')}
                    </span>
                    {parts.length > 0 && (
                      <span className="truncate text-ink-muted">· {parts.join(' · ')}</span>
                    )}
                    {turn.hasError && (
                      <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-rose-400" />
                    )}
                    {turn.timestamp > 0 && (
                      <span className="ml-1 font-mono text-[11px] text-ink-muted">
                        {formatTime(turn.timestamp)}
                      </span>
                    )}
                  </button>
                  {isExpanded && (
                    <div className="owl-collapse-enter ml-2 border-l border-hairline pl-3.5 space-y-2">
                      {turn.items.map((item) => {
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
                    </div>
                  )}
                </div>
              );
            })
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
};
