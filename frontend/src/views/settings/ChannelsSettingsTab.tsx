import React, { useCallback, useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  RefreshCw,
  CheckCircle2,
  XCircle,
  AlertTriangle,
  Eye,
  EyeOff,
  Save,
  Play,
  Square,
  PlugZap,
  ChevronDown,
  ChevronRight,
  Trash2,
  ExternalLink,
  Shield,
  SlidersHorizontal,
  KeyRound,
  Puzzle,
  Info,
  Link2,
} from 'lucide-react';
import { owlApi } from '../../api/client';
import { useOwlStore } from '../../store/useOwlStore';
import { ChannelBrandIcon } from '../../components/ChannelBrandIcon';
import type {
  ChannelBindingView,
  ChannelDisplayOptions,
  ChannelHealthState,
  ChannelPolicy,
  ChannelView,
  TestChannelResult,
} from '../../types/owl';
import { formatRelativeTime } from '../../utils/format';
import { Button } from '../../components/ui/button';
import { Input } from '../../components/ui/input';
import { Badge } from '../../components/ui/badge';
import { Switch } from '../../components/ui/switch';
import { SimpleSelect } from '../../components/ui/select';

interface ChannelDraft {
  enabled: boolean;
  policy: ChannelPolicy;
  display: ChannelDisplayOptions;
  options: Record<string, unknown>;
  secrets: Record<string, string>;
  clearSecrets: string[];
  allowFromText: string;
}

function buildDraftFromView(ch: ChannelView): ChannelDraft {
  const allowFrom = ch.policy?.allow_from ?? [];
  return {
    enabled: ch.enabled,
    policy: {
      dm_policy: ch.policy?.dm_policy || 'open',
      group_policy: ch.policy?.group_policy || 'open',
      dm_disabled: Boolean(ch.policy?.dm_disabled),
      group_disabled: Boolean(ch.policy?.group_disabled),
      require_mention: ch.policy?.require_mention ?? true,
      allow_from: allowFrom,
      deny_message: ch.policy?.deny_message ?? '',
    },
    display: {
      bot_prefix: ch.display?.bot_prefix ?? '',
      show_thinking: Boolean(ch.display?.show_thinking),
      show_tool_calls: Boolean(ch.display?.show_tool_calls),
      show_tool_results: Boolean(ch.display?.show_tool_results),
      tool_call_max_length: ch.display?.tool_call_max_length ?? 200,
      tool_result_max_length: ch.display?.tool_result_max_length ?? 500,
      streaming_enabled: ch.display?.streaming_enabled ?? true,
    },
    options: { ...(ch.options ?? {}) },
    secrets: {},
    clearSecrets: [],
    allowFromText: allowFrom.join(', '),
  };
}

function parseAllowList(raw: string): string[] {
  return raw
    .split(/[\n,，]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}

function strOpt(opts: Record<string, unknown>, key: string, fallback = ''): string {
  const v = opts[key];
  if (typeof v === 'string') return v;
  if (typeof v === 'number') return String(v);
  return fallback;
}

function boolOpt(opts: Record<string, unknown>, key: string, fallback = false): boolean {
  const v = opts[key];
  if (typeof v === 'boolean') return v;
  return fallback;
}

function isBrandAppIcon(key: string): boolean {
  const k = key.replace(/^channel:/, '').toLowerCase();
  return k === 'feishu' || k === 'lark' || k === 'telegram' || k === 'qq';
}

export const ChannelsSettingsTab: React.FC = () => {
  const { t } = useTranslation();
  const channelRevision = useOwlStore((s) => s.channelRevision);
  const pushToast = useOwlStore((s) => s.pushToast);
  const setActiveAppView = useOwlStore((s) => s.setActiveAppView);
  const selectSession = useOwlStore((s) => s.selectSession);

  const [channels, setChannels] = useState<ChannelView[]>([]);
  const [loading, setLoading] = useState(true);
  const [expandedKey, setExpandedKey] = useState<string | null>(null);
  const [drafts, setDrafts] = useState<Record<string, ChannelDraft>>({});
  const [dirtyMap, setDirtyMap] = useState<Record<string, boolean>>({});
  const [visibleSecrets, setVisibleSecrets] = useState<Record<string, boolean>>({});
  const [savingKey, setSavingKey] = useState<string | null>(null);
  const [togglingKey, setTogglingKey] = useState<string | null>(null);
  const [testingKey, setTestingKey] = useState<string | null>(null);
  const [testResults, setTestResults] = useState<Record<string, TestChannelResult>>({});
  const [bindingsByKey, setBindingsByKey] = useState<Record<string, ChannelBindingView[]>>({});
  const [loadingBindingsKey, setLoadingBindingsKey] = useState<string | null>(null);
  const [showAdvancedFeishu, setShowAdvancedFeishu] = useState(false);

  const loadChannels = useCallback(async (silent = false) => {
    if (!silent) setLoading(true);
    try {
      const list = await owlApi.listChannels();
      setChannels(list);
      setDrafts((prev) => {
        const next = { ...prev };
        for (const ch of list) {
          const k = ch.descriptor.key;
          if (!prev[k]) {
            next[k] = buildDraftFromView(ch);
          }
        }
        return next;
      });
    } catch (err) {
      if (!silent) {
        pushToast({
          level: 'error',
          title: t('settings.channels.loadFailed'),
          description: err instanceof Error ? err.message : String(err),
        });
      }
    } finally {
      if (!silent) setLoading(false);
    }
  }, [pushToast, t]);

  const loadBindings = useCallback(async (key: string) => {
    setLoadingBindingsKey(key);
    try {
      const list = await owlApi.listChannelBindings(key);
      setBindingsByKey((prev) => ({ ...prev, [key]: list }));
    } catch {
      // ignore non-fatal binding read errors
    } finally {
      setLoadingBindingsKey((cur) => (cur === key ? null : cur));
    }
  }, []);

  useEffect(() => {
    void loadChannels(false);
  }, [loadChannels]);

  useEffect(() => {
    if (channelRevision > 0) {
      void loadChannels(true);
      if (expandedKey) {
        void loadBindings(expandedKey);
      }
    }
  }, [channelRevision, expandedKey, loadChannels, loadBindings]);

  useEffect(() => {
    if (expandedKey) {
      void loadBindings(expandedKey);
    }
  }, [expandedKey, loadBindings]);

  const updateDraft = (key: string, updater: (d: ChannelDraft) => ChannelDraft) => {
    const ch = channels.find((c) => c.descriptor.key === key);
    setDrafts((prev) => {
      const base = prev[key] ?? (ch ? buildDraftFromView(ch) : null);
      if (!base) return prev;
      return { ...prev, [key]: updater(base) };
    });
    setDirtyMap((prev) => ({ ...prev, [key]: true }));
  };

  const handleToggleExpand = (ch: ChannelView) => {
    const key = ch.descriptor.key;
    if (expandedKey === key) {
      setExpandedKey(null);
      return;
    }
    if (!dirtyMap[key]) {
      setDrafts((prev) => ({ ...prev, [key]: buildDraftFromView(ch) }));
    }
    setExpandedKey(key);
  };

  const handleQuickEnableToggle = async (ch: ChannelView, enabled: boolean) => {
    const key = ch.descriptor.key;
    setTogglingKey(key);
    try {
      const updated = await owlApi.updateChannel(key, { enabled });
      setChannels((prev) => prev.map((c) => (c.descriptor.key === key ? updated : c)));
      setDrafts((prev) => ({
        ...prev,
        [key]: { ...(prev[key] ?? buildDraftFromView(updated)), enabled: updated.enabled },
      }));
      if (updated.status.state === 'error' && updated.status.last_error) {
        pushToast({
          level: 'warn',
          title: t('settings.channels.startedWithWarning', { name: ch.descriptor.name }),
          description: updated.status.last_error,
        });
        setExpandedKey(key);
      } else {
        pushToast({
          level: 'success',
          title: enabled
            ? t('settings.channels.enabledToast', { name: ch.descriptor.name })
            : t('settings.channels.disabledToast', { name: ch.descriptor.name }),
        });
      }
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('settings.channels.saveFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setTogglingKey(null);
    }
  };

  const handleStartStop = async (ch: ChannelView) => {
    const key = ch.descriptor.key;
    const isRunning =
      ch.status.state === 'connected' ||
      ch.status.state === 'connecting' ||
      ch.status.state === 'reconnecting';
    setTogglingKey(key);
    try {
      const updated = isRunning ? await owlApi.stopChannel(key) : await owlApi.startChannel(key);
      setChannels((prev) => prev.map((c) => (c.descriptor.key === key ? updated : c)));
      pushToast({
        level: 'success',
        title: isRunning
          ? t('settings.channels.stoppedToast', { name: ch.descriptor.name })
          : t('settings.channels.startedToast', { name: ch.descriptor.name }),
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('settings.channels.actionFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
      void loadChannels(true);
    } finally {
      setTogglingKey(null);
    }
  };

  const handleSave = async (ch: ChannelView) => {
    const key = ch.descriptor.key;
    const draft = drafts[key];
    if (!draft) return;

    setSavingKey(key);
    try {
      const secretsToWrite: Record<string, string> = {};
      for (const [f, val] of Object.entries(draft.secrets)) {
        if (val.trim() !== '') {
          secretsToWrite[f] = val.trim();
        }
      }
      const updated = await owlApi.updateChannel(key, {
        enabled: draft.enabled,
        policy: {
          ...draft.policy,
          allow_from: parseAllowList(draft.allowFromText),
        },
        display: draft.display,
        options: draft.options,
        secrets: Object.keys(secretsToWrite).length > 0 ? secretsToWrite : undefined,
        clear_secrets: draft.clearSecrets.length > 0 ? draft.clearSecrets : undefined,
      });
      setChannels((prev) => prev.map((c) => (c.descriptor.key === key ? updated : c)));
      setDrafts((prev) => ({ ...prev, [key]: buildDraftFromView(updated) }));
      setDirtyMap((prev) => ({ ...prev, [key]: false }));

      if (updated.enabled && updated.status.state === 'error' && updated.status.last_error) {
        pushToast({
          level: 'warn',
          title: t('settings.channels.savedWithError'),
          description: updated.status.last_error,
        });
      } else {
        pushToast({
          level: 'success',
          title: t('settings.channels.savedToast', { name: ch.descriptor.name }),
        });
      }
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('settings.channels.saveFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setSavingKey(null);
    }
  };

  const handleTest = async (ch: ChannelView) => {
    const key = ch.descriptor.key;
    const draft = drafts[key];
    setTestingKey(key);
    try {
      const secretsToTest: Record<string, string> = {};
      if (draft) {
        for (const [f, val] of Object.entries(draft.secrets)) {
          if (val.trim() !== '') secretsToTest[f] = val.trim();
        }
      }
      const res = await owlApi.testChannel(key, {
        options: draft?.options,
        secrets: Object.keys(secretsToTest).length > 0 ? secretsToTest : undefined,
      });
      setTestResults((prev) => ({ ...prev, [key]: res }));
      if (res.ok) {
        pushToast({
          level: 'success',
          title: t('settings.channels.testPassed', { ms: res.latency_ms }),
          description:
            typeof res.details?.bot_name === 'string'
              ? `${res.details.bot_name}`
              : typeof res.details?.bot_username === 'string'
              ? `@${res.details.bot_username}`
              : undefined,
        });
      } else {
        pushToast({
          level: 'error',
          title: t('settings.channels.testFailed'),
          description: res.message,
        });
      }
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('settings.channels.testFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setTestingKey(null);
    }
  };

  const handleDeleteBinding = async (key: string, externalChatId: string) => {
    try {
      await owlApi.deleteChannelBinding(key, externalChatId);
      setBindingsByKey((prev) => ({
        ...prev,
        [key]: (prev[key] ?? []).filter((b) => b.external_chat_id !== externalChatId),
      }));
      void loadChannels(true);
      pushToast({
        level: 'success',
        title: t('settings.channels.bindingRemoved'),
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('settings.channels.actionFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleOpenBoundSession = (sessionId: string) => {
    setActiveAppView('workbench');
    void selectSession(sessionId);
  };

  const renderStatusPill = (state: ChannelHealthState) => {
    switch (state) {
      case 'connected':
        return (
          <span className="inline-flex items-center gap-1.5 rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-xs font-medium text-emerald-600 dark:text-emerald-400">
            <span className="h-1.5 w-1.5 rounded-full bg-emerald-500" />
            {t('settings.channels.stateConnected')}
          </span>
        );
      case 'connecting':
        return (
          <span className="inline-flex items-center gap-1.5 rounded-full border border-amber-500/30 bg-amber-500/10 px-2 py-0.5 text-xs font-medium text-amber-600 dark:text-amber-400">
            <span className="h-1.5 w-1.5 rounded-full bg-amber-500 animate-pulse" />
            {t('settings.channels.stateConnecting')}
          </span>
        );
      case 'reconnecting':
        return (
          <span className="inline-flex items-center gap-1.5 rounded-full border border-amber-500/30 bg-amber-500/10 px-2 py-0.5 text-xs font-medium text-amber-600 dark:text-amber-400">
            <span className="h-1.5 w-1.5 rounded-full bg-amber-500 animate-pulse" />
            {t('settings.channels.stateReconnecting')}
          </span>
        );
      case 'error':
        return (
          <span className="inline-flex items-center gap-1.5 rounded-full border border-rose-500/30 bg-rose-500/10 px-2 py-0.5 text-xs font-medium text-rose-600 dark:text-rose-400">
            <span className="h-1.5 w-1.5 rounded-full bg-rose-500" />
            {t('settings.channels.stateError')}
          </span>
        );
      default:
        return (
          <span className="inline-flex items-center gap-1.5 rounded-full border border-hairline bg-elevated px-2 py-0.5 text-xs font-medium text-ink-muted">
            <span className="h-1.5 w-1.5 rounded-full bg-zinc-400 dark:bg-zinc-500" />
            {t('settings.channels.stateStopped')}
          </span>
        );
    }
  };

  const renderSecretInput = (
    key: string,
    field: string,
    label: string,
    placeholder: string,
    ch: ChannelView,
    draft: ChannelDraft
  ) => {
    const visKey = `${key}:${field}`;
    const visible = Boolean(visibleSecrets[visKey]);
    const isCleared = draft.clearSecrets.includes(field);
    const isSaved = Boolean(ch.secrets_set?.[field]) && !isCleared;
    const val = draft.secrets[field] ?? '';

    return (
      <div key={field} className="space-y-1.5">
        <div className="flex items-center justify-between gap-2 min-h-[20px]">
          <label className="text-xs font-medium text-ink-secondary leading-5">{label}</label>
          <div className="flex items-center gap-2 shrink-0">
            {isSaved ? (
              <>
                <span className="inline-flex items-center gap-1 text-[11px] text-emerald-600 dark:text-emerald-400">
                  <KeyRound className="h-3 w-3" />
                  {t('settings.channels.secretSaved')}
                </span>
                <button
                  type="button"
                  onClick={() =>
                    updateDraft(key, (d) => ({
                      ...d,
                      secrets: { ...d.secrets, [field]: '' },
                      clearSecrets: Array.from(new Set([...d.clearSecrets, field])),
                    }))
                  }
                  className="text-[11px] text-ink-muted hover:text-rose-500 transition-colors"
                >
                  {t('settings.channels.clearSecret')}
                </button>
              </>
            ) : (
              <span className="text-[11px] text-ink-muted">
                {t('settings.channels.secretNotSet')}
              </span>
            )}
          </div>
        </div>
        <div className="relative flex items-center">
          <Input
            type={visible ? 'text' : 'password'}
            value={val}
            placeholder={
              isSaved ? t('settings.channels.secretKeepPlaceholder') : placeholder
            }
            onChange={(e) => {
              const nextVal = e.target.value;
              updateDraft(key, (d) => ({
                ...d,
                secrets: { ...d.secrets, [field]: nextVal },
                clearSecrets: d.clearSecrets.filter((c) => c !== field),
              }));
            }}
            className="pr-9 font-mono text-xs"
          />
          <button
            type="button"
            onClick={() =>
              setVisibleSecrets((prev) => ({ ...prev, [visKey]: !prev[visKey] }))
            }
            className="absolute right-2.5 text-ink-muted hover:text-ink transition-colors"
            aria-label="Toggle visibility"
          >
            {visible ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
          </button>
        </div>
      </div>
    );
  };

  const renderPlatformFields = (ch: ChannelView, draft: ChannelDraft) => {
    const key = ch.descriptor.key;

    if (key === 'feishu') {
      const domainVal = strOpt(draft.options, 'domain', 'feishu');
      const isCustomDomain =
        domainVal !== 'feishu' && domainVal !== 'lark' && domainVal !== '';
      const selectDomain = isCustomDomain ? 'custom' : domainVal || 'feishu';

      return (
        <div className="space-y-4">
          <div className="flex items-start gap-2 rounded-lg border border-hairline bg-elevated/60 px-3 py-2.5 text-xs text-ink-muted">
            <Info className="h-3.5 w-3.5 shrink-0 mt-0.5 text-sky-500" />
            <span>{t('settings.channels.feishuHint')}</span>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4 items-start">
            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2 min-h-[20px]">
                <label className="text-xs font-medium text-ink-secondary leading-5">
                  {t('settings.channels.feishuAppId')}
                </label>
              </div>
              <Input
                value={strOpt(draft.options, 'app_id')}
                placeholder="cli_a1b2c3d4e5f6..."
                onChange={(e) =>
                  updateDraft(key, (d) => ({
                    ...d,
                    options: { ...d.options, app_id: e.target.value },
                  }))
                }
                className="font-mono text-xs"
              />
            </div>

            {renderSecretInput(
              key,
              'app_secret',
              t('settings.channels.feishuAppSecret'),
              'App Secret...',
              ch,
              draft
            )}

            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2 min-h-[20px]">
                <label className="text-xs font-medium text-ink-secondary leading-5">
                  {t('settings.channels.feishuDomain')}
                </label>
              </div>
              <SimpleSelect
                value={selectDomain}
                onValueChange={(v) =>
                  updateDraft(key, (d) => ({
                    ...d,
                    options: {
                      ...d.options,
                      domain: v === 'custom' ? 'https://open.feishu.cn' : v,
                    },
                  }))
                }
                options={[
                  { value: 'feishu', label: t('settings.channels.feishuDomainCN') },
                  { value: 'lark', label: t('settings.channels.feishuDomainGlobal') },
                  { value: 'custom', label: t('settings.channels.feishuDomainCustom') },
                ]}
              />
            </div>

            {selectDomain === 'custom' && (
              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2 min-h-[20px]">
                  <label className="text-xs font-medium text-ink-secondary leading-5">
                    {t('settings.channels.customApiBase')}
                  </label>
                </div>
                <Input
                  value={domainVal}
                  placeholder="https://open.your-company.internal"
                  onChange={(e) =>
                    updateDraft(key, (d) => ({
                      ...d,
                      options: { ...d.options, domain: e.target.value },
                    }))
                  }
                  className="font-mono text-xs"
                />
              </div>
            )}
          </div>

          <div className="flex items-center justify-between rounded-lg border border-hairline bg-panel px-3 py-2">
            <span className="text-xs font-medium text-ink-secondary">
              {t('settings.channels.feishuShareGroupSession')}
            </span>
            <Switch
              checked={boolOpt(draft.options, 'share_session_in_group', false)}
              onCheckedChange={(checked) =>
                updateDraft(key, (d) => ({
                  ...d,
                  options: { ...d.options, share_session_in_group: checked },
                }))
              }
            />
          </div>

          <div>
            <button
              type="button"
              onClick={() => setShowAdvancedFeishu((v) => !v)}
              className="inline-flex items-center gap-1 text-xs text-ink-muted hover:text-ink transition-colors"
            >
              {showAdvancedFeishu ? (
                <ChevronDown className="h-3.5 w-3.5" />
              ) : (
                <ChevronRight className="h-3.5 w-3.5" />
              )}
              <span>{t('settings.channels.feishuOptionalSecrets')}</span>
            </button>
            {showAdvancedFeishu && (
              <div className="mt-3 grid grid-cols-1 sm:grid-cols-2 gap-4 items-start">
                {renderSecretInput(
                  key,
                  'encrypt_key',
                  t('settings.channels.feishuEncryptKey'),
                  'Encrypt Key (optional)',
                  ch,
                  draft
                )}
                {renderSecretInput(
                  key,
                  'verification_token',
                  t('settings.channels.feishuVerifyToken'),
                  'Verification Token (optional)',
                  ch,
                  draft
                )}
              </div>
            )}
          </div>
        </div>
      );
    }

    if (key === 'telegram') {
      return (
        <div className="space-y-4">
          <div className="flex items-start gap-2 rounded-lg border border-hairline bg-elevated/60 px-3 py-2.5 text-xs text-ink-muted">
            <Info className="h-3.5 w-3.5 shrink-0 mt-0.5 text-sky-500" />
            <span>{t('settings.channels.telegramHint')}</span>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4 items-start">
            {renderSecretInput(
              key,
              'bot_token',
              t('settings.channels.telegramBotToken'),
              '123456789:AAH...',
              ch,
              draft
            )}

            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2 min-h-[20px]">
                <label className="text-xs font-medium text-ink-secondary leading-5">
                  {t('settings.channels.telegramProxy')}
                </label>
              </div>
              <Input
                value={strOpt(draft.options, 'http_proxy')}
                placeholder="http://127.0.0.1:7890 / socks5://127.0.0.1:1080"
                onChange={(e) =>
                  updateDraft(key, (d) => ({
                    ...d,
                    options: { ...d.options, http_proxy: e.target.value },
                  }))
                }
                className="font-mono text-xs"
              />
            </div>

            {renderSecretInput(
              key,
              'http_proxy_auth',
              t('settings.channels.telegramProxyAuth'),
              'username:password (optional)',
              ch,
              draft
            )}

            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2 min-h-[20px]">
                <label className="text-xs font-medium text-ink-secondary leading-5">
                  {t('settings.channels.telegramBaseUrl')}
                </label>
              </div>
              <Input
                value={strOpt(draft.options, 'base_url')}
                placeholder="https://api.telegram.org (optional)"
                onChange={(e) =>
                  updateDraft(key, (d) => ({
                    ...d,
                    options: { ...d.options, base_url: e.target.value },
                  }))
                }
                className="font-mono text-xs"
              />
            </div>
          </div>

          <div className="flex items-center justify-between rounded-lg border border-hairline bg-panel px-3 py-2">
            <div>
              <div className="text-xs font-medium text-ink-secondary">
                {t('settings.channels.telegramShowTyping')}
              </div>
              <div className="text-[11px] text-ink-muted">
                {t('settings.channels.telegramShowTypingDesc')}
              </div>
            </div>
            <Switch
              checked={boolOpt(draft.options, 'show_typing', true)}
              onCheckedChange={(checked) =>
                updateDraft(key, (d) => ({
                  ...d,
                  options: { ...d.options, show_typing: checked },
                }))
              }
            />
          </div>
        </div>
      );
    }

    if (key === 'qq') {
      return (
        <div className="space-y-4">
          <div className="flex items-start gap-2 rounded-lg border border-hairline bg-elevated/60 px-3 py-2.5 text-xs text-ink-muted">
            <Info className="h-3.5 w-3.5 shrink-0 mt-0.5 text-emerald-500" />
            <span>{t('settings.channels.qqHint')}</span>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4 items-start">
            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2 min-h-[20px]">
                <label className="text-xs font-medium text-ink-secondary leading-5">
                  {t('settings.channels.qqAppId')}
                </label>
              </div>
              <Input
                value={strOpt(draft.options, 'app_id')}
                placeholder="102030405..."
                onChange={(e) =>
                  updateDraft(key, (d) => ({
                    ...d,
                    options: { ...d.options, app_id: e.target.value },
                  }))
                }
                className="font-mono text-xs"
              />
            </div>

            {renderSecretInput(
              key,
              'client_secret',
              t('settings.channels.qqClientSecret'),
              'AppSecret / ClientSecret...',
              ch,
              draft
            )}

            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2 min-h-[20px]">
                <label className="text-xs font-medium text-ink-secondary leading-5">
                  {t('settings.channels.qqAckMessage')}
                </label>
              </div>
              <Input
                value={strOpt(draft.options, 'ack_message')}
                placeholder={t('settings.channels.qqAckPlaceholder')}
                onChange={(e) =>
                  updateDraft(key, (d) => ({
                    ...d,
                    options: { ...d.options, ack_message: e.target.value },
                  }))
                }
                className="text-xs"
              />
            </div>

            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2 min-h-[20px]">
                <label className="text-xs font-medium text-ink-secondary leading-5">
                  {t('settings.channels.customApiBase')}
                </label>
              </div>
              <Input
                value={strOpt(draft.options, 'api_base')}
                placeholder="https://api.sgroup.qq.com (optional)"
                onChange={(e) =>
                  updateDraft(key, (d) => ({
                    ...d,
                    options: { ...d.options, api_base: e.target.value },
                  }))
                }
                className="font-mono text-xs"
              />
            </div>
          </div>

          <div className="flex items-center justify-between rounded-lg border border-hairline bg-panel px-3 py-2">
            <div>
              <div className="text-xs font-medium text-ink-secondary">
                {t('settings.channels.qqMarkdownEnabled')}
              </div>
              <div className="text-[11px] text-ink-muted">
                {t('settings.channels.qqMarkdownDesc')}
              </div>
            </div>
            <Switch
              checked={boolOpt(draft.options, 'markdown_enabled', true)}
              onCheckedChange={(checked) =>
                updateDraft(key, (d) => ({
                  ...d,
                  options: { ...d.options, markdown_enabled: checked },
                }))
              }
            />
          </div>
        </div>
      );
    }

    // Generic dynamic fields for external `channels:register` plugins.
    const secretFields = ch.descriptor.secret_fields ?? [];
    const optionKeys = Object.keys(ch.descriptor.default_options ?? draft.options ?? {});

    return (
      <div className="space-y-4">
        {secretFields.length === 0 && optionKeys.length === 0 ? (
          <p className="text-xs text-ink-muted">{t('settings.channels.pluginNoExtraFields')}</p>
        ) : (
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4 items-start">
            {secretFields.map((sf) =>
              renderSecretInput(key, sf, sf, `${sf}...`, ch, draft)
            )}
            {optionKeys.map((ok) => {
              const curVal = draft.options[ok];
              if (typeof curVal === 'boolean') {
                return (
                  <div
                    key={ok}
                    className="flex items-center justify-between rounded-lg border border-hairline bg-panel px-3 py-2"
                  >
                    <span className="font-mono text-xs text-ink-secondary">{ok}</span>
                    <Switch
                      checked={curVal}
                      onCheckedChange={(checked) =>
                        updateDraft(key, (d) => ({
                          ...d,
                          options: { ...d.options, [ok]: checked },
                        }))
                      }
                    />
                  </div>
                );
              }
              return (
                <div key={ok} className="space-y-1.5">
                  <div className="flex items-center justify-between gap-2 min-h-[20px]">
                    <label className="font-mono text-xs font-medium text-ink-secondary leading-5">
                      {ok}
                    </label>
                  </div>
                  <Input
                    value={strOpt(draft.options, ok)}
                    onChange={(e) =>
                      updateDraft(key, (d) => ({
                        ...d,
                        options: { ...d.options, [ok]: e.target.value },
                      }))
                    }
                    className="font-mono text-xs"
                  />
                </div>
              );
            })}
          </div>
        )}
      </div>
    );
  };

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h3 className="text-lg font-semibold text-ink">{t('settings.channels.title')}</h3>
          <p className="text-sm text-ink-muted mt-1">{t('settings.channels.desc')}</p>
        </div>
        <Button
          variant="secondary"
          size="sm"
          onClick={() => void loadChannels(false)}
          disabled={loading}
        >
          <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
          <span>{t('common.refresh')}</span>
        </Button>
      </div>

      {/* Plugin extensibility top callout */}
      <div className="flex items-start gap-2.5 rounded-xl border border-hairline bg-elevated/50 px-3.5 py-2.5 text-xs text-ink-muted">
        <Puzzle className="h-4 w-4 shrink-0 mt-0.5 text-ink-secondary" />
        <span>{t('settings.channels.pluginExtHint')}</span>
      </div>

      {/* Loading or empty state */}
      {loading && channels.length === 0 ? (
        <div className="rounded-xl border border-hairline bg-panel p-8 text-center text-sm text-ink-muted">
          {t('common.loading')}
        </div>
      ) : (
        <div className="space-y-3">
          {channels.map((ch) => {
            const key = ch.descriptor.key;
            const expanded = expandedKey === key;
            const draft = drafts[key] ?? buildDraftFromView(ch);
            const dirty = Boolean(dirtyMap[key]);
            const isSaving = savingKey === key;
            const isToggling = togglingKey === key;
            const isTesting = testingKey === key;
            const testRes = testResults[key];
            const bindings = bindingsByKey[key] ?? [];
            const isRunning =
              ch.status.state === 'connected' ||
              ch.status.state === 'connecting' ||
              ch.status.state === 'reconnecting';

            return (
              <div
                key={key}
                className={`rounded-xl border transition-colors ${
                  expanded
                    ? 'border-ink/25 bg-panel shadow-sm'
                    : 'border-hairline bg-panel/80 hover:border-hairline-strong'
                }`}
              >
                {/* Card Summary Header */}
                <div className="p-4 flex flex-col gap-2.5">
                  <div className="flex items-center justify-between gap-3">
                    <button
                      type="button"
                      onClick={() => handleToggleExpand(ch)}
                      className="flex items-center gap-3 min-w-0 flex-1 text-left group"
                    >
                      <div
                        className={`flex h-9 w-9 shrink-0 items-center justify-center rounded-xl border border-hairline ${
                          isBrandAppIcon(key)
                            ? 'bg-white dark:bg-zinc-100 shadow-2xs'
                            : 'bg-elevated'
                        }`}
                      >
                        <ChannelBrandIcon
                          channelKey={key}
                          source={ch.descriptor.source}
                          className="h-5 w-5"
                        />
                      </div>
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-2 flex-wrap">
                          <span className="text-sm font-semibold text-ink group-hover:text-ink">
                            {ch.descriptor.name}
                          </span>
                          <Badge variant="outline" className="text-[10px] font-normal">
                            {ch.descriptor.source === 'plugin'
                              ? t('settings.channels.sourcePlugin')
                              : t('settings.channels.sourceBuiltin')}
                          </Badge>
                          {renderStatusPill(ch.status.state)}
                          {ch.status.bot_name && (
                            <span className="text-xs font-mono text-ink-muted truncate max-w-[180px]">
                              {ch.status.bot_name}
                            </span>
                          )}
                        </div>
                        <p className="text-xs text-ink-muted mt-0.5 line-clamp-1">
                          {ch.descriptor.description}
                        </p>
                      </div>
                    </button>

                    <div className="flex items-center gap-2.5 shrink-0">
                      {ch.binding_count > 0 && (
                        <span className="hidden sm:inline-flex items-center gap-1 rounded-md border border-hairline bg-elevated px-2 py-0.5 text-xs text-ink-secondary">
                          <Link2 className="h-3 w-3 text-ink-muted" />
                          {t('settings.channels.bindingsCount', { count: ch.binding_count })}
                        </span>
                      )}
                      <Switch
                        checked={ch.enabled}
                        disabled={isToggling}
                        onCheckedChange={(checked) => void handleQuickEnableToggle(ch, checked)}
                      />
                      <Button
                        variant="ghost"
                        size="sm"
                        onClick={() => handleToggleExpand(ch)}
                        className="h-8 px-2.5 text-xs"
                      >
                        <span>
                          {expanded
                            ? t('settings.channels.collapse')
                            : t('settings.channels.configure')}
                        </span>
                        {expanded ? (
                          <ChevronDown className="h-3.5 w-3.5" />
                        ) : (
                          <ChevronRight className="h-3.5 w-3.5" />
                        )}
                      </Button>
                    </div>
                  </div>

                  {/* Capability pills + Error banner */}
                  {ch.status.state === 'error' && ch.status.last_error && (
                    <div className="flex items-start gap-2 rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-xs text-rose-600 dark:text-rose-300">
                      <AlertTriangle className="h-3.5 w-3.5 shrink-0 mt-0.5" />
                      <span className="break-all">{ch.status.last_error}</span>
                    </div>
                  )}
                </div>

                {/* Expanded Configuration Drawer */}
                {expanded && (
                  <div className="border-t border-hairline px-4 py-5 space-y-6 bg-canvas/40 rounded-b-xl">
                    {/* Capability tags */}
                    {(ch.descriptor.capabilities?.length ?? 0) > 0 && (
                      <div className="flex items-center gap-1.5 flex-wrap">
                        <span className="text-[11px] font-medium text-ink-muted mr-1">
                          {t('settings.channels.capabilities')}:
                        </span>
                        {ch.descriptor.capabilities!.map((cap) => (
                          <span
                            key={cap}
                            className="rounded-md border border-hairline bg-panel px-2 py-0.5 font-mono text-[11px] text-ink-secondary"
                          >
                            {cap}
                          </span>
                        ))}
                      </div>
                    )}

                    {/* Section A: Credentials & Connection */}
                    <section className="space-y-3">
                      <div className="flex items-center gap-2 text-xs font-semibold uppercase tracking-wider text-ink-muted">
                        <KeyRound className="h-3.5 w-3.5" />
                        <span>{t('settings.channels.sectionCredentials')}</span>
                      </div>
                      {renderPlatformFields(ch, draft)}
                    </section>

                    {/* Section B: Access Control & Mention Policy */}
                    <section className="space-y-3 pt-4 border-t border-hairline">
                      <div className="flex items-center gap-2 text-xs font-semibold uppercase tracking-wider text-ink-muted">
                        <Shield className="h-3.5 w-3.5" />
                        <span>{t('settings.channels.sectionAccessControl')}</span>
                      </div>

                      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                        <div className="space-y-1.5">
                          <label className="text-xs font-medium text-ink-secondary">
                            {t('settings.channels.dmPolicy')}
                          </label>
                          <SimpleSelect
                            value={draft.policy.dm_policy || 'open'}
                            onValueChange={(v) =>
                              updateDraft(key, (d) => ({
                                ...d,
                                policy: { ...d.policy, dm_policy: v },
                              }))
                            }
                            options={[
                              { value: 'open', label: t('settings.channels.policyOpen') },
                              {
                                value: 'allowlist',
                                label: t('settings.channels.policyAllowlist'),
                              },
                            ]}
                          />
                        </div>

                        <div className="space-y-1.5">
                          <label className="text-xs font-medium text-ink-secondary">
                            {t('settings.channels.groupPolicy')}
                          </label>
                          <SimpleSelect
                            value={draft.policy.group_policy || 'open'}
                            onValueChange={(v) =>
                              updateDraft(key, (d) => ({
                                ...d,
                                policy: { ...d.policy, group_policy: v },
                              }))
                            }
                            options={[
                              { value: 'open', label: t('settings.channels.policyOpen') },
                              {
                                value: 'allowlist',
                                label: t('settings.channels.policyAllowlist'),
                              },
                            ]}
                          />
                        </div>
                      </div>

                      <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                        <div className="flex items-center justify-between rounded-lg border border-hairline bg-panel px-3 py-2">
                          <span className="text-xs text-ink-secondary">
                            {t('settings.channels.requireMention')}
                          </span>
                          <Switch
                            checked={Boolean(draft.policy.require_mention)}
                            onCheckedChange={(checked) =>
                              updateDraft(key, (d) => ({
                                ...d,
                                policy: { ...d.policy, require_mention: checked },
                              }))
                            }
                          />
                        </div>

                        <div className="flex items-center justify-between rounded-lg border border-hairline bg-panel px-3 py-2">
                          <span className="text-xs text-ink-secondary">
                            {t('settings.channels.dmDisabled')}
                          </span>
                          <Switch
                            checked={Boolean(draft.policy.dm_disabled)}
                            onCheckedChange={(checked) =>
                              updateDraft(key, (d) => ({
                                ...d,
                                policy: { ...d.policy, dm_disabled: checked },
                              }))
                            }
                          />
                        </div>

                        <div className="flex items-center justify-between rounded-lg border border-hairline bg-panel px-3 py-2">
                          <span className="text-xs text-ink-secondary">
                            {t('settings.channels.groupDisabled')}
                          </span>
                          <Switch
                            checked={Boolean(draft.policy.group_disabled)}
                            onCheckedChange={(checked) =>
                              updateDraft(key, (d) => ({
                                ...d,
                                policy: { ...d.policy, group_disabled: checked },
                              }))
                            }
                          />
                        </div>
                      </div>

                      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                        <div className="space-y-1.5">
                          <label className="text-xs font-medium text-ink-secondary">
                            {t('settings.channels.allowFrom')}
                          </label>
                          <Input
                            value={draft.allowFromText}
                            placeholder={t('settings.channels.allowFromPlaceholder')}
                            onChange={(e) =>
                              updateDraft(key, (d) => ({
                                ...d,
                                allowFromText: e.target.value,
                              }))
                            }
                            className="font-mono text-xs"
                          />
                          <p className="text-[11px] text-ink-muted">
                            {t('settings.channels.allowFromHint')}
                          </p>
                        </div>

                        <div className="space-y-1.5">
                          <label className="text-xs font-medium text-ink-secondary">
                            {t('settings.channels.denyMessage')}
                          </label>
                          <Input
                            value={draft.policy.deny_message ?? ''}
                            placeholder={t('settings.channels.denyMessagePlaceholder')}
                            onChange={(e) =>
                              updateDraft(key, (d) => ({
                                ...d,
                                policy: { ...d.policy, deny_message: e.target.value },
                              }))
                            }
                            className="text-xs"
                          />
                        </div>
                      </div>
                    </section>

                    {/* Section C: Display & Streaming */}
                    <section className="space-y-3 pt-4 border-t border-hairline">
                      <div className="flex items-center gap-2 text-xs font-semibold uppercase tracking-wider text-ink-muted">
                        <SlidersHorizontal className="h-3.5 w-3.5" />
                        <span>{t('settings.channels.sectionDisplay')}</span>
                      </div>

                      <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                        <div className="flex items-center justify-between rounded-lg border border-hairline bg-panel px-3 py-2">
                          <span className="text-xs text-ink-secondary">
                            {t('settings.channels.streamingEnabled')}
                          </span>
                          <Switch
                            checked={draft.display.streaming_enabled ?? true}
                            onCheckedChange={(checked) =>
                              updateDraft(key, (d) => ({
                                ...d,
                                display: { ...d.display, streaming_enabled: checked },
                              }))
                            }
                          />
                        </div>

                        <div className="flex items-center justify-between rounded-lg border border-hairline bg-panel px-3 py-2">
                          <span className="text-xs text-ink-secondary">
                            {t('settings.channels.showToolCalls')}
                          </span>
                          <Switch
                            checked={Boolean(draft.display.show_tool_calls)}
                            onCheckedChange={(checked) =>
                              updateDraft(key, (d) => ({
                                ...d,
                                display: { ...d.display, show_tool_calls: checked },
                              }))
                            }
                          />
                        </div>

                        <div className="flex items-center justify-between rounded-lg border border-hairline bg-panel px-3 py-2">
                          <span className="text-xs text-ink-secondary">
                            {t('settings.channels.showToolResults')}
                          </span>
                          <Switch
                            checked={Boolean(draft.display.show_tool_results)}
                            onCheckedChange={(checked) =>
                              updateDraft(key, (d) => ({
                                ...d,
                                display: { ...d.display, show_tool_results: checked },
                              }))
                            }
                          />
                        </div>

                        <div className="flex items-center justify-between rounded-lg border border-hairline bg-panel px-3 py-2">
                          <span className="text-xs text-ink-secondary">
                            {t('settings.channels.showThinking')}
                          </span>
                          <Switch
                            checked={Boolean(draft.display.show_thinking)}
                            onCheckedChange={(checked) =>
                              updateDraft(key, (d) => ({
                                ...d,
                                display: { ...d.display, show_thinking: checked },
                              }))
                            }
                          />
                        </div>
                      </div>

                      <div className="space-y-1.5 max-w-sm">
                        <label className="text-xs font-medium text-ink-secondary">
                          {t('settings.channels.botPrefix')}
                        </label>
                        <Input
                          value={draft.display.bot_prefix ?? ''}
                          placeholder={t('settings.channels.botPrefixPlaceholder')}
                          onChange={(e) =>
                            updateDraft(key, (d) => ({
                              ...d,
                              display: { ...d.display, bot_prefix: e.target.value },
                            }))
                          }
                          className="text-xs"
                        />
                      </div>
                    </section>

                    {/* Live Test Connection Result */}
                    {testRes && (
                      <div
                        className={`flex items-start gap-2 rounded-lg border px-3 py-2.5 text-xs ${
                          testRes.ok
                            ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
                            : 'border-rose-500/30 bg-rose-500/10 text-rose-700 dark:text-rose-300'
                        }`}
                      >
                        {testRes.ok ? (
                          <CheckCircle2 className="h-4 w-4 shrink-0 mt-0.5" />
                        ) : (
                          <XCircle className="h-4 w-4 shrink-0 mt-0.5" />
                        )}
                        <div className="space-y-0.5 min-w-0">
                          <div className="font-medium">
                            {testRes.ok
                              ? t('settings.channels.testPassed', { ms: testRes.latency_ms })
                              : t('settings.channels.testFailed')}
                          </div>
                          {!testRes.ok && testRes.message && (
                            <div className="break-all opacity-90">{testRes.message}</div>
                          )}
                          {testRes.ok && testRes.details && (
                            <div className="font-mono text-[11px] opacity-85 break-all">
                              {Object.entries(testRes.details)
                                .map(([dk, dv]) => `${dk}=${String(dv)}`)
                                .join(' · ')}
                            </div>
                          )}
                        </div>
                      </div>
                    )}

                    {/* Action Bar */}
                    <div className="flex flex-wrap items-center justify-between gap-3 pt-2 border-t border-hairline">
                      <div className="flex items-center gap-2">
                        <Button
                          variant="secondary"
                          size="sm"
                          onClick={() => void handleTest(ch)}
                          disabled={isTesting}
                        >
                          <PlugZap className="h-3.5 w-3.5" />
                          <span>
                            {isTesting
                              ? t('settings.channels.testing')
                              : t('settings.channels.testConnection')}
                          </span>
                        </Button>

                        {ch.enabled && (
                          <Button
                            variant="secondary"
                            size="sm"
                            onClick={() => void handleStartStop(ch)}
                            disabled={isToggling}
                          >
                            {isRunning ? (
                              <>
                                <Square className="h-3.5 w-3.5" />
                                <span>{t('settings.channels.stopChannel')}</span>
                              </>
                            ) : (
                              <>
                                <Play className="h-3.5 w-3.5" />
                                <span>{t('settings.channels.startChannel')}</span>
                              </>
                            )}
                          </Button>
                        )}
                      </div>

                      <div className="flex items-center gap-2">
                        <div className="flex items-center gap-2 mr-2">
                          <span className="text-xs text-ink-secondary">
                            {t('settings.channels.enableChannel')}
                          </span>
                          <Switch
                            checked={draft.enabled}
                            onCheckedChange={(checked) =>
                              updateDraft(key, (d) => ({ ...d, enabled: checked }))
                            }
                          />
                        </div>
                        <Button
                          variant="default"
                          size="sm"
                          onClick={() => void handleSave(ch)}
                          disabled={isSaving || !dirty}
                        >
                          <Save className="h-3.5 w-3.5" />
                          <span>
                            {isSaving ? t('common.saving') : t('settings.channels.saveChanges')}
                          </span>
                        </Button>
                      </div>
                    </div>

                    {/* Section D: Active Chat Bindings */}
                    <section className="space-y-2.5 pt-4 border-t border-hairline">
                      <div className="flex items-center justify-between">
                        <div className="flex items-center gap-2 text-xs font-semibold uppercase tracking-wider text-ink-muted">
                          <Link2 className="h-3.5 w-3.5" />
                          <span>
                            {t('settings.channels.bindingsTitle')} ({bindings.length})
                          </span>
                        </div>
                        <button
                          type="button"
                          onClick={() => void loadBindings(key)}
                          className="text-xs text-ink-muted hover:text-ink transition-colors"
                        >
                          {loadingBindingsKey === key ? t('common.loading') : t('common.refresh')}
                        </button>
                      </div>

                      {bindings.length === 0 ? (
                        <p className="text-xs text-ink-muted py-1">
                          {t('settings.channels.bindingsEmpty')}
                        </p>
                      ) : (
                        <div className="divide-y divide-hairline rounded-lg border border-hairline bg-panel overflow-hidden">
                          {bindings.map((b) => (
                            <div
                              key={b.external_chat_id}
                              className="flex items-center justify-between gap-3 px-3 py-2 text-xs"
                            >
                              <div className="min-w-0 flex-1">
                                <div className="flex items-center gap-2">
                                  <span className="font-medium text-ink truncate">
                                    {b.session_title || b.session_id}
                                  </span>
                                  {b.session_mode && (
                                    <Badge variant="outline" className="text-[10px]">
                                      {b.session_mode}
                                    </Badge>
                                  )}
                                </div>
                                <div className="font-mono text-[11px] text-ink-muted truncate mt-0.5">
                                  chat: {b.external_chat_id}
                                  {b.owner_channel_user_id
                                    ? ` · owner: ${b.owner_channel_user_id}`
                                    : ''}
                                  {b.updated_at ? ` · ${formatRelativeTime(b.updated_at)}` : ''}
                                </div>
                              </div>
                              <div className="flex items-center gap-1.5 shrink-0">
                                <Button
                                  variant="ghost"
                                  size="sm"
                                  onClick={() => handleOpenBoundSession(b.session_id)}
                                  className="h-7 px-2 text-xs"
                                >
                                  <ExternalLink className="h-3 w-3" />
                                  <span>{t('settings.channels.openSession')}</span>
                                </Button>
                                <Button
                                  variant="ghost"
                                  size="sm"
                                  onClick={() =>
                                    void handleDeleteBinding(key, b.external_chat_id)
                                  }
                                  className="h-7 px-2 text-xs text-ink-muted hover:text-rose-500"
                                  title={t('settings.channels.unbind')}
                                >
                                  <Trash2 className="h-3.5 w-3.5" />
                                </Button>
                              </div>
                            </div>
                          ))}
                        </div>
                      )}
                    </section>
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}

    </div>
  );
};
