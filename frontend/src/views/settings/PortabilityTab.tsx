import React, { useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Download,
  Upload,
  Shield,
  Lock,
  FileJson,
  CheckCircle2,
  AlertTriangle,
  Eye,
} from 'lucide-react';
import { owlApi, saveTextFile } from '../../api/client';
import { useOwlStore } from '../../store/useOwlStore';
import type { ImportDiff } from '../../types/owl';
import { formatErrorMessage } from '../../utils/format';
import { Button } from '../../components/ui/button';
import { Input } from '../../components/ui/input';
import { Badge } from '../../components/ui/badge';
import { Switch } from '../../components/ui/switch';

export const PortabilityTab: React.FC = () => {
  const { t } = useTranslation();
  const pushToast = useOwlStore((s) => s.pushToast);
  const refreshConfig = useOwlStore((s) => s.refreshConfig);

  const [includeSecrets, setIncludeSecrets] = useState(false);
  const [exportPassphrase, setExportPassphrase] = useState('');
  const [exporting, setExporting] = useState(false);

  const [bundleText, setBundleText] = useState('');
  const [importPassphrase, setImportPassphrase] = useState('');
  const [diffPreview, setDiffPreview] = useState<ImportDiff | null>(null);
  const [previewing, setPreviewing] = useState(false);
  const [importing, setImporting] = useState(false);

  const handleExport = async () => {
    if (includeSecrets && !exportPassphrase.trim()) {
      pushToast({
        level: 'warn',
        title: t('settings.portability.passphraseLabel'),
        description: t('settings.portability.passphrasePlaceholder'),
      });
      return;
    }
    setExporting(true);
    try {
      const content = await owlApi.exportConfig({
        include_secrets: includeSecrets,
        passphrase: includeSecrets ? exportPassphrase : undefined,
      });
      const ts = new Date().toISOString().slice(0, 10);
      const filename = includeSecrets
        ? `owl-config-encrypted-${ts}.json`
        : `owl-config-redacted-${ts}.json`;
      const res = await saveTextFile(filename, content, {
        title: t('settings.portability.exportTitle'),
        mimeType: 'application/json;charset=utf-8',
      });
      if (res.cancelled || !res.saved) return;
      pushToast({
        level: 'success',
        title: t('common.export'),
        description: res.path,
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: formatErrorMessage(err),
      });
    } finally {
      setExporting(false);
    }
  };

  const handleFileSelected = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    const text = await file.text();
    setBundleText(text);
    setDiffPreview(null);
  };

  const handlePreview = async () => {
    if (!bundleText.trim()) return;
    setPreviewing(true);
    try {
      const diff = await owlApi.previewConfigImport(bundleText);
      setDiffPreview(diff);
    } catch (err) {
      setDiffPreview(null);
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: formatErrorMessage(err),
      });
    } finally {
      setPreviewing(false);
    }
  };

  const handleImport = async () => {
    if (!bundleText.trim()) return;
    if (diffPreview?.has_secret_payload && !importPassphrase.trim()) {
      pushToast({
        level: 'warn',
        title: t('settings.portability.passphraseLabel'),
      });
      return;
    }
    setImporting(true);
    try {
      const res = await owlApi.importConfig({
        bundle: bundleText,
        passphrase: importPassphrase || undefined,
      });
      await refreshConfig();
      setDiffPreview(res.diff ?? diffPreview);
      pushToast({ level: 'success', title: t('settings.portability.importSuccess') });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: formatErrorMessage(err),
      });
    } finally {
      setImporting(false);
    }
  };

  return (
    <div className="space-y-6">
      {/* Export */}
      <section className="rounded-xl border border-hairline bg-elevated p-5 space-y-4">
        <div className="flex items-start justify-between gap-3">
          <div>
            <h3 className="text-base font-semibold text-ink flex items-center gap-2">
              <Download className="h-4 w-4 text-ink-secondary" />
              {t('settings.portability.exportTitle')}
            </h3>
            <p className="mt-1 text-xs text-ink-secondary">
              {t('settings.portability.exportDesc')}
            </p>
          </div>
          <Badge variant="success">
            <Shield className="h-3 w-3" />
            AES-256-GCM
          </Badge>
        </div>

        <label className="flex items-center justify-between gap-3 rounded-lg border border-hairline bg-canvas/60 px-3.5 py-2.5 cursor-pointer">
          <span className="text-sm text-ink">{t('settings.portability.includeSecrets')}</span>
          <Switch checked={includeSecrets} onCheckedChange={setIncludeSecrets} />
        </label>

        {includeSecrets && (
          <div className="max-w-md space-y-1.5">
            <label className="text-xs font-medium text-ink">
              {t('settings.portability.passphraseLabel')}
            </label>
            <Input
              type="password"
              value={exportPassphrase}
              onChange={(e) => setExportPassphrase(e.target.value)}
              placeholder={t('settings.portability.passphrasePlaceholder')}
            />
          </div>
        )}

        <div>
          <Button type="button" disabled={exporting} onClick={() => void handleExport()}>
            <Download className="h-4 w-4" />
            {exporting ? t('common.loading') : t('settings.portability.exportBtn')}
          </Button>
        </div>
      </section>

      {/* Import */}
      <section className="rounded-xl border border-hairline bg-elevated p-5 space-y-4">
        <div className="flex items-start justify-between gap-3">
          <div>
            <h3 className="text-base font-semibold text-ink flex items-center gap-2">
              <Upload className="h-4 w-4 text-ink-secondary" />
              {t('settings.portability.importTitle')}
            </h3>
            <p className="mt-1 text-xs text-ink-secondary">
              {t('settings.portability.importDesc')}
            </p>
          </div>
          <label className="owl-btn-secondary cursor-pointer">
            <FileJson className="h-4 w-4" />
            {t('settings.portability.selectFile')}
            <input
              type="file"
              accept=".json,application/json"
              onChange={handleFileSelected}
              className="hidden"
            />
          </label>
        </div>

        <textarea
          rows={6}
          value={bundleText}
          onChange={(e) => {
            setBundleText(e.target.value);
            setDiffPreview(null);
          }}
          placeholder={t('settings.portability.pastePlaceholder')}
          className="owl-input font-mono text-xs leading-relaxed"
        />

        {diffPreview?.has_secret_payload && (
          <div className="max-w-md space-y-1.5">
            <label className="text-xs font-medium text-amber-400 flex items-center gap-1.5">
              <Lock className="h-3.5 w-3.5" />
              {t('settings.portability.passphraseLabel')}
            </label>
            <Input
              type="password"
              value={importPassphrase}
              onChange={(e) => setImportPassphrase(e.target.value)}
              placeholder={t('settings.portability.importPassphrasePlaceholder')}
            />
          </div>
        )}

        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="button"
            variant="secondary"
            disabled={previewing || !bundleText.trim()}
            onClick={() => void handlePreview()}
          >
            <Eye className="h-4 w-4" />
            {previewing ? t('common.loading') : t('settings.portability.previewBtn')}
          </Button>
          <Button
            type="button"
            disabled={importing || !bundleText.trim()}
            onClick={() => void handleImport()}
          >
            <CheckCircle2 className="h-4 w-4" />
            {importing ? t('common.saving') : t('settings.portability.applyBtn')}
          </Button>
        </div>

        {diffPreview && (
          <div className="rounded-xl border border-hairline bg-canvas/70 p-4 space-y-3 text-xs">
            <div className="flex flex-wrap items-center gap-2">
              <Badge variant="success">
                {t('settings.portability.diffAdded', { count: diffPreview.added.length })}
              </Badge>
              <Badge variant="default">
                {t('settings.portability.diffUpdated', { count: diffPreview.updated.length })}
              </Badge>
              <Badge variant="warning">
                <Lock className="h-3 w-3" />
                {t('settings.portability.diffSkipped', {
                  count: diffPreview.skipped_locked.length,
                })}
              </Badge>
            </div>

            {diffPreview.skipped_locked.length > 0 && (
              <div className="rounded-lg border border-amber-500/25 bg-amber-500/10 p-3 text-amber-200">
                <div className="font-medium flex items-center gap-1.5 mb-1.5">
                  <AlertTriangle className="h-3.5 w-3.5" />
                  <span>{t('common.lockedByEnterprise')}</span>
                </div>
                <div className="font-mono text-xs flex flex-wrap gap-1.5">
                  {diffPreview.skipped_locked.map((p) => (
                    <span key={p} className="rounded bg-amber-500/20 px-1.5 py-0.5">
                      {p}
                    </span>
                  ))}
                </div>
              </div>
            )}

            {(diffPreview.added.length > 0 || diffPreview.updated.length > 0) && (
              <div className="max-h-56 overflow-y-auto space-y-1 font-mono text-xs">
                {diffPreview.added.map((entry) => (
                  <div key={`add-${entry.path}`} className="text-emerald-400">
                    + {entry.path} = {JSON.stringify(entry.new_val)}
                  </div>
                ))}
                {diffPreview.updated.map((entry) => (
                  <div key={`upd-${entry.path}`} className="text-sky-300">
                    ~ {entry.path}: {JSON.stringify(entry.old_val)} →{' '}
                    {JSON.stringify(entry.new_val)}
                  </div>
                ))}
              </div>
            )}
          </div>
        )}
      </section>
    </div>
  );
};
