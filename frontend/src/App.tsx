import React, { useCallback, useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { WifiOff, RefreshCw } from 'lucide-react';
import { isMacDesktop, owlApi, subscribeOwlEvents } from './api/client';
import { useOwlStore } from './store/useOwlStore';
import { applyThemeToDocument } from './utils/themeEngine';
import { useSlotEntries } from './slots/registry';
import { SandboxedIframeView } from './slots/SlotHost';
import { AppRail } from './components/AppRail';
import { SessionSidebar } from './components/SessionSidebar';
import { DetailsPanel } from './components/DetailsPanel';
import { ResizeHandle } from './components/ResizeHandle';
import { StatusBar } from './components/StatusBar';
import { NotificationCenterHost } from './components/NotificationCenterHost';
import { ModalHost } from './components/ModalHost';
import { GlobalSearchModal } from './components/GlobalSearchModal';
import { FilePreviewModal } from './components/FilePreviewModal';
import { LANRoomModal } from './components/LANRoomModal';
import { RemoteHostModal } from './components/RemoteHostModal';
import { ChatWorkspace } from './views/ChatWorkspace';
import { MemoryWorkbench } from './views/MemoryWorkbench';
import { SkillsAndToolsView } from './views/SkillsAndToolsView';
import { SchedulesView } from './views/SchedulesView';
import { AnalyticsView } from './views/AnalyticsView';
import { PluginsView } from './views/PluginsView';
import { SettingsView } from './views/SettingsView';

const SIDEBAR_MIN = 210;
const SIDEBAR_MAX = 440;
const SIDEBAR_DEFAULT = 272;

const DETAILS_MIN = 290;
const DETAILS_MAX = 640;
const DETAILS_DEFAULT = 380;

function readPersistedWidth(key: string, fallback: number, min: number, max: number): number {
  try {
    const raw = window.localStorage.getItem(key);
    const parsed = raw ? parseInt(raw, 10) : NaN;
    if (!Number.isNaN(parsed)) {
      return Math.min(max, Math.max(min, parsed));
    }
  } catch {
    // ignore storage failures
  }
  return fallback;
}

export const App: React.FC = () => {
  const { t } = useTranslation();
  const appInfo = useOwlStore((s) => s.appInfo);
  const bootstrap = useOwlStore((s) => s.bootstrap);
  const handleBusEvent = useOwlStore((s) => s.handleBusEvent);
  const setSseConnected = useOwlStore((s) => s.setSseConnected);
  const activeAppView = useOwlStore((s) => s.activeAppView);
  const activePluginAppId = useOwlStore((s) => s.activePluginAppId);
  const setActiveAppView = useOwlStore((s) => s.setActiveAppView);
  const startDraftSession = useOwlStore((s) => s.startDraftSession);
  const setGlobalSearchOpen = useOwlStore((s) => s.setGlobalSearchOpen);
  const rightPanelOpen = useOwlStore((s) => s.rightPanelOpen);
  const backendOnline = useOwlStore((s) => s.backendOnline);
  const offlineError = useOwlStore((s) => s.offlineError);
  const theme = useOwlStore((s) => s.theme);
  const activeThemeId = useOwlStore((s) => s.activeThemeId);
  const pluginThemes = useOwlStore((s) => s.pluginThemes);
  const customThemeCSS = useOwlStore((s) => s.customThemeCSS);
  const fontScale = useOwlStore((s) => s.fontScale);

  const [sidebarWidth, setSidebarWidth] = useState<number>(() =>
    readPersistedWidth('owl.sidebarWidth', SIDEBAR_DEFAULT, SIDEBAR_MIN, SIDEBAR_MAX)
  );
  const [detailsWidth, setDetailsWidth] = useState<number>(() =>
    readPersistedWidth('owl.detailsWidth', DETAILS_DEFAULT, DETAILS_MIN, DETAILS_MAX)
  );

  const handleResizeSidebar = useCallback((deltaX: number) => {
    setSidebarWidth((prev) => {
      const next = Math.round(Math.min(SIDEBAR_MAX, Math.max(SIDEBAR_MIN, prev + deltaX)));
      try {
        window.localStorage.setItem('owl.sidebarWidth', String(next));
      } catch {
        // ignore
      }
      return next;
    });
  }, []);

  const handleResizeDetails = useCallback((deltaX: number) => {
    setDetailsWidth((prev) => {
      const next = Math.round(Math.min(DETAILS_MAX, Math.max(DETAILS_MIN, prev + deltaX)));
      try {
        window.localStorage.setItem('owl.detailsWidth', String(next));
      } catch {
        // ignore
      }
      return next;
    });
  }, []);

  const macDesktop = isMacDesktop();

  const sidebarPluginApps = useSlotEntries('sidebar.apps').filter(
    (entry) => entry.tier === 'iframe' && entry.iframe
  );

  // Sync active theme (built-in or plugin theme + custom CSS) & font scale to <html> and native window chrome
  useEffect(() => {
    const applied = applyThemeToDocument({
      themeId: activeThemeId,
      fallbackBase: theme,
      pluginThemes,
      customCSS: customThemeCSS,
    });
    void owlApi.setWindowTheme(applied.effectiveBase);
  }, [activeThemeId, theme, pluginThemes, customThemeCSS]);

  useEffect(() => {
    document.documentElement.setAttribute('data-font-scale', fontScale);
  }, [fontScale]);

  useEffect(() => {
    const ua = typeof navigator !== 'undefined' ? navigator.userAgent.toLowerCase() : '';
    const plat = typeof navigator !== 'undefined' ? (navigator.platform || '').toLowerCase() : '';
    const detected =
      plat.includes('mac') || ua.includes('macintosh')
        ? 'darwin'
        : plat.includes('win') || ua.includes('windows')
        ? 'windows'
        : 'linux';
    document.documentElement.setAttribute('data-os', detected);
  }, []);

  // Global keyboard shortcut: Cmd/Ctrl + Shift + F opens cross-session Global Search
  useEffect(() => {
    const onGlobalKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.shiftKey && e.key.toLowerCase() === 'f') {
        e.preventDefault();
        setGlobalSearchOpen(true);
      }
    };
    window.addEventListener('keydown', onGlobalKeyDown);
    return () => window.removeEventListener('keydown', onGlobalKeyDown);
  }, [setGlobalSearchOpen]);

  // Initial state hydration + real-time SSE EventBus subscription + native Wails tray navigation events
  useEffect(() => {
    void bootstrap();
    const unsubscribe = subscribeOwlEvents({
      onEvent: handleBusEvent,
      onStatusChange: setSseConnected,
    });
    const unsubNav = window.wails?.Events?.On?.('owl:navigate', (raw: unknown) => {
      const payload =
        raw && typeof raw === 'object' && 'data' in raw
          ? (raw as { data?: unknown }).data
          : raw;
      const target = Array.isArray(payload) ? String(payload[0] ?? '') : String(payload ?? '');
      if (target === 'new_chat') {
        startDraftSession({ mode: 'chat' });
      } else if (
        target === 'workbench' ||
        target === 'memory' ||
        target === 'skills' ||
        target === 'schedules' ||
        target === 'analytics' ||
        target === 'plugins' ||
        target === 'settings'
      ) {
        setActiveAppView(target);
      }
    });
    return () => {
      unsubscribe();
      unsubNav?.();
    };
  }, [bootstrap, handleBusEvent, setSseConnected, setActiveAppView, startDraftSession]);

  return (
    <div className="flex h-screen w-screen flex-col overflow-hidden bg-canvas text-ink">
      {/* Dedicated macOS Unified Window Titlebar (theme-matched, 100% natively draggable, double-click to maximize/zoom non-fullscreen) */}
      {macDesktop && (
        <div
          onDoubleClick={() => void owlApi.toggleWindowMaximize()}
          className="owl-drag-region flex h-[38px] w-full shrink-0 items-center justify-center border-b border-hairline bg-rail select-none"
        >
          <span className="pointer-events-none text-xs font-medium tracking-wide text-ink-secondary">
            {appInfo?.app_name ?? 'Owl'}
          </span>
        </div>
      )}

      {/* Offline recovery banner (shown gracefully in standalone Vite dev mode if Go backend isn't running) */}
      {!backendOnline && offlineError && (
        <div className="flex items-center justify-between gap-3 border-b border-amber-500/35 bg-amber-500/12 px-4 py-1.5 text-xs text-amber-800 dark:text-amber-200">
          <div className="flex items-center gap-2">
            <WifiOff className="h-3.5 w-3.5 shrink-0" />
            <span>{offlineError}</span>
          </div>
          <button
            type="button"
            onClick={() => void bootstrap()}
            className="inline-flex items-center gap-1 rounded border border-amber-600/35 px-2.5 py-0.5 text-xs hover:bg-amber-500/20 dark:border-amber-400/30"
          >
            <RefreshCw className="h-3 w-3" />
            {t('common.retryConnection')}
          </button>
        </div>
      )}

      {/* Main horizontal workspace */}
      <div className="flex flex-1 min-h-0 overflow-hidden">
        <AppRail />

        {/* Primary viewport with Keep-Alive mounting & unified entrance motion */}
        <div className="relative flex flex-1 min-w-0 overflow-hidden">
          {/* 1. Workbench: Resizable SessionSidebar + ChatWorkspace + Resizable DetailsPanel */}
          <div
            className={`flex flex-1 min-w-0 overflow-hidden ${
              activeAppView === 'workbench' && !activePluginAppId ? 'owl-view-enter' : 'hidden'
            }`}
          >
            <SessionSidebar width={sidebarWidth} />
            <ResizeHandle
              direction="right"
              onResize={handleResizeSidebar}
              ariaLabel="Resize sessions sidebar"
            />
            <ChatWorkspace />
            {rightPanelOpen && (
              <>
                <ResizeHandle
                  direction="left"
                  onResize={handleResizeDetails}
                  ariaLabel="Resize details panel"
                />
                <DetailsPanel width={detailsWidth} />
              </>
            )}
          </div>

          {/* 2. Memory Workbench */}
          <div
            className={`flex flex-1 min-w-0 overflow-hidden ${
              activeAppView === 'memory' && !activePluginAppId ? 'owl-view-enter' : 'hidden'
            }`}
          >
            <MemoryWorkbench />
          </div>

          {/* 3. Unified Skills, MCP & Tools Hub */}
          <div
            className={`flex flex-1 min-w-0 overflow-hidden ${
              activeAppView === 'skills' && !activePluginAppId ? 'owl-view-enter' : 'hidden'
            }`}
          >
            <SkillsAndToolsView />
          </div>

          {/* 4. Scheduled Tasks (Manual & Agent-Managed) */}
          <div
            className={`flex flex-1 min-w-0 overflow-hidden ${
              activeAppView === 'schedules' && !activePluginAppId ? 'owl-view-enter' : 'hidden'
            }`}
          >
            <SchedulesView />
          </div>

          {/* 5. Built-in Model & Token Usage Analytics */}
          <div
            className={`flex flex-1 min-w-0 overflow-hidden ${
              activeAppView === 'analytics' && !activePluginAppId ? 'owl-view-enter' : 'hidden'
            }`}
          >
            <AnalyticsView />
          </div>

          {/* 6. Plugins & UI Slot Registry */}
          <div
            className={`flex flex-1 min-w-0 overflow-hidden ${
              activeAppView === 'plugins' && !activePluginAppId ? 'owl-view-enter' : 'hidden'
            }`}
          >
            <PluginsView />
          </div>

          {/* 7. Settings & Diagnostics Center */}
          <div
            className={`flex flex-1 min-w-0 overflow-hidden ${
              activeAppView === 'settings' && !activePluginAppId ? 'owl-view-enter' : 'hidden'
            }`}
          >
            <SettingsView />
          </div>

          {/* 8. Keep-Alive L3 Sandboxed iframe micro-apps mounted into sidebar.apps */}
          {sidebarPluginApps.map((reg) => (
            <div
              key={reg.id}
              className={`flex flex-1 min-w-0 overflow-hidden ${
                activePluginAppId === reg.id ? 'owl-view-enter' : 'hidden'
              }`}
            >
              <SandboxedIframeView reg={reg} visible={activePluginAppId === reg.id} />
            </div>
          ))}
        </div>
      </div>

      {/* Bottom status bar */}
      <StatusBar />

      {/* Host-managed top-level overlays (shared by Owl UI and window.AgentSDK.ui) */}
      <GlobalSearchModal />
      <FilePreviewModal />
      <LANRoomModal />
      <RemoteHostModal />
      <NotificationCenterHost />
      <ModalHost />
    </div>
  );
};

export default App;
