import React, { useCallback, useEffect, useRef, useState } from 'react';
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

interface QuickAskTurn {
  id: string;
  role: 'user' | 'assistant';
  content: string;
  reasoning?: string;
  streaming?: boolean;
}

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
  const [dockSide, setDockSide] = useState<'right' | 'left'>('right');
  const [customPos, setCustomPos] = useState<{ x: number; y: number } | null>(null);
  const [dragging, setDragging] = useState(false);

  const panelRef = useRef<HTMLDivElement | null>(null);
  const listRef = useRef<HTMLDivElement | null>(null);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const abortRef = useRef<AbortController | null>(null);
  const isComposingRef = useRef(false);
  const lastCompositionEndRef = useRef(0);
  const dragStateRef = useRef<{
    startX: number;
    startY: number;
    originX: number;
    originY: number;
  } | null>(null);

  const resetEphemeralState = useCallback(() => {
    if (abortRef.current) {
      abortRef.current.abort();
      abortRef.current = null;
    }
    setTurns([]);
    setInput('');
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

  // Keep custom dragged position clamped inside container on resize
  useEffect(() => {
    if (!open || !customPos) return;
    const handleResize = () => {
      const container = containerRef.current;
      const panel = panelRef.current;
      if (!container || !panel) return;
      const cRect = container.getBoundingClientRect();
      const pRect = panel.getBoundingClientRect();
      setCustomPos((prev) => {
        if (!prev) return null;
        const maxX = Math.max(8, cRect.width - pRect.width - 8);
        const maxY = Math.max(8, cRect.height - pRect.height - 8);
        return {
          x: Math.min(Math.max(8, prev.x), maxX),
          y: Math.min(Math.max(8, prev.y), maxY),
        };
      });
    };
    window.addEventListener('resize', handleResize);
    return () => window.removeEventListener('resize', handleResize);
  }, [open, customPos, containerRef]);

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
      const prompt = (overridePrompt ?? input).trim();
      if (!prompt || streaming) return;

      setError(null);
      if (overridePrompt === undefined) {
        setInput('');
        if (textareaRef.current) {
          textareaRef.current.style.height = 'auto';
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

  const positionStyle: React.CSSProperties | undefined = customPos
    ? { left: `${customPos.x}px`, top: `${customPos.y}px` }
    : undefined;

  const dockPositionClass = customPos
    ? ''
    : dockSide === 'right'
      ? 'right-5 top-12'
      : 'left-5 top-12';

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
      style={positionStyle}
      aria-label={t('chat.quickAskTitle')}
      className={`absolute ${dockPositionClass} z-30 flex w-[360px] max-w-[calc(100%-24px)] max-h-[min(560px,calc(100%-96px))] min-h-[280px] flex-col overflow-hidden rounded-2xl border border-hairline-strong bg-panel/95 shadow-2xl backdrop-blur-md owl-popover-anim ${
        dragging ? 'select-none shadow-2xl ring-1 ring-teal-500/40' : ''
      }`}
    >
      {/* Draggable Header */}
      <div
        onPointerDown={handleHeaderPointerDown}
        onPointerMove={handleHeaderPointerMove}
        onPointerUp={handleHeaderPointerUp}
        onPointerCancel={handleHeaderPointerUp}
        onDoubleClick={() => setCustomPos(null)}
        title={t('chat.quickAskDragHint')}
        className="flex items-center justify-between gap-2 border-b border-hairline bg-elevated/70 px-3 py-2.5 cursor-grab active:cursor-grabbing select-none shrink-0"
      >
        <div className="flex items-center gap-2 min-w-0">
          <div className="flex h-6 w-6 shrink-0 items-center justify-center rounded-lg bg-teal-500/15 text-teal-600 dark:text-teal-400">
            <MessageCircleQuestion className="h-3.5 w-3.5" />
          </div>
          <span className="truncate text-xs font-semibold text-ink">
            {t('chat.quickAskTitle')}
          </span>
          <span className="shrink-0 rounded-full border border-amber-500/30 bg-amber-500/10 px-1.5 py-0.5 text-[10px] font-medium text-amber-700 dark:text-amber-300">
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
          <Sparkles className="h-3 w-3 shrink-0 text-teal-600 dark:text-teal-400" />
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
              <Quote className="mt-0.5 h-3 w-3 shrink-0 text-teal-600 dark:text-teal-400" />
              <div className="min-w-0 flex-1">
                <div className="text-[10px] font-medium text-ink-muted mb-0.5 select-none">
                  {t('chat.quickAskQuotedLabel')}
                </div>
                <div
                  onClick={() => {
                    if (isLongQuote) setQuoteExpanded((v) => !v);
                  }}
                  className={`border-l-2 border-teal-500/60 pl-2 text-xs text-ink-secondary whitespace-pre-wrap break-words ${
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
                    className="rounded-full border border-hairline-strong bg-elevated/80 px-2.5 py-1 text-[11px] font-medium text-ink hover:bg-hover hover:border-teal-500/40 transition-colors cursor-pointer disabled:opacity-50"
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
                          <Check className="h-3 w-3 text-emerald-500" />
                          <span>{t('common.copied')}</span>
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
        <div className="flex items-end gap-1.5 rounded-xl border border-hairline-strong bg-panel px-2.5 py-1.5 focus-within:border-teal-500/60 transition-colors">
          <textarea
            ref={textareaRef}
            rows={1}
            value={input}
            onChange={(e) => {
              setInput(e.target.value);
              e.target.style.height = 'auto';
              e.target.style.height = `${Math.min(e.target.scrollHeight, 108)}px`;
            }}
            onCompositionStart={() => {
              isComposingRef.current = true;
            }}
            onCompositionEnd={() => {
              isComposingRef.current = false;
              lastCompositionEndRef.current = Date.now();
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
            className="flex-1 resize-none bg-transparent py-1 text-[13px] leading-snug text-ink placeholder:text-ink-muted focus:outline-none max-h-[108px]"
          />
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
    </aside>
  );
};
