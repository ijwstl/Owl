import React, { useEffect, useRef } from 'react';
import { Sparkles, Terminal, Blocks, Activity, Puzzle } from 'lucide-react';
import { useOwlStore } from '../store/useOwlStore';
import type { SlotContextProps, SlotID, SlotRegistration } from './registry';
import { useSlotEntries } from './registry';

interface SlotHostProps {
  slotId: SlotID;
  activeKey?: string;
  sessionId?: string | null;
  workspaceId?: string | null;
  payload?: Record<string, unknown>;
  className?: string;
  onCommand?: (command: string, pluginId: string, payload?: Record<string, unknown>) => void;
}

function DeclarativeIcon({ name }: { name?: string }) {
  switch (name) {
    case 'sparkles':
      return <Sparkles className="h-3.5 w-3.5" />;
    case 'terminal':
      return <Terminal className="h-3.5 w-3.5" />;
    case 'activity':
      return <Activity className="h-3.5 w-3.5" />;
    case 'blocks':
      return <Blocks className="h-3.5 w-3.5" />;
    default:
      return <Puzzle className="h-3.5 w-3.5" />;
  }
}

const TONE_CLASSES: Record<string, string> = {
  neutral: 'border-hairline bg-elevated text-ink-secondary hover:text-ink hover:border-hairline-strong',
  accent: 'border-accent/40 bg-accent-soft text-accent hover:bg-accent/20',
  success: 'border-emerald-500/30 bg-emerald-500/10 text-emerald-400',
  warn: 'border-amber-500/30 bg-amber-500/10 text-amber-400',
  danger: 'border-rose-500/30 bg-rose-500/10 text-rose-400',
};

/**
 * L3 Sandboxed iframe host with Keep-Alive retention and window.AgentSDK postMessage bridge.
 * Supports AgentSDK.ui.showToast, AgentSDK.ui.showModal, and reactive theme push on theme toggle.
 */
export const SandboxedIframeView: React.FC<{
  reg: SlotRegistration;
  visible: boolean;
}> = ({ reg, visible }) => {
  const iframeRef = useRef<HTMLIFrameElement | null>(null);
  const theme = useOwlStore((s) => s.theme);
  const pushToast = useOwlStore((s) => s.pushToast);
  const openModal = useOwlStore((s) => s.openModal);

  // Sync theme down to iframe whenever Owl's light/dark theme changes
  useEffect(() => {
    const win = iframeRef.current?.contentWindow;
    if (!win) return;
    win.postMessage(
      {
        channel: 'owl:agent-sdk',
        type: 'theme.changed',
        payload: { theme },
      },
      '*'
    );
  }, [theme]);

  // Listen to postMessage requests originating strictly from this sandboxed iframe
  useEffect(() => {
    const onMessage = (event: MessageEvent) => {
      if (!iframeRef.current || event.source !== iframeRef.current.contentWindow) {
        return;
      }
      const msg = event.data as {
        channel?: string;
        id?: string;
        method?: string;
        params?: Record<string, unknown>;
      };
      if (!msg || msg.channel !== 'owl:agent-sdk' || !msg.method) return;

      const reply = (result?: unknown, error?: string) => {
        iframeRef.current?.contentWindow?.postMessage(
          {
            channel: 'owl:agent-sdk',
            id: msg.id,
            result,
            error,
          },
          '*'
        );
      };

      switch (msg.method) {
        case 'ui.showToast': {
          const levelRaw = String(msg.params?.level ?? 'info');
          const level =
            levelRaw === 'success' || levelRaw === 'warn' || levelRaw === 'error'
              ? levelRaw
              : 'info';
          pushToast({
            level,
            title: String(msg.params?.title ?? reg.iframe?.title ?? reg.pluginId),
            description: msg.params?.description ? String(msg.params.description) : undefined,
            source: `plugin:${reg.pluginId}`,
          });
          reply({ ok: true });
          break;
        }

        case 'ui.showModal': {
          openModal({
            title: String(msg.params?.title ?? reg.iframe?.title ?? '插件对话框'),
            body: msg.params?.body ? String(msg.params.body) : undefined,
            source: `plugin:${reg.pluginId}`,
            confirmLabel: msg.params?.confirmLabel ? String(msg.params.confirmLabel) : '确认',
            cancelLabel: msg.params?.cancelLabel ? String(msg.params.cancelLabel) : '取消',
            danger: Boolean(msg.params?.danger),
            onConfirm: () => reply({ confirmed: true }),
            onCancel: () => reply({ confirmed: false }),
          });
          break;
        }

        case 'ui.getTheme': {
          reply({ theme: useOwlStore.getState().theme });
          break;
        }

        default:
          reply(undefined, `Unsupported AgentSDK method: ${msg.method}`);
          break;
      }
    };

    window.addEventListener('message', onMessage);
    return () => window.removeEventListener('message', onMessage);
  }, [openModal, pushToast, reg.iframe?.title, reg.pluginId]);

  const spec = reg.iframe;
  if (!spec) return null;

  return (
    <div
      className={visible ? 'h-full w-full flex flex-col' : 'hidden'}
      data-slot-iframe-id={reg.id}
    >
      <iframe
        ref={iframeRef}
        title={spec.title}
        src={spec.srcDoc ? undefined : spec.url}
        srcDoc={spec.srcDoc}
        sandbox="allow-scripts"
        onLoad={() => {
          iframeRef.current?.contentWindow?.postMessage(
            {
              channel: 'owl:agent-sdk',
              type: 'theme.changed',
              payload: { theme: useOwlStore.getState().theme },
            },
            '*'
          );
        }}
        className="w-full flex-1 border-0 bg-canvas rounded-md"
        style={spec.height ? { minHeight: spec.height } : undefined}
      />
    </div>
  );
};

/**
 * Renders L1 Native React components, L2 Declarative JSON controls/cards, and L3 Sandboxed iframes
 * for any named Owl SlotID. Preserves Keep-Alive DOM for L3 iframes via CSS `hidden`.
 */
export const SlotHost: React.FC<SlotHostProps> = ({
  slotId,
  activeKey,
  sessionId,
  workspaceId,
  payload,
  className = '',
  onCommand,
}) => {
  const entries = useSlotEntries(slotId);
  const pushToast = useOwlStore((s) => s.pushToast);

  // Only render entries that actually carry renderable content (component, declarative, or iframe)
  const renderables = entries.filter(
    (e) =>
      (e.tier === 'native' && Boolean(e.component)) ||
      (e.tier === 'declarative' && Boolean(e.declarative)) ||
      (e.tier === 'iframe' && Boolean(e.iframe))
  );

  if (renderables.length === 0) return null;

  const invokeCommand = (reg: SlotRegistration, command?: string) => {
    if (!command) return;
    if (onCommand) {
      onCommand(command, reg.pluginId, payload);
    } else {
      pushToast({
        level: 'info',
        title: `触发插件命令：${command}`,
        description: `来源插件：${reg.pluginId}`,
      });
    }
  };

  return (
    <div className={className} data-slot-host={slotId}>
      {renderables.map((reg) => {
        const isKeyedMatch = !activeKey || !reg.key || reg.key === activeKey;

        // L1: Native React component
        if (reg.tier === 'native' && reg.component) {
          if (!isKeyedMatch) return null;
          const Comp = reg.component;
          const ctxProps: SlotContextProps = {
            slotId,
            sessionId,
            workspaceId,
            payload,
            onCommand: (cmd, p) => onCommand?.(cmd, reg.pluginId, p),
          };
          return <Comp key={reg.id} {...ctxProps} />;
        }

        // L2: Declarative JSON / Schema UI rendered natively in host React
        if (reg.tier === 'declarative' && reg.declarative) {
          if (!isKeyedMatch) return null;
          const spec = reg.declarative;
          const toneCls = TONE_CLASSES[spec.tone ?? 'neutral'] ?? TONE_CLASSES.neutral;

          if (spec.kind === 'card') {
            return (
              <div
                key={reg.id}
                className={`rounded-lg border p-3 text-xs ${toneCls}`}
              >
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-1.5 font-medium text-ink">
                    <DeclarativeIcon name={spec.icon} />
                    <span>{spec.label}</span>
                  </div>
                  <span className="text-2xs font-mono text-ink-muted">{reg.pluginId}</span>
                </div>
                {spec.description && (
                  <p className="mt-1.5 text-ink-secondary leading-relaxed">{spec.description}</p>
                )}
                {spec.meta && (
                  <div className="mt-2 flex flex-wrap gap-2">
                    {Object.entries(spec.meta).map(([k, v]) => (
                      <span
                        key={k}
                        className="rounded bg-canvas/70 px-1.5 py-0.5 font-mono text-2xs text-ink-secondary"
                      >
                        {k}: {v}
                      </span>
                    ))}
                  </div>
                )}
                {spec.command && (
                  <div className="mt-2.5">
                    <button
                      type="button"
                      onClick={() => invokeCommand(reg, spec.command)}
                      className="owl-btn-outline text-2xs"
                    >
                      执行操作
                    </button>
                  </div>
                )}
              </div>
            );
          }

          if (spec.kind === 'badge' || spec.kind === 'status') {
            return (
              <button
                key={reg.id}
                type="button"
                onClick={() => invokeCommand(reg, spec.command)}
                disabled={!spec.command}
                className={`inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-2xs transition-colors ${toneCls}`}
                title={spec.description || reg.pluginId}
              >
                <DeclarativeIcon name={spec.icon} />
                <span>{spec.label}</span>
              </button>
            );
          }

          return (
            <button
              key={reg.id}
              type="button"
              onClick={() => invokeCommand(reg, spec.command)}
              className={`inline-flex items-center gap-1.5 rounded-md border px-2 py-1 text-xs font-medium transition-colors ${toneCls}`}
              title={spec.description || `${spec.label} (${reg.pluginId})`}
            >
              <DeclarativeIcon name={spec.icon} />
              <span>{spec.label}</span>
            </button>
          );
        }

        // L3: Sandboxed iframe with Keep-Alive caching
        if (reg.tier === 'iframe' && reg.iframe) {
          const keepAlive = reg.iframe.keepAlive !== false;
          if (!keepAlive && !isKeyedMatch) return null;
          return <SandboxedIframeView key={reg.id} reg={reg} visible={isKeyedMatch} />;
        }

        return null;
      })}
    </div>
  );
};
