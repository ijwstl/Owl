import type {
  CanonicalThinkingEffort,
  ModelCapabilities,
  ModelConfig,
  ThinkingEffort,
} from '../types/owl';

export type ProviderPresetCategory = 'domestic' | 'global' | 'local';

export const THINKING_EFFORT_LEVELS: readonly CanonicalThinkingEffort[] = [
  'none',
  'minimal',
  'low',
  'medium',
  'high',
  'xhigh',
  'max',
  'ultra',
] as const;

const THINKING_EFFORT_ORDER = new Map<string, number>(
  THINKING_EFFORT_LEVELS.map((lvl, idx) => [lvl, idx])
);

export const THINKING_EFFORT_DISPLAY: Record<
  CanonicalThinkingEffort,
  { en: string; zh: string; shortEn: string; shortZh: string }
> = {
  none: { en: 'None', zh: '关闭', shortEn: 'None', shortZh: '关闭' },
  minimal: { en: 'Minimal', zh: '极低', shortEn: 'Min', shortZh: '极低' },
  low: { en: 'Low', zh: '低', shortEn: 'Low', shortZh: '低' },
  medium: { en: 'Medium', zh: '中', shortEn: 'Med', shortZh: '中' },
  high: { en: 'High', zh: '高', shortEn: 'High', shortZh: '高' },
  xhigh: { en: 'Extra High', zh: '超高', shortEn: 'Extra High', shortZh: '超高' },
  max: { en: 'Max', zh: '最大', shortEn: 'Max', shortZh: '最大' },
  ultra: { en: 'Ultra', zh: '极致', shortEn: 'Ultra', shortZh: '极致' },
};

export function normalizeThinkingEffort(raw?: string | null): CanonicalThinkingEffort | '' {
  switch ((raw || '').trim().toLowerCase()) {
    case '':
    case 'auto':
    case 'default':
      return '';
    case 'none':
    case 'off':
    case 'disabled':
    case 'disable':
      return 'none';
    case 'minimal':
    case 'min':
      return 'minimal';
    case 'low':
      return 'low';
    case 'medium':
    case 'mid':
    case 'moderate':
    case 'balanced':
      return 'medium';
    case 'high':
      return 'high';
    case 'xhigh':
    case 'extra_high':
    case 'extra-high':
    case 'extra high':
    case 'deep':
      return 'xhigh';
    case 'max':
    case 'maximum':
      return 'max';
    case 'ultra':
      return 'ultra';
    default:
      return '';
  }
}

export function normalizeThinkingEffortOptions(
  opts?: readonly (string | null | undefined)[]
): CanonicalThinkingEffort[] {
  if (!opts || opts.length === 0) return [];
  const seen = new Set<CanonicalThinkingEffort>();
  for (const raw of opts) {
    const norm = normalizeThinkingEffort(raw);
    if (norm) seen.add(norm);
  }
  return Array.from(seen).sort(
    (a, b) => (THINKING_EFFORT_ORDER.get(a) ?? 99) - (THINKING_EFFORT_ORDER.get(b) ?? 99)
  );
}

export function formatThinkingEffortLabel(
  effort?: string | null,
  lang?: string
): string {
  const norm = normalizeThinkingEffort(effort);
  if (!norm) return '';
  const isZh = (lang || '').toLowerCase().startsWith('zh');
  return isZh ? THINKING_EFFORT_DISPLAY[norm].zh : THINKING_EFFORT_DISPLAY[norm].en;
}

export interface ProviderPreset {
  key: string;
  label: string;
  category: ProviderPresetCategory;
  protocol: 'openai_compatible' | 'anthropic' | 'gemini' | 'ollama';
  base_url: string;
  alt_base_urls?: string[];
  default_model: string;
  default_context: number;
  models: ModelConfig[];
}

function m(
  id: string,
  opts: {
    name?: string;
    ctx?: number;
    out?: number;
    vision?: boolean;
    reasoning?: boolean;
    tools?: boolean;
    effort?: ThinkingEffort;
    efforts?: CanonicalThinkingEffort[];
  } = {}
): ModelConfig {
  const normalizedEfforts = opts.efforts ? normalizeThinkingEffortOptions(opts.efforts) : [];
  const defaultEffort = normalizeThinkingEffort(opts.effort);
  const hasThinking = Boolean(opts.reasoning || normalizedEfforts.length > 0 || defaultEffort);
  return {
    id,
    name: opts.name ?? id,
    enabled: true,
    capabilities: {
      tool_calling: opts.tools ?? true,
      vision: Boolean(opts.vision),
      reasoning: hasThinking,
      max_context: opts.ctx ?? 128000,
      ...(opts.out ? { max_output_tokens: opts.out } : {}),
      thinking_effort: defaultEffort,
      thinking_effort_options: normalizedEfforts,
    },
  };
}

/**
 * Curated provider presets aligned with QwenPaw's latest provider & model catalog
 * (https://github.com/agentscope-ai/QwenPaw/tree/main/src/qwenpaw/providers/data),
 * plus mainstream local runtimes and domestic/global endpoints.
 * Each model carries exact context window, max output tokens, vision, tool-calling,
 * default thinking effort, and selectable multi-level thinking effort tiers.
 */
export const PROVIDER_PRESETS: ProviderPreset[] = [
  // ---- Domestic Providers (China) ----
  {
    key: 'dashscope',
    label: '阿里云百炼 (DashScope)',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://dashscope.aliyuncs.com/compatible-mode/v1',
    default_model: 'qwen4-max',
    default_context: 1000000,
    models: [
      m('qwen4-max', {
        name: 'Qwen4 Max',
        ctx: 1000000,
        out: 262144,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'high', 'xhigh'],
      }),
      m('qwen4-35b-a3b', {
        name: 'Qwen4 35B-A3B',
        ctx: 1000000,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'low', 'medium', 'high'],
      }),
      m('qwen3.8-max', {
        name: 'Qwen3.8 Max',
        ctx: 1000000,
        out: 131072,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'low', 'medium', 'high'],
      }),
      m('qwen3.8-flash', {
        name: 'Qwen3.8 Flash',
        ctx: 1000000,
        out: 131072,
        vision: true,
        reasoning: true,
        effort: 'low',
        efforts: ['none', 'low', 'medium', 'high'],
      }),
      m('qwen3.8-omni-flash', {
        name: 'Qwen3.8 Omni Flash',
        ctx: 1000000,
        out: 131072,
        vision: true,
      }),
      m('qwen3.7-max', {
        name: 'Qwen3.7 Max',
        ctx: 1000000,
        out: 131072,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'low', 'medium', 'high'],
      }),
      m('qwen3.7-plus', {
        name: 'Qwen3.7 Plus',
        ctx: 1000000,
        out: 131072,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'low', 'medium', 'high'],
      }),
      m('deepseek-v4.1-flash-1214', {
        name: 'DeepSeek V4.1 Flash 1214',
        ctx: 1000000,
        out: 393216,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'high', 'max'],
      }),
      m('deepseek-v4-pro', {
        name: 'DeepSeek-V4 Pro',
        ctx: 1000000,
        out: 393216,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'high', 'max'],
      }),
      m('glm-5.4', {
        name: 'GLM-5.4',
        ctx: 1048576,
        out: 131072,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('kimi-k3.1-pro', {
        name: 'Kimi K3.1 Pro',
        ctx: 1048576,
        out: 1048576,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'medium', 'high', 'max'],
      }),
      m('MiniMax/MiniMax-M4', {
        name: 'MiniMax-M4',
        ctx: 1048576,
        vision: true,
      }),
      m('stepfun/step-5', {
        name: 'Step 5',
        ctx: 1048576,
        out: 65536,
        vision: true,
      }),
      m('text-embedding-v3', { ctx: 8192, tools: false }),
    ],
  },
  {
    key: 'aliyun-tokenplan',
    label: '阿里云 Token Plan',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1',
    default_model: 'qwen4-max',
    default_context: 1000000,
    models: [
      m('qwen4-max', {
        name: 'Qwen4 Max',
        ctx: 1000000,
        out: 262144,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'high', 'xhigh'],
      }),
      m('qwen4-35b-a3b', { name: 'Qwen4 35B-A3B', ctx: 1000000, vision: true }),
      m('qwen3.8-max', {
        name: 'Qwen3.8 Max',
        ctx: 1000000,
        out: 131072,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'low', 'medium', 'high'],
      }),
      m('qwen3.8-flash', {
        name: 'Qwen3.8 Flash',
        ctx: 1000000,
        out: 131072,
        vision: true,
        reasoning: true,
        effort: 'low',
        efforts: ['none', 'low', 'medium', 'high'],
      }),
      m('qwen3.7-plus', { name: 'Qwen3.7 Plus', ctx: 1000000, out: 131072, vision: true }),
      m('deepseek-v4.1-flash-1214', {
        name: 'DeepSeek-V4.1 Flash 1214',
        ctx: 1000000,
        out: 393216,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'high', 'max'],
      }),
      m('deepseek-v4-pro', {
        name: 'DeepSeek-V4 Pro',
        ctx: 1000000,
        out: 393216,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'high', 'max'],
      }),
      m('glm-5.4', {
        name: 'GLM-5.4',
        ctx: 1048576,
        out: 131072,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('glm-5.3', { name: 'GLM-5.3', ctx: 1048576, out: 131072 }),
      m('glm-5.2', { name: 'GLM-5.2', ctx: 1048576, out: 131072 }),
    ],
  },
  {
    key: 'aliyun-tokenplan-intl',
    label: '阿里云 Token Plan (国际)',
    category: 'global',
    protocol: 'openai_compatible',
    base_url: 'https://token-plan.ap-southeast-1.maas.aliyuncs.com/compatible-mode/v1',
    default_model: 'qwen4-max',
    default_context: 1000000,
    models: [
      m('qwen4-max', {
        name: 'Qwen4 Max',
        ctx: 1000000,
        out: 262144,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'high', 'xhigh'],
      }),
      m('qwen3.8-max', { name: 'Qwen3.8 Max', ctx: 1000000, out: 131072, vision: true }),
      m('qwen3.8-flash', { name: 'Qwen3.8 Flash', ctx: 1000000, out: 131072, vision: true }),
      m('deepseek-v4.1-flash-1214', {
        name: 'DeepSeek-V4.1 Flash 1214',
        ctx: 1000000,
        out: 393216,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'high', 'max'],
      }),
      m('glm-5.4', {
        name: 'GLM-5.4',
        ctx: 1048576,
        out: 131072,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
    ],
  },
  {
    key: 'aliyun-codingplan',
    label: '阿里云 Coding Plan',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://coding.dashscope.aliyuncs.com/v1',
    default_model: 'qwen3.7-plus',
    default_context: 1000000,
    models: [
      m('qwen3.7-plus', { name: 'Qwen3.7 Plus', ctx: 1000000, out: 131072, vision: true }),
      m('qwen3.6-plus', { name: 'Qwen3.6 Plus', ctx: 1000000, out: 65536, vision: true }),
      m('qwen3.5-plus', { name: 'Qwen3.5 Plus', ctx: 1000000, out: 65536, vision: true }),
      m('glm-5', { name: 'GLM-5', ctx: 202752, out: 16384 }),
      m('MiniMax-M2.5', { name: 'MiniMax M2.5', ctx: 196608, out: 24576 }),
      m('kimi-k2.5', { name: 'Kimi K2.5', ctx: 262144, out: 16384, vision: true }),
    ],
  },
  {
    key: 'aliyun-codingplan-intl',
    label: '阿里云 Coding Plan (国际)',
    category: 'global',
    protocol: 'openai_compatible',
    base_url: 'https://coding-intl.dashscope.aliyuncs.com/v1',
    default_model: 'qwen3.7-plus',
    default_context: 1000000,
    models: [
      m('qwen3.7-plus', { name: 'Qwen3.7 Plus', ctx: 1000000, out: 131072, vision: true }),
      m('qwen3.6-plus', { name: 'Qwen3.6 Plus', ctx: 1000000, out: 65536, vision: true }),
      m('qwen3.5-plus', { name: 'Qwen3.5 Plus', ctx: 1000000, out: 65536, vision: true }),
      m('glm-5', { name: 'GLM-5', ctx: 202752, out: 16384 }),
      m('MiniMax-M2.5', { name: 'MiniMax M2.5', ctx: 196608, out: 24576 }),
      m('kimi-k2.5', { name: 'Kimi K2.5', ctx: 262144, out: 16384, vision: true }),
    ],
  },
  {
    key: 'deepseek',
    label: 'DeepSeek',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://api.deepseek.com',
    alt_base_urls: ['https://api.deepseek.com/v1'],
    default_model: 'deepseek-v4-pro',
    default_context: 1048576,
    models: [
      m('deepseek-v4-pro', {
        name: 'DeepSeek V4 Pro',
        ctx: 1048576,
        out: 393216,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'high', 'max'],
      }),
      m('deepseek-flash', {
        name: 'DeepSeek V4.1 Flash',
        ctx: 1048576,
        out: 393216,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'high', 'max'],
      }),
      m('deepseek-chat', { name: 'DeepSeek Chat', ctx: 128000 }),
      m('deepseek-reasoner', {
        name: 'DeepSeek Reasoner',
        ctx: 128000,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'medium', 'high'],
      }),
    ],
  },
  {
    key: 'zhipu-cn',
    label: '智谱 AI (GLM 国内)',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://open.bigmodel.cn/api/paas/v4',
    default_model: 'glm-5.4',
    default_context: 1000000,
    models: [
      m('glm-5.4', {
        name: 'GLM-5.4',
        ctx: 1000000,
        out: 131072,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('glm-5.3', {
        name: 'GLM-5.3',
        ctx: 1000000,
        out: 131072,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('glm-5.3-flash', {
        name: 'GLM-5.3 Flash',
        ctx: 1000000,
        out: 131072,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('glm-5.3-flashx', {
        name: 'GLM-5.3 FlashX',
        ctx: 1000000,
        out: 131072,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('glm-5.2', { name: 'GLM-5.2', ctx: 1000000, out: 131072 }),
      m('glm-5', { name: 'GLM-5', ctx: 204800, out: 131072 }),
      m('glm-5v-turbo', { name: 'GLM-5V Turbo', ctx: 200000, out: 131072, vision: true }),
      m('glm-4.7-flash', { name: 'GLM-4.7 Flash', ctx: 200000, out: 131072 }),
      m('glm-4.6v-flash', { name: 'GLM-4.6V Flash', ctx: 128000, out: 32768, vision: true }),
    ],
  },
  {
    key: 'zhipu-cn-codingplan',
    label: '智谱 AI Coding Plan',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://open.bigmodel.cn/api/coding/paas/v4',
    default_model: 'glm-5.4',
    default_context: 1000000,
    models: [
      m('glm-5.4', {
        name: 'GLM-5.4',
        ctx: 1000000,
        out: 131072,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('glm-5.3', {
        name: 'GLM-5.3',
        ctx: 1000000,
        out: 131072,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('glm-5.3-flash', {
        name: 'GLM-5.3 Flash',
        ctx: 1000000,
        out: 131072,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
    ],
  },
  {
    key: 'zhipu-intl',
    label: 'Z.AI (GLM 国际)',
    category: 'global',
    protocol: 'openai_compatible',
    base_url: 'https://api.z.ai/api/paas/v4',
    default_model: 'glm-5.4',
    default_context: 1000000,
    models: [
      m('glm-5.4', {
        name: 'GLM-5.4',
        ctx: 1000000,
        out: 131072,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('glm-5.3', {
        name: 'GLM-5.3',
        ctx: 1000000,
        out: 131072,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('glm-5.3-flash', {
        name: 'GLM-5.3 Flash',
        ctx: 1000000,
        out: 131072,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('glm-5.2', { name: 'GLM-5.2', ctx: 1000000, out: 131072 }),
      m('glm-5', { name: 'GLM-5', ctx: 204800, out: 131072 }),
    ],
  },
  {
    key: 'zhipu-intl-codingplan',
    label: 'Z.AI Coding Plan (国际)',
    category: 'global',
    protocol: 'openai_compatible',
    base_url: 'https://api.z.ai/api/coding/paas/v4',
    default_model: 'glm-5.4',
    default_context: 1000000,
    models: [
      m('glm-5.4', {
        name: 'GLM-5.4',
        ctx: 1000000,
        out: 131072,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('glm-5.3', {
        name: 'GLM-5.3',
        ctx: 1000000,
        out: 131072,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('glm-5.3-flash', {
        name: 'GLM-5.3 Flash',
        ctx: 1000000,
        out: 131072,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
    ],
  },
  {
    key: 'kimi-cn',
    label: '月之暗面 Kimi (国内)',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://api.moonshot.cn/v1',
    default_model: 'kimi-k3.1-pro',
    default_context: 1048576,
    models: [
      m('kimi-k3.1-pro', {
        name: 'Kimi K3.1 Pro',
        ctx: 1048576,
        out: 1048576,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('kimi-k3.1-pro-highspeed', {
        name: 'Kimi K3.1 Pro Highspeed',
        ctx: 1048576,
        out: 1048576,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('kimi-k2.5', { name: 'Kimi K2.5', ctx: 262144, out: 16384, vision: true }),
    ],
  },
  {
    key: 'kimi-intl',
    label: 'Moonshot Kimi (国际)',
    category: 'global',
    protocol: 'openai_compatible',
    base_url: 'https://api.moonshot.ai/v1',
    default_model: 'kimi-k3.1-pro',
    default_context: 1048576,
    models: [
      m('kimi-k3.1-pro', {
        name: 'Kimi K3.1 Pro',
        ctx: 1048576,
        out: 1048576,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('kimi-k3.1-pro-highspeed', {
        name: 'Kimi K3.1 Pro Highspeed',
        ctx: 1048576,
        out: 1048576,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
    ],
  },
  {
    key: 'kimi-codingplan',
    label: 'Kimi Coding Plan',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://api.kimi.com/coding/v1',
    default_model: 'k3.1-pro',
    default_context: 1048576,
    models: [
      m('k3.1-pro', {
        name: 'Kimi K3.1 Pro',
        ctx: 1048576,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('k3.1-pro-highspeed', {
        name: 'Kimi K3.1 Pro Highspeed',
        ctx: 1048576,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('kimi-for-coding', {
        name: 'Kimi for Coding',
        ctx: 1048576,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'high', 'max'],
      }),
      m('kimi-for-coding-highspeed', {
        name: 'Kimi for Coding Highspeed',
        ctx: 262144,
        vision: true,
      }),
    ],
  },
  {
    key: 'volcengine-cn',
    label: '火山方舟 (豆包)',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://ark.cn-beijing.volces.com/api/v3',
    default_model: 'doubao-seed-2-2-turbo-261215',
    default_context: 1048576,
    models: [
      m('doubao-seed-2-2-turbo-261215', {
        name: 'Doubao-Seed-2.2-Turbo',
        ctx: 1048576,
        out: 262144,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'minimal', 'low', 'medium', 'high'],
      }),
      m('doubao-seed-2-1-pro-260915', {
        name: 'Doubao-Seed-2.1-Pro',
        ctx: 1048576,
        out: 262144,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'minimal', 'low', 'medium', 'high'],
      }),
      m('doubao-seed-2-1-lite-260915', {
        name: 'Doubao-Seed-2.1-Lite',
        ctx: 1048576,
        out: 262144,
        vision: true,
        reasoning: true,
        effort: 'low',
        efforts: ['none', 'minimal', 'low', 'medium', 'high'],
      }),
      m('doubao-seed-evolving', {
        name: 'Doubao-Seed-Evolving',
        ctx: 1048576,
        out: 262144,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'minimal', 'low', 'medium', 'high'],
      }),
      m('deepseek-v4-1-flash-261214', {
        name: 'DeepSeek-V4.1-Flash-1214',
        ctx: 1048576,
        out: 393216,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'high', 'max'],
      }),
      m('glm-5-4-261123', {
        name: 'GLM-5.4',
        ctx: 1048576,
        out: 131072,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('kimi-k3-1-pro-261024', {
        name: 'Kimi-K3.1-Pro',
        ctx: 1048576,
        out: 1048576,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
    ],
  },
  {
    key: 'volcengine-cn-codingplan',
    label: '火山方舟 Coding Plan',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://ark.cn-beijing.volces.com/api/coding/v3',
    default_model: 'doubao-seed-2.1-pro',
    default_context: 1048576,
    models: [
      m('ark-code-latest', { name: 'Ark Code Latest', ctx: 1048576 }),
      m('doubao-seed-evolving', {
        name: 'Doubao-Seed-Evolving',
        ctx: 1048576,
        out: 262144,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'minimal', 'low', 'medium', 'high'],
      }),
      m('doubao-seed-2.1-pro', {
        name: 'Doubao-Seed-2.1-Pro',
        ctx: 1048576,
        out: 262144,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'minimal', 'low', 'medium', 'high'],
      }),
      m('doubao-seed-2.1-lite', {
        name: 'Doubao-Seed-2.1-Lite',
        ctx: 1048576,
        out: 262144,
        vision: true,
      }),
      m('doubao-seed-2.0-mini', {
        name: 'Doubao-Seed-2.0-Mini',
        ctx: 262144,
        out: 131072,
        vision: true,
      }),
      m('deepseek-v4.1-flash', {
        name: 'DeepSeek-V4.1-Flash',
        ctx: 1048576,
        out: 393216,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'high', 'max'],
      }),
      m('deepseek-v4-pro', {
        name: 'DeepSeek-V4-Pro',
        ctx: 1048576,
        out: 393216,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'high', 'max'],
      }),
      m('glm-5.4', {
        name: 'GLM-5.4',
        ctx: 1048576,
        out: 131072,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
      m('kimi-k3.1-pro', {
        name: 'Kimi-K3.1-Pro',
        ctx: 1048576,
        out: 1048576,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'high', 'max'],
      }),
    ],
  },
  {
    key: 'volcengine-cn-agentplan',
    label: '火山方舟 Agent Plan',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://ark.cn-beijing.volces.com/api/plan/v3',
    default_model: 'doubao-seed-2.1-pro',
    default_context: 1048576,
    models: [
      m('ark-code-latest', { name: 'Ark Code Latest', ctx: 1048576 }),
      m('doubao-seed-evolving', {
        name: 'Doubao-Seed-Evolving',
        ctx: 1048576,
        out: 262144,
        vision: true,
      }),
      m('doubao-seed-2.1-pro', {
        name: 'Doubao-Seed-2.1-Pro',
        ctx: 1048576,
        out: 262144,
        vision: true,
      }),
      m('deepseek-v4.1-flash', {
        name: 'DeepSeek V4.1 Flash',
        ctx: 1048576,
        out: 393216,
        vision: true,
      }),
      m('deepseek-v4-pro', { name: 'DeepSeek V4 Pro', ctx: 1048576, out: 393216 }),
      m('glm-5.4', { name: 'GLM-5.4', ctx: 1048576, out: 131072, vision: true }),
      m('kimi-k3.1-pro', { name: 'Kimi-K3.1-Pro', ctx: 1048576, out: 1048576, vision: true }),
      m('minimax-m4', { name: 'MiniMax-M4', ctx: 1048576, out: 262144, vision: true }),
    ],
  },
  {
    key: 'minimax-cn',
    label: 'MiniMax (国内)',
    category: 'domestic',
    protocol: 'anthropic',
    base_url: 'https://api.minimax.cn/anthropic',
    alt_base_urls: [
      'https://api.minimaxi.com/anthropic',
      'https://api.minimaxi.com/anthropic/v1',
      'https://api.minimax.chat/v1',
    ],
    default_model: 'MiniMax-M4',
    default_context: 1000000,
    models: [
      m('MiniMax-M4', {
        name: 'MiniMax M4',
        ctx: 1000000,
        out: 262144,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('MiniMax-M4-Highspeed', {
        name: 'MiniMax M4 Highspeed',
        ctx: 1000000,
        out: 262144,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('MiniMax-M3.1-Flash', {
        name: 'MiniMax M3.1 Flash',
        ctx: 1000000,
        out: 524288,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('MiniMax-M3', { name: 'MiniMax M3', ctx: 1000000, out: 524288, vision: true }),
      m('DeepSeek-Flash', {
        name: 'DeepSeek-Flash',
        ctx: 1000000,
        out: 393216,
        vision: true,
      }),
    ],
  },
  {
    key: 'minimax',
    label: 'MiniMax (国际)',
    category: 'global',
    protocol: 'anthropic',
    base_url: 'https://api.minimax.io/anthropic',
    alt_base_urls: ['https://api.minimax.io/anthropic/v1'],
    default_model: 'MiniMax-M4',
    default_context: 1000000,
    models: [
      m('MiniMax-M4', {
        name: 'MiniMax M4',
        ctx: 1000000,
        out: 262144,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('MiniMax-M4-Highspeed', {
        name: 'MiniMax M4 Highspeed',
        ctx: 1000000,
        out: 262144,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('MiniMax-M3.1-Flash', {
        name: 'MiniMax M3.1 Flash',
        ctx: 1000000,
        out: 524288,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('MiniMax-M3', { name: 'MiniMax M3', ctx: 1000000, out: 524288, vision: true }),
    ],
  },
  {
    key: 'mimo',
    label: '小米 MiMo',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://api.xiaomimimo.com/v1',
    default_model: 'mimo-v2.6-pro',
    default_context: 1048576,
    models: [
      m('mimo-v2.6-pro', { name: 'MiMo V2.6 Pro', ctx: 1048576, out: 131072, vision: true }),
      m('mimo-v2.6-flash', { name: 'MiMo V2.6 Flash', ctx: 1048576, out: 131072, vision: true }),
      m('mimo-v2.6-pro-ultraspeed', {
        name: 'MiMo V2.6 Pro UltraSpeed',
        ctx: 1048576,
        out: 131072,
        vision: true,
      }),
    ],
  },
  {
    key: 'mimo-tokenplan',
    label: '小米 MiMo Token Plan',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://token-plan-cn.xiaomimimo.com/v1',
    default_model: 'mimo-v2.6-pro',
    default_context: 1048576,
    models: [
      m('mimo-v2.6-pro', { name: 'MiMo V2.6 Pro', ctx: 1048576, out: 131072, vision: true }),
      m('mimo-v2.6-flash', { name: 'MiMo V2.6 Flash', ctx: 1048576, out: 131072, vision: true }),
    ],
  },
  {
    key: 'siliconflow-cn',
    label: '硅基流动 SiliconFlow (国内)',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://api.siliconflow.cn/v1',
    default_model: 'deepseek-ai/DeepSeek-V4-Pro',
    default_context: 1000000,
    models: [
      m('deepseek-ai/DeepSeek-V4-Pro', {
        name: 'DeepSeek-V4-Pro',
        ctx: 1000000,
        out: 384000,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'high', 'max'],
      }),
      m('deepseek-ai/DeepSeek-V4-Flash', {
        name: 'DeepSeek-V4-Flash',
        ctx: 1000000,
        out: 384000,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'high', 'max'],
      }),
      m('zai-org/GLM-5.2', { name: 'GLM-5.2', ctx: 1049000, out: 262000 }),
      m('Qwen/Qwen3.6-35B-A3B', { name: 'Qwen3.6-35B-A3B', ctx: 262144, out: 65536, vision: true }),
      m('BAAI/bge-m3', { ctx: 8192, tools: false }),
    ],
  },
  {
    key: 'siliconflow-intl',
    label: 'SiliconFlow (国际)',
    category: 'global',
    protocol: 'openai_compatible',
    base_url: 'https://api.siliconflow.com/v1',
    default_model: 'deepseek-ai/DeepSeek-V4-Pro',
    default_context: 1000000,
    models: [
      m('deepseek-ai/DeepSeek-V4-Pro', {
        name: 'DeepSeek-V4-Pro',
        ctx: 1000000,
        out: 384000,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'high', 'max'],
      }),
      m('deepseek-ai/DeepSeek-V4-Flash', {
        name: 'DeepSeek-V4-Flash',
        ctx: 1000000,
        out: 384000,
      }),
      m('zai-org/GLM-5.2', { name: 'GLM-5.2', ctx: 1049000, out: 262000 }),
      m('google/gemma-4-31B-it', { name: 'Gemma 4 31B', ctx: 262144, out: 262144 }),
    ],
  },
  {
    key: 'modelscope',
    label: '魔搭社区 ModelScope',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://api-inference.modelscope.cn/v1',
    default_model: 'Qwen/Qwen4-35B-A3B',
    default_context: 1048576,
    models: [
      m('Qwen/Qwen4-35B-A3B', { name: 'Qwen4-35B-A3B', ctx: 1048576, vision: true }),
      m('deepseek-ai/DeepSeek-V4.1-Flash-1214', {
        name: 'DeepSeek-V4.1-Flash-1214',
        ctx: 1000000,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'high', 'max'],
      }),
      m('Qwen/Qwen3.8-Flash-Next', { name: 'Qwen3.8-Flash-Next', ctx: 262144, vision: true }),
      m('ZhipuAI/GLM-5.2', { name: 'GLM-5.2', ctx: 1000000 }),
    ],
  },
  {
    key: 'stepfun',
    label: '阶跃星辰 StepFun',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://api.stepfun.com/v1',
    default_model: 'step-5',
    default_context: 1048576,
    models: [
      m('step-5', { name: 'Step 5', ctx: 1048576, out: 65536, vision: true }),
      m('step-2-16k', { ctx: 16000 }),
      m('step-r1-v-mini', {
        ctx: 100000,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['low', 'medium', 'high'],
      }),
    ],
  },
  {
    key: 'hunyuan',
    label: '腾讯混元 Hunyuan',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://api.hunyuan.cloud.tencent.com/v1',
    default_model: 'hunyuan-turbos-latest',
    default_context: 128000,
    models: [
      m('hunyuan-turbos-latest', { ctx: 128000 }),
      m('hunyuan-t1-latest', {
        ctx: 128000,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'medium', 'high'],
      }),
      m('hunyuan-vision', { ctx: 128000, vision: true }),
    ],
  },

  // ---- Global Providers ----
  {
    key: 'openai',
    label: 'OpenAI',
    category: 'global',
    protocol: 'openai_compatible',
    base_url: 'https://api.openai.com/v1',
    default_model: 'gpt-6.2-sol',
    default_context: 1050000,
    models: [
      m('gpt-6.3-astra', {
        name: 'GPT-6.3 Astra',
        ctx: 1050000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'medium', 'high', 'xhigh'],
      }),
      m('gpt-6.2-sol', {
        name: 'GPT-6.2 Sol',
        ctx: 1050000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('gpt-6.2-astra', {
        name: 'GPT-6.2 Astra',
        ctx: 1050000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('gpt-6.1-terra', {
        name: 'GPT-6.1 Terra',
        ctx: 1050000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('gpt-6-luna', {
        name: 'GPT-6 Luna',
        ctx: 1050000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('gpt-5.6-sol', {
        name: 'GPT-5.6 Sol',
        ctx: 1050000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('gpt-5.4', { name: 'GPT-5.4', ctx: 1050000, out: 128000, vision: true }),
      m('gpt-5.4-mini', { name: 'GPT-5.4 Mini', ctx: 400000, out: 128000, vision: true }),
      m('gpt-5.2', {
        name: 'GPT-5.2',
        ctx: 400000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'low', 'medium', 'high', 'xhigh'],
      }),
      m('gpt-4.1', { name: 'GPT-4.1', ctx: 1047576, out: 32768, vision: true }),
      m('gpt-4o', { name: 'GPT-4o', ctx: 128000, out: 16384, vision: true }),
      m('o3', {
        name: 'o3',
        ctx: 200000,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'medium', 'high'],
      }),
      m('text-embedding-3-small', { ctx: 8192, tools: false }),
    ],
  },
  {
    key: 'anthropic',
    label: 'Anthropic (Claude)',
    category: 'global',
    protocol: 'anthropic',
    base_url: 'https://api.anthropic.com',
    default_model: 'claude-sonnet-5',
    default_context: 1000000,
    models: [
      m('claude-opus-5-5', {
        name: 'Claude Opus 5.5',
        ctx: 1000000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('claude-sonnet-5-5', {
        name: 'Claude Sonnet 5.5',
        ctx: 1000000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('claude-haiku-5-5', {
        name: 'Claude Haiku 5.5',
        ctx: 1000000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'low',
        efforts: ['none', 'low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('claude-fable-5-2', {
        name: 'Claude Fable 5.2',
        ctx: 1000000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('claude-opus-5', {
        name: 'Claude Opus 5',
        ctx: 1000000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('claude-sonnet-5', {
        name: 'Claude Sonnet 5',
        ctx: 1000000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('claude-opus-4-8', {
        name: 'Claude Opus 4.8',
        ctx: 1000000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('claude-opus-4-7', {
        name: 'Claude Opus 4.7',
        ctx: 1000000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('claude-opus-4-6', {
        name: 'Claude Opus 4.6',
        ctx: 1000000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'medium', 'high', 'max'],
      }),
      m('claude-sonnet-4-6', {
        name: 'Claude Sonnet 4.6',
        ctx: 1000000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'low', 'medium', 'high'],
      }),
      m('claude-opus-4-5', {
        name: 'Claude Opus 4.5',
        ctx: 200000,
        out: 64000,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'medium', 'high'],
      }),
      m('claude-haiku-4-5', {
        name: 'Claude Haiku 4.5',
        ctx: 200000,
        out: 64000,
        vision: true,
        reasoning: true,
        effort: 'low',
        efforts: ['none', 'low', 'medium', 'high'],
      }),
    ],
  },
  {
    key: 'gemini',
    label: 'Google Gemini',
    category: 'global',
    protocol: 'gemini',
    base_url: 'https://generativelanguage.googleapis.com',
    alt_base_urls: ['https://generativelanguage.googleapis.com/v1beta'],
    default_model: 'gemini-4-neon',
    default_context: 1048576,
    models: [
      m('gemini-4-neon', {
        name: 'Gemini 4 Neon',
        ctx: 1048576,
        out: 65536,
        vision: true,
        reasoning: true,
        effort: 'xhigh',
        efforts: ['low', 'medium', 'high', 'xhigh'],
      }),
      m('gemini-4-carbon', {
        name: 'Gemini 4 Carbon',
        ctx: 1048576,
        out: 65536,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['low', 'medium', 'high'],
      }),
      m('gemini-4-hydrogen', {
        name: 'Gemini 4 Hydrogen',
        ctx: 1048576,
        out: 65536,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['low', 'medium', 'high', 'xhigh'],
      }),
      m('gemini-helium', {
        name: 'Gemini Helium',
        ctx: 1048576,
        out: 65536,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['minimal', 'low', 'medium', 'high', 'xhigh'],
      }),
      m('gemini-3.8-flash', { name: 'Gemini 3.8 Flash', ctx: 1048576, out: 65536, vision: true }),
      m('gemini-3.6-flash', { name: 'Gemini 3.6 Flash', ctx: 1048576, out: 65536, vision: true }),
      m('gemini-3.5-flash-lite', {
        name: 'Gemini 3.5 Flash Lite',
        ctx: 1048576,
        out: 65536,
        vision: true,
      }),
      m('gemini-3.1-pro-preview', {
        name: 'Gemini 3.1 Pro Preview',
        ctx: 1048576,
        out: 65536,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['low', 'medium', 'high'],
      }),
      m('gemini-3-flash-preview', {
        name: 'Gemini 3 Flash Preview',
        ctx: 1048576,
        out: 65536,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['minimal', 'low', 'medium', 'high'],
      }),
      m('gemini-2.5-pro', {
        name: 'Gemini 2.5 Pro',
        ctx: 1000000,
        out: 65536,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'low', 'medium', 'high'],
      }),
      m('gemini-2.5-flash', {
        name: 'Gemini 2.5 Flash',
        ctx: 1000000,
        out: 65536,
        vision: true,
        reasoning: true,
        effort: 'low',
        efforts: ['none', 'low', 'medium', 'high'],
      }),
    ],
  },
  {
    key: 'openrouter',
    label: 'OpenRouter',
    category: 'global',
    protocol: 'openai_compatible',
    base_url: 'https://openrouter.ai/api/v1',
    default_model: 'anthropic/claude-sonnet-5',
    default_context: 1000000,
    models: [
      m('anthropic/claude-sonnet-5', {
        name: 'Claude Sonnet 5',
        ctx: 1000000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('openai/gpt-6.2-sol', {
        name: 'GPT-6.2 Sol',
        ctx: 1050000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('google/gemini-4-neon', {
        name: 'Gemini 4 Neon',
        ctx: 1048576,
        out: 65536,
        vision: true,
        reasoning: true,
        effort: 'xhigh',
        efforts: ['low', 'medium', 'high', 'xhigh'],
      }),
      m('deepseek/deepseek-v4-pro', {
        name: 'DeepSeek V4 Pro',
        ctx: 1048576,
        out: 393216,
        reasoning: true,
        effort: 'high',
        efforts: ['none', 'low', 'high', 'max'],
      }),
    ],
  },
  {
    key: 'opencode',
    label: 'OpenCode Zen',
    category: 'global',
    protocol: 'openai_compatible',
    base_url: 'https://opencode.ai/zen/v1',
    default_model: 'deepseek-v4.1-flash-free',
    default_context: 200000,
    models: [
      m('deepseek-v4.1-flash-free', {
        name: 'DeepSeek V4.1 Flash (Free)',
        ctx: 200000,
        out: 32000,
        vision: true,
      }),
      m('mimo-v2.6-flash-free', {
        name: 'MiMo V2.6 Flash (Free)',
        ctx: 200000,
        out: 32000,
        vision: true,
      }),
      m('muse-ember-1.1-free', {
        name: 'Muse Ember 1.1 (Free)',
        ctx: 1048576,
        out: 270000,
        vision: true,
      }),
      m('nemotron-3.5-super-vl-free', {
        name: 'Nemotron 3.5 Super VL (Free)',
        ctx: 1048576,
        out: 131072,
        vision: true,
      }),
    ],
  },
  {
    key: 'kilo',
    label: 'Kilo Gateway',
    category: 'global',
    protocol: 'openai_compatible',
    base_url: 'https://api.kilo.ai/api/gateway',
    default_model: 'kilo-auto/free',
    default_context: 256000,
    models: [
      m('kilo-auto/free', { name: 'Kilo Auto (Free)', ctx: 256000, out: 10000 }),
      m('openrouter/free', { name: 'OpenRouter Free Router', ctx: 200000, vision: true }),
      m('nvidia/nemotron-3.5-super-vl:free', {
        name: 'Nemotron 3.5 Super VL (Free)',
        ctx: 1000000,
        out: 131072,
        vision: true,
      }),
      m('prime-intellect/intellect-4:free', {
        name: 'INTELLECT-4 (Free)',
        ctx: 1048576,
        out: 131072,
      }),
    ],
  },
  {
    key: 'azure-openai',
    label: 'Azure OpenAI',
    category: 'global',
    protocol: 'openai_compatible',
    base_url: 'https://{resource}.openai.azure.com/openai/v1',
    default_model: 'gpt-5.6-sol',
    default_context: 1050000,
    models: [
      m('gpt-6.2-sol', {
        name: 'GPT-6.2 Sol',
        ctx: 1050000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('gpt-5.6-sol', {
        name: 'GPT-5.6 Sol',
        ctx: 1050000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'low', 'medium', 'high', 'xhigh', 'max'],
      }),
      m('gpt-5.4', { name: 'GPT-5.4', ctx: 1050000, out: 128000, vision: true }),
      m('gpt-5.2', {
        name: 'GPT-5.2',
        ctx: 400000,
        out: 128000,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'low', 'medium', 'high', 'xhigh'],
      }),
      m('gpt-4.1', { name: 'GPT-4.1', ctx: 1047576, out: 32768, vision: true }),
    ],
  },
  {
    key: 'xai',
    label: 'xAI (Grok)',
    category: 'global',
    protocol: 'openai_compatible',
    base_url: 'https://api.x.ai/v1',
    default_model: 'grok-4',
    default_context: 256000,
    models: [
      m('grok-4', {
        ctx: 256000,
        vision: true,
        reasoning: true,
        effort: 'medium',
        efforts: ['low', 'medium', 'high'],
      }),
      m('grok-3', { ctx: 131072, vision: true }),
      m('grok-3-mini', {
        ctx: 131072,
        reasoning: true,
        effort: 'medium',
        efforts: ['low', 'high'],
      }),
    ],
  },
  {
    key: 'groq',
    label: 'Groq',
    category: 'global',
    protocol: 'openai_compatible',
    base_url: 'https://api.groq.com/openai/v1',
    default_model: 'qwen/qwen3-32b',
    default_context: 131072,
    models: [
      m('qwen/qwen3-32b', {
        ctx: 131072,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'low', 'medium', 'high'],
      }),
      m('llama-3.3-70b-versatile', { ctx: 128000 }),
    ],
  },
  {
    key: 'mistral',
    label: 'Mistral AI',
    category: 'global',
    protocol: 'openai_compatible',
    base_url: 'https://api.mistral.ai/v1',
    default_model: 'mistral-large-latest',
    default_context: 128000,
    models: [
      m('mistral-large-latest', { ctx: 128000 }),
      m('magistral-medium-latest', {
        ctx: 128000,
        reasoning: true,
        effort: 'medium',
        efforts: ['low', 'medium', 'high'],
      }),
      m('codestral-latest', { ctx: 256000 }),
    ],
  },

  // ---- Local Runtimes ----
  {
    key: 'ollama',
    label: 'Ollama',
    category: 'local',
    protocol: 'ollama',
    base_url: 'http://127.0.0.1:11434',
    default_model: 'qwen3:8b',
    default_context: 128000,
    models: [
      m('qwen3:8b', {
        ctx: 128000,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'low', 'medium', 'high'],
      }),
      m('deepseek-r1:8b', {
        ctx: 128000,
        reasoning: true,
        effort: 'high',
        efforts: ['low', 'medium', 'high'],
      }),
      m('nomic-embed-text', { ctx: 8192, tools: false }),
    ],
  },
  {
    key: 'lmstudio',
    label: 'LM Studio',
    category: 'local',
    protocol: 'openai_compatible',
    base_url: 'http://127.0.0.1:1234/v1',
    default_model: 'qwen3-8b',
    default_context: 128000,
    models: [
      m('qwen3-8b', {
        ctx: 128000,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'low', 'medium', 'high'],
      }),
    ],
  },
  {
    key: 'vllm',
    label: 'vLLM / SGLang',
    category: 'local',
    protocol: 'openai_compatible',
    base_url: 'http://127.0.0.1:8000/v1',
    default_model: 'Qwen/Qwen3-32B',
    default_context: 128000,
    models: [
      m('Qwen/Qwen3-32B', {
        ctx: 128000,
        reasoning: true,
        effort: 'medium',
        efforts: ['none', 'low', 'medium', 'high'],
      }),
    ],
  },
];

function normalizeUrlForPresetMatch(raw?: string): string {
  const trimmed = (raw || '').trim().toLowerCase().replace(/\/+$/, '');
  return trimmed;
}

function stripTrailingVersionSegment(url: string): string {
  return url.replace(/\/(v1|v1beta|v4|v3)$/, '');
}

/**
 * Matches a configured provider (by base_url / protocol) against the built-in QwenPaw preset catalog.
 */
export function matchBuiltinProviderPreset(provider?: {
  base_url?: string;
  protocol?: string;
}): ProviderPreset | null {
  if (!provider) return null;
  const targetUrl = normalizeUrlForPresetMatch(provider.base_url);
  if (!targetUrl) return null;
  const targetNoVer = stripTrailingVersionSegment(targetUrl);

  for (const preset of PROVIDER_PRESETS) {
    const candidates = [preset.base_url, ...(preset.alt_base_urls ?? [])].map(
      normalizeUrlForPresetMatch
    );
    if (candidates.includes(targetUrl)) {
      return preset;
    }
    if (candidates.some((c) => stripTrailingVersionSegment(c) === targetNoVer)) {
      return preset;
    }
  }
  return null;
}

/**
 * Matches a (provider, modelId) pair against built-in QwenPaw presets so models automatically receive
 * accurate context windows, output limits, vision flags, and selectable multi-level thinking tiers.
 */
export function matchBuiltinModelPreset(
  provider: { base_url?: string; protocol?: string } | undefined,
  modelId: string
): ModelConfig | null {
  const cleanId = (modelId || '').trim().toLowerCase();
  if (!cleanId) return null;

  const findInPreset = (preset: ProviderPreset): ModelConfig | null => {
    for (const pm of preset.models) {
      if (pm.id.toLowerCase() === cleanId) return pm;
    }
    return null;
  };

  // 1. Exact channel + model match first
  const matchedProvider = matchBuiltinProviderPreset(provider);
  if (matchedProvider) {
    const hit = findInPreset(matchedProvider);
    if (hit) return hit;
  }

  // 2. Fallback: exact model ID match across presets with compatible protocol (handles proxies/gateways)
  const proto = (provider?.protocol || '').trim().toLowerCase();
  for (const preset of PROVIDER_PRESETS) {
    if (proto && preset.protocol !== proto) continue;
    const hit = findInPreset(preset);
    if (hit) return hit;
  }

  // 3. Fallback for provider-prefixed IDs (e.g. "deepseek/deepseek-v4-pro", "anthropic/claude-sonnet-4-6")
  const slashIdx = cleanId.indexOf('/');
  if (slashIdx > 0) {
    const bare = cleanId.slice(slashIdx + 1);
    for (const preset of PROVIDER_PRESETS) {
      for (const pm of preset.models) {
        if (pm.id.toLowerCase() === bare) return pm;
      }
    }
  }

  return null;
}

/**
 * Resolves the selectable thinking effort levels for a (provider, modelId, capabilities) triple.
 * - If caps.thinking_effort_options is explicitly an array (including []), strictly honors user config.
 * - If caps.thinking_effort_options is undefined (legacy/unconfigured), auto-matches built-in channel+model preset.
 */
export function resolveModelThinkingOptions(
  provider: { base_url?: string; protocol?: string } | undefined,
  modelId: string,
  caps?: ModelCapabilities
): CanonicalThinkingEffort[] {
  if (Array.isArray(caps?.thinking_effort_options)) {
    return normalizeThinkingEffortOptions(caps.thinking_effort_options);
  }
  const preset = matchBuiltinModelPreset(provider, modelId);
  if (preset?.capabilities?.thinking_effort_options?.length) {
    return normalizeThinkingEffortOptions(preset.capabilities.thinking_effort_options);
  }
  if (caps?.reasoning) {
    return ['none', 'low', 'medium', 'high'];
  }
  return [];
}

/**
 * Resolves the active thinking effort displayed/used for a model given its enabled options.
 */
export function resolveEffectiveThinkingEffort(
  options: readonly CanonicalThinkingEffort[],
  sessionEffort?: string | null,
  modelDefaultEffort?: string | null
): CanonicalThinkingEffort | '' {
  if (options.length === 0) return '';
  const sessNorm = normalizeThinkingEffort(sessionEffort);
  if (sessNorm && options.includes(sessNorm)) return sessNorm;
  const defNorm = normalizeThinkingEffort(modelDefaultEffort);
  if (defNorm && options.includes(defNorm)) return defNorm;
  return options.find((opt) => opt !== 'none') ?? options[0];
}
