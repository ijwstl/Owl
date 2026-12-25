import React, { useCallback, useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  ArrowUp,
  Check,
  Folder,
  HardDrive,
  Home,
  Loader2,
  Plus,
  RefreshCw,
} from 'lucide-react';
import { owlApi } from '../api/client';
import type { DirBrowseResult } from '../types/owl';
import { Button } from './ui/button';
import { Input } from './ui/input';

interface RemoteDirPickerProps {
  hostId: string;
  selectedPaths: string[];
  onAddPath: (path: string) => void;
  compact?: boolean;
}

export const RemoteDirPicker: React.FC<RemoteDirPickerProps> = ({
  hostId,
  selectedPaths,
  onAddPath,
  compact = false,
}) => {
  const { t } = useTranslation();
  const [result, setResult] = useState<DirBrowseResult | null>(null);
  const [pathInput, setPathInput] = useState('');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [showHidden, setShowHidden] = useState(false);

  const loadDir = useCallback(
    async (targetPath?: string) => {
      setLoading(true);
      setError(null);
      try {
        const res = await owlApi.browseDirs(targetPath, hostId);
        setResult(res);
        setPathInput(res.current_path);
      } catch (err) {
        setError(err instanceof Error ? err.message : String(err));
      } finally {
        setLoading(false);
      }
    },
    [hostId]
  );

  useEffect(() => {
    void loadDir('');
  }, [loadDir]);

  const selectedSet = new Set(selectedPaths);
  const visibleEntries = (result?.entries ?? []).filter((e) => showHidden || !e.is_hidden);

  return (
    <div className="rounded-xl border border-hairline bg-canvas overflow-hidden">
      {/* Toolbar: Home / Roots / Up / Path input */}
      <div className="flex flex-wrap items-center gap-1.5 border-b border-hairline bg-sidebar/60 px-2.5 py-2">
        {result?.home_path && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={() => void loadDir(result.home_path)}
            title={t('hosts.remoteDirHome')}
            className="h-7 px-2 text-xs gap-1"
          >
            <Home className="h-3.5 w-3.5" />
            {!compact && <span>{t('hosts.remoteDirHome')}</span>}
          </Button>
        )}
        {(result?.roots ?? []).length > 1 ? (
          (result?.roots ?? []).slice(0, 6).map((root) => (
            <Button
              key={root}
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => void loadDir(root)}
              className="h-7 px-1.5 text-xs font-mono gap-1"
            >
              <HardDrive className="h-3 w-3 text-ink-muted" />
              <span>{root}</span>
            </Button>
          ))
        ) : (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={() => void loadDir('/')}
            className="h-7 px-2 text-xs font-mono"
            title="/"
          >
            /
          </Button>
        )}
        <Button
          type="button"
          variant="ghost"
          size="sm"
          disabled={!result?.parent_path || loading}
          onClick={() => result?.parent_path && void loadDir(result.parent_path)}
          title={t('hosts.remoteDirUp')}
          className="h-7 px-2 text-xs gap-1"
        >
          <ArrowUp className="h-3.5 w-3.5" />
          {!compact && <span>{t('hosts.remoteDirUp')}</span>}
        </Button>
        <div className="flex-1 min-w-[140px] flex items-center gap-1">
          <Input
            value={pathInput}
            onChange={(e) => setPathInput(e.target.value)}
            onKeyDown={(e) => {
              if (e.nativeEvent.isComposing || e.keyCode === 229) return;
              if (e.key === 'Enter') {
                e.preventDefault();
                void loadDir(pathInput.trim());
              }
            }}
            placeholder={t('hosts.remoteDirPathPlaceholder')}
            className="h-7 font-mono text-xs bg-canvas"
          />
          <Button
            type="button"
            variant="ghost"
            size="icon"
            onClick={() => void loadDir(pathInput.trim())}
            disabled={loading}
            className="h-7 w-7 shrink-0"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
          </Button>
        </div>
      </div>

      {/* Current directory action strip */}
      {result?.current_path && result.current_path !== '/' && (
        <div className="flex items-center justify-between gap-2 border-b border-hairline px-2.5 py-1.5 bg-elevated/40 text-xs">
          <span className="font-mono text-ink-secondary truncate" title={result.current_path}>
            {result.current_path}
          </span>
          <div className="flex items-center gap-2 shrink-0">
            <label className="inline-flex items-center gap-1 text-[11px] text-ink-muted cursor-pointer">
              <input
                type="checkbox"
                checked={showHidden}
                onChange={(e) => setShowHidden(e.target.checked)}
                className="rounded border-hairline"
              />
              <span>{t('hosts.remoteDirShowHidden')}</span>
            </label>
            <Button
              type="button"
              variant="secondary"
              size="sm"
              disabled={selectedSet.has(result.current_path)}
              onClick={() => onAddPath(result.current_path)}
              className="h-6 px-2 text-[11px] gap-1"
            >
              {selectedSet.has(result.current_path) ? (
                <>
                  <Check className="h-3 w-3 text-emerald-500" />
                  <span>{t('hosts.remoteDirAdded')}</span>
                </>
              ) : (
                <>
                  <Plus className="h-3 w-3" />
                  <span>{t('hosts.remoteDirSelectCurrent')}</span>
                </>
              )}
            </Button>
          </div>
        </div>
      )}

      {/* Subdirectory entries */}
      <div className={`${compact ? 'max-h-40' : 'max-h-52'} overflow-y-auto divide-y divide-hairline/40`}>
        {loading && !result ? (
          <div className="flex items-center justify-center gap-2 py-6 text-xs text-ink-muted">
            <Loader2 className="h-3.5 w-3.5 animate-spin" />
            <span>{t('common.loading')}</span>
          </div>
        ) : error ? (
          <div className="px-3 py-4 text-xs text-rose-500 dark:text-rose-400">{error}</div>
        ) : visibleEntries.length === 0 ? (
          <div className="px-3 py-5 text-center text-xs text-ink-muted">
            {t('hosts.remoteDirEmpty')}
          </div>
        ) : (
          visibleEntries.map((entry) => {
            const isAdded = selectedSet.has(entry.path);
            return (
              <div
                key={entry.path}
                className="group flex items-center justify-between gap-2 px-2.5 py-1.5 text-xs hover:bg-hover transition-colors"
              >
                <button
                  type="button"
                  onClick={() => void loadDir(entry.path)}
                  className="flex flex-1 min-w-0 items-center gap-2 text-left text-ink"
                >
                  <Folder className="h-3.5 w-3.5 shrink-0 text-amber-500/85" />
                  <span className="truncate font-mono">{entry.name}</span>
                </button>
                <button
                  type="button"
                  disabled={isAdded}
                  onClick={() => onAddPath(entry.path)}
                  className={`inline-flex items-center gap-1 rounded px-2 py-0.5 text-[11px] shrink-0 transition-colors ${
                    isAdded
                      ? 'text-emerald-600 dark:text-emerald-400 bg-emerald-500/10'
                      : 'text-ink-muted hover:text-ink hover:bg-active'
                  }`}
                >
                  {isAdded ? (
                    <>
                      <Check className="h-3 w-3" />
                      <span>{t('hosts.remoteDirAdded')}</span>
                    </>
                  ) : (
                    <>
                      <Plus className="h-3 w-3" />
                      <span>{t('hosts.remoteDirAddThis')}</span>
                    </>
                  )}
                </button>
              </div>
            );
          })
        )}
      </div>
    </div>
  );
};
