import React, { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Check,
  Copy,
  Globe,
  Laptop,
  Link2,
  Loader2,
  Lock,
  Monitor,
  Pencil,
  Plus,
  Sparkles,
  Trash2,
  User,
  Users,
  X,
} from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type {
  LANAccessMode,
  LANApprovalPolicy,
  LANManagedHostInviteSpec,
  LANRoomScope,
  LANSeatCreateSpec,
} from '../types/owl';
import { Button } from './ui/button';
import { Input } from './ui/input';
import { SimpleSelect } from './ui/select';

interface LocalSeatDraft {
  key: string;
  agent_handle: string;
  runtime_id: string;
  access_mode: LANAccessMode;
  approval_policy: LANApprovalPolicy;
  role_hint: string;
}

interface FleetSeatDraft {
  host_id: string;
  enabled: boolean;
  workspace_id: string;
  agent_handle: string;
  runtime_id: string;
  access_mode: LANAccessMode;
  approval_policy: LANApprovalPolicy;
}

function sanitizeHandle(raw: string): string {
  return raw
    .toLowerCase()
    .replace(/[^a-z0-9._-]+/g, '-')
    .replace(/^-+|-+$/g, '');
}

export const LANRoomModal: React.FC = () => {
  const { t } = useTranslation();
  const modal = useOwlStore((s) => s.lanRoomModal);
  const closeModal = useOwlStore((s) => s.closeLANRoomModal);
  const workspaces = useOwlStore((s) => s.workspaces);
  const agentRuntimes = useOwlStore((s) => s.agentRuntimes);
  const userProfile = useOwlStore((s) => s.userProfile);
  const remoteHosts = useOwlStore((s) => s.remoteHosts);
  const hostSnapshots = useOwlStore((s) => s.hostSnapshots);
  const updateUserProfile = useOwlStore((s) => s.updateUserProfile);
  const refreshSessions = useOwlStore((s) => s.refreshSessions);
  const refreshLANRooms = useOwlStore((s) => s.refreshLANRooms);
  const selectSession = useOwlStore((s) => s.selectSession);
  const pushToast = useOwlStore((s) => s.pushToast);

  const [tab, setTab] = useState<'create' | 'join'>('create');
  const [scope, setScope] = useState<LANRoomScope>('lan');
  const [roomName, setRoomName] = useState('');
  const [inviteLink, setInviteLink] = useState('');
  const [workspaceId, setWorkspaceId] = useState('');
  const [pureHuman, setPureHuman] = useState(false);
  const [localSeats, setLocalSeats] = useState<LocalSeatDraft[]>([]);
  const [fleetDrafts, setFleetDrafts] = useState<FleetSeatDraft[]>([]);
  const [maxAutoHops, setMaxAutoHops] = useState('3');
  const [submitting, setSubmitting] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);

  const [editingProfile, setEditingProfile] = useState(false);
  const [displayName, setDisplayName] = useState('');
  const [userName, setUserName] = useState('');
  const [department, setDepartment] = useState('');

  const [createdInvite, setCreatedInvite] = useState<{
    inviteLink: string;
    hubUrl: string;
    sessionId: string;
  } | null>(null);
  const [copiedInvite, setCopiedInvite] = useState(false);

  const liveRemoteHosts = useMemo(
    () => remoteHosts.filter((h) => h.enabled && h.status === 'live'),
    [remoteHosts]
  );

  const enabledRuntimes = useMemo(() => {
    const list = agentRuntimes.filter((r) => r.enabled);
    if (list.length === 0) {
      return [{ id: 'owl-native', name: 'Owl Native', kind: 'native' as const }];
    }
    return list;
  }, [agentRuntimes]);

  useEffect(() => {
    if (!modal) return;
    setTab(modal.mode);
    setScope('lan');
    setCreatedInvite(null);
    setCopiedInvite(false);
    setInviteLink('');
    setRoomName('');
    const defaultWs = modal.workspaceId || workspaces[0]?.id || '';
    setWorkspaceId(defaultWs);
    setPureHuman(false);
    const baseHandle =
      sanitizeHandle(userProfile?.user_name || userProfile?.display_name || '') || 'owl-agent';
    setLocalSeats([
      {
        key: 'seat-1',
        agent_handle: baseHandle,
        runtime_id: enabledRuntimes[0]?.id || 'owl-native',
        access_mode: 'readwrite',
        approval_policy: 'smart_deny',
        role_hint: '',
      },
    ]);
    setFleetDrafts(
      liveRemoteHosts.map((h) => {
        const snap = hostSnapshots[h.id];
        const firstWs = snap?.workspaces?.[0]?.id || '';
        const firstRt = snap?.agentRuntimes?.find((r) => r.enabled)?.id || 'owl-native';
        return {
          host_id: h.id,
          enabled: false,
          workspace_id: firstWs,
          agent_handle: sanitizeHandle(h.name || h.hostname || 'remote') || 'remote-agent',
          runtime_id: firstRt,
          access_mode: 'readwrite',
          approval_policy: 'smart_deny',
        };
      })
    );
    setMaxAutoHops('3');
    setFormError(null);
    setEditingProfile(false);
    if (userProfile) {
      setDisplayName(userProfile.display_name || '');
      setUserName(userProfile.user_name || '');
      setDepartment(userProfile.department || '');
    }
  }, [modal, workspaces, userProfile, enabledRuntimes, liveRemoteHosts, hostSnapshots]);

  const workspaceOptions = useMemo(
    () => workspaces.map((w) => ({ value: w.id, label: w.name })),
    [workspaces]
  );

  const runtimeOptions = useMemo(
    () =>
      enabledRuntimes.map((r) => ({
        value: r.id,
        label: r.kind === 'acp' ? `${r.name} (ACP)` : r.name,
      })),
    [enabledRuntimes]
  );

  const policyOptions = useMemo(
    () => [
      { value: 'smart_deny', label: t('lanRoom.policySmart') },
      { value: 'allow_all', label: t('lanRoom.policyAllowAll') },
      { value: 'ask', label: t('lanRoom.policyAsk') },
    ],
    [t]
  );

  const accessOptions = useMemo(
    () => [
      { value: 'readwrite', label: t('lanRoom.accessReadWrite') },
      { value: 'readonly', label: t('lanRoom.accessReadOnly') },
    ],
    [t]
  );

  if (!modal) return null;

  const hasWritableSeat = localSeats.some((s) => s.access_mode === 'readwrite');

  const applyPresetHighLow = () => {
    setPureHuman(false);
    setScope('local');
    const firstRt = enabledRuntimes[0]?.id || 'owl-native';
    const secondRt = enabledRuntimes[1]?.id || firstRt;
    setLocalSeats([
      {
        key: `seat-arch-${Date.now()}`,
        agent_handle: 'arch',
        runtime_id: firstRt,
        access_mode: 'readonly',
        approval_policy: 'allow_all',
        role_hint: t('lanRoom.presetArchHint'),
      },
      {
        key: `seat-coder-${Date.now() + 1}`,
        agent_handle: 'coder',
        runtime_id: secondRt,
        access_mode: 'readwrite',
        approval_policy: 'smart_deny',
        role_hint: t('lanRoom.presetCoderHint'),
      },
    ]);
  };

  const handleAddLocalSeat = () => {
    setPureHuman(false);
    const idx = localSeats.length + 1;
    setLocalSeats((prev) => [
      ...prev,
      {
        key: `seat-${Date.now()}-${idx}`,
        agent_handle: idx === 1 ? 'coder' : `reviewer-${idx - 1}`,
        runtime_id: enabledRuntimes[0]?.id || 'owl-native',
        access_mode: prev.some((s) => s.access_mode === 'readwrite') ? 'readonly' : 'readwrite',
        approval_policy: 'smart_deny',
        role_hint: '',
      },
    ]);
  };

  const updateLocalSeat = (key: string, patch: Partial<LocalSeatDraft>) => {
    setLocalSeats((prev) =>
      prev.map((s) => {
        if (s.key !== key) {
          // Enforce at most 1 local readwrite seat: if another seat becomes readwrite, switch previous writer to readonly.
          if (patch.access_mode === 'readwrite' && s.access_mode === 'readwrite') {
            return { ...s, access_mode: 'readonly' };
          }
          return s;
        }
        return { ...s, ...patch };
      })
    );
  };

  const removeLocalSeat = (key: string) => {
    setLocalSeats((prev) => prev.filter((s) => s.key !== key));
  };

  const handleSaveProfile = async () => {
    const updated = await updateUserProfile({
      display_name: displayName.trim() || userProfile?.display_name || 'Owl User',
      user_name: userName.trim() || userProfile?.user_name || 'owl-user',
      department: department.trim(),
    });
    if (updated) {
      setEditingProfile(false);
    }
  };

  const buildSeatPayload = (): LANSeatCreateSpec[] => {
    if (pureHuman) return [];
    return localSeats
      .filter((s) => sanitizeHandle(s.agent_handle) !== '')
      .map((s) => ({
        agent_handle: sanitizeHandle(s.agent_handle),
        runtime_id: s.runtime_id,
        access_mode: s.access_mode,
        approval_policy: s.approval_policy,
        role_hint: s.role_hint.trim(),
      }));
  };

  const handleCreate = async () => {
    if (!workspaceId) {
      setFormError(t('lanRoom.projectRequiredError'));
      return;
    }
    const seats = buildSeatPayload();
    const managedHosts: LANManagedHostInviteSpec[] = fleetDrafts
      .filter((f) => f.enabled && f.workspace_id)
      .map((f) => ({
        host_id: f.host_id,
        workspace_id: f.workspace_id,
        seats: [
          {
            agent_handle: sanitizeHandle(f.agent_handle) || 'remote-agent',
            runtime_id: f.runtime_id || 'owl-native',
            access_mode: f.access_mode,
            approval_policy: f.approval_policy,
          },
        ],
      }));

    setSubmitting(true);
    setFormError(null);
    try {
      const detail = await owlApi.createLANRoom({
        room_name: roomName.trim() || undefined || '',
        scope: managedHosts.length > 0 ? 'lan' : scope,
        workspace_id: workspaceId,
        seats,
        managed_hosts: managedHosts.length > 0 ? managedHosts : undefined,
        pure_human: pureHuman || seats.length === 0,
        max_auto_hops: Math.max(1, parseInt(maxAutoHops, 10) || 3),
      });
      await Promise.all([refreshSessions(), refreshLANRooms()]);
      await selectSession(detail.room.anchor_session_id);
      if (detail.room.scope === 'lan' && detail.room.invite_link) {
        setCreatedInvite({
          inviteLink: detail.room.invite_link,
          hubUrl: detail.room.hub_url,
          sessionId: detail.room.anchor_session_id,
        });
      } else {
        pushToast({ level: 'success', title: t('lanRoom.createdSuccess') });
        closeModal();
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setFormError(msg);
      pushToast({ level: 'error', title: t('lanRoom.createFailed'), description: msg });
    } finally {
      setSubmitting(false);
    }
  };

  const handleJoin = async () => {
    if (!workspaceId) {
      setFormError(t('lanRoom.projectRequiredError'));
      return;
    }
    if (!inviteLink.trim()) {
      setFormError(t('lanRoom.invitePlaceholder'));
      return;
    }
    const seats = buildSeatPayload();
    setSubmitting(true);
    setFormError(null);
    try {
      const detail = await owlApi.joinLANRoom({
        invite_link: inviteLink.trim(),
        workspace_id: workspaceId,
        seats,
        pure_human: pureHuman || seats.length === 0,
      });
      await Promise.all([refreshSessions(), refreshLANRooms()]);
      await selectSession(detail.room.anchor_session_id);
      pushToast({ level: 'success', title: t('lanRoom.joinedSuccess') });
      closeModal();
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setFormError(msg);
      pushToast({ level: 'error', title: t('lanRoom.joinFailed'), description: msg });
    } finally {
      setSubmitting(false);
    }
  };

  const handleCopyInvite = async () => {
    if (!createdInvite?.inviteLink) return;
    try {
      await navigator.clipboard.writeText(createdInvite.inviteLink);
      setCopiedInvite(true);
      setTimeout(() => setCopiedInvite(false), 2000);
    } catch {
      // ignore
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/55 backdrop-blur-[2px] p-4 owl-overlay-anim">
      <div className="flex max-h-[88vh] w-full max-w-[600px] flex-col overflow-hidden rounded-2xl border border-hairline-strong bg-panel text-ink shadow-2xl owl-dialog-anim">
        {/* Header */}
        <div className="flex items-center justify-between border-b border-hairline px-5 py-3.5">
          <div className="flex items-center gap-2.5">
            <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-blue-500/12 text-blue-600 dark:text-blue-400">
              <Users className="h-4 w-4" />
            </div>
            <div>
              <h2 className="text-[14px] font-semibold text-ink">{t('lanRoom.modalTitle')}</h2>
              <p className="text-[11.5px] text-ink-muted">{t('lanRoom.modalSubtitleV2')}</p>
            </div>
          </div>
          <button
            type="button"
            onClick={closeModal}
            className="rounded-lg p-1.5 text-ink-muted hover:bg-hover hover:text-ink"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Invite Success Screen */}
        {createdInvite ? (
          <div className="space-y-4 p-5">
            <div className="rounded-xl border border-emerald-500/30 bg-emerald-500/10 p-4">
              <div className="text-[13px] font-semibold text-emerald-600 dark:text-emerald-400">
                {t('lanRoom.createdSuccess')}
              </div>
              <p className="mt-1 text-[12px] text-ink-secondary">{t('lanRoom.shareInviteDesc')}</p>
              <div className="mt-3 flex items-center gap-2">
                <Input
                  readOnly
                  value={createdInvite.inviteLink}
                  className="font-mono text-[11.5px]"
                />
                <Button size="sm" onClick={handleCopyInvite} className="shrink-0 gap-1.5">
                  {copiedInvite ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                  {copiedInvite ? t('common.copied') : t('lanRoom.copyInvite')}
                </Button>
              </div>
              <div className="mt-2 text-[11px] font-mono text-ink-muted">
                Hub: {createdInvite.hubUrl}
              </div>
            </div>
            <div className="flex justify-end">
              <Button onClick={closeModal}>{t('lanRoom.enterRoom')}</Button>
            </div>
          </div>
        ) : (
          <>
            {/* Mode Switch Tabs */}
            <div className="flex border-b border-hairline px-5 pt-2">
              <button
                type="button"
                onClick={() => {
                  setTab('create');
                  setFormError(null);
                }}
                className={`border-b-2 px-3 py-2 text-[12.5px] font-medium transition-colors ${
                  tab === 'create'
                    ? 'border-blue-500 text-blue-600 dark:text-blue-400'
                    : 'border-transparent text-ink-muted hover:text-ink'
                }`}
              >
                {t('lanRoom.createTab')}
              </button>
              <button
                type="button"
                onClick={() => {
                  setTab('join');
                  setFormError(null);
                }}
                className={`border-b-2 px-3 py-2 text-[12.5px] font-medium transition-colors ${
                  tab === 'join'
                    ? 'border-blue-500 text-blue-600 dark:text-blue-400'
                    : 'border-transparent text-ink-muted hover:text-ink'
                }`}
              >
                {t('lanRoom.joinTab')}
              </button>
            </div>

            <div className="flex-1 space-y-4 overflow-y-auto px-5 py-4">
              {/* Local Identity Banner */}
              <div className="rounded-xl border border-hairline bg-canvas/80 px-3.5 py-2.5">
                <div className="flex items-center justify-between">
                  <div className="flex items-center gap-2 text-[12px]">
                    <User className="h-3.5 w-3.5 text-blue-600 dark:text-blue-400" />
                    <span className="font-medium text-ink">
                      {userProfile?.display_name || 'Owl User'}
                    </span>
                    <span className="text-ink-muted">@{userProfile?.user_name || 'local'}</span>
                    {userProfile?.department && (
                      <span className="rounded bg-elevated px-1.5 py-0.5 text-[10.5px] text-ink-muted">
                        {userProfile.department}
                      </span>
                    )}
                  </div>
                  <button
                    type="button"
                    onClick={() => setEditingProfile((v) => !v)}
                    className="inline-flex items-center gap-1 text-[11.5px] text-blue-600 hover:underline dark:text-blue-400"
                  >
                    <Pencil className="h-3 w-3" />
                    {t('lanRoom.editIdentity')}
                  </button>
                </div>
                {editingProfile && (
                  <div className="mt-2.5 grid grid-cols-3 gap-2 border-t border-hairline pt-2.5">
                    <Input
                      value={displayName}
                      onChange={(e) => setDisplayName(e.target.value)}
                      placeholder={t('lanRoom.displayName')}
                      className="h-8 text-[12px]"
                    />
                    <Input
                      value={userName}
                      onChange={(e) => setUserName(e.target.value)}
                      placeholder={t('lanRoom.userName')}
                      className="h-8 text-[12px]"
                    />
                    <div className="flex gap-1.5">
                      <Input
                        value={department}
                        onChange={(e) => setDepartment(e.target.value)}
                        placeholder={t('lanRoom.department')}
                        className="h-8 text-[12px]"
                      />
                      <Button size="sm" className="h-8 shrink-0 px-2.5" onClick={handleSaveProfile}>
                        {t('common.save')}
                      </Button>
                    </div>
                  </div>
                )}
              </div>

              {/* Mandatory Local Project Directory */}
              {workspaces.length === 0 ? (
                <div className="rounded-xl border border-amber-500/35 bg-amber-500/10 px-3.5 py-3 text-[12px] text-amber-700 dark:text-amber-300">
                  {t('lanRoom.noWorkspaceHint')}
                </div>
              ) : (
                <div className="grid grid-cols-2 gap-3">
                  <div>
                    <label className="mb-1 block text-[11.5px] font-medium text-ink-secondary">
                      {t('lanRoom.bindProject')} *
                    </label>
                    <SimpleSelect
                      value={workspaceId}
                      onValueChange={setWorkspaceId}
                      options={workspaceOptions}
                      placeholder={t('lanRoom.selectProject')}
                    />
                  </div>
                  {tab === 'create' ? (
                    <div>
                      <label className="mb-1 block text-[11.5px] font-medium text-ink-secondary">
                        {t('lanRoom.roomName')}
                      </label>
                      <Input
                        value={roomName}
                        onChange={(e) => setRoomName(e.target.value)}
                        placeholder={t('lanRoom.roomNamePlaceholder')}
                        className="h-9 text-[12.5px]"
                      />
                    </div>
                  ) : (
                    <div>
                      <label className="mb-1 block text-[11.5px] font-medium text-ink-secondary">
                        {t('lanRoom.inviteLink')} *
                      </label>
                      <div className="relative">
                        <Link2 className="pointer-events-none absolute left-2.5 top-2.5 h-3.5 w-3.5 text-ink-muted" />
                        <Input
                          value={inviteLink}
                          onChange={(e) => setInviteLink(e.target.value)}
                          placeholder="owl-room://..."
                          className="h-9 pl-8 font-mono text-[12px]"
                        />
                      </div>
                    </div>
                  )}
                </div>
              )}

              {/* Create Scope & Quick Presets */}
              {tab === 'create' && (
                <div className="space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-1.5">
                      <button
                        type="button"
                        onClick={() => setScope('lan')}
                        className={`inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1.5 text-[11.5px] font-medium transition-colors ${
                          scope === 'lan'
                            ? 'border-blue-500/60 bg-blue-500/12 text-blue-700 dark:text-blue-300'
                            : 'border-hairline bg-elevated text-ink-secondary hover:text-ink'
                        }`}
                      >
                        <Globe className="h-3.5 w-3.5" />
                        {t('lanRoom.scopeLAN')}
                      </button>
                      <button
                        type="button"
                        onClick={() => setScope('local')}
                        className={`inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1.5 text-[11.5px] font-medium transition-colors ${
                          scope === 'local'
                            ? 'border-blue-500/60 bg-blue-500/12 text-blue-700 dark:text-blue-300'
                            : 'border-hairline bg-elevated text-ink-secondary hover:text-ink'
                        }`}
                      >
                        <Laptop className="h-3.5 w-3.5" />
                        {t('lanRoom.scopeLocal')}
                      </button>
                    </div>

                    <button
                      type="button"
                      onClick={applyPresetHighLow}
                      className="inline-flex items-center gap-1 rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-2.5 py-1 text-[11px] font-medium text-emerald-700 hover:bg-emerald-500/15 dark:text-emerald-300"
                    >
                      <Sparkles className="h-3 w-3" />
                      {t('lanRoom.presetHighLow')}
                    </button>
                  </div>
                </div>
              )}

              {/* Local Seats Builder (0..N seats; max 1 readwrite) */}
              <div className="space-y-2 rounded-xl border border-hairline bg-canvas/70 p-3">
                <div className="flex items-center justify-between">
                  <div>
                    <div className="text-[12px] font-semibold text-ink">
                      {t('lanRoom.localSeatsTitle')}
                    </div>
                    <div className="text-[11px] text-ink-muted">
                      {t('lanRoom.localSeatsRule')}
                    </div>
                  </div>
                  <div className="flex items-center gap-1.5">
                    <button
                      type="button"
                      onClick={() => setPureHuman((v) => !v)}
                      className={`rounded-lg border px-2 py-1 text-[11px] font-medium transition-colors ${
                        pureHuman
                          ? 'border-blue-500/60 bg-blue-500/12 text-blue-700 dark:text-blue-300'
                          : 'border-hairline bg-elevated text-ink-secondary hover:text-ink'
                      }`}
                    >
                      {t('lanRoom.pureHumanToggle')}
                    </button>
                    {!pureHuman && (
                      <Button
                        type="button"
                        size="sm"
                        variant="secondary"
                        className="h-7 gap-1 px-2 text-[11px]"
                        onClick={handleAddLocalSeat}
                      >
                        <Plus className="h-3 w-3" />
                        {t('lanRoom.addSeat')}
                      </Button>
                    )}
                  </div>
                </div>

                {pureHuman ? (
                  <div className="rounded-lg border border-dashed border-hairline px-3 py-2.5 text-[11.5px] text-ink-muted">
                    {t('lanRoom.pureHumanDesc')}
                  </div>
                ) : (
                  <div className="space-y-2">
                    {localSeats.map((seat) => (
                      <div
                        key={seat.key}
                        className="space-y-2 rounded-lg border border-hairline bg-elevated p-2.5"
                      >
                        <div className="grid grid-cols-12 items-center gap-2">
                          <div className="col-span-3">
                            <Input
                              value={seat.agent_handle}
                              onChange={(e) =>
                                updateLocalSeat(seat.key, { agent_handle: e.target.value })
                              }
                              placeholder="@handle"
                              className="h-8 font-mono text-[12px]"
                            />
                          </div>
                          <div className="col-span-3">
                            <SimpleSelect
                              value={seat.runtime_id}
                              onValueChange={(v) => updateLocalSeat(seat.key, { runtime_id: v })}
                              options={runtimeOptions}
                            />
                          </div>
                          <div className="col-span-2">
                            <SimpleSelect
                              value={seat.access_mode}
                              onValueChange={(v) =>
                                updateLocalSeat(seat.key, { access_mode: v as LANAccessMode })
                              }
                              options={accessOptions}
                            />
                          </div>
                          <div className="col-span-3">
                            <SimpleSelect
                              value={seat.approval_policy}
                              onValueChange={(v) =>
                                updateLocalSeat(seat.key, {
                                  approval_policy: v as LANApprovalPolicy,
                                })
                              }
                              options={policyOptions}
                            />
                          </div>
                          <div className="col-span-1 flex justify-end">
                            <button
                              type="button"
                              onClick={() => removeLocalSeat(seat.key)}
                              className="rounded p-1 text-ink-muted hover:bg-red-500/10 hover:text-red-500"
                              title={t('common.delete')}
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          </div>
                        </div>
                        <div className="flex items-center gap-2">
                          {seat.access_mode === 'readonly' && (
                            <span className="inline-flex shrink-0 items-center gap-1 rounded bg-blue-500/10 px-1.5 py-0.5 text-[10.5px] font-medium text-blue-700 dark:text-blue-300">
                              <Lock className="h-2.5 w-2.5" />
                              {t('lanRoom.hardReadOnlyTag')}
                            </span>
                          )}
                          <Input
                            value={seat.role_hint}
                            onChange={(e) =>
                              updateLocalSeat(seat.key, { role_hint: e.target.value })
                            }
                            placeholder={t('lanRoom.roleHintPlaceholder')}
                            className="h-7 text-[11.5px]"
                          />
                        </div>
                      </div>
                    ))}
                    {hasWritableSeat && localSeats.length >= 2 && (
                      <div className="text-[11px] text-emerald-600 dark:text-emerald-400">
                        {t('lanRoom.singleWriterEnforcedTip')}
                      </div>
                    )}
                  </div>
                )}
              </div>

              {/* Optional Phase 6 Managed Fleet Hosts (Scene A) */}
              {tab === 'create' && liveRemoteHosts.length > 0 && (
                <div className="space-y-2 rounded-xl border border-hairline bg-canvas/70 p-3">
                  <div className="flex items-center gap-1.5 text-[12px] font-semibold text-ink">
                    <Monitor className="h-3.5 w-3.5 text-emerald-500" />
                    {t('lanRoom.managedFleetSection')}
                  </div>
                  <p className="text-[11px] text-ink-muted">{t('lanRoom.managedFleetHint')}</p>
                  <div className="space-y-2">
                    {fleetDrafts.map((fd) => {
                      const host = liveRemoteHosts.find((h) => h.id === fd.host_id);
                      const snap = hostSnapshots[fd.host_id];
                      const wsOpts = (snap?.workspaces || []).map((w) => ({
                        value: w.id,
                        label: w.name,
                      }));
                      const rtOpts = (snap?.agentRuntimes || [])
                        .filter((r) => r.enabled)
                        .map((r) => ({
                          value: r.id,
                          label: r.kind === 'acp' ? `${r.name} (ACP)` : r.name,
                        }));
                      return (
                        <div
                          key={fd.host_id}
                          className="rounded-lg border border-hairline bg-elevated p-2.5"
                        >
                          <div className="flex items-center justify-between gap-2">
                            <label className="flex cursor-pointer items-center gap-2 text-[12px] font-medium text-ink">
                              <input
                                type="checkbox"
                                checked={fd.enabled}
                                onChange={(e) =>
                                  setFleetDrafts((prev) =>
                                    prev.map((x) =>
                                      x.host_id === fd.host_id
                                        ? { ...x, enabled: e.target.checked }
                                        : x
                                    )
                                  )
                                }
                                className="h-3.5 w-3.5 accent-blue-600"
                              />
                              <span>{host?.name || fd.host_id}</span>
                              <span className="text-[10.5px] font-mono text-ink-muted">
                                {host?.platform}
                              </span>
                            </label>
                          </div>
                          {fd.enabled && (
                            <div className="mt-2 grid grid-cols-4 gap-2">
                              <SimpleSelect
                                value={fd.workspace_id}
                                onValueChange={(v) =>
                                  setFleetDrafts((prev) =>
                                    prev.map((x) =>
                                      x.host_id === fd.host_id ? { ...x, workspace_id: v } : x
                                    )
                                  )
                                }
                                options={wsOpts}
                                placeholder={t('lanRoom.selectProject')}
                              />
                              <Input
                                value={fd.agent_handle}
                                onChange={(e) =>
                                  setFleetDrafts((prev) =>
                                    prev.map((x) =>
                                      x.host_id === fd.host_id
                                        ? { ...x, agent_handle: e.target.value }
                                        : x
                                    )
                                  )
                                }
                                placeholder="@handle"
                                className="h-8 font-mono text-[12px]"
                              />
                              <SimpleSelect
                                value={fd.runtime_id}
                                onValueChange={(v) =>
                                  setFleetDrafts((prev) =>
                                    prev.map((x) =>
                                      x.host_id === fd.host_id ? { ...x, runtime_id: v } : x
                                    )
                                  )
                                }
                                options={
                                  rtOpts.length > 0
                                    ? rtOpts
                                    : [{ value: 'owl-native', label: 'Owl Native' }]
                                }
                              />
                              <SimpleSelect
                                value={fd.approval_policy}
                                onValueChange={(v) =>
                                  setFleetDrafts((prev) =>
                                    prev.map((x) =>
                                      x.host_id === fd.host_id
                                        ? { ...x, approval_policy: v as LANApprovalPolicy }
                                        : x
                                    )
                                  )
                                }
                                options={policyOptions}
                              />
                            </div>
                          )}
                        </div>
                      );
                    })}
                  </div>
                </div>
              )}

              {tab === 'create' && (
                <div className="flex items-center justify-between text-[12px]">
                  <span className="text-ink-secondary">{t('lanRoom.maxAutoHops')}</span>
                  <Input
                    type="number"
                    min={1}
                    max={10}
                    value={maxAutoHops}
                    onChange={(e) => setMaxAutoHops(e.target.value)}
                    className="h-8 w-20 text-center text-[12px]"
                  />
                </div>
              )}

              {formError && (
                <div className="rounded-lg border border-red-500/30 bg-red-500/10 px-3 py-2 text-[12px] text-red-600 dark:text-red-400">
                  {formError}
                </div>
              )}
            </div>

            {/* Footer */}
            <div className="flex items-center justify-end gap-2 border-t border-hairline px-5 py-3">
              <Button variant="ghost" onClick={closeModal}>
                {t('common.cancel')}
              </Button>
              <Button
                disabled={submitting || workspaces.length === 0 || !workspaceId}
                onClick={tab === 'create' ? handleCreate : handleJoin}
                className="gap-1.5"
              >
                {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                {tab === 'create' ? t('lanRoom.createAction') : t('lanRoom.joinAction')}
              </Button>
            </div>
          </>
        )}
      </div>
    </div>
  );
};
