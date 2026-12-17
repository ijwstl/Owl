import React, { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronUp, ChevronDown } from 'lucide-react';
import { formatTime } from '../utils/format';

export interface ChatNavMarker {
  id: string;
  index: number;
  preview: string;
  timestamp?: number;
  isSearchMatch?: boolean;
  isActiveSearchMatch?: boolean;
}

interface ChatNavRailProps {
  markers: ChatNavMarker[];
  activeMarkerId: string | null;
  onJumpToMarker: (id: string) => void;
  onScrollToTop: () => void;
  onScrollToBottom: () => void;
}

/**
 * Compact, vertically centered quick-jump navigation rail on the right edge of the chat area.
 * Tracks strictly user input turns so users can jump cleanly between prompts without clutter.
 */
export const ChatNavRail: React.FC<ChatNavRailProps> = React.memo(
  ({ markers, activeMarkerId, onJumpToMarker, onScrollToTop, onScrollToBottom }) => {
    const { t } = useTranslation();
    const [hoveredIdx, setHoveredIdx] = useState<number | null>(null);

    // Keep cluster compact even on very long sessions (cap visible bars while preserving endpoints & search hits)
    const visibleMarkers = useMemo(() => {
      if (markers.length <= 28) return markers;
      const stride = Math.ceil(markers.length / 24);
      const out: ChatNavMarker[] = [];
      for (let i = 0; i < markers.length; i++) {
        const m = markers[i];
        if (i === 0 || i === markers.length - 1 || m.isSearchMatch || i % stride === 0) {
          out.push(m);
        }
      }
      return out;
    }, [markers]);

    if (visibleMarkers.length === 0) return null;

    const hoveredMarker = hoveredIdx !== null ? visibleMarkers[hoveredIdx] : null;

    return (
      <div
        className="group/rail absolute right-2.5 top-1/2 -translate-y-1/2 z-20 flex flex-col items-center gap-1 rounded-full py-1.5 px-1 select-none"
        onMouseLeave={() => setHoveredIdx(null)}
        aria-label={t('chat.quickNavLabel')}
      >
        {/* Subtle top jump micro-button */}
        {visibleMarkers.length >= 2 && (
          <button
            type="button"
            onClick={onScrollToTop}
            title={t('chat.scrollToTop')}
            className="flex h-4 w-4 items-center justify-center rounded-full text-ink-muted opacity-0 group-hover/rail:opacity-80 hover:!opacity-100 hover:bg-hover hover:text-ink transition-all"
          >
            <ChevronUp className="h-3 w-3" />
          </button>
        )}

        {/* Compact centered cluster of user-input ticks */}
        <div className="relative flex flex-col items-center gap-1 max-h-[260px] overflow-y-auto no-scrollbar py-0.5">
          {visibleMarkers.map((marker, idx) => {
            const isActive = marker.id === activeMarkerId;
            const isHovered = hoveredIdx === idx;

            let barWidth = 'w-2.5 group-hover/rail:w-3.5';
            let barHeight = 'h-[3px]';
            let barColor = 'bg-ink-muted/45 group-hover/rail:bg-ink-muted/80';

            if (marker.isActiveSearchMatch) {
              barWidth = 'w-4';
              barHeight = 'h-[3.5px]';
              barColor = 'bg-amber-400 shadow-[0_0_6px_rgba(251,191,36,0.75)]';
            } else if (marker.isSearchMatch) {
              barWidth = 'w-3.5';
              barHeight = 'h-[3px]';
              barColor = 'bg-amber-400/80';
            } else if (isActive || isHovered) {
              barWidth = 'w-4';
              barHeight = 'h-[3.5px]';
              barColor = 'bg-ink';
            }

            return (
              <button
                key={marker.id}
                type="button"
                onMouseEnter={() => setHoveredIdx(idx)}
                onClick={() => onJumpToMarker(marker.id)}
                className="flex h-2.5 w-5 items-center justify-end pr-0.5 focus:outline-none"
                aria-label={`#${marker.index}: ${marker.preview}`}
              >
                <span
                  className={`block rounded-full transition-all duration-150 ${barWidth} ${barHeight} ${barColor}`}
                />
              </button>
            );
          })}
        </div>

        {/* Subtle bottom jump micro-button */}
        {visibleMarkers.length >= 2 && (
          <button
            type="button"
            onClick={onScrollToBottom}
            title={t('chat.scrollToBottom')}
            className="flex h-4 w-4 items-center justify-center rounded-full text-ink-muted opacity-0 group-hover/rail:opacity-80 hover:!opacity-100 hover:bg-hover hover:text-ink transition-all"
          >
            <ChevronDown className="h-3 w-3" />
          </button>
        )}

        {/* Floating preview tooltip anchored to the left of the centered rail */}
        {hoveredMarker && (
          <div className="pointer-events-none absolute right-7 top-1/2 -translate-y-1/2 z-30 w-60 rounded-xl border border-hairline-strong bg-elevated/95 px-3 py-2 shadow-xl backdrop-blur">
            <div className="flex items-center justify-between gap-2 text-[10px] font-medium text-ink-muted mb-1">
              <span>
                {t('chat.roleUser')} #{hoveredMarker.index}
              </span>
              {hoveredMarker.timestamp ? (
                <span className="font-mono">{formatTime(hoveredMarker.timestamp)}</span>
              ) : null}
            </div>
            <p className="text-xs text-ink line-clamp-2 leading-relaxed">
              {hoveredMarker.preview || '—'}
            </p>
          </div>
        )}
      </div>
    );
  }
);

ChatNavRail.displayName = 'ChatNavRail';
