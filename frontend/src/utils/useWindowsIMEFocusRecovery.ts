import { useEffect, useRef } from 'react';
import type React from 'react';

export function isWindowsPlatform(): boolean {
  if (typeof document !== 'undefined' && document.documentElement.dataset.os === 'windows') {
    return true;
  }
  if (typeof navigator === 'undefined') return false;
  const plat = (navigator.platform || '').toLowerCase();
  const ua = (navigator.userAgent || '').toLowerCase();
  return plat.includes('win') || ua.includes('windows');
}

interface UseWindowsIMEFocusRecoveryOptions {
  textareaRef: React.RefObject<HTMLTextAreaElement | null>;
  isComposingRef: React.MutableRefObject<boolean>;
  /** Whether the view/panel containing this textarea is currently visible. */
  visible?: boolean;
}

/**
 * Mitigates Windows WebView2 / Wails v3 TSF IME caret anchoring loss (e.g. Wails #6595):
 * when the native Win32 window regains focus (Alt+Tab, file dialog close, tray restore),
 * resizes, or switches back from a hidden Keep-Alive view, Chromium's TSFTextStore can
 * retain a stale layout (TS_E_NOLAYOUT) while the textarea remains document.activeElement,
 * causing CJK IME candidate windows to jump to the screen top-left (0, 0).
 *
 * Performing a guarded 1-frame blur -> requestAnimationFrame -> focus cycle forces Blink
 * to commit TEXT_INPUT_TYPE_NONE then re-attach TEXT_INPUT_TYPE_TEXT_AREA with fresh caret
 * coordinates, while preserving exact selection range and scroll offset.
 */
export function useWindowsIMEFocusRecovery({
  textareaRef,
  isComposingRef,
  visible = true,
}: UseWindowsIMEFocusRecoveryOptions): void {
  const isPointerDownRef = useRef(false);
  const prevVisibleRef = useRef(visible);
  const reanchorRef = useRef<((delayMs?: number) => void) | null>(null);

  useEffect(() => {
    if (!isWindowsPlatform()) return;

    let settleTimer: number | null = null;
    let rafId: number | null = null;

    const clearPending = () => {
      if (settleTimer !== null) {
        window.clearTimeout(settleTimer);
        settleTimer = null;
      }
      if (rafId !== null) {
        window.cancelAnimationFrame(rafId);
        rafId = null;
      }
    };

    const scheduleReanchor = (delayMs = 45) => {
      clearPending();
      settleTimer = window.setTimeout(() => {
        settleTimer = null;
        const el = textareaRef.current;
        if (
          !el ||
          el.disabled ||
          !document.hasFocus() ||
          document.activeElement !== el ||
          isComposingRef.current ||
          isPointerDownRef.current
        ) {
          return;
        }
        const start = el.selectionStart ?? el.value.length;
        const end = el.selectionEnd ?? start;
        const dir = el.selectionDirection ?? 'none';
        const scrollTop = el.scrollTop;

        el.blur();
        rafId = window.requestAnimationFrame(() => {
          rafId = null;
          const node = textareaRef.current;
          if (!node || node !== el || node.disabled || !document.hasFocus()) return;
          if (isComposingRef.current || isPointerDownRef.current) return;
          // Never steal focus if the user moved focus to another interactive element.
          const active = document.activeElement;
          if (active && active !== document.body && active !== document.documentElement) {
            return;
          }
          node.focus({ preventScroll: true });
          try {
            const maxLen = node.value.length;
            node.setSelectionRange(
              Math.min(start, maxLen),
              Math.min(end, maxLen),
              dir
            );
          } catch {
            // ignore unsupported selection range errors
          }
          node.scrollTop = scrollTop;
        });
      }, delayMs);
    };

    reanchorRef.current = scheduleReanchor;

    const onWindowFocus = () => scheduleReanchor(45);
    const onVisibilityChange = () => {
      if (!document.hidden) scheduleReanchor(45);
    };
    const onWindowResize = () => scheduleReanchor(120);
    const onPointerDown = () => {
      isPointerDownRef.current = true;
      clearPending();
    };
    const onPointerUp = () => {
      isPointerDownRef.current = false;
    };

    window.addEventListener('focus', onWindowFocus);
    document.addEventListener('visibilitychange', onVisibilityChange);
    window.addEventListener('resize', onWindowResize);
    window.addEventListener('pointerdown', onPointerDown, true);
    window.addEventListener('pointerup', onPointerUp, true);
    window.addEventListener('pointercancel', onPointerUp, true);

    return () => {
      clearPending();
      reanchorRef.current = null;
      window.removeEventListener('focus', onWindowFocus);
      document.removeEventListener('visibilitychange', onVisibilityChange);
      window.removeEventListener('resize', onWindowResize);
      window.removeEventListener('pointerdown', onPointerDown, true);
      window.removeEventListener('pointerup', onPointerUp, true);
      window.removeEventListener('pointercancel', onPointerUp, true);
    };
  }, [textareaRef, isComposingRef]);

  // Also re-anchor when a Keep-Alive view transitions from hidden (display: none) back to visible.
  useEffect(() => {
    const wasVisible = prevVisibleRef.current;
    prevVisibleRef.current = visible;
    if (!wasVisible && visible) {
      reanchorRef.current?.(50);
    }
  }, [visible]);
}
