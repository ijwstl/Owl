import React, { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  ArrowRight,
  Check,
  Copy,
  KeyRound,
  Loader2,
  Monitor,
  Pencil,
  Plus,
  RefreshCw,
  Server,
  ShieldCheck,
  Terminal,
  Trash2,
  X,
} from 'lucide-react';
import { owlApi } from '../../api/client';
import { useOwlStore } from '../../store/useOwlStore';
import type { RemoteHostView } from '../../types/owl';
import { Button } from '../../components/ui/button';
import { Input } from '../../components/ui/input';
import { Switch } from '../../components/ui/switch';
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogTitle } from '../../components/ui/dialog';

function formatPlatformTag(platform?: string): string {
  const p = (platform || '').toLowerCase();
  if (p.includes('darwin') || p.includes('mac')) return 'macOS';
  if (p.includes('windows') || p.includes('win')) return 'Windows';
  if (p.includes('linux')) return 'Linux';
  return platform || 'LAN';
}

export const RemoteHostsTab: React.FC = () => {
  const { t } = useTranslation();
  const activeHostId = useOwlStore((s) => s.activeHostId);
  const localServerStatus = useOwlStore((s) => s.localServerStatus);
  const remoteHosts = useOwlStore((s) => s.remoteHosts);
  const refreshRemoteHosts = useOwlStore((s) => s.refreshRemoteHosts);
  const refreshLocalServerStatus = useOwlStore((s) => s.refreshLocalServerStatus);
  const updateLocalServerConfig = useOwlStore((s) => s.updateLocalServerConfig);
  const rotateLocalServerToken = useOwlStore((s) => s.rotateLocalServerToken);
  const probeRemoteHost = useOwlStore((s) => s.probeRemoteHost);
  const switchActiveHost = useOwlStore((s) => s.switchActiveHost);
  const setActiveAppView = useOwlStore((s) => s.setActiveAppView);
  const openRemoteHostModal = useOwlStore((s) => s.openRemoteHostModal);
  const openModal = useOwlStore((s) => s.openModal);
  const pushToast = useOwlStore((s) => s.pushToast);

  const [displayName, setDisplayName] = useState('');
  const [portInput, setPortInput] = useState('18422');
  const [savingServer, setSavingServer] = useState(false);
  const [rotating, setRotating] = useState(false);
  const [copiedUri, setCopiedUri] = useState(false);
  const [refreshingAll, setRefreshingAll] = useState(false);
  const [probingId, setProbingId] = useState<string | null>(null);

  // Edit Remote Host Dialog
  const [editTarget, setEditTarget] = useState<RemoteHostView | null>(null);
  const [editName, setEditName] = useState('');
  const [editUrl, setEditUrl] = useState('');
  const [editToken, setEditToken] = useState('');
  const [savingEdit, setSavingEdit] = useState(false);

  useEffect(() => {
    void refreshLocalServerStatus();
    void refreshRemoteHosts();
  }, [refreshLocalServerStatus, refreshRemoteHosts]);

  useEffect(() => {
    if (localServerStatus) {
      setDisplayName(localServerStatus.display_name || localServerStatus.hostname || '');
      setPortInput(String(localServerStatus.port || 18422));
    }
  }, [localServerStatus]);

  const handleToggleServer = async (enabled: boolean) => {
    const parsedPort = Math.max(1, Math.min(65535, parseInt(portInput, 10) || 18422));
    setSavingServer(true);
    try {
      const updated = await updateLocalServerConfig({
        enabled,
        port: parsedPort,
        display_name: displayName.trim() || localServerStatus?.hostname || 'Owl',
      });
      if (updated) {
        pushToast({ level: 'success', title: t('hosts.serverSaved') });
      }
    } finally {
      setSavingServer(false);
    }
  };

  const handleSaveServerForm = async (e: React.FormEvent) => {
    e.preventDefault();
    const parsedPort = Math.max(1, Math.min(65535, parseInt(portInput, 10) || 18422));
    setSavingServer(true);
    try {
      const updated = await updateLocalServerConfig({
        enabled: Boolean(localServerStatus?.enabled),
        port: parsedPort,
        display_name: displayName.trim() || localServerStatus?.hostname || 'Owl',
      });
      if (updated) {
        pushToast({ level: 'success', title: t('hosts.serverSaved') });
      }
    } finally {
      setSavingServer(false);
    }
  };

  const handleConfirmRotateToken = () => {
    openModal({
      title: t('hosts.rotateTokenTitle'),
      body: t('hosts.rotateTokenBody'),
      confirmLabel: t('hosts.rotateTokenBtn'),
      cancelLabel: t('common.cancel'),
      danger: true,
      onConfirm: () => {
        setRotating(true);
        void rotateLocalServerToken().finally(() => setRotating(false));
      },
    });
  };

  const handleCopyPairingLink = () => {
    if (!localServerStatus?.pairing_uri) return;
    void navigator.clipboard?.writeText(localServerStatus.pairing_uri).then(() => {
      setCopiedUri(true);
      setTimeout(() => setCopiedUri(false), 1800);
    });
  };

  const handleRefreshAll = async () => {
    setRefreshingAll(true);
    try {
      await refreshRemoteHosts();
      await Promise.all(
        remoteHosts.filter((h) => h.enabled).map((h) => probeRemoteHost(h.id))
      );
    } finally {
      setRefreshingAll(false);
    }
  };

  const handleProbeOne = async (host: RemoteHostView) => {
    setProbingId(host.id);
    try {
      const res = await probeRemoteHost(host.id);
      if (res?.status === 'live') {
        pushToast({
          level: 'success',
          title: t('hosts.probeSuccess', { ms: res.latency_ms ?? 1 }),
          description: res.name,
        });
      }
    } finally {
      setProbingId(null);
    }
  };

  const handleToggleHostEnabled = async (host: RemoteHostView, enabled: boolean) => {
    try {
      await owlApi.updateRemoteHost(host.id, { enabled });
      await refreshRemoteHosts();
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const openEditDialog = (host: RemoteHostView) => {
    setEditTarget(host);
    setEditName(host.name);
    setEditUrl(host.base_url);
    setEditToken('');
  };

  const handleSaveEdit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!editTarget || !editName.trim() || !editUrl.trim()) return;
    setSavingEdit(true);
    try {
      await owlApi.updateRemoteHost(editTarget.id, {
        name: editName.trim(),
        base_url: editUrl.trim(),
        ...(editToken.trim() ? { token: editToken.trim() } : {}),
      });
      await refreshRemoteHosts();
      pushToast({ level: 'success', title: t('hosts.updatedToast') });
      setEditTarget(null);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setSavingEdit(false);
    }
  };

  const confirmDeleteHost = (host: RemoteHostView) => {
    openModal({
      title: t('hosts.deleteConfirmTitle'),
      body: t('hosts.deleteConfirmBody', { name: host.name }),
      confirmLabel: t('common.delete'),
      cancelLabel: t('common.cancel'),
      danger: true,
      onConfirm: () => {
        void owlApi
          .deleteRemoteHost(host.id)
          .then(async () => {
            await refreshRemoteHosts();
            pushToast({ level: 'success', title: t('hosts.deletedToast'), description: host.name });
          })
          .catch((err) => {
            pushToast({
              level: 'error',
              title: t('toasts.configFailed'),
              description: err instanceof Error ? err.message : String(err),
            });
          });
      },
    });
  };

  const renderStatusPill = (host: RemoteHostView) => {
    if (!host.enabled) {
      return (
        <span className="inline-flex items-center gap-1 rounded-full bg-elevated px-2 py-0.5 text-[11px] text-ink-muted">
          <span className="h-1.5 w-1.5 rounded-full bg-ink-faint" />
          {t('hosts.statusDisabled')}
        </span>
      );
    }
    if (host.status === 'live') {
      return (
        <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/12 px-2 py-0.5 text-[11px] font-medium text-emerald-600 dark:text-emerald-400">
          <span className="h-1.5 w-1.5 rounded-full bg-emerald-500" />
          {t('hosts.statusLive')}
          {host.latency_ms ? ` · ${host.latency_ms}ms` : ''}
        </span>
      );
    }
    if (host.status === 'connecting') {
      return (
        <span className="inline-flex items-center gap-1 rounded-full bg-amber-500/12 px-2 py-0.5 text-[11px] font-medium text-amber-600 dark:text-amber-400">
          <Loader2 className="h-2.5 w-2.5 animate-spin" />
          {t('hosts.statusConnecting')}
        </span>
      );
    }
    if (host.status === 'refused') {
      return (
        <span className="inline-flex items-center gap-1 rounded-full bg-rose-500/12 px-2 py-0.5 text-[11px] font-medium text-rose-600 dark:text-rose-400">
          <span className="h-1.5 w-1.5 rounded-full bg-rose-500" />
          {t('hosts.statusRefused')}
        </span>
      );
    }
    return (
      <span className="inline-flex items-center gap-1 rounded-full bg-amber-500/12 px-2 py-0.5 text-[11px] font-medium text-amber-600 dark:text-amber-400">
        <span className="h-1.5 w-1.5 rounded-full bg-amber-500" />
        {t('hosts.statusUnverifiable')}
      </span>
    );
  };

  return (
    <div className="space-y-6">
      {/* Section 1: Local Controlled LAN Server */}
      <section className="rounded-2xl border border-hairline bg-elevated/40 p-5 space-y-4">
        <div className="flex items-start justify-between gap-4">
          <div className="space-y-1">
            <div className="flex items-center gap-2">
              <Server className="h-4 w-4 text-amber-500" />
              <h3 className="text-base font-semibold text-ink">{t('hosts.localServerTitle')}</h3>
              {localServerStatus?.running ? (
                <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/12 px-2.5 py-0.5 text-xs font-medium text-emerald-600 dark:text-emerald-400">
                  <span className="h-1.5 w-1.5 rounded-full bg-emerald-500" />
                  {t('hosts.localServerRunning', { port: localServerStatus.port })}
                </span>
              ) : (
                <span className="inline-flex items-center gap-1 rounded-full bg-sidebar px-2.5 py-0.5 text-xs text-ink-muted">
                  {t('hosts.localServerStopped')}
                </span>
              )}
            </div>
            <p className="text-xs text-ink-muted leading-relaxed">
              {t('hosts.localServerDesc')}
            </p>
          </div>
          <Switch
            disabled={savingServer}
            checked={Boolean(localServerStatus?.enabled)}
            onCheckedChange={(checked) => void handleToggleServer(checked)}
          />
        </div>

        <form onSubmit={handleSaveServerForm} className="grid grid-cols-1 sm:grid-cols-3 gap-3 items-end">
          <div className="sm:col-span-1 space-y-1">
            <label className="block text-xs font-medium text-ink-secondary">
              {t('hosts.displayNameLabel')}
            </label>
            <Input
              value={displayName}
              onChange={(e) => setDisplayName(e.target.value)}
              className="h-9 text-sm"
            />
          </div>
          <div className="sm:col-span-1 space-y-1">
            <label className="block text-xs font-medium text-ink-secondary">
              {t('hosts.portLabel')}
            </label>
            <Input
              type="number"
              min={1}
              max={65535}
              value={portInput}
              onChange={(e) => setPortInput(e.target.value)}
              className="h-9 font-mono text-sm"
            />
          </div>
          <div className="flex items-center gap-2">
            <Button type="submit" variant="secondary" disabled={savingServer} className="h-9">
              {savingServer && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              <span>{t('hosts.saveServerBtn')}</span>
            </Button>
            {localServerStatus?.enabled && (
              <Button
                type="button"
                variant="secondary"
                disabled={rotating}
                onClick={handleConfirmRotateToken}
                className="h-9 gap-1.5 text-xs"
              >
                <KeyRound className="h-3.5 w-3.5" />
                <span>{t('hosts.rotateTokenBtn')}</span>
              </Button>
            )}
          </div>
        </form>

        {localServerStatus?.error && (
          <div className="rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-xs text-rose-600 dark:text-rose-400">
            {localServerStatus.error}
          </div>
        )}

        {localServerStatus?.enabled && localServerStatus?.pairing_uri && (
          <div className="space-y-3 rounded-xl border border-amber-500/30 bg-amber-500/8 p-4">
            <div className="flex items-center justify-between gap-2">
              <span className="inline-flex items-center gap-1.5 text-xs font-medium text-ink">
                <ShieldCheck className="h-4 w-4 text-amber-500" />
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
            <div className="rounded-lg border border-hairline bg-canvas px-3 py-2 font-mono text-xs text-ink-secondary break-all select-all">
              {localServerStatus.pairing_uri}
            </div>
            <p className="text-xs text-ink-muted">{t('hosts.pairingLinkHint')}</p>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 pt-1 text-xs">
              <div className="space-y-1">
                <span className="text-ink-muted">{t('hosts.lanUrlsLabel')}</span>
                <div className="flex flex-wrap gap-1.5">
                  {(localServerStatus.lan_urls ?? []).map((u) => (
                    <span
                      key={u}
                      className="rounded-md border border-hairline bg-canvas px-2 py-0.5 font-mono text-[11px] text-ink"
                    >
                      {u}
                    </span>
                  ))}
                </div>
              </div>
              {localServerStatus.token_preview && (
                <div className="space-y-1">
                  <span className="text-ink-muted">{t('hosts.tokenPreviewLabel')}</span>
                  <div className="font-mono text-[11px] text-ink-secondary">
                    {localServerStatus.token_preview}
                  </div>
                </div>
              )}
            </div>
          </div>
        )}

        <div className="flex items-center gap-2 rounded-lg bg-sidebar/60 px-3 py-2 text-xs text-ink-muted">
          <Terminal className="h-3.5 w-3.5 shrink-0" />
          <span className="font-mono text-[11px]">{t('hosts.headlessTip')}</span>
        </div>
      </section>

      {/* Section 2: Paired Remote LAN Devices */}
      <section className="rounded-2xl border border-hairline bg-elevated/40 p-5 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="space-y-1">
            <div className="flex items-center gap-2">
              <Monitor className="h-4 w-4 text-ink-secondary" />
              <h3 className="text-base font-semibold text-ink">{t('hosts.pairedListTitle')}</h3>
              <span className="rounded-full bg-sidebar px-2 py-0.5 text-xs text-ink-muted tabular-nums">
                {remoteHosts.length}
              </span>
            </div>
            <p className="text-xs text-ink-muted">{t('hosts.pairedListDesc')}</p>
          </div>

          <div className="flex items-center gap-2">
            {remoteHosts.length > 0 && (
              <Button
                type="button"
                variant="secondary"
                size="sm"
                disabled={refreshingAll}
                onClick={() => void handleRefreshAll()}
                className="gap-1.5"
              >
                <RefreshCw className={`h-3.5 w-3.5 ${refreshingAll ? 'animate-spin' : ''}`} />
                <span>{t('hosts.refreshAll')}</span>
              </Button>
            )}
            <Button
              type="button"
              size="sm"
              onClick={() => openRemoteHostModal('add')}
              className="gap-1.5"
            >
              <Plus className="h-3.5 w-3.5" />
              <span>{t('hosts.addDevice')}</span>
            </Button>
          </div>
        </div>

        {remoteHosts.length === 0 ? (
          <div className="rounded-xl border border-dashed border-hairline px-6 py-10 text-center space-y-2">
            <Monitor className="h-8 w-8 mx-auto text-ink-muted/60" />
            <p className="text-sm font-medium text-ink-secondary">{t('hosts.emptyPaired')}</p>
            <p className="text-xs text-ink-muted max-w-md mx-auto leading-relaxed">
              {t('hosts.emptyPairedHint')}
            </p>
            <div className="pt-2">
              <Button
                type="button"
                variant="secondary"
                size="sm"
                onClick={() => openRemoteHostModal('add')}
                className="gap-1.5"
              >
                <Plus className="h-3.5 w-3.5" />
                <span>{t('hosts.addDevice')}</span>
              </Button>
            </div>
          </div>
        ) : (
          <div className="space-y-2.5">
            {remoteHosts.map((host) => {
              const isCurrent = activeHostId === host.id;
              return (
                <div
                  key={host.id}
                  className={`rounded-xl border p-4 transition-colors ${
                    isCurrent
                      ? 'border-amber-500/45 bg-amber-500/6'
                      : 'border-hairline bg-canvas'
                  }`}
                >
                  <div className="flex flex-wrap items-start justify-between gap-3">
                    <div className="space-y-1 min-w-0">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-sm font-semibold text-ink">{host.name}</span>
                        {renderStatusPill(host)}
                        <span className="rounded bg-sidebar px-1.5 py-0.5 text-[11px] font-mono text-ink-muted">
                          {formatPlatformTag(host.platform)}
                        </span>
                        {host.app_version && (
                          <span className="text-[11px] font-mono text-ink-muted">
                            v{host.app_version}
                          </span>
                        )}
                      </div>
                      <div className="flex flex-wrap items-center gap-2 text-xs text-ink-muted font-mono">
                        <span>{host.base_url}</span>
                        {host.hostname && host.hostname !== host.name && (
                          <span>· {host.hostname}</span>
                        )}
                      </div>
                      {host.last_error && host.status !== 'live' && host.enabled && (
                        <p className="text-xs text-rose-500 dark:text-rose-400">
                          {host.last_error}
                        </p>
                      )}
                    </div>

                    <div className="flex items-center gap-1.5 shrink-0">
                      {host.enabled && (
                        <Button
                          type="button"
                          variant={isCurrent ? 'default' : 'secondary'}
                          size="sm"
                          onClick={() => {
                            void switchActiveHost(host.id).then(() => setActiveAppView('workbench'));
                          }}
                          className="h-8 text-xs gap-1"
                        >
                          <span>{t('hosts.switchToHost')}</span>
                          <ArrowRight className="h-3.5 w-3.5" />
                        </Button>
                      )}
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        disabled={!host.enabled || probingId === host.id}
                        onClick={() => void handleProbeOne(host)}
                        title={t('hosts.probeBtn')}
                        className="h-8 w-8"
                      >
                        <RefreshCw
                          className={`h-3.5 w-3.5 ${probingId === host.id ? 'animate-spin' : ''}`}
                        />
                      </Button>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        onClick={() => openEditDialog(host)}
                        title={t('hosts.editBtn')}
                        className="h-8 w-8"
                      >
                        <Pencil className="h-3.5 w-3.5" />
                      </Button>
                      <Switch
                        checked={host.enabled}
                        onCheckedChange={(checked) => void handleToggleHostEnabled(host, checked)}
                      />
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        onClick={() => confirmDeleteHost(host)}
                        title={t('common.delete')}
                        className="h-8 w-8 text-ink-muted hover:text-rose-500"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </Button>
                    </div>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </section>

      {/* Edit Remote Host Modal */}
      <Dialog open={Boolean(editTarget)} onOpenChange={(next) => !next && setEditTarget(null)}>
        <DialogContent hideClose className="max-w-md p-0 overflow-hidden gap-0">
          <form onSubmit={handleSaveEdit}>
            <div className="flex items-center justify-between border-b border-hairline px-5 py-3.5">
              <DialogTitle className="text-sm font-semibold">
                {t('hosts.editDialogTitle')}
              </DialogTitle>
              <button
                type="button"
                onClick={() => setEditTarget(null)}
                className="rounded-md p-1 text-ink-muted hover:text-ink hover:bg-hover"
              >
                <X className="h-4 w-4" />
              </button>
            </div>
            <DialogDescription className="sr-only">{t('hosts.editDialogTitle')}</DialogDescription>
            <div className="p-5 space-y-3.5">
              <div className="space-y-1">
                <label className="block text-xs font-medium text-ink-secondary">
                  {t('hosts.nameLabel')}
                </label>
                <Input
                  required
                  value={editName}
                  onChange={(e) => setEditName(e.target.value)}
                />
              </div>
              <div className="space-y-1">
                <label className="block text-xs font-medium text-ink-secondary">
                  {t('hosts.urlLabel')}
                </label>
                <Input
                  required
                  value={editUrl}
                  onChange={(e) => setEditUrl(e.target.value)}
                  className="font-mono text-xs"
                />
              </div>
              <div className="space-y-1">
                <label className="block text-xs font-medium text-ink-secondary">
                  {t('hosts.tokenLabel')}
                </label>
                <Input
                  type="password"
                  value={editToken}
                  onChange={(e) => setEditToken(e.target.value)}
                  placeholder={t('hosts.tokenUpdateHint')}
                  className="font-mono text-xs"
                />
              </div>
            </div>
            <DialogFooter className="border-t border-hairline px-5 py-3">
              <Button type="button" variant="secondary" onClick={() => setEditTarget(null)}>
                {t('common.cancel')}
              </Button>
              <Button type="submit" disabled={savingEdit}>
                {savingEdit ? t('common.saving') : t('common.save')}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </div>
  );
};
