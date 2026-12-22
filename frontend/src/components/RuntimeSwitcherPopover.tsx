import React, { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Bot,
  Check,
  ChevronDown,
  Settings2,
  Terminal,
} from 'lucide-react';
import { useOwlStore } from '../store/useOwlStore';
import { Popover, PopoverContent, PopoverTrigger } from './ui/popover';

interface RuntimeSwitcherPopoverProps {
  sessionId?: string | null;
  runtimeId?: string;
  onSelectDraftRuntime?: (runtimeId: string) => void;
  side?: 'top' | 'bottom';
}

export const RuntimeSwitcherPopover: React.FC<RuntimeSwitcherPopoverProps> = ({
  sessionId,
  runtimeId = 'owl-native',
  onSelectDraftRuntime,
  side = 'top',
}) => {
  const { t } = useTranslation();
  const agentRuntimes = useOwlStore((s) => s.agentRuntimes);
  const setSessionRuntime = useOwlStore((s) => s.setSessionRuntime);
  const openSettingsTab = useOwlStore((s) => s.openSettingsTab);
  const [open, setOpen] = useState(false);

  const normalizedId = (runtimeId || 'owl-native').trim() || 'owl-native';

  const enabledRuntimes = useMemo(() => {
    const list = agentRuntimes.filter((rt) => rt.enabled);
    if (list.length > 0) return list;
    return [
      {
        id: 'owl-native',
        name: 'Owl Native',
        kind: 'native' as const,
        enabled: true,
        builtin: true,
        command_available: true,
      },
    ];
  }, [agentRuntimes]);

  const current = useMemo(
    () =>
      agentRuntimes.find((r) => r.id === normalizedId) ??
      enabledRuntimes[0],
    [agentRuntimes, enabledRuntimes, normalizedId]
  );

  const isACP = current.kind === 'acp';

  const handleSelect = async (nextId: string) => {
    setOpen(false);
    if (nextId === normalizedId) return;
    if (onSelectDraftRuntime) {
      onSelectDraftRuntime(nextId);
      return;
    }
    if (!sessionId) return;
    await setSessionRuntime(sessionId, nextId);
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          title={t('runtimes.switcherTooltip')}
          className={`inline-flex items-center gap-1.5 rounded-lg px-2 py-1 text-xs hover:bg-hover transition-colors ${
            isACP
              ? 'text-amber-700 dark:text-amber-300 bg-amber-500/[0.08]'
              : 'text-ink-secondary hover:text-ink'
          }`}
        >
          {isACP ? (
            <Terminal className="h-3.5 w-3.5 shrink-0" />
          ) : (
            <Bot className="h-3.5 w-3.5 shrink-0" />
          )}
          <span className="font-medium max-w-[120px] truncate">{current.name}</span>
          <ChevronDown className="h-3 w-3 opacity-70 shrink-0" />
        </button>
      </PopoverTrigger>

      <PopoverContent side={side} align="start" className="w-[310px] p-1.5">
        <div className="px-2.5 py-1.5 text-[11px] font-medium text-ink-muted">
          {t('runtimes.switcherTitle')}
        </div>
        <div className="space-y-0.5 max-h-[280px] overflow-y-auto">
          {enabledRuntimes.map((rt) => {
            const selected = rt.id === normalizedId;
            const rtIsACP = rt.kind === 'acp';
            return (
              <button
                key={rt.id}
                type="button"
                onClick={() => void handleSelect(rt.id)}
                className={`flex w-full items-start gap-2.5 rounded-lg px-2.5 py-2 text-left transition-colors ${
                  selected
                    ? 'bg-active text-ink'
                    : 'text-ink-secondary hover:bg-hover hover:text-ink'
                }`}
              >
                <span className="mt-0.5 shrink-0 text-ink-muted">
                  {rtIsACP ? (
                    <Terminal className="h-3.5 w-3.5 text-amber-500" />
                  ) : (
                    <Bot className="h-3.5 w-3.5 text-ink-secondary" />
                  )}
                </span>
                <div className="min-w-0 flex-1">
                  <div className="flex items-center justify-between gap-2">
                    <div className="flex items-center gap-1.5 min-w-0">
                      <span className="text-xs font-medium text-ink truncate">{rt.name}</span>
                      <span
                        className={`inline-block h-1.5 w-1.5 rounded-full shrink-0 ${
                          rt.command_available
                            ? 'bg-emerald-500'
                            : 'bg-amber-500/80'
                        }`}
                        title={
                          rt.command_available
                            ? t('runtimes.statusAvailable')
                            : t('runtimes.statusNotFound')
                        }
                      />
                    </div>
                    {selected && <Check className="h-3.5 w-3.5 shrink-0 text-ink" />}
                  </div>
                  <p className="mt-0.5 text-[11px] leading-snug text-ink-muted truncate font-mono">
                    {rtIsACP
                      ? [rt.command, ...(rt.args ?? [])].filter(Boolean).join(' ')
                      : t('runtimes.nativeDesc')}
                  </p>
                </div>
              </button>
            );
          })}
        </div>

        <div className="mt-1.5 border-t border-hairline pt-1.5">
          <button
            type="button"
            onClick={() => {
              setOpen(false);
              openSettingsTab('agent_runtimes');
            }}
            className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-xs text-ink-secondary hover:bg-hover hover:text-ink transition-colors"
          >
            <Settings2 className="h-3.5 w-3.5" />
            <span>{t('runtimes.manageInSettings')}</span>
          </button>
        </div>
      </PopoverContent>
    </Popover>
  );
};
