import React, { useEffect, useMemo, useRef, useState } from 'react';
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
} from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import { useSlotEntries } from '../slots/registry';
import type { AppView } from '../types/owl';

type PrimaryNavId = 'workbench' | 'schedules' | 'skills' | 'memory' | 'plugins';

const DEFAULT_NAV_ORDER: PrimaryNavId[] = [
  'workbench',
  'schedules',
  'skills',
  'memory',
  'plugins',
];

const NAV_ORDER_STORAGE_KEY = 'owl.appRailOrder.v2';
const LONG_PRESS_MS = 220;
const DEVTOOLS_CLICK_THRESHOLD = 5;
const DEVTOOLS_CLICK_WINDOW_MS = 1600;

function readPersistedNavOrder(): PrimaryNavId[] {
  try {
    const raw = window.localStorage.getItem(NAV_ORDER_STORAGE_KEY);
    if (!raw) return DEFAULT_NAV_ORDER;
    const parsed = JSON.parse(raw) as unknown;
    if (!Array.isArray(parsed)) return DEFAULT_NAV_ORDER;
    const validSet = new Set<PrimaryNavId>(DEFAULT_NAV_ORDER);
    const cleaned = parsed.filter(
      (id): id is PrimaryNavId => typeof id === 'string' && validSet.has(id as PrimaryNavId)
    );
    const unique: PrimaryNavId[] = [];
    for (const id of cleaned) {
      if (!unique.includes(id)) unique.push(id);
    }
    for (const id of DEFAULT_NAV_ORDER) {
      if (!unique.includes(id)) unique.push(id);
    }
    return unique;
  } catch {
    return DEFAULT_NAV_ORDER;
  }
}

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
  const pushToast = useOwlStore((s) => s.pushToast);

  const [navOrder, setNavOrder] = useState<PrimaryNavId[]>(() => readPersistedNavOrder());
  const [draggingId, setDraggingId] = useState<PrimaryNavId | null>(null);
  const [hoverTargetId, setHoverTargetId] = useState<PrimaryNavId | null>(null);

  const longPressTimerRef = useRef<number | null>(null);
  const pressOriginRef = useRef<{ x: number; y: number; id: PrimaryNavId } | null>(null);
  const suppressNextClickRef = useRef(false);
  const itemRefs = useRef<Record<string, HTMLButtonElement | null>>({});
  const logoClickTimesRef = useRef<number[]>([]);

  const sidebarSlots = useSlotEntries('sidebar.apps').filter(
    (entry) => entry.tier === 'iframe' && entry.iframe
  );

  const pendingMemoryCount = memoryCandidates.filter((c) => c.status === 'pending').length;
  const pendingApprovalCount = pendingApprovals.filter((a) => a.status === 'pending').length;

  const navCatalog = useMemo<
    Record<
      PrimaryNavId,
      {
        id: AppView;
        label: string;
        icon: React.ReactNode;
        badge?: number;
        badgeTone?: 'amber' | 'rose';
      }
    >
  >(
    () => ({
      workbench: {
        id: 'workbench',
        label: t('nav.workbench'),
        icon: <MessageSquare className="h-[19px] w-[19px]" />,
        badge: pendingApprovalCount > 0 ? pendingApprovalCount : undefined,
        badgeTone: 'rose',
      },
      schedules: {
        id: 'schedules',
        label: t('nav.schedules'),
        icon: <CalendarClock className="h-[19px] w-[19px]" />,
      },
      skills: {
        id: 'skills',
        label: t('nav.skillsTools'),
        icon: <Blocks className="h-[19px] w-[19px]" />,
      },
      memory: {
        id: 'memory',
        label: t('nav.memory'),
        icon: <Brain className="h-[19px] w-[19px]" />,
        badge: pendingMemoryCount > 0 ? pendingMemoryCount : undefined,
        badgeTone: 'amber',
      },
      plugins: {
        id: 'plugins',
        label: t('nav.plugins'),
        icon: <Puzzle className="h-[19px] w-[19px]" />,
      },
    }),
    [t, pendingApprovalCount, pendingMemoryCount]
  );

  const cancelLongPress = () => {
    if (longPressTimerRef.current !== null) {
      window.clearTimeout(longPressTimerRef.current);
      longPressTimerRef.current = null;
    }
    pressOriginRef.current = null;
  };

  useEffect(() => {
    return () => cancelLongPress();
  }, []);

  useEffect(() => {
    if (!draggingId) return;

    document.body.style.cursor = 'grabbing';
    document.body.style.userSelect = 'none';

    const handleWindowPointerMove = (e: PointerEvent) => {
      // Determine which nav button the pointer is currently over vertically
      let closestId: PrimaryNavId | null = null;
      let closestDist = Infinity;
      for (const id of navOrder) {
        const el = itemRefs.current[id];
        if (!el) continue;
        const rect = el.getBoundingClientRect();
        const midY = rect.top + rect.height / 2;
        const dist = Math.abs(e.clientY - midY);
        if (dist < closestDist) {
          closestDist = dist;
          closestId = id;
        }
      }
      if (closestId && closestId !== draggingId) {
        setHoverTargetId(closestId);
        setNavOrder((prev) => {
          const fromIdx = prev.indexOf(draggingId);
          const toIdx = prev.indexOf(closestId!);
          if (fromIdx === -1 || toIdx === -1 || fromIdx === toIdx) return prev;
          const next = [...prev];
          const [moved] = next.splice(fromIdx, 1);
          next.splice(toIdx, 0, moved);
          try {
            window.localStorage.setItem(NAV_ORDER_STORAGE_KEY, JSON.stringify(next));
          } catch {
            // ignore storage errors
          }
          return next;
        });
      }
    };

    const finishDrag = () => {
      setDraggingId(null);
      setHoverTargetId(null);
      document.body.style.cursor = '';
      document.body.style.userSelect = '';
      window.setTimeout(() => {
        suppressNextClickRef.current = false;
      }, 60);
    };

    window.addEventListener('pointermove', handleWindowPointerMove);
    window.addEventListener('pointerup', finishDrag);
    window.addEventListener('pointercancel', finishDrag);
    return () => {
      window.removeEventListener('pointermove', handleWindowPointerMove);
      window.removeEventListener('pointerup', finishDrag);
      window.removeEventListener('pointercancel', finishDrag);
      document.body.style.cursor = '';
      document.body.style.userSelect = '';
    };
  }, [draggingId, navOrder]);

  const handleNavPointerDown = (id: PrimaryNavId, e: React.PointerEvent<HTMLButtonElement>) => {
    if (e.button !== 0) return;
    cancelLongPress();
    pressOriginRef.current = { x: e.clientX, y: e.clientY, id };
    longPressTimerRef.current = window.setTimeout(() => {
      longPressTimerRef.current = null;
      suppressNextClickRef.current = true;
      setDraggingId(id);
      setHoverTargetId(id);
    }, LONG_PRESS_MS);
  };

  const handleNavPointerMove = (e: React.PointerEvent<HTMLButtonElement>) => {
    if (draggingId || !pressOriginRef.current) return;
    const dx = e.clientX - pressOriginRef.current.x;
    const dy = e.clientY - pressOriginRef.current.y;
    if (Math.hypot(dx, dy) > 6) {
      cancelLongPress();
    }
  };

  const handleNavPointerUp = () => {
    cancelLongPress();
  };

  const handleLogoClick = () => {
    setActiveAppView('workbench');
    const now = Date.now();
    const recent = logoClickTimesRef.current.filter((ts) => now - ts <= DEVTOOLS_CLICK_WINDOW_MS);
    recent.push(now);
    logoClickTimesRef.current = recent;
    if (recent.length >= DEVTOOLS_CLICK_THRESHOLD) {
      logoClickTimesRef.current = [];
      void owlApi
        .openDevTools()
        .then((res) => {
          if (res.opened) {
            pushToast({ level: 'info', title: t('nav.devToolsOpened') });
          } else {
            pushToast({ level: 'info', title: t('nav.devToolsUnavailable') });
          }
        })
        .catch(() => {});
    }
  };

  const analyticsActive = activeAppView === 'analytics' && !activePluginAppId;
  const settingsActive = activeAppView === 'settings' && !activePluginAppId;

  return (
    <aside className="flex h-full w-14 shrink-0 flex-col items-center justify-between border-r border-hairline bg-rail py-3 select-none">
      <div className="flex flex-col items-center gap-1.5 w-full px-1.5">
        {/* Owl Brand Icon (rapid 5x click opens WebView DevTools) */}
        <button
          type="button"
          onClick={handleLogoClick}
          title={`${appInfo?.app_name ?? 'Owl'} ${appInfo?.app_version ?? ''}`}
          className="mb-2 flex h-9 w-9 items-center justify-center overflow-hidden rounded-xl shadow-sm ring-1 ring-black/10 dark:ring-white/15 hover:opacity-90 active:scale-95 transition-all"
        >
          <img
            src="/owl-icon.png"
            alt={appInfo?.app_name ?? 'Owl'}
            draggable={false}
            className="h-full w-full object-cover"
          />
        </button>

        {navOrder.map((navId) => {
          const item = navCatalog[navId];
          const active = activeAppView === item.id && !activePluginAppId;
          const isDragging = draggingId === navId;
          const isDropTarget = draggingId && draggingId !== navId && hoverTargetId === navId;

          return (
            <button
              key={item.id}
              ref={(el) => {
                itemRefs.current[navId] = el;
              }}
              type="button"
              onPointerDown={(e) => handleNavPointerDown(navId, e)}
              onPointerMove={handleNavPointerMove}
              onPointerUp={handleNavPointerUp}
              onPointerCancel={handleNavPointerUp}
              onClick={() => {
                if (suppressNextClickRef.current || draggingId) return;
                setActiveAppView(item.id);
              }}
              title={`${item.label} (${t('nav.longPressReorderHint')})`}
              aria-label={item.label}
              className={`relative flex h-10 w-10 items-center justify-center rounded-lg transition-all duration-150 active:scale-95 ${
                isDragging
                  ? 'scale-105 bg-active text-ink ring-2 ring-ink/50 shadow-lg cursor-grabbing z-10'
                  : isDropTarget
                  ? 'bg-hover text-ink ring-1 ring-hairline-strong'
                  : active
                  ? 'bg-active text-ink shadow-xs'
                  : 'text-ink-muted hover:text-ink hover:bg-hover'
              }`}
            >
              {active && !isDragging && (
                <span className="owl-nav-indicator absolute -left-1.5 top-2.5 bottom-2.5 w-[2.5px] rounded-r-full bg-ink" />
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

      {/* Bottom utilities: Dark/Light mode toggle, Analytics (between Dark mode & Settings), and Settings */}
      <div className="flex flex-col items-center gap-1.5 w-full px-1.5">
        {/* Theme toggle (Dark / Light mode) */}
        <button
          type="button"
          onClick={toggleTheme}
          title={theme === 'dark' ? t('nav.switchToLight') : t('nav.switchToDark')}
          aria-label={theme === 'dark' ? t('nav.switchToLight') : t('nav.switchToDark')}
          className="flex h-10 w-10 items-center justify-center rounded-lg text-ink-muted hover:text-ink hover:bg-hover transition-all duration-150 active:scale-95"
        >
          {theme === 'dark' ? (
            <Sun className="h-[18px] w-[18px]" />
          ) : (
            <Moon className="h-[18px] w-[18px]" />
          )}
        </button>

        {/* Analytics placed between Theme toggle and Settings */}
        <button
          type="button"
          onClick={() => setActiveAppView('analytics')}
          title={t('nav.analytics')}
          aria-label={t('nav.analytics')}
          className={`relative flex h-10 w-10 items-center justify-center rounded-lg transition-all duration-150 active:scale-95 ${
            analyticsActive
              ? 'bg-active text-ink'
              : 'text-ink-muted hover:text-ink hover:bg-hover'
          }`}
        >
          {analyticsActive && (
            <span className="owl-nav-indicator absolute -left-1.5 top-2.5 bottom-2.5 w-[2.5px] rounded-r-full bg-ink" />
          )}
          <BarChart3 className="h-[19px] w-[19px]" />
        </button>

        {/* Settings anchored at the bottom */}
        <button
          type="button"
          onClick={() => setActiveAppView('settings')}
          title={t('nav.settings')}
          aria-label={t('nav.settings')}
          className={`relative flex h-10 w-10 items-center justify-center rounded-lg transition-all duration-150 active:scale-95 ${
            settingsActive
              ? 'bg-active text-ink'
              : 'text-ink-muted hover:text-ink hover:bg-hover'
          }`}
        >
          {settingsActive && (
            <span className="owl-nav-indicator absolute -left-1.5 top-2.5 bottom-2.5 w-[2.5px] rounded-r-full bg-ink" />
          )}
          <Settings className="h-[19px] w-[19px]" />
        </button>
      </div>
    </aside>
  );
};
