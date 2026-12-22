import React, { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Check,
  Copy,
  Link2,
  Loader2,
  User,
  Users,
  X,
} from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type { LANApprovalPolicy } from '../types/owl';
import { Button } from './ui/button';
import { Input } from './ui/input';
import { SimpleSelect } from './ui/select';

export const LANRoomModal: React.FC = () => {
  const { t } = useTranslation();
  const modal = useOwlStore((s) => s.lanRoomModal);
  const closeModal = useOwlStore((s) => s.closeLANRoomModal);
  const workspaces = useOwlStore((s) => s.workspaces);
  const agentRuntimes = useOwlStore((s) => s.agentRuntimes);
  const userProfile = useOwlStore((s) => s.userProfile);
  const updateUserProfile = useOwlStore((s) => s.updateUserProfile);
  const refreshSessions = useOwlStore((s) => s.refreshSessions);
  const refreshLANRooms = useOwlStore((s) => s.refreshLANRooms);
  const selectSession = useOwlStore((s) => s.selectSession);
  const pushToast = useOwlStore((s) => s.pushToast);

  const [tab, setTab] = useState<'create' | 'join'>('create');
  const [roomName, setRoomName] = useState('');
  const [inviteLink, setInviteLink] = useState('');
  const [workspaceId, setWorkspaceId] = useState('');
  const [runtimeId, setRuntimeId] = useState('owl-native');
  const [agentHandle, setAgentHandle] = useState('');
  const [approvalPolicy, setApprovalPolicy] = useState<LANApprovalPolicy>('smart_deny');
  const [maxAutoHops, setMaxAutoHops] = useState('3');
  const [submitting, setSubmitting] = useState(false);
  const [handleError, setHandleError] = useState<string | null>(null);

  // Quick identity editing
  const [editingProfile, setEditingProfile] = useState(false);
  const [displayName, setDisplayName] = useState('');
  const [userName, setUserName] = useState('');
  const [department, setDepartment] = useState('');

  // Created invite preview
  const [createdInvite, setCreatedInvite] = useState<{
    inviteLink: string;
    hubUrl: string;
    sessionId: string;
  } | null>(null);
  const [copiedInvite, setCopiedInvite] = useState(false);

  useEffect(() => {
    if (!modal) return;
    setTab(modal.mode);
    setCreatedInvite(null);
    setCopiedInvite(false);
    setInviteLink('');
    setRoomName('');
    const defaultWs = modal.workspaceId || workspaces[0]?.id || '';
    setWorkspaceId(defaultWs);
    const defaultHandleSource = userProfile?.user_name || userProfile?.display_name || '';
    setAgentHandle(
      defaultHandleSource
        .toLowerCase()
        .replace(/[^a-z0-9._-]+/g, '-')
        .replace(/^-+|-+$/g, '')
    );
    setRuntimeId('owl-native');
    setApprovalPolicy('smart_deny');
    setMaxAutoHops('3');
    setHandleError(null);
    setEditingProfile(false);
    if (userProfile) {
      setDisplayName(userProfile.display_name || '');
      setUserName(userProfile.user_name || '');
      setDepartment(userProfile.department || '');
    }
  }, [modal, workspaces, userProfile]);

  const workspaceOptions = useMemo(
    () => workspaces.map((w) => ({ value: w.id, label: w.name })),
    [workspaces]
  );

  const runtimeOptions = useMemo(() => {
    const enabled = agentRuntimes.filter((r) => r.enabled);
    if (enabled.length === 0) {
      return [{ value: 'owl-native', label: 'Owl Native' }];
    }
    return enabled.map((r) => ({
      value: r.id,
      label: r.kind === 'acp' ? `${r.name} (ACP)` : r.name,
    }));
  }, [agentRuntimes]);

  const policyOptions = useMemo(
    () => [
      { value: 'smart_deny', label: t('lanRoom.policySmart') },
      { value: 'ask', label: t('lanRoom.policyAsk') },
      { value: 'allow_all', label: t('lanRoom.policyAllowAll') },
    ],
    [t]
  );

  if (!modal) return null;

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

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!workspaceId) {
      pushToast({ level: 'warn', title: t('lanRoom.workspaceRequired') });
      return;
    }
    setHandleError(null);
    setSubmitting(true);
    try {
      if (tab === 'create') {
        const hops = Math.max(1, Math.min(20, parseInt(maxAutoHops, 10) || 3));
        const detail = await owlApi.createLANRoom({
          room_name: roomName.trim() || t('lanRoom.defaultRoomName'),
          workspace_id: workspaceId,
          runtime_id: runtimeId,
          agent_handle: agentHandle.trim() || undefined,
          approval_policy: approvalPolicy,
          max_auto_hops: hops,
        });
        await Promise.all([refreshSessions(), refreshLANRooms()]);
        setCreatedInvite({
          inviteLink: detail.room.invite_link || '',
          hubUrl: detail.room.hub_url,
          sessionId: detail.room.session_id,
        });
        pushToast({ level: 'success', title: t('lanRoom.createdToast') });
      } else {
        if (!inviteLink.trim()) {
          pushToast({ level: 'warn', title: t('lanRoom.inviteRequired') });
          return;
        }
        const detail = await owlApi.joinLANRoom({
          invite_link: inviteLink.trim(),
          workspace_id: workspaceId,
          runtime_id: runtimeId,
          agent_handle: agentHandle.trim() || undefined,
          approval_policy: approvalPolicy,
        });
        await Promise.all([refreshSessions(), refreshLANRooms()]);
        await selectSession(detail.room.session_id);
        pushToast({ level: 'success', title: t('lanRoom.joinedToast') });
        closeModal();
      }
    } catch (err) {
      const errMsg = err instanceof Error ? err.message : String(err);
      if (errMsg.includes('handle_conflict') || errMsg.includes('already taken')) {
        setHandleError(t('lanRoom.handleConflictError', { handle: agentHandle.trim() || 'handle' }));
      }
      pushToast({
        level: 'error',
        title: t('lanRoom.actionFailed'),
        description: errMsg,
      });
    } finally {
      setSubmitting(false);
    }
  };

  const handleCopyInvite = async () => {
    if (!createdInvite?.inviteLink) return;
    try {
      await navigator.clipboard.writeText(createdInvite.inviteLink);
      setCopiedInvite(true);
      setTimeout(() => setCopiedInvite(false), 1800);
    } catch {
      // ignore
    }
  };

  const handleEnterCreatedRoom = async () => {
    if (!createdInvite) return;
    const sid = createdInvite.sessionId;
    closeModal();
    await selectSession(sid);
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-[2px]">
      <div className="w-full max-w-lg rounded-2xl border border-hairline-strong bg-panel shadow-2xl overflow-hidden">
        {/* Header */}
        <div className="flex items-center justify-between border-b border-hairline px-5 py-3.5 bg-elevated/70">
          <div className="flex items-center gap-2">
            <Users className="h-4 w-4 text-amber-500" />
            <h3 className="text-sm font-semibold text-ink">{t('lanRoom.modalTitle')}</h3>
          </div>
          <button
            type="button"
            onClick={closeModal}
            className="rounded-lg p-1 text-ink-muted hover:bg-hover hover:text-ink"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Success Invite View after Host Creation */}
        {createdInvite ? (
          <div className="p-5 space-y-4">
            <div className="rounded-xl border border-emerald-500/30 bg-emerald-500/[0.06] p-4 space-y-2">
              <p className="text-sm font-medium owl-text-success">{t('lanRoom.roomReadyTitle')}</p>
              <p className="text-xs text-ink-secondary">{t('lanRoom.roomReadyDesc')}</p>
            </div>

            <div className="space-y-1.5">
              <label className="text-xs font-medium text-ink-secondary">
                {t('lanRoom.inviteCodeLabel')}
              </label>
              <div className="flex items-center gap-2">
                <Input
                  readOnly
                  value={createdInvite.inviteLink}
                  className="font-mono text-xs"
                />
                <Button type="button" variant="secondary" size="sm" onClick={() => void handleCopyInvite()}>
                  {copiedInvite ? <Check className="h-3.5 w-3.5 owl-text-success" /> : <Copy className="h-3.5 w-3.5" />}
                  <span>{copiedInvite ? t('common.copied') : t('common.copy')}</span>
                </Button>
              </div>
            </div>

            <div className="space-y-1">
              <span className="text-[11px] text-ink-muted">{t('lanRoom.hubAddressLabel')}</span>
              <div className="rounded-lg border border-hairline bg-canvas px-3 py-1.5 font-mono text-xs text-ink-secondary break-all">
                {createdInvite.hubUrl}
              </div>
            </div>

            <div className="flex justify-end gap-2 pt-2">
              <Button type="button" onClick={() => void handleEnterCreatedRoom()}>
                {t('lanRoom.enterRoomBtn')}
              </Button>
            </div>
          </div>
        ) : (
          <form onSubmit={(e) => void handleSubmit(e)} className="p-5 space-y-4">
            {/* Mode Switcher */}
            <div className="grid grid-cols-2 gap-1 rounded-xl border border-hairline bg-canvas p-1">
              <button
                type="button"
                onClick={() => setTab('create')}
                className={`rounded-lg py-1.5 text-xs font-medium transition-colors ${
                  tab === 'create'
                    ? 'bg-active text-ink shadow-sm'
                    : 'text-ink-muted hover:text-ink'
                }`}
              >
                {t('lanRoom.tabCreate')}
              </button>
              <button
                type="button"
                onClick={() => setTab('join')}
                className={`rounded-lg py-1.5 text-xs font-medium transition-colors ${
                  tab === 'join'
                    ? 'bg-active text-ink shadow-sm'
                    : 'text-ink-muted hover:text-ink'
                }`}
              >
                {t('lanRoom.tabJoin')}
              </button>
            </div>

            {/* Local User Identity Banner */}
            <div className="rounded-xl border border-hairline bg-elevated/50 p-3 space-y-2">
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2 min-w-0">
                  <User className="h-3.5 w-3.5 text-amber-500 shrink-0" />
                  <span className="text-xs font-medium text-ink truncate">
                    {userProfile?.display_name || 'Owl User'}
                    {userProfile?.user_name ? ` (${userProfile.user_name})` : ''}
                  </span>
                  {userProfile?.department && (
                    <span className="text-[11px] text-ink-muted truncate">
                      · {userProfile.department}
                    </span>
                  )}
                </div>
                <button
                  type="button"
                  onClick={() => setEditingProfile((v) => !v)}
                  className="text-[11px] text-amber-600 dark:text-amber-400 hover:underline shrink-0"
                >
                  {editingProfile ? t('common.cancel') : t('lanRoom.editIdentity')}
                </button>
              </div>
              {editingProfile && (
                <div className="grid grid-cols-3 gap-2 pt-1">
                  <Input
                    value={displayName}
                    onChange={(e) => setDisplayName(e.target.value)}
                    placeholder={t('lanRoom.displayNamePlaceholder')}
                    className="h-8 text-xs"
                  />
                  <Input
                    value={userName}
                    onChange={(e) => setUserName(e.target.value)}
                    placeholder={t('lanRoom.userNamePlaceholder')}
                    className="h-8 text-xs font-mono"
                  />
                  <div className="flex gap-1">
                    <Input
                      value={department}
                      onChange={(e) => setDepartment(e.target.value)}
                      placeholder={t('lanRoom.departmentPlaceholder')}
                      className="h-8 text-xs"
                    />
                    <Button type="button" size="sm" onClick={() => void handleSaveProfile()}>
                      {t('common.save')}
                    </Button>
                  </div>
                </div>
              )}
            </div>

            {tab === 'create' ? (
              <div className="space-y-1.5">
                <label className="text-xs font-medium text-ink-secondary">
                  {t('lanRoom.roomNameLabel')}
                </label>
                <Input
                  value={roomName}
                  onChange={(e) => setRoomName(e.target.value)}
                  placeholder={t('lanRoom.roomNamePlaceholder')}
                />
              </div>
            ) : (
              <div className="space-y-1.5">
                <label className="text-xs font-medium text-ink-secondary flex items-center gap-1.5">
                  <Link2 className="h-3.5 w-3.5" />
                  <span>{t('lanRoom.inviteCodeLabel')}</span>
                </label>
                <Input
                  value={inviteLink}
                  onChange={(e) => setInviteLink(e.target.value)}
                  placeholder="owl-room://..."
                  className="font-mono text-xs"
                />
              </div>
            )}

            {/* Bound Workspace (1 room : 1 local project) */}
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <label className="text-xs font-medium text-ink-secondary">
                  {t('lanRoom.bindProjectLabel')}
                </label>
                <SimpleSelect
                  value={workspaceId}
                  onValueChange={(val) => {
                    setWorkspaceId(val);
                  }}
                  options={workspaceOptions}
                  placeholder={t('lanRoom.selectProjectPlaceholder')}
                />
              </div>

              <div className="space-y-1.5">
                <label className="text-xs font-medium text-ink-secondary">
                  {t('lanRoom.runtimeLabel')}
                </label>
                <SimpleSelect
                  value={runtimeId}
                  onValueChange={setRuntimeId}
                  options={runtimeOptions}
                />
              </div>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <label className="text-xs font-medium text-ink-secondary">
                  {t('lanRoom.handleLabel')}
                </label>
                <Input
                  value={agentHandle}
                  onChange={(e) => {
                    setAgentHandle(e.target.value);
                    if (handleError) setHandleError(null);
                  }}
                  placeholder={userProfile?.user_name || 'e.g. wangqi'}
                  className={`font-mono ${handleError ? 'border-rose-500/70' : ''}`}
                />
                {handleError && (
                  <p className="text-[11px] owl-text-danger">{handleError}</p>
                )}
              </div>

              <div className="space-y-1.5">
                <label className="text-xs font-medium text-ink-secondary">
                  {t('lanRoom.policyLabel')}
                </label>
                <SimpleSelect
                  value={approvalPolicy}
                  onValueChange={(v) => setApprovalPolicy(v as LANApprovalPolicy)}
                  options={policyOptions}
                />
              </div>
            </div>

            {tab === 'create' && (
              <div className="space-y-1.5">
                <label className="text-xs font-medium text-ink-secondary">
                  {t('lanRoom.maxHopsLabel')}
                </label>
                <Input
                  type="number"
                  min={1}
                  max={20}
                  value={maxAutoHops}
                  onChange={(e) => setMaxAutoHops(e.target.value)}
                  className="w-28 font-mono"
                />
              </div>
            )}

            <div className="flex items-center justify-end gap-2 pt-2 border-t border-hairline">
              <Button type="button" variant="secondary" size="sm" onClick={closeModal}>
                {t('common.cancel')}
              </Button>
              <Button type="submit" size="sm" disabled={submitting || workspaces.length === 0}>
                {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                <span>{tab === 'create' ? t('lanRoom.createBtn') : t('lanRoom.joinBtn')}</span>
              </Button>
            </div>
          </form>
        )}
      </div>
    </div>
  );
};
