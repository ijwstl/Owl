import React from 'react';
import { useTranslation } from 'react-i18next';
import { CheckCircle2, Info, AlertTriangle, XCircle, X } from 'lucide-react';
import { useOwlStore } from '../store/useOwlStore';

export const ToastHost: React.FC = () => {
  const { t } = useTranslation();
  const toasts = useOwlStore((s) => s.toasts);
  const dismissToast = useOwlStore((s) => s.dismissToast);

  if (toasts.length === 0) return null;

  return (
    <div
      className="fixed bottom-11 right-4 z-50 flex flex-col gap-2 max-w-sm pointer-events-none"
      aria-live="polite"
    >
      {toasts.map((item) => {
        const icon =
          item.level === 'success' ? (
            <CheckCircle2 className="h-4 w-4 text-emerald-400 shrink-0 mt-0.5" />
          ) : item.level === 'warn' ? (
            <AlertTriangle className="h-4 w-4 text-amber-400 shrink-0 mt-0.5" />
          ) : item.level === 'error' ? (
            <XCircle className="h-4 w-4 text-rose-400 shrink-0 mt-0.5" />
          ) : (
            <Info className="h-4 w-4 text-ink shrink-0 mt-0.5" />
          );

        return (
          <div
            key={item.id}
            className="pointer-events-auto flex items-start gap-2.5 rounded-xl border border-hairline-strong bg-elevated px-3.5 py-2.5 shadow-xl"
          >
            {icon}
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-2">
                <p className="text-sm font-medium text-ink truncate">{item.title}</p>
                {item.source && (
                  <span className="rounded bg-hover px-1.5 py-0.5 font-mono text-[10px] text-ink-muted">
                    {item.source}
                  </span>
                )}
              </div>
              {item.description && (
                <p className="mt-0.5 text-xs text-ink-secondary break-words whitespace-pre-wrap">
                  {item.description}
                </p>
              )}
            </div>
            <button
              type="button"
              onClick={() => dismissToast(item.id)}
              className="text-ink-muted hover:text-ink transition-colors"
              aria-label={t('common.close')}
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        );
      })}
    </div>
  );
};
