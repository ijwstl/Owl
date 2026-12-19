import React, { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Check, ChevronDown, Lock, ShieldAlert, Sparkles } from 'lucide-react';
import { useOwlStore } from '../store/useOwlStore';
import type { SessionApprovalPolicy } from '../types/owl';
import { Popover, PopoverContent, PopoverTrigger } from './ui/popover';

interface ApprovalModePopoverProps {
  sessionId?: string | null;
  policy?: SessionApprovalPolicy;
  onSelectDraftPolicy?: (policy: SessionApprovalPolicy) => void;
}

export const ApprovalModePopover: React.FC<ApprovalModePopoverProps> = ({
  sessionId,
  policy = 'default',
  onSelectDraftPolicy,
}) => {
  const { t } = useTranslation();
  const setSessionApprovalPolicy = useOwlStore((s) => s.setSessionApprovalPolicy);
  const [open, setOpen] = useState(false);

  const normalized: SessionApprovalPolicy =
    policy === 'smart' || policy === 'allow_all' ? policy : 'default';

  const options: Array<{
    value: SessionApprovalPolicy;
    label: string;
    desc: string;
    icon: React.ReactNode;
    activeColor?: string;
  }> = [
    {
      value: 'default',
      label: t('chat.approvalModeDefault'),
      desc: t('chat.approvalModeDefaultDesc'),
      icon: <Lock className="h-3.5 w-3.5 shrink-0" />,
    },
    {
      value: 'smart',
      label: t('chat.approvalModeSmart'),
      desc: t('chat.approvalModeSmartDesc'),
      icon: <Sparkles className="h-3.5 w-3.5 shrink-0" />,
      activeColor: 'text-emerald-500 dark:text-emerald-400',
    },
    {
      value: 'allow_all',
      label: t('chat.approvalModeAllowAll'),
      desc: t('chat.approvalModeAllowAllDesc'),
      icon: <ShieldAlert className="h-3.5 w-3.5 shrink-0" />,
      activeColor: 'text-amber-500 dark:text-amber-400',
    },
  ];

  const current = options.find((o) => o.value === normalized) ?? options[0];

  const handleSelect = async (next: SessionApprovalPolicy) => {
    setOpen(false);
    if (next === normalized) return;
    if (onSelectDraftPolicy) {
      onSelectDraftPolicy(next);
      return;
    }
    if (!sessionId) return;
    await setSessionApprovalPolicy(sessionId, next);
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          title={current.desc}
          className={`inline-flex items-center gap-1.5 rounded-lg px-2 py-1 text-xs hover:bg-hover transition-colors ${
            current.activeColor ?? 'text-ink-secondary hover:text-ink'
          }`}
        >
          {current.icon}
          <span className="font-medium">{current.label}</span>
          <ChevronDown className="h-3 w-3 opacity-70 shrink-0" />
        </button>
      </PopoverTrigger>

      <PopoverContent side="top" align="end" className="w-[300px] p-1.5">
        <div className="space-y-0.5">
          {options.map((opt) => {
            const selected = opt.value === normalized;
            return (
              <button
                key={opt.value}
                type="button"
                onClick={() => void handleSelect(opt.value)}
                className={`flex w-full items-start gap-2.5 rounded-lg px-2.5 py-2 text-left transition-colors ${
                  selected
                    ? 'bg-active text-ink'
                    : 'text-ink-secondary hover:bg-hover hover:text-ink'
                }`}
              >
                <span className={`mt-0.5 ${opt.activeColor ?? 'text-ink-muted'}`}>{opt.icon}</span>
                <div className="min-w-0 flex-1">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-xs font-medium text-ink">{opt.label}</span>
                    {selected && <Check className="h-3.5 w-3.5 shrink-0 text-ink" />}
                  </div>
                  <p className="mt-0.5 text-[11px] leading-snug text-ink-muted">{opt.desc}</p>
                </div>
              </button>
            );
          })}
        </div>
      </PopoverContent>
    </Popover>
  );
};
