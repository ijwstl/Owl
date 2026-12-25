import React, { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Terminal as XTerm } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import '@xterm/xterm/css/xterm.css';
import {
  ChevronDown,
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
import type { TerminalSessionMeta, Workspace } from '../types/owl';
import { Button } from './ui/button';
import { Badge } from './ui/badge';
import { Popover, PopoverContent, PopoverTrigger } from './ui/popover';

function folderBasename(p: string): string {
  const trimmed = p.replace(/[\\/]+$/, '');
  const segs = trimmed.split(/[\\/]/);
  return segs[segs.length - 1] || p;
}

const XTERM_THEME = {
  background: '#14161a',
  foreground: '#e6e8ec',
  cursor: '#e6e8ec',
  cursorAccent: '#14161a',
  selectionBackground: 'rgba(96, 165, 250, 0.34)',
  selectionForeground: '#ffffff',
  black: '#27272a',
  red: '#f87171',
  green: '#34d399',
  yellow: '#fbbf24',
  blue: '#60a5fa',
  magenta: '#f472b6',
  cyan: '#22d3ee',
  white: '#e4e4e7',
  brightBlack: '#71717a',
  brightRed: '#fca5a5',
  brightGreen: '#6ee7b7',
  brightYellow: '#fde68a',
  brightBlue: '#93c5fd',
  brightMagenta: '#f9a8d4',
  brightCyan: '#67e8f9',
  brightWhite: '#ffffff',
};

interface XTermViewportProps {
  terminal: TerminalSessionMeta;
  output: string;
  onClearLocal: () => void;
}

const XTermViewport: React.FC<XTermViewportProps> = ({ terminal, output, onClearLocal }) => {
  const hostRef = useRef<HTMLDivElement | null>(null);
  const termRef = useRef<XTerm | null>(null);
  const fitRef = useRef<FitAddon | null>(null);
  const lastOutputRef = useRef<string>('');
  const writeQueueRef = useRef<Promise<void>>(Promise.resolve());
  const statusRef = useRef(terminal.status);
  const isPtyRef = useRef(terminal.is_pty);

  // Non-PTY inline line buffer & history (used on Windows pipe / restricted sandbox fallback)
  const lineBufRef = useRef<string>('');
  const historyRef = useRef<string[]>([]);
  const historyIdxRef = useRef<number>(-1);
  const completingRef = useRef<boolean>(false);
  const promptVisibleRef = useRef<boolean>(false);

  statusRef.current = terminal.status;
  isPtyRef.current = terminal.is_pty;

  const drawNonPtyPrompt = (term: XTerm | null, line?: string) => {
    if (!term || isPtyRef.current || statusRef.current !== 'running') return;
    const text = line !== undefined ? line : lineBufRef.current;
    lineBufRef.current = text;
    term.write(`\r\x1b[2K\x1b[32m$\x1b[0m ${text}`);
    promptVisibleRef.current = true;
  };

  const clearNonPtyPrompt = (term: XTerm | null) => {
    if (!term || isPtyRef.current || !promptVisibleRef.current) return;
    term.write('\r\x1b[2K');
    promptVisibleRef.current = false;
  };

  const enqueueWrite = (data: string) => {
    if (!data || statusRef.current !== 'running') return;
    writeQueueRef.current = writeQueueRef.current
      .then(() => owlApi.writeTerminal(terminal.id, data))
      .catch(() => {
        // exit status event will reflect terminated shell
      });
  };

  useEffect(() => {
    const container = hostRef.current;
    if (!container) return;

    const term = new XTerm({
      cursorBlink: true,
      cursorStyle: 'bar',
      cursorWidth: 2,
      fontFamily:
        '"JetBrains Mono", "SF Mono", Menlo, Monaco, Consolas, ui-monospace, monospace',
      fontSize: 12.5,
      lineHeight: 1.45,
      scrollback: 5000,
      convertEol: !terminal.is_pty,
      allowProposedApi: false,
      theme: XTERM_THEME,
    });

    const fitAddon = new FitAddon();
    term.loadAddon(fitAddon);
    term.open(container);

    termRef.current = term;
    fitRef.current = fitAddon;
    lastOutputRef.current = '';
    lineBufRef.current = '';
    historyIdxRef.current = -1;

    // Preserve native Cmd+C (with selection) / Cmd+V copy-paste on macOS and keep Tab inside terminal.
    term.attachCustomKeyEventHandler((ev: KeyboardEvent) => {
      if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === 'c' && term.hasSelection()) {
        return false;
      }
      if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === 'v') {
        return false;
      }
      if (ev.key === 'Tab') {
        ev.preventDefault();
        return true;
      }
      return true;
    });

    const renderNonPtyPromptLine = (nextLine: string) => {
      drawNonPtyPrompt(term, nextLine);
    };

    const handleNonPtyTabComplete = async () => {
      if (completingRef.current || statusRef.current !== 'running') return;
      completingRef.current = true;
      try {
        const current = lineBufRef.current;
        const res = await owlApi.completeTerminal(terminal.id, current);
        if (!res || !res.candidates || res.candidates.length === 0) return;

        const tokenStart = Math.max(current.lastIndexOf(' '), current.lastIndexOf('\t')) + 1;
        const head = current.slice(0, tokenStart);
        if (res.completed && res.completed.length > res.prefix.length) {
          renderNonPtyPromptLine(head + res.completed);
        } else if (res.candidates.length > 1) {
          term.write(`\r\n${res.candidates.join('  ')}\r\n`);
          renderNonPtyPromptLine(current);
        }
      } catch {
        // ignore transient completion error
      } finally {
        completingRef.current = false;
      }
    };

    const dataDisp = term.onData((data: string) => {
      if (statusRef.current !== 'running') return;

      // Full native PTY (macOS/Linux): forward raw keystrokes including \t (native zsh/bash Tab completion),
      // arrows, Backspace, Ctrl+C/L/R/A/E, and Chinese IME strings straight to PTY!
      if (isPtyRef.current) {
        if (data === '\x0c') {
          onClearLocal();
        }
        enqueueWrite(data);
        return;
      }

      // Non-PTY fallback (Windows / sandbox pipe): keep cursor inline with history & backend Tab completion
      if (data === '\x03') {
        lineBufRef.current = '';
        historyIdxRef.current = -1;
        promptVisibleRef.current = false;
        term.write('^C\r\n');
        drawNonPtyPrompt(term, '');
        void owlApi.interruptTerminal(terminal.id).catch(() => {});
        return;
      }
      if (data === '\x0c') {
        term.clear();
        promptVisibleRef.current = false;
        onClearLocal();
        renderNonPtyPromptLine(lineBufRef.current);
        return;
      }
      if (data === '\t') {
        void handleNonPtyTabComplete();
        return;
      }
      if (data === '\r' || data === '\n') {
        const cmd = lineBufRef.current;
        lineBufRef.current = '';
        historyIdxRef.current = -1;
        if (cmd.trim()) {
          const hist = historyRef.current;
          if (hist[hist.length - 1] !== cmd) {
            historyRef.current = [...hist.slice(-49), cmd];
          }
        }
        // Clear locally echoed draft line so backend echo displays cleanly once
        clearNonPtyPrompt(term);
        enqueueWrite(cmd + '\n');
        return;
      }
      if (data === '\x7f' || data === '\b') {
        if (lineBufRef.current.length > 0) {
          const chars = Array.from(lineBufRef.current);
          chars.pop();
          renderNonPtyPromptLine(chars.join(''));
        }
        return;
      }
      if (data === '\x1b[A') {
        // Arrow Up
        const hist = historyRef.current;
        if (hist.length === 0) return;
        const nextIdx =
          historyIdxRef.current === -1 ? hist.length - 1 : Math.max(0, historyIdxRef.current - 1);
        historyIdxRef.current = nextIdx;
        renderNonPtyPromptLine(hist[nextIdx]);
        return;
      }
      if (data === '\x1b[B') {
        // Arrow Down
        const hist = historyRef.current;
        if (historyIdxRef.current === -1) return;
        if (historyIdxRef.current >= hist.length - 1) {
          historyIdxRef.current = -1;
          renderNonPtyPromptLine('');
        } else {
          const nextIdx = historyIdxRef.current + 1;
          historyIdxRef.current = nextIdx;
          renderNonPtyPromptLine(hist[nextIdx]);
        }
        return;
      }
      // Ignore other unhandled CSI escape sequences in non-PTY mode
      if (data.startsWith('\x1b')) {
        return;
      }

      // Printable text / pasted text / IME committed string
      const normalized = data.replace(/\r\n/g, '\n').replace(/\r/g, '\n');
      if (normalized.includes('\n')) {
        const lines = normalized.split('\n');
        const first = lineBufRef.current + lines[0];
        lineBufRef.current = '';
        clearNonPtyPrompt(term);
        enqueueWrite(first + '\n');
        for (let i = 1; i < lines.length - 1; i++) {
          enqueueWrite(lines[i] + '\n');
        }
        const tail = lines[lines.length - 1];
        if (tail) {
          renderNonPtyPromptLine(tail);
        }
      } else {
        renderNonPtyPromptLine(lineBufRef.current + normalized);
      }
    });

    let resizeTimer: number | null = null;
    let lastCols = 0;
    let lastRows = 0;

    const fitAndSyncSize = () => {
      if (!container.offsetWidth || !container.offsetHeight) return;
      try {
        fitAddon.fit();
      } catch {
        return;
      }
      const cols = term.cols;
      const rows = term.rows;
      if (cols > 0 && rows > 0 && (cols !== lastCols || rows !== lastRows)) {
        lastCols = cols;
        lastRows = rows;
        if (resizeTimer !== null) window.clearTimeout(resizeTimer);
        resizeTimer = window.setTimeout(() => {
          if (statusRef.current === 'running') {
            void owlApi.resizeTerminal(terminal.id, cols, rows).catch(() => {});
          }
        }, 70);
      }
    };

    const ro = new ResizeObserver(() => {
      window.requestAnimationFrame(fitAndSyncSize);
    });
    ro.observe(container);
    window.requestAnimationFrame(() => {
      fitAndSyncSize();
      if (!isPtyRef.current && statusRef.current === 'running' && !promptVisibleRef.current && !lastOutputRef.current) {
        drawNonPtyPrompt(term, lineBufRef.current);
      }
      term.focus();
    });

    return () => {
      if (resizeTimer !== null) window.clearTimeout(resizeTimer);
      ro.disconnect();
      dataDisp.dispose();
      term.dispose();
      termRef.current = null;
      fitRef.current = null;
      lastOutputRef.current = '';
      promptVisibleRef.current = false;
    };
  }, [terminal.id, terminal.is_pty]);

  // Incrementally stream store terminal output into xterm without dropping ANSI cursor / Tab completion sequences
  useEffect(() => {
    const term = termRef.current;
    if (!term) return;

    const prev = lastOutputRef.current;
    if (output === prev) {
      // Ensure prompt appears/disappears promptly when terminal running status changes in non-PTY mode
      if (!isPtyRef.current) {
        if (terminal.status === 'running' && !promptVisibleRef.current && (!output || output.endsWith('\n'))) {
          drawNonPtyPrompt(term);
        } else if (terminal.status !== 'running' && promptVisibleRef.current) {
          clearNonPtyPrompt(term);
        }
      }
      return;
    }

    if (!output) {
      term.clear();
      lastOutputRef.current = '';
      promptVisibleRef.current = false;
      if (!isPtyRef.current && terminal.status === 'running') {
        drawNonPtyPrompt(term);
      }
      return;
    }

    if (prev && output.startsWith(prev)) {
      const delta = output.slice(prev.length);
      if (delta) {
        clearNonPtyPrompt(term);
        term.write(delta);
        if (!isPtyRef.current && terminal.status === 'running' && (delta.endsWith('\n') || delta.endsWith('\r'))) {
          drawNonPtyPrompt(term);
        }
      }
    } else {
      term.reset();
      promptVisibleRef.current = false;
      term.write(output);
      if (!isPtyRef.current && terminal.status === 'running') {
        if (!output.endsWith('\n') && !output.endsWith('\r')) {
          term.write('\r\n');
        }
        drawNonPtyPrompt(term);
      }
    }
    lastOutputRef.current = output;
  }, [output, terminal.status]);

  return (
    <div
      ref={hostRef}
      onClick={() => termRef.current?.focus()}
      className="owl-code-surface flex-1 min-h-0 w-full overflow-hidden bg-[#14161a] px-2.5 py-2 cursor-text"
    />
  );
};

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

  const handleCreateInCwd = async (cwd?: string, title?: string) => {
    if (creating) return;
    setCreating(true);
    setCwdPickerOpen(false);
    try {
      await createTerminal({
        workspace_id: activeWorkspace?.id,
        cwd,
        title,
      });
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

      {/* Empty State or Active Inline Interactive Terminal */}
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
                  <FolderOpen className="h-4 w-4 text-sky-600 dark:text-sky-400 shrink-0" />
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
        <div className="flex flex-1 flex-col min-h-0 overflow-hidden bg-[#14161a]">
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
                onClick={() => {
                  void clearTerminal(activeTerminal.id).then(() => {
                    if (activeTerminal.status === 'running' && activeTerminal.is_pty) {
                      void owlApi.writeTerminal(activeTerminal.id, '\x0c').catch(() => {});
                    }
                  });
                }}
                title={t('terminal.clear')}
                className="rounded p-1 text-zinc-400 hover:bg-zinc-800 hover:text-zinc-200 transition-colors"
              >
                <Eraser className="h-3 w-3" />
              </button>
            </div>
          </div>

          {/* Inline Interactive xterm.js Canvas (cursor stays directly inline at prompt, native Tab completion) */}
          <XTermViewport
            key={activeTerminal.id}
            terminal={activeTerminal}
            output={activeOutput}
            onClearLocal={() => void clearTerminal(activeTerminal.id)}
          />

          {activeTerminal.status !== 'running' && (
            <div className="border-t border-zinc-800 bg-[#181b21] px-3 py-1.5 text-[11px] text-zinc-400 shrink-0 select-none">
              {t('terminal.exitedNotice', {
                code: activeTerminal.exit_code ?? 0,
              })}
            </div>
          )}
        </div>
      )}
    </div>
  );
};
