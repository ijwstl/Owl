import type { ModelConfig, ThinkingEffort } from '../types/owl';

export type ProviderPresetCategory = 'domestic' | 'global' | 'local';

export interface ProviderPreset {
  key: string;
  label: string;
  category: ProviderPresetCategory;
  protocol: 'openai_compatible' | 'anthropic' | 'gemini' | 'ollama';
  base_url: string;
  default_model: string;
  default_context: number;
  models: ModelConfig[];
}

function m(
  id: string,
  opts: {
    name?: string;
    ctx?: number;
    vision?: boolean;
    reasoning?: boolean;
    tools?: boolean;
    effort?: ThinkingEffort;
  } = {}
): ModelConfig {
  return {
    id,
    name: opts.name ?? id,
    enabled: true,
    capabilities: {
      tool_calling: opts.tools ?? true,
      vision: Boolean(opts.vision),
      reasoning: Boolean(opts.reasoning),
      max_context: opts.ctx ?? 128000,
      thinking_effort: opts.effort ?? '',
    },
  };
}

/**
 * Curated provider presets inspired by QwenPaw / mainstream domestic, international, and local runtimes.
 * Each preset comes with flagship models pre-configured with context windows, vision, and built-in
 * thinking effort defaults so users can start chatting immediately after entering their API key.
 */
export const PROVIDER_PRESETS: ProviderPreset[] = [
  // ---- Domestic Providers ----
  {
    key: 'dashscope',
    label: '阿里云百炼 (Qwen)',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://dashscope.aliyuncs.com/compatible-mode/v1',
    default_model: 'qwen3-max',
    default_context: 1000000,
    models: [
      m('qwen3-max', { ctx: 1000000, reasoning: true, effort: 'medium' }),
      m('qwen-plus', { ctx: 128000, reasoning: true, effort: 'medium' }),
      m('qwen3-coder-plus', { ctx: 1000000 }),
      m('qwen-vl-max', { ctx: 128000, vision: true }),
      m('qwq-plus', { ctx: 128000, reasoning: true, effort: 'high' }),
      m('text-embedding-v3', { ctx: 8192, tools: false }),
    ],
  },
  {
    key: 'deepseek',
    label: 'DeepSeek',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://api.deepseek.com/v1',
    default_model: 'deepseek-chat',
    default_context: 128000,
    models: [
      m('deepseek-chat', { ctx: 128000 }),
      m('deepseek-reasoner', { ctx: 128000, reasoning: true, effort: 'high' }),
    ],
  },
  {
    key: 'zhipu',
    label: '智谱 AI (GLM)',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://open.bigmodel.cn/api/paas/v4',
    default_model: 'glm-4.6',
    default_context: 200000,
    models: [
      m('glm-4.6', { ctx: 200000, reasoning: true, effort: 'medium' }),
      m('glm-4.5', { ctx: 128000, reasoning: true, effort: 'medium' }),
      m('glm-4.5v', { ctx: 128000, vision: true, reasoning: true, effort: 'medium' }),
      m('glm-4.5-air', { ctx: 128000, reasoning: true, effort: 'low' }),
    ],
  },
  {
    key: 'moonshot',
    label: '月之暗面 (Kimi)',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://api.moonshot.cn/v1',
    default_model: 'kimi-k2-0905-preview',
    default_context: 256000,
    models: [
      m('kimi-k2-0905-preview', { ctx: 256000 }),
      m('kimi-k2-thinking', { ctx: 256000, reasoning: true, effort: 'high' }),
      m('moonshot-v1-128k', { ctx: 128000 }),
    ],
  },
  {
    key: 'volcengine',
    label: '火山方舟 (豆包)',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://ark.cn-beijing.volces.com/api/v3',
    default_model: 'doubao-seed-1-6-250615',
    default_context: 256000,
    models: [
      m('doubao-seed-1-6-250615', { ctx: 256000, vision: true, reasoning: true, effort: 'medium' }),
      m('doubao-seed-1-6-thinking-250615', { ctx: 256000, vision: true, reasoning: true, effort: 'high' }),
      m('doubao-1-5-pro-32k-250115', { ctx: 32000 }),
    ],
  },
  {
    key: 'minimax',
    label: 'MiniMax',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://api.minimax.chat/v1',
    default_model: 'MiniMax-M2',
    default_context: 200000,
    models: [
      m('MiniMax-M2', { ctx: 200000, reasoning: true, effort: 'medium' }),
      m('MiniMax-M1', { ctx: 1000000, reasoning: true, effort: 'high' }),
      m('MiniMax-Text-01', { ctx: 1000000 }),
    ],
  },
  {
    key: 'siliconflow',
    label: '硅基流动 SiliconFlow',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://api.siliconflow.cn/v1',
    default_model: 'deepseek-ai/DeepSeek-V3.1',
    default_context: 128000,
    models: [
      m('deepseek-ai/DeepSeek-V3.1', { ctx: 128000, reasoning: true, effort: 'medium' }),
      m('deepseek-ai/DeepSeek-R1', { ctx: 128000, reasoning: true, effort: 'high' }),
      m('Qwen/Qwen3-235B-A22B', { ctx: 128000, reasoning: true, effort: 'medium' }),
      m('BAAI/bge-m3', { ctx: 8192, tools: false }),
    ],
  },
  {
    key: 'modelscope',
    label: '魔搭社区 ModelScope',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://api-inference.modelscope.cn/v1',
    default_model: 'Qwen/Qwen3-235B-A22B',
    default_context: 128000,
    models: [
      m('Qwen/Qwen3-235B-A22B', { ctx: 128000, reasoning: true, effort: 'medium' }),
      m('Qwen/Qwen3-Coder-480B-A35B-Instruct', { ctx: 256000 }),
      m('deepseek-ai/DeepSeek-R1-0528', { ctx: 128000, reasoning: true, effort: 'high' }),
    ],
  },
  {
    key: 'stepfun',
    label: '阶跃星辰 StepFun',
    category: 'domestic',
    protocol: 'openai_compatible',
    base_url: 'https://api.stepfun.com/v1',
    default_model: 'step-2-16k',
    default_context: 128000,
    models: [
      m('step-2-16k', { ctx: 16000 }),
      m('step-r1-v-mini', { ctx: 100000, vision: true, reasoning: true, effort: 'medium' }),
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
      m('hunyuan-t1-latest', { ctx: 128000, reasoning: true, effort: 'high' }),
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
    default_model: 'gpt-5',
    default_context: 400000,
    models: [
      m('gpt-5', { ctx: 400000, vision: true, reasoning: true, effort: 'medium' }),
      m('gpt-4.1', { ctx: 1000000, vision: true }),
      m('gpt-4o', { ctx: 128000, vision: true }),
      m('o4-mini', { ctx: 200000, vision: true, reasoning: true, effort: 'medium' }),
      m('o3', { ctx: 200000, vision: true, reasoning: true, effort: 'high' }),
      m('text-embedding-3-small', { ctx: 8192, tools: false }),
    ],
  },
  {
    key: 'anthropic',
    label: 'Anthropic (Claude)',
    category: 'global',
    protocol: 'anthropic',
    base_url: 'https://api.anthropic.com',
    default_model: 'claude-sonnet-4-6',
    default_context: 200000,
    models: [
      m('claude-sonnet-4-6', { ctx: 200000, vision: true, reasoning: true, effort: 'medium' }),
      m('claude-opus-4-6', { ctx: 200000, vision: true, reasoning: true, effort: 'high' }),
      m('claude-haiku-4-5', { ctx: 200000, vision: true, reasoning: true, effort: 'low' }),
    ],
  },
  {
    key: 'gemini',
    label: 'Google Gemini',
    category: 'global',
    protocol: 'gemini',
    base_url: 'https://generativelanguage.googleapis.com',
    default_model: 'gemini-2.5-pro',
    default_context: 1000000,
    models: [
      m('gemini-2.5-pro', { ctx: 1000000, vision: true, reasoning: true, effort: 'medium' }),
      m('gemini-2.5-flash', { ctx: 1000000, vision: true, reasoning: true, effort: 'low' }),
      m('gemini-2.5-flash-lite', { ctx: 1000000, vision: true, reasoning: true, effort: 'off' }),
    ],
  },
  {
    key: 'openrouter',
    label: 'OpenRouter',
    category: 'global',
    protocol: 'openai_compatible',
    base_url: 'https://openrouter.ai/api/v1',
    default_model: 'anthropic/claude-sonnet-4.6',
    default_context: 200000,
    models: [
      m('anthropic/claude-sonnet-4.6', { ctx: 200000, vision: true, reasoning: true, effort: 'medium' }),
      m('openai/gpt-5', { ctx: 400000, vision: true, reasoning: true, effort: 'medium' }),
      m('google/gemini-2.5-pro', { ctx: 1000000, vision: true, reasoning: true, effort: 'medium' }),
      m('deepseek/deepseek-r1', { ctx: 128000, reasoning: true, effort: 'high' }),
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
      m('grok-4', { ctx: 256000, vision: true, reasoning: true, effort: 'medium' }),
      m('grok-3', { ctx: 131072, vision: true }),
      m('grok-3-mini', { ctx: 131072, reasoning: true, effort: 'medium' }),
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
      m('qwen/qwen3-32b', { ctx: 131072, reasoning: true, effort: 'medium' }),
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
      m('magistral-medium-latest', { ctx: 128000, reasoning: true, effort: 'medium' }),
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
      m('qwen3:8b', { ctx: 128000, reasoning: true, effort: 'medium' }),
      m('deepseek-r1:8b', { ctx: 128000, reasoning: true, effort: 'high' }),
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
      m('qwen3-8b', { ctx: 128000, reasoning: true, effort: 'medium' }),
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
      m('Qwen/Qwen3-32B', { ctx: 128000, reasoning: true, effort: 'medium' }),
    ],
  },
];
