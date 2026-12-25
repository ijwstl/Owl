import React, { useCallback, useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { AlertCircle, Loader2 } from 'lucide-react';
import {
  Excalidraw,
  exportToBlob,
  exportToSvg,
  loadFromBlob,
  restore,
  serializeAsJSON,
} from '@excalidraw/excalidraw';
import '@excalidraw/excalidraw/index.css';
import type { FileEditorRendererProps } from './FileEditorHost';

// Ensure Excalidraw loads bundled fonts offline from Owl's embedded asset directory.
if (typeof window !== 'undefined') {
  const w = window as unknown as { EXCALIDRAW_ASSET_PATH?: string };
  if (!w.EXCALIDRAW_ASSET_PATH) {
    w.EXCALIDRAW_ASSET_PATH = '/excalidraw-assets/';
  }
}

type ExcalidrawAPIRef = {
  getSceneElements: () => readonly Record<string, unknown>[];
  getAppState: () => Record<string, unknown>;
  getFiles: () => Record<string, unknown>;
  scrollToContent: (
    target?: unknown,
    opts?: { fitToViewport?: boolean; viewportZoomFactor?: number; animate?: boolean }
  ) => void;
};

type LoadedSceneData = {
  elements: readonly Record<string, unknown>[];
  appState: Record<string, unknown>;
  files: Record<string, unknown>;
};

function base64ToBytes(b64: string): Uint8Array {
  const binary = atob(b64);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) {
    bytes[i] = binary.charCodeAt(i);
  }
  return bytes;
}

async function blobToBase64(blob: Blob): Promise<string> {
  const buf = await blob.arrayBuffer();
  const bytes = new Uint8Array(buf);
  let binary = '';
  const chunkSize = 0x8000;
  for (let i = 0; i < bytes.length; i += chunkSize) {
    binary += String.fromCharCode(...bytes.subarray(i, i + chunkSize));
  }
  return btoa(binary);
}

function computeSceneSignature(
  elements: readonly Record<string, unknown>[],
  appState: Record<string, unknown>,
  files: Record<string, unknown>
): string {
  let activeCount = 0;
  let versionSum = 0;
  let nonceSum = 0;
  for (const el of elements) {
    if (el.isDeleted) continue;
    activeCount++;
    versionSum += typeof el.version === 'number' ? el.version : 0;
    nonceSum += typeof el.versionNonce === 'number' ? el.versionNonce : 0;
  }
  const bg = typeof appState.viewBackgroundColor === 'string' ? appState.viewBackgroundColor : '';
  const fileCount = files ? Object.keys(files).length : 0;
  return `${activeCount}:${versionSum}:${nonceSum}:${bg}:${fileCount}`;
}

function detectExcalidrawFormat(filePath: string): 'json' | 'svg' | 'png' {
  const lower = filePath.toLowerCase().trim();
  if (lower.endsWith('.excalidraw.svg')) return 'svg';
  if (lower.endsWith('.excalidraw.png')) return 'png';
  return 'json';
}

const ExcalidrawFileEditor: React.FC<FileEditorRendererProps> = ({
  bridge,
  theme,
  saveSignal,
  onDirtyChange,
  onReadOnlyChange,
  onSavingChange,
  onSaved,
}) => {
  const { t, i18n } = useTranslation();
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [readOnly, setReadOnly] = useState(false);
  const [initialData, setInitialData] = useState<LoadedSceneData | null>(null);

  const apiRef = useRef<ExcalidrawAPIRef | null>(null);
  const savedSignatureRef = useRef<string>('');
  const dirtyRef = useRef<boolean>(false);
  const savingRef = useRef<boolean>(false);
  const lastSaveSignalRef = useRef<number>(saveSignal);
  const hasFittedRef = useRef<boolean>(false);

  const setDirty = useCallback(
    (next: boolean) => {
      if (dirtyRef.current !== next) {
        dirtyRef.current = next;
        onDirtyChange(next);
      }
    },
    [onDirtyChange]
  );

  // Load scene strictly through the host-governed FileEditorBridge
  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError(null);
    setInitialData(null);
    hasFittedRef.current = false;
    setDirty(false);

    const load = async () => {
      try {
        const file = await bridge.readFile();
        if (cancelled) return;

        const ro = Boolean(file.read_only);
        setReadOnly(ro);
        onReadOnlyChange(ro);

        const format = detectExcalidrawFormat(file.name || bridge.filePath);
        let restored: LoadedSceneData;

        if (format === 'svg') {
          const blob = new Blob([file.content || ''], { type: 'image/svg+xml' });
          const scene = await loadFromBlob(blob, null, null);
          restored = {
            elements: (scene.elements ?? []) as unknown as readonly Record<string, unknown>[],
            appState: (scene.appState ?? {}) as unknown as Record<string, unknown>,
            files: (scene.files ?? {}) as unknown as Record<string, unknown>,
          };
        } else if (format === 'png') {
          if (!file.base64) {
            throw new Error(t('filePreview.excalidrawInvalidScene'));
          }
          const bytes = base64ToBytes(file.base64);
          const blob = new Blob([bytes.buffer as ArrayBuffer], { type: 'image/png' });
          const scene = await loadFromBlob(blob, null, null);
          restored = {
            elements: (scene.elements ?? []) as unknown as readonly Record<string, unknown>[],
            appState: (scene.appState ?? {}) as unknown as Record<string, unknown>,
            files: (scene.files ?? {}) as unknown as Record<string, unknown>,
          };
        } else {
          const rawText = (file.content || '').trim();
          if (!rawText) {
            const empty = restore({ elements: [], appState: {}, files: {} }, null, null);
            restored = {
              elements: (empty.elements ?? []) as unknown as readonly Record<string, unknown>[],
              appState: (empty.appState ?? {}) as unknown as Record<string, unknown>,
              files: (empty.files ?? {}) as unknown as Record<string, unknown>,
            };
          } else {
            const parsed = JSON.parse(rawText) as {
              elements?: unknown[];
              appState?: Record<string, unknown>;
              files?: Record<string, unknown>;
            };
            const normalized = restore(
              {
                elements: (Array.isArray(parsed.elements) ? parsed.elements : []) as never,
                appState: (parsed.appState && typeof parsed.appState === 'object'
                  ? parsed.appState
                  : {}) as never,
                files: (parsed.files && typeof parsed.files === 'object'
                  ? parsed.files
                  : {}) as never,
              },
              null,
              null
            );
            restored = {
              elements: (normalized.elements ?? []) as unknown as readonly Record<string, unknown>[],
              appState: (normalized.appState ?? {}) as unknown as Record<string, unknown>,
              files: (normalized.files ?? {}) as unknown as Record<string, unknown>,
            };
          }
        }

        if (cancelled) return;
        savedSignatureRef.current = computeSceneSignature(
          restored.elements,
          restored.appState,
          restored.files
        );
        setInitialData(restored);
        setLoading(false);
      } catch (err) {
        if (!cancelled) {
          setError(err instanceof Error ? err.message : String(err));
          setLoading(false);
        }
      }
    };

    void load();
    return () => {
      cancelled = true;
    };
  }, [bridge, onReadOnlyChange, setDirty, t]);

  // Fit scene to viewport once the Excalidraw API mounts with loaded elements
  useEffect(() => {
    if (!initialData || loading || hasFittedRef.current) return;
    const timer = window.setTimeout(() => {
      if (apiRef.current && initialData.elements.length > 0 && !hasFittedRef.current) {
        hasFittedRef.current = true;
        try {
          apiRef.current.scrollToContent(initialData.elements, {
            fitToViewport: true,
            viewportZoomFactor: 0.9,
            animate: false,
          });
        } catch {
          // ignore viewport fit error on empty scenes
        }
      }
    }, 60);
    return () => window.clearTimeout(timer);
  }, [initialData, loading]);

  const handleSave = useCallback(async () => {
    const api = apiRef.current;
    if (!api || readOnly || savingRef.current) return;

    savingRef.current = true;
    onSavingChange(true);
    try {
      const elements = api.getSceneElements();
      const appState = api.getAppState();
      const files = api.getFiles();
      const format = detectExcalidrawFormat(bridge.filePath);

      if (format === 'svg') {
        const svgEl = await exportToSvg({
          elements: elements as never,
          appState: {
            ...appState,
            exportEmbedScene: true,
            exportWithDarkMode: false,
          } as never,
          files: files as never,
        });
        const xml = new XMLSerializer().serializeToString(svgEl);
        await bridge.saveFile({ content: xml });
      } else if (format === 'png') {
        const blob = await exportToBlob({
          elements: elements as never,
          appState: {
            ...appState,
            exportEmbedScene: true,
          } as never,
          files: files as never,
          mimeType: 'image/png',
        });
        const base64 = await blobToBase64(blob);
        await bridge.saveFile({ base64 });
      } else {
        const jsonText = serializeAsJSON(
          elements as never,
          appState as never,
          files as never,
          'local'
        );
        await bridge.saveFile({ content: jsonText });
      }

      savedSignatureRef.current = computeSceneSignature(elements, appState, files);
      setDirty(false);
      bridge.showToast('success', t('filePreview.editorSaved'));
      onSaved?.();
    } catch (err) {
      bridge.showToast(
        'error',
        t('filePreview.editorSaveFailed'),
        err instanceof Error ? err.message : String(err)
      );
    } finally {
      savingRef.current = false;
      onSavingChange(false);
    }
  }, [bridge, onSaved, onSavingChange, readOnly, setDirty, t]);

  useEffect(() => {
    if (saveSignal > lastSaveSignalRef.current) {
      lastSaveSignalRef.current = saveSignal;
      void handleSave();
    }
  }, [saveSignal, handleSave]);

  if (loading) {
    return (
      <div className="flex h-full w-full items-center justify-center gap-2 bg-canvas text-sm text-ink-muted">
        <Loader2 className="h-4 w-4 animate-spin" />
        <span>{t('filePreview.loading')}</span>
      </div>
    );
  }

  if (error || !initialData) {
    return (
      <div className="flex h-full w-full flex-col items-center justify-center gap-2 bg-canvas p-6 text-center">
        <AlertCircle className="h-7 w-7 text-rose-500" />
        <p className="text-sm font-medium text-ink">{t('filePreview.loadFailed')}</p>
        {error && (
          <p className="max-w-lg font-mono text-xs text-ink-muted break-all">{error}</p>
        )}
      </div>
    );
  }

  const langCode = i18n.language?.toLowerCase().startsWith('zh') ? 'zh-CN' : 'en';

  return (
    <div className="relative h-full w-full overflow-hidden">
      <Excalidraw
        excalidrawAPI={(api) => {
          apiRef.current = api as unknown as ExcalidrawAPIRef;
        }}
        initialData={{
          elements: initialData.elements as never,
          appState: {
            ...initialData.appState,
            theme,
          } as never,
          files: initialData.files as never,
          scrollToContent: true,
        }}
        theme={theme}
        langCode={langCode}
        viewModeEnabled={readOnly}
        UIOptions={{
          canvasActions: {
            loadScene: false,
            saveToActiveFile: false,
            export: { saveFileToDisk: true },
            toggleTheme: false,
          },
        }}
        onChange={(elements, appState, files) => {
          if (readOnly) return;
          const sig = computeSceneSignature(
            elements as unknown as readonly Record<string, unknown>[],
            appState as unknown as Record<string, unknown>,
            files as unknown as Record<string, unknown>
          );
          if (!savedSignatureRef.current) {
            savedSignatureRef.current = sig;
            return;
          }
          setDirty(sig !== savedSignatureRef.current);
        }}
      />
    </div>
  );
};

export default ExcalidrawFileEditor;
