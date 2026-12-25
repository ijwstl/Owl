import React, { Suspense, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { AlertCircle, Loader2 } from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type { ActivePluginFileEditor, PluginFileContent } from '../types/owl';

const LazyExcalidrawFileEditor = React.lazy(() => import('./ExcalidrawFileEditor'));

export interface FileEditorBridge {
  pluginId: string;
  filePath: string;
  sessionId?: string;
  workspaceId?: string;
  readFile: () => Promise<PluginFileContent>;
  saveFile: (payload: { content?: string; base64?: string }) => Promise<PluginFileContent>;
  showToast: (
    level: 'info' | 'success' | 'warn' | 'error',
    title: string,
    description?: string
  ) => void;
}

export interface FileEditorRendererProps {
  editor: ActivePluginFileEditor;
  bridge: FileEditorBridge;
  theme: 'dark' | 'light';
  saveSignal: number;
  onDirtyChange: (dirty: boolean) => void;
  onReadOnlyChange: (readOnly: boolean) => void;
  onSavingChange: (saving: boolean) => void;
  onSaved?: () => void;
}

/**
 * Finds the highest-precedence enabled plugin file editor matching filePath.
 * Longer compound extensions (e.g. ".excalidraw.svg") always beat shorter suffixes (".svg"),
 * breaking ties by descending plugin priority.
 */
export function matchFileEditorForPath(
  filePath: string | null | undefined,
  editors: ActivePluginFileEditor[]
): ActivePluginFileEditor | null {
  if (!filePath || !editors.length) return null;
  const cleaned = filePath
    .trim()
    .replace(/^file:\/\//i, '')
    .replace(/#L\d+(?:-L?\d+)?$/i, '')
    .replace(/:\d+(?:-\d+)?$/, '');
  const base = (cleaned.split(/[\\/]/).pop() || cleaned).toLowerCase();
  if (!base) return null;

  let best: ActivePluginFileEditor | null = null;
  let bestExtLen = -1;
  let bestPriority = Number.NEGATIVE_INFINITY;

  for (const ed of editors) {
    for (const rawExt of ed.extensions || []) {
      const ext = rawExt.trim().toLowerCase();
      if (!ext || !ext.startsWith('.')) continue;
      if (base.endsWith(ext) && base.length > ext.length) {
        const prio = ed.priority ?? 0;
        if (ext.length > bestExtLen || (ext.length === bestExtLen && prio > bestPriority)) {
          best = ed;
          bestExtLen = ext.length;
          bestPriority = prio;
        }
      }
    }
  }
  return best;
}

const FILE_EDITOR_SANDBOX_CSP =
  `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data: blob:; connect-src 'none';" />`;

async function assembleSandboxedEditorDoc(pluginUrl: string): Promise<string> {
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
    throw new Error(`HTTP ${resp.status} loading file editor plugin`);
  }
  let html = await resp.text();
  const baseDir = fullUrl.slice(0, fullUrl.lastIndexOf('/') + 1);

  const scriptRe = /<script\b[^>]*\bsrc=["']([^"']+)["'][^>]*>\s*<\/script>/gi;
  for (const m of Array.from(html.matchAll(scriptRe))) {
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
      // ignore optional script
    }
  }

  const styleRe = /<link\b[^>]*rel=["']stylesheet["'][^>]*href=["']([^"']+)["'][^>]*\/?>/gi;
  for (const m of Array.from(html.matchAll(styleRe))) {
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
      // ignore optional stylesheet
    }
  }

  if (/<head\b[^>]*>/i.test(html)) {
    html = html.replace(/<head\b[^>]*>/i, (headTag) => `${headTag}\n${FILE_EDITOR_SANDBOX_CSP}`);
  } else {
    html = `${FILE_EDITOR_SANDBOX_CSP}\n${html}`;
  }
  return html;
}

/**
 * L3 Sandboxed iframe host for third-party custom file editor plugins (`file_editors`).
 * Bridges strictly scoped file.meta / file.read / file.save / editor.setDirty / theme messages
 * over postMessage (`channel: 'owl:agent-sdk'`) backed by permission-checked backend SDK routes.
 */
const SandboxedFileEditorView: React.FC<FileEditorRendererProps> = ({
  editor,
  bridge,
  theme,
  saveSignal,
  onDirtyChange,
  onReadOnlyChange,
  onSavingChange,
  onSaved,
}) => {
  const iframeRef = useRef<HTMLIFrameElement | null>(null);
  const [resolvedDoc, setResolvedDoc] = useState<string | null>(null);
  const [loadErr, setLoadErr] = useState<string | null>(null);
  const lastSaveSignalRef = useRef(saveSignal);

  useEffect(() => {
    if (!editor.url) {
      setLoadErr('File editor plugin missing entry URL');
      return;
    }
    let cancelled = false;
    setLoadErr(null);
    setResolvedDoc(null);
    void assembleSandboxedEditorDoc(editor.url)
      .then((doc) => {
        if (!cancelled) setResolvedDoc(doc);
      })
      .catch((err) => {
        if (!cancelled) setLoadErr(err instanceof Error ? err.message : String(err));
      });
    return () => {
      cancelled = true;
    };
  }, [editor.url]);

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

  useEffect(() => {
    if (saveSignal > lastSaveSignalRef.current) {
      lastSaveSignalRef.current = saveSignal;
      iframeRef.current?.contentWindow?.postMessage(
        {
          channel: 'owl:agent-sdk',
          type: 'editor.requestSave',
          payload: { path: bridge.filePath },
        },
        '*'
      );
    }
  }, [saveSignal, bridge.filePath]);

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
        case 'file.meta': {
          const name = bridge.filePath.split(/[\\/]/).pop() || bridge.filePath;
          reply({
            path: bridge.filePath,
            name,
            can_edit: editor.can_edit,
            plugin_id: editor.plugin_id,
          });
          break;
        }

        case 'file.read': {
          void bridge
            .readFile()
            .then((file) => {
              onReadOnlyChange(Boolean(file.read_only));
              reply(file);
            })
            .catch((err) => reply(undefined, err instanceof Error ? err.message : String(err)));
          break;
        }

        case 'file.save': {
          onSavingChange(true);
          const content =
            typeof msg.params?.content === 'string' ? msg.params.content : undefined;
          const base64 =
            typeof msg.params?.base64 === 'string' ? msg.params.base64 : undefined;
          void bridge
            .saveFile({ content, base64 })
            .then((saved) => {
              onDirtyChange(false);
              onSaved?.();
              reply(saved);
            })
            .catch((err) => reply(undefined, err instanceof Error ? err.message : String(err)))
            .finally(() => onSavingChange(false));
          break;
        }

        case 'editor.setDirty': {
          onDirtyChange(Boolean(msg.params?.dirty));
          reply({ ok: true });
          break;
        }

        case 'ui.getTheme': {
          reply({ theme: useOwlStore.getState().theme });
          break;
        }

        case 'ui.showToast': {
          const rawLevel = String(msg.params?.level ?? 'info');
          const level =
            rawLevel === 'success' || rawLevel === 'warn' || rawLevel === 'error'
              ? rawLevel
              : 'info';
          const title = String(msg.params?.title ?? editor.title);
          const description = msg.params?.description ? String(msg.params.description) : undefined;
          bridge.showToast(level, title, description);
          reply({ ok: true });
          break;
        }

        case 'storage.get':
        case 'storage.set':
        case 'storage.delete':
        case 'storage.list':
        case 'plugin.command': {
          void owlApi
            .callPluginSDK(editor.plugin_id, msg.method, msg.params ?? {})
            .then((res) => reply(res))
            .catch((err) => reply(undefined, err instanceof Error ? err.message : String(err)));
          break;
        }

        default:
          reply(undefined, `Unsupported FileEditor AgentSDK method: ${msg.method}`);
          break;
      }
    };

    window.addEventListener('message', onMessage);
    return () => window.removeEventListener('message', onMessage);
  }, [bridge, editor.can_edit, editor.plugin_id, editor.title, onDirtyChange, onReadOnlyChange, onSaved, onSavingChange]);

  if (loadErr) {
    return (
      <div className="flex h-full w-full flex-col items-center justify-center gap-2 bg-canvas p-6 text-center text-xs text-rose-500">
        <AlertCircle className="h-5 w-5" />
        <p>{loadErr}</p>
      </div>
    );
  }

  if (resolvedDoc === null) {
    return (
      <div className="flex h-full w-full items-center justify-center bg-canvas text-ink-muted">
        <Loader2 className="h-4 w-4 animate-spin" />
      </div>
    );
  }

  return (
    <iframe
      ref={iframeRef}
      title={`${editor.title} - ${bridge.filePath}`}
      srcDoc={resolvedDoc}
      sandbox="allow-scripts allow-forms"
      onLoad={() => {
        iframeRef.current?.contentWindow?.postMessage(
          {
            channel: 'owl:agent-sdk',
            type: 'editor.init',
            payload: {
              path: bridge.filePath,
              name: bridge.filePath.split(/[\\/]/).pop() || bridge.filePath,
              can_edit: editor.can_edit,
              theme: useOwlStore.getState().theme,
            },
          },
          '*'
        );
      }}
      className="h-full w-full border-0 bg-canvas"
    />
  );
};

interface FileEditorHostProps {
  editor: ActivePluginFileEditor;
  filePath: string;
  sessionId?: string;
  workspaceId?: string;
  saveSignal: number;
  onDirtyChange: (dirty: boolean) => void;
  onReadOnlyChange: (readOnly: boolean) => void;
  onSavingChange: (saving: boolean) => void;
  onSaved?: () => void;
}

/**
 * Unified custom file editor host bridging both built-in native editors (e.g. Excalidraw)
 * and third-party sandboxed iframe file editor plugins through Owl's audited plugin SDK.
 */
export const FileEditorHost: React.FC<FileEditorHostProps> = ({
  editor,
  filePath,
  sessionId,
  workspaceId,
  saveSignal,
  onDirtyChange,
  onReadOnlyChange,
  onSavingChange,
  onSaved,
}) => {
  const { t } = useTranslation();
  const theme = useOwlStore((s) => s.theme);
  const pushToast = useOwlStore((s) => s.pushToast);

  const bridge = useMemo<FileEditorBridge>(
    () => ({
      pluginId: editor.plugin_id,
      filePath,
      sessionId,
      workspaceId,
      readFile: async () => {
        const res = await owlApi.callPluginSDK(editor.plugin_id, 'file.read', {
          path: filePath,
          session_id: sessionId,
          workspace_id: workspaceId,
        });
        return res as PluginFileContent;
      },
      saveFile: async (payload) => {
        const res = await owlApi.callPluginSDK(editor.plugin_id, 'file.save', {
          path: filePath,
          session_id: sessionId,
          workspace_id: workspaceId,
          ...(payload.content !== undefined ? { content: payload.content } : {}),
          ...(payload.base64 !== undefined ? { base64: payload.base64 } : {}),
        });
        return res as PluginFileContent;
      },
      showToast: (level, title, description) => {
        pushToast({
          level,
          title,
          description,
          source: `plugin:${editor.plugin_id}`,
        });
      },
    }),
    [editor.plugin_id, filePath, sessionId, workspaceId, pushToast]
  );

  if (editor.native_key === 'excalidraw') {
    return (
      <Suspense
        fallback={
          <div className="flex h-full w-full items-center justify-center gap-2 bg-canvas text-sm text-ink-muted">
            <Loader2 className="h-4 w-4 animate-spin" />
            <span>{t('filePreview.loading')}</span>
          </div>
        }
      >
        <LazyExcalidrawFileEditor
          editor={editor}
          bridge={bridge}
          theme={theme}
          saveSignal={saveSignal}
          onDirtyChange={onDirtyChange}
          onReadOnlyChange={onReadOnlyChange}
          onSavingChange={onSavingChange}
          onSaved={onSaved}
        />
      </Suspense>
    );
  }

  return (
    <SandboxedFileEditorView
      editor={editor}
      bridge={bridge}
      theme={theme}
      saveSignal={saveSignal}
      onDirtyChange={onDirtyChange}
      onReadOnlyChange={onReadOnlyChange}
      onSavingChange={onSavingChange}
      onSaved={onSaved}
    />
  );
};
