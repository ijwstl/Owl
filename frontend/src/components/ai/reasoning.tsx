import React, { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronDown, Sparkles } from 'lucide-react';
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '../ui/collapsible';

interface AIReasoningProps {
  text: string;
  isStreaming?: boolean;
  defaultOpen?: boolean;
  compact?: boolean;
}

/**
 * shadcn AI Elements `Reasoning` primitive:
 * Automatically opens while streaming reasoning tokens and smoothly collapses
 * once the reasoning block completes (while respecting manual user toggles).
 */
export const AIReasoning: React.FC<AIReasoningProps> = React.memo(({
  text,
  isStreaming = false,
  defaultOpen = false,
  compact = false,
}) => {
  const { t } = useTranslation();
  const [open, setOpen] = useState(Boolean(isStreaming || defaultOpen));
  const wasStreamingRef = useRef(isStreaming);
  const userToggledRef = useRef(false);

  useEffect(() => {
    if (isStreaming && !wasStreamingRef.current && !userToggledRef.current) {
      setOpen(true);
    } else if (!isStreaming && wasStreamingRef.current && !userToggledRef.current) {
      setOpen(false);
    }
    wasStreamingRef.current = isStreaming;
  }, [isStreaming]);

  if (!text.trim()) return null;

  return (
    <Collapsible
      open={open}
      onOpenChange={(next) => {
        userToggledRef.current = true;
        setOpen(next);
      }}
      className={`${compact ? 'mb-2' : 'mb-3'} rounded-xl border border-hairline bg-panel/50`}
    >
      <CollapsibleTrigger asChild>
        <button
          type="button"
          className={`flex w-full items-center gap-2 select-none leading-normal ${
            open ? 'rounded-t-xl' : 'rounded-xl'
          } ${
            compact ? 'px-3 py-1.5 text-[11px]' : 'px-3.5 py-2 text-xs'
          } text-ink-muted hover:bg-hover/50 hover:text-ink transition-colors`}
        >
          <Sparkles
            className={`h-3.5 w-3.5 shrink-0 ${
              isStreaming ? 'text-ink animate-pulse' : 'text-ink-muted'
            }`}
          />
          <span className={`leading-normal ${isStreaming ? 'text-ink-secondary font-medium' : ''}`}>
            {isStreaming ? t('chat.thinkingActive') : t('chat.thinking')}
          </span>
          <ChevronDown
            className={`ml-auto h-3.5 w-3.5 shrink-0 text-ink-muted transition-transform duration-150 ${
              open ? 'rotate-180' : ''
            }`}
          />
        </button>
      </CollapsibleTrigger>

      <CollapsibleContent>
        <div
          className={`rounded-b-xl border-t border-hairline ${
            compact ? 'px-3 py-2 text-[11px] max-h-52' : 'px-3.5 py-2.5 text-xs max-h-72'
          } text-ink-secondary whitespace-pre-wrap font-mono leading-relaxed overflow-y-auto select-text cursor-text`}
        >
          {text}
        </div>
      </CollapsibleContent>
    </Collapsible>
  );
});

AIReasoning.displayName = 'AIReasoning';
