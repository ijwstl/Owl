import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Bot,
  CalendarClock,
  CheckCircle2,
  Clock,
  ExternalLink,
  FolderOpen,
  History,
  Loader2,
  MessageSquare,
  Pencil,
  Play,
  Plus,
  RefreshCw,
  Shield,
  ShieldAlert,
  ShieldCheck,
  Trash2,
  User,
  XCircle,
} from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type {
  CreateScheduledTaskInput,
  ScheduleApprovalPolicy,
  ScheduledTask,
  ScheduledTaskRun,
  ScheduleKind,
  ScheduleSessionPolicy,
  SessionMode,
} from '../types/owl';
import { Button } from '../components/ui/button';
import { Input } from '../components/ui/input';
import { Badge } from '../components/ui/badge';
import { Switch } from '../components/ui/switch';
import { SimpleSelect } from '../components/ui/select';
import { DateTimePicker } from '../components/ui/date-picker';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '../components/ui/dialog';

function formatDateTime(ts: number): string {
  if (!ts) return '—';
  const d = new Date(ts);
  if (Number.isNaN(d.getTime())) return '—';
  return d.toLocaleString(undefined, {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
}

function toDatetimeLocalValue(ts: number): string {
  const d = ts ? new Date(ts) : new Date(Date.now() + 3600_000);
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(
    d.getHours()
  )}:${pad(d.getMinutes())}`;
}

export const SchedulesView: React.FC = () => {
  const { t } = useTranslation();
  const workspaces = useOwlStore((s) => s.workspaces);
  const scheduleRevision = useOwlStore((s) => s.scheduleRevision);
  const selectSession = useOwlStore((s) => s.selectSession);
  const pushToast = useOwlStore((s) => s.pushToast);
  const openModal = useOwlStore((s) => s.openModal);

  const [tasks, setTasks] = useState<ScheduledTask[]>([]);
  const [loading, setLoading] = useState(false);
  const [selectedTaskId, setSelectedTaskId] = useState<string | null>(null);
  const [runs, setRuns] = useState<ScheduledTaskRun[]>([]);
  const [loadingRuns, setLoadingRuns] = useState(false);
  const [busyTaskId, setBusyTaskId] = useState<string | null>(null);

  // Create / Edit Dialog
  const [dialogOpen, setDialogOpen] = useState(false);
  const [editingTaskId, setEditingTaskId] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [draftName, setDraftName] = useState('');
  const [draftDesc, setDraftDesc] = useState('');
  const [draftKind, setDraftKind] = useState<ScheduleKind>('cron');
  const [draftCron, setDraftCron] = useState('0 9 * * *');
  const [draftIntervalMin, setDraftIntervalMin] = useState('30');
  const [draftRunAtLocal, setDraftRunAtLocal] = useState(() => toDatetimeLocalValue(0));
  const [draftTargetMode, setDraftTargetMode] = useState<SessionMode>('chat');
  const [draftWorkspaceId, setDraftWorkspaceId] = useState('');
  const [draftPolicy, setDraftPolicy] = useState<ScheduleSessionPolicy>('dedicated');
  const [draftApprovalPolicy, setDraftApprovalPolicy] =
    useState<ScheduleApprovalPolicy>('allow_all');
  const [draftPrompt, setDraftPrompt] = useState('');

  const wsNameById = useMemo(() => {
    const map = new Map<string, string>();
    for (const w of workspaces) map.set(w.id, w.name);
    return map;
  }, [workspaces]);

  const loadTasks = useCallback(async () => {
    setLoading(true);
    try {
      const list = await owlApi.listSchedules();
      setTasks(list);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.unknownError'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setLoading(false);
    }
  }, [pushToast, t]);

  const loadRuns = useCallback(async (taskId: string) => {
    setLoadingRuns(true);
    try {
      const list = await owlApi.listScheduleRuns(taskId, 30);
      setRuns(list);
    } catch {
      setRuns([]);
    } finally {
      setLoadingRuns(false);
    }
  }, []);

  useEffect(() => {
    void loadTasks();
  }, [loadTasks, scheduleRevision]);

  useEffect(() => {
    if (selectedTaskId) {
      void loadRuns(selectedTaskId);
    } else {
      setRuns([]);
    }
  }, [selectedTaskId, scheduleRevision, loadRuns]);

  const selectedTask = useMemo(
    () => tasks.find((item) => item.id === selectedTaskId) ?? null,
    [tasks, selectedTaskId]
  );

  const openCreateDialog = () => {
    setEditingTaskId(null);
    setDraftName('');
    setDraftDesc('');
    setDraftKind('cron');
    setDraftCron('0 9 * * *');
    setDraftIntervalMin('30');
    setDraftRunAtLocal(toDatetimeLocalValue(Date.now() + 3600_000));
    setDraftTargetMode('chat');
    setDraftWorkspaceId(workspaces[0]?.id ?? '');
    setDraftPolicy('dedicated');
    setDraftApprovalPolicy('allow_all');
    setDraftPrompt('');
    setDialogOpen(true);
  };

  const openEditDialog = (task: ScheduledTask) => {
    setEditingTaskId(task.id);
    setDraftName(task.name);
    setDraftDesc(task.description ?? '');
    setDraftKind(task.kind);
    setDraftCron(task.cron_expr || '0 9 * * *');
    setDraftIntervalMin(String(Math.max(1, Math.round((task.interval_sec || 1800) / 60))));
    setDraftRunAtLocal(toDatetimeLocalValue(task.run_at || Date.now() + 3600_000));
    setDraftTargetMode(task.target_mode || 'chat');
    setDraftWorkspaceId(task.workspace_id || workspaces[0]?.id || '');
    setDraftPolicy(task.session_policy || 'dedicated');
    setDraftApprovalPolicy(task.approval_policy || 'allow_all');
    setDraftPrompt(task.prompt);
    setDialogOpen(true);
  };

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!draftName.trim() || !draftPrompt.trim()) return;
    setSaving(true);
    try {
      const intervalSec = Math.max(60, Math.round((parseFloat(draftIntervalMin) || 30) * 60));
      const runAtMs = draftRunAtLocal ? new Date(draftRunAtLocal).getTime() : 0;

      const payload: CreateScheduledTaskInput = {
        name: draftName.trim(),
        description: draftDesc.trim(),
        kind: draftKind,
        cron_expr: draftKind === 'cron' ? draftCron.trim() : undefined,
        interval_sec: draftKind === 'interval' ? intervalSec : undefined,
        run_at: draftKind === 'once' ? runAtMs : undefined,
        prompt: draftPrompt.trim(),
        target_mode: draftTargetMode,
        workspace_id: draftTargetMode === 'task' ? draftWorkspaceId : '',
        session_policy: draftPolicy,
        approval_policy: draftApprovalPolicy,
        enabled: true,
      };

      if (editingTaskId) {
        await owlApi.updateSchedule(editingTaskId, payload);
      } else {
        const created = await owlApi.createSchedule(payload);
        setSelectedTaskId(created.id);
      }
      setDialogOpen(false);
      await loadTasks();
      pushToast({ level: 'success', title: t('schedules.savedToast') });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setSaving(false);
    }
  };

  const handleToggleEnabled = async (task: ScheduledTask, enabled: boolean) => {
    setBusyTaskId(task.id);
    try {
      const updated = await owlApi.setScheduleEnabled(task.id, enabled);
      setTasks((prev) => prev.map((it) => (it.id === task.id ? updated : it)));
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setBusyTaskId(null);
    }
  };

  const handleRunNow = async (task: ScheduledTask) => {
    setBusyTaskId(task.id);
    try {
      await owlApi.runScheduleNow(task.id);
      setSelectedTaskId(task.id);
      pushToast({ level: 'info', title: t('schedules.runningNow'), description: task.name });
      await loadTasks();
      await loadRuns(task.id);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setBusyTaskId(null);
    }
  };

  const confirmDelete = (task: ScheduledTask) => {
    openModal({
      title: t('schedules.deleteConfirmTitle'),
      body: t('schedules.deleteConfirmBody', { name: task.name }),
      confirmLabel: t('common.delete'),
      cancelLabel: t('common.cancel'),
      danger: true,
      onConfirm: () => {
        void owlApi
          .deleteSchedule(task.id)
          .then(async () => {
            if (selectedTaskId === task.id) setSelectedTaskId(null);
            await loadTasks();
            pushToast({ level: 'success', title: t('schedules.deletedToast') });
          })
          .catch((err) => {
            pushToast({
              level: 'error',
              title: t('toasts.configFailed'),
              description: err instanceof Error ? err.message : String(err),
            });
          });
      },
    });
  };

  const describeSchedule = (task: ScheduledTask): string => {
    if (task.kind === 'cron') return task.cron_expr || '—';
    if (task.kind === 'interval') {
      const mins = Math.round((task.interval_sec || 0) / 60);
      return mins >= 60 && mins % 60 === 0 ? `every ${mins / 60}h` : `every ${mins}m`;
    }
    return formatDateTime(task.run_at || 0);
  };

  return (
    <div className="flex flex-1 min-w-0 flex-col bg-canvas overflow-hidden">
      {/* Header */}
      <header className="shrink-0 border-b border-hairline bg-panel/50 px-6 py-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-3">
            <div className="flex h-9 w-9 items-center justify-center rounded-xl border border-hairline bg-elevated text-ink">
              <CalendarClock className="h-4.5 w-4.5" />
            </div>
            <div>
              <h1 className="text-base font-semibold text-ink">{t('schedules.title')}</h1>
              <p className="text-xs text-ink-muted">{t('schedules.subtitle')}</p>
            </div>
          </div>

          <div className="flex items-center gap-2">
            <Button variant="secondary" size="sm" onClick={() => void loadTasks()}>
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
              <span>{t('common.refresh')}</span>
            </Button>
            <Button size="sm" onClick={openCreateDialog}>
              <Plus className="h-3.5 w-3.5" />
              <span>{t('schedules.newTask')}</span>
            </Button>
          </div>
        </div>
      </header>

      {/* Main Split View: Task Cards + Run History */}
      <div className="flex flex-1 min-h-0 overflow-hidden">
        <div className="flex-1 overflow-y-auto p-6">
          <div className="mx-auto max-w-4xl space-y-3">
            {loading && tasks.length === 0 ? (
              <div className="flex items-center gap-2 py-12 justify-center text-sm text-ink-muted">
                <Loader2 className="h-4 w-4 animate-spin" />
                <span>{t('common.loading')}</span>
              </div>
            ) : tasks.length === 0 ? (
              <div className="rounded-2xl border border-dashed border-hairline px-6 py-16 text-center space-y-3">
                <CalendarClock className="h-9 w-9 mx-auto text-ink-muted opacity-70" />
                <p className="text-sm font-medium text-ink">{t('schedules.emptyTitle')}</p>
                <p className="text-xs text-ink-muted max-w-md mx-auto leading-relaxed">
                  {t('schedules.emptyDesc')}
                </p>
                <div className="pt-2">
                  <Button size="sm" onClick={openCreateDialog}>
                    <Plus className="h-3.5 w-3.5" />
                    <span>{t('schedules.newTask')}</span>
                  </Button>
                </div>
              </div>
            ) : (
              tasks.map((task) => {
                const selected = task.id === selectedTaskId;
                const busy = busyTaskId === task.id;
                const wsName = task.workspace_id ? wsNameById.get(task.workspace_id) : null;
                return (
                  <div
                    key={task.id}
                    onClick={() => setSelectedTaskId(task.id)}
                    className={`rounded-xl border p-4 cursor-pointer transition-colors space-y-2.5 ${
                      selected
                        ? 'border-hairline-strong bg-active/40'
                        : 'border-hairline bg-elevated hover:border-hairline-strong'
                    }`}
                  >
                    <div className="flex flex-wrap items-start justify-between gap-3">
                      <div className="min-w-0 flex-1 space-y-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <span
                            className={`h-2 w-2 rounded-full shrink-0 ${
                              task.last_status === 'running'
                                ? 'owl-dot-running'
                                : task.last_status === 'failed'
                                ? 'bg-rose-500'
                                : task.enabled
                                ? 'bg-emerald-500'
                                : 'bg-zinc-500'
                            }`}
                          />
                          <span className="text-sm font-semibold text-ink">{task.name}</span>
                          <Badge variant="secondary" className="font-mono text-[10px]">
                            {describeSchedule(task)}
                          </Badge>
                          <Badge variant="secondary" className="text-[10px]">
                            {task.created_by === 'agent' ? (
                              <>
                                <Bot className="h-3 w-3" />
                                <span>{t('schedules.createdByAgent')}</span>
                              </>
                            ) : (
                              <>
                                <User className="h-3 w-3" />
                                <span>{t('schedules.createdByUser')}</span>
                              </>
                            )}
                          </Badge>
                          <Badge variant="secondary" className="text-[10px]">
                            {task.target_mode === 'task' && wsName ? (
                              <>
                                <FolderOpen className="h-3 w-3" />
                                <span>{wsName}</span>
                              </>
                            ) : (
                              <>
                                <MessageSquare className="h-3 w-3" />
                                <span>{t('chat.modeChat')}</span>
                              </>
                            )}
                          </Badge>
                          <Badge
                            variant={
                              task.approval_policy === 'smart_deny'
                                ? 'info'
                                : task.approval_policy === 'ask'
                                ? 'warning'
                                : 'success'
                            }
                            className="text-[10px]"
                          >
                            {task.approval_policy === 'smart_deny' ? (
                              <>
                                <Shield className="h-3 w-3" />
                                <span>{t('schedules.approvalSmartDenyShort')}</span>
                              </>
                            ) : task.approval_policy === 'ask' ? (
                              <>
                                <ShieldAlert className="h-3 w-3" />
                                <span>{t('schedules.approvalAskShort')}</span>
                              </>
                            ) : (
                              <>
                                <ShieldCheck className="h-3 w-3" />
                                <span>{t('schedules.approvalAllowAllShort')}</span>
                              </>
                            )}
                          </Badge>
                        </div>

                        {task.description && (
                          <p className="text-xs text-ink-secondary">{task.description}</p>
                        )}
                        <p className="text-xs text-ink-muted line-clamp-2 font-mono bg-panel/60 rounded-lg px-2.5 py-1.5 border border-hairline">
                          {task.prompt}
                        </p>
                      </div>

                      <div
                        className="flex items-center gap-1.5 shrink-0"
                        onClick={(e) => e.stopPropagation()}
                      >
                        <Switch
                          disabled={busy}
                          checked={task.enabled}
                          onCheckedChange={(checked) => void handleToggleEnabled(task, checked)}
                        />
                        <Button
                          variant="secondary"
                          size="sm"
                          disabled={busy}
                          onClick={() => void handleRunNow(task)}
                          title={t('schedules.runNow')}
                        >
                          <Play className="h-3.5 w-3.5" />
                          <span>{t('schedules.runNow')}</span>
                        </Button>
                        <Button
                          variant="ghost"
                          size="icon"
                          onClick={() => openEditDialog(task)}
                          title={t('common.edit')}
                        >
                          <Pencil className="h-3.5 w-3.5" />
                        </Button>
                        <Button
                          variant="ghost"
                          size="icon"
                          onClick={() => confirmDelete(task)}
                          title={t('common.delete')}
                          className="text-ink-muted hover:text-rose-400"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </Button>
                      </div>
                    </div>

                    <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[11px] text-ink-muted pt-1 border-t border-hairline/70">
                      <span className="inline-flex items-center gap-1">
                        <Clock className="h-3 w-3" />
                        {t('schedules.nextRun')}:{' '}
                        <span className="font-mono text-ink-secondary">
                          {task.enabled && task.next_run_at
                            ? formatDateTime(task.next_run_at)
                            : '—'}
                        </span>
                      </span>
                      <span>
                        {t('schedules.lastRun')}:{' '}
                        <span className="font-mono text-ink-secondary">
                          {task.last_run_at
                            ? formatDateTime(task.last_run_at)
                            : t('schedules.neverRun')}
                        </span>
                      </span>
                      <span>{t('schedules.runCount', { count: task.run_count })}</span>
                      {task.last_session_id && (
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation();
                            void selectSession(task.last_session_id!);
                          }}
                          className="ml-auto inline-flex items-center gap-1 text-ink-secondary hover:text-ink underline underline-offset-2"
                        >
                          <span>{t('schedules.openSession')}</span>
                          <ExternalLink className="h-3 w-3" />
                        </button>
                      )}
                    </div>
                  </div>
                );
              })
            )}
          </div>
        </div>

        {/* Right Run History Drawer */}
        {selectedTask && (
          <aside className="w-[360px] shrink-0 border-l border-hairline bg-panel/35 flex flex-col">
            <div className="flex items-center justify-between border-b border-hairline px-4 py-3">
              <div className="flex items-center gap-2 min-w-0">
                <History className="h-4 w-4 text-ink-muted shrink-0" />
                <span className="text-xs font-semibold text-ink truncate">
                  {t('schedules.viewHistory')} · {selectedTask.name}
                </span>
              </div>
              <Button
                variant="ghost"
                size="icon"
                className="h-7 w-7"
                onClick={() => void loadRuns(selectedTask.id)}
              >
                <RefreshCw className={`h-3.5 w-3.5 ${loadingRuns ? 'animate-spin' : ''}`} />
              </Button>
            </div>

            <div className="flex-1 overflow-y-auto p-3.5 space-y-2.5">
              {loadingRuns && runs.length === 0 ? (
                <div className="flex items-center gap-2 py-8 justify-center text-xs text-ink-muted">
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  <span>{t('common.loading')}</span>
                </div>
              ) : runs.length === 0 ? (
                <p className="text-xs text-ink-muted text-center py-8">{t('schedules.noRuns')}</p>
              ) : (
                runs.map((run) => (
                  <div
                    key={run.id}
                    className="rounded-xl border border-hairline bg-elevated p-3 space-y-1.5 text-xs"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex items-center gap-1.5">
                        {run.status === 'completed' ? (
                          <CheckCircle2 className="h-3.5 w-3.5 text-emerald-500" />
                        ) : run.status === 'failed' ? (
                          <XCircle className="h-3.5 w-3.5 text-rose-500" />
                        ) : (
                          <Loader2 className="h-3.5 w-3.5 animate-spin text-ink-secondary" />
                        )}
                        <span className="font-medium text-ink">
                          {run.status === 'completed'
                            ? t('schedules.statusCompleted')
                            : run.status === 'failed'
                            ? t('schedules.statusFailed')
                            : t('schedules.statusRunning')}
                        </span>
                        <Badge variant="secondary" className="text-[10px]">
                          {run.trigger_type === 'manual'
                            ? t('schedules.triggerManual')
                            : t('schedules.triggerSchedule')}
                        </Badge>
                      </div>
                      <span className="font-mono text-[11px] text-ink-muted">
                        {formatDateTime(run.started_at)}
                      </span>
                    </div>

                    {run.error && (
                      <p className="text-rose-400 break-words leading-relaxed">{run.error}</p>
                    )}
                    {run.summary && (
                      <p className="text-ink-secondary line-clamp-3 leading-relaxed">
                        {run.summary}
                      </p>
                    )}
                    {run.session_id && (
                      <button
                        type="button"
                        onClick={() => void selectSession(run.session_id!)}
                        className="inline-flex items-center gap-1 text-[11px] text-ink-secondary hover:text-ink underline underline-offset-2 pt-0.5"
                      >
                        <span>{t('schedules.openSession')}</span>
                        <ExternalLink className="h-3 w-3" />
                      </button>
                    )}
                  </div>
                ))
              )}
            </div>
          </aside>
        )}
      </div>

      {/* Create / Edit Schedule Dialog */}
      <Dialog open={dialogOpen} onOpenChange={setDialogOpen}>
        <DialogContent className="max-w-xl">
          <form onSubmit={handleSave} className="space-y-4">
            <DialogHeader>
              <DialogTitle>
                {editingTaskId ? t('schedules.editTask') : t('schedules.newTask')}
              </DialogTitle>
              <DialogDescription>{t('schedules.subtitle')}</DialogDescription>
            </DialogHeader>

            <div className="space-y-3.5 max-h-[65vh] overflow-y-auto pr-1">
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <div className="space-y-1">
                  <label className="text-xs font-medium text-ink-secondary">
                    {t('schedules.fieldName')}
                  </label>
                  <Input
                    required
                    value={draftName}
                    onChange={(e) => setDraftName(e.target.value)}
                    placeholder={t('schedules.fieldNamePlaceholder')}
                  />
                </div>
                <div className="space-y-1">
                  <label className="text-xs font-medium text-ink-secondary">
                    {t('schedules.fieldKind')}
                  </label>
                  <SimpleSelect
                    value={draftKind}
                    onValueChange={(v) => setDraftKind(v as ScheduleKind)}
                    options={[
                      { value: 'cron', label: t('schedules.kindCron') },
                      { value: 'interval', label: t('schedules.kindInterval') },
                      { value: 'once', label: t('schedules.kindOnce') },
                    ]}
                  />
                </div>
              </div>

              {draftKind === 'cron' && (
                <div className="space-y-2">
                  <label className="text-xs font-medium text-ink-secondary">
                    {t('schedules.fieldCron')}
                  </label>
                  <Input
                    required
                    value={draftCron}
                    onChange={(e) => setDraftCron(e.target.value)}
                    placeholder="0 9 * * 1-5"
                    className="font-mono"
                  />
                  <div className="flex flex-wrap gap-1.5">
                    {[
                      { label: t('schedules.presetHourly'), expr: '0 * * * *' },
                      { label: t('schedules.presetDaily9'), expr: '0 9 * * *' },
                      { label: t('schedules.presetWeekday9'), expr: '0 9 * * 1-5' },
                      { label: t('schedules.presetWeeklyMon'), expr: '0 9 * * 1' },
                      { label: t('schedules.presetEvery30m'), expr: '*/30 * * * *' },
                    ].map((preset) => (
                      <button
                        key={preset.expr}
                        type="button"
                        onClick={() => setDraftCron(preset.expr)}
                        className="rounded-md border border-hairline bg-panel px-2 py-0.5 text-[11px] text-ink-secondary hover:bg-hover hover:text-ink transition-colors"
                      >
                        {preset.label}
                      </button>
                    ))}
                  </div>
                  <p className="text-[11px] text-ink-muted">{t('schedules.fieldCronHint')}</p>
                </div>
              )}

              {draftKind === 'interval' && (
                <div className="space-y-1">
                  <label className="text-xs font-medium text-ink-secondary">
                    {t('schedules.fieldIntervalMin')}
                  </label>
                  <Input
                    type="number"
                    min={1}
                    required
                    value={draftIntervalMin}
                    onChange={(e) => setDraftIntervalMin(e.target.value)}
                    className="font-mono"
                  />
                </div>
              )}

              {draftKind === 'once' && (
                <div className="space-y-1">
                  <label className="text-xs font-medium text-ink-secondary">
                    {t('schedules.fieldRunAt')}
                  </label>
                  <DateTimePicker
                    value={draftRunAtLocal}
                    onChange={setDraftRunAtLocal}
                  />
                </div>
              )}

              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <div className="space-y-1">
                  <label className="text-xs font-medium text-ink-secondary">
                    {t('schedules.fieldTargetMode')}
                  </label>
                  <SimpleSelect
                    value={draftTargetMode}
                    onValueChange={(v) => setDraftTargetMode(v as SessionMode)}
                    options={[
                      { value: 'chat', label: t('chat.modeChat') },
                      { value: 'task', label: t('chat.modeTask') },
                    ]}
                  />
                </div>

                {draftTargetMode === 'task' ? (
                  <div className="space-y-1">
                    <label className="text-xs font-medium text-ink-secondary">
                      {t('schedules.fieldWorkspace')}
                    </label>
                    <SimpleSelect
                      value={draftWorkspaceId}
                      onValueChange={setDraftWorkspaceId}
                      options={
                        workspaces.length === 0
                          ? [{ value: '', label: t('common.none') }]
                          : workspaces.map((w) => ({ value: w.id, label: w.name }))
                      }
                    />
                  </div>
                ) : (
                  <div className="space-y-1">
                    <label className="text-xs font-medium text-ink-secondary">
                      {t('schedules.fieldSessionPolicy')}
                    </label>
                    <SimpleSelect
                      value={draftPolicy}
                      onValueChange={(v) => setDraftPolicy(v as ScheduleSessionPolicy)}
                      options={[
                        { value: 'dedicated', label: t('schedules.policyDedicated') },
                        { value: 'new_session', label: t('schedules.policyNewSession') },
                      ]}
                    />
                  </div>
                )}
              </div>

              {draftTargetMode === 'task' && (
                <div className="space-y-1">
                  <label className="text-xs font-medium text-ink-secondary">
                    {t('schedules.fieldSessionPolicy')}
                  </label>
                  <SimpleSelect
                    value={draftPolicy}
                    onValueChange={(v) => setDraftPolicy(v as ScheduleSessionPolicy)}
                    options={[
                      { value: 'dedicated', label: t('schedules.policyDedicated') },
                      { value: 'new_session', label: t('schedules.policyNewSession') },
                    ]}
                  />
                </div>
              )}

              <div className="space-y-1">
                <label className="text-xs font-medium text-ink-secondary">
                  {t('schedules.fieldApprovalPolicy')}
                </label>
                <SimpleSelect
                  value={draftApprovalPolicy}
                  onValueChange={(v) => setDraftApprovalPolicy(v as ScheduleApprovalPolicy)}
                  options={[
                    { value: 'allow_all', label: t('schedules.approvalAllowAll') },
                    { value: 'smart_deny', label: t('schedules.approvalSmartDeny') },
                    { value: 'ask', label: t('schedules.approvalAsk') },
                  ]}
                />
                <p className="text-[11px] text-ink-muted leading-relaxed">
                  {draftApprovalPolicy === 'allow_all'
                    ? t('schedules.approvalAllowAllHint')
                    : draftApprovalPolicy === 'smart_deny'
                    ? t('schedules.approvalSmartDenyHint')
                    : t('schedules.approvalAskHint')}
                </p>
              </div>

              <div className="space-y-1">
                <label className="text-xs font-medium text-ink-secondary">
                  {t('schedules.fieldDesc')}
                </label>
                <Input
                  value={draftDesc}
                  onChange={(e) => setDraftDesc(e.target.value)}
                  placeholder={t('schedules.fieldDescPlaceholder')}
                />
              </div>

              <div className="space-y-1">
                <label className="text-xs font-medium text-ink-secondary">
                  {t('schedules.fieldPrompt')}
                </label>
                <textarea
                  required
                  rows={4}
                  value={draftPrompt}
                  onChange={(e) => setDraftPrompt(e.target.value)}
                  placeholder={t('schedules.fieldPromptPlaceholder')}
                  className="owl-input resize-y font-mono text-xs leading-relaxed"
                />
              </div>
            </div>

            <DialogFooter>
              <Button type="button" variant="secondary" onClick={() => setDialogOpen(false)}>
                {t('common.cancel')}
              </Button>
              <Button
                type="submit"
                disabled={saving || (draftTargetMode === 'task' && !draftWorkspaceId)}
              >
                {saving ? t('common.saving') : t('common.save')}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </div>
  );
};
