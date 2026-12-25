import React, { useCallback, useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Activity,
  CheckCircle2,
  Edit3,
  FolderTree,
  GitFork,
  History,
  Loader2,
  Plug,
  Plus,
  RefreshCw,
  ShieldCheck,
  Trash2,
  X,
  XCircle,
} from 'lucide-react';
import { owlApi } from '../../api/client';
import { useOwlStore } from '../../store/useOwlStore';
import type { AgentRuntimeView, RuntimeProbeResult } from '../../types/owl';
import { RuntimeBrandIcon } from '../../components/RuntimeBrandIcon';
import { Badge } from '../../components/ui/badge';
import { Button } from '../../components/ui/button';
import { Input } from '../../components/ui/input';
import { Switch } from '../../components/ui/switch';

interface RuntimeDraftForm {
  id?: string;
  name: string;
  command: string;
  argsText: string;
  envText: string;
  addDirFlag: string;
  enabled: boolean;
  isNew: boolean;
}

function parseArgsLine(raw: string): string[] {
  return raw
    .trim()
    .split(/\s+/)
    .map((s) => s.trim())
    .filter(Boolean);
}

function parseEnvLines(raw: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const line of raw.split('\n')) {
    const trimmed = line.trim();
    if (!trimmed || trimmed.startsWith('#')) continue;
    const eq = trimmed.indexOf('=');
    if (eq <= 0) continue;
    const key = trimmed.slice(0, eq).trim();
    const val = trimmed.slice(eq + 1).trim();
    if (key) out[key] = val;
  }
  return out;
}

function formatEnvLines(env?: Record<string, string>): string {
  if (!env) return '';
  return Object.entries(env)
    .map(([k, v]) => `${k}=${v}`)
    .join('\n');
}

export const AgentRuntimesTab: React.FC = () => {
  const { t } = useTranslation();
  const agentRuntimes = useOwlStore((s) => s.agentRuntimes);
  const refreshRuntimes = useOwlStore((s) => s.refreshRuntimes);
  const pushToast = useOwlStore((s) => s.pushToast);

  const [loading, setLoading] = useState(false);
  const [probingId, setProbingId] = useState<string | null>(null);
  const [probeResults, setProbeResults] = useState<Record<string, RuntimeProbeResult>>({});
  const [saving, setSaving] = useState(false);
  const [form, setForm] = useState<RuntimeDraftForm | null>(null);

  const handleRefresh = useCallback(async () => {
    setLoading(true);
    try {
      await refreshRuntimes();
    } finally {
      setLoading(false);
    }
  }, [refreshRuntimes]);

  useEffect(() => {
    void handleRefresh();
  }, [handleRefresh]);

  const handleToggleEnabled = async (rt: AgentRuntimeView, nextEnabled: boolean) => {
    if (rt.kind === 'native') return;
    try {
      await owlApi.updateRuntime(rt.id, {
        ...rt,
        enabled: nextEnabled,
      });
      await refreshRuntimes();
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleProbe = async (rt: AgentRuntimeView) => {
    setProbingId(rt.id);
    try {
      const res = await owlApi.probeRuntime(rt.id);
      setProbeResults((prev) => ({ ...prev, [rt.id]: res }));
      if (res.available) {
        pushToast({
          level: 'success',
          title: t('runtimes.probeSuccessTitle', { name: rt.name }),
          description: res.capabilities.agent_name
            ? `${res.capabilities.agent_name}${res.capabilities.agent_version ? ` v${res.capabilities.agent_version}` : ''} (${res.latency_ms ?? 0}ms)`
            : `${res.latency_ms ?? 0}ms`,
        });
        await refreshRuntimes();
      } else {
        pushToast({
          level: 'warn',
          title: t('runtimes.probeFailedTitle', { name: rt.name }),
          description: res.error || t('runtimes.statusNotFound'),
        });
      }
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('runtimes.probeFailedTitle', { name: rt.name }),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setProbingId(null);
    }
  };

  const openCreateForm = () => {
    setForm({
      name: '',
      command: '',
      argsText: '',
      envText: '',
      addDirFlag: '',
      enabled: true,
      isNew: true,
    });
  };

  const openEditForm = (rt: AgentRuntimeView) => {
    setForm({
      id: rt.id,
      name: rt.name,
      command: rt.command ?? '',
      argsText: (rt.args ?? []).join(' '),
      envText: formatEnvLines(rt.env),
      addDirFlag: rt.add_dir_flag ?? '',
      enabled: rt.enabled,
      isNew: false,
    });
  };

  const handleSaveForm = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!form) return;
    if (!form.name.trim() || !form.command.trim()) {
      pushToast({
        level: 'warn',
        title: t('runtimes.validationRequired'),
      });
      return;
    }

    setSaving(true);
    try {
      const payload = {
        name: form.name.trim(),
        kind: 'acp' as const,
        command: form.command.trim(),
        args: parseArgsLine(form.argsText),
        env: parseEnvLines(form.envText),
        add_dir_flag: form.addDirFlag.trim(),
        enabled: form.enabled,
      };
      if (form.isNew) {
        await owlApi.createRuntime(payload);
      } else if (form.id) {
        await owlApi.updateRuntime(form.id, payload);
      }
      await refreshRuntimes();
      setForm(null);
      pushToast({
        level: 'success',
        title: t('runtimes.savedToast'),
      });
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

  const handleDelete = async (rt: AgentRuntimeView) => {
    if (rt.builtin) return;
    try {
      await owlApi.deleteRuntime(rt.id);
      await refreshRuntimes();
      pushToast({
        level: 'info',
        title: t('runtimes.deletedToast', { name: rt.name }),
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div>
          <h3 className="text-lg font-semibold text-ink">{t('runtimes.title')}</h3>
          <p className="mt-1 text-sm text-ink-muted">{t('runtimes.subtitle')}</p>
        </div>
        <div className="flex items-center gap-2">
          <Button
            variant="secondary"
            size="sm"
            onClick={() => void handleRefresh()}
            disabled={loading}
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            <span>{t('common.refresh')}</span>
          </Button>
          <Button size="sm" onClick={openCreateForm}>
            <Plus className="h-3.5 w-3.5" />
            <span>{t('runtimes.addCustom')}</span>
          </Button>
        </div>
      </div>

      {/* Add / Edit Custom ACP Form */}
      {form && (
        <form
          onSubmit={(e) => void handleSaveForm(e)}
          className="rounded-xl border border-amber-500/35 bg-panel p-5 space-y-4"
        >
          <div className="flex items-center justify-between">
            <h4 className="text-sm font-semibold text-ink">
              {form.isNew ? t('runtimes.addCustomTitle') : t('runtimes.editTitle')}
            </h4>
            <button
              type="button"
              onClick={() => setForm(null)}
              className="rounded-md p-1 text-ink-muted hover:bg-hover hover:text-ink"
            >
              <X className="h-4 w-4" />
            </button>
          </div>

          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            <div className="space-y-1.5">
              <label className="text-xs font-medium text-ink-secondary">
                {t('runtimes.fieldName')}
              </label>
              <Input
                value={form.name}
                onChange={(e) => setForm({ ...form, name: e.target.value })}
                placeholder="e.g. OpenCode ACP"
              />
            </div>

            <div className="space-y-1.5">
              <label className="text-xs font-medium text-ink-secondary">
                {t('runtimes.fieldCommand')}
              </label>
              <Input
                value={form.command}
                onChange={(e) => setForm({ ...form, command: e.target.value })}
                placeholder="e.g. claude-agent-acp / codex-acp / gemini"
                className="font-mono"
              />
            </div>

            <div className="space-y-1.5">
              <label className="text-xs font-medium text-ink-secondary">
                {t('runtimes.fieldArgs')}
              </label>
              <Input
                value={form.argsText}
                onChange={(e) => setForm({ ...form, argsText: e.target.value })}
                placeholder="e.g. --profile acp"
                className="font-mono"
              />
            </div>

            <div className="space-y-1.5">
              <label className="text-xs font-medium text-ink-secondary">
                {t('runtimes.fieldAddDirFlag')}
              </label>
              <Input
                value={form.addDirFlag}
                onChange={(e) => setForm({ ...form, addDirFlag: e.target.value })}
                placeholder="e.g. --add-dir"
                className="font-mono"
              />
            </div>
          </div>

          <div className="space-y-1.5">
            <label className="text-xs font-medium text-ink-secondary">
              {t('runtimes.fieldEnv')}
            </label>
            <textarea
              rows={3}
              value={form.envText}
              onChange={(e) => setForm({ ...form, envText: e.target.value })}
              placeholder="KEY=VALUE"
              className="w-full rounded-lg border border-hairline bg-canvas px-3 py-2 font-mono text-xs text-ink placeholder:text-ink-faint focus:outline-none focus:border-amber-500/60"
            />
            <p className="text-[11px] text-ink-muted">{t('runtimes.fieldEnvHint')}</p>
          </div>

          <div className="flex items-center justify-between pt-2 border-t border-hairline">
            <label className="flex items-center gap-2 text-xs text-ink-secondary">
              <Switch
                checked={form.enabled}
                onCheckedChange={(checked) => setForm({ ...form, enabled: checked })}
              />
              <span>{t('runtimes.fieldEnabled')}</span>
            </label>

            <div className="flex items-center gap-2">
              <Button type="button" variant="secondary" size="sm" onClick={() => setForm(null)}>
                {t('common.cancel')}
              </Button>
              <Button type="submit" size="sm" disabled={saving}>
                {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                <span>{t('common.save')}</span>
              </Button>
            </div>
          </div>
        </form>
      )}

      {/* Runtime Cards */}
      <div className="space-y-3">
        {agentRuntimes.map((rt) => {
          const isNative = rt.kind === 'native';
          const probe = probeResults[rt.id];
          const caps = probe?.capabilities ?? rt.capabilities;
          const isProbing = probingId === rt.id;

          return (
            <div
              key={rt.id}
              className="rounded-xl border border-hairline bg-panel p-4 transition-colors"
            >
              <div className="flex flex-wrap items-start justify-between gap-3">
                <div className="flex items-start gap-3 min-w-0 flex-1">
                  <div
                    className={`mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border ${
                      isNative
                        ? 'border-amber-500/35 bg-amber-500/10'
                        : 'border-hairline bg-elevated'
                    }`}
                  >
                    <RuntimeBrandIcon runtime={rt} className="h-5 w-5" />
                  </div>

                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-sm font-semibold text-ink">{rt.name}</span>
                      <Badge variant={isNative ? 'default' : 'secondary'}>
                        {isNative ? t('runtimes.kindNative') : 'ACP'}
                      </Badge>
                      {rt.builtin && (
                        <Badge variant="outline">{t('runtimes.builtinBadge')}</Badge>
                      )}
                      {rt.command_available ? (
                        <span className="inline-flex items-center gap-1 text-xs owl-text-success">
                          <CheckCircle2 className="h-3.5 w-3.5" />
                          <span>{t('runtimes.statusAvailable')}</span>
                        </span>
                      ) : (
                        <span className="inline-flex items-center gap-1 text-xs owl-text-warning">
                          <XCircle className="h-3.5 w-3.5" />
                          <span>{t('runtimes.statusNotFound')}</span>
                        </span>
                      )}
                    </div>

                    {isNative ? (
                      <p className="text-xs text-ink-muted">{t('runtimes.nativeDesc')}</p>
                    ) : (
                      <div className="space-y-1">
                        <div className="font-mono text-xs text-ink-secondary break-all">
                          {[rt.command, ...(rt.args ?? [])].filter(Boolean).join(' ')}
                        </div>
                        {rt.resolved_path && (
                          <div className="font-mono text-[11px] text-ink-faint truncate">
                            {rt.resolved_path}
                          </div>
                        )}
                      </div>
                    )}

                    {/* Negotiated Capability Pills */}
                    {caps && (
                      <div className="flex flex-wrap items-center gap-1.5 pt-1.5">
                        {caps.supports_multi_root && (
                          <span className="inline-flex items-center gap-1 rounded-md border border-emerald-500/25 bg-emerald-500/10 px-2 py-0.5 text-[11px] owl-text-success">
                            <FolderTree className="h-3 w-3" />
                            <span>{t('runtimes.capMultiRoot')}</span>
                          </span>
                        )}
                        {caps.supports_approval_bridge && (
                          <span className="inline-flex items-center gap-1 rounded-md border border-amber-500/25 bg-amber-500/10 px-2 py-0.5 text-[11px] owl-text-warning">
                            <ShieldCheck className="h-3 w-3" />
                            <span>{t('runtimes.capApprovalBridge')}</span>
                          </span>
                        )}
                        {caps.supports_mcp_servers && (
                          <span className="inline-flex items-center gap-1 rounded-md border border-hairline bg-elevated px-2 py-0.5 text-[11px] text-ink-secondary">
                            <Plug className="h-3 w-3" />
                            <span>{t('runtimes.capMCP')}</span>
                          </span>
                        )}
                        {caps.supports_load_session && (
                          <span className="inline-flex items-center gap-1 rounded-md border border-hairline bg-elevated px-2 py-0.5 text-[11px] text-ink-secondary">
                            <History className="h-3 w-3" />
                            <span>{t('runtimes.capSessionResume')}</span>
                          </span>
                        )}
                        {caps.supports_fork_session && (
                          <span className="inline-flex items-center gap-1 rounded-md border border-sky-500/25 bg-sky-500/10 px-2 py-0.5 text-[11px] text-sky-700 dark:text-sky-300">
                            <GitFork className="h-3 w-3" />
                            <span>{t('runtimes.capSessionFork')}</span>
                          </span>
                        )}
                      </div>
                    )}

                    {/* Last Probe Error */}
                    {probe && !probe.available && probe.error && (
                      <div className="mt-1.5 rounded-lg border border-rose-500/30 bg-rose-500/[0.06] px-2.5 py-1.5 font-mono text-[11px] owl-text-danger break-all">
                        {probe.error}
                      </div>
                    )}
                  </div>
                </div>

                {/* Actions */}
                <div className="flex items-center gap-2 shrink-0">
                  {!isNative && (
                    <>
                      <Button
                        variant="secondary"
                        size="sm"
                        onClick={() => void handleProbe(rt)}
                        disabled={isProbing}
                      >
                        {isProbing ? (
                          <Loader2 className="h-3.5 w-3.5 animate-spin" />
                        ) : (
                          <Activity className="h-3.5 w-3.5" />
                        )}
                        <span>{t('runtimes.probeBtn')}</span>
                      </Button>

                      <Button
                        variant="ghost"
                        size="sm"
                        onClick={() => openEditForm(rt)}
                        title={t('common.edit')}
                      >
                        <Edit3 className="h-3.5 w-3.5" />
                      </Button>

                      {!rt.builtin && (
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() => void handleDelete(rt)}
                          title={t('common.delete')}
                          className="owl-text-danger"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </Button>
                      )}

                      <Switch
                        checked={rt.enabled}
                        onCheckedChange={(checked) => void handleToggleEnabled(rt, checked)}
                      />
                    </>
                  )}
                </div>
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
};
