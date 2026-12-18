import React, { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  ChevronDown,
  CornerDownLeft,
  Eraser,
  FolderOpen,
  Plus,
  RotateCcw,
  Square,
  Terminal as TerminalIcon,
  X,
} from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type { Workspace } from '../types/owl';
import { Button } from './ui/button';
import { Badge } from './ui/badge';
import { Popover, PopoverContent, PopoverTrigger } from './ui/popover';

interface AnsiSpan {
  text: string;
  className?: string;
}

const ANSI_FG_CLASSES: Record<number, string> = {
  30: 'text-zinc-500',
  31: 'text-rose-400',
  32: 'text-emerald-400',
  33: 'text-amber-300',
  34: 'text-sky-400',
  35: 'text-rose-300',
  36: 'text-cyan-400',
  37: 'text-zinc-200',
  90: 'text-zinc-500',
  91: 'text-rose-300',
  92: 'text-emerald-300',
  93: 'text-amber-200',
  94: 'text-sky-300',
  95: 'text-rose-200',
  96: 'text-cyan-300',
  97: 'text-white',
};

function sanitizeTerminalText(raw: string): string {
  if (!raw) return '';
  // 1. Strip OSC (\x1b]...\x07 or \x1b]...\x1b\\), DCS/APC/PM/SOS (\x1b[PX^_]...\x1b\\),
  //    all CSI sequences EXCEPT pure SGR color codes (\x1b[0-9;]*m),
  //    3-byte charset/intermediate ESC sequences (\x1b(B, \x1b)0, \x1b#8),
  //    and 2-byte ESC sequences (\x1b=, \x1b>, \x1bM, \x1b7, \x1b8, etc. emitted by zsh/zle).
  let s = raw
    .replace(/\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)/g, '')
    .replace(/\x1b[PX^_][\s\S]*?\x1b\\/g, '')
    .replace(/\x1b\[([0-9:;<=>?]*[ -/]*[@-~])/g, (full, body: string) =>
      /^[0-9;]*m$/.test(body) ? full : ''
    )
    .replace(/\x1b[ -/][0-~]/g, '')
    .replace(/\x1b[@-Z\\-_=>~}|]/g, '')
    // Remove any remaining lone ESC characters not starting a preserved SGR sequence
    .replace(/\x1b(?!\[[0-9;]*m)/g, '')
    // Normalize CRLF -> LF
    .replace(/\r\n/g, '\n');

  // 2. Apply backspace (\x08) cleanly and strip remaining non-printable C0/DEL control bytes (e.g. BEL \x07)
  if (s.includes('\x08')) {
    const chars: string[] = [];
    for (let i = 0; i < s.length; i++) {
      if (s[i] === '\x08') {
        if (chars.length > 0 && chars[chars.length - 1] !== '\n') {
          chars.pop();
        }
      } else {
        chars.push(s[i]);
      }
    }
    s = chars.join('');
  }
  // Keep \n (0x0A), \r (0x0D), \t (0x09), and \x1b (0x1B, already restricted to SGR above)
  s = s.replace(/[\x00-\x08\x0b\x0c\x0e-\x1a\x1c-\x1f\x7f]/g, '');

  // 3. Apply carriage-return line overwrites (\r without \n) cleanly
  if (s.includes('\r')) {
    s = s
      .split('\n')
      .map((line) => {
        if (!line.includes('\r')) return line;
        const parts = line.split('\r');
        // Keep the last non-empty overwrite segment
        for (let i = parts.length - 1; i >= 0; i--) {
          if (parts[i].length > 0) return parts[i];
        }
        return '';
      })
      .join('\n');
  }
  return s;
}

function parseAnsiSpans(raw: string): AnsiSpan[] {
  const cleaned = sanitizeTerminalText(raw);
  if (!cleaned) return [];

  const spans: AnsiSpan[] = [];
  const regex = /\x1b\[([0-9;]*)m/g;
  let lastIndex = 0;
  let fgClass = '';
  let bold = false;
  let dim = false;
  let m: RegExpExecArray | null;

  const currentClass = () => {
    const parts: string[] = [];
    if (fgClass) parts.push(fgClass);
    if (bold) parts.push('font-semibold');
    if (dim) parts.push('opacity-70');
    return parts.length > 0 ? parts.join(' ') : undefined;
  };

  while ((m = regex.exec(cleaned)) !== null) {
    if (m.index > lastIndex) {
      spans.push({
        text: cleaned.slice(lastIndex, m.index),
        className: currentClass(),
      });
    }
    const codes = (m[1] || '0').split(';').map((c) => parseInt(c, 10) || 0);
    for (const code of codes) {
      if (code === 0) {
        fgClass = '';
        bold = false;
        dim = false;
      } else if (code === 1) {
        bold = true;
      } else if (code === 2) {
        dim = true;
      } else if (code === 22) {
        bold = false;
        dim = false;
      } else if (code === 39) {
        fgClass = '';
      } else if (ANSI_FG_CLASSES[code]) {
        fgClass = ANSI_FG_CLASSES[code];
      }
    }
    lastIndex = m.index + m[0].length;
  }

  if (lastIndex < cleaned.length) {
    spans.push({
      text: cleaned.slice(lastIndex),
      className: currentClass(),
    });
  }
  return spans;
}

function folderBasename(p: string): string {
  const trimmed = p.replace(/[\\/]+$/, '');
  const segs = trimmed.split(/[\\/]/);
  return segs[segs.length - 1] || p;
}

interface TerminalPanelProps {
  activeWorkspace?: Workspace | null;
}

export const TerminalPanel: React.FC<TerminalPanelProps> = ({ activeWorkspace }) => {
  const { t } = useTranslation();
  const terminals = useOwlStore((s) => s.terminals);
  const terminalOutputById = useOwlStore((s) => s.terminalOutputById);
  const activeTerminalId = useOwlStore((s) => s.activeTerminalId);
  const setActiveTerminalId = useOwlStore((s) => s.setActiveTerminalId);
  const refreshTerminals = useOwlStore((s) => s.refreshTerminals);
  const createTerminal = useOwlStore((s) => s.createTerminal);
  const closeTerminal = useOwlStore((s) => s.closeTerminal);
  const clearTerminal = useOwlStore((s) => s.clearTerminal);

  const [creating, setCreating] = useState(false);
  const [cwdPickerOpen, setCwdPickerOpen] = useState(false);
  const [inputValue, setInputValue] = useState('');
  const [historyByTab, setHistoryByTab] = useState<Record<string, string[]>>({});
  const [historyCursor, setHistoryCursor] = useState<number>(-1);

  const viewportRef = useRef<HTMLDivElement | null>(null);
  const inputRef = useRef<HTMLInputElement | null>(null);
  const stickyBottomRef = useRef(true);
  const composingRef = useRef(false);
  const compositionEndedAtRef = useRef(0);

  const mountedPaths = activeWorkspace?.paths ?? [];
  const hasMultiPaths = mountedPaths.length > 1;

  useEffect(() => {
    void refreshTerminals();
  }, [refreshTerminals]);

  const activeTerminal = useMemo(
    () => terminals.find((item) => item.id === activeTerminalId) ?? terminals[0] ?? null,
    [terminals, activeTerminalId]
  );

  const activeOutput = activeTerminal ? (terminalOutputById[activeTerminal.id] ?? '') : '';

  const parsedSpans = useMemo(() => parseAnsiSpans(activeOutput), [activeOutput]);

  useEffect(() => {
    setHistoryCursor(-1);
    stickyBottomRef.current = true;
    const el = viewportRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [activeTerminal?.id]);

  useEffect(() => {
    if (!stickyBottomRef.current) return;
    const el = viewportRef.current;
    if (el) {
      el.scrollTop = el.scrollHeight;
    }
  }, [activeOutput]);

  const handleCreateInCwd = async (cwd?: string, title?: string) => {
    if (creating) return;
    setCreating(true);
    setCwdPickerOpen(false);
    try {
      const created = await createTerminal({
        workspace_id: activeWorkspace?.id,
        cwd,
        title,
      });
      if (created) {
        window.setTimeout(() => inputRef.current?.focus(), 40);
      }
    } finally {
      setCreating(false);
    }
  };

  const handleQuickNewTerminal = () => {
    if (hasMultiPaths) {
      setCwdPickerOpen(true);
      return;
    }
    const singlePath = mountedPaths[0]?.path;
    void handleCreateInCwd(
      singlePath,
      singlePath ? folderBasename(singlePath) : undefined
    );
  };

  const handleSendInput = async () => {
    if (!activeTerminal || activeTerminal.status !== 'running') return;
    const line = inputValue;
    setInputValue('');
    setHistoryCursor(-1);
    if (line.trim()) {
      setHistoryByTab((prev) => {
        const list = prev[activeTerminal.id] ?? [];
        const next = list[list.length - 1] === line ? list : [...list.slice(-49), line];
        return { ...prev, [activeTerminal.id]: next };
      });
    }
    stickyBottomRef.current = true;
    try {
      await owlApi.writeTerminal(activeTerminal.id, line + '\n');
    } catch {
      // status update will reflect exited state
    }
  };

  const handleInterrupt = async () => {
    if (!activeTerminal || activeTerminal.status !== 'running') return;
    try {
      await owlApi.interruptTerminal(activeTerminal.id);
    } catch {
      // ignore
    }
  };

  const handleRestartTerminal = async () => {
    if (!activeTerminal) return;
    const { cwd, title } = activeTerminal;
    await closeTerminal(activeTerminal.id);
    await handleCreateInCwd(cwd, title);
  };

  const isIMEGuard = (e: React.KeyboardEvent): boolean => {
    if (composingRef.current || e.nativeEvent.isComposing || e.keyCode === 229) {
      return true;
    }
    if (Date.now() - compositionEndedAtRef.current < 120) {
      return true;
    }
    return false;
  };

  const handleKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (isIMEGuard(e)) return;

    if (e.key === 'Enter') {
      e.preventDefault();
      void handleSendInput();
      return;
    }

    if (e.ctrlKey && e.key.toLowerCase() === 'c' && !inputValue) {
      e.preventDefault();
      void handleInterrupt();
      return;
    }

    if (e.ctrlKey && e.key.toLowerCase() === 'l' && activeTerminal) {
      e.preventDefault();
      void clearTerminal(activeTerminal.id);
      return;
    }

    if (e.key === 'ArrowUp' && activeTerminal) {
      const hist = historyByTab[activeTerminal.id] ?? [];
      if (hist.length === 0) return;
      e.preventDefault();
      const nextCursor =
        historyCursor === -1 ? hist.length - 1 : Math.max(0, historyCursor - 1);
      setHistoryCursor(nextCursor);
      setInputValue(hist[nextCursor]);
      return;
    }

    if (e.key === 'ArrowDown' && activeTerminal) {
      const hist = historyByTab[activeTerminal.id] ?? [];
      if (historyCursor === -1) return;
      e.preventDefault();
      if (historyCursor >= hist.length - 1) {
        setHistoryCursor(-1);
        setInputValue('');
      } else {
        const nextCursor = historyCursor + 1;
        setHistoryCursor(nextCursor);
        setInputValue(hist[nextCursor]);
      }
    }
  };

  return (
    <div className="flex h-full flex-col overflow-hidden bg-panel">
      {/* Sub-Tab Bar */}
      <div className="flex items-center gap-1 border-b border-hairline bg-elevated/60 px-2 py-1.5 shrink-0 select-none">
        <div className="flex flex-1 items-center gap-1 overflow-x-auto min-w-0">
          {terminals.map((term, idx) => {
            const active = activeTerminal?.id === term.id;
            const running = term.status === 'running';
            return (
              <div
                key={term.id}
                onClick={() => setActiveTerminalId(term.id)}
                title={`${term.cwd} (${term.shell})`}
                className={`group inline-flex max-w-[140px] shrink-0 cursor-pointer items-center gap-1.5 rounded-md border px-2 py-1 text-xs transition-colors ${
                  active
                    ? 'border-hairline-strong bg-panel text-ink shadow-sm'
                    : 'border-transparent text-ink-secondary hover:bg-hover hover:text-ink'
                }`}
              >
                <span
                  className={`h-1.5 w-1.5 rounded-full shrink-0 ${
                    running ? 'bg-emerald-500' : 'bg-zinc-500'
                  }`}
                />
                <span className="truncate font-mono text-[11px]">
                  {term.title || `${t('terminal.tabLabel')} ${idx + 1}`}
                </span>
                <button
                  type="button"
                  onClick={(e) => {
                    e.stopPropagation();
                    void closeTerminal(term.id);
                  }}
                  title={t('terminal.closeTab')}
                  className="rounded p-0.5 text-ink-muted opacity-70 hover:bg-hover hover:text-ink hover:opacity-100 transition-opacity"
                >
                  <X className="h-2.5 w-2.5" />
                </button>
              </div>
            );
          })}
        </div>

        {/* New Terminal Button (with directory picker popover if workspace has multiple mounted roots) */}
        {hasMultiPaths ? (
          <Popover open={cwdPickerOpen} onOpenChange={setCwdPickerOpen}>
            <PopoverTrigger asChild>
              <button
                type="button"
                disabled={creating}
                title={t('terminal.newTerminal')}
                className="inline-flex h-6 shrink-0 items-center gap-0.5 rounded-md border border-hairline bg-panel px-1.5 text-xs text-ink-secondary hover:bg-hover hover:text-ink disabled:opacity-40 transition-colors"
              >
                <Plus className="h-3.5 w-3.5" />
                <ChevronDown className="h-2.5 w-2.5 opacity-70" />
              </button>
            </PopoverTrigger>
            <PopoverContent align="end" className="w-72 p-1.5 space-y-1">
              <div className="px-2 py-1 text-[11px] font-medium text-ink-muted">
                {t('terminal.chooseWorkspacePath')}
              </div>
              {mountedPaths.map((p) => (
                <button
                  key={p.id}
                  type="button"
                  onClick={() => void handleCreateInCwd(p.path, folderBasename(p.path))}
                  className="flex w-full items-start gap-2 rounded-lg px-2 py-1.5 text-left hover:bg-hover transition-colors"
                >
                  <FolderOpen className="h-3.5 w-3.5 text-ink-muted shrink-0 mt-0.5" />
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1.5">
                      <span className="text-xs font-medium text-ink truncate">
                        {folderBasename(p.path)}
                      </span>
                      {p.readonly && (
                        <Badge variant="warning" className="text-[9px] px-1 py-0">
                          {t('common.readonly')}
                        </Badge>
                      )}
                    </div>
                    <p className="font-mono text-[10px] text-ink-muted truncate" title={p.path}>
                      {p.path}
                    </p>
                  </div>
                </button>
              ))}
            </PopoverContent>
          </Popover>
        ) : (
          <button
            type="button"
            disabled={creating}
            onClick={handleQuickNewTerminal}
            title={t('terminal.newTerminal')}
            className="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md border border-hairline bg-panel text-ink-secondary hover:bg-hover hover:text-ink disabled:opacity-40 transition-colors"
          >
            <Plus className="h-3.5 w-3.5" />
          </button>
        )}
      </div>

      {/* Empty State or Active Terminal Body */}
      {!activeTerminal ? (
        <div className="flex flex-1 flex-col items-center justify-center gap-3 px-5 text-center">
          <TerminalIcon className="h-8 w-8 text-ink-muted opacity-35" />
          <div className="space-y-1">
            <p className="text-sm font-medium text-ink">{t('terminal.emptyTitle')}</p>
            <p className="text-xs text-ink-muted max-w-[260px]">
              {hasMultiPaths ? t('terminal.emptyMultiPathDesc') : t('terminal.emptyDesc')}
            </p>
          </div>

          {hasMultiPaths ? (
            <div className="w-full max-w-[300px] space-y-1.5 pt-1">
              {mountedPaths.map((p) => (
                <button
                  key={p.id}
                  type="button"
                  disabled={creating}
                  onClick={() => void handleCreateInCwd(p.path, folderBasename(p.path))}
                  className="flex w-full items-center gap-2.5 rounded-lg border border-hairline bg-elevated px-3 py-2 text-left hover:border-hairline-strong hover:bg-hover transition-colors disabled:opacity-40"
                >
                  <FolderOpen className="h-4 w-4 text-sky-400 shrink-0" />
                  <div className="min-w-0 flex-1">
                    <div className="text-xs font-medium text-ink truncate">
                      {folderBasename(p.path)}
                    </div>
                    <div className="font-mono text-[10px] text-ink-muted truncate" title={p.path}>
                      {p.path}
                    </div>
                  </div>
                </button>
              ))}
            </div>
          ) : (
            <Button
              type="button"
              size="sm"
              disabled={creating}
              onClick={handleQuickNewTerminal}
              className="gap-1.5"
            >
              <Plus className="h-3.5 w-3.5" />
              <span>{t('terminal.newTerminal')}</span>
            </Button>
          )}
        </div>
      ) : (
        <div className="flex flex-1 flex-col min-h-0 overflow-hidden">
          {/* Active Terminal Info & Controls Strip */}
          <div className="flex items-center justify-between gap-2 border-b border-zinc-800/90 bg-[#181b21] px-3 py-1.5 text-[11px] text-zinc-400 shrink-0 select-none">
            <div className="flex items-center gap-1.5 min-w-0">
              <span className="rounded bg-zinc-800 px-1.5 py-0.5 font-mono text-[10px] text-zinc-300 shrink-0">
                {activeTerminal.shell}
              </span>
              <span className="font-mono truncate text-zinc-400" title={activeTerminal.cwd}>
                {activeTerminal.cwd}
              </span>
            </div>
            <div className="flex items-center gap-1 shrink-0">
              {activeTerminal.status === 'running' ? (
                <button
                  type="button"
                  onClick={() => void handleInterrupt()}
                  title={t('terminal.interruptTooltip')}
                  className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-amber-400 hover:bg-zinc-800 transition-colors"
                >
                  <Square className="h-2.5 w-2.5 fill-current" />
                  <span>^C</span>
                </button>
              ) : (
                <button
                  type="button"
                  onClick={() => void handleRestartTerminal()}
                  title={t('terminal.restart')}
                  className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-emerald-400 hover:bg-zinc-800 transition-colors"
                >
                  <RotateCcw className="h-3 w-3" />
                  <span>{t('terminal.restart')}</span>
                </button>
              )}
              <button
                type="button"
                onClick={() => void clearTerminal(activeTerminal.id)}
                title={t('terminal.clear')}
                className="rounded p-1 text-zinc-400 hover:bg-zinc-800 hover:text-zinc-200 transition-colors"
              >
                <Eraser className="h-3 w-3" />
              </button>
            </div>
          </div>

          {/* Dark Charcoal Terminal Output Viewport */}
          <div
            ref={viewportRef}
            onScroll={() => {
              const el = viewportRef.current;
              if (!el) return;
              stickyBottomRef.current =
                el.scrollHeight - el.scrollTop - el.clientHeight < 48;
            }}
            onClick={() => {
              const sel = window.getSelection();
              if (!sel || sel.isCollapsed) {
                inputRef.current?.focus();
              }
            }}
            className="owl-code-surface flex-1 overflow-auto bg-[#14161a] px-3 py-2.5 font-mono text-xs leading-[1.55] text-[#e6e8ec] select-text cursor-text"
          >
            <pre className="whitespace-pre-wrap break-all m-0">
              {parsedSpans.length > 0
                ? parsedSpans.map((sp, i) =>
                    sp.className ? (
                      <span key={i} className={sp.className}>
                        {sp.text}
                      </span>
                    ) : (
                      <React.Fragment key={i}>{sp.text}</React.Fragment>
                    )
                  )
                : ''}
            </pre>
            {activeTerminal.status !== 'running' && (
              <div className="mt-2 border-t border-zinc-800 pt-1.5 text-[11px] text-zinc-500">
                {t('terminal.exitedNotice', {
                  code: activeTerminal.exit_code ?? 0,
                })}
              </div>
            )}
          </div>

          {/* Interactive Command Input Bar (full Chinese IME protection + Up/Down history) */}
          <div className="flex items-center gap-1.5 border-t border-zinc-800 bg-[#181b21] px-2.5 py-2 shrink-0">
            <span className="font-mono text-xs text-emerald-400 select-none shrink-0">$</span>
            <input
              ref={inputRef}
              type="text"
              value={inputValue}
              disabled={activeTerminal.status !== 'running'}
              onChange={(e) => setInputValue(e.target.value)}
              onCompositionStart={() => {
                composingRef.current = true;
              }}
              onCompositionEnd={() => {
                composingRef.current = false;
                compositionEndedAtRef.current = Date.now();
              }}
              onKeyDown={handleKeyDown}
              placeholder={
                activeTerminal.status === 'running'
                  ? t('terminal.inputPlaceholder')
                  : t('terminal.exitedInputPlaceholder')
              }
              className="flex-1 min-w-0 bg-transparent font-mono text-xs text-[#e6e8ec] placeholder:text-zinc-500 focus:outline-none disabled:opacity-45"
              autoComplete="off"
              spellCheck={false}
            />
            <button
              type="button"
              disabled={activeTerminal.status !== 'running'}
              onClick={() => void handleSendInput()}
              title={t('terminal.sendCommand')}
              className="inline-flex h-6 w-6 items-center justify-center rounded bg-zinc-800 text-zinc-300 hover:bg-zinc-700 hover:text-white disabled:opacity-40 transition-colors shrink-0"
            >
              <CornerDownLeft className="h-3 w-3" />
            </button>
          </div>
        </div>
      )}
    </div>
  );
};
