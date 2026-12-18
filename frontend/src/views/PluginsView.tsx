import React, { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Activity,
  AlertCircle,
  AppWindow,
  Box,
  ChevronDown,
  ChevronRight,
  Code2,
  Cpu,
  Database,
  Download,
  ExternalLink,
  FolderPlus,
  Layers,
  Palette,
  Play,
  Puzzle,
  RefreshCw,
  RotateCw,
  ShieldCheck,
  Sparkles,
  Trash2,
  Upload,
  Wrench,
} from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import {
  SLOT_LABELS,
  SLOT_SHAPES,
  useAllSlotRegistrations,
  type SlotID,
  type SlotTier,
} from '../slots/registry';
import type { PluginKVEntry, PluginRecord } from '../types/owl';
import { Button } from '../components/ui/button';
import { Badge } from '../components/ui/badge';
import { Switch } from '../components/ui/switch';
import { Input } from '../components/ui/input';

type PluginCenterTab = 'installed' | 'demos' | 'slots';

function arrayBufferToBase64(buf: ArrayBuffer): string {
  const bytes = new Uint8Array(buf);
  let binary = '';
  const chunkSize = 0x8000;
  for (let i = 0; i < bytes.length; i += chunkSize) {
    binary += String.fromCharCode(...bytes.subarray(i, i + chunkSize));
  }
  return btoa(binary);
}

export const PluginsView: React.FC = () => {
  const { t } = useTranslation();
  const plugins = useOwlStore((s) => s.plugins);
  const pluginDemos = useOwlStore((s) => s.pluginDemos);
  const activePluginAppId = useOwlStore((s) => s.activePluginAppId);
  const setActivePluginAppId = useOwlStore((s) => s.setActivePluginAppId);
  const setActiveAppView = useOwlStore((s) => s.setActiveAppView);
  const openSettingsTab = useOwlStore((s) => s.openSettingsTab);
  const setRightPanelTab = useOwlStore((s) => s.setRightPanelTab);
  const refreshPlugins = useOwlStore((s) => s.refreshPlugins);
  const pushToast = useOwlStore((s) => s.pushToast);
  const openModal = useOwlStore((s) => s.openModal);

  const localSlots = useAllSlotRegistrations();
  const [activeTab, setActiveTab] = useState<PluginCenterTab>('installed');
  const [tierFilter, setTierFilter] = useState<'all' | SlotTier>('all');
  const [busyId, setBusyId] = useState<string | null>(null);
  const [installingDir, setInstallingDir] = useState(false);
  const [installingZip, setInstallingZip] = useState(false);
  const [manualDirPath, setManualDirPath] = useState('');
  const [expandedPluginId, setExpandedPluginId] = useState<string | null>(null);
  const [kvByPlugin, setKvByPlugin] = useState<Record<string, PluginKVEntry[]>>({});

  const zipInputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    void refreshPlugins();
  }, [refreshPlugins]);

  const installedIdSet = useMemo(() => new Set(plugins.map((p) => p.id)), [plugins]);

  const filteredSlots = useMemo(() => {
    return tierFilter === 'all'
      ? localSlots
      : localSlots.filter((item) => item.tier === tierFilter);
  }, [localSlots, tierFilter]);

  const loadPluginKV = async (pluginId: string) => {
    try {
      const items = await owlApi.listPluginKV(pluginId);
      setKvByPlugin((prev) => ({ ...prev, [pluginId]: items }));
    } catch {
      // ignore
    }
  };

  const handleToggleExpand = (pluginId: string) => {
    if (expandedPluginId === pluginId) {
      setExpandedPluginId(null);
    } else {
      setExpandedPluginId(pluginId);
      void loadPluginKV(pluginId);
    }
  };

  const handleToggleEnable = async (p: PluginRecord, enabled: boolean) => {
    setBusyId(p.id);
    try {
      if (enabled) {
        await owlApi.enablePlugin(p.id);
        pushToast({
          level: 'success',
          title: t('plugins.enabledToast', { name: p.name }),
        });
      } else {
        await owlApi.disablePlugin(p.id);
        if (activePluginAppId?.startsWith(p.id)) {
          setActivePluginAppId(null);
        }
        pushToast({
          level: 'info',
          title: t('plugins.disabledToast', { name: p.name }),
        });
      }
      await refreshPlugins();
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('plugins.actionFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setBusyId(null);
    }
  };

  const handleRestart = async (p: PluginRecord) => {
    setBusyId(p.id);
    try {
      await owlApi.restartPlugin(p.id);
      await refreshPlugins();
      pushToast({
        level: 'success',
        title: t('plugins.restartedToast', { name: p.name }),
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('plugins.actionFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setBusyId(null);
    }
  };

  const handleUninstall = (p: PluginRecord) => {
    openModal({
      title: t('plugins.uninstallConfirmTitle', { name: p.name }),
      body: t('plugins.uninstallConfirmBody'),
      danger: true,
      confirmLabel: t('plugins.uninstallBtn'),
      cancelLabel: t('common.cancel'),
      onConfirm: () => {
        setBusyId(p.id);
        void owlApi
          .uninstallPlugin(p.id)
          .then(async () => {
            if (activePluginAppId?.startsWith(p.id)) {
              setActivePluginAppId(null);
            }
            await refreshPlugins();
            pushToast({
              level: 'info',
              title: t('plugins.uninstalledToast', { name: p.name }),
            });
          })
          .catch((err) => {
            pushToast({
              level: 'error',
              title: t('plugins.actionFailed'),
              description: err instanceof Error ? err.message : String(err),
            });
          })
          .finally(() => setBusyId(null));
      },
    });
  };

  const handleInstallDemo = async (demoId: string, name: string) => {
    setBusyId(demoId);
    try {
      await owlApi.installPluginDemo(demoId);
      await refreshPlugins();
      setActiveTab('installed');
      pushToast({
        level: 'success',
        title: t('plugins.installedToast', { name }),
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('plugins.installFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setBusyId(null);
    }
  };

  const handlePickAndInstallDir = async () => {
    setInstallingDir(true);
    try {
      const dirs = await owlApi.pickDirectories({
        title: t('plugins.installFolderBtn'),
        multiple: false,
      });
      if (!dirs.length) return;
      const rec = await owlApi.installPluginFromDir(dirs[0]);
      await refreshPlugins();
      setActiveTab('installed');
      pushToast({
        level: 'success',
        title: t('plugins.installedToast', { name: rec.name }),
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('plugins.installFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setInstallingDir(false);
    }
  };

  const handleInstallManualDir = async (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = manualDirPath.trim();
    if (!trimmed) return;
    setInstallingDir(true);
    try {
      const rec = await owlApi.installPluginFromDir(trimmed);
      setManualDirPath('');
      await refreshPlugins();
      setActiveTab('installed');
      pushToast({
        level: 'success',
        title: t('plugins.installedToast', { name: rec.name }),
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('plugins.installFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setInstallingDir(false);
    }
  };

  const handleZipFileSelected = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;
    setInstallingZip(true);
    try {
      const buf = await file.arrayBuffer();
      const b64 = arrayBufferToBase64(buf);
      const rec = await owlApi.installPluginFromZip(b64);
      await refreshPlugins();
      setActiveTab('installed');
      pushToast({
        level: 'success',
        title: t('plugins.installedToast', { name: rec.name }),
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('plugins.installFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setInstallingZip(false);
    }
  };

  const tierMeta = (tier: SlotTier) => {
    if (tier === 'native') {
      return {
        label: t('plugins.tierNative'),
        variant: 'secondary' as const,
        icon: <Code2 className="h-3 w-3" />,
      };
    }
    if (tier === 'declarative') {
      return {
        label: t('plugins.tierDeclarative'),
        variant: 'success' as const,
        icon: <Box className="h-3 w-3" />,
      };
    }
    return {
      label: t('plugins.tierIframe'),
      variant: 'warning' as const,
      icon: <AppWindow className="h-3 w-3" />,
    };
  };

  return (
    <div className="flex flex-1 min-w-0 flex-col bg-canvas overflow-hidden">
      <input
        ref={zipInputRef}
        type="file"
        accept=".zip"
        className="hidden"
        onChange={(e) => void handleZipFileSelected(e)}
      />

      {/* Top Header + Unified Tab Bar (matches SkillsAndToolsView & MemoryWorkbench) */}
      <header className="shrink-0 border-b border-hairline bg-panel/50 px-6 py-4 space-y-3.5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-3">
            <div className="flex h-9 w-9 items-center justify-center rounded-xl border border-hairline bg-elevated text-ink">
              <Puzzle className="h-4 w-4" />
            </div>
            <div>
              <h1 className="text-base font-semibold text-ink">{t('plugins.title')}</h1>
              <p className="text-xs text-ink-muted">{t('plugins.subtitle')}</p>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <Button
              variant="secondary"
              size="sm"
              disabled={installingDir}
              onClick={() => void handlePickAndInstallDir()}
            >
              <FolderPlus className="h-3.5 w-3.5" />
              <span>{t('plugins.installFolderBtn')}</span>
            </Button>
            <Button
              variant="secondary"
              size="sm"
              disabled={installingZip}
              onClick={() => zipInputRef.current?.click()}
            >
              <Upload className="h-3.5 w-3.5" />
              <span>{t('plugins.installZipBtn')}</span>
            </Button>
            <Button
              variant="ghost"
              size="icon"
              onClick={() => void refreshPlugins()}
              title={t('common.refresh')}
            >
              <RefreshCw className="h-4 w-4" />
            </Button>
          </div>
        </div>

        <div className="flex items-center justify-between gap-3">
          <div className="inline-flex items-center gap-1 rounded-xl border border-hairline bg-rail p-1">
            {(
              [
                {
                  id: 'installed' as const,
                  label: t('plugins.tabInstalled'),
                  count: plugins.length,
                  icon: <Puzzle className="h-3.5 w-3.5" />,
                },
                {
                  id: 'demos' as const,
                  label: t('plugins.tabDemos'),
                  count: pluginDemos.length,
                  icon: <Sparkles className="h-3.5 w-3.5" />,
                },
                {
                  id: 'slots' as const,
                  label: t('plugins.tabSlots'),
                  count: localSlots.length,
                  icon: <Layers className="h-3.5 w-3.5" />,
                },
              ] as const
            ).map((tab) => {
              const active = activeTab === tab.id;
              return (
                <button
                  key={tab.id}
                  type="button"
                  onClick={() => setActiveTab(tab.id)}
                  className={`inline-flex items-center gap-1.5 rounded-lg border px-3.5 py-1.5 text-xs font-medium transition-all ${
                    active
                      ? 'border-hairline-strong bg-elevated text-ink shadow-[0_2px_6px_rgba(0,0,0,0.12),0_1px_2px_rgba(0,0,0,0.06)]'
                      : 'border-transparent text-ink-secondary hover:text-ink hover:bg-hover/70'
                  }`}
                >
                  {tab.icon}
                  <span>{tab.label}</span>
                  <span className="rounded-full bg-panel px-1.5 py-0.5 font-mono text-[10px] text-ink-muted">
                    {tab.count}
                  </span>
                </button>
              );
            })}
          </div>
        </div>
      </header>

      {/* Main Content */}
      <div className="flex-1 overflow-y-auto px-6 py-6">
        <div className="mx-auto max-w-5xl space-y-6">
          {/* TAB 1: Installed Runtime Plugins */}
          {activeTab === 'installed' && (
            <>
              {plugins.length === 0 ? (
                <div className="rounded-2xl border border-dashed border-hairline-strong bg-panel/40 px-6 py-14 text-center space-y-3">
                  <Puzzle className="h-10 w-10 mx-auto text-ink-muted opacity-35" />
                  <div className="space-y-1">
                    <p className="text-sm font-medium text-ink">{t('plugins.noPlugins')}</p>
                    <p className="text-xs text-ink-muted max-w-md mx-auto">
                      {t('plugins.emptyHint')}
                    </p>
                  </div>
                  <div className="flex items-center justify-center gap-2 pt-2">
                    <Button size="sm" onClick={() => setActiveTab('demos')}>
                      <Sparkles className="h-3.5 w-3.5" />
                      <span>{t('plugins.exploreDemosBtn')}</span>
                    </Button>
                    <Button
                      variant="secondary"
                      size="sm"
                      onClick={() => void handlePickAndInstallDir()}
                    >
                      <FolderPlus className="h-3.5 w-3.5" />
                      <span>{t('plugins.installFolderBtn')}</span>
                    </Button>
                  </div>
                </div>
              ) : (
                <div className="space-y-3">
                  {plugins.map((p) => {
                    const isBusy = busyId === p.id;
                    const expanded = expandedPluginId === p.id;
                    const sidebarAppSlot = p.active_slots.find(
                      (sl) => sl.slot === 'sidebar.apps' && sl.tier === 'iframe'
                    );
                    const detailSlot = p.active_slots.find((sl) => sl.slot === 'details.tabs');
                    const statusDot =
                      p.status === 'running'
                        ? 'bg-emerald-500'
                        : p.status === 'error'
                        ? 'bg-rose-500'
                        : p.status === 'starting'
                        ? 'bg-amber-400 animate-pulse'
                        : 'bg-zinc-500';

                    return (
                      <div
                        key={p.id}
                        className="rounded-xl border border-hairline bg-elevated overflow-hidden"
                      >
                        <div className="p-4 flex flex-wrap items-start justify-between gap-4">
                          <div className="min-w-0 flex-1 space-y-2">
                            <div className="flex flex-wrap items-center gap-2">
                              <span className={`h-2 w-2 rounded-full shrink-0 ${statusDot}`} />
                              <h3 className="text-sm font-semibold text-ink">{p.name}</h3>
                              <span className="font-mono text-[11px] text-ink-muted">
                                v{p.version}
                              </span>
                              <Badge
                                variant={
                                  p.runtime_kind === 'subprocess'
                                    ? 'default'
                                    : p.runtime_kind === 'frontend'
                                    ? 'warning'
                                    : 'secondary'
                                }
                                className="text-[10px]"
                              >
                                {p.runtime_kind === 'subprocess' ? (
                                  <Cpu className="h-2.5 w-2.5 mr-1" />
                                ) : (
                                  <AppWindow className="h-2.5 w-2.5 mr-1" />
                                )}
                                {p.runtime_kind === 'subprocess'
                                  ? t('plugins.runtimeSubprocess')
                                  : p.runtime_kind === 'frontend'
                                  ? t('plugins.runtimeFrontend')
                                  : t('plugins.tierNative')}
                              </Badge>
                              {p.pid && p.pid > 0 && p.status === 'running' ? (
                                <Badge variant="outline" className="font-mono text-[10px]">
                                  PID {p.pid}
                                </Badge>
                              ) : null}
                            </div>

                            {p.description && (
                              <p className="text-xs text-ink-secondary leading-relaxed">
                                {p.description}
                              </p>
                            )}

                            {p.last_error && (
                              <div className="flex items-start gap-1.5 rounded-lg border border-rose-500/35 bg-rose-500/10 px-2.5 py-1.5 text-xs text-rose-400">
                                <AlertCircle className="h-3.5 w-3.5 shrink-0 mt-0.5" />
                                <span className="font-mono break-all">{p.last_error}</span>
                              </div>
                            )}

                            {/* Capability & Permission summary badges */}
                            <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
                              {p.registered_tools.map((tn) => (
                                <span
                                  key={tn}
                                  className="inline-flex items-center gap-1 rounded-md border border-sky-500/30 bg-sky-500/10 px-1.5 py-0.5 font-mono text-[10px] text-sky-600 dark:text-sky-300"
                                >
                                  <Wrench className="h-2.5 w-2.5" />
                                  {tn}
                                </span>
                              ))}
                              {p.registered_hooks.map((hn) => (
                                <span
                                  key={hn}
                                  className="inline-flex items-center gap-1 rounded-md border border-emerald-500/30 bg-emerald-500/10 px-1.5 py-0.5 font-mono text-[10px] text-emerald-600 dark:text-emerald-300"
                                >
                                  <Activity className="h-2.5 w-2.5" />
                                  hook:{hn}
                                </span>
                              ))}
                              {(p.registered_themes ?? []).map((themeName) => (
                                <span
                                  key={themeName}
                                  className="inline-flex items-center gap-1 rounded-md border border-amber-500/30 bg-amber-500/10 px-1.5 py-0.5 font-mono text-[10px] text-amber-600 dark:text-amber-300"
                                >
                                  <Palette className="h-2.5 w-2.5" />
                                  theme:{themeName}
                                </span>
                              ))}
                              {p.active_slots.map((sl) => (
                                <span
                                  key={sl.id}
                                  className="inline-flex items-center gap-1 rounded-md border border-hairline bg-panel px-1.5 py-0.5 font-mono text-[10px] text-ink-secondary"
                                >
                                  <Layers className="h-2.5 w-2.5" />
                                  {sl.slot}
                                </span>
                              ))}
                            </div>
                          </div>

                          {/* Controls */}
                          <div className="flex items-center gap-2 shrink-0">
                            {(p.registered_themes?.length ?? 0) > 0 && p.enabled && (
                              <Button
                                variant="secondary"
                                size="sm"
                                onClick={() => openSettingsTab('runtime')}
                                className="h-7 px-2.5 text-xs"
                              >
                                <Palette className="h-3 w-3" />
                                <span>{t('plugins.openThemeSettings')}</span>
                              </Button>
                            )}
                            {sidebarAppSlot && p.enabled && (
                              <Button
                                variant="secondary"
                                size="sm"
                                onClick={() => setActivePluginAppId(sidebarAppSlot.id)}
                                className="h-7 px-2.5 text-xs"
                              >
                                <ExternalLink className="h-3 w-3" />
                                <span>{t('plugins.openInWorkspace')}</span>
                              </Button>
                            )}
                            {!sidebarAppSlot && detailSlot && p.enabled && (
                              <Button
                                variant="secondary"
                                size="sm"
                                onClick={() => {
                                  setActiveAppView('workbench');
                                  setRightPanelTab(`plugin:${detailSlot.id}`);
                                }}
                                className="h-7 px-2.5 text-xs"
                              >
                                <ExternalLink className="h-3 w-3" />
                                <span>{t('plugins.openSidePanel')}</span>
                              </Button>
                            )}
                            {p.runtime_kind === 'subprocess' && p.enabled && (
                              <Button
                                variant="ghost"
                                size="icon"
                                disabled={isBusy}
                                onClick={() => void handleRestart(p)}
                                title={t('plugins.restartBtn')}
                                className="h-7 w-7"
                              >
                                <RotateCw
                                  className={`h-3.5 w-3.5 ${isBusy ? 'animate-spin' : ''}`}
                                />
                              </Button>
                            )}
                            <Switch
                              checked={p.enabled}
                              disabled={isBusy}
                              onCheckedChange={(checked) => void handleToggleEnable(p, checked)}
                            />
                            {!p.builtin && (
                              <Button
                                variant="ghost"
                                size="icon"
                                disabled={isBusy}
                                onClick={() => handleUninstall(p)}
                                title={t('plugins.uninstallBtn')}
                                className="h-7 w-7 text-ink-muted hover:text-rose-400"
                              >
                                <Trash2 className="h-3.5 w-3.5" />
                              </Button>
                            )}
                          </div>
                        </div>

                        {/* Expandable Permissions & SQLite KV Inspector */}
                        <div className="border-t border-hairline/70 bg-panel/50 px-4 py-2">
                          <button
                            type="button"
                            onClick={() => handleToggleExpand(p.id)}
                            className="flex w-full items-center justify-between text-xs text-ink-muted hover:text-ink transition-colors"
                          >
                            <span className="inline-flex items-center gap-1.5">
                              {expanded ? (
                                <ChevronDown className="h-3.5 w-3.5" />
                              ) : (
                                <ChevronRight className="h-3.5 w-3.5" />
                              )}
                              <ShieldCheck className="h-3.5 w-3.5" />
                              <span>
                                {t('plugins.permissionsAndKV', {
                                  count: p.permissions.length,
                                })}
                              </span>
                            </span>
                            <span className="font-mono text-[11px]">{p.id}</span>
                          </button>

                          {expanded && (
                            <div className="mt-3 space-y-3 pb-1">
                              <div className="space-y-1">
                                <div className="text-[11px] font-medium text-ink-muted">
                                  {t('plugins.declaredPermissions')}
                                </div>
                                <div className="flex flex-wrap gap-1.5">
                                  {p.permissions.length === 0 ? (
                                    <span className="text-xs text-ink-muted">—</span>
                                  ) : (
                                    p.permissions.map((perm) => (
                                      <Badge
                                        key={perm}
                                        variant="outline"
                                        className="font-mono text-[10px]"
                                      >
                                        {perm}
                                      </Badge>
                                    ))
                                  )}
                                </div>
                              </div>

                              <div className="space-y-1.5">
                                <div className="flex items-center justify-between">
                                  <span className="inline-flex items-center gap-1 text-[11px] font-medium text-ink-muted">
                                    <Database className="h-3 w-3" />
                                    {t('plugins.isolatedKVTitle')}
                                  </span>
                                  <button
                                    type="button"
                                    onClick={() => void loadPluginKV(p.id)}
                                    className="text-[11px] text-ink-muted hover:text-ink"
                                  >
                                    {t('common.refresh')}
                                  </button>
                                </div>
                                <div className="owl-code-surface rounded-lg border border-zinc-800 bg-[#14161a] p-2.5 font-mono text-[11px] text-zinc-300 max-h-40 overflow-auto">
                                  {(kvByPlugin[p.id] ?? []).length === 0 ? (
                                    <span className="text-zinc-500">{t('plugins.kvEmpty')}</span>
                                  ) : (
                                    <pre className="m-0 whitespace-pre-wrap break-all">
                                      {JSON.stringify(kvByPlugin[p.id], null, 2)}
                                    </pre>
                                  )}
                                </div>
                              </div>
                            </div>
                          )}
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </>
          )}

          {/* TAB 2: Built-in Phase 3 Showcase Demos & Local Path Install */}
          {activeTab === 'demos' && (
            <div className="space-y-6">
              <div className="grid gap-4 md:grid-cols-2">
                {pluginDemos.map((demo) => {
                  const alreadyInstalled = installedIdSet.has(demo.id);
                  const isBusy = busyId === demo.id;
                  return (
                    <div
                      key={demo.id}
                      className="rounded-xl border border-hairline bg-elevated p-5 flex flex-col justify-between gap-4"
                    >
                      <div className="space-y-3">
                        <div className="flex items-start justify-between gap-2">
                          <div className="space-y-1">
                            <div className="flex items-center gap-2">
                              <h3 className="text-sm font-semibold text-ink">{demo.name}</h3>
                              <Badge
                                variant={
                                  demo.runtime_kind === 'subprocess' ? 'default' : 'warning'
                                }
                                className="text-[10px]"
                              >
                                {demo.runtime_kind === 'subprocess'
                                  ? t('plugins.runtimeSubprocess')
                                  : t('plugins.runtimeFrontend')}
                              </Badge>
                            </div>
                            <p className="font-mono text-[11px] text-ink-muted">{demo.id}</p>
                          </div>
                        </div>

                        <p className="text-xs text-ink-secondary leading-relaxed">
                          {demo.description}
                        </p>

                        <div className="flex flex-wrap gap-1.5">
                          {demo.highlights.map((hl) => (
                            <span
                              key={hl}
                              className="rounded-md border border-hairline bg-panel px-2 py-0.5 font-mono text-[10px] text-ink-secondary"
                            >
                              {hl}
                            </span>
                          ))}
                        </div>
                      </div>

                      <div className="flex items-center justify-between gap-2 border-t border-hairline pt-3">
                        <span className="text-[11px] text-ink-muted">
                          {t('plugins.permissionsAndKV', { count: demo.permissions.length })}
                        </span>
                        <Button
                          size="sm"
                          variant={alreadyInstalled ? 'secondary' : 'default'}
                          disabled={isBusy}
                          onClick={() => void handleInstallDemo(demo.id, demo.name)}
                        >
                          {alreadyInstalled ? (
                            <>
                              <RotateCw className="h-3.5 w-3.5" />
                              <span>{t('plugins.reinstallBtn')}</span>
                            </>
                          ) : (
                            <>
                              <Play className="h-3.5 w-3.5" />
                              <span>{t('plugins.installDemoBtn')}</span>
                            </>
                          )}
                        </Button>
                      </div>
                    </div>
                  );
                })}
              </div>

              {/* Manual Local Directory Install Card */}
              <div className="rounded-xl border border-hairline bg-elevated p-5 space-y-3">
                <div className="flex items-center gap-2">
                  <Download className="h-4 w-4 text-ink" />
                  <h3 className="text-sm font-semibold text-ink">
                    {t('plugins.manualInstallTitle')}
                  </h3>
                </div>
                <p className="text-xs text-ink-secondary">{t('plugins.manualInstallDesc')}</p>
                <form onSubmit={(e) => void handleInstallManualDir(e)} className="flex gap-2">
                  <Input
                    value={manualDirPath}
                    onChange={(e) => setManualDirPath(e.target.value)}
                    placeholder={t('plugins.manualInstallPlaceholder')}
                    className="font-mono text-xs flex-1"
                  />
                  <Button
                    type="submit"
                    variant="secondary"
                    size="sm"
                    disabled={installingDir || !manualDirPath.trim()}
                  >
                    {t('plugins.installBtn')}
                  </Button>
                </form>
              </div>
            </div>
          )}

          {/* TAB 3: Live 3-Tier UI Slot Architecture Inspector */}
          {activeTab === 'slots' && (
            <section className="space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex items-center gap-2">
                  <Layers className="h-4 w-4 text-ink-muted" />
                  <h2 className="text-sm font-semibold text-ink">
                    {t('plugins.registeredSlots')} ({filteredSlots.length})
                  </h2>
                </div>

                <div className="inline-flex items-center gap-1 rounded-lg border border-hairline bg-elevated p-1 text-xs">
                  {(
                    [
                      { id: 'all', label: t('common.all') },
                      { id: 'native', label: t('plugins.tierNative') },
                      { id: 'declarative', label: t('plugins.tierDeclarative') },
                      { id: 'iframe', label: t('plugins.tierIframe') },
                    ] as const
                  ).map((tab) => (
                    <button
                      key={tab.id}
                      type="button"
                      onClick={() => setTierFilter(tab.id)}
                      className={`rounded-md px-2.5 py-1 transition-all ${
                        tierFilter === tab.id
                          ? 'bg-panel text-ink font-medium shadow-sm'
                          : 'text-ink-muted hover:text-ink'
                      }`}
                    >
                      {tab.label}
                    </button>
                  ))}
                </div>
              </div>

              <div className="grid gap-3 md:grid-cols-2">
                {filteredSlots.map((item) => {
                  const meta = tierMeta(item.tier);
                  const shape = SLOT_SHAPES[item.slot as SlotID] ?? 'list';
                  const slotLabel = SLOT_LABELS[item.slot as SlotID] ?? item.slot;
                  return (
                    <div
                      key={item.id}
                      className="rounded-xl border border-hairline bg-elevated p-4 space-y-2.5"
                    >
                      <div className="flex items-start justify-between gap-2">
                        <div className="min-w-0">
                          <h3 className="text-sm font-medium text-ink truncate">
                            {item.title || item.id}
                          </h3>
                          <p className="font-mono text-xs text-ink-muted truncate">
                            {item.pluginId}
                          </p>
                        </div>
                        <Badge variant={meta.variant} className="gap-1 shrink-0">
                          {meta.icon}
                          {meta.label}
                        </Badge>
                      </div>

                      <div className="flex items-center justify-between gap-2 border-t border-hairline pt-2 text-xs text-ink-muted">
                        <span className="truncate" title={slotLabel}>
                          {t('plugins.slotLocation')}:{' '}
                          <code className="font-mono text-ink-secondary">{item.slot}</code>
                        </span>
                        <span className="font-mono shrink-0">{shape}</span>
                      </div>
                    </div>
                  );
                })}
              </div>
            </section>
          )}
        </div>
      </div>
    </div>
  );
};
