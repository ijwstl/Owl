import React, { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Save,
  Lock,
  RotateCcw,
  Palette,
  Check,
  Puzzle,
  Code2,
  Download,
  ChevronDown,
  ChevronRight,
} from 'lucide-react';
import { saveTextFile } from '../../api/client';
import { useOwlStore } from '../../store/useOwlStore';
import type { RuntimeConfig, UIFontScale, UILanguage } from '../../types/owl';
import { isPathLocked } from '../../utils/format';
import {
  BUILTIN_THEMES,
  QUICK_PALETTE_FIELDS,
  buildExportedThemePluginManifest,
  getActivePaletteHex,
  resolveTheme,
  upsertTokenInCustomCSS,
} from '../../utils/themeEngine';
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
  max_tool_turns: 100,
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
  ui_show_recent_messages: false,
  log_level: 'info',
  debug_dump_llm_io: false,
};

export const RuntimeSettingsTab: React.FC = () => {
  const { t } = useTranslation();
  const config = useOwlStore((s) => s.config);
  const language = useOwlStore((s) => s.language);
  const fontScale = useOwlStore((s) => s.fontScale);
  const showRecentMessages = useOwlStore((s) => s.showRecentMessages);
  const theme = useOwlStore((s) => s.theme);
  const activeThemeId = useOwlStore((s) => s.activeThemeId);
  const pluginThemes = useOwlStore((s) => s.pluginThemes);
  const customThemeCSS = useOwlStore((s) => s.customThemeCSS);
  const setLanguage = useOwlStore((s) => s.setLanguage);
  const setFontScale = useOwlStore((s) => s.setFontScale);
  const setShowRecentMessages = useOwlStore((s) => s.setShowRecentMessages);
  const selectTheme = useOwlStore((s) => s.selectTheme);
  const setCustomThemeCSS = useOwlStore((s) => s.setCustomThemeCSS);
  const setActiveAppView = useOwlStore((s) => s.setActiveAppView);
  const pushToast = useOwlStore((s) => s.pushToast);
  const patchConfigLive = useOwlStore((s) => s.patchConfigLive);

  const [form, setForm] = useState<RuntimeConfig>({
    ...DEFAULT_RUNTIME,
    ...(config?.runtime ?? {}),
  });
  const [dirty, setDirty] = useState(false);
  const [saving, setSaving] = useState(false);
  const [cssStudioOpen, setCssStudioOpen] = useState(() => Boolean(customThemeCSS.trim()));

  const resolvedTheme = useMemo(
    () => resolveTheme(activeThemeId, theme, pluginThemes),
    [activeThemeId, theme, pluginThemes]
  );
  const paletteHex = useMemo(
    () => getActivePaletteHex(resolvedTheme, customThemeCSS),
    [resolvedTheme, customThemeCSS]
  );
  const savedCustomCSS = config?.runtime?.custom_theme_css ?? '';
  const cssDirty = customThemeCSS !== savedCustomCSS;

  const handleExportThemeManifest = async () => {
    const manifestJson = buildExportedThemePluginManifest({
      name: resolvedTheme.pluginTheme?.name
        ? `${resolvedTheme.pluginTheme.name} Custom`
        : resolvedTheme.effectiveBase === 'light'
        ? 'Owl Custom Light'
        : 'Owl Custom Dark',
      base: resolvedTheme.effectiveBase,
      paletteHex,
      hasCustomCSS: Boolean(customThemeCSS.trim()),
    });
    try {
      const res = await saveTextFile('plugin.json', manifestJson, {
        title: t('settings.runtime.exportThemePlugin'),
        mimeType: 'application/json;charset=utf-8',
      });
      if (res.saved) {
        pushToast({
          level: 'success',
          title: t('settings.runtime.exportThemeSuccess'),
          description: res.path,
        });
      }
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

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
        if (k === 'ui_theme_id' || k === 'custom_theme_css' || k === 'ui_show_recent_messages') return;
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

        <div className="pt-3 border-t border-hairline flex items-center justify-between gap-4">
          <div className="min-w-0">
            <div className="text-xs font-medium text-ink">
              {t('settings.runtime.showRecentMessages')}
            </div>
            <p className="text-[11px] text-ink-muted mt-0.5">
              {t('settings.runtime.showRecentMessagesDesc')}
            </p>
          </div>
          <Switch
            checked={showRecentMessages}
            onCheckedChange={(checked) => setShowRecentMessages(checked, true)}
          />
        </div>

        {/* VS Code-style Theme Picker & Plugin Themes */}
        <div className="pt-4 border-t border-hairline space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <div className="flex items-center gap-1.5 text-xs font-semibold text-ink">
                <Palette className="h-3.5 w-3.5 text-ink-secondary" />
                <span>{t('settings.runtime.themeGalleryTitle')}</span>
              </div>
              <p className="text-[11px] text-ink-muted mt-0.5">
                {t('settings.runtime.themeGalleryDesc')}
              </p>
            </div>
            <Button
              type="button"
              variant="secondary"
              size="sm"
              onClick={() => setActiveAppView('plugins')}
              className="h-7 px-2.5 text-xs"
            >
              <Puzzle className="h-3.5 w-3.5" />
              <span>{t('settings.runtime.getThemePlugins')}</span>
            </Button>
          </div>

          <div className="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-3">
            {BUILTIN_THEMES.map((bt) => {
              const selected = resolvedTheme.effectiveThemeId === bt.full_id;
              const title =
                bt.base === 'dark'
                  ? t('settings.runtime.builtinDarkName')
                  : t('settings.runtime.builtinLightName');
              const desc =
                bt.base === 'dark'
                  ? t('settings.runtime.builtinDarkDesc')
                  : t('settings.runtime.builtinLightDesc');
              return (
                <button
                  key={bt.full_id}
                  type="button"
                  onClick={() => selectTheme(bt.full_id, true)}
                  className={`group flex flex-col items-start gap-2 rounded-xl border p-3 text-left transition-all ${
                    selected
                      ? 'border-ink bg-panel shadow-sm'
                      : 'border-hairline bg-canvas/70 hover:border-hairline-strong hover:bg-hover/60'
                  }`}
                >
                  <div className="flex w-full items-center justify-between gap-2">
                    <div className="flex items-center gap-1.5">
                      {bt.preview.map((swatch, idx) => (
                        <span
                          key={idx}
                          className="h-3.5 w-3.5 rounded-full border border-black/20 dark:border-white/20 shrink-0"
                          style={{ backgroundColor: swatch }}
                        />
                      ))}
                    </div>
                    {selected && (
                      <span className="flex h-4 w-4 items-center justify-center rounded-full bg-accent text-accent-fg">
                        <Check className="h-2.5 w-2.5" />
                      </span>
                    )}
                  </div>
                  <div className="w-full min-w-0">
                    <div className="flex items-center gap-1.5">
                      <span className="text-xs font-semibold text-ink truncate">{title}</span>
                      <Badge variant="outline" className="text-[10px] px-1.5 py-0">
                        {bt.base === 'dark' ? t('common.dark') : t('common.light')}
                      </Badge>
                    </div>
                    <p className="mt-0.5 text-[11px] text-ink-muted line-clamp-1">{desc}</p>
                  </div>
                </button>
              );
            })}

            {pluginThemes.map((pt) => {
              const selected = resolvedTheme.effectiveThemeId === pt.full_id;
              const swatches =
                pt.preview && pt.preview.length > 0
                  ? pt.preview.slice(0, 4)
                  : ['#1e242c', '#2a323d', '#e5ebf2', '#38bdf8'];
              return (
                <button
                  key={pt.full_id}
                  type="button"
                  onClick={() => selectTheme(pt.full_id, true)}
                  className={`group flex flex-col items-start gap-2 rounded-xl border p-3 text-left transition-all ${
                    selected
                      ? 'border-ink bg-panel shadow-sm'
                      : 'border-hairline bg-canvas/70 hover:border-hairline-strong hover:bg-hover/60'
                  }`}
                >
                  <div className="flex w-full items-center justify-between gap-2">
                    <div className="flex items-center gap-1.5">
                      {swatches.map((swatch, idx) => (
                        <span
                          key={idx}
                          className="h-3.5 w-3.5 rounded-full border border-black/20 dark:border-white/20 shrink-0"
                          style={{ backgroundColor: swatch }}
                        />
                      ))}
                    </div>
                    {selected ? (
                      <span className="flex h-4 w-4 items-center justify-center rounded-full bg-accent text-accent-fg">
                        <Check className="h-2.5 w-2.5" />
                      </span>
                    ) : (
                      <Badge variant="secondary" className="text-[9px] px-1.5 py-0">
                        {pt.plugin_name}
                      </Badge>
                    )}
                  </div>
                  <div className="w-full min-w-0">
                    <div className="flex items-center gap-1.5">
                      <span className="text-xs font-semibold text-ink truncate">{pt.name}</span>
                      <Badge variant="outline" className="text-[10px] px-1.5 py-0">
                        {pt.base === 'light' ? t('common.light') : t('common.dark')}
                      </Badge>
                    </div>
                    <p className="mt-0.5 text-[11px] text-ink-muted line-clamp-1">
                      {pt.description || pt.plugin_name}
                    </p>
                  </div>
                </button>
              );
            })}
          </div>
        </div>

        {/* Custom Palette & CSS Studio (VS Code-style live override) */}
        <div className="pt-3 border-t border-hairline">
          <button
            type="button"
            onClick={() => setCssStudioOpen((v) => !v)}
            className="flex w-full items-center justify-between gap-2 text-left py-1 text-xs font-medium text-ink hover:text-ink-secondary transition-colors"
          >
            <span className="inline-flex items-center gap-1.5">
              {cssStudioOpen ? (
                <ChevronDown className="h-3.5 w-3.5 text-ink-muted" />
              ) : (
                <ChevronRight className="h-3.5 w-3.5 text-ink-muted" />
              )}
              <Code2 className="h-3.5 w-3.5 text-ink-secondary" />
              <span>{t('settings.runtime.customCssTitle')}</span>
              {customThemeCSS.trim() && (
                <Badge variant="success" className="text-[10px] px-1.5 py-0">
                  {t('settings.runtime.customCssActive')}
                </Badge>
              )}
            </span>
            <span className="text-[11px] text-ink-muted">
              {t('settings.runtime.customCssToggleHint')}
            </span>
          </button>

          {cssStudioOpen && (
            <div className="mt-3 space-y-3 rounded-xl border border-hairline bg-panel/60 p-3.5">
              {/* Quick Color Swatch Pickers */}
              <div className="space-y-1.5">
                <div className="text-[11px] font-medium text-ink-secondary">
                  {t('settings.runtime.quickPaletteLabel')}
                </div>
                <div className="grid gap-2 grid-cols-2 sm:grid-cols-3 lg:grid-cols-6">
                  {QUICK_PALETTE_FIELDS.map((field) => {
                    const hex = paletteHex[field.token] ?? '#18181b';
                    return (
                      <label
                        key={field.token}
                        className="flex items-center gap-2 rounded-lg border border-hairline bg-canvas px-2 py-1.5 cursor-pointer hover:border-hairline-strong transition-colors"
                      >
                        <input
                          type="color"
                          value={hex}
                          onChange={(e) => {
                            const updated = upsertTokenInCustomCSS(
                              customThemeCSS,
                              field.token,
                              e.target.value
                            );
                            setCustomThemeCSS(updated, false);
                          }}
                          className="h-5 w-5 shrink-0 cursor-pointer rounded border-0 bg-transparent p-0"
                        />
                        <div className="min-w-0 flex-1">
                          <div className="truncate text-[10px] font-medium text-ink">
                            {t(field.labelKey)}
                          </div>
                          <div className="font-mono text-[10px] text-ink-muted uppercase">
                            {hex}
                          </div>
                        </div>
                      </label>
                    );
                  })}
                </div>
              </div>

              {/* Raw CSS Editor */}
              <div className="space-y-1.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <label className="text-[11px] font-medium text-ink-secondary">
                    {t('settings.runtime.customCssEditorLabel')}
                  </label>
                  <span className="font-mono text-[10px] text-ink-muted">
                    --owl-bg-canvas · --owl-accent · --owl-send · .owl-prose
                  </span>
                </div>
                <textarea
                  rows={7}
                  spellCheck={false}
                  value={customThemeCSS}
                  onChange={(e) => setCustomThemeCSS(e.target.value, false)}
                  placeholder={t('settings.runtime.customCssPlaceholder')}
                  className="owl-code-surface w-full rounded-lg border border-white/10 bg-[#14161a] px-3 py-2.5 font-mono text-xs leading-relaxed text-zinc-100 placeholder:text-zinc-500 focus:border-white/25 focus:outline-none resize-y"
                />
              </div>

              {/* Studio Action Bar */}
              <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  onClick={() => void handleExportThemeManifest()}
                  className="h-7 px-2.5 text-xs text-ink-secondary hover:text-ink"
                >
                  <Download className="h-3.5 w-3.5" />
                  <span>{t('settings.runtime.exportThemePlugin')}</span>
                </Button>
                <div className="flex items-center gap-2">
                  <Button
                    type="button"
                    variant="secondary"
                    size="sm"
                    disabled={!customThemeCSS.trim() && !savedCustomCSS.trim()}
                    onClick={() => setCustomThemeCSS('', true)}
                    className="h-7 px-2.5 text-xs"
                  >
                    <RotateCcw className="h-3 w-3" />
                    <span>{t('settings.runtime.resetThemeCss')}</span>
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    disabled={!cssDirty}
                    onClick={() => setCustomThemeCSS(customThemeCSS, true)}
                    className="h-7 px-3 text-xs"
                  >
                    <Save className="h-3 w-3" />
                    <span>
                      {cssDirty ? t('settings.runtime.saveThemeCss') : t('common.saved')}
                    </span>
                  </Button>
                </div>
              </div>
            </div>
          )}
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
            { min: 1, max: 500 }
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
          <div className="space-y-1.5">
            <div className="flex items-center justify-between gap-1">
              <label className="text-xs font-medium text-ink">
                {t('memory.tabInbox')}
              </label>
            </div>
            <div className="flex h-9 items-center justify-between gap-2 rounded-lg border border-hairline bg-canvas px-3">
              <span className="text-xs text-ink-secondary truncate">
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
            <div className="flex items-center justify-between gap-1">
              <label className="text-xs font-medium text-ink">Debug</label>
            </div>
            <div className="flex h-9 items-center justify-between gap-2 rounded-lg border border-hairline bg-canvas px-3">
              <span className="text-xs text-ink-secondary truncate">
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
