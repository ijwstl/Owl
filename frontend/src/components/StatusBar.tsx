import React from 'react';
import { useTranslation } from 'react-i18next';
import {
  Cpu,
  Gauge,
  Zap,
  Layers,
  Activity,
  Terminal,
  ShieldAlert,
  Brain,
  Database,
  RefreshCw,
  Bell,
  Monitor,
} from 'lucide-react';
import { useOwlStore } from '../store/useOwlStore';
import { LOCAL_HOST_ID, owlApi } from '../api/client';
import { SlotHost } from '../slots/SlotHost';
import { ModelSwitcherPopover, resolveSessionProviderAndModel } from './ModelSwitcherPopover';
import { formatLatencyMs, formatPercent, formatTokenCount } from '../utils/format';

export const StatusBar: React.FC = () => {
  const { t } = useTranslation();
  const config = useOwlStore((s) => s.config);
  const appInfo = useOwlStore((s) => s.appInfo);
  const activeHostId = useOwlStore((s) => s.activeHostId);
  const remoteHosts = useOwlStore((s) => s.remoteHosts);
  const switchActiveHost = useOwlStore((s) => s.switchActiveHost);
  const sessions = useOwlStore((s) => s.sessions);
  const activeSessionId = useOwlStore((s) => s.activeSessionId);
  const sessionStatsById = useOwlStore((s) => s.sessionStatsById);
  const activeStream = useOwlStore((s) =>
    s.activeSessionId ? s.streamingBuffers[s.activeSessionId] : undefined
  );
  const jobsBySession = useOwlStore((s) => s.jobsBySession);
  const pendingApprovals = useOwlStore((s) => s.pendingApprovals);
  const pendingJobPromotions = useOwlStore((s) => s.pendingJobPromotions);
  const memoryCandidates = useOwlStore((s) => s.memoryCandidates);
  const notifications = useOwlStore((s) => s.notifications);
  const notificationCenterOpen = useOwlStore((s) => s.notificationCenterOpen);
  const setNotificationCenterOpen = useOwlStore((s) => s.setNotificationCenterOpen);
  const backendOnline = useOwlStore((s) => s.backendOnline);
  const sseConnected = useOwlStore((s) => s.sseConnected);
  const bootstrap = useOwlStore((s) => s.bootstrap);
  const setActiveAppView = useOwlStore((s) => s.setActiveAppView);
  const openSettingsTab = useOwlStore((s) => s.openSettingsTab);
  const setRightPanelTab = useOwlStore((s) => s.setRightPanelTab);

  const runningSessions = sessions.filter((s) => s.status === 'running').length;
  const runningJobs = Object.values(jobsBySession)
    .flat()
    .filter((j) => j.status === 'running').length;
  const approvalCount = pendingApprovals.filter((a) => a.status === 'pending').length;
  const unreadNotifCount = notifications.filter((n) => !n.read).length;
  const totalBellCount = approvalCount + pendingJobPromotions.length + unreadNotifCount;
  const inboxCount = memoryCandidates.filter((c) => c.status === 'pending').length;

  const activeSession = activeSessionId
    ? sessions.find((s) => s.id === activeSessionId)
    : undefined;
  const providerIds = (config?.models?.providers ?? []).map((p) => p.id);
  const resolvedModel = resolveSessionProviderAndModel(
    activeSession?.model_override,
    config?.models?.roles?.primary_provider_id,
    config?.models?.roles?.primary_model,
    providerIds
  );
  const primaryModel = resolvedModel.modelId || t('chat.noModelConfigured');
  const hasEmbedding = Boolean(
    config?.models?.roles?.embedding_provider_id && config?.models?.roles?.embedding_model
  );
  const retrievalLabel =
    appInfo?.retrieval_mode === 'hybrid_rrf' || hasEmbedding
      ? t('telemetry.retrievalHybrid')
      : t('telemetry.retrievalBm25');

  const activeStats = activeSessionId ? sessionStatsById[activeSessionId] : undefined;

  const defaultMaxCtx = config?.runtime?.default_max_context_tokens || 128000;
  const ctxUsed = activeStats?.context_used_tokens ?? 0;
  const ctxMax = activeStats?.context_max_tokens || defaultMaxCtx;
  const ctxRatio = ctxMax > 0 ? Math.min(1, ctxUsed / ctxMax) : 0;
  const ctxPct = Math.round(ctxRatio * 100);
  const ctxTone =
    ctxRatio >= 0.9
      ? 'owl-text-danger'
      : ctxRatio >= (config?.runtime?.context_compact_ratio ?? 0.75)
      ? 'owl-text-warning'
      : ctxUsed > 0
      ? 'owl-text-success'
      : 'text-ink-secondary';

  const cacheHitRate = activeStats?.cache_hit_rate ?? 0;
  const hasCacheSample = (activeStats?.last_prompt_tokens ?? 0) > 0;

  const liveSpeed = activeStream?.tokensPerSec || activeStats?.last_tokens_per_sec || 0;
  const liveTtft = activeStream?.firstTokenMs || activeStats?.last_first_token_ms || 0;
  const isStreaming = Boolean(activeStream);

  const activeRemoteHost =
    activeHostId !== LOCAL_HOST_ID
      ? remoteHosts.find((h) => h.id === activeHostId) ?? null
      : null;

  return (
    <footer
      onDoubleClick={(e) => {
        if (e.target === e.currentTarget) {
          void owlApi.toggleWindowMaximize();
        }
      }}
      className="flex h-8 shrink-0 items-center justify-between border-t border-hairline bg-rail px-3.5 text-xs text-ink-secondary select-none"
    >
      {/* Left: Active Host Badge + Model + Real-time Telemetry + Activity Counters */}
      <div className="flex items-center gap-3 min-w-0 overflow-x-auto">
        {activeRemoteHost && (
          <button
            type="button"
            onClick={() => void switchActiveHost(LOCAL_HOST_ID)}
            title={t('hosts.backToLocal')}
            className="inline-flex items-center gap-1.5 rounded-md border border-amber-500/35 bg-amber-500/12 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300 hover:bg-amber-500/20 transition-colors shrink-0"
          >
            <Monitor className="h-3 w-3" />
            <span className="max-w-[110px] truncate">{activeRemoteHost.name}</span>
          </button>
        )}
        {activeSession ? (
          <ModelSwitcherPopover
            sessionId={activeSession.id}
            runtimeId={activeSession.runtime_id}
            sessionModelOverride={activeSession.model_override}
            sessionThinkingEffort={activeSession.thinking_effort}
            compact
          />
        ) : (
          <button
            type="button"
            onClick={() => openSettingsTab('models')}
            className="inline-flex items-center gap-1.5 text-ink hover:opacity-80 transition-opacity shrink-0"
            title={t('settings.tabModels')}
          >
            <Cpu className="h-3.5 w-3.5 text-ink-muted" />
            <span className="font-mono text-xs">{primaryModel}</span>
          </button>
        )}

        <span className="text-hairline-strong">·</span>

        {/* Context Occupancy */}
        <button
          type="button"
          onClick={() => {
            setActiveAppView('workbench');
            setRightPanelTab('prompt');
          }}
          className={`inline-flex items-center gap-1.5 font-mono tabular-nums hover:text-ink transition-colors shrink-0 ${ctxTone}`}
          title={t('telemetry.contextUsage', {
            used: ctxUsed.toLocaleString(),
            max: ctxMax.toLocaleString(),
            pct: ctxPct,
          })}
        >
          <Gauge className="h-3.5 w-3.5 shrink-0" />
          <span>
            {formatTokenCount(ctxUsed)}/{formatTokenCount(ctxMax)} ({ctxPct}%)
          </span>
        </button>

        {/* Prompt Cache Hit Rate */}
        {hasCacheSample && (
          <>
            <span className="text-hairline-strong">·</span>
            <span
              className={`inline-flex items-center gap-1 font-mono tabular-nums shrink-0 ${
                cacheHitRate >= 0.5 ? 'owl-text-success' : 'text-ink-secondary'
              }`}
              title={`${t('telemetry.cacheHit')}: ${formatTokenCount(
                activeStats?.last_cached_tokens
              )} / ${formatTokenCount(activeStats?.last_prompt_tokens)}`}
            >
              <Layers className="h-3.5 w-3.5 shrink-0" />
              <span>{t('telemetry.cacheHitShort', { pct: formatPercent(cacheHitRate).replace('%', '') })}</span>
            </span>
          </>
        )}

        {/* Output Speed (tok/s) & TTFT */}
        {liveSpeed > 0 && (
          <>
            <span className="text-hairline-strong">·</span>
            <span
              className={`inline-flex items-center gap-1 font-mono tabular-nums shrink-0 ${
                isStreaming ? 'text-ink' : 'text-ink-secondary'
              }`}
              title={
                liveTtft > 0
                  ? t('telemetry.ttft', { ms: formatLatencyMs(liveTtft) })
                  : undefined
              }
            >
              <Zap className={`h-3.5 w-3.5 shrink-0 ${isStreaming ? 'animate-pulse text-ink' : 'text-ink-muted'}`} />
              <span>{t('telemetry.tokPerSec', { rate: liveSpeed.toFixed(1) })}</span>
            </span>
          </>
        )}

        <span className="text-hairline-strong">·</span>

        {/* Running Sessions */}
        <span className="inline-flex items-center gap-1 shrink-0 text-ink-muted">
          <Activity className={`h-3.5 w-3.5 ${runningSessions > 0 ? 'text-ink animate-pulse' : ''}`} />
          <span>{t('telemetry.activeSessions', { count: runningSessions })}</span>
        </span>

        {/* Background Jobs */}
        <button
          type="button"
          onClick={() => {
            setActiveAppView('workbench');
            setRightPanelTab('jobs');
          }}
          className="inline-flex items-center gap-1 text-ink-muted hover:text-ink transition-colors shrink-0"
        >
          <Terminal className={`h-3.5 w-3.5 ${runningJobs > 0 ? 'text-ink' : ''}`} />
          <span>{t('telemetry.runningJobs', { count: runningJobs })}</span>
        </button>

        {/* Pending Approvals */}
        {approvalCount > 0 && (
          <button
            type="button"
            onClick={() => setNotificationCenterOpen(true)}
            className="inline-flex items-center gap-1 owl-text-danger font-medium shrink-0 hover:opacity-80"
          >
            <ShieldAlert className="h-3.5 w-3.5" />
            <span>{t('telemetry.pendingApprovals', { count: approvalCount })}</span>
          </button>
        )}

        {/* Pending Memory Inbox */}
        {inboxCount > 0 && (
          <button
            type="button"
            onClick={() => setActiveAppView('memory')}
            className="inline-flex items-center gap-1 owl-text-warning font-medium shrink-0"
          >
            <Brain className="h-3.5 w-3.5" />
            <span>{t('telemetry.pendingInbox', { count: inboxCount })}</span>
          </button>
        )}
      </div>

      {/* Right: Retrieval Mode + Plugin Status Slot + Live Connection */}
      <div className="flex items-center gap-3 shrink-0">
        <span
          className="hidden lg:inline-flex items-center gap-1 text-ink-muted shrink-0"
          title={retrievalLabel}
        >
          <Database className="h-3.5 w-3.5" />
          <span>{retrievalLabel}</span>
        </span>

        <SlotHost slotId="statusbar.items" className="flex items-center gap-1.5" />

        {!backendOnline ? (
          <button
            type="button"
            onClick={() => void bootstrap()}
            className="inline-flex items-center gap-1 owl-text-danger hover:opacity-80"
          >
            <RefreshCw className="h-3 w-3" />
            <span>{t('common.retryConnection')}</span>
          </button>
        ) : (
          <span className="inline-flex items-center gap-1.5 text-ink-muted">
            <span
              className={`h-1.5 w-1.5 rounded-full ${
                sseConnected ? 'bg-emerald-500' : 'bg-amber-400 animate-pulse'
              }`}
            />
            <span className="text-xs">
              {sseConnected ? t('common.online') : t('common.reconnecting')}
            </span>
          </span>
        )}

        {/* Bottom-Right Notification Center Bell */}
        <button
          type="button"
          onClick={() => setNotificationCenterOpen(!notificationCenterOpen)}
          title={t('notifications.title')}
          aria-label={t('notifications.title')}
          className={`relative inline-flex h-6 items-center gap-1 rounded-md px-1.5 transition-colors ${
            notificationCenterOpen
              ? 'bg-active text-ink'
              : approvalCount > 0
              ? 'owl-text-warning hover:bg-hover'
              : 'text-ink-muted hover:bg-hover hover:text-ink'
          }`}
        >
          <Bell className={`h-3.5 w-3.5 ${approvalCount > 0 ? 'animate-pulse' : ''}`} />
          {totalBellCount > 0 && (
            <span
              className={`flex h-4 min-w-[16px] items-center justify-center rounded-full px-1 font-mono text-[10px] font-semibold text-white ${
                approvalCount > 0 ? 'bg-rose-500' : 'bg-zinc-600 dark:bg-zinc-500'
              }`}
            >
              {totalBellCount > 99 ? '99+' : totalBellCount}
            </span>
          )}
        </button>
      </div>
    </footer>
  );
};
