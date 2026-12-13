import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Activity,
  BarChart3,
  Cpu,
  FolderOpen,
  Layers,
  Loader2,
  MessageSquare,
  RefreshCw,
  Zap,
} from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type { UsageRange, UsageSummary } from '../types/owl';
import { formatLatencyMs, formatPercent, formatTokenCount } from '../utils/format';
import { Button } from '../components/ui/button';
import { Badge } from '../components/ui/badge';

export const AnalyticsView: React.FC = () => {
  const { t } = useTranslation();
  const activeAppView = useOwlStore((s) => s.activeAppView);
  const pushToast = useOwlStore((s) => s.pushToast);

  const [range, setRange] = useState<UsageRange>('7d');
  const [summary, setSummary] = useState<UsageSummary | null>(null);
  const [loading, setLoading] = useState(false);

  const loadUsage = useCallback(async () => {
    setLoading(true);
    try {
      const data = await owlApi.getUsageSummary(range);
      setSummary(data);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.unknownError'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setLoading(false);
    }
  }, [range, pushToast, t]);

  useEffect(() => {
    if (activeAppView === 'analytics') {
      void loadUsage();
    }
  }, [activeAppView, loadUsage]);

  const maxDailyTokens = useMemo(() => {
    if (!summary?.daily?.length) return 1;
    return Math.max(1, ...summary.daily.map((d) => d.total_tokens));
  }, [summary]);

  const rangeOptions: Array<{ id: UsageRange; label: string }> = [
    { id: 'today', label: t('analytics.rangeToday') },
    { id: '7d', label: t('analytics.range7d') },
    { id: '30d', label: t('analytics.range30d') },
    { id: 'all', label: t('analytics.rangeAll') },
  ];

  return (
    <div className="flex flex-1 min-w-0 flex-col bg-canvas overflow-hidden">
      {/* Header */}
      <header className="shrink-0 border-b border-hairline bg-panel/50 px-6 py-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-3">
            <div className="flex h-9 w-9 items-center justify-center rounded-xl border border-hairline bg-elevated text-ink">
              <BarChart3 className="h-4.5 w-4.5" />
            </div>
            <div>
              <h1 className="text-base font-semibold text-ink">{t('analytics.title')}</h1>
              <p className="text-xs text-ink-muted">{t('analytics.subtitle')}</p>
            </div>
          </div>

          <div className="flex items-center gap-2">
            <div className="inline-flex rounded-xl border border-hairline bg-rail p-1 text-xs">
              {rangeOptions.map((opt) => {
                const active = range === opt.id;
                return (
                  <button
                    key={opt.id}
                    type="button"
                    onClick={() => setRange(opt.id)}
                    className={`rounded-lg border px-3 py-1 font-medium transition-all ${
                      active
                        ? 'border-hairline-strong bg-elevated text-ink shadow-[0_1px_3px_rgba(0,0,0,0.12)]'
                        : 'border-transparent text-ink-secondary hover:text-ink hover:bg-hover/60'
                    }`}
                  >
                    {opt.label}
                  </button>
                );
              })}
            </div>

            <Button variant="secondary" size="sm" onClick={() => void loadUsage()}>
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
              <span>{t('common.refresh')}</span>
            </Button>
          </div>
        </div>
      </header>

      {/* Scrollable Analytics Dashboard */}
      <div className="flex-1 overflow-y-auto p-6">
        <div className="mx-auto max-w-5xl space-y-6">
          {loading && !summary ? (
            <div className="flex items-center justify-center gap-2 py-16 text-sm text-ink-muted">
              <Loader2 className="h-4 w-4 animate-spin" />
              <span>{t('common.loading')}</span>
            </div>
          ) : (
            <>
              {/* 4 KPI Summary Cards */}
              <div className="grid gap-3.5 sm:grid-cols-2 lg:grid-cols-4">
                <div className="rounded-xl border border-hairline bg-elevated p-4 space-y-2">
                  <div className="flex items-center justify-between text-xs text-ink-muted">
                    <span>{t('analytics.kpiTotalTokens')}</span>
                    <Cpu className="h-4 w-4" />
                  </div>
                  <div className="text-2xl font-semibold font-mono text-ink tabular-nums">
                    {formatTokenCount(summary?.total_tokens ?? 0)}
                  </div>
                  <p className="text-xs text-ink-muted font-mono">
                    {t('analytics.kpiInputOutput', {
                      in: formatTokenCount(summary?.total_prompt_tokens ?? 0),
                      out: formatTokenCount(summary?.total_output_tokens ?? 0),
                    })}
                  </p>
                </div>

                <div className="rounded-xl border border-hairline bg-elevated p-4 space-y-2">
                  <div className="flex items-center justify-between text-xs text-ink-muted">
                    <span>{t('analytics.kpiCacheHit')}</span>
                    <Layers className="h-4 w-4 text-emerald-500" />
                  </div>
                  <div className="text-2xl font-semibold font-mono text-emerald-500 dark:text-emerald-400 tabular-nums">
                    {formatPercent(summary?.cache_hit_rate ?? 0)}
                  </div>
                  <p className="text-xs text-ink-muted font-mono">
                    {t('analytics.kpiCachedTokens', {
                      n: formatTokenCount(summary?.total_cached_tokens ?? 0),
                    })}
                  </p>
                </div>

                <div className="rounded-xl border border-hairline bg-elevated p-4 space-y-2">
                  <div className="flex items-center justify-between text-xs text-ink-muted">
                    <span>{t('analytics.kpiSpeed')}</span>
                    <Zap className="h-4 w-4" />
                  </div>
                  <div className="text-2xl font-semibold font-mono text-ink tabular-nums">
                    {(summary?.avg_tokens_per_sec ?? 0).toFixed(1)}{' '}
                    <span className="text-xs font-normal text-ink-muted">tok/s</span>
                  </div>
                  <p className="text-xs text-ink-muted font-mono">
                    {t('analytics.kpiAvgTtft', {
                      ms: formatLatencyMs(summary?.avg_first_token_ms ?? 0),
                    })}
                  </p>
                </div>

                <div className="rounded-xl border border-hairline bg-elevated p-4 space-y-2">
                  <div className="flex items-center justify-between text-xs text-ink-muted">
                    <span>{t('analytics.kpiRequests')}</span>
                    <Activity className="h-4 w-4" />
                  </div>
                  <div className="text-2xl font-semibold font-mono text-ink tabular-nums">
                    {(summary?.total_requests ?? 0).toLocaleString()}
                  </div>
                  <p className="text-xs text-ink-muted">
                    {t('analytics.kpiSessions', {
                      active: summary?.active_sessions ?? 0,
                      total: summary?.total_sessions ?? 0,
                    })}
                  </p>
                </div>
              </div>

              {/* Daily Token Trend Bar Chart */}
              <section className="rounded-xl border border-hairline bg-elevated p-5 space-y-4">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <h2 className="text-sm font-semibold text-ink">
                    {t('analytics.dailyTrendTitle')}
                  </h2>
                  <div className="flex items-center gap-3 text-xs text-ink-muted">
                    <span className="inline-flex items-center gap-1.5">
                      <span className="h-2.5 w-2.5 rounded-sm bg-zinc-500/75" />
                      {t('analytics.legendPrompt')}
                    </span>
                    <span className="inline-flex items-center gap-1.5">
                      <span className="h-2.5 w-2.5 rounded-sm bg-emerald-500/80" />
                      {t('analytics.legendCached')}
                    </span>
                    <span className="inline-flex items-center gap-1.5">
                      <span className="h-2.5 w-2.5 rounded-sm bg-sky-500/85" />
                      {t('analytics.legendOutput')}
                    </span>
                  </div>
                </div>

                {!summary || summary.daily.length === 0 ? (
                  <p className="text-xs text-ink-muted py-10 text-center">
                    {t('analytics.noData')}
                  </p>
                ) : (
                  <div className="flex items-end gap-1.5 h-44 pt-4">
                    {summary.daily.map((day) => {
                      const nonCachedPrompt = Math.max(0, day.prompt_tokens - day.cached_tokens);
                      const totalPct = Math.max(
                        day.total_tokens > 0 ? 4 : 0,
                        Math.round((day.total_tokens / maxDailyTokens) * 100)
                      );
                      const denom = Math.max(1, day.total_tokens);
                      const promptPart = (nonCachedPrompt / denom) * 100;
                      const cachedPart = (day.cached_tokens / denom) * 100;
                      const outputPart = (day.output_tokens / denom) * 100;
                      const shortDate = day.date.slice(5);
                      return (
                        <div
                          key={day.date}
                          className="group flex-1 min-w-0 flex flex-col items-center gap-1.5 h-full justify-end"
                          title={`${day.date}\nTotal: ${day.total_tokens.toLocaleString()} (${day.requests} calls)\nIn: ${day.prompt_tokens.toLocaleString()} (Cached: ${day.cached_tokens.toLocaleString()})\nOut: ${day.output_tokens.toLocaleString()}`}
                        >
                          <div className="w-full max-w-[32px] flex-1 flex items-end">
                            <div
                              style={{ height: `${totalPct}%` }}
                              className="w-full rounded-t-md overflow-hidden flex flex-col-reverse bg-panel/60 transition-all group-hover:brightness-110"
                            >
                              {promptPart > 0 && (
                                <div
                                  style={{ height: `${promptPart}%` }}
                                  className="w-full bg-zinc-500/75"
                                />
                              )}
                              {cachedPart > 0 && (
                                <div
                                  style={{ height: `${cachedPart}%` }}
                                  className="w-full bg-emerald-500/80"
                                />
                              )}
                              {outputPart > 0 && (
                                <div
                                  style={{ height: `${outputPart}%` }}
                                  className="w-full bg-sky-500/85"
                                />
                              )}
                            </div>
                          </div>
                          <span className="text-[10px] font-mono text-ink-muted truncate max-w-full">
                            {summary.daily.length <= 14 || summary.daily.indexOf(day) % 5 === 0
                              ? shortDate
                              : ''}
                          </span>
                        </div>
                      );
                    })}
                  </div>
                )}
              </section>

              {/* Per-Model Consumption Table */}
              <section className="rounded-xl border border-hairline bg-elevated overflow-hidden">
                <div className="border-b border-hairline px-5 py-3.5">
                  <h2 className="text-sm font-semibold text-ink">{t('analytics.byModelTitle')}</h2>
                </div>

                {!summary || summary.by_model.length === 0 ? (
                  <p className="text-xs text-ink-muted py-10 text-center">
                    {t('analytics.noData')}
                  </p>
                ) : (
                  <div className="overflow-x-auto">
                    <table className="w-full text-left text-xs border-collapse">
                      <thead>
                        <tr className="border-b border-hairline bg-panel/60 text-ink-muted">
                          <th className="px-4 py-2.5 font-medium">{t('analytics.colModel')}</th>
                          <th className="px-4 py-2.5 font-medium">{t('analytics.colProvider')}</th>
                          <th className="px-4 py-2.5 font-medium text-right">
                            {t('analytics.colRequests')}
                          </th>
                          <th className="px-4 py-2.5 font-medium text-right">
                            {t('analytics.colInput')}
                          </th>
                          <th className="px-4 py-2.5 font-medium text-right">
                            {t('analytics.colCached')}
                          </th>
                          <th className="px-4 py-2.5 font-medium text-right">
                            {t('analytics.colOutput')}
                          </th>
                          <th className="px-4 py-2.5 font-medium text-right">
                            {t('analytics.colTotal')}
                          </th>
                          <th className="px-4 py-2.5 font-medium text-right">
                            {t('analytics.colSpeed')}
                          </th>
                          <th className="px-4 py-2.5 font-medium w-28">{t('analytics.colShare')}</th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-hairline">
                        {summary.by_model.map((row) => {
                          const share =
                            summary.total_tokens > 0
                              ? Math.round((row.total_tokens / summary.total_tokens) * 100)
                              : 0;
                          return (
                            <tr
                              key={`${row.provider_id}:${row.model}`}
                              className="hover:bg-hover/60 transition-colors"
                            >
                              <td className="px-4 py-2.5 font-mono font-medium text-ink">
                                {row.model}
                              </td>
                              <td className="px-4 py-2.5">
                                <Badge variant="secondary" className="text-[10px] font-mono">
                                  {row.provider_id}
                                </Badge>
                              </td>
                              <td className="px-4 py-2.5 font-mono text-right tabular-nums text-ink-secondary">
                                {row.requests.toLocaleString()}
                              </td>
                              <td className="px-4 py-2.5 font-mono text-right tabular-nums text-ink-secondary">
                                {formatTokenCount(row.prompt_tokens)}
                              </td>
                              <td className="px-4 py-2.5 font-mono text-right tabular-nums text-emerald-500 dark:text-emerald-400">
                                {formatTokenCount(row.cached_tokens)}{' '}
                                <span className="text-ink-muted">
                                  ({formatPercent(row.cache_hit_rate)})
                                </span>
                              </td>
                              <td className="px-4 py-2.5 font-mono text-right tabular-nums text-ink-secondary">
                                {formatTokenCount(row.output_tokens)}
                              </td>
                              <td className="px-4 py-2.5 font-mono text-right tabular-nums font-semibold text-ink">
                                {formatTokenCount(row.total_tokens)}
                              </td>
                              <td className="px-4 py-2.5 font-mono text-right tabular-nums text-ink-muted">
                                {row.avg_tokens_per_sec > 0
                                  ? `${row.avg_tokens_per_sec.toFixed(1)}/s`
                                  : '—'}
                              </td>
                              <td className="px-4 py-2.5">
                                <div className="flex items-center gap-2">
                                  <div className="h-1.5 flex-1 rounded-full bg-panel overflow-hidden">
                                    <div
                                      style={{ width: `${Math.max(2, share)}%` }}
                                      className="h-full rounded-full bg-ink/70"
                                    />
                                  </div>
                                  <span className="font-mono text-[11px] text-ink-muted w-8 text-right tabular-nums">
                                    {share}%
                                  </span>
                                </div>
                              </td>
                            </tr>
                          );
                        })}
                      </tbody>
                    </table>
                  </div>
                )}
              </section>

              {/* Per-Workspace / Direct Chat Breakdown */}
              {summary && summary.by_workspace.length > 0 && (
                <section className="rounded-xl border border-hairline bg-elevated p-5 space-y-3">
                  <h2 className="text-sm font-semibold text-ink">
                    {t('analytics.byWorkspaceTitle')}
                  </h2>
                  <div className="space-y-2.5">
                    {summary.by_workspace.map((ws) => {
                      const pct =
                        summary.total_tokens > 0
                          ? Math.round((ws.total_tokens / summary.total_tokens) * 100)
                          : 0;
                      const label = ws.workspace_id
                        ? ws.workspace_name || ws.workspace_id
                        : t('analytics.directChatsLabel');
                      return (
                        <div key={ws.workspace_id || '__chat__'} className="space-y-1">
                          <div className="flex items-center justify-between gap-2 text-xs">
                            <span className="inline-flex items-center gap-1.5 text-ink font-medium truncate">
                              {ws.workspace_id ? (
                                <FolderOpen className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                              ) : (
                                <MessageSquare className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                              )}
                              <span className="truncate">{label}</span>
                              <span className="text-ink-muted font-normal">
                                ({ws.requests} / {ws.sessions})
                              </span>
                            </span>
                            <span className="font-mono text-ink-secondary shrink-0 tabular-nums">
                              {formatTokenCount(ws.total_tokens)} ({pct}%)
                            </span>
                          </div>
                          <div className="h-1.5 w-full rounded-full bg-panel overflow-hidden">
                            <div
                              style={{ width: `${Math.max(2, pct)}%` }}
                              className="h-full rounded-full bg-sky-500/75"
                            />
                          </div>
                        </div>
                      );
                    })}
                  </div>
                </section>
              )}
            </>
          )}
        </div>
      </div>
    </div>
  );
};
