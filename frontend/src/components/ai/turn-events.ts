import type {
  AssistantMessagePayload,
  SessionEvent,
  SubagentCompletedPayload,
  SubagentSpawnedPayload,
  ToolCallPayload,
  ToolResultPayload,
} from '../../types/owl';
import { parseJsonSafe } from '../../utils/format';

export interface TurnTelemetrySummary {
  model?: string;
  promptTokens: number;
  cachedPromptTokens: number;
  outputTokens: number;
  tokensPerSec?: number;
  firstTokenMs?: number;
  stepCount: number;
  createdAt: number;
  copyText?: string;
}

export type TimelineItem =
  | {
      kind: 'assistant';
      id: string;
      event: SessionEvent;
      payload: AssistantMessagePayload;
      /** Populated ONLY on the final assistant message of a turn (run_id) so one answer shows one footer. */
      turnTelemetry?: TurnTelemetrySummary;
    }
  | {
      kind: 'tool';
      id: string;
      callEvent: SessionEvent;
      call: ToolCallPayload;
      resultEvent?: SessionEvent;
      result?: ToolResultPayload;
    }
  | {
      kind: 'subagent';
      id: string;
      spawnEvent: SessionEvent;
      spawned: SubagentSpawnedPayload;
      completedEvent?: SessionEvent;
      completed?: SubagentCompletedPayload;
    }
  | {
      kind: 'event';
      id: string;
      event: SessionEvent;
    };

/**
 * Transforms a flat append-only SessionEvent stream into structured shadcn AI timeline items:
 * 1. Pairs tool_call + tool_result by tool_call_id into single collapsible Tool items.
 * 2. Pairs subagent_spawned + subagent_completed by child_session_id into single SubagentTrace items,
 *    and suppresses redundant raw spawn_subagent tool cards when a matching SubagentTrace exists.
 * 3. Aggregates consumption telemetry across all LLM rounds of a turn (run_id) and attaches it
 *    strictly once to the final assistant_message of that turn (avoiding duplicate footers mid-turn).
 */
export function buildTimelineItems(
  events: SessionEvent[],
  activeStreamingRunId?: string
): TimelineItem[] {
  // 1. Index tool_result events by tool_call_id
  const toolResultByCallId = new Map<
    string,
    { event: SessionEvent; payload: ToolResultPayload }
  >();
  for (const ev of events) {
    if (ev.event_type === 'tool_result') {
      const p = parseJsonSafe<ToolResultPayload>(ev.payload);
      if (p?.tool_call_id) {
        toolResultByCallId.set(p.tool_call_id, { event: ev, payload: p });
      }
    }
  }

  // 2. Index subagent_spawned & subagent_completed by child_session_id
  const spawnedChildIds = new Set<string>();
  const subagentCompletedByChildId = new Map<
    string,
    { event: SessionEvent; payload: SubagentCompletedPayload }
  >();
  for (const ev of events) {
    if (ev.event_type === 'subagent_spawned') {
      const p = parseJsonSafe<SubagentSpawnedPayload>(ev.payload);
      if (p?.child_session_id) spawnedChildIds.add(p.child_session_id);
    } else if (ev.event_type === 'subagent_completed') {
      const p = parseJsonSafe<SubagentCompletedPayload>(ev.payload);
      if (p?.child_session_id) {
        subagentCompletedByChildId.set(p.child_session_id, { event: ev, payload: p });
      }
    }
  }

  // Track which spawn_subagent tool_call_ids are already visually represented by a SubagentTrace
  const subagentToolCallIdsToHide = new Set<string>();
  for (const ev of events) {
    if (ev.event_type === 'tool_call') {
      const call = parseJsonSafe<ToolCallPayload>(ev.payload);
      if (call?.tool_name === 'spawn_subagent') {
        const pairedRes = toolResultByCallId.get(call.tool_call_id);
        if (pairedRes) {
          const parsedChild = parseJsonSafe<{ child_session_id?: string }>(pairedRes.payload.content);
          if (parsedChild?.child_session_id && spawnedChildIds.has(parsedChild.child_session_id)) {
            subagentToolCallIdsToHide.add(call.tool_call_id);
          }
        } else if (ev.run_id) {
          // Still running spawn_subagent: hide raw wrapper if a subagent_spawned already exists in same run
          const hasSpawnInRun = events.some(
            (other) => other.event_type === 'subagent_spawned' && other.run_id === ev.run_id
          );
          if (hasSpawnInRun) {
            subagentToolCallIdsToHide.add(call.tool_call_id);
          }
        }
      }
    }
  }

  // 3. Aggregate turn-level telemetry per run_id (so one user question emits ONE footer at the end)
  interface RunStatsAcc {
    lastAssistantEventId: string;
    hasLaterNonAssistantWork: boolean;
    lastNonEmptyContent?: string;
    model?: string;
    promptTokens: number;
    cachedPromptTokens: number;
    outputTokens: number;
    tokensPerSec?: number;
    firstTokenMs?: number;
    stepCount: number;
    createdAt: number;
  }
  const runAccMap = new Map<string, RunStatsAcc>();

  for (const ev of events) {
    const runKey = ev.run_id || ev.id;
    if (ev.event_type === 'assistant_message') {
      const p = parseJsonSafe<AssistantMessagePayload>(ev.payload);
      if (!p) continue;
      const prev = runAccMap.get(runKey);
      const next: RunStatsAcc = {
        lastAssistantEventId: ev.id,
        hasLaterNonAssistantWork: false,
        lastNonEmptyContent: p.content?.trim() ? p.content : prev?.lastNonEmptyContent,
        model: p.model || prev?.model,
        // Context/input size reflects the final LLM call of the turn; output tokens sum across all steps
        promptTokens: p.prompt_tokens || prev?.promptTokens || 0,
        cachedPromptTokens: p.cached_prompt_tokens || 0,
        outputTokens: (prev?.outputTokens ?? 0) + (p.output_tokens || 0),
        tokensPerSec: p.tokens_per_sec && p.tokens_per_sec > 0 ? p.tokens_per_sec : prev?.tokensPerSec,
        firstTokenMs: p.first_token_ms && p.first_token_ms > 0 ? p.first_token_ms : prev?.firstTokenMs,
        stepCount: (prev?.stepCount ?? 0) + 1,
        createdAt: ev.created_at,
      };
      runAccMap.set(runKey, next);
    } else if (
      ev.event_type === 'tool_call' ||
      ev.event_type === 'subagent_spawned' ||
      ev.event_type === 'approval_requested'
    ) {
      const prev = runAccMap.get(runKey);
      if (prev) {
        prev.hasLaterNonAssistantWork = true;
      }
    }
  }

  // 4. Build final ordered timeline items
  const consumedToolCallIds = new Set<string>();
  const consumedSubagentChildIds = new Set<string>();
  const items: TimelineItem[] = [];

  for (const ev of events) {
    switch (ev.event_type) {
      case 'assistant_message': {
        const p = parseJsonSafe<AssistantMessagePayload>(ev.payload);
        if (!p) break;

        const runKey = ev.run_id || ev.id;
        const acc = runAccMap.get(runKey);
        const isStreamingSameRun = Boolean(activeStreamingRunId && activeStreamingRunId === ev.run_id);
        const showFooter =
          Boolean(acc) &&
          acc?.lastAssistantEventId === ev.id &&
          !acc.hasLaterNonAssistantWork &&
          !isStreamingSameRun;

        if (!p.content && !p.reasoning && !showFooter) break;

        items.push({
          kind: 'assistant',
          id: ev.id,
          event: ev,
          payload: p,
          turnTelemetry:
            showFooter && acc
              ? {
                  model: acc.model,
                  promptTokens: acc.promptTokens,
                  cachedPromptTokens: acc.cachedPromptTokens,
                  outputTokens: acc.outputTokens,
                  tokensPerSec: acc.tokensPerSec,
                  firstTokenMs: acc.firstTokenMs,
                  stepCount: acc.stepCount,
                  createdAt: acc.createdAt,
                  copyText: p.content?.trim() ? p.content : acc.lastNonEmptyContent,
                }
              : undefined,
        });
        break;
      }

      case 'tool_call': {
        const call = parseJsonSafe<ToolCallPayload>(ev.payload);
        if (!call) break;
        consumedToolCallIds.add(call.tool_call_id);
        if (subagentToolCallIdsToHide.has(call.tool_call_id)) {
          break;
        }
        const paired = toolResultByCallId.get(call.tool_call_id);
        items.push({
          kind: 'tool',
          id: ev.id,
          callEvent: ev,
          call,
          resultEvent: paired?.event,
          result: paired?.payload,
        });
        break;
      }

      case 'tool_result': {
        const res = parseJsonSafe<ToolResultPayload>(ev.payload);
        if (!res) break;
        if (consumedToolCallIds.has(res.tool_call_id)) {
          break;
        }
        // Orphan tool_result fallback (rare)
        items.push({
          kind: 'tool',
          id: ev.id,
          callEvent: ev,
          call: { tool_call_id: res.tool_call_id, tool_name: res.tool_name, arguments: {} },
          resultEvent: ev,
          result: res,
        });
        break;
      }

      case 'subagent_spawned': {
        const spawned = parseJsonSafe<SubagentSpawnedPayload>(ev.payload);
        if (!spawned) break;
        consumedSubagentChildIds.add(spawned.child_session_id);
        const pairedCompleted = subagentCompletedByChildId.get(spawned.child_session_id);
        items.push({
          kind: 'subagent',
          id: ev.id,
          spawnEvent: ev,
          spawned,
          completedEvent: pairedCompleted?.event,
          completed: pairedCompleted?.payload,
        });
        break;
      }

      case 'subagent_completed': {
        const completed = parseJsonSafe<SubagentCompletedPayload>(ev.payload);
        if (completed?.child_session_id && consumedSubagentChildIds.has(completed.child_session_id)) {
          break;
        }
        items.push({ kind: 'event', id: ev.id, event: ev });
        break;
      }

      default:
        items.push({ kind: 'event', id: ev.id, event: ev });
        break;
    }
  }

  return items;
}

export interface TurnProcessSummary {
  toolCount: number;
  subagentCount: number;
  intermediateCount: number;
  hasError: boolean;
}

export type RenderTimelineBlock =
  | {
      kind: 'single';
      item: TimelineItem;
    }
  | {
      kind: 'turn_process';
      id: string;
      items: TimelineItem[];
      summary: TurnProcessSummary;
      isActive: boolean;
    };

function isTurnBoundaryItem(item: TimelineItem): boolean {
  if (item.kind !== 'event') return false;
  if (
    item.event.event_type === 'user_message' ||
    item.event.event_type === 'mode_upgraded' ||
    item.event.event_type === 'context_compacted'
  ) {
    return true;
  }
  if (item.event.event_type === 'system_notice') {
    const p = parseJsonSafe<{ kind?: string }>(item.event.payload);
    if (p?.kind === 'context_compacted') return true;
  }
  return false;
}

/**
 * Groups completed multi-step assistant turns so intermediate process items (tool calls,
 * subagents, intermediate messages, historical approvals, job callbacks) collapse cleanly
 * into a single expandable summary section above the final assistant message.
 */
export function groupTimelineForRender(
  items: TimelineItem[],
  opts?: { isSessionActive?: boolean }
): RenderTimelineBlock[] {
  const blocks: RenderTimelineBlock[] = [];
  const isSessionActive = Boolean(opts?.isSessionActive);

  let segment: TimelineItem[] = [];

  const flushSegment = (isLastSegment: boolean) => {
    if (segment.length === 0) return;

    let finalIdx = -1;
    for (let i = segment.length - 1; i >= 0; i--) {
      const it = segment[i];
      if (it.kind === 'assistant' && Boolean(it.turnTelemetry)) {
        finalIdx = i;
        break;
      }
    }

    if (finalIdx <= 0) {
      for (const it of segment) {
        blocks.push({ kind: 'single', item: it });
      }
      segment = [];
      return;
    }

    const processItems = segment
      .slice(0, finalIdx)
      .filter((it) => !(it.kind === 'event' && it.event.event_type === 'approval_resolved'));

    if (processItems.length > 0) {
      let toolCount = 0;
      let subagentCount = 0;
      let intermediateCount = 0;
      let hasError = false;
      for (const p of processItems) {
        if (p.kind === 'tool') {
          toolCount += 1;
          if (p.result?.is_error) hasError = true;
        } else if (p.kind === 'subagent') {
          subagentCount += 1;
          if (p.completed?.error) hasError = true;
        } else {
          intermediateCount += 1;
        }
      }
      blocks.push({
        kind: 'turn_process',
        id: `process-${segment[finalIdx].id}`,
        items: processItems,
        summary: { toolCount, subagentCount, intermediateCount, hasError },
        isActive: isLastSegment && isSessionActive,
      });
    }

    blocks.push({ kind: 'single', item: segment[finalIdx] });

    for (let i = finalIdx + 1; i < segment.length; i++) {
      blocks.push({ kind: 'single', item: segment[i] });
    }
    segment = [];
  };

  for (const item of items) {
    if (isTurnBoundaryItem(item)) {
      flushSegment(false);
      blocks.push({ kind: 'single', item });
    } else {
      segment.push(item);
    }
  }
  flushSegment(true);

  return blocks;
}
