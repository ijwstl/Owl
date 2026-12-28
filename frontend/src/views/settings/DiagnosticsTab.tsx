import React, { useCallback, useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  FileArchive,
  RefreshCw,
  Search,
  ShieldCheck,
  TerminalSquare,
  Sliders,
} from 'lucide-react';
import { owlApi } from '../../api/client';
import { useOwlStore } from '../../store/useOwlStore';
import type { AuditEvent, LogEntry } from '../../types/owl';
import { formatErrorMessage, formatTimestamp } from '../../utils/format';
import { Button } from '../../components/ui/button';
import { Input } from '../../components/ui/input';
import { Badge } from '../../components/ui/badge';
import { SimpleSelect } from '../../components/ui/select';

const LOG_LEVELS = ['debug', 'info', 'warn', 'error'] as const;

export const DiagnosticsTab: React.FC = () => {
  const { t } = useTranslation();
  const config = useOwlStore((s) => s.config);
  const patchConfigLive = useOwlStore((s) => s.patchConfigLive);
  const pushToast = useOwlStore((s) => s.pushToast);

  const [subTab, setSubTab] = useState<'logs' | 'audit'>('logs');
  const [logs, setLogs] = useState<LogEntry[]>([]);
  const [auditLogs, setAuditLogs] = useState<AuditEvent[]>([]);
  const [loading, setLoading] = useState(false);
  const [exportingZip, setExportingZip] = useState(false);

  const [levelFilter, setLevelFilter] = useState('');
  const [componentFilter, setComponentFilter] = useState('');
  const [queryFilter, setQueryFilter] = useState('');

  const currentLogLevel = config?.runtime.log_level ?? 'info';

  const loadLogs = useCallback(async () => {
    setLoading(true);
    try {
      const items = await owlApi.queryLogs({
        level: levelFilter || undefined,
        component: componentFilter.trim() || undefined,
        query: queryFilter.trim() || undefined,
        limit: 200,
      });
      // Ensure reverse-chronological order (newest first), even if connected to an older remote Owl host.
      const ordered =
        items.length > 1 &&
        Date.parse(items[0].time) < Date.parse(items[items.length - 1].time)
          ? [...items].reverse()
          : items;
      setLogs(ordered);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.loadSessionFailed'),
        description: formatErrorMessage(err),
      });
    } finally {
      setLoading(false);
    }
  }, [levelFilter, componentFilter, queryFilter, pushToast, t]);

  const loadAudit = useCallback(async () => {
    setLoading(true);
    try {
      const items = await owlApi.listAuditLogs({ limit: 150 });
      setAuditLogs(items);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.loadSessionFailed'),
        description: formatErrorMessage(err),
      });
    } finally {
      setLoading(false);
    }
  }, [pushToast, t]);

  useEffect(() => {
    if (subTab === 'logs') void loadLogs();
    else void loadAudit();
  }, [subTab, loadLogs, loadAudit]);

  const handleHotSwitchLevel = async (level: string) => {
    await patchConfigLive({ runtime: { log_level: level } }, t('toasts.configSaved'));
  };

  const handleExportZip = async () => {
    setExportingZip(true);
    try {
      const ts = new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19);
      const res = await owlApi.saveDiagnosticsZip({
        title: t('settings.diagnostics.exportZip'),
        filename: `owl-diagnostics-${ts}.zip`,
      });
      if (res.cancelled || !res.saved) return;
      pushToast({ level: 'success', title: t('common.export'), description: res.path });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: formatErrorMessage(err),
      });
    } finally {
      setExportingZip(false);
    }
  };

  const levelBadgeVariant = (level: string) => {
    if (level === 'error') return 'destructive' as const;
    if (level === 'warn') return 'warning' as const;
    return 'default' as const;
  };

  return (
    <div className="space-y-4">
      {/* Top Action Strip */}
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-hairline bg-elevated p-4">
        <div className="flex flex-wrap items-center gap-3">
          <div className="flex items-center gap-1.5 text-xs font-medium text-ink">
            <Sliders className="h-3.5 w-3.5 text-ink-muted" />
            <span>{t('settings.diagnostics.filterLevel')}</span>
          </div>
          <div className="inline-flex rounded-lg border border-hairline bg-canvas p-0.5">
            {LOG_LEVELS.map((lvl) => (
              <button
                key={lvl}
                type="button"
                onClick={() => void handleHotSwitchLevel(lvl)}
                className={`rounded-md px-2.5 py-1 text-xs font-mono uppercase transition-colors ${
                  currentLogLevel === lvl
                    ? 'bg-accent text-accent-fg shadow-sm'
                    : 'text-ink-secondary hover:text-ink'
                }`}
              >
                {lvl}
              </button>
            ))}
          </div>
        </div>

        <Button type="button" disabled={exportingZip} onClick={() => void handleExportZip()}>
          <FileArchive className="h-4 w-4" />
          {exportingZip ? t('common.loading') : t('settings.diagnostics.exportZip')}
        </Button>
      </div>

      {/* Sub-tab switcher */}
      <div className="flex items-center justify-between gap-2">
        <div className="inline-flex rounded-lg border border-hairline bg-panel p-0.5">
          <button
            type="button"
            onClick={() => setSubTab('logs')}
            className={`inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-colors ${
              subTab === 'logs' ? 'bg-elevated text-ink' : 'text-ink-secondary hover:text-ink'
            }`}
          >
            <TerminalSquare className="h-3.5 w-3.5" />
            {t('settings.diagnostics.logsTitle')}
          </button>
          <button
            type="button"
            onClick={() => setSubTab('audit')}
            className={`inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-colors ${
              subTab === 'audit' ? 'bg-elevated text-ink' : 'text-ink-secondary hover:text-ink'
            }`}
          >
            <ShieldCheck className="h-3.5 w-3.5" />
            {t('settings.diagnostics.auditTitle')}
          </button>
        </div>

        <Button
          type="button"
          variant="secondary"
          size="sm"
          onClick={() => (subTab === 'logs' ? void loadLogs() : void loadAudit())}
          disabled={loading}
        >
          <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
          {t('common.refresh')}
        </Button>
      </div>

      {subTab === 'logs' ? (
        <div className="space-y-3">
          <div className="grid grid-cols-1 sm:grid-cols-4 gap-2.5">
            <SimpleSelect
              value={levelFilter}
              onValueChange={setLevelFilter}
              className="h-9 text-xs"
              options={[
                { value: '', label: t('settings.diagnostics.filterAllLevels') },
                ...LOG_LEVELS.map((l) => ({ value: l, label: l.toUpperCase() })),
              ]}
            />
            <Input
              value={componentFilter}
              onChange={(e) => setComponentFilter(e.target.value)}
              placeholder="agent / jobs / session"
              className="text-xs font-mono"
            />
            <div className="sm:col-span-2 relative">
              <Search className="h-3.5 w-3.5 text-ink-muted absolute left-3 top-1/2 -translate-y-1/2" />
              <Input
                value={queryFilter}
                onChange={(e) => setQueryFilter(e.target.value)}
                onKeyDown={(e) => {
                  if (e.nativeEvent.isComposing || e.keyCode === 229) return;
                  if (e.key === 'Enter') void loadLogs();
                }}
                placeholder={t('settings.diagnostics.filterQueryPlaceholder')}
                className="pl-9 text-xs font-mono"
              />
            </div>
          </div>

          <div className="rounded-xl border border-hairline bg-canvas/80 overflow-hidden">
            <div className="h-[calc(100vh-295px)] min-h-[460px] overflow-y-auto divide-y divide-hairline font-mono text-xs">
              {logs.length === 0 ? (
                <div className="p-10 text-center text-ink-muted font-sans text-sm">
                  {t('settings.diagnostics.noLogs')}
                </div>
              ) : (
                logs.map((entry, idx) => (
                  <div
                    key={`${entry.time}-${idx}`}
                    className="px-3.5 py-2.5 hover:bg-panel/60 space-y-1"
                  >
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-ink-muted">{entry.time}</span>
                      <Badge variant={levelBadgeVariant(entry.level)} className="uppercase">
                        {entry.level}
                      </Badge>
                      {entry.component && (
                        <span className="text-ink-secondary">[{entry.component}]</span>
                      )}
                      {entry.session_id && (
                        <span className="text-ink-muted">sess={entry.session_id.slice(0, 8)}</span>
                      )}
                      <span className="text-ink break-all">{entry.msg}</span>
                    </div>
                    {entry.extra && Object.keys(entry.extra).length > 0 && (
                      <div className="text-ink-muted break-all pl-2">
                        {JSON.stringify(entry.extra)}
                      </div>
                    )}
                  </div>
                ))
              )}
            </div>
          </div>
        </div>
      ) : (
        <div className="rounded-xl border border-hairline bg-canvas/80 overflow-hidden">
          <div className="h-[calc(100vh-250px)] min-h-[480px] overflow-auto">
            <table className="w-full text-left text-xs">
              <thead className="sticky top-0 bg-panel border-b border-hairline text-ink-secondary">
                <tr>
                  <th className="px-3.5 py-2.5 font-medium">{t('settings.diagnostics.colTime')}</th>
                  <th className="px-3.5 py-2.5 font-medium">{t('settings.diagnostics.colSource')}</th>
                  <th className="px-3.5 py-2.5 font-medium">{t('settings.diagnostics.colAction')}</th>
                  <th className="px-3.5 py-2.5 font-medium">{t('settings.diagnostics.colDecision')}</th>
                  <th className="px-3.5 py-2.5 font-medium">{t('settings.diagnostics.colSummary')}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-hairline font-mono text-xs">
                {auditLogs.length === 0 ? (
                  <tr>
                    <td colSpan={5} className="p-10 text-center font-sans text-sm text-ink-muted">
                      {t('settings.diagnostics.noAudits')}
                    </td>
                  </tr>
                ) : (
                  auditLogs.map((ev) => (
                    <tr key={ev.id} className="hover:bg-panel/50 align-top">
                      <td className="px-3.5 py-2.5 whitespace-nowrap text-ink-muted">
                        {formatTimestamp(ev.created_at)}
                      </td>
                      <td className="px-3.5 py-2.5 whitespace-nowrap text-ink-secondary">
                        {ev.source}
                      </td>
                      <td className="px-3.5 py-2.5 whitespace-nowrap text-ink">{ev.action}</td>
                      <td className="px-3.5 py-2.5 whitespace-nowrap">
                        <Badge
                          variant={
                            ev.decision === 'allow'
                              ? 'success'
                              : ev.decision === 'deny' || ev.decision === 'error'
                              ? 'destructive'
                              : 'warning'
                          }
                        >
                          {ev.decision}
                        </Badge>
                      </td>
                      <td className="px-3.5 py-2.5 text-ink-secondary break-all max-w-md">
                        {typeof ev.payload_summary === 'string'
                          ? ev.payload_summary
                          : JSON.stringify(ev.payload_summary)}
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </div>
  );
};
