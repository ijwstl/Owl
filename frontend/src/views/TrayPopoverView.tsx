import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  ArrowDown,
  ArrowUp,
  CalendarClock,
  Database,
  Globe,
  MessageSquare,
  Plug,
  Plus,
  Power,
  RefreshCw,
  Settings,
  ShieldAlert,
  ShieldCheck,
} from 'lucide-react';
import { owlApi, subscribeOwlEvents } from '../api/client';
import { setAppLanguage } from '../i18n';
import type { TraySnapshot } from '../types/owl';
import { formatCompactTime, formatTokenCount } from '../utils/format';

type TrayTab = 'overview' | 'sessions';

function syncTrayAppearance() {
  try {
    const saved = localStorage.getItem('owl:theme');
    const mode = saved === 'dark' ? 'dark' : 'light';
    document.documentElement.setAttribute('data-theme', mode);
  } catch {
    document.documentElement.setAttribute('data-theme', 'light');
  }
}

interface SparklineProps {
  values: number[];
}

const ActivitySparkline: React.FC<SparklineProps> = ({ values }) => {
  const { linePath, areaPath } = useMemo(() => {
    const width = 292;
    const height = 64;
    const padTop = 8;
    const padBottom = 6;
    const usableH = height - padTop - padBottom;

    // Ensure at least 12 smooth visual samples so the waveform looks crisp even on fresh installs
    const raw =
      values.length >= 2
        ? values
        : [14, 42, 18, 56, 22, 48, 20, 52, 26, 44, 18, 36];

    const hasNonZero = raw.some((v) => v > 0);
    const series = hasNonZero
      ? raw
      : [12, 26, 15, 30, 18, 24, 14, 28, 16, 25, 14, 20];

    const maxVal = Math.max(...series, 1);
    const stepX = width / Math.max(series.length - 1, 1);

    const pts = series.map((v, i) => {
      const x = +(i * stepX).toFixed(1);
      const ratio = hasNonZero ? v / maxVal : v / 100;
      const y = +(padTop + usableH * (1 - ratio * 0.88)).toFixed(1);
      return { x, y };
    });

    const line = pts
      .map((p, idx) => `${idx === 0 ? 'M' : 'L'} ${p.x} ${p.y}`)
      .join(' ');
    const area = `${line} L ${width} ${height} L 0 ${height} Z`;
    return { linePath: line, areaPath: area };
  }, [values]);

  return (
    <div className="relative w-full overflow-hidden rounded-lg border border-black/[0.06] bg-emerald-500/[0.04] dark:border-white/[0.08] dark:bg-emerald-500/[0.06]">
      {/* Crisp top blue reference hairline matching the reference monitor style */}
      <div className="h-[2.5px] w-full bg-gradient-to-r from-blue-500 via-sky-500 to-blue-500 opacity-85" />
      <svg
        viewBox="0 0 292 64"
        preserveAspectRatio="none"
        className="block h-[58px] w-full"
        aria-hidden="true"
      >
        <defs>
          <linearGradient id="owlTrayWaveFill" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="#10b981" stopOpacity="0.30" />
            <stop offset="100%" stopColor="#10b981" stopOpacity="0.03" />
          </linearGradient>
        </defs>
        <path d={areaPath} fill="url(#owlTrayWaveFill)" />
        <path
          d={linePath}
          fill="none"
          stroke="#10b981"
          strokeWidth="1.9"
          strokeLinejoin="round"
          strokeLinecap="round"
        />
      </svg>
    </div>
  );
};

export const TrayPopoverView: React.FC = () => {
  const { t } = useTranslation();
  const [tab, setTab] = useState<TrayTab>('overview');
  const [snap, setSnap] = useState<TraySnapshot | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const lastFetchRef = useRef(0);

  const loadSnapshot = useCallback(async (force = false) => {
    const now = Date.now();
    if (!force && now - lastFetchRef.current < 900) return;
    lastFetchRef.current = now;
    setRefreshing(true);
    try {
      const data = await owlApi.getTraySnapshot();
      setSnap(data);
    } catch {
      // keep previous snapshot on transient errors
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, []);

  useEffect(() => {
    document.documentElement.classList.add('owl-tray-root');
    syncTrayAppearance();
    void owlApi
      .getConfig()
      .then((cfg) => {
        if (cfg?.runtime?.ui_language === 'en-US' || cfg?.runtime?.ui_language === 'zh-CN') {
          setAppLanguage(cfg.runtime.ui_language);
        }
        const tid = (cfg?.runtime?.ui_theme_id || '').toLowerCase();
        if (tid.includes('light')) {
          document.documentElement.setAttribute('data-theme', 'light');
        } else if (tid.includes('dark')) {
          document.documentElement.setAttribute('data-theme', 'dark');
        }
      })
      .catch(() => {});

    void loadSnapshot(true);

    const onFocusOrVisible = () => {
      if (document.visibilityState === 'visible') {
        syncTrayAppearance();
        void loadSnapshot(true);
      }
    };
    const onStorage = (e: StorageEvent) => {
      if (e.key === 'owl:theme') syncTrayAppearance();
    };
    window.addEventListener('focus', onFocusOrVisible);
    document.addEventListener('visibilitychange', onFocusOrVisible);
    window.addEventListener('storage', onStorage);

    const unsub = subscribeOwlEvents({
      onEvent: (evt) => {
        if (
          evt.type === 'session.event_appended' ||
          evt.type === 'session.status_changed' ||
          evt.type === 'session.approval_updated' ||
          evt.type === 'session.updated' ||
          evt.type === 'schedule.updated'
        ) {
          void loadSnapshot(false);
        }
      },
    });

    return () => {
      document.documentElement.classList.remove('owl-tray-root');
      unsub();
      window.removeEventListener('focus', onFocusOrVisible);
      document.removeEventListener('visibilitychange', onFocusOrVisible);
      window.removeEventListener('storage', onStorage);
    };
  }, [loadSnapshot]);

  const sendAction = (action: string, target?: string) => {
    void owlApi.dispatchTrayAction(action, target).catch(() => {});
  };

  const trendValues = useMemo(() => {
    const pts = snap?.daily_trend ?? [];
    return pts.map((p) => p.total_tokens);
  }, [snap?.daily_trend]);

  const appName = snap?.app_name || 'Owl';
  const cachePct = Math.round((snap?.cache_hit_rate ?? 0) * 100);
  const pendingApprovals = snap?.pending_approvals ?? 0;
  const enabledSchedules = snap?.enabled_schedules ?? 0;
  const connectedMcp = snap?.connected_mcp_count ?? 0;
  const recentSessions = snap?.recent_sessions ?? [];

  return (
    <div className="flex h-screen w-screen flex-col overflow-hidden rounded-[14px] border border-black/[0.12] bg-white text-[#1f242c] dark:border-white/[0.14] dark:bg-[#17191f] dark:text-[#eef0f4] select-none">
      {/* Top Tab Header (Lemon-style clean underline tabs) */}
      <header className="flex h-11 shrink-0 items-center justify-between border-b border-black/[0.08] px-4 dark:border-white/[0.09]">
        <div className="flex h-full items-center gap-5">
          <button
            type="button"
            onClick={() => setTab('overview')}
            className={`relative flex h-full items-center text-[13.5px] transition-colors ${
              tab === 'overview'
                ? 'font-semibold text-[#181c22] dark:text-white'
                : 'font-medium text-[#7b8391] hover:text-[#181c22] dark:text-zinc-400 dark:hover:text-zinc-200'
            }`}
          >
            <span>{t('tray.tabOverview')}</span>
            {tab === 'overview' && (
              <span className="absolute bottom-0 left-0 right-0 h-[2.5px] rounded-full bg-amber-500" />
            )}
          </button>

          <button
            type="button"
            onClick={() => setTab('sessions')}
            className={`relative flex h-full items-center gap-1.5 text-[13.5px] transition-colors ${
              tab === 'sessions'
                ? 'font-semibold text-[#181c22] dark:text-white'
                : 'font-medium text-[#7b8391] hover:text-[#181c22] dark:text-zinc-400 dark:hover:text-zinc-200'
            }`}
          >
            <span>{t('tray.tabSessions')}</span>
            {pendingApprovals > 0 && (
              <span className="inline-flex h-4 min-w-[16px] items-center justify-center rounded-full bg-amber-500 px-1 text-[10px] font-semibold text-white">
                {pendingApprovals}
              </span>
            )}
            {tab === 'sessions' && (
              <span className="absolute bottom-0 left-0 right-0 h-[2.5px] rounded-full bg-amber-500" />
            )}
          </button>
        </div>

        <button
          type="button"
          onClick={() => void loadSnapshot(true)}
          title={t('common.refresh')}
          className="rounded-md p-1.5 text-[#7b8391] hover:bg-black/[0.05] hover:text-[#181c22] dark:text-zinc-400 dark:hover:bg-white/[0.08] dark:hover:text-white transition-colors"
        >
          <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin' : ''}`} />
        </button>
      </header>

      {/* Main Scrollable Card Body */}
      <div className="flex-1 min-h-0 overflow-y-auto px-4 py-3.5">
        {tab === 'overview' ? (
          <div className="owl-view-enter space-y-3.5">
            {/* 3-Column Hero KPI Strip */}
            <div className="grid grid-cols-3 gap-2 pt-1 pb-2 text-center">
              <div className="space-y-0.5">
                <div className="text-[24px] font-normal tracking-tight tabular-nums text-[#222730] dark:text-white leading-tight">
                  {loading && !snap ? '—' : formatTokenCount(snap?.today_tokens ?? 0)}
                </div>
                <div className="text-[11px] text-[#7c8492] dark:text-zinc-400">
                  {t('tray.kpiTodayTokens')}
                </div>
              </div>

              <div className="space-y-0.5">
                <div className="text-[24px] font-normal tracking-tight tabular-nums text-[#222730] dark:text-white leading-tight">
                  {loading && !snap ? '—' : snap?.running_sessions ?? 0}
                </div>
                <div className="text-[11px] text-[#7c8492] dark:text-zinc-400">
                  {t('tray.kpiRunning')}
                </div>
              </div>

              <div className="space-y-0.5">
                <div className="text-[24px] font-normal tracking-tight tabular-nums text-[#222730] dark:text-white leading-tight">
                  {loading && !snap ? '—' : `${cachePct}%`}
                </div>
                <div className="text-[11px] text-[#7c8492] dark:text-zinc-400">
                  {t('tray.kpiCacheHit')}
                </div>
              </div>
            </div>

            <div className="border-t border-black/[0.07] dark:border-white/[0.08]" />

            {/* 2 Metric Detail Rows with Blue Action Links */}
            <div className="space-y-2.5 text-[12.5px]">
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2.5 min-w-0">
                  <Database className="h-4 w-4 shrink-0 text-[#454d5a] dark:text-zinc-300" />
                  <span className="truncate text-[#6d7583] dark:text-zinc-400">
                    {t('tray.totalLabel')}{' '}
                    <strong className="font-semibold text-[#1f242c] dark:text-zinc-100 tabular-nums">
                      {formatTokenCount(snap?.total_tokens ?? 0)}
                    </strong>
                    <span className="mx-1 text-[#b0b7c3] dark:text-zinc-600">/</span>
                    <strong className="font-semibold text-[#1f242c] dark:text-zinc-100 tabular-nums">
                      {snap?.total_sessions ?? 0}
                    </strong>{' '}
                    {t('tray.sessionsUnit')}
                  </span>
                </div>
                <button
                  type="button"
                  onClick={() => sendAction('navigate', 'analytics')}
                  className="shrink-0 text-[12px] font-medium text-[#1677ff] hover:text-[#0958d9] dark:text-sky-400 dark:hover:text-sky-300 transition-colors"
                >
                  {t('tray.moreInfo')}
                </button>
              </div>

              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2.5 min-w-0">
                  <Globe className="h-4 w-4 shrink-0 text-[#454d5a] dark:text-zinc-300" />
                  <div className="flex items-center gap-2.5 truncate tabular-nums">
                    <span className="inline-flex items-center gap-0.5 text-[#1f242c] dark:text-zinc-100">
                      <ArrowUp className="h-3.5 w-3.5 text-blue-600 dark:text-sky-400" />
                      <strong className="font-semibold">
                        {formatTokenCount(snap?.today_prompt_tokens ?? 0)}
                      </strong>
                    </span>
                    <span className="inline-flex items-center gap-0.5 text-[#1f242c] dark:text-zinc-100">
                      <ArrowDown className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" />
                      <strong className="font-semibold">
                        {formatTokenCount(snap?.today_output_tokens ?? 0)}
                      </strong>
                    </span>
                  </div>
                </div>
                <button
                  type="button"
                  onClick={() => sendAction('new_chat', 'new_chat')}
                  className="shrink-0 text-[12px] font-medium text-[#1677ff] hover:text-[#0958d9] dark:text-sky-400 dark:hover:text-sky-300 transition-colors"
                >
                  {t('tray.newChat')}
                </button>
              </div>
            </div>

            {/* Live Teal Activity Waveform Chart */}
            <div className="pt-0.5">
              <ActivitySparkline values={trendValues} />
            </div>

            {/* 3 Guard & Runtime Service Rows */}
            <div className="space-y-2.5 pt-0.5 text-[12.5px]">
              {/* Row 1: Tool Approval Guard */}
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2.5 min-w-0">
                  {pendingApprovals > 0 ? (
                    <ShieldAlert className="h-4 w-4 shrink-0 text-amber-500" />
                  ) : (
                    <ShieldCheck className="h-4 w-4 shrink-0 text-amber-500" />
                  )}
                  <span className="truncate font-medium text-[#272d37] dark:text-zinc-200">
                    {t('tray.guardApprovals')}
                  </span>
                </div>
                {pendingApprovals > 0 ? (
                  <button
                    type="button"
                    onClick={() => sendAction('navigate', 'workbench')}
                    className="shrink-0 text-[12px] font-medium text-[#1677ff] hover:text-[#0958d9] dark:text-sky-400 dark:hover:text-sky-300 transition-colors"
                  >
                    {t('tray.pendingCount', { count: pendingApprovals })}
                  </button>
                ) : (
                  <span className="shrink-0 text-[12px] text-[#838b98] dark:text-zinc-400">
                    {t('tray.monitoring')}
                  </span>
                )}
              </div>

              {/* Row 2: Scheduled Tasks */}
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2.5 min-w-0">
                  <CalendarClock
                    className={`h-4 w-4 shrink-0 ${
                      enabledSchedules > 0
                        ? 'text-amber-500'
                        : 'text-[#9aa1ae] dark:text-zinc-500'
                    }`}
                  />
                  <span className="truncate font-medium text-[#272d37] dark:text-zinc-200">
                    {t('tray.guardSchedules')}
                  </span>
                </div>
                {enabledSchedules > 0 ? (
                  <button
                    type="button"
                    onClick={() => sendAction('navigate', 'schedules')}
                    className="shrink-0 text-[12px] text-[#838b98] hover:text-[#1677ff] dark:text-zinc-400 dark:hover:text-sky-400 transition-colors"
                  >
                    {t('tray.activeCount', { count: enabledSchedules })}
                  </button>
                ) : (
                  <button
                    type="button"
                    onClick={() => sendAction('navigate', 'schedules')}
                    className="shrink-0 text-[12px] font-medium text-[#1677ff] hover:text-[#0958d9] dark:text-sky-400 dark:hover:text-sky-300 transition-colors"
                  >
                    {t('tray.turnOn')}
                  </button>
                )}
              </div>

              {/* Row 3: MCP Extensions */}
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2.5 min-w-0">
                  <Plug
                    className={`h-4 w-4 shrink-0 ${
                      connectedMcp > 0
                        ? 'text-emerald-600 dark:text-emerald-400'
                        : 'text-[#9aa1ae] dark:text-zinc-500'
                    }`}
                  />
                  <span className="truncate font-medium text-[#272d37] dark:text-zinc-200">
                    {t('tray.guardMcp')}
                  </span>
                </div>
                {connectedMcp > 0 ? (
                  <button
                    type="button"
                    onClick={() => sendAction('navigate', 'skills')}
                    className="shrink-0 text-[12px] text-[#838b98] hover:text-[#1677ff] dark:text-zinc-400 dark:hover:text-sky-400 transition-colors"
                  >
                    {t('tray.connectedCount', { count: connectedMcp })}
                  </button>
                ) : (
                  <button
                    type="button"
                    onClick={() => sendAction('navigate', 'skills')}
                    className="shrink-0 text-[12px] font-medium text-[#1677ff] hover:text-[#0958d9] dark:text-sky-400 dark:hover:text-sky-300 transition-colors"
                  >
                    {t('tray.configure')}
                  </button>
                )}
              </div>
            </div>
          </div>
        ) : (
          <div className="owl-view-enter space-y-2.5">
            <button
              type="button"
              onClick={() => sendAction('new_chat', 'new_chat')}
              className="flex w-full items-center justify-center gap-1.5 rounded-lg border border-black/[0.1] bg-[#f7f8fa] py-2 text-xs font-medium text-[#1f242c] hover:bg-[#eef0f4] dark:border-white/[0.1] dark:bg-white/[0.05] dark:text-zinc-100 dark:hover:bg-white/[0.09] transition-colors"
            >
              <Plus className="h-3.5 w-3.5" />
              <span>{t('tray.newChat')}</span>
            </button>

            <div className="space-y-1.5 pt-0.5">
              <div className="text-[11px] font-medium text-[#7c8492] dark:text-zinc-400 px-0.5">
                {t('tray.recentSessions')}
              </div>

              {recentSessions.length === 0 ? (
                <p className="py-10 text-center text-xs text-[#838b98] dark:text-zinc-500">
                  {t('sidebar.noConversations')}
                </p>
              ) : (
                recentSessions.map((sess) => {
                  const dotCls =
                    sess.status === 'running'
                      ? 'owl-dot-running'
                      : sess.status === 'waiting_approval'
                      ? 'owl-dot-approval'
                      : sess.status === 'error'
                      ? 'owl-dot-error'
                      : 'bg-zinc-300 dark:bg-zinc-600';
                  return (
                    <button
                      key={sess.id}
                      type="button"
                      onClick={() => sendAction('open_session', sess.id)}
                      className="flex w-full items-center gap-2.5 rounded-lg border border-black/[0.06] bg-[#fafbfc] px-2.5 py-2 text-left hover:border-black/[0.14] hover:bg-[#f2f4f7] dark:border-white/[0.07] dark:bg-white/[0.03] dark:hover:bg-white/[0.07] transition-colors"
                    >
                      <span className={`h-2 w-2 rounded-full shrink-0 ${dotCls}`} />
                      <div className="min-w-0 flex-1">
                        <div className="truncate text-xs font-medium text-[#1f242c] dark:text-zinc-100">
                          {sess.title || t('sidebar.newConversation')}
                        </div>
                        <div className="flex items-center gap-1.5 text-[10.5px] text-[#7c8492] dark:text-zinc-400">
                          <MessageSquare className="h-2.5 w-2.5 shrink-0" />
                          <span className="truncate">
                            {sess.workspace_name || t('sidebar.directChats')}
                          </span>
                        </div>
                      </div>
                      <span className="shrink-0 text-[10.5px] tabular-nums text-[#8a92a0] dark:text-zinc-500">
                        {formatCompactTime(sess.updated_at)}
                      </span>
                    </button>
                  );
                })
              )}
            </div>
          </div>
        )}
      </div>

      {/* Bottom Footer Action Bar (Settings | Launch Owl | Quit) */}
      <footer className="flex h-[54px] shrink-0 items-center justify-between border-t border-black/[0.07] bg-[#f4f5f7] px-4 dark:border-white/[0.08] dark:bg-[#121419]">
        <button
          type="button"
          onClick={() => sendAction('navigate', 'settings')}
          title={t('nav.settings')}
          aria-label={t('nav.settings')}
          className="inline-flex h-8 w-8 items-center justify-center rounded-lg text-[#454d5a] hover:bg-black/[0.06] hover:text-[#181c22] dark:text-zinc-400 dark:hover:bg-white/[0.08] dark:hover:text-white transition-colors"
        >
          <Settings className="h-[17px] w-[17px]" />
        </button>

        <button
          type="button"
          onClick={() => sendAction('open', '')}
          className="inline-flex h-8 min-w-[144px] items-center justify-center rounded-md border border-black/[0.08] bg-white px-5 text-[13px] font-medium text-[#222730] shadow-[0_1px_2px_rgba(0,0,0,0.06)] hover:bg-[#fafafa] active:scale-[0.98] dark:border-white/[0.12] dark:bg-[#22252e] dark:text-white dark:hover:bg-[#2a2e39] transition-all"
        >
          {t('tray.launchApp', { name: appName })}
        </button>

        <button
          type="button"
          onClick={() => sendAction('quit', '')}
          title={t('tray.quitApp', { name: appName })}
          aria-label={t('tray.quitApp', { name: appName })}
          className="inline-flex h-8 w-8 items-center justify-center rounded-lg text-[#454d5a] hover:bg-rose-500/12 hover:text-rose-600 dark:text-zinc-400 dark:hover:bg-rose-500/15 dark:hover:text-rose-400 transition-colors"
        >
          <Power className="h-[17px] w-[17px]" />
        </button>
      </footer>
    </div>
  );
};
