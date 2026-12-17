import React, { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Save, Lock, RotateCcw } from 'lucide-react';
import { useOwlStore } from '../../store/useOwlStore';
import type { RuntimeConfig, UIFontScale, UILanguage } from '../../types/owl';
import { isPathLocked } from '../../utils/format';
import { Button } from '../../components/ui/button';
import { Input } from '../../components/ui/input';
import { Badge } from '../../components/ui/badge';
import { Switch } from '../../components/ui/switch';
import { SimpleSelect } from '../../components/ui/select';

const DEFAULT_RUNTIME: RuntimeConfig = {
  llm_timeout_sec: 120,
  llm_first_byte_timeout_sec: 30,
  max_retries: 3,
  retry_backoff_ms: 1000,
  max_tool_turns: 25,
  default_max_context_tokens: 128000,
  context_compact_ratio: 0.75,
  shell_sync_wait_sec: 10,
  shell_max_timeout_sec: 1800,
  max_subagent_depth: 2,
  max_concurrent_subagents: 4,
  memory_enabled: true,
  global_memory_enabled: true,
  workspace_memory_enabled: true,
  memory_mode: 'gated_auto',
  memory_core_token_budget: 2000,
  memory_daily_retain_days: 30,
  memory_require_approval: true,
  custom_system_prompt: '',
  ui_language: 'zh-CN',
  ui_font_scale: 'standard',
  log_level: 'info',
  debug_dump_llm_io: false,
};

export const RuntimeSettingsTab: React.FC = () => {
  const { t } = useTranslation();
  const config = useOwlStore((s) => s.config);
  const language = useOwlStore((s) => s.language);
  const fontScale = useOwlStore((s) => s.fontScale);
  const setLanguage = useOwlStore((s) => s.setLanguage);
  const setFontScale = useOwlStore((s) => s.setFontScale);
  const patchConfigLive = useOwlStore((s) => s.patchConfigLive);

  const [form, setForm] = useState<RuntimeConfig>({
    ...DEFAULT_RUNTIME,
    ...(config?.runtime ?? {}),
  });
  const [dirty, setDirty] = useState(false);
  const [saving, setSaving] = useState(false);

  const lockedPaths = config?.locked_paths ?? [];

  useEffect(() => {
    if (config?.runtime) {
      setForm({ ...DEFAULT_RUNTIME, ...config.runtime });
      setDirty(false);
    }
  }, [config]);

  const fieldLocked = (field: keyof RuntimeConfig) =>
    isPathLocked(lockedPaths, `runtime.${field}`);

  const updateField = <K extends keyof RuntimeConfig>(key: K, val: RuntimeConfig[K]) => {
    setForm((prev) => ({ ...prev, [key]: val }));
    setDirty(true);
  };

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    try {
      const runtimePatch: Record<string, unknown> = {};
      (Object.keys(form) as Array<keyof RuntimeConfig>).forEach((k) => {
        if (!fieldLocked(k)) {
          runtimePatch[k] = form[k];
        }
      });
      const ok = await patchConfigLive(
        { runtime: runtimePatch },
        t('settings.runtime.runtimeSaved')
      );
      if (ok) setDirty(false);
    } finally {
      setSaving(false);
    }
  };

  const renderNumberField = (
    key: keyof RuntimeConfig,
    label: string,
    hint?: string,
    opts?: { min?: number; max?: number; step?: number }
  ) => {
    const locked = fieldLocked(key);
    return (
      <div className="space-y-1.5">
        <div className="flex items-center justify-between gap-1">
          <label className="text-xs font-medium text-ink">{label}</label>
          {locked && (
            <Badge variant="warning">
              <Lock className="h-2.5 w-2.5" />
              {t('common.locked')}
            </Badge>
          )}
        </div>
        <Input
          type="number"
          disabled={locked}
          min={opts?.min}
          max={opts?.max}
          step={opts?.step ?? 1}
          value={Number(form[key] ?? 0)}
          onChange={(e) => {
            const num =
              opts?.step && opts.step < 1
                ? parseFloat(e.target.value)
                : parseInt(e.target.value, 10);
            updateField(key, (Number.isNaN(num) ? 0 : num) as RuntimeConfig[typeof key]);
          }}
          className="font-mono"
        />
        {hint && <p className="text-xs text-ink-muted">{hint}</p>}
      </div>
    );
  };

  return (
    <form onSubmit={handleSave} className="space-y-6">
      {/* Appearance & Live Display Scale (instant apply, zero restart) */}
      <section className="rounded-xl border border-hairline bg-elevated p-5 space-y-4">
        <div>
          <h3 className="text-base font-semibold text-ink">
            {t('settings.runtime.appearanceTitle')}
          </h3>
          <p className="text-xs text-ink-muted mt-0.5">
            {t('settings.runtime.appearanceDesc')}
          </p>
        </div>

        <div className="grid gap-5 sm:grid-cols-2">
          <div className="space-y-2">
            <label className="block text-xs font-medium text-ink">
              {t('settings.runtime.language')}
            </label>
            <div className="inline-flex rounded-lg border border-hairline bg-canvas p-1">
              {(
                [
                  { id: 'zh-CN' as UILanguage, label: '简体中文' },
                  { id: 'en-US' as UILanguage, label: 'English' },
                ] as const
              ).map((item) => (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => setLanguage(item.id, true)}
                  className={`rounded-md px-3.5 py-1.5 text-sm font-medium transition-colors ${
                    language === item.id
                      ? 'bg-elevated text-ink shadow-sm'
                      : 'text-ink-secondary hover:text-ink'
                  }`}
                >
                  {item.label}
                </button>
              ))}
            </div>
          </div>

          <div className="space-y-2">
            <label className="block text-xs font-medium text-ink">
              {t('settings.runtime.fontScale')}
            </label>
            <div className="inline-flex rounded-lg border border-hairline bg-canvas p-1">
              {(
                [
                  { id: 'standard' as UIFontScale, label: t('settings.runtime.fontScaleStandard') },
                  { id: 'large' as UIFontScale, label: t('settings.runtime.fontScaleLarge') },
                  { id: 'xlarge' as UIFontScale, label: t('settings.runtime.fontScaleXLarge') },
                ] as const
              ).map((item) => (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => setFontScale(item.id, true)}
                  className={`rounded-md px-3.5 py-1.5 text-sm font-medium transition-colors ${
                    fontScale === item.id
                      ? 'bg-elevated text-ink shadow-sm'
                      : 'text-ink-secondary hover:text-ink'
                  }`}
                >
                  {item.label}
                </button>
              ))}
            </div>
          </div>
        </div>
      </section>

      {/* Top sticky save bar for runtime controls */}
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-hairline bg-panel/60 px-4 py-3">
        <span className="text-xs text-ink-secondary">{t('settings.runtime.contextDesc')}</span>
        <div className="flex items-center gap-2">
          <Button
            type="button"
            variant="secondary"
            size="sm"
            disabled={!dirty}
            onClick={() => {
              if (config?.runtime) {
                setForm({ ...DEFAULT_RUNTIME, ...config.runtime });
                setDirty(false);
              }
            }}
          >
            <RotateCcw className="h-3.5 w-3.5" />
            {t('common.reset')}
          </Button>
          <Button type="submit" size="sm" disabled={saving || !dirty}>
            <Save className="h-3.5 w-3.5" />
            {saving
              ? t('common.saving')
              : dirty
              ? t('settings.runtime.saveRuntime')
              : t('common.saved')}
          </Button>
        </div>
      </div>

      {/* Group 1: Context Window & LLM Fault Tolerance */}
      <section className="rounded-xl border border-hairline bg-elevated p-5 space-y-4">
        <h3 className="text-sm font-semibold text-ink">{t('settings.runtime.contextTitle')}</h3>
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          {renderNumberField(
            'default_max_context_tokens',
            t('settings.runtime.defaultMaxContext'),
            t('settings.runtime.defaultMaxContextHint'),
            { min: 1000, max: 10000000, step: 1 }
          )}
          {renderNumberField(
            'context_compact_ratio',
            t('settings.runtime.contextCompactRatio'),
            undefined,
            { min: 0.3, max: 0.95, step: 0.05 }
          )}
          {renderNumberField(
            'llm_timeout_sec',
            t('settings.runtime.llmTimeout'),
            undefined,
            { min: 5, max: 3600 }
          )}
          {renderNumberField(
            'llm_first_byte_timeout_sec',
            t('settings.runtime.firstByteTimeout'),
            undefined,
            { min: 3, max: 600 }
          )}
          {renderNumberField(
            'max_retries',
            t('settings.runtime.maxRetries'),
            undefined,
            { min: 0, max: 10 }
          )}
          {renderNumberField(
            'retry_backoff_ms',
            t('settings.runtime.retryBackoff'),
            undefined,
            { min: 100, max: 30000, step: 100 }
          )}
          {renderNumberField(
            'max_tool_turns',
            t('settings.runtime.maxToolTurns'),
            undefined,
            { min: 1, max: 100 }
          )}
        </div>
      </section>

      {/* Group 2: Shell & Subagents */}
      <section className="rounded-xl border border-hairline bg-elevated p-5 space-y-4">
        <h3 className="text-sm font-semibold text-ink">{t('settings.runtime.shellTitle')}</h3>
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
          {renderNumberField(
            'shell_sync_wait_sec',
            t('settings.runtime.shellSyncWait'),
            t('settings.runtime.shellSyncWaitHint'),
            {
              min: 3,
              max: 600,
            }
          )}
          {renderNumberField(
            'shell_max_timeout_sec',
            t('settings.runtime.shellMaxTimeout'),
            undefined,
            { min: 10, max: 86400 }
          )}
          {renderNumberField(
            'max_subagent_depth',
            t('settings.runtime.maxSubagentDepth'),
            undefined,
            { min: 1, max: 6 }
          )}
          {renderNumberField(
            'max_concurrent_subagents',
            t('settings.runtime.maxConcurrentSubagents'),
            undefined,
            { min: 1, max: 16 }
          )}
        </div>
      </section>

      {/* Group 3: Memory Guardrails & Custom Global Prompt */}
      <section className="rounded-xl border border-hairline bg-elevated p-5 space-y-4">
        <h3 className="text-sm font-semibold text-ink">
          {t('settings.runtime.memoryPolicyTitle')}
        </h3>
        <div className="grid gap-4 sm:grid-cols-3">
          {renderNumberField(
            'memory_core_token_budget',
            t('settings.runtime.memoryCoreBudget'),
            undefined,
            { min: 200, max: 16000, step: 100 }
          )}
          {renderNumberField(
            'memory_daily_retain_days',
            t('settings.runtime.memoryDailyRetain'),
            undefined,
            { min: 1, max: 365 }
          )}
          <div className="space-y-2">
            <label className="text-xs font-medium text-ink">
              {t('memory.tabInbox')}
            </label>
            <div className="flex items-center justify-between rounded-lg border border-hairline bg-canvas px-3 py-2">
              <span className="text-xs text-ink-secondary">
                {t('settings.runtime.memoryRequireApproval')}
              </span>
              <Switch
                disabled={fieldLocked('memory_require_approval')}
                checked={form.memory_require_approval}
                onCheckedChange={(checked) => updateField('memory_require_approval', checked)}
              />
            </div>
          </div>
        </div>

        <div className="space-y-1.5">
          <label className="block text-xs font-medium text-ink">
            {t('settings.runtime.customPromptTitle')}
          </label>
          <textarea
            rows={4}
            disabled={fieldLocked('custom_system_prompt')}
            value={form.custom_system_prompt ?? ''}
            onChange={(e) => updateField('custom_system_prompt', e.target.value)}
            placeholder={t('settings.runtime.customPromptPlaceholder')}
            className="owl-input font-mono text-xs"
          />
        </div>
      </section>

      {/* Group 4: Diagnostics & Logging */}
      <section className="rounded-xl border border-hairline bg-elevated p-5 space-y-4">
        <h3 className="text-sm font-semibold text-ink">
          {t('settings.runtime.diagnosticsTitle')}
        </h3>
        <div className="grid gap-4 sm:grid-cols-2">
          <div className="space-y-1.5">
            <label className="block text-xs font-medium text-ink">
              {t('settings.runtime.logLevel')}
            </label>
            <SimpleSelect
              disabled={fieldLocked('log_level')}
              value={form.log_level}
              onValueChange={(v) => updateField('log_level', v)}
              className="font-mono"
              options={[
                { value: 'debug', label: 'debug' },
                { value: 'info', label: 'info' },
                { value: 'warn', label: 'warn' },
                { value: 'error', label: 'error' },
              ]}
            />
          </div>
          <div className="space-y-1.5">
            <label className="block text-xs font-medium text-ink">Debug</label>
            <div className="flex items-center justify-between rounded-lg border border-hairline bg-canvas px-3 py-2">
              <span className="text-xs text-ink-secondary">
                {t('settings.runtime.debugDumpLLM')}
              </span>
              <Switch
                disabled={fieldLocked('debug_dump_llm_io')}
                checked={form.debug_dump_llm_io}
                onCheckedChange={(checked) => updateField('debug_dump_llm_io', checked)}
              />
            </div>
          </div>
        </div>
      </section>
    </form>
  );
};
