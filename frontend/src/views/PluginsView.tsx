import React, { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Puzzle,
  Layers,
  ShieldCheck,
  RefreshCw,
  Play,
  Trash2,
  Box,
  AppWindow,
  Code2,
} from 'lucide-react';
import { useOwlStore } from '../store/useOwlStore';
import {
  SLOT_LABELS,
  SLOT_SHAPES,
  slotRegistry,
  useAllSlotRegistrations,
  type SlotID,
  type SlotTier,
} from '../slots/registry';
import { SandboxedIframeView } from '../slots/SlotHost';
import { Button } from '../components/ui/button';
import { Badge } from '../components/ui/badge';

const DEMO_PLUGIN_ID = 'demo.sandbox-microapp';

const SANDBOX_MICROAPP_SRCDOC = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<style>
  :root {
    --bg: #0d0e11; --card: #15161b; --border: rgba(255,255,255,0.1);
    --fg: #f2f3f5; --muted: #a1a1aa; --btn-bg: #f4f4f5; --btn-fg: #0f1014;
  }
  [data-theme="light"] {
    --bg: #ffffff; --card: #f9f9fa; --border: rgba(24,24,27,0.1);
    --fg: #18181b; --muted: #52525b; --btn-bg: #18181b; --btn-fg: #fafafa;
  }
  body {
    margin: 0; padding: 16px; font-family: -apple-system, BlinkMacSystemFont, sans-serif;
    background: var(--bg); color: var(--fg); font-size: 14px;
  }
  .card {
    background: var(--card); border: 1px solid var(--border);
    border-radius: 12px; padding: 16px; display: flex; flex-direction: column; gap: 12px;
  }
  .row { display: flex; gap: 8px; flex-wrap: wrap; align-items: center; }
  button {
    background: var(--btn-bg); color: var(--btn-fg); border: 0; border-radius: 8px;
    padding: 7px 14px; font-size: 13px; cursor: pointer; font-weight: 500;
  }
  button.outline {
    background: transparent; color: var(--fg); border: 1px solid var(--border);
  }
  input {
    background: var(--bg); color: var(--fg); border: 1px solid var(--border);
    border-radius: 8px; padding: 6px 10px; font-size: 13px; width: 220px;
  }
  .muted { color: var(--muted); font-size: 12.5px; }
  .pill { font-family: monospace; font-size: 11px; padding: 2px 8px; border-radius: 6px; border: 1px solid var(--border); }
</style>
</head>
<body>
  <div class="card">
    <div class="row" style="justify-content: space-between;">
      <strong>Sandboxed Micro-App Preview</strong>
      <span class="pill" id="theme-badge">theme: dark</span>
    </div>
    <div class="muted">
      Isolated iframe view communicating via <code>AgentSDK.ui</code> postMessage bridge with Keep-Alive state preservation.
    </div>
    <div class="row">
      <input id="draft" placeholder="Type here to verify Keep-Alive state…" />
    </div>
    <div class="row">
      <button id="btn-toast">Show Host Toast</button>
      <button class="outline" id="btn-modal">Show Host Modal</button>
      <span class="muted" id="modal-result"></span>
    </div>
  </div>
  <script>
    let seq = 1;
    const pending = new Map();
    function callHost(method, params) {
      return new Promise((resolve, reject) => {
        const id = 'sdk_' + (seq++);
        pending.set(id, { resolve, reject });
        window.parent.postMessage({ channel: 'owl:agent-sdk', id, method, params }, '*');
      });
    }
    window.addEventListener('message', (e) => {
      const msg = e.data;
      if (!msg || msg.channel !== 'owl:agent-sdk') return;
      if (msg.type === 'theme.changed' && msg.payload && msg.payload.theme) {
        document.documentElement.setAttribute('data-theme', msg.payload.theme);
        document.getElementById('theme-badge').textContent = 'theme: ' + msg.payload.theme;
        return;
      }
      if (msg.id && pending.has(msg.id)) {
        const p = pending.get(msg.id);
        pending.delete(msg.id);
        if (msg.error) p.reject(new Error(msg.error));
        else p.resolve(msg.result);
      }
    });
    document.getElementById('btn-toast').onclick = () => {
      callHost('ui.showToast', {
        level: 'success',
        title: 'Sandboxed Micro-App Toast',
        description: 'Delivered cleanly via AgentSDK.ui host bridge.'
      });
    };
    document.getElementById('btn-modal').onclick = async () => {
      const res = await callHost('ui.showModal', {
        title: 'Micro-App Confirmation',
        body: 'Rendered by the Owl host above the iframe boundary.',
        confirmLabel: 'Confirm',
        cancelLabel: 'Cancel'
      });
      document.getElementById('modal-result').textContent =
        res && res.confirmed ? 'Confirmed ✓' : 'Cancelled';
    };
    callHost('ui.getTheme', {}).then((res) => {
      if (res && res.theme) {
        document.documentElement.setAttribute('data-theme', res.theme);
        document.getElementById('theme-badge').textContent = 'theme: ' + res.theme;
      }
    });
  </script>
</body>
</html>`;

export const PluginsView: React.FC = () => {
  const { t } = useTranslation();
  const pluginSlots = useOwlStore((s) => s.pluginSlots);
  const activePluginAppId = useOwlStore((s) => s.activePluginAppId);
  const setActivePluginAppId = useOwlStore((s) => s.setActivePluginAppId);
  const refreshPluginSlots = useOwlStore((s) => s.refreshPluginSlots);
  const pushToast = useOwlStore((s) => s.pushToast);

  const localSlots = useAllSlotRegistrations();
  const [tierFilter, setTierFilter] = useState<'all' | SlotTier>('all');
  const [demoMounted, setDemoMounted] = useState(() =>
    slotRegistry.getAllRegistrations().some((r) => r.pluginId === DEMO_PLUGIN_ID)
  );

  const mergedSlots = useMemo(() => {
    const seen = new Set(localSlots.map((s) => s.id));
    const remoteMapped = pluginSlots
      .filter((p) => !seen.has(p.id))
      .map((p) => ({
        id: p.id,
        pluginId: p.plugin_id,
        slot: p.slot as SlotID,
        tier: p.tier,
        order: p.order,
        title: p.title || p.label || p.id,
        iframe:
          p.tier === 'iframe' && p.url
            ? { title: p.title || p.id, url: p.url, keepAlive: p.keep_alive }
            : undefined,
      }));
    const all = [...localSlots, ...remoteMapped];
    return tierFilter === 'all' ? all : all.filter((item) => item.tier === tierFilter);
  }, [localSlots, pluginSlots, tierFilter]);

  const iframeRegs = useMemo(
    () => localSlots.filter((r) => r.tier === 'iframe' && r.iframe),
    [localSlots]
  );

  const handleMountDemo = () => {
    if (demoMounted) return;
    slotRegistry.register({
      id: `${DEMO_PLUGIN_ID}.status`,
      pluginId: DEMO_PLUGIN_ID,
      slot: 'statusbar.items',
      tier: 'declarative',
      order: 50,
      declarative: {
        kind: 'status',
        label: 'Sandbox Demo',
        icon: 'sparkles',
        tone: 'neutral',
        command: 'demo.ping',
      },
    });
    slotRegistry.register({
      id: `${DEMO_PLUGIN_ID}.app`,
      pluginId: DEMO_PLUGIN_ID,
      slot: 'sidebar.apps',
      tier: 'iframe',
      key: `${DEMO_PLUGIN_ID}.app`,
      order: 90,
      title: 'Sandbox Demo',
      iframe: {
        title: 'Sandbox Demo',
        srcDoc: SANDBOX_MICROAPP_SRCDOC,
        keepAlive: true,
        height: 240,
      },
    });
    setDemoMounted(true);
    pushToast({ level: 'success', title: t('plugins.openDemo') });
  };

  const handleDisposeDemo = () => {
    slotRegistry.disposePlugin(DEMO_PLUGIN_ID);
    setDemoMounted(false);
    if (activePluginAppId?.startsWith(DEMO_PLUGIN_ID)) {
      setActivePluginAppId(null);
    }
    pushToast({ level: 'info', title: t('plugins.closeDemo') });
  };

  const tierMeta = (tier: SlotTier) => {
    if (tier === 'native') {
      return {
        label: t('plugins.tierNative'),
        variant: 'secondary' as const,
        icon: <Code2 className="h-3 w-3" />,
      };
    }
    if (tier === 'declarative') {
      return {
        label: t('plugins.tierDeclarative'),
        variant: 'success' as const,
        icon: <Box className="h-3 w-3" />,
      };
    }
    return {
      label: t('plugins.tierIframe'),
      variant: 'warning' as const,
      icon: <AppWindow className="h-3 w-3" />,
    };
  };

  return (
    <div className="flex flex-1 min-w-0 flex-col bg-canvas overflow-hidden">
      <header className="shrink-0 border-b border-hairline bg-panel/50 px-6 py-4 flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-3">
          <div className="flex h-9 w-9 items-center justify-center rounded-xl border border-hairline bg-elevated text-ink">
            <Puzzle className="h-4.5 w-4.5" />
          </div>
          <div>
            <h1 className="text-base font-semibold text-ink">{t('plugins.title')}</h1>
            <p className="text-xs text-ink-muted">{t('plugins.subtitle')}</p>
          </div>
        </div>

        <div className="flex items-center gap-2">
          {!demoMounted ? (
            <Button onClick={handleMountDemo}>
              <Play className="h-4 w-4" />
              {t('plugins.openDemo')}
            </Button>
          ) : (
            <Button variant="destructive" onClick={handleDisposeDemo}>
              <Trash2 className="h-4 w-4" />
              {t('plugins.closeDemo')}
            </Button>
          )}
          <Button variant="secondary" onClick={() => void refreshPluginSlots()}>
            <RefreshCw className="h-4 w-4" />
            {t('common.refresh')}
          </Button>
        </div>
      </header>

      <div className="flex-1 overflow-y-auto p-6 space-y-6">
        <div className="mx-auto max-w-5xl space-y-6">
          {/* Keep-Alive Sandboxed Micro-App Host Preview */}
          {iframeRegs.length > 0 && (
            <section className="rounded-xl border border-hairline bg-panel/50 overflow-hidden">
              <div className="flex items-center justify-between border-b border-hairline px-4 py-3">
                <div className="flex items-center gap-2">
                  <ShieldCheck className="h-4 w-4 text-emerald-400" />
                  <span className="text-sm font-medium text-ink">
                    {t('plugins.sandboxDemoTitle')}
                  </span>
                </div>
                <div className="flex items-center gap-1">
                  {iframeRegs.map((reg) => {
                    const selected =
                      activePluginAppId === reg.id ||
                      (!activePluginAppId && iframeRegs[0].id === reg.id);
                    return (
                      <button
                        key={reg.id}
                        type="button"
                        onClick={() => setActivePluginAppId(reg.id)}
                        className={`rounded-md px-2.5 py-1 text-xs font-medium ${
                          selected
                            ? 'bg-active text-ink'
                            : 'text-ink-secondary hover:bg-hover'
                        }`}
                      >
                        {reg.iframe?.title ?? reg.id}
                      </button>
                    );
                  })}
                </div>
              </div>
              <div className="p-3 h-64">
                {iframeRegs.map((reg) => {
                  const visible =
                    activePluginAppId === reg.id ||
                    (!activePluginAppId && iframeRegs[0].id === reg.id);
                  return <SandboxedIframeView key={reg.id} reg={reg} visible={visible} />;
                })}
              </div>
            </section>
          )}

          {/* Registered Slots */}
          <section className="space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <Layers className="h-4 w-4 text-ink-secondary" />
                <h2 className="text-sm font-semibold text-ink">
                  {t('plugins.registeredSlots')} ({mergedSlots.length})
                </h2>
              </div>
              <div className="inline-flex rounded-lg border border-hairline bg-panel p-0.5 text-xs">
                {(['all', 'native', 'declarative', 'iframe'] as const).map((tier) => (
                  <button
                    key={tier}
                    type="button"
                    onClick={() => setTierFilter(tier)}
                    className={`rounded-md px-2.5 py-1 transition-colors ${
                      tierFilter === tier
                        ? 'bg-active text-ink font-medium'
                        : 'text-ink-secondary hover:text-ink'
                    }`}
                  >
                    {tier === 'all'
                      ? t('common.global')
                      : tier === 'native'
                      ? t('plugins.tierNative')
                      : tier === 'declarative'
                      ? t('plugins.tierDeclarative')
                      : t('plugins.tierIframe')}
                  </button>
                ))}
              </div>
            </div>

            <div className="overflow-hidden rounded-xl border border-hairline bg-elevated">
              <table className="w-full text-left text-xs border-collapse">
                <thead>
                  <tr className="border-b border-hairline bg-panel/70 text-ink-muted">
                    <th className="px-4 py-2.5 font-medium">{t('plugins.slotLocation')}</th>
                    <th className="px-4 py-2.5 font-medium">Type</th>
                    <th className="px-4 py-2.5 font-medium">Plugin</th>
                    <th className="px-4 py-2.5 font-medium">Title</th>
                  </tr>
                </thead>
                <tbody>
                  {mergedSlots.map((item) => {
                    const meta = tierMeta(item.tier);
                    return (
                      <tr
                        key={item.id}
                        className="border-b border-hairline last:border-0 hover:bg-hover/60"
                      >
                        <td className="px-4 py-3 font-mono text-ink">{item.slot}</td>
                        <td className="px-4 py-3">
                          <Badge variant={meta.variant}>
                            {meta.icon}
                            {meta.label}
                          </Badge>
                        </td>
                        <td className="px-4 py-3 font-mono text-ink-secondary">
                          {item.pluginId}
                        </td>
                        <td className="px-4 py-3 text-ink">{item.title || item.id}</td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </section>

          {/* Core Slot Map */}
          <section className="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-4">
            {(Object.keys(SLOT_LABELS) as SlotID[]).map((slotId) => (
              <div
                key={slotId}
                className="rounded-xl border border-hairline bg-panel/50 p-3.5 space-y-1.5"
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="font-mono text-xs font-medium text-ink truncate">
                    {slotId}
                  </span>
                  <span className="rounded bg-elevated border border-hairline px-1.5 py-0.5 font-mono text-[10px] text-ink-muted">
                    {SLOT_SHAPES[slotId]}
                  </span>
                </div>
                <p className="text-xs text-ink-secondary">{SLOT_LABELS[slotId]}</p>
              </div>
            ))}
          </section>
        </div>
      </div>
    </div>
  );
};
