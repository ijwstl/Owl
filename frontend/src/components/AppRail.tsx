import React from 'react';
import { useTranslation } from 'react-i18next';
import {
  MessageSquare,
  Brain,
  Blocks,
  CalendarClock,
  BarChart3,
  Puzzle,
  Settings,
  Sun,
  Moon,
  Wifi,
  WifiOff,
} from 'lucide-react';
import { useOwlStore } from '../store/useOwlStore';
import { useSlotEntries } from '../slots/registry';
import type { AppView } from '../types/owl';

export const AppRail: React.FC = () => {
  const { t } = useTranslation();
  const appInfo = useOwlStore((s) => s.appInfo);
  const activeAppView = useOwlStore((s) => s.activeAppView);
  const activePluginAppId = useOwlStore((s) => s.activePluginAppId);
  const setActiveAppView = useOwlStore((s) => s.setActiveAppView);
  const setActivePluginAppId = useOwlStore((s) => s.setActivePluginAppId);
  const memoryCandidates = useOwlStore((s) => s.memoryCandidates);
  const pendingApprovals = useOwlStore((s) => s.pendingApprovals);
  const theme = useOwlStore((s) => s.theme);
  const toggleTheme = useOwlStore((s) => s.toggleTheme);
  const sseConnected = useOwlStore((s) => s.sseConnected);
  const backendOnline = useOwlStore((s) => s.backendOnline);

  const sidebarSlots = useSlotEntries('sidebar.apps').filter(
    (entry) => entry.tier === 'iframe' && entry.iframe
  );

  const pendingMemoryCount = memoryCandidates.filter((c) => c.status === 'pending').length;
  const pendingApprovalCount = pendingApprovals.filter((a) => a.status === 'pending').length;

  const navItems: Array<{
    id: AppView;
    label: string;
    icon: React.ReactNode;
    badge?: number;
    badgeTone?: 'amber' | 'rose';
  }> = [
    {
      id: 'workbench',
      label: t('nav.workbench'),
      icon: <MessageSquare className="h-[19px] w-[19px]" />,
      badge: pendingApprovalCount > 0 ? pendingApprovalCount : undefined,
      badgeTone: 'rose',
    },
    {
      id: 'memory',
      label: t('nav.memory'),
      icon: <Brain className="h-[19px] w-[19px]" />,
      badge: pendingMemoryCount > 0 ? pendingMemoryCount : undefined,
      badgeTone: 'amber',
    },
    {
      id: 'skills',
      label: t('nav.skillsTools'),
      icon: <Blocks className="h-[19px] w-[19px]" />,
    },
    {
      id: 'schedules',
      label: t('nav.schedules'),
      icon: <CalendarClock className="h-[19px] w-[19px]" />,
    },
    {
      id: 'analytics',
      label: t('nav.analytics'),
      icon: <BarChart3 className="h-[19px] w-[19px]" />,
    },
    {
      id: 'plugins',
      label: t('nav.plugins'),
      icon: <Puzzle className="h-[19px] w-[19px]" />,
    },
  ];

  const settingsActive = activeAppView === 'settings' && !activePluginAppId;

  return (
    <aside className="flex h-full w-14 shrink-0 flex-col items-center justify-between border-r border-hairline bg-rail py-3 select-none">
      <div className="flex flex-col items-center gap-1.5 w-full px-1.5">
        {/* Owl Brand Icon */}
        <button
          type="button"
          onClick={() => setActiveAppView('workbench')}
          title={`${appInfo?.app_name ?? 'Owl'} ${appInfo?.app_version ?? ''}`}
          className="mb-2 flex h-9 w-9 items-center justify-center overflow-hidden rounded-xl shadow-sm ring-1 ring-black/10 dark:ring-white/15 hover:opacity-90 transition-opacity"
        >
          <img
            src="/owl-icon.png"
            alt={appInfo?.app_name ?? 'Owl'}
            draggable={false}
            className="h-full w-full object-cover"
          />
        </button>

        {navItems.map((item) => {
          const active = activeAppView === item.id && !activePluginAppId;
          return (
            <button
              key={item.id}
              type="button"
              onClick={() => setActiveAppView(item.id)}
              title={item.label}
              aria-label={item.label}
              className={`relative flex h-10 w-10 items-center justify-center rounded-lg transition-colors ${
                active
                  ? 'bg-active text-ink'
                  : 'text-ink-muted hover:text-ink hover:bg-hover'
              }`}
            >
              {active && (
                <span className="absolute -left-1.5 top-2.5 bottom-2.5 w-[2.5px] rounded-r-full bg-ink" />
              )}
              {item.icon}
              {item.badge !== undefined && (
                <span
                  className={`absolute -top-0.5 -right-0.5 flex h-4 min-w-[16px] items-center justify-center rounded-full px-1 text-[10px] font-semibold text-white shadow ${
                    item.badgeTone === 'rose' ? 'bg-rose-500' : 'bg-amber-500'
                  }`}
                >
                  {item.badge > 99 ? '99+' : item.badge}
                </span>
              )}
            </button>
          );
        })}

        {sidebarSlots.length > 0 && (
          <>
            <div className="my-1.5 w-6 border-t border-hairline" />
            {sidebarSlots.map((slot) => {
              const active = activePluginAppId === slot.id;
              return (
                <button
                  key={slot.id}
                  type="button"
                  onClick={() => setActivePluginAppId(slot.id)}
                  title={slot.iframe?.title ?? slot.id}
                  className={`relative flex h-9 w-9 items-center justify-center rounded-lg text-xs font-mono font-semibold transition-colors ${
                    active
                      ? 'bg-active text-ink'
                      : 'text-ink-muted hover:text-ink hover:bg-hover'
                  }`}
                >
                  {(slot.iframe?.title || 'P').slice(0, 2)}
                </button>
              );
            })}
          </>
        )}
      </div>

      {/* Bottom utilities: connection indicator, theme toggle, and Settings anchored at the very bottom */}
      <div className="flex flex-col items-center gap-1.5 w-full px-1.5">
        <div
          title={
            !backendOnline
              ? t('common.offline')
              : sseConnected
              ? t('common.online')
              : t('common.reconnecting')
          }
          className="flex h-8 w-8 items-center justify-center rounded-lg text-ink-muted"
        >
          {backendOnline && sseConnected ? (
            <Wifi className="h-3.5 w-3.5 text-emerald-500" />
          ) : backendOnline ? (
            <Wifi className="h-3.5 w-3.5 text-amber-400 animate-pulse" />
          ) : (
            <WifiOff className="h-3.5 w-3.5 text-rose-400" />
          )}
        </div>

        <button
          type="button"
          onClick={toggleTheme}
          title={theme === 'dark' ? t('nav.switchToLight') : t('nav.switchToDark')}
          aria-label={theme === 'dark' ? t('nav.switchToLight') : t('nav.switchToDark')}
          className="flex h-10 w-10 items-center justify-center rounded-lg text-ink-muted hover:text-ink hover:bg-hover transition-colors"
        >
          {theme === 'dark' ? (
            <Sun className="h-[18px] w-[18px]" />
          ) : (
            <Moon className="h-[18px] w-[18px]" />
          )}
        </button>

        <button
          type="button"
          onClick={() => setActiveAppView('settings')}
          title={t('nav.settings')}
          aria-label={t('nav.settings')}
          className={`relative flex h-10 w-10 items-center justify-center rounded-lg transition-colors ${
            settingsActive
              ? 'bg-active text-ink'
              : 'text-ink-muted hover:text-ink hover:bg-hover'
          }`}
        >
          {settingsActive && (
            <span className="absolute -left-1.5 top-2.5 bottom-2.5 w-[2.5px] rounded-r-full bg-ink" />
          )}
          <Settings className="h-[19px] w-[19px]" />
        </button>
      </div>
    </aside>
  );
};
