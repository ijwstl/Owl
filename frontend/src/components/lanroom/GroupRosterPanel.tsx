import React, { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Gauge, Monitor, Plus, Square, Trash2, Users } from 'lucide-react';
import { owlApi } from '../../api/client';
import { useOwlStore } from '../../store/useOwlStore';
import type {
  LANAccessMode,
  LANApprovalPolicy,
  LANSeatRecord,
} from '../../types/owl';
import { formatTokenCount } from '../../utils/format';
import { ModelSwitcherPopover } from '../ModelSwitcherPopover';
import { Badge } from '../ui/badge';
import { Button } from '../ui/button';
import { Input } from '../ui/input';
import { SimpleSelect } from '../ui/select';

const EMPTY_SEATS: LANSeatRecord[] = [];

interface GroupRosterPanelProps {
  sessionId: string;
}

/**
 * Group chat seat roster & participants panel, mounted inside DetailsPanel as a dedicated
 * tab whenever the active session is a multi-agent group chat (`session_kind === 'lan_group'`).
 */
export const GroupRosterPanel: React.FC<GroupRosterPanelProps> = ({ sessionId }) => {
  const { t } = useTranslation();
  const detail = useOwlStore((s) => s.lanRoomDetailBySession[sessionId]);
  const loadLANRoomBySession = useOwlStore((s) => s.loadLANRoomBySession);
  const agentRuntimes = useOwlStore((s) => s.agentRuntimes);
  const sessionStatsById = useOwlStore((s) => s.sessionStatsById);
  const config = useOwlStore((s) => s.config);
  const pushToast = useOwlStore((s) => s.pushToast);
  const insertLANRoomMention = useOwlStore((s) => s.insertLANRoomMention);

  const [addSeatOpen, setAddSeatOpen] = useState(false);
  const [addSeatHandle, setAddSeatHandle] = useState('');
  const [addSeatRuntime, setAddSeatRuntime] = useState('owl-native');
  const [addSeatAccess, setAddSeatAccess] = useState<LANAccessMode>('readonly');
  const [addSeatPolicy, setAddSeatPolicy] = useState<LANApprovalPolicy>('smart_deny');
  const [addSeatHint, setAddSeatHint] = useState('');

  const room = detail?.room;
  const seats = detail?.seats ?? EMPTY_SEATS;
  const participants = detail?.participants ?? [];
  const isEnded = room?.status === 'ended';
  const compactRatio = config?.runtime?.context_compact_ratio ?? 0.75;

  const managedSeats = useMemo(
    () => seats.filter((s) => s.trust_mode === 'managed_fleet'),
    [seats]
  );

  const runtimeOptions = useMemo(() => {
    const list = agentRuntimes.filter((r) => r.enabled);
    if (list.length === 0) return [{ value: 'owl-native', label: 'Owl Native' }];
    return list.map((r) => ({
      value: r.id,
      label: r.kind === 'acp' ? `${r.name} (ACP)` : r.name,
    }));
  }, [agentRuntimes]);

  const policyOptions = useMemo(
    () => [
      { value: 'smart_deny', label: t('lanRoom.policySmart') },
      { value: 'allow_all', label: t('lanRoom.policyAllowAll') },
      { value: 'ask', label: t('lanRoom.policyAsk') },
    ],
    [t]
  );

  const accessOptions = useMemo(
    () => [
      { value: 'readwrite', label: t('lanRoom.accessReadWrite') },
      { value: 'readonly', label: t('lanRoom.accessReadOnly') },
    ],
    [t]
  );

  const handleAddLocalSeat = async () => {
    if (!room || !addSeatHandle.trim()) return;
    try {
      await owlApi.addLANRoomSeat(room.room_id, {
        agent_handle: addSeatHandle.trim(),
        runtime_id: addSeatRuntime,
        access_mode: addSeatAccess,
        approval_policy: addSeatPolicy,
        role_hint: addSeatHint.trim(),
      });
      setAddSeatOpen(false);
      setAddSeatHandle('');
      setAddSeatHint('');
      await loadLANRoomBySession(sessionId);
      pushToast({ level: 'success', title: t('lanRoom.seatAddedToast') });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.error'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  if (!room) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center px-6 text-center text-ink-muted">
        <Users className="mb-2 h-8 w-8 opacity-30" />
        <p className="text-sm text-ink-secondary">{t('common.loading')}</p>
      </div>
    );
  }

  return (
    <div className="flex h-full flex-col overflow-hidden">
      <div className="flex items-center justify-between border-b border-hairline px-3.5 py-2 text-xs text-ink-muted">
        <span className="font-medium text-ink-secondary">
          {t('lanRoom.seatsRosterTitle')} ({seats.length})
        </span>
        {!isEnded && (
          <Button
            size="sm"
            variant="secondary"
            className="h-6 gap-1 px-2 text-[11px]"
            onClick={() => setAddSeatOpen((v) => !v)}
          >
            <Plus className="h-3 w-3" />
            {t('lanRoom.addSeat')}
          </Button>
        )}
      </div>

      <div className="flex-1 space-y-3 overflow-y-auto p-3">
        {/* Bulk Managed Fleet Policy Switcher (Scene A) */}
        {!isEnded && managedSeats.length > 0 && (
          <div className="rounded-lg border border-emerald-500/30 bg-emerald-500/10 p-2">
            <div className="mb-1.5 flex items-center gap-1 text-[11px] font-semibold text-emerald-700 dark:text-emerald-300">
              <Monitor className="h-3 w-3" />
              {t('lanRoom.fleetQuickPolicyTitle')}
            </div>
            <div className="flex gap-1">
              {(['allow_all', 'smart_deny', 'ask'] as LANApprovalPolicy[]).map((p) => (
                <button
                  key={p}
                  type="button"
                  onClick={() =>
                    void owlApi
                      .setManagedFleetPolicy(room.room_id, p)
                      .then(() => loadLANRoomBySession(sessionId))
                  }
                  className="flex-1 rounded border border-emerald-500/30 bg-elevated px-1.5 py-1 text-[10.5px] font-medium text-ink hover:bg-hover"
                >
                  {p === 'allow_all'
                    ? t('lanRoom.policyAllowAll')
                    : p === 'smart_deny'
                    ? t('lanRoom.policySmart')
                    : t('lanRoom.policyAsk')}
                </button>
              ))}
            </div>
          </div>
        )}

        {/* Inline Add Local Seat Form */}
        {addSeatOpen && !isEnded && (
          <div className="space-y-2 rounded-lg border border-blue-500/40 bg-elevated p-2.5">
            <Input
              value={addSeatHandle}
              onChange={(e) => setAddSeatHandle(e.target.value)}
              placeholder="@handle (e.g. reviewer)"
              className="h-7 font-mono text-xs"
            />
            <SimpleSelect
              value={addSeatRuntime}
              onValueChange={setAddSeatRuntime}
              options={runtimeOptions}
              className="h-7 px-2 text-xs"
            />
            <div className="grid grid-cols-2 gap-1.5">
              <SimpleSelect
                value={addSeatAccess}
                onValueChange={(v) => setAddSeatAccess(v as LANAccessMode)}
                options={accessOptions}
                className="h-7 px-2 text-xs"
              />
              <SimpleSelect
                value={addSeatPolicy}
                onValueChange={(v) => setAddSeatPolicy(v as LANApprovalPolicy)}
                options={policyOptions}
                className="h-7 px-2 text-xs"
              />
            </div>
            <Input
              value={addSeatHint}
              onChange={(e) => setAddSeatHint(e.target.value)}
              placeholder={t('lanRoom.roleHintPlaceholder')}
              className="h-7 text-xs"
            />
            <div className="flex justify-end gap-1">
              <Button
                size="sm"
                variant="ghost"
                className="h-6 text-[11px]"
                onClick={() => setAddSeatOpen(false)}
              >
                {t('common.cancel')}
              </Button>
              <Button size="sm" className="h-6 text-[11px]" onClick={() => void handleAddLocalSeat()}>
                {t('common.add')}
              </Button>
            </div>
          </div>
        )}

        {/* Seat Cards */}
        {seats.map((seat) => {
          const isControllable =
            seat.trust_mode === 'local' || seat.trust_mode === 'managed_fleet';

          const liveStats = seat.exec_session_id
            ? sessionStatsById[seat.exec_session_id]
            : undefined;
          const ctxUsed = liveStats?.context_used_tokens ?? seat.context_used_tokens ?? 0;
          const ctxMax = liveStats?.context_max_tokens ?? seat.context_max_tokens ?? 0;
          const ctxRatio = ctxMax > 0 ? ctxUsed / ctxMax : 0;
          const ctxPct = ctxMax > 0 ? Math.min(100, Math.round(ctxRatio * 100)) : 0;
          const ctxColor =
            ctxRatio >= 0.9
              ? 'owl-text-danger'
              : ctxRatio >= compactRatio
              ? 'owl-text-warning'
              : ctxUsed > 0
              ? 'owl-text-success'
              : 'text-ink-muted';

          return (
            <div
              key={seat.seat_id}
              className="space-y-1.5 rounded-xl border border-hairline bg-elevated p-2.5 text-xs"
            >
              <div className="flex items-center justify-between gap-1">
                <button
                  type="button"
                  onClick={() => insertLANRoomMention(room.room_id, seat.agent_handle)}
                  className="truncate font-mono font-semibold text-blue-600 hover:underline dark:text-blue-400"
                >
                  @{seat.agent_handle}
                </button>
                <div className="flex items-center gap-1 shrink-0">
                  <span
                    className={`h-2 w-2 rounded-full ${
                      seat.state === 'offline'
                        ? 'bg-ink-muted/40'
                        : seat.state === 'thinking'
                        ? 'bg-blue-500 animate-pulse'
                        : seat.state === 'waiting_approval'
                        ? 'bg-amber-500'
                        : 'bg-emerald-500'
                    }`}
                  />
                  <span className="text-[11px] text-ink-muted">{seat.state}</span>
                </div>
              </div>

              <div className="flex flex-wrap items-center gap-1 text-[11px] text-ink-secondary">
                <span>{seat.display_name}</span>
                <span>·</span>
                <span>{seat.project_name}</span>
                <Badge variant="secondary" className="h-4 px-1 text-[10px]">
                  {seat.access_mode === 'readonly'
                    ? t('lanRoom.accessReadOnly')
                    : t('lanRoom.accessReadWrite')}
                </Badge>
                {seat.trust_mode === 'managed_fleet' && (
                  <Badge className="h-4 bg-emerald-500/15 px-1 text-[10px] text-emerald-600 dark:text-emerald-400">
                    {t('lanRoom.fleetBadge')}
                  </Badge>
                )}
              </div>

              {/* Runtime Label + Live Context Occupancy Telemetry */}
              {(seat.runtime_label || (seat.trust_mode === 'local' && ctxMax > 0)) && (
                <div className="flex items-center justify-between gap-2 text-[11px]">
                  <span className="truncate text-ink-muted">{seat.runtime_label}</span>
                  {seat.trust_mode === 'local' && ctxMax > 0 && (
                    <span
                      className={`inline-flex shrink-0 items-center gap-1 font-mono tabular-nums text-[10.5px] ${ctxColor}`}
                      title={t('telemetry.contextUsage', {
                        used: ctxUsed.toLocaleString(),
                        max: ctxMax.toLocaleString(),
                        pct: ctxPct,
                      })}
                    >
                      <Gauge className="h-3 w-3 shrink-0" />
                      <span>
                        {formatTokenCount(ctxUsed)}/{formatTokenCount(ctxMax)}
                      </span>
                      <span className="opacity-80">({ctxPct}%)</span>
                    </span>
                  )}
                </div>
              )}

              {seat.role_hint && (
                <div className="text-[11px] leading-snug text-ink-secondary">{seat.role_hint}</div>
              )}

              {/* Seat Sovereignty Controls: strictly [Access Mode] then [Approval Policy] (compact sidebar typography) */}
              {!isEnded && isControllable && (
                <div className="space-y-1.5 border-t border-hairline pt-2">
                  <div
                    className={`grid gap-1.5 ${
                      seat.trust_mode === 'local' ? 'grid-cols-2' : 'grid-cols-1'
                    }`}
                  >
                    {seat.trust_mode === 'local' && (
                      <SimpleSelect
                        value={seat.access_mode}
                        onValueChange={(v) =>
                          void owlApi
                            .updateLANRoomSeat(room.room_id, seat.seat_id, {
                              access_mode: v as LANAccessMode,
                            })
                            .then(() => loadLANRoomBySession(sessionId))
                            .catch((err) =>
                              pushToast({
                                level: 'error',
                                title: t('common.error'),
                                description: err instanceof Error ? err.message : String(err),
                              })
                            )
                        }
                        options={accessOptions}
                        className="h-7 px-2 text-xs"
                      />
                    )}
                    <SimpleSelect
                      value={seat.approval_policy}
                      onValueChange={(v) =>
                        void owlApi
                          .updateLANRoomSeat(room.room_id, seat.seat_id, {
                            approval_policy: v as LANApprovalPolicy,
                          })
                          .then(() => loadLANRoomBySession(sessionId))
                      }
                      options={policyOptions}
                      className="h-7 px-2 text-xs"
                    />
                  </div>

                  {/* Bottom Row: Model Switcher (Native + ACP) on left, Stop/Delete on right */}
                  <div className="flex items-center justify-between gap-1 pt-0.5">
                    <div className="min-w-0 flex-1">
                      {seat.trust_mode === 'local' ? (
                        <ModelSwitcherPopover
                          sessionId={seat.exec_session_id}
                          runtimeId={seat.local_runtime_id || 'owl-native'}
                          sessionModelOverride={seat.local_model_override}
                          compact
                          side="bottom"
                          align="end"
                          onSelectDraftModel={(providerId, modelId) => {
                            const nextModel = providerId ? `${providerId}/${modelId}` : modelId;
                            void owlApi
                              .updateLANRoomSeat(room.room_id, seat.seat_id, {
                                model_override: nextModel,
                              })
                              .then(() => loadLANRoomBySession(sessionId))
                              .catch((err) =>
                                pushToast({
                                  level: 'error',
                                  title: t('common.error'),
                                  description: err instanceof Error ? err.message : String(err),
                                })
                              );
                          }}
                        />
                      ) : (
                        <span className="truncate font-mono text-[11px] text-ink-muted">
                          {seat.local_model_override || seat.runtime_label}
                        </span>
                      )}
                    </div>

                    <div className="flex shrink-0 items-center gap-1">
                      {seat.state === 'thinking' && (
                        <button
                          type="button"
                          onClick={() => void owlApi.stopLANRoomSeat(room.room_id, seat.seat_id)}
                          className="inline-flex items-center gap-0.5 rounded bg-rose-500/10 px-1.5 py-0.5 text-[11px] text-rose-600 hover:bg-rose-500/20 dark:text-rose-400"
                        >
                          <Square className="h-2.5 w-2.5 fill-current" />
                          {t('common.stop')}
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={() =>
                          void owlApi
                            .removeLANRoomSeat(room.room_id, seat.seat_id)
                            .then(() => loadLANRoomBySession(sessionId))
                        }
                        className="rounded p-1 text-ink-muted hover:bg-hover hover:text-rose-500 transition-colors"
                        title={t('common.delete')}
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>
                </div>
              )}
            </div>
          );
        })}

        {/* Human Participants (including 0-seat pure humans) */}
        {participants.length > 0 && (
          <div className="border-t border-hairline pt-2">
            <div className="mb-1.5 text-[11px] font-semibold text-ink-muted">
              {t('lanRoom.participantsTitle')} ({participants.length})
            </div>
            <div className="space-y-1">
              {participants.map((u) => (
                <div key={u.user_id} className="flex items-center justify-between text-xs">
                  <span className="truncate text-ink">
                    {u.display_name || u.user_name}
                    <span className="ml-1 text-ink-muted">({u.user_name})</span>
                  </span>
                  <span
                    className={`h-1.5 w-1.5 rounded-full ${
                      u.online ? 'bg-emerald-500' : 'bg-ink-muted/40'
                    }`}
                  />
                </div>
              ))}
            </div>
          </div>
        )}
      </div>
    </div>
  );
};
