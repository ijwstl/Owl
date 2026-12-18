import React, { useEffect, useRef, useState } from 'react';
import { Sparkles, Terminal, Blocks, Activity, Puzzle, AlertCircle, Loader2 } from 'lucide-react';
import { owlApi } from '../api/client';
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

const SANDBOX_META_CSP =
  `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; connect-src 'none';" />`;

async function assembleSandboxedPluginDoc(pluginUrl: string): Promise<string> {
  const apiBase =
    (typeof window !== 'undefined' && window.__OWL_API_BASE__) ||
    (import.meta.env.VITE_OWL_API_BASE as string | undefined) ||
    '';
  const fullUrl =
    pluginUrl.startsWith('http://') || pluginUrl.startsWith('https://')
      ? pluginUrl
      : `${apiBase}${pluginUrl}`;

  const resp = await fetch(fullUrl);
  if (!resp.ok) {
    throw new Error(`HTTP ${resp.status} loading plugin view`);
  }
  let html = await resp.text();
  const baseDir = fullUrl.slice(0, fullUrl.lastIndexOf('/') + 1);

  // Inline local relative <script src="./..."></script> from the same plugin directory
  // so opaque-origin sandbox="allow-scripts allow-forms" iframes execute cleanly under strict CSP.
  const scriptRe = /<script\b[^>]*\bsrc=["']([^"']+)["'][^>]*>\s*<\/script>/gi;
  const scriptMatches = Array.from(html.matchAll(scriptRe));
  for (const m of scriptMatches) {
    const rawSrc = m[1].trim();
    if (/^(https?:|data:|javascript:|\/\/)/i.test(rawSrc) || rawSrc.includes('..')) {
      html = html.replace(m[0], '');
      continue;
    }
    const cleanRel = rawSrc.replace(/^\.\//, '');
    try {
      const sResp = await fetch(baseDir + cleanRel);
      if (sResp.ok) {
        const js = (await sResp.text()).replace(/<\/script>/gi, '<\\/script>');
        html = html.replace(m[0], `<script>${js}</script>`);
      }
    } catch {
      // ignore missing optional script
    }
  }

  // Inline local relative <link rel="stylesheet" href="./...">
  const styleRe = /<link\b[^>]*rel=["']stylesheet["'][^>]*href=["']([^"']+)["'][^>]*\/?>/gi;
  const styleMatches = Array.from(html.matchAll(styleRe));
  for (const m of styleMatches) {
    const rawHref = m[1].trim();
    if (/^(https?:|data:|\/\/)/i.test(rawHref) || rawHref.includes('..')) {
      html = html.replace(m[0], '');
      continue;
    }
    const cleanRel = rawHref.replace(/^\.\//, '');
    try {
      const cResp = await fetch(baseDir + cleanRel);
      if (cResp.ok) {
        const css = await cResp.text();
        html = html.replace(m[0], `<style>${css}</style>`);
      }
    } catch {
      // ignore
    }
  }

  if (/<head\b[^>]*>/i.test(html)) {
    html = html.replace(/<head\b[^>]*>/i, (headTag) => `${headTag}\n${SANDBOX_META_CSP}`);
  } else {
    html = `${SANDBOX_META_CSP}\n${html}`;
  }
  return html;
}

/**
 * L3 Sandboxed iframe host with Keep-Alive retention and host-governed window.AgentSDK postMessage bridge.
 * Runs in an opaque-origin sandbox ("allow-scripts allow-forms" — never allow-same-origin) so
 * micro-apps cannot touch host DOM, cookies, or localStorage; all privileged calls are permission-gated
 * and audited via POST /api/v1/plugins/:id/sdk.
 */
export const SandboxedIframeView: React.FC<{
  reg: SlotRegistration;
  visible: boolean;
}> = ({ reg, visible }) => {
  const iframeRef = useRef<HTMLIFrameElement | null>(null);
  const theme = useOwlStore((s) => s.theme);
  const pushToast = useOwlStore((s) => s.pushToast);
  const openModal = useOwlStore((s) => s.openModal);

  const spec = reg.iframe;
  const [resolvedDoc, setResolvedDoc] = useState<string | null>(spec?.srcDoc ?? null);
  const [loadErr, setLoadErr] = useState<string | null>(null);

  useEffect(() => {
    if (!spec) return;
    if (spec.srcDoc) {
      setResolvedDoc(spec.srcDoc);
      setLoadErr(null);
      return;
    }
    if (!spec.url) return;

    let cancelled = false;
    setLoadErr(null);
    void assembleSandboxedPluginDoc(spec.url)
      .then((doc) => {
        if (!cancelled) setResolvedDoc(doc);
      })
      .catch((err) => {
        if (!cancelled) setLoadErr(err instanceof Error ? err.message : String(err));
      });
    return () => {
      cancelled = true;
    };
  }, [spec?.srcDoc, spec?.url]);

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
          const title = String(msg.params?.title ?? reg.iframe?.title ?? reg.pluginId);
          pushToast({
            level,
            title,
            description: msg.params?.description ? String(msg.params.description) : undefined,
            source: `plugin:${reg.pluginId}`,
          });
          void owlApi.callPluginSDK(reg.pluginId, 'ui.audit', {
            action: 'ui.showToast',
            summary: title,
          }).catch(() => {});
          reply({ ok: true });
          break;
        }

        case 'ui.showModal': {
          const title = String(msg.params?.title ?? reg.iframe?.title ?? 'Plugin Dialog');
          openModal({
            title,
            body: msg.params?.body ? String(msg.params.body) : undefined,
            source: `plugin:${reg.pluginId}`,
            confirmLabel: msg.params?.confirmLabel ? String(msg.params.confirmLabel) : 'Confirm',
            cancelLabel: msg.params?.cancelLabel ? String(msg.params.cancelLabel) : 'Cancel',
            danger: Boolean(msg.params?.danger),
            onConfirm: () => reply({ confirmed: true }),
            onCancel: () => reply({ confirmed: false }),
          });
          void owlApi.callPluginSDK(reg.pluginId, 'ui.audit', {
            action: 'ui.showModal',
            summary: title,
          }).catch(() => {});
          break;
        }

        case 'ui.getTheme': {
          reply({ theme: useOwlStore.getState().theme });
          break;
        }

        case 'storage.get':
        case 'storage.set':
        case 'storage.delete':
        case 'storage.list':
        case 'session.list':
        case 'workspace.list':
        case 'plugin.command': {
          void owlApi
            .callPluginSDK(reg.pluginId, msg.method, msg.params ?? {})
            .then((res) => reply(res))
            .catch((err) => reply(undefined, err instanceof Error ? err.message : String(err)));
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

  if (!spec) return null;

  return (
    <div
      className={visible ? 'h-full w-full flex flex-col' : 'hidden'}
      data-slot-iframe-id={reg.id}
    >
      {loadErr ? (
        <div className="flex flex-1 flex-col items-center justify-center gap-2 p-6 text-center text-xs text-rose-400">
          <AlertCircle className="h-5 w-5" />
          <p>{loadErr}</p>
        </div>
      ) : resolvedDoc === null ? (
        <div className="flex flex-1 items-center justify-center gap-2 text-xs text-ink-muted">
          <Loader2 className="h-4 w-4 animate-spin" />
        </div>
      ) : (
        <iframe
          ref={iframeRef}
          title={spec.title}
          srcDoc={resolvedDoc}
          sandbox="allow-scripts allow-forms"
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
      )}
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
      return;
    }
    void owlApi
      .invokePluginCommand(reg.pluginId, command, {
        slot_id: slotId,
        session_id: sessionId ?? undefined,
        workspace_id: workspaceId ?? undefined,
        ...(payload ?? {}),
      })
      .catch((err) => {
        pushToast({
          level: 'error',
          title: `Plugin command failed: ${command}`,
          description: err instanceof Error ? err.message : String(err),
          source: `plugin:${reg.pluginId}`,
        });
      });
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
