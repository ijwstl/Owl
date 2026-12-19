import type { ActivePluginTheme, ThemeMode } from '../types/owl';

export const BUILTIN_DARK_THEME_ID = 'builtin:dark';
export const BUILTIN_LIGHT_THEME_ID = 'builtin:light';

export const THEME_STYLE_ELEMENT_ID = 'owl-theme-overrides';

const PALETTE_START_MARKER = '/* @owl-palette-start */';
const PALETTE_END_MARKER = '/* @owl-palette-end */';

/**
 * Tokens stored as space-separated RGB triplets ("R G B") so Tailwind
 * opacity utilities like `bg-panel/60` work seamlessly.
 */
export const RGB_TRIPLET_TOKENS = new Set<string>([
  '--owl-bg-canvas',
  '--owl-bg-rail',
  '--owl-bg-sidebar',
  '--owl-bg-panel',
  '--owl-bg-elevated',
  '--owl-text-primary',
  '--owl-text-secondary',
  '--owl-text-muted',
  '--owl-accent',
  '--owl-accent-fg',
  '--owl-accent-hover',
  '--owl-send',
  '--owl-brand',
  '--owl-brand-ink',
]);

export interface BuiltinThemeDef {
  full_id: string;
  id: string;
  base: ThemeMode;
  preview: string[];
  defaultsHex: Record<string, string>;
}

export const BUILTIN_THEMES: BuiltinThemeDef[] = [
  {
    full_id: BUILTIN_DARK_THEME_ID,
    id: 'dark',
    base: 'dark',
    preview: ['#0d0e11', '#15161b', '#f2f3f5', '#3b82f6'],
    defaultsHex: {
      '--owl-bg-canvas': '#0d0e11',
      '--owl-bg-rail': '#101114',
      '--owl-bg-sidebar': '#121317',
      '--owl-bg-panel': '#15161b',
      '--owl-bg-elevated': '#1a1c22',
      '--owl-text-primary': '#f2f3f5',
      '--owl-text-secondary': '#a1a1aa',
      '--owl-text-muted': '#71717a',
      '--owl-accent': '#f4f4f5',
      '--owl-accent-fg': '#0f1014',
      '--owl-accent-hover': '#e0e0e4',
      '--owl-send': '#3b82f6',
      '--owl-brand': '#ea7222',
      '--owl-brand-ink': '#fba966',
    },
  },
  {
    full_id: BUILTIN_LIGHT_THEME_ID,
    id: 'light',
    base: 'light',
    preview: ['#fafafb', '#f3f4f6', '#0f172a', '#1d4ed8'],
    defaultsHex: {
      '--owl-bg-canvas': '#fafafb',
      '--owl-bg-rail': '#eeeff2',
      '--owl-bg-sidebar': '#f3f4f6',
      '--owl-bg-panel': '#f6f7f9',
      '--owl-bg-elevated': '#ffffff',
      '--owl-text-primary': '#0f172a',
      '--owl-text-secondary': '#334155',
      '--owl-text-muted': '#525d6e',
      '--owl-accent': '#0f172a',
      '--owl-accent-fg': '#fafafb',
      '--owl-accent-hover': '#1e293b',
      '--owl-send': '#1d4ed8',
      '--owl-brand': '#c2410c',
      '--owl-brand-ink': '#9a3412',
    },
  },
];

export const QUICK_PALETTE_FIELDS: Array<{ token: string; labelKey: string }> = [
  { token: '--owl-bg-canvas', labelKey: 'settings.runtime.tokenCanvas' },
  { token: '--owl-bg-sidebar', labelKey: 'settings.runtime.tokenSidebar' },
  { token: '--owl-bg-elevated', labelKey: 'settings.runtime.tokenSurface' },
  { token: '--owl-text-primary', labelKey: 'settings.runtime.tokenText' },
  { token: '--owl-accent', labelKey: 'settings.runtime.tokenAccent' },
  { token: '--owl-send', labelKey: 'settings.runtime.tokenSend' },
];

export function hexToRgbTriplet(input: string): string | null {
  const s = input.trim();
  if (!s) return null;

  // Already a space-separated triplet: "13 14 17"
  const tripletMatch = /^(\d{1,3})\s+(\d{1,3})\s+(\d{1,3})$/.exec(s);
  if (tripletMatch) {
    const r = Math.min(255, parseInt(tripletMatch[1], 10));
    const g = Math.min(255, parseInt(tripletMatch[2], 10));
    const b = Math.min(255, parseInt(tripletMatch[3], 10));
    return `${r} ${g} ${b}`;
  }

  // rgb(r, g, b) or rgb(r g b)
  const rgbMatch = /^rgba?\(\s*(\d{1,3})[\s,]+(\d{1,3})[\s,]+(\d{1,3})/i.exec(s);
  if (rgbMatch) {
    const r = Math.min(255, parseInt(rgbMatch[1], 10));
    const g = Math.min(255, parseInt(rgbMatch[2], 10));
    const b = Math.min(255, parseInt(rgbMatch[3], 10));
    return `${r} ${g} ${b}`;
  }

  // #RGB or #RRGGBB
  const hexMatch = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(s);
  if (!hexMatch) return null;
  let hex = hexMatch[1];
  if (hex.length === 3) {
    hex = hex[0] + hex[0] + hex[1] + hex[1] + hex[2] + hex[2];
  }
  const r = parseInt(hex.slice(0, 2), 16);
  const g = parseInt(hex.slice(2, 4), 16);
  const b = parseInt(hex.slice(4, 6), 16);
  return `${r} ${g} ${b}`;
}

export function rgbTripletToHex(input: string, fallback = '#18181b'): string {
  const s = input.trim();
  if (/^#[0-9a-f]{6}$/i.test(s)) return s.toLowerCase();
  const triplet = hexToRgbTriplet(s);
  if (!triplet) return fallback;
  const parts = triplet.split(/\s+/).map((n) => Math.max(0, Math.min(255, parseInt(n, 10) || 0)));
  if (parts.length !== 3) return fallback;
  const toHex = (n: number) => n.toString(16).padStart(2, '0');
  return `#${toHex(parts[0])}${toHex(parts[1])}${toHex(parts[2])}`;
}

function isSafeTokenName(name: string): boolean {
  return /^--[a-zA-Z0-9_-]{2,64}$/.test(name);
}

function normalizeTokenValue(tokenName: string, rawValue: string): string | null {
  const val = rawValue.trim();
  if (!val || val.length > 160) return null;
  if (/[;{}<>]|@import|expression\(|javascript:|url\(/i.test(val)) return null;
  if (RGB_TRIPLET_TOKENS.has(tokenName)) {
    return hexToRgbTriplet(val);
  }
  return val;
}

/**
 * Sanitizes user or plugin custom CSS to block external network fetches,
 * script URLs, and style tag breakouts while keeping full CSS customization power.
 */
export function sanitizeCustomCSS(raw: string): string {
  if (!raw) return '';
  let out = raw.slice(0, 65536);
  out = out.replace(/<\/style/gi, '/* blocked */');
  out = out.replace(/@import\s+[^;]+;?/gi, '/* @import blocked */');
  out = out.replace(/expression\s*\(/gi, '/* blocked */(');
  out = out.replace(/javascript\s*:/gi, '/* blocked */');
  out = out.replace(/url\s*\(\s*['"]?\s*(?:https?:|\/\/|file:)[^)]*\)/gi, 'none');
  return out;
}

function buildTokensCSSBlock(
  base: ThemeMode,
  tokens?: Record<string, string>
): string {
  if (!tokens) return '';
  const decls: string[] = [];
  for (const [k, v] of Object.entries(tokens)) {
    const key = k.trim();
    if (!isSafeTokenName(key)) continue;
    const normalized = normalizeTokenValue(key, String(v ?? ''));
    if (normalized) {
      decls.push(`  ${key}: ${normalized};`);
    }
  }
  if (decls.length === 0) return '';
  return `:root, [data-theme='${base}'] {\n${decls.join('\n')}\n}`;
}

export interface AppliedThemeResult {
  effectiveThemeId: string;
  effectiveBase: ThemeMode;
  pluginTheme: ActivePluginTheme | null;
}

export function resolveTheme(
  themeId: string | undefined,
  fallbackBase: ThemeMode,
  pluginThemes: ActivePluginTheme[]
): AppliedThemeResult {
  if (themeId === BUILTIN_DARK_THEME_ID) {
    return { effectiveThemeId: BUILTIN_DARK_THEME_ID, effectiveBase: 'dark', pluginTheme: null };
  }
  if (themeId === BUILTIN_LIGHT_THEME_ID) {
    return { effectiveThemeId: BUILTIN_LIGHT_THEME_ID, effectiveBase: 'light', pluginTheme: null };
  }
  if (themeId) {
    const found = pluginThemes.find((t) => t.full_id === themeId);
    if (found) {
      const base: ThemeMode = found.base === 'light' ? 'light' : 'dark';
      return { effectiveThemeId: found.full_id, effectiveBase: base, pluginTheme: found };
    }
  }
  return {
    effectiveThemeId: fallbackBase === 'light' ? BUILTIN_LIGHT_THEME_ID : BUILTIN_DARK_THEME_ID,
    effectiveBase: fallbackBase,
    pluginTheme: null,
  };
}

export function applyThemeToDocument(params: {
  themeId?: string;
  fallbackBase: ThemeMode;
  pluginThemes: ActivePluginTheme[];
  customCSS?: string;
}): AppliedThemeResult {
  const resolved = resolveTheme(params.themeId, params.fallbackBase, params.pluginThemes);
  if (typeof document === 'undefined') {
    return resolved;
  }

  document.documentElement.setAttribute('data-theme', resolved.effectiveBase);
  document.documentElement.setAttribute('data-theme-id', resolved.effectiveThemeId);

  const chunks: string[] = [];
  if (resolved.pluginTheme) {
    const tokenBlock = buildTokensCSSBlock(resolved.effectiveBase, resolved.pluginTheme.tokens);
    if (tokenBlock) chunks.push(tokenBlock);
    if (resolved.pluginTheme.css?.trim()) {
      chunks.push(sanitizeCustomCSS(resolved.pluginTheme.css));
    }
  }
  if (params.customCSS?.trim()) {
    chunks.push(sanitizeCustomCSS(params.customCSS));
  }

  let styleEl = document.getElementById(THEME_STYLE_ELEMENT_ID) as HTMLStyleElement | null;
  if (!styleEl) {
    styleEl = document.createElement('style');
    styleEl.id = THEME_STYLE_ELEMENT_ID;
    document.head.appendChild(styleEl);
  }
  styleEl.textContent = chunks.join('\n\n');

  return resolved;
}

/**
 * Extracts custom palette overrides (in #rrggbb) from the managed palette block
 * or from top-level custom CSS declarations for visual picker synchronization.
 */
export function extractCustomHexTokens(css: string): Record<string, string> {
  const result: Record<string, string> = {};
  if (!css) return result;
  const regex = /(--owl-[a-z0-9-]+)\s*:\s*([^;}\n]+)\s*;/gi;
  let match: RegExpExecArray | null;
  while ((match = regex.exec(css)) !== null) {
    const token = match[1].trim();
    const rawVal = match[2].trim();
    if (RGB_TRIPLET_TOKENS.has(token)) {
      result[token] = rgbTripletToHex(rawVal);
    }
  }
  return result;
}

/**
 * Updates or inserts a single --owl-* RGB token inside the managed palette block
 * of customCSS while preserving any user-written custom CSS outside the block.
 */
export function upsertTokenInCustomCSS(
  customCSS: string,
  token: string,
  hexColor: string
): string {
  const triplet = hexToRgbTriplet(hexColor);
  if (!triplet) return customCSS;

  const startIdx = customCSS.indexOf(PALETTE_START_MARKER);
  const endIdx = customCSS.indexOf(PALETTE_END_MARKER);

  const existingEntries: Record<string, string> = {};
  let remainder = customCSS;

  if (startIdx >= 0 && endIdx > startIdx) {
    const blockBody = customCSS.slice(startIdx + PALETTE_START_MARKER.length, endIdx);
    const regex = /(--owl-[a-z0-9-]+)\s*:\s*([^;}\n]+)\s*;/gi;
    let m: RegExpExecArray | null;
    while ((m = regex.exec(blockBody)) !== null) {
      existingEntries[m[1].trim()] = m[2].trim();
    }
    const before = customCSS.slice(0, startIdx).trimEnd();
    const after = customCSS.slice(endIdx + PALETTE_END_MARKER.length).trimStart();
    remainder = [before, after].filter(Boolean).join('\n\n');
  }

  existingEntries[token] = triplet;

  const lines = Object.entries(existingEntries).map(([k, v]) => `  ${k}: ${v};`);
  const managedBlock = [
    PALETTE_START_MARKER,
    `:root, [data-theme='dark'], [data-theme='light'] {`,
    ...lines,
    '}',
    PALETTE_END_MARKER,
  ].join('\n');

  return remainder ? `${managedBlock}\n\n${remainder}` : managedBlock;
}

export function getActivePaletteHex(
  resolved: AppliedThemeResult,
  customCSS: string
): Record<string, string> {
  const builtinDef =
    BUILTIN_THEMES.find((b) => b.base === resolved.effectiveBase) ?? BUILTIN_THEMES[0];
  const merged: Record<string, string> = { ...builtinDef.defaultsHex };

  if (resolved.pluginTheme?.tokens) {
    for (const [k, v] of Object.entries(resolved.pluginTheme.tokens)) {
      if (RGB_TRIPLET_TOKENS.has(k)) {
        merged[k] = rgbTripletToHex(v, merged[k]);
      }
    }
  }
  const overrides = extractCustomHexTokens(customCSS);
  for (const [k, v] of Object.entries(overrides)) {
    merged[k] = v;
  }
  return merged;
}

export function buildExportedThemePluginManifest(params: {
  name: string;
  base: ThemeMode;
  paletteHex: Record<string, string>;
  hasCustomCSS?: boolean;
}): string {
  const slug =
    params.name
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, '-')
      .replace(/^-+|-+$/g, '') || 'my-theme';
  const manifest = {
    id: `custom.theme-${slug}`,
    name: `${params.name} Theme`,
    version: '1.0.0',
    description: `Custom Owl ${params.base} theme exported from Theme Studio.`,
    author: 'User',
    runtime: 'frontend',
    permissions: ['ui:themes'],
    themes: [
      {
        id: slug,
        name: params.name,
        base: params.base,
        description: `Exported ${params.base} color palette.`,
        preview: [
          params.paletteHex['--owl-bg-canvas'] ?? '#0d0e11',
          params.paletteHex['--owl-bg-elevated'] ?? '#1a1c22',
          params.paletteHex['--owl-text-primary'] ?? '#f2f3f5',
          params.paletteHex['--owl-send'] ?? '#3b82f6',
        ],
        tokens: params.paletteHex,
        ...(params.hasCustomCSS ? { css_entry: 'theme.css' } : {}),
      },
    ],
  };
  return JSON.stringify(manifest, null, 2);
}
