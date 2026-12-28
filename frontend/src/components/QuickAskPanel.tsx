import React, { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  ArrowUp,
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  GripHorizontal,
  MessageCircleQuestion,
  Quote,
  RotateCcw,
  Sparkles,
  Square,
  X,
} from 'lucide-react';
import { streamQuickAsk, type QuickAskMessage } from '../api/client';
import { MarkdownRenderer } from './MarkdownRenderer';
import { useWindowsIMEFocusRecovery } from '../utils/useWindowsIMEFocusRecovery';

interface QuickAskTurn {
  id: string;
  role: 'user' | 'assistant';
  content: string;
  reasoning?: string;
  streaming?: boolean;
}

type ResizeDir = 'n' | 's' | 'e' | 'w' | 'ne' | 'nw' | 'se' | 'sw';

const MIN_PANEL_WIDTH = 300;
const MIN_PANEL_HEIGHT = 320;
const EDGE_MARGIN = 8;

export interface QuickAskPanelProps {
  open: boolean;
  sessionId?: string;
  modelOverride?: string;
  quotedText: string;
  focusNonce: number;
  containerRef: React.RefObject<HTMLDivElement | null>;
  onClearQuote: () => void;
  onClose: () => void;
}

export const QuickAskPanel: React.FC<QuickAskPanelProps> = ({
  open,
  sessionId,
  modelOverride,
  quotedText,
  focusNonce,
  containerRef,
  onClearQuote,
  onClose,
}) => {
  const { t } = useTranslation();

  // Strictly ephemeral in-memory state — never written to SQLite, localStorage, or store
  const [turns, setTurns] = useState<QuickAskTurn[]>([]);
  const [input, setInput] = useState('');
  const [streaming, setStreaming] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [quoteExpanded, setQuoteExpanded] = useState(false);
  const [expandedReasoningIds, setExpandedReasoningIds] = useState<Record<string, boolean>>({});
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const [dockSide, setDockSide] = useState<'right' | 'left'>('left');
  const [customPos, setCustomPos] = useState<{ x: number; y: number } | null>(null);
  const [customSize, setCustomSize] = useState<{ width: number; height: number } | null>(null);
  const [dragging, setDragging] = useState(false);
  const [resizing, setResizing] = useState(false);

  const panelRef = useRef<HTMLDivElement | null>(null);
  const listRef = useRef<HTMLDivElement | null>(null);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const abortRef = useRef<AbortController | null>(null);
  const isComposingRef = useRef(false);
  const lastCompositionEndRef = useRef(0);

  useWindowsIMEFocusRecovery({
    textareaRef,
    isComposingRef,
    visible: open,
  });

  useLayoutEffect(() => {
    const el = textareaRef.current;
    if (!el || isComposingRef.current) return;
    if (el.value !== input) {
      el.value = input;
    }
  }, [input, open]);
  const dragStateRef = useRef<{
    startX: number;
    startY: number;
    originX: number;
    originY: number;
  } | null>(null);
  const resizeStateRef = useRef<{
    dir: ResizeDir;
    startX: number;
    startY: number;
    originX: number;
    originY: number;
    originW: number;
    originH: number;
  } | null>(null);

  const resetEphemeralState = useCallback(() => {
    if (abortRef.current) {
      abortRef.current.abort();
      abortRef.current = null;
    }
    isComposingRef.current = false;
    setTurns([]);
    setInput('');
    if (textareaRef.current) {
      textareaRef.current.value = '';
    }
    setStreaming(false);
    setError(null);
    setQuoteExpanded(false);
    setExpandedReasoningIds({});
    setCopiedId(null);
  }, []);

  // Wipe and abort immediately whenever closed or unmounted
  useEffect(() => {
    if (!open) {
      resetEphemeralState();
      setCustomPos(null);
      setCustomSize(null);
    }
  }, [open, resetEphemeralState]);

  useEffect(() => {
    return () => {
      if (abortRef.current) {
        abortRef.current.abort();
        abortRef.current = null;
      }
    };
  }, []);

  // Wipe and abort immediately whenever main session changes
  const prevSessionIdRef = useRef<string | undefined>(sessionId);
  useEffect(() => {
    if (prevSessionIdRef.current !== sessionId) {
      prevSessionIdRef.current = sessionId;
      resetEphemeralState();
    }
  }, [sessionId, resetEphemeralState]);

  // Reset quote expand flag when a fresh quote arrives
  useEffect(() => {
    setQuoteExpanded(false);
  }, [quotedText]);

  // Auto-focus textarea when opened or re-triggered from context menu
  useEffect(() => {
    if (!open) return;
    const timer = window.setTimeout(() => {
      textareaRef.current?.focus();
    }, 40);
    return () => window.clearTimeout(timer);
  }, [open, focusNonce]);

  // Auto-scroll message list when turns update
  useEffect(() => {
    const el = listRef.current;
    if (!el) return;
    el.scrollTop = el.scrollHeight;
  }, [turns, error]);

  // Keep custom dragged position & resized dimensions clamped inside container on resize
  useEffect(() => {
    if (!open || (!customPos && !customSize)) return;
    const handleResize = () => {
      const container = containerRef.current;
      const panel = panelRef.current;
      if (!container || !panel) return;
      const cRect = container.getBoundingClientRect();
      const maxW = Math.max(MIN_PANEL_WIDTH, cRect.width - EDGE_MARGIN * 2);
      const maxH = Math.max(MIN_PANEL_HEIGHT, cRect.height - EDGE_MARGIN * 2);

      let nextW = panel.getBoundingClientRect().width;
      let nextH = panel.getBoundingClientRect().height;
      if (customSize) {
        const clampedW = Math.min(Math.max(MIN_PANEL_WIDTH, customSize.width), maxW);
        const clampedH = Math.min(Math.max(MIN_PANEL_HEIGHT, customSize.height), maxH);
        nextW = clampedW;
        nextH = clampedH;
        if (clampedW !== customSize.width || clampedH !== customSize.height) {
          setCustomSize({ width: clampedW, height: clampedH });
        }
      }
      if (customPos) {
        setCustomPos((prev) => {
          if (!prev) return null;
          const maxX = Math.max(EDGE_MARGIN, cRect.width - nextW - EDGE_MARGIN);
          const maxY = Math.max(EDGE_MARGIN, cRect.height - nextH - EDGE_MARGIN);
          return {
            x: Math.min(Math.max(EDGE_MARGIN, prev.x), maxX),
            y: Math.min(Math.max(EDGE_MARGIN, prev.y), maxY),
          };
        });
      }
    };
    window.addEventListener('resize', handleResize);
    return () => window.removeEventListener('resize', handleResize);
  }, [open, customPos, customSize, containerRef]);

  // Header dragging
  const handleHeaderPointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return;
    const target = e.target as HTMLElement | null;
    if (target?.closest('button')) return;
    const container = containerRef.current;
    const panel = panelRef.current;
    if (!container || !panel) return;

    const cRect = container.getBoundingClientRect();
    const pRect = panel.getBoundingClientRect();
    const originX = pRect.left - cRect.left;
    const originY = pRect.top - cRect.top;

    dragStateRef.current = {
      startX: e.clientX,
      startY: e.clientY,
      originX,
      originY,
    };
    setCustomPos({ x: originX, y: originY });
    setDragging(true);
    try {
      e.currentTarget.setPointerCapture(e.pointerId);
    } catch {
      // ignore if unsupported
    }
  };

  const handleHeaderPointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
    const drag = dragStateRef.current;
    if (!drag) return;
    const container = containerRef.current;
    const panel = panelRef.current;
    if (!container || !panel) return;

    const cRect = container.getBoundingClientRect();
    const pRect = panel.getBoundingClientRect();
    const dx = e.clientX - drag.startX;
    const dy = e.clientY - drag.startY;
    const maxX = Math.max(8, cRect.width - pRect.width - 8);
    const maxY = Math.max(8, cRect.height - pRect.height - 8);

    setCustomPos({
      x: Math.min(Math.max(8, drag.originX + dx), maxX),
      y: Math.min(Math.max(8, drag.originY + dy), maxY),
    });
  };

  const handleHeaderPointerUp = (e: React.PointerEvent<HTMLDivElement>) => {
    if (!dragStateRef.current) return;
    dragStateRef.current = null;
    setDragging(false);
    try {
      e.currentTarget.releasePointerCapture(e.pointerId);
    } catch {
      // ignore
    }
  };

  // 8-direction edge & corner resizing
  const handleResizePointerDown =
    (dir: ResizeDir) => (e: React.PointerEvent<HTMLDivElement>) => {
      if (e.button !== 0) return;
      e.preventDefault();
      e.stopPropagation();
      const container = containerRef.current;
      const panel = panelRef.current;
      if (!container || !panel) return;

      const cRect = container.getBoundingClientRect();
      const pRect = panel.getBoundingClientRect();
      const originX = pRect.left - cRect.left;
      const originY = pRect.top - cRect.top;

      resizeStateRef.current = {
        dir,
        startX: e.clientX,
        startY: e.clientY,
        originX,
        originY,
        originW: pRect.width,
        originH: pRect.height,
      };
      setCustomPos({ x: originX, y: originY });
      setCustomSize({ width: pRect.width, height: pRect.height });
      setResizing(true);
      try {
        e.currentTarget.setPointerCapture(e.pointerId);
      } catch {
        // ignore if unsupported
      }
    };

  const handleResizePointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
    const rs = resizeStateRef.current;
    if (!rs) return;
    const container = containerRef.current;
    if (!container) return;

    const cRect = container.getBoundingClientRect();
    const dx = e.clientX - rs.startX;
    const dy = e.clientY - rs.startY;

    let left = rs.originX;
    let top = rs.originY;
    let right = rs.originX + rs.originW;
    let bottom = rs.originY + rs.originH;

    if (rs.dir.includes('e')) {
      right = Math.min(cRect.width - EDGE_MARGIN, Math.max(left + MIN_PANEL_WIDTH, right + dx));
    }
    if (rs.dir.includes('w')) {
      left = Math.max(EDGE_MARGIN, Math.min(right - MIN_PANEL_WIDTH, left + dx));
    }
    if (rs.dir.includes('s')) {
      bottom = Math.min(cRect.height - EDGE_MARGIN, Math.max(top + MIN_PANEL_HEIGHT, bottom + dy));
    }
    if (rs.dir.includes('n')) {
      top = Math.max(EDGE_MARGIN, Math.min(bottom - MIN_PANEL_HEIGHT, top + dy));
    }

    setCustomPos({ x: Math.round(left), y: Math.round(top) });
    setCustomSize({ width: Math.round(right - left), height: Math.round(bottom - top) });
  };

  const handleResizePointerUp = (e: React.PointerEvent<HTMLDivElement>) => {
    if (!resizeStateRef.current) return;
    resizeStateRef.current = null;
    setResizing(false);
    try {
      e.currentTarget.releasePointerCapture(e.pointerId);
    } catch {
      // ignore
    }
  };

  const handleStop = useCallback(() => {
    if (abortRef.current) {
      abortRef.current.abort();
      abortRef.current = null;
    }
    setStreaming(false);
    setTurns((prev) =>
      prev.map((item) => (item.streaming ? { ...item, streaming: false } : item))
    );
  }, []);

  const handleSend = useCallback(
    async (overridePrompt?: string) => {
      const liveInput = textareaRef.current?.value ?? input;
      const prompt = (overridePrompt ?? liveInput).trim();
      if (!prompt || streaming) return;

      setError(null);
      if (overridePrompt === undefined) {
        isComposingRef.current = false;
        setInput('');
        if (textareaRef.current) {
          textareaRef.current.value = '';
        }
      }

      const historyPayload: QuickAskMessage[] = turns
        .filter((item) => item.content.trim().length > 0)
        .map((item) => ({ role: item.role, content: item.content }));
      historyPayload.push({ role: 'user', content: prompt });

      const userTurnId = `qa-u-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`;
      const assistantTurnId = `qa-a-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`;

      setTurns((prev) => [
        ...prev,
        { id: userTurnId, role: 'user', content: prompt },
        { id: assistantTurnId, role: 'assistant', content: '', reasoning: '', streaming: true },
      ]);
      setStreaming(true);

      const controller = new AbortController();
      abortRef.current = controller;

      try {
        await streamQuickAsk(
          {
            session_id: sessionId || undefined,
            selected_text: quotedText.trim() || undefined,
            model_override: modelOverride || undefined,
            messages: historyPayload,
          },
          {
            signal: controller.signal,
            onChunk: ({ content_delta, reasoning_delta }) => {
              setTurns((prev) =>
                prev.map((item) => {
                  if (item.id !== assistantTurnId) return item;
                  return {
                    ...item,
                    content: content_delta ? item.content + content_delta : item.content,
                    reasoning: reasoning_delta
                      ? (item.reasoning ?? '') + reasoning_delta
                      : item.reasoning,
                  };
                })
              );
            },
            onDone: () => {
              setTurns((prev) =>
                prev.map((item) =>
                  item.id === assistantTurnId ? { ...item, streaming: false } : item
                )
              );
            },
            onError: (msg) => {
              setError(msg);
              setTurns((prev) =>
                prev
                  .map((item) =>
                    item.id === assistantTurnId ? { ...item, streaming: false } : item
                  )
                  .filter((item) => item.id !== assistantTurnId || item.content.trim().length > 0)
              );
            },
          }
        );
      } catch (err) {
        if ((err as { name?: string })?.name !== 'AbortError') {
          const msg = err instanceof Error ? err.message : String(err);
          setError(msg || t('chat.quickAskError'));
          setTurns((prev) =>
            prev
              .map((item) =>
                item.id === assistantTurnId ? { ...item, streaming: false } : item
              )
              .filter((item) => item.id !== assistantTurnId || item.content.trim().length > 0)
          );
        }
      } finally {
        if (abortRef.current === controller) {
          abortRef.current = null;
        }
        setStreaming(false);
      }
    },
    [input, streaming, turns, sessionId, quotedText, modelOverride, t]
  );

  const handleClose = useCallback(() => {
    resetEphemeralState();
    onClose();
  }, [resetEphemeralState, onClose]);

  const handleCopy = async (id: string, text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedId(id);
      window.setTimeout(() => {
        setCopiedId((prev) => (prev === id ? null : prev));
      }, 1500);
    } catch {
      // ignore clipboard errors
    }
  };

  const isIMEComposing = (e: React.KeyboardEvent): boolean => {
    const native = e.nativeEvent as KeyboardEvent;
    if (native.isComposing || native.keyCode === 229 || e.key === 'Process') {
      return true;
    }
    if (isComposingRef.current) return true;
    if (Date.now() - lastCompositionEndRef.current < 120) return true;
    return false;
  };

  if (!open) return null;

  const trimmedQuote = quotedText.trim();
  const isLongQuote = trimmedQuote.length > 140 || trimmedQuote.includes('\n');

  const panelStyle: React.CSSProperties = {
    ...(customPos ? { left: `${customPos.x}px`, top: `${customPos.y}px` } : {}),
    ...(customSize
      ? { width: `${customSize.width}px`, height: `${customSize.height}px` }
      : {}),
  };

  const dockPositionClass = customPos
    ? ''
    : dockSide === 'right'
      ? 'right-5 top-10'
      : 'left-5 top-10';

  const defaultSizeClass = customSize
    ? ''
    : 'w-[384px] h-[min(680px,calc(100%-76px))]';

  const interacting = dragging || resizing;

  const quickChips = trimmedQuote
    ? [
        t('chat.quickAskChipExplain'),
        t('chat.quickAskChipSummarize'),
        t('chat.quickAskChipExample'),
      ]
    : [];

  return (
    <aside
      ref={panelRef}
      style={panelStyle}
      aria-label={t('chat.quickAskTitle')}
      className={`absolute ${dockPositionClass} ${defaultSizeClass} z-30 flex max-w-[calc(100%-16px)] max-h-[calc(100%-16px)] min-w-[300px] min-h-[320px] flex-col rounded-2xl border bg-panel shadow-2xl owl-popover-anim owl-quickask-panel ${
        interacting
          ? 'select-none border-brand/60 ring-1 ring-brand/35 shadow-2xl'
          : 'border-hairline-strong'
      }`}
    >
      {/* 8-Direction Resize Handles (Edges + Corners) */}
      <div
        onPointerDown={handleResizePointerDown('n')}
        onPointerMove={handleResizePointerMove}
        onPointerUp={handleResizePointerUp}
        onPointerCancel={handleResizePointerUp}
        className="absolute inset-x-3 -top-1 z-20 h-2 cursor-ns-resize"
      />
      <div
        onPointerDown={handleResizePointerDown('s')}
        onPointerMove={handleResizePointerMove}
        onPointerUp={handleResizePointerUp}
        onPointerCancel={handleResizePointerUp}
        className="absolute inset-x-3 -bottom-1 z-20 h-2 cursor-ns-resize"
      />
      <div
        onPointerDown={handleResizePointerDown('w')}
        onPointerMove={handleResizePointerMove}
        onPointerUp={handleResizePointerUp}
        onPointerCancel={handleResizePointerUp}
        className="absolute inset-y-3 -left-1 z-20 w-2 cursor-ew-resize"
      />
      <div
        onPointerDown={handleResizePointerDown('e')}
        onPointerMove={handleResizePointerMove}
        onPointerUp={handleResizePointerUp}
        onPointerCancel={handleResizePointerUp}
        className="absolute inset-y-3 -right-1 z-20 w-2 cursor-ew-resize"
      />
      <div
        onPointerDown={handleResizePointerDown('nw')}
        onPointerMove={handleResizePointerMove}
        onPointerUp={handleResizePointerUp}
        onPointerCancel={handleResizePointerUp}
        className="absolute -left-1 -top-1 z-30 h-3.5 w-3.5 cursor-nwse-resize"
      />
      <div
        onPointerDown={handleResizePointerDown('ne')}
        onPointerMove={handleResizePointerMove}
        onPointerUp={handleResizePointerUp}
        onPointerCancel={handleResizePointerUp}
        className="absolute -right-1 -top-1 z-30 h-3.5 w-3.5 cursor-nesw-resize"
      />
      <div
        onPointerDown={handleResizePointerDown('sw')}
        onPointerMove={handleResizePointerMove}
        onPointerUp={handleResizePointerUp}
        onPointerCancel={handleResizePointerUp}
        className="absolute -left-1 -bottom-1 z-30 h-3.5 w-3.5 cursor-nesw-resize"
      />
      <div
        onPointerDown={handleResizePointerDown('se')}
        onPointerMove={handleResizePointerMove}
        onPointerUp={handleResizePointerUp}
        onPointerCancel={handleResizePointerUp}
        className="absolute -right-1 -bottom-1 z-30 h-3.5 w-3.5 cursor-nwse-resize"
      />

      {/* Inner Clipped Surface */}
      <div className="flex flex-1 min-h-0 flex-col overflow-hidden rounded-[inherit]">
      {/* Draggable Header */}
      <div
        onPointerDown={handleHeaderPointerDown}
        onPointerMove={handleHeaderPointerMove}
        onPointerUp={handleHeaderPointerUp}
        onPointerCancel={handleHeaderPointerUp}
        onDoubleClick={() => {
          setCustomPos(null);
          setCustomSize(null);
        }}
        title={t('chat.quickAskDragHint')}
        className="flex items-center justify-between gap-2 border-b border-hairline bg-elevated/75 px-3 py-2.5 cursor-grab active:cursor-grabbing select-none shrink-0"
      >
        <div className="flex items-center gap-2 min-w-0">
          <div className="flex h-6 w-6 shrink-0 items-center justify-center rounded-lg border owl-tag-brand">
            <MessageCircleQuestion className="h-3.5 w-3.5" />
          </div>
          <span className="truncate text-xs font-semibold text-ink">
            {t('chat.quickAskTitle')}
          </span>
          <span className="shrink-0 rounded-full border px-1.5 py-0.5 text-[10px] font-medium owl-tag-brand">
            {t('chat.quickAskEphemeralBadge')}
          </span>
        </div>

        <div className="flex items-center gap-0.5 shrink-0">
          <button
            type="button"
            onClick={() => {
              setCustomPos(null);
              setDockSide((prev) => (prev === 'right' ? 'left' : 'right'));
            }}
            title={
              dockSide === 'right'
                ? t('chat.quickAskDockLeft')
                : t('chat.quickAskDockRight')
            }
            className="rounded-md p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors"
          >
            <GripHorizontal className="h-3.5 w-3.5" />
          </button>
          {turns.length > 0 && (
            <button
              type="button"
              onClick={resetEphemeralState}
              title={t('chat.quickAskClear')}
              className="rounded-md p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors"
            >
              <RotateCcw className="h-3.5 w-3.5" />
            </button>
          )}
          <button
            type="button"
            onClick={handleClose}
            title={t('chat.quickAskCloseDestroy')}
            aria-label={t('common.close')}
            className="rounded-md p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors"
          >
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>

      {/* Subtle Context Strip */}
      <div className="flex items-center justify-between gap-2 border-b border-hairline/70 bg-canvas/40 px-3 py-1.5 text-[11px] text-ink-muted select-none shrink-0">
        <span className="inline-flex items-center gap-1.5 truncate">
          <Sparkles className="h-3 w-3 shrink-0 text-brand-ink" />
          <span className="truncate">
            {sessionId
              ? t('chat.quickAskContextLinked')
              : t('chat.quickAskNoContext')}
          </span>
        </span>
      </div>

      {/* Quoted Selection Excerpt */}
      {trimmedQuote && (
        <div className="border-b border-hairline/70 bg-elevated/45 px-3 py-2 shrink-0">
          <div className="flex items-start justify-between gap-2">
            <div className="flex items-start gap-1.5 min-w-0 flex-1">
              <Quote className="mt-0.5 h-3 w-3 shrink-0 text-brand-ink" />
              <div className="min-w-0 flex-1">
                <div className="text-[10px] font-medium text-ink-muted mb-0.5 select-none">
                  {t('chat.quickAskQuotedLabel')}
                </div>
                <div
                  onClick={() => {
                    if (isLongQuote) setQuoteExpanded((v) => !v);
                  }}
                  className={`border-l-2 border-brand/60 pl-2 text-xs text-ink-secondary whitespace-pre-wrap break-words ${
                    !quoteExpanded && isLongQuote ? 'line-clamp-3 cursor-pointer' : 'max-h-32 overflow-y-auto'
                  }`}
                >
                  {trimmedQuote}
                </div>
              </div>
            </div>
            <button
              type="button"
              onClick={onClearQuote}
              title={t('chat.quickAskRemoveQuote')}
              className="rounded-md p-0.5 text-ink-muted hover:bg-hover hover:text-ink transition-colors shrink-0"
            >
              <X className="h-3 w-3" />
            </button>
          </div>
        </div>
      )}

      {/* Ephemeral Messages List */}
      <div
        ref={listRef}
        className="flex-1 min-h-0 overflow-y-auto px-3 py-3 space-y-3"
      >
        {turns.length === 0 ? (
          <div className="flex flex-col items-start justify-center gap-2.5 py-2">
            <p className="text-xs leading-relaxed text-ink-muted">
              {t('chat.quickAskEmptyHint')}
            </p>
            {quickChips.length > 0 && (
              <div className="flex flex-wrap gap-1.5">
                {quickChips.map((chip) => (
                  <button
                    key={chip}
                    type="button"
                    disabled={streaming}
                    onClick={() => void handleSend(chip)}
                    className="rounded-full border border-hairline-strong bg-elevated/80 px-2.5 py-1 text-[11px] font-medium text-ink hover:bg-hover hover:border-brand/50 transition-colors cursor-pointer disabled:opacity-50"
                  >
                    {chip}
                  </button>
                ))}
              </div>
            )}
          </div>
        ) : (
          turns.map((turn) => {
            if (turn.role === 'user') {
              return (
                <div key={turn.id} className="flex justify-end">
                  <div className="max-w-[88%] rounded-2xl rounded-tr-sm border border-hairline bg-elevated px-3 py-2 text-[13px] leading-relaxed text-ink whitespace-pre-wrap break-words">
                    {turn.content}
                  </div>
                </div>
              );
            }

            const hasReasoning = Boolean(turn.reasoning && turn.reasoning.trim());
            const reasoningOpen = Boolean(expandedReasoningIds[turn.id]);

            return (
              <div key={turn.id} className="group space-y-1.5">
                {hasReasoning && (
                  <div className="rounded-lg border border-hairline bg-canvas/60 text-[11px]">
                    <button
                      type="button"
                      onClick={() =>
                        setExpandedReasoningIds((prev) => ({
                          ...prev,
                          [turn.id]: !prev[turn.id],
                        }))
                      }
                      className="flex w-full items-center gap-1.5 px-2 py-1 text-left text-ink-muted hover:text-ink select-none"
                    >
                      {reasoningOpen ? (
                        <ChevronDown className="h-3 w-3 shrink-0" />
                      ) : (
                        <ChevronRight className="h-3 w-3 shrink-0" />
                      )}
                      <span>
                        {turn.streaming && !turn.content
                          ? t('chat.quickAskThinking')
                          : t('chat.quickAskReasoning')}
                      </span>
                    </button>
                    {reasoningOpen && (
                      <div className="max-h-32 overflow-y-auto border-t border-hairline px-2 py-1.5 text-[11px] leading-relaxed text-ink-muted whitespace-pre-wrap break-words">
                        {turn.reasoning}
                      </div>
                    )}
                  </div>
                )}

                <div className="rounded-xl bg-canvas/50 px-2.5 py-2 border border-hairline/60 [&_.owl-prose]:text-[13px] [&_.owl-prose]:leading-[1.6] [&_.owl-prose]:space-y-1.5">
                  <MarkdownRenderer
                    content={turn.content}
                    streaming={Boolean(turn.streaming)}
                  />
                </div>

                {!turn.streaming && turn.content.trim() && (
                  <div className="flex justify-end opacity-0 group-hover:opacity-100 transition-opacity">
                    <button
                      type="button"
                      onClick={() => void handleCopy(turn.id, turn.content)}
                      className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[11px] text-ink-muted hover:bg-hover hover:text-ink transition-colors select-none"
                    >
                      {copiedId === turn.id ? (
                        <>
                          <Check className="h-3 w-3 owl-text-success" />
                          <span className="owl-text-success">{t('common.copied')}</span>
                        </>
                      ) : (
                        <>
                          <Copy className="h-3 w-3" />
                          <span>{t('common.copy')}</span>
                        </>
                      )}
                    </button>
                  </div>
                )}
              </div>
            );
          })
        )}

        {error && (
          <div className="rounded-lg border border-rose-500/30 bg-rose-500/10 px-2.5 py-2 text-xs text-rose-700 dark:text-rose-300 break-words">
            {error}
          </div>
        )}
      </div>

      {/* Compact Composer */}
      <div className="border-t border-hairline bg-elevated/60 p-2.5 shrink-0">
        <div className="flex items-end gap-1.5 rounded-xl border border-hairline-strong bg-panel px-2.5 py-1.5 focus-within:border-brand/60 transition-colors">
          <div className="grid flex-1 min-w-0 grid-cols-[minmax(0,1fr)]">
            <div
              aria-hidden="true"
              className="col-start-1 row-start-1 min-w-0 invisible pointer-events-none whitespace-pre-wrap break-words py-1 text-[13px] leading-snug min-h-[1.75rem] max-h-[108px] overflow-hidden"
            >
              {input ? `${input}\u200b` : ' '}
            </div>
            <textarea
              ref={textareaRef}
              rows={1}
              defaultValue={input}
              onChange={(e) => {
                const composing =
                  isComposingRef.current ||
                  Boolean((e.nativeEvent as InputEvent | undefined)?.isComposing);
                if (composing) return;
                setInput(e.target.value);
              }}
              onCompositionStart={() => {
                isComposingRef.current = true;
              }}
              onCompositionEnd={(e) => {
                isComposingRef.current = false;
                lastCompositionEndRef.current = Date.now();
                setInput(e.currentTarget.value);
              }}
              onBlur={(e) => {
                if (isComposingRef.current) {
                  isComposingRef.current = false;
                  setInput(e.currentTarget.value);
                }
              }}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && !e.shiftKey && !isIMEComposing(e)) {
                  e.preventDefault();
                  void handleSend();
                }
              }}
              placeholder={
                trimmedQuote
                  ? t('chat.quickAskPlaceholderWithQuote')
                  : t('chat.quickAskPlaceholder')
              }
              className="col-start-1 row-start-1 min-w-0 w-full h-full resize-none bg-transparent py-1 text-[13px] leading-snug text-ink placeholder:text-ink-muted focus:outline-none min-h-[1.75rem] max-h-[108px] overflow-y-auto whitespace-pre-wrap break-words select-text"
            />
          </div>
          {streaming ? (
            <button
              type="button"
              onClick={handleStop}
              title={t('chat.stop')}
              aria-label={t('chat.stop')}
              className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-rose-600 text-white hover:bg-rose-500 transition-colors"
            >
              <Square className="h-3 w-3 fill-current" />
            </button>
          ) : (
            <button
              type="button"
              disabled={!input.trim()}
              onClick={() => void handleSend()}
              title={t('chat.send')}
              aria-label={t('chat.send')}
              className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-send text-white hover:brightness-110 disabled:opacity-40 disabled:cursor-not-allowed transition"
            >
              <ArrowUp className="h-3.5 w-3.5 stroke-[2.25]" />
            </button>
          )}
        </div>
      </div>
      </div>
    </aside>
  );
};
