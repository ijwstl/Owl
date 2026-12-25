import React, { useEffect } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Bot,
  Cpu,
  Monitor,
  Radio,
  SlidersHorizontal,
  ArrowLeftRight,
  FileSearch,
  Lock,
  Info,
} from 'lucide-react';
import { LOCAL_HOST_ID } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import { useSlotEntries } from '../slots/registry';
import { SlotHost } from '../slots/SlotHost';
import { ModelsSettingsTab } from './settings/ModelsSettingsTab';
import { AgentRuntimesTab } from './settings/AgentRuntimesTab';
import { ChannelsSettingsTab } from './settings/ChannelsSettingsTab';
import { RemoteHostsTab } from './settings/RemoteHostsTab';
import { RuntimeSettingsTab } from './settings/RuntimeSettingsTab';
import { PortabilityTab } from './settings/PortabilityTab';
import { DiagnosticsTab } from './settings/DiagnosticsTab';

type BuiltinSettingsTab =
  | 'models'
  | 'agent_runtimes'
  | 'channels'
  | 'remote_hosts'
  | 'runtime'
  | 'portability'
  | 'diagnostics';

export const SettingsView: React.FC = () => {
  const { t } = useTranslation();
  const appInfo = useOwlStore((s) => s.appInfo);
  const config = useOwlStore((s) => s.config);
  const activeHostId = useOwlStore((s) => s.activeHostId);
  const remoteHosts = useOwlStore((s) => s.remoteHosts);
  const switchActiveHost = useOwlStore((s) => s.switchActiveHost);
  const activeTab = useOwlStore((s) => s.settingsTab);
  const setActiveTab = useOwlStore((s) => s.setSettingsTab);
  const activeRemoteHost =
    activeHostId !== LOCAL_HOST_ID
      ? remoteHosts.find((h) => h.id === activeHostId) ?? null
      : null;

  // Only surface renderable plugin settings pages (iframe / declarative), excluding native
  // metadata-only registrations such as `builtin.settings.core`.
  const pluginSettingPages = useSlotEntries('settings.pages').filter(
    (entry) =>
      (entry.tier === 'iframe' && Boolean(entry.iframe)) ||
      (entry.tier === 'declarative' && Boolean(entry.declarative))
  );
  const lockedCount = config?.locked_paths?.length ?? 0;

  const builtinTabs: Array<{ id: BuiltinSettingsTab; label: string; icon: React.ReactNode }> = [
    {
      id: 'runtime',
      label: t('settings.tabRuntime'),
      icon: <SlidersHorizontal className="h-4 w-4" />,
    },
    { id: 'models', label: t('settings.tabModels'), icon: <Cpu className="h-4 w-4" /> },
    {
      id: 'agent_runtimes',
      label: t('settings.tabAgentRuntimes'),
      icon: <Bot className="h-4 w-4" />,
    },
    { id: 'channels', label: t('settings.tabChannels'), icon: <Radio className="h-4 w-4" /> },
    {
      id: 'remote_hosts',
      label: t('settings.tabRemoteHosts'),
      icon: <Monitor className="h-4 w-4" />,
    },
    {
      id: 'portability',
      label: t('settings.tabPortability'),
      icon: <ArrowLeftRight className="h-4 w-4" />,
    },
    {
      id: 'diagnostics',
      label: t('settings.tabDiagnostics'),
      icon: <FileSearch className="h-4 w-4" />,
    },
  ];

  const isBuiltin = (tab: string): tab is BuiltinSettingsTab =>
    builtinTabs.some((item) => item.id === tab);

  useEffect(() => {
    if (!isBuiltin(activeTab) && !pluginSettingPages.some((p) => p.id === activeTab)) {
      setActiveTab('runtime');
    }
  }, [activeTab, pluginSettingPages, setActiveTab]);

  return (
    <div className="flex h-full w-full overflow-hidden bg-canvas">
      {/* Left settings navigation */}
      <aside className="w-60 shrink-0 border-r border-hairline bg-sidebar p-3.5 flex flex-col justify-between">
        <div className="space-y-1">
          <div className="px-2.5 py-2 mb-1">
            <h2 className="text-base font-semibold text-ink">{t('settings.title')}</h2>
            <p className="text-xs text-ink-muted mt-0.5">
              {appInfo?.app_name ?? 'Owl'} {appInfo?.app_version ?? 'v0.1.0'}
            </p>
          </div>

          {builtinTabs.map((tab) => {
            const active = activeTab === tab.id;
            return (
              <button
                key={tab.id}
                type="button"
                onClick={() => setActiveTab(tab.id)}
                className={`w-full flex items-center gap-2.5 rounded-lg px-3 py-2 text-sm font-medium transition-colors ${
                  active
                    ? 'bg-active text-ink'
                    : 'text-ink-secondary hover:bg-hover hover:text-ink'
                }`}
              >
                {tab.icon}
                <span>{tab.label}</span>
              </button>
            );
          })}

          {pluginSettingPages.length > 0 && (
            <div className="pt-3 mt-3 border-t border-hairline space-y-1">
              {pluginSettingPages.map((reg) => {
                const title = reg.iframe?.title || reg.declarative?.label || reg.id;
                const active = activeTab === reg.id;
                return (
                  <button
                    key={reg.id}
                    type="button"
                    onClick={() => setActiveTab(reg.id)}
                    className={`w-full flex items-center gap-2 rounded-lg px-3 py-2 text-sm font-medium transition-colors ${
                      active
                        ? 'bg-active text-ink'
                        : 'text-ink-secondary hover:bg-hover hover:text-ink'
                    }`}
                  >
                    <span className="truncate">{title}</span>
                  </button>
                );
              })}
            </div>
          )}
        </div>

        <div className="rounded-xl border border-hairline bg-elevated/60 p-3 text-xs text-ink-muted space-y-1.5">
          <div className="flex items-center gap-1.5 text-ink-secondary font-medium">
            <Info className="h-3.5 w-3.5" />
            <span>{appInfo?.app_name ?? 'Owl'}</span>
          </div>
          <div className="font-mono text-xs">{config?.auth.provider ?? 'local'}</div>
          {lockedCount > 0 && (
            <div className="flex items-center gap-1.5 text-amber-400">
              <Lock className="h-3.5 w-3.5" />
              <span>
                {t('common.lockedByEnterprise')} ({lockedCount})
              </span>
            </div>
          )}
        </div>
      </aside>

      {/* Main settings content */}
      <main className="flex-1 overflow-y-auto p-6">
        <div
          key={`${activeHostId}:${activeTab}`}
          className={`owl-view-enter ${
            activeTab === 'diagnostics' ? 'mx-auto max-w-6xl' : 'mx-auto max-w-4xl'
          }`}
        >
          {activeRemoteHost && activeTab !== 'remote_hosts' && (
            <div className="mb-4 flex items-center justify-between gap-3 rounded-xl border border-amber-500/35 bg-amber-500/10 px-4 py-2.5 text-xs text-amber-800 dark:text-amber-200">
              <div className="flex items-center gap-2 min-w-0">
                <Monitor className="h-4 w-4 shrink-0 text-amber-500" />
                <span className="truncate font-medium">
                  {t('hosts.remoteSettingsBanner', { name: activeRemoteHost.name })}
                </span>
              </div>
              <button
                type="button"
                onClick={() => void switchActiveHost(LOCAL_HOST_ID)}
                className="shrink-0 rounded-lg border border-amber-500/40 bg-canvas/80 px-2.5 py-1 text-xs font-medium text-ink hover:bg-canvas transition-colors"
              >
                {t('hosts.switchBackLocalSettings')}
              </button>
            </div>
          )}
          {activeTab === 'models' && <ModelsSettingsTab />}
          {activeTab === 'agent_runtimes' && <AgentRuntimesTab />}
          {activeTab === 'channels' && <ChannelsSettingsTab />}
          {activeTab === 'remote_hosts' && <RemoteHostsTab />}
          {activeTab === 'runtime' && <RuntimeSettingsTab />}
          {activeTab === 'portability' && <PortabilityTab />}
          {activeTab === 'diagnostics' && <DiagnosticsTab />}
          {!isBuiltin(activeTab) && (
            <div className="h-[640px] rounded-xl border border-hairline overflow-hidden">
              <SlotHost slotId="settings.pages" activeKey={activeTab} />
            </div>
          )}
        </div>
      </main>
    </div>
  );
};
