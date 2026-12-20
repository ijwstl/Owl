import React, { useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  ShieldAlert,
  Terminal,
  FileDiff,
  Trash2,
  Check,
  X,
  Bot,
  Puzzle,
  AlertTriangle,
  Clock,
} from 'lucide-react';
import type {
  ApprovalRecord,
  FSDeleteSummary,
  FSEditSummary,
  FSWriteSummary,
  ShellExecSummary,
} from '../types/owl';
import {
  formatChannelLabel,
  formatTime,
  parseJsonSafe,
  stringifyPretty,
} from '../utils/format';
import { DiffViewer } from './DiffViewer';
import { Button } from './ui/button';
import { Badge } from './ui/badge';
import { Input } from './ui/input';
import { Switch } from './ui/switch';

interface ApprovalCardProps {
  approval: ApprovalRecord;
  onResolve?: (
    approvalId: string,
    input: { approved: boolean; allow_session?: boolean; reject_reason?: string }
  ) => Promise<void>;
  compact?: boolean;
}

export const ApprovalCard: React.FC<ApprovalCardProps> = ({
  approval,
  onResolve,
  compact = false,
}) => {
  const { t } = useTranslation();
  const [allowSession, setAllowSession] = useState(false);
  const [showRejectInput, setShowRejectInput] = useState(false);
  const [rejectReason, setRejectReason] = useState('');
  const [submitting, setSubmitting] = useState(false);

  const isPending = approval.status === 'pending';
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
  const acpSummary = parseJsonSafe<{
    runtime_id?: string;
    readonly_violation?: boolean;
    readonly_path?: string;
    outside_workspace?: boolean;
  }>(approval.summary);

  const diffSummary = writeSummary || editSummary;
  const riskLabel = isHighRisk
    ? t('approval.riskHighRisk')
    : isReadOnly
    ? t('approval.riskReadOnly')
    : t('approval.riskWorkspaceEdit');

  const handleApprove = async () => {
    if (!onResolve || submitting) return;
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
    if (!onResolve || submitting) return;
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

  const borderTone = !isPending
    ? 'border-hairline bg-panel'
    : isHighRisk
    ? 'border-rose-500/40 bg-panel'
    : 'border-amber-500/35 bg-panel';

  return (
    <div className={`rounded-xl border ${borderTone} overflow-hidden transition-colors`}>
      {/* Card Header */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline px-4 py-2.5 bg-elevated/70">
        <div className="flex flex-wrap items-center gap-2 min-w-0">
          {isShell ? (
            <Terminal className={`h-4 w-4 shrink-0 ${isHighRisk ? 'owl-text-danger' : 'owl-text-warning'}`} />
          ) : isDelete ? (
            <Trash2 className="h-4 w-4 shrink-0 owl-text-danger" />
          ) : isDiffTool ? (
            <FileDiff className={`h-4 w-4 shrink-0 ${isHighRisk ? 'owl-text-danger' : 'owl-text-warning'}`} />
          ) : (
            <ShieldAlert className="h-4 w-4 shrink-0 owl-text-warning" />
          )}

          <Badge variant={isHighRisk ? 'destructive' : isReadOnly ? 'default' : 'warning'}>
            {riskLabel}
          </Badge>

          <span className="font-mono text-sm font-medium text-ink">{approval.tool_name}</span>

          {approval.source_type === 'subagent' && (
            <Badge variant="secondary">
              <Bot className="h-3 w-3" />
              {t('approval.fromSubagent')}
            </Badge>
          )}
          {approval.source_type === 'plugin' && (
            <Badge variant="default">
              <Puzzle className="h-3 w-3" />
              {approval.source_id}
            </Badge>
          )}
          {acpSummary?.runtime_id && (
            <Badge variant="warning">{acpSummary.runtime_id}</Badge>
          )}
        </div>

        <div className="flex items-center gap-1.5 text-xs text-ink-muted">
          <Clock className="h-3.5 w-3.5" />
          <span>{formatTime(approval.created_at)}</span>
        </div>
      </div>

      {/* Structured Payload Preview */}
      <div className={compact ? 'p-3.5 space-y-3' : 'p-4 space-y-3.5'}>
        {acpSummary?.readonly_violation && (
          <div className="rounded-lg border owl-tag-danger p-3 flex items-start gap-2.5">
            <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" />
            <div className="space-y-1 text-xs min-w-0">
              <p className="font-medium owl-text-danger">{t('runtimes.readonlyGuardTitle')}</p>
              {acpSummary.readonly_path && (
                <p className="font-mono text-xs text-ink break-all">{acpSummary.readonly_path}</p>
              )}
            </div>
          </div>
        )}
        {isShell && shellSummary && (
          <div className="space-y-2">
            <div className="owl-code-surface rounded-lg border border-zinc-800/90 bg-[#14161a] p-3 font-mono text-xs text-[#e6e8ec] overflow-x-auto select-text cursor-text">
              <span className="select-none text-emerald-400 mr-2">$</span>
              <span className="whitespace-pre-wrap break-all">{shellSummary.command}</span>
            </div>
            <div className="flex flex-wrap items-center gap-3 text-xs text-ink-muted font-mono">
              {shellSummary.cwd && (
                <span>
                  {t('approval.workingDir')}: {shellSummary.cwd}
                </span>
              )}
              {shellSummary.timeout_sec ? (
                <span>
                  {t('approval.timeout')}: {shellSummary.timeout_sec}s
                </span>
              ) : null}
            </div>
          </div>
        )}

        {isDiffTool && diffSummary && (
          <div className="space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
              <span className="font-mono text-ink truncate" title={diffSummary.path}>
                {diffSummary.path}
              </span>
              <div className="flex items-center gap-2 font-mono text-xs">
                <span className="text-emerald-400">+{diffSummary.added_lines ?? 0}</span>
                <span className="text-rose-400">-{diffSummary.removed_lines ?? 0}</span>
              </div>
            </div>
            <DiffViewer diff={diffSummary.diff ?? ''} />
          </div>
        )}

        {isDelete && deleteSummary && (
          <div className="rounded-lg border owl-tag-danger p-3 flex items-start gap-2.5">
            <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" />
            <div className="space-y-1 text-xs min-w-0">
              <p className="font-medium text-rose-300">{t('approval.targetPath')}</p>
              <p className="font-mono text-xs text-ink break-all">{deleteSummary.path}</p>
            </div>
          </div>
        )}

        {!shellSummary && !diffSummary && !deleteSummary && (
          <pre className="owl-code-surface overflow-x-auto rounded-lg border border-zinc-800/90 bg-[#14161a] p-3 font-mono text-xs text-zinc-200 max-h-52 select-text cursor-text">
            {stringifyPretty(approval.summary || approval.args)}
          </pre>
        )}

        {/* Action Controls or Resolution Summary */}
        {isPending && onResolve ? (
          <div className="space-y-3 pt-1">
            {showRejectInput && (
              <div className="flex items-center gap-2">
                <Input
                  value={rejectReason}
                  onChange={(e) => setRejectReason(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.nativeEvent.isComposing || e.keyCode === 229) return;
                    if (e.key === 'Enter') void handleReject();
                  }}
                  placeholder={t('approval.rejectReasonPlaceholder')}
                  autoFocus
                />
                <Button
                  type="button"
                  variant="destructive"
                  size="sm"
                  disabled={submitting}
                  onClick={() => void handleReject()}
                >
                  {t('common.confirm')}
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  onClick={() => setShowRejectInput(false)}
                >
                  {t('common.cancel')}
                </Button>
              </div>
            )}

            <div className="flex flex-wrap items-center justify-between gap-3">
              {!isHighRisk ? (
                <label className="inline-flex items-center gap-2 text-xs text-ink-secondary cursor-pointer select-none">
                  <Switch checked={allowSession} onCheckedChange={setAllowSession} />
                  <span>{t('approval.allowSession')}</span>
                </label>
              ) : (
                <span className="text-xs owl-text-danger">{t('approval.riskHighRisk')}</span>
              )}

              <div className="flex items-center gap-2 ml-auto">
                <Button
                  type="button"
                  variant="secondary"
                  size="sm"
                  disabled={submitting}
                  onClick={() => setShowRejectInput((v) => !v)}
                  className="owl-text-danger hover:opacity-85"
                >
                  <X className="h-3.5 w-3.5" />
                  {t('approval.reject')}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  disabled={submitting}
                  onClick={() => void handleApprove()}
                  className="owl-btn-approve"
                >
                  <Check className="h-3.5 w-3.5" />
                  {t('approval.approve')}
                </Button>
              </div>
            </div>
          </div>
        ) : (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-hairline bg-canvas/60 px-3 py-2 text-xs">
            <div className="flex items-center gap-2">
              <span
                className={`font-medium ${
                  approval.status === 'approved'
                    ? 'owl-text-success'
                    : approval.status === 'rejected'
                    ? 'owl-text-danger'
                    : 'text-ink-muted'
                }`}
              >
                {approval.status === 'approved'
                  ? `✓ ${t('approval.approve')}`
                  : approval.status === 'rejected'
                  ? `✕ ${t('approval.reject')}`
                  : approval.status}
              </span>
              {approval.reject_reason && (
                <span className="text-ink-secondary">{approval.reject_reason}</span>
              )}
            </div>
            <div className="flex items-center gap-2 text-ink-muted">
              {approval.operator_channel && (
                <span>{formatChannelLabel(approval.operator_channel)}</span>
              )}
              {approval.resolved_at && <span>{formatTime(approval.resolved_at)}</span>}
            </div>
          </div>
        )}
      </div>
    </div>
  );
};
