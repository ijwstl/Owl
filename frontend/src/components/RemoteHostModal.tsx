import React, { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Check,
  Copy,
  Link2,
  Loader2,
  Monitor,
  Server,
  Settings2,
  ShieldCheck,
  X,
} from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import { Dialog, DialogContent, DialogDescription, DialogTitle } from './ui/dialog';
import { Button } from './ui/button';
import { Input } from './ui/input';
import { Switch } from './ui/switch';

interface ParsedPreview {
  valid: boolean;
  name?: string;
  url?: string;
}

function previewPairingUri(raw: string): ParsedPreview | null {
  const trimmed = raw.trim();
  if (!trimmed) return null;
  if (!trimmed.startsWith('owl-host://')) {
    return { valid: false };
  }
  try {
    const b64url = trimmed.slice('owl-host://'.length).trim();
    const b64 = b64url.replace(/-/g, '+').replace(/_/g, '/');
    const pad = b64.length % 4 === 0 ? '' : '='.repeat(4 - (b64.length % 4));
    const jsonStr = atob(b64 + pad);
    const parsed = JSON.parse(jsonStr) as { name?: string; url?: string; token?: string };
    if (!parsed.url || !parsed.token) {
      return { valid: false };
    }
    return { valid: true, name: parsed.name || parsed.url, url: parsed.url };
  } catch {
    return { valid: false };
  }
}

export const RemoteHostModal: React.FC = () => {
  const { t } = useTranslation();
  const open = useOwlStore((s) => s.remoteHostModalOpen);
  const initialTab = useOwlStore((s) => s.remoteHostModalTab);
  const closeModal = useOwlStore((s) => s.closeRemoteHostModal);
  const localServerStatus = useOwlStore((s) => s.localServerStatus);
  const refreshLocalServerStatus = useOwlStore((s) => s.refreshLocalServerStatus);
  const updateLocalServerConfig = useOwlStore((s) => s.updateLocalServerConfig);
  const refreshRemoteHosts = useOwlStore((s) => s.refreshRemoteHosts);
  const openSettingsTab = useOwlStore((s) => s.openSettingsTab);
  const pushToast = useOwlStore((s) => s.pushToast);

  const [tab, setTab] = useState<'add' | 'share'>('add');
  const [pairingUri, setPairingUri] = useState('');
  const [showManual, setShowManual] = useState(false);
  const [name, setName] = useState('');
  const [baseUrl, setBaseUrl] = useState('');
  const [token, setToken] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [togglingServer, setTogglingServer] = useState(false);
  const [copiedUri, setCopiedUri] = useState(false);

  useEffect(() => {
    if (open) {
      setTab(initialTab);
      setPairingUri('');
      setShowManual(false);
      setName('');
      setBaseUrl('');
      setToken('');
      setCopiedUri(false);
      void refreshLocalServerStatus();
    }
  }, [open, initialTab, refreshLocalServerStatus]);

  const parsedPreview = useMemo(() => previewPairingUri(pairingUri), [pairingUri]);

  const handleAddRemoteHost = async (e: React.FormEvent) => {
    e.preventDefault();
    const trimmedUri = pairingUri.trim();
    if (!trimmedUri && (!baseUrl.trim() || !token.trim())) {
      return;
    }
    setSubmitting(true);
    try {
      const created = await owlApi.createRemoteHost(
        trimmedUri
          ? {
              pairing_uri: trimmedUri,
              name: name.trim() || undefined,
            }
          : {
              name: name.trim() || undefined,
              base_url: baseUrl.trim(),
              token: token.trim(),
            }
      );
      await refreshRemoteHosts();
      pushToast({
        level: 'success',
        title: t('hosts.addedToast'),
        description: `${created.name} (${created.base_url})`,
      });
      closeModal();
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('hosts.addFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setSubmitting(false);
    }
  };

  const handleToggleLocalServer = async (enabled: boolean) => {
    setTogglingServer(true);
    try {
      const current = localServerStatus;
      const updated = await updateLocalServerConfig({
        enabled,
        port: current?.port || 18422,
        display_name: current?.display_name || current?.hostname || 'Owl',
      });
      if (updated) {
        pushToast({
          level: 'success',
          title: t('hosts.serverSaved'),
        });
      }
    } finally {
      setTogglingServer(false);
    }
  };

  const handleCopyPairingLink = () => {
    const uri = localServerStatus?.pairing_uri;
    if (!uri) return;
    void navigator.clipboard?.writeText(uri).then(() => {
      setCopiedUri(true);
      setTimeout(() => setCopiedUri(false), 1800);
    });
  };

  return (
    <Dialog open={open} onOpenChange={(next) => !next && closeModal()}>
      <DialogContent hideClose className="max-w-xl p-0 overflow-hidden gap-0">
        {/* Custom Header */}
        <div className="flex items-start justify-between gap-3 border-b border-hairline px-5 py-4">
          <div className="space-y-1">
            <DialogTitle className="flex items-center gap-2 text-base">
              <Monitor className="h-4 w-4 text-amber-500" />
              <span>{t('hosts.modalTitle')}</span>
            </DialogTitle>
            <DialogDescription className="text-xs leading-relaxed">
              {t('hosts.modalDesc')}
            </DialogDescription>
          </div>
          <button
            type="button"
            onClick={closeModal}
            aria-label={t('common.close')}
            className="rounded-lg p-1.5 text-ink-muted hover:text-ink hover:bg-hover transition-colors"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Mode Switcher */}
        <div className="border-b border-hairline bg-sidebar/60 px-5 py-2.5">
          <div className="inline-flex rounded-lg bg-canvas p-0.5 border border-hairline">
            <button
              type="button"
              onClick={() => setTab('add')}
              className={`inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-all ${
                tab === 'add'
                  ? 'bg-elevated text-ink shadow-sm'
                  : 'text-ink-muted hover:text-ink'
              }`}
            >
              <Link2 className="h-3.5 w-3.5" />
              <span>{t('hosts.tabAdd')}</span>
            </button>
            <button
              type="button"
              onClick={() => setTab('share')}
              className={`inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-all ${
                tab === 'share'
                  ? 'bg-elevated text-ink shadow-sm'
                  : 'text-ink-muted hover:text-ink'
              }`}
            >
              <Server className="h-3.5 w-3.5" />
              <span>{t('hosts.tabShare')}</span>
            </button>
          </div>
        </div>

        {/* Body */}
        <div className="p-5">
          {tab === 'add' ? (
            <form onSubmit={handleAddRemoteHost} className="space-y-4">
              <div className="space-y-1.5">
                <label className="block text-xs font-medium text-ink-secondary">
                  {t('hosts.pairingUriLabel')}
                </label>
                <Input
                  autoFocus
                  value={pairingUri}
                  onChange={(e) => setPairingUri(e.target.value)}
                  placeholder={t('hosts.pairingUriPlaceholder')}
                  className="font-mono text-xs"
                />
                {parsedPreview && (
                  <p
                    className={`text-xs ${
                      parsedPreview.valid
                        ? 'text-emerald-600 dark:text-emerald-400'
                        : 'text-rose-500 dark:text-rose-400'
                    }`}
                  >
                    {parsedPreview.valid
                      ? t('hosts.pairingUriParsed', {
                          name: parsedPreview.name,
                          url: parsedPreview.url,
                        })
                      : t('hosts.pairingUriInvalid')}
                  </p>
                )}
              </div>

              <div>
                <button
                  type="button"
                  onClick={() => setShowManual((v) => !v)}
                  className="text-xs text-ink-muted hover:text-ink underline-offset-2 hover:underline"
                >
                  {t('hosts.manualToggle')}
                </button>

                {showManual && (
                  <div className="mt-3 space-y-3 rounded-xl border border-hairline bg-sidebar/40 p-3.5">
                    <div className="space-y-1">
                      <label className="block text-xs font-medium text-ink-secondary">
                        {t('hosts.nameLabel')}
                      </label>
                      <Input
                        value={name}
                        onChange={(e) => setName(e.target.value)}
                        placeholder={t('hosts.namePlaceholder')}
                        className="h-8 text-xs"
                      />
                    </div>
                    <div className="space-y-1">
                      <label className="block text-xs font-medium text-ink-secondary">
                        {t('hosts.urlLabel')}
                      </label>
                      <Input
                        value={baseUrl}
                        onChange={(e) => setBaseUrl(e.target.value)}
                        placeholder={t('hosts.urlPlaceholder')}
                        className="h-8 font-mono text-xs"
                      />
                    </div>
                    <div className="space-y-1">
                      <label className="block text-xs font-medium text-ink-secondary">
                        {t('hosts.tokenLabel')}
                      </label>
                      <Input
                        type="password"
                        value={token}
                        onChange={(e) => setToken(e.target.value)}
                        placeholder={t('hosts.tokenPlaceholder')}
                        className="h-8 font-mono text-xs"
                      />
                    </div>
                  </div>
                )}
              </div>

              <div className="flex items-center justify-between pt-2">
                <button
                  type="button"
                  onClick={() => {
                    closeModal();
                    openSettingsTab('remote_hosts');
                  }}
                  className="inline-flex items-center gap-1.5 text-xs text-ink-muted hover:text-ink transition-colors"
                >
                  <Settings2 className="h-3.5 w-3.5" />
                  <span>{t('hosts.openFullSettings')}</span>
                </button>
                <div className="flex items-center gap-2">
                  <Button type="button" variant="secondary" onClick={closeModal}>
                    {t('common.cancel')}
                  </Button>
                  <Button
                    type="submit"
                    disabled={
                      submitting ||
                      (!pairingUri.trim() && (!baseUrl.trim() || !token.trim()))
                    }
                  >
                    {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                    <span>{submitting ? t('hosts.connecting') : t('hosts.connectBtn')}</span>
                  </Button>
                </div>
              </div>
            </form>
          ) : (
            <div className="space-y-4">
              <div className="flex items-center justify-between gap-4 rounded-xl border border-hairline bg-sidebar/50 p-4">
                <div className="space-y-1">
                  <div className="flex items-center gap-2">
                    <span className="text-sm font-medium text-ink">
                      {t('hosts.localServerEnable')}
                    </span>
                    {localServerStatus?.running && (
                      <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/12 px-2 py-0.5 text-[11px] font-medium text-emerald-600 dark:text-emerald-400">
                        <span className="h-1.5 w-1.5 rounded-full bg-emerald-500" />
                        {t('hosts.localServerRunning', { port: localServerStatus.port })}
                      </span>
                    )}
                  </div>
                  <p className="text-xs text-ink-muted leading-relaxed">
                    {t('hosts.localServerDesc')}
                  </p>
                </div>
                <Switch
                  disabled={togglingServer}
                  checked={Boolean(localServerStatus?.enabled)}
                  onCheckedChange={(checked) => void handleToggleLocalServer(checked)}
                />
              </div>

              {localServerStatus?.error && (
                <div className="rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-xs text-rose-600 dark:text-rose-400">
                  {localServerStatus.error}
                </div>
              )}

              {localServerStatus?.enabled && localServerStatus?.pairing_uri && (
                <div className="space-y-2 rounded-xl border border-amber-500/30 bg-amber-500/8 p-4">
                  <div className="flex items-center justify-between gap-2">
                    <span className="inline-flex items-center gap-1.5 text-xs font-medium text-ink">
                      <ShieldCheck className="h-3.5 w-3.5 text-amber-500" />
                      {t('hosts.pairingLinkTitle')}
                    </span>
                    <Button
                      type="button"
                      variant="secondary"
                      size="sm"
                      onClick={handleCopyPairingLink}
                      className="h-7 text-xs gap-1.5"
                    >
                      {copiedUri ? (
                        <>
                          <Check className="h-3.5 w-3.5 text-emerald-500" />
                          <span>{t('hosts.copied')}</span>
                        </>
                      ) : (
                        <>
                          <Copy className="h-3.5 w-3.5" />
                          <span>{t('hosts.copyPairingLink')}</span>
                        </>
                      )}
                    </Button>
                  </div>
                  <div className="rounded-lg border border-hairline bg-canvas px-3 py-2 font-mono text-[11px] text-ink-secondary break-all select-all">
                    {localServerStatus.pairing_uri}
                  </div>
                  <p className="text-[11px] text-ink-muted">{t('hosts.pairingLinkHint')}</p>
                </div>
              )}

              <div className="flex items-center justify-between pt-1">
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  onClick={() => {
                    closeModal();
                    openSettingsTab('remote_hosts');
                  }}
                  className="text-xs gap-1.5 text-ink-secondary"
                >
                  <Settings2 className="h-3.5 w-3.5" />
                  <span>{t('hosts.openFullSettings')}</span>
                </Button>
                <Button type="button" variant="secondary" onClick={closeModal}>
                  {t('common.close')}
                </Button>
              </div>
            </div>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
};
