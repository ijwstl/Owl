import React, { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Bell,
  Check,
  CheckCircle2,
  Info,
  AlertTriangle,
  XCircle,
  X,
  ShieldAlert,
  Terminal,
  FileDiff,
  Trash2,
  Bot,
  Puzzle,
  Clock,
  ExternalLink,
  Trash,
  Minimize2,
  ArrowUpRight,
  TimerReset,
  Hourglass,
} from 'lucide-react';
import { useOwlStore } from '../store/useOwlStore';
import type {
  ApprovalRecord,
  FSDeleteSummary,
  FSEditSummary,
  FSWriteSummary,
  JobPromoteAction,
  JobPromotePromptPayload,
  ShellExecSummary,
} from '../types/owl';
import {
  formatRelativeTime,
  formatTime,
  parseJsonSafe,
  stringifyPretty,
} from '../utils/format';
import { DiffViewer } from './DiffViewer';
import { FileTypeIcon } from './FileTypeIcon';
import { Button } from './ui/button';
import { Badge } from './ui/badge';
import { Input } from './ui/input';
import { Switch } from './ui/switch';

interface ApprovalPopupItemProps {
  approval: ApprovalRecord;
  sessionTitle?: string;
  onJumpToSession?: () => void;
  onMinimize?: () => void;
  onResolve: (
    approvalId: string,
    input: { approved: boolean; allow_session?: boolean; reject_reason?: string }
  ) => Promise<void>;
}

const ApprovalPopupItem: React.FC<ApprovalPopupItemProps> = ({
  approval,
  sessionTitle,
  onJumpToSession,
  onMinimize,
  onResolve,
}) => {
  const { t } = useTranslation();
  const [allowSession, setAllowSession] = useState(false);
  const [showRejectInput, setShowRejectInput] = useState(false);
  const [rejectReason, setRejectReason] = useState('');
  const [submitting, setSubmitting] = useState(false);

  const isHighRisk = approval.risk_level === 'L3';
  const isReadOnly = approval.risk_level === 'L1';
  const isShell = approval.tool_name === 'shell_exec';
  const isDelete = approval.tool_name === 'fs_delete';
  const isDiffTool = approval.tool_name === 'fs_write' || approval.tool_name === 'fs_edit';

  const shellSummary = isShell ? parseJsonSafe<ShellExecSummary>(approval.summary) : null;
  const writeSummary =
    approval.tool_name === 'fs_write'
      ? parseJsonSafe<FSWriteSummary>(approval.summary)
      : null;
  const editSummary =
    approval.tool_name === 'fs_edit'
      ? parseJsonSafe<FSEditSummary>(approval.summary)
      : null;
  const deleteSummary = isDelete
    ? parseJsonSafe<FSDeleteSummary>(approval.summary)
    : null;
  const diffSummary = writeSummary || editSummary;

  const riskLabel = isHighRisk
    ? t('approval.riskHighRisk')
    : isReadOnly
    ? t('approval.riskReadOnly')
    : t('approval.riskWorkspaceEdit');

  const handleApprove = async () => {
    if (submitting) return;
    setSubmitting(true);
    try {
      await onResolve(approval.id, {
        approved: true,
        allow_session: !isHighRisk ? allowSession : false,
      });
    } finally {
      setSubmitting(false);
    }
  };

  const handleReject = async () => {
    if (submitting) return;
    setSubmitting(true);
    try {
      await onResolve(approval.id, {
        approved: false,
        reject_reason: rejectReason.trim() || undefined,
      });
    } finally {
      setSubmitting(false);
      setShowRejectInput(false);
    }
  };

  return (
    <div
      className={`pointer-events-auto w-full rounded-xl border bg-panel shadow-2xl overflow-hidden ${
        isHighRisk ? 'border-rose-500/45' : 'border-amber-500/40'
      }`}
    >
      {/* Header */}
      <div className="flex items-center justify-between gap-2 border-b border-hairline bg-elevated/90 px-3 py-2">
        <div className="flex items-center gap-1.5 min-w-0">
          {isShell ? (
            <Terminal
              className={`h-3.5 w-3.5 shrink-0 ${
                isHighRisk ? 'text-rose-400' : 'text-amber-400'
              }`}
            />
          ) : isDelete ? (
            <Trash2 className="h-3.5 w-3.5 shrink-0 text-rose-400" />
          ) : isDiffTool ? (
            <FileDiff
              className={`h-3.5 w-3.5 shrink-0 ${
                isHighRisk ? 'text-rose-400' : 'text-amber-400'
              }`}
            />
          ) : (
            <ShieldAlert className="h-3.5 w-3.5 shrink-0 text-amber-400" />
          )}
          <Badge
            variant={isHighRisk ? 'destructive' : isReadOnly ? 'default' : 'warning'}
            className="text-[10px] px-1.5 py-0 shrink-0"
          >
            {riskLabel}
          </Badge>
          <span className="font-mono text-xs font-semibold text-ink truncate">
            {approval.tool_name}
          </span>
          {approval.source_type === 'subagent' && (
            <Badge variant="secondary" className="text-[10px] px-1 py-0 shrink-0">
              <Bot className="h-2.5 w-2.5" />
            </Badge>
          )}
          {approval.source_type === 'plugin' && (
            <Badge variant="default" className="text-[10px] px-1 py-0 shrink-0">
              <Puzzle className="h-2.5 w-2.5" />
            </Badge>
          )}
        </div>

        <div className="flex items-center gap-1.5 shrink-0 text-[11px] text-ink-muted">
          <Clock className="h-3 w-3" />
          <span className="font-mono">{formatTime(approval.created_at)}</span>
          {onMinimize && (
            <button
              type="button"
              onClick={onMinimize}
              title={t('notifications.minimizeToCenter')}
              className="ml-0.5 rounded p-0.5 text-ink-muted hover:bg-hover hover:text-ink transition-colors"
            >
              <Minimize2 className="h-3 w-3" />
            </button>
          )}
        </div>
      </div>

      {/* Session origin link */}
      {sessionTitle && onJumpToSession && (
        <div className="flex items-center justify-between gap-2 border-b border-hairline/60 bg-canvas/50 px-3 py-1 text-[11px] text-ink-muted">
          <span className="truncate">{sessionTitle}</span>
          <button
            type="button"
            onClick={onJumpToSession}
            className="inline-flex items-center gap-1 text-ink-secondary hover:text-ink shrink-0"
          >
            <span>{t('notifications.viewSession')}</span>
            <ExternalLink className="h-2.5 w-2.5" />
          </button>
        </div>
      )}

      {/* Payload Preview */}
      <div className="p-3 space-y-2.5">
        {isShell && shellSummary && (
          <div className="space-y-1">
            <div className="owl-code-surface rounded-lg border border-zinc-800/90 bg-[#14161a] px-2.5 py-2 font-mono text-xs text-[#e6e8ec] max-h-28 overflow-auto select-text cursor-text">
              <span className="select-none text-emerald-400 mr-1.5">$</span>
              <span className="whitespace-pre-wrap break-all">{shellSummary.command}</span>
            </div>
            {shellSummary.cwd && (
              <div className="font-mono text-[10px] text-ink-muted truncate" title={shellSummary.cwd}>
                {shellSummary.cwd}
              </div>
            )}
          </div>
        )}

        {isDiffTool && diffSummary && (
          <div className="space-y-1.5">
            <div className="flex items-center justify-between gap-2 text-[11px]">
              <button
                type="button"
                onClick={() =>
                  useOwlStore.getState().openFilePreview({
                    path: diffSummary.path,
                    sessionId: approval.session_id,
                  })
                }
                className="inline-flex items-center gap-1 font-mono text-sky-600 hover:underline dark:text-sky-300 truncate min-w-0"
                title={diffSummary.path}
              >
                <FileTypeIcon filename={diffSummary.path} className="h-3.5 w-3.5" />
                <span className="truncate">{diffSummary.path}</span>
              </button>
              <div className="flex items-center gap-1.5 font-mono shrink-0">
                <span className="text-emerald-400">+{diffSummary.added_lines ?? 0}</span>
                <span className="text-rose-400">-{diffSummary.removed_lines ?? 0}</span>
              </div>
            </div>
            <div className="max-h-36 overflow-auto rounded-lg">
              <DiffViewer diff={diffSummary.diff ?? ''} />
            </div>
          </div>
        )}

        {isDelete && deleteSummary && (
          <div className="rounded-lg border border-rose-500/30 bg-rose-500/10 px-2.5 py-2 flex items-start gap-2">
            <AlertTriangle className="h-3.5 w-3.5 text-rose-400 shrink-0 mt-0.5" />
            <div className="text-xs min-w-0">
              <p className="font-mono text-ink break-all">{deleteSummary.path}</p>
            </div>
          </div>
        )}

        {!shellSummary && !diffSummary && !deleteSummary && (
          <pre className="owl-code-surface overflow-auto rounded-lg border border-zinc-800/90 bg-[#14161a] px-2.5 py-2 font-mono text-[11px] text-zinc-200 max-h-28 select-text cursor-text">
            {stringifyPretty(approval.summary || approval.args)}
          </pre>
        )}

        {/* Reject Reason Inline Input */}
        {showRejectInput && (
          <div className="flex items-center gap-1.5">
            <Input
              value={rejectReason}
              onChange={(e) => setRejectReason(e.target.value)}
              onKeyDown={(e) => {
                if (e.nativeEvent.isComposing || e.keyCode === 229) return;
                if (e.key === 'Enter') void handleReject();
              }}
              placeholder={t('approval.rejectReasonPlaceholder')}
              className="h-7 text-xs"
              autoFocus
            />
            <Button
              type="button"
              variant="destructive"
              size="sm"
              disabled={submitting}
              onClick={() => void handleReject()}
              className="h-7 px-2.5 text-xs"
            >
              {t('common.confirm')}
            </Button>
          </div>
        )}

        {/* Action Row */}
        <div className="flex items-center justify-between gap-2 pt-0.5">
          {!isHighRisk ? (
            <label className="inline-flex items-center gap-1.5 text-[11px] text-ink-secondary cursor-pointer select-none min-w-0">
              <Switch checked={allowSession} onCheckedChange={setAllowSession} />
              <span className="truncate">{t('approval.allowSession')}</span>
            </label>
          ) : (
            <span className="text-[11px] text-rose-400/90 truncate">{t('approval.riskHighRisk')}</span>
          )}

          <div className="flex items-center gap-1.5 shrink-0">
            <Button
              type="button"
              variant="secondary"
              size="sm"
              disabled={submitting}
              onClick={() => setShowRejectInput((v) => !v)}
              className="h-7 px-2.5 text-xs text-rose-400 hover:text-rose-300"
            >
              <X className="h-3 w-3" />
              {t('approval.reject')}
            </Button>
            <Button
              type="button"
              size="sm"
              disabled={submitting}
              onClick={() => void handleApprove()}
              className="h-7 px-2.5 text-xs bg-emerald-600 text-white hover:bg-emerald-500"
            >
              <Check className="h-3 w-3" />
              {t('approval.approve')}
            </Button>
          </div>
        </div>
      </div>
    </div>
  );
};

interface JobPromotePopupItemProps {
  prompt: JobPromotePromptPayload;
  sessionTitle?: string;
  onJumpToSession?: () => void;
  onDecide: (jobId: string, action: JobPromoteAction, extendSec?: number) => Promise<void>;
}

const JobPromotePopupItem: React.FC<JobPromotePopupItemProps> = ({
  prompt,
  sessionTitle,
  onJumpToSession,
  onDecide,
}) => {
  const { t } = useTranslation();
  const [now, setNow] = useState(() => Date.now());
  const [submitting, setSubmitting] = useState(false);

  const initialWindowMs = useMemo(() => {
    const span = Math.max(1000, prompt.promote_at - Date.now());
    return Math.min(10000, span);
  }, [prompt.job_id, prompt.promote_at]);

  useEffect(() => {
    const timer = window.setInterval(() => {
      setNow(Date.now());
    }, 200);
    return () => window.clearInterval(timer);
  }, []);

  const remainingMs = Math.max(0, prompt.promote_at - now);
  const remainingSec = Math.ceil(remainingMs / 1000);
  const progressPct = Math.max(0, Math.min(100, (remainingMs / initialWindowMs) * 100));
  const extendSec = prompt.extend_sec > 0 ? prompt.extend_sec : 30;

  const handleAction = async (action: JobPromoteAction) => {
    if (submitting) return;
    setSubmitting(true);
    try {
      await onDecide(prompt.job_id, action, action === 'extend' ? extendSec : undefined);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="pointer-events-auto w-full rounded-xl border border-sky-500/45 bg-panel shadow-2xl overflow-hidden">
      {/* Header */}
      <div className="flex items-center justify-between gap-2 border-b border-hairline bg-elevated/90 px-3 py-2">
        <div className="flex items-center gap-1.5 min-w-0">
          <Terminal className="h-3.5 w-3.5 shrink-0 text-sky-400" />
          <span className="text-xs font-semibold text-ink truncate">
            {t('jobPromote.title')}
          </span>
        </div>
        <Badge
          variant="outline"
          className="font-mono text-[11px] px-1.5 py-0 border-sky-500/40 text-sky-400 shrink-0"
        >
          {t('jobPromote.countdownBadge', { sec: remainingSec })}
        </Badge>
      </div>

      {/* Live Countdown Progress Bar */}
      <div className="h-1 w-full bg-elevated overflow-hidden">
        <div
          className="h-full bg-sky-500 transition-[width] duration-200 ease-linear"
          style={{ width: `${progressPct}%` }}
        />
      </div>

      {/* Session Origin */}
      {sessionTitle && onJumpToSession && (
        <div className="flex items-center justify-between gap-2 border-b border-hairline/60 bg-canvas/50 px-3 py-1 text-[11px] text-ink-muted">
          <span className="truncate">{sessionTitle}</span>
          <button
            type="button"
            onClick={onJumpToSession}
            className="inline-flex items-center gap-1 text-ink-secondary hover:text-ink shrink-0"
          >
            <span>{t('notifications.viewSession')}</span>
            <ExternalLink className="h-2.5 w-2.5" />
          </button>
        </div>
      )}

      {/* Command + 3 Choices */}
      <div className="p-3 space-y-2.5">
        <div className="owl-code-surface rounded-lg border border-zinc-800/90 bg-[#14161a] px-2.5 py-2 font-mono text-xs text-[#e6e8ec] max-h-20 overflow-auto select-text cursor-text">
          <span className="select-none text-emerald-400 mr-1.5">$</span>
          <span className="whitespace-pre-wrap break-all">{prompt.command}</span>
        </div>

        <p className="text-[11px] text-ink-muted leading-relaxed">
          {t('jobPromote.description', { sec: remainingSec })}
        </p>

        <div className="grid grid-cols-3 gap-1.5">
          <Button
            type="button"
            size="sm"
            disabled={submitting}
            onClick={() => void handleAction('promote_now')}
            className="h-7 px-2 text-[11px] bg-sky-600 text-white hover:bg-sky-500"
          >
            <ArrowUpRight className="h-3 w-3 shrink-0" />
            <span className="truncate">{t('jobPromote.promoteNow')}</span>
          </Button>
          <Button
            type="button"
            variant="secondary"
            size="sm"
            disabled={submitting}
            onClick={() => void handleAction('extend')}
            className="h-7 px-2 text-[11px]"
          >
            <TimerReset className="h-3 w-3 shrink-0" />
            <span className="truncate">{t('jobPromote.extendWait', { sec: extendSec })}</span>
          </Button>
          <Button
            type="button"
            variant="secondary"
            size="sm"
            disabled={submitting}
            onClick={() => void handleAction('block_wait')}
            className="h-7 px-2 text-[11px]"
          >
            <Hourglass className="h-3 w-3 shrink-0" />
            <span className="truncate">{t('jobPromote.blockWait')}</span>
          </Button>
        </div>
      </div>
    </div>
  );
};

/**
 * Unified bottom-right host for:
 *  1. Live 10-second pre-promotion countdown popups for long-running shell commands
 *  2. Stacked floating tool approval popups (automatically disappear once resolved)
 *  3. Transient toast alerts
 *  4. Collapsible Notification Center drawer showing all pending approvals & notification history
 */
export const NotificationCenterHost: React.FC = () => {
  const { t } = useTranslation();
  const toasts = useOwlStore((s) => s.toasts);
  const dismissToast = useOwlStore((s) => s.dismissToast);
  const notifications = useOwlStore((s) => s.notifications);
  const notificationCenterOpen = useOwlStore((s) => s.notificationCenterOpen);
  const setNotificationCenterOpen = useOwlStore((s) => s.setNotificationCenterOpen);
  const dismissNotification = useOwlStore((s) => s.dismissNotification);
  const clearNotifications = useOwlStore((s) => s.clearNotifications);
  const pendingApprovals = useOwlStore((s) => s.pendingApprovals);
  const resolveApproval = useOwlStore((s) => s.resolveApproval);
  const pendingJobPromotions = useOwlStore((s) => s.pendingJobPromotions);
  const decideJobPromotion = useOwlStore((s) => s.decideJobPromotion);
  const sessions = useOwlStore((s) => s.sessions);
  const selectSession = useOwlStore((s) => s.selectSession);
  const setActiveAppView = useOwlStore((s) => s.setActiveAppView);

  // Approvals the user temporarily tucked into the Notification Center (still pending & visible inside center)
  const [minimizedIds, setMinimizedIds] = useState<Record<string, boolean>>({});

  const activePendingApprovals = useMemo(
    () => pendingApprovals.filter((a) => a.status === 'pending'),
    [pendingApprovals]
  );

  const visibleFloatingApprovals = useMemo(
    () => activePendingApprovals.filter((a) => !minimizedIds[a.id]),
    [activePendingApprovals, minimizedIds]
  );

  const sessionTitleMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const s of sessions) {
      map.set(s.id, s.title || t('chat.untitled'));
    }
    return map;
  }, [sessions, t]);

  const jumpToSession = (sessionId: string) => {
    setActiveAppView('workbench');
    void selectSession(sessionId);
  };

  const renderLevelIcon = (level: string) => {
    if (level === 'success') {
      return <CheckCircle2 className="h-4 w-4 text-emerald-400 shrink-0 mt-0.5" />;
    }
    if (level === 'warn') {
      return <AlertTriangle className="h-4 w-4 text-amber-400 shrink-0 mt-0.5" />;
    }
    if (level === 'error') {
      return <XCircle className="h-4 w-4 text-rose-400 shrink-0 mt-0.5" />;
    }
    return <Info className="h-4 w-4 text-ink shrink-0 mt-0.5" />;
  };

  return (
    <>
      {/* Bottom-Right Notification Center Drawer */}
      {notificationCenterOpen && (
        <div
          className="fixed bottom-10 right-3 z-50 flex w-[410px] max-w-[calc(100vw-24px)] max-h-[75vh] flex-col rounded-2xl border border-hairline-strong bg-panel shadow-2xl overflow-hidden"
          role="dialog"
          aria-label={t('notifications.title')}
        >
          {/* Drawer Header */}
          <div className="flex items-center justify-between gap-2 border-b border-hairline bg-elevated/80 px-4 py-2.5 select-none">
            <div className="flex items-center gap-2">
              <Bell className="h-4 w-4 text-ink" />
              <span className="text-sm font-semibold text-ink">{t('notifications.title')}</span>
              {activePendingApprovals.length > 0 && (
                <Badge variant="warning" className="text-[10px] px-1.5 py-0">
                  {t('notifications.pendingApprovalCount', {
                    count: activePendingApprovals.length,
                  })}
                </Badge>
              )}
            </div>
            <div className="flex items-center gap-1">
              {notifications.length > 0 && (
                <button
                  type="button"
                  onClick={clearNotifications}
                  className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs text-ink-muted hover:bg-hover hover:text-ink transition-colors"
                  title={t('notifications.clearAll')}
                >
                  <Trash className="h-3 w-3" />
                  <span>{t('notifications.clearAll')}</span>
                </button>
              )}
              <button
                type="button"
                onClick={() => setNotificationCenterOpen(false)}
                className="rounded-md p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors"
                aria-label={t('common.close')}
              >
                <X className="h-4 w-4" />
              </button>
            </div>
          </div>

          {/* Drawer Body */}
          <div className="flex-1 overflow-y-auto">
            {/* Active 10s Shell Pre-Promotion Countdowns */}
            {pendingJobPromotions.length > 0 && (
              <div className="border-b border-hairline p-3 space-y-2">
                <div className="px-1 text-[11px] font-semibold uppercase tracking-wide text-sky-500 dark:text-sky-400">
                  {t('jobPromote.title')} ({pendingJobPromotions.length})
                </div>
                {pendingJobPromotions.map((jp) => (
                  <JobPromotePopupItem
                    key={jp.job_id}
                    prompt={jp}
                    sessionTitle={sessionTitleMap.get(jp.session_id)}
                    onJumpToSession={() => {
                      setNotificationCenterOpen(false);
                      jumpToSession(jp.session_id);
                    }}
                    onDecide={decideJobPromotion}
                  />
                ))}
              </div>
            )}

            {/* Active Pending Approvals (vanish automatically upon approval/rejection) */}
            {activePendingApprovals.length > 0 && (
              <div className="border-b border-hairline p-3 space-y-2">
                <div className="px-1 text-[11px] font-semibold uppercase tracking-wide text-amber-500 dark:text-amber-400">
                  {t('notifications.sectionApprovals')} ({activePendingApprovals.length})
                </div>
                {activePendingApprovals.map((ap) => (
                  <ApprovalPopupItem
                    key={ap.id}
                    approval={ap}
                    sessionTitle={sessionTitleMap.get(ap.session_id)}
                    onJumpToSession={() => {
                      setNotificationCenterOpen(false);
                      jumpToSession(ap.session_id);
                    }}
                    onResolve={resolveApproval}
                  />
                ))}
              </div>
            )}

            {/* Notification History (full-bleed edge-to-edge rows, no nested card borders) */}
            <div>
              {activePendingApprovals.length > 0 && notifications.length > 0 && (
                <div className="border-b border-hairline/70 bg-elevated/40 px-4 py-1.5 text-[11px] font-semibold uppercase tracking-wide text-ink-muted">
                  {t('notifications.sectionHistory')} ({notifications.length})
                </div>
              )}

              {notifications.length === 0 && activePendingApprovals.length === 0 ? (
                <div className="py-12 text-center space-y-1.5 select-none">
                  <Bell className="h-7 w-7 mx-auto text-ink-muted opacity-30" />
                  <p className="text-xs text-ink-muted">{t('notifications.empty')}</p>
                </div>
              ) : (
                <div className="divide-y divide-hairline/70">
                  {notifications.map((item) => (
                    <div
                      key={item.id}
                      className="group flex items-start gap-2.5 px-4 py-3 hover:bg-hover/40 transition-colors"
                    >
                      {renderLevelIcon(item.level)}
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center justify-between gap-2">
                          <p className="text-xs font-medium text-ink truncate">{item.title}</p>
                          <span className="font-mono text-[10px] text-ink-muted shrink-0">
                            {formatRelativeTime(item.createdAt)}
                          </span>
                        </div>
                        {item.description && (
                          <p className="mt-0.5 text-xs text-ink-secondary break-words whitespace-pre-wrap">
                            {item.description}
                          </p>
                        )}
                      </div>
                      <button
                        type="button"
                        onClick={() => dismissNotification(item.id)}
                        className="opacity-0 group-hover:opacity-100 rounded p-0.5 text-ink-muted hover:text-ink transition-opacity"
                        aria-label={t('common.close')}
                      >
                        <X className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        </div>
      )}

      {/* Floating Bottom-Right Stack (Toasts + Pre-Promotion Countdowns + Stacked Pending Approval Popups when Notification Center is closed) */}
      {!notificationCenterOpen &&
        (toasts.length > 0 ||
          pendingJobPromotions.length > 0 ||
          visibleFloatingApprovals.length > 0) && (
          <div
            className="fixed bottom-10 right-3 z-50 flex w-[410px] max-w-[calc(100vw-24px)] max-h-[76vh] flex-col justify-end gap-2.5 overflow-y-auto pointer-events-none pr-0.5"
            aria-live="polite"
          >
            {/* Transient Toasts */}
            {toasts.map((item) => (
              <div
                key={item.id}
                className="pointer-events-auto flex items-start gap-2.5 rounded-xl border border-hairline-strong bg-elevated px-3.5 py-2.5 shadow-xl"
              >
                {renderLevelIcon(item.level)}
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-2">
                    <p className="text-sm font-medium text-ink truncate">{item.title}</p>
                    {item.source && (
                      <span className="rounded bg-hover px-1.5 py-0.5 font-mono text-[10px] text-ink-muted">
                        {item.source}
                      </span>
                    )}
                  </div>
                  {item.description && (
                    <p className="mt-0.5 text-xs text-ink-secondary break-words whitespace-pre-wrap">
                      {item.description}
                    </p>
                  )}
                </div>
                <button
                  type="button"
                  onClick={() => dismissToast(item.id)}
                  className="text-ink-muted hover:text-ink transition-colors"
                  aria-label={t('common.close')}
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
            ))}

            {/* Active 10-Second Shell Auto-Background Countdowns */}
            {pendingJobPromotions.map((jp) => (
              <JobPromotePopupItem
                key={jp.job_id}
                prompt={jp}
                sessionTitle={sessionTitleMap.get(jp.session_id)}
                onJumpToSession={() => jumpToSession(jp.session_id)}
                onDecide={decideJobPromotion}
              />
            ))}

            {/* Stacked Pending Approval Popups (arranged vertically when multiple exist) */}
            {visibleFloatingApprovals.map((ap) => (
              <ApprovalPopupItem
                key={ap.id}
                approval={ap}
                sessionTitle={sessionTitleMap.get(ap.session_id)}
                onJumpToSession={() => jumpToSession(ap.session_id)}
                onMinimize={() =>
                  setMinimizedIds((prev) => ({ ...prev, [ap.id]: true }))
                }
                onResolve={resolveApproval}
              />
            ))}
          </div>
        )}
    </>
  );
};
