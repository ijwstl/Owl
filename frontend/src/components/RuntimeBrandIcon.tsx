import React from 'react';
import { Terminal } from 'lucide-react';
import type { AgentRuntimeView } from '../types/owl';

interface RuntimeBrandIconProps {
  runtime?: Pick<AgentRuntimeView, 'id' | 'name' | 'kind' | 'preset' | 'command'> | null;
  runtimeId?: string;
  className?: string;
}

type BrandKey =
  | 'owl'
  | 'claude'
  | 'codex'
  | 'gemini'
  | 'deepseek'
  | 'opencode'
  | 'cline'
  | 'qwen'
  | 'kimi'
  | 'cursor'
  | 'acp';

function resolveBrandKey(
  runtime?: Pick<AgentRuntimeView, 'id' | 'name' | 'kind' | 'preset' | 'command'> | null,
  runtimeId?: string
): BrandKey {
  const id = (runtime?.id || runtimeId || '').toLowerCase().trim();
  const preset = (runtime?.preset || '').toLowerCase().trim();
  const name = (runtime?.name || '').toLowerCase().trim();
  const command = (runtime?.command || '').toLowerCase().trim();
  const combined = `${id} ${preset} ${name} ${command}`;

  if (runtime?.kind === 'native' || id === 'owl-native' || preset === 'native') {
    return 'owl';
  }
  if (preset === 'claude_code' || combined.includes('claude')) {
    return 'claude';
  }
  if (preset === 'codex' || combined.includes('codex') || combined.includes('openai')) {
    return 'codex';
  }
  if (preset === 'gemini' || combined.includes('gemini')) {
    return 'gemini';
  }
  if (
    preset === 'dsh' ||
    id.includes('dsh') ||
    combined.includes('deepseek') ||
    command === 'dsh' ||
    command.endsWith('/dsh')
  ) {
    return 'deepseek';
  }
  if (combined.includes('opencode')) return 'opencode';
  if (combined.includes('cline')) return 'cline';
  if (combined.includes('qwen')) return 'qwen';
  if (combined.includes('kimi')) return 'kimi';
  if (combined.includes('cursor')) return 'cursor';
  return 'acp';
}

export function getRuntimePillClass(
  runtime?: Pick<AgentRuntimeView, 'id' | 'name' | 'kind' | 'preset' | 'command'> | null,
  runtimeId?: string
): string {
  const brand = resolveBrandKey(runtime, runtimeId);
  switch (brand) {
    case 'owl':
      return 'text-ink-secondary hover:text-ink hover:bg-hover';
    case 'claude':
      return 'bg-orange-500/[0.11] text-orange-800 dark:bg-orange-500/15 dark:text-orange-300 hover:bg-orange-500/[0.18]';
    case 'codex':
    case 'opencode':
    case 'cursor':
    case 'cline':
      return 'bg-zinc-500/[0.11] text-zinc-800 dark:bg-zinc-400/15 dark:text-zinc-200 hover:bg-zinc-500/[0.18]';
    case 'gemini':
      return 'bg-sky-500/[0.11] text-sky-800 dark:bg-sky-500/15 dark:text-sky-300 hover:bg-sky-500/[0.18]';
    case 'deepseek':
      return 'bg-blue-500/[0.11] text-blue-800 dark:bg-blue-500/15 dark:text-blue-300 hover:bg-blue-500/[0.18]';
    case 'qwen':
    case 'kimi':
      return 'bg-teal-500/[0.11] text-teal-800 dark:bg-teal-500/15 dark:text-teal-300 hover:bg-teal-500/[0.18]';
    default:
      return 'bg-emerald-500/[0.11] text-emerald-800 dark:bg-emerald-500/15 dark:text-emerald-300 hover:bg-emerald-500/[0.18]';
  }
}

/**
 * Renders official offline brand icons for Owl Native and ACP Agent Runtimes,
 * matching stablyai/orca's official Claude/OpenAI/OpenCode SVGs and bundled PNG assets.
 */
export const RuntimeBrandIcon: React.FC<RuntimeBrandIconProps> = ({
  runtime,
  runtimeId,
  className = 'h-4 w-4',
}) => {
  const brand = resolveBrandKey(runtime, runtimeId);

  if (brand === 'owl') {
    // Borderless, immersive Owl vector mark (mirrors assets/owl-icon.png without square box backdrop)
    return (
      <svg
        viewBox="0 0 24 24"
        fill="none"
        xmlns="http://www.w3.org/2000/svg"
        className={`${className} shrink-0 text-ink`}
        role="img"
        aria-label="Owl Native"
      >
        {/* Top crown arc */}
        <path
          d="M8.6 6.2C10.8 5.1 13.2 5.1 15.4 6.2"
          stroke="currentColor"
          strokeWidth="1.75"
          strokeLinecap="round"
        />
        {/* Left & right swept ear tufts */}
        <path
          d="M2.2 5.9C2.3 7.8 3.6 8.8 5.8 8.9"
          stroke="currentColor"
          strokeWidth="1.75"
          strokeLinecap="round"
        />
        <path
          d="M21.8 5.9C21.7 7.8 20.4 8.8 18.2 8.9"
          stroke="currentColor"
          strokeWidth="1.75"
          strokeLinecap="round"
        />
        {/* Outer eye rings */}
        <circle cx="7.2" cy="12.7" r="4.4" stroke="currentColor" strokeWidth="1.85" />
        <circle cx="16.8" cy="12.7" r="4.4" stroke="currentColor" strokeWidth="1.85" />
        {/* Inner eye irises */}
        <circle cx="7.2" cy="12.7" r="2.05" fill="currentColor" />
        <circle cx="16.8" cy="12.7" r="2.05" fill="currentColor" />
        {/* Signature Owl warm amber-orange pupils */}
        <circle cx="7.2" cy="12.7" r="0.72" fill="#EA7222" />
        <circle cx="16.8" cy="12.7" r="0.72" fill="#EA7222" />
        {/* Diamond beak */}
        <path d="M12 15.4L13.5 17.85L12 20.3L10.5 17.85Z" fill="currentColor" />
      </svg>
    );
  }

  if (brand === 'claude') {
    // Official Claude starburst glyph (stablyai/orca ClaudeIcon)
    return (
      <svg
        viewBox="0 0 24 24"
        xmlns="http://www.w3.org/2000/svg"
        className={`${className} shrink-0`}
        role="img"
        aria-label="Claude Code"
      >
        <path
          fill="#D97757"
          fillRule="nonzero"
          d="M4.709 15.955l4.72-2.647.08-.23-.08-.128H9.2l-.79-.048-2.698-.073-2.339-.097-2.266-.122-.571-.121L0 11.784l.055-.352.48-.321.686.06 1.52.103 2.278.158 1.652.097 2.449.255h.389l.055-.157-.134-.098-.103-.097-2.358-1.596-2.552-1.688-1.336-.972-.724-.491-.364-.462-.158-1.008.656-.722.881.06.225.061.893.686 1.908 1.476 2.491 1.833.365.304.145-.103.019-.073-.164-.274-1.355-2.446-1.446-2.49-.644-1.032-.17-.619a2.97 2.97 0 01-.104-.729L6.283.134 6.696 0l.996.134.42.364.62 1.414 1.002 2.229 1.555 3.03.456.898.243.832.091.255h.158V9.01l.128-1.706.237-2.095.23-2.695.08-.76.376-.91.747-.492.584.28.48.685-.067.444-.286 1.851-.559 2.903-.364 1.942h.212l.243-.242.985-1.306 1.652-2.064.73-.82.85-.904.547-.431h1.033l.76 1.129-.34 1.166-1.064 1.347-.881 1.142-1.264 1.7-.79 1.36.073.11.188-.02 2.856-.606 1.543-.28 1.841-.315.833.388.091.395-.328.807-1.969.486-2.309.462-3.439.813-.042.03.049.061 1.549.146.662.036h1.622l3.02.225.79.522.474.638-.079.485-1.215.62-1.64-.389-3.829-.91-1.312-.329h-.182v.11l1.093 1.068 2.006 1.81 2.509 2.33.127.578-.322.455-.34-.049-2.205-1.657-.851-.747-1.926-1.62h-.128v.17l.444.649 2.345 3.521.122 1.08-.17.353-.608.213-.668-.122-1.374-1.925-1.415-2.167-1.143-1.943-.14.08-.674 7.254-.316.37-.729.28-.607-.461-.322-.747.322-1.476.389-1.924.315-1.53.286-1.9.17-.632-.012-.042-.14.018-1.434 1.967-2.18 2.945-1.726 1.845-.414.164-.717-.37.067-.662.401-.589 2.388-3.036 1.44-1.882.93-1.086-.006-.158h-.055L4.132 18.56l-1.13.146-.487-.456.061-.746.231-.243 1.908-1.312-.006.006z"
        />
      </svg>
    );
  }

  if (brand === 'codex') {
    // Official OpenAI / Codex blossom glyph (stablyai/orca OpenAIIcon)
    return (
      <svg
        viewBox="0 0 24 24"
        fill="currentColor"
        fillRule="evenodd"
        xmlns="http://www.w3.org/2000/svg"
        className={`${className} shrink-0 text-ink`}
        role="img"
        aria-label="Codex"
      >
        <path d="M9.205 8.658v-2.26c0-.19.072-.333.238-.428l4.543-2.616c.619-.357 1.356-.523 2.117-.523 2.854 0 4.662 2.212 4.662 4.566 0 .167 0 .357-.024.547l-4.71-2.759a.797.797 0 00-.856 0l-5.97 3.473zm10.609 8.8V12.06c0-.333-.143-.57-.429-.737l-5.97-3.473 1.95-1.118a.433.433 0 01.476 0l4.543 2.617c1.309.76 2.189 2.378 2.189 3.948 0 1.808-1.07 3.473-2.76 4.163zM7.802 12.703l-1.95-1.142c-.167-.095-.239-.238-.239-.428V5.899c0-2.545 1.95-4.472 4.591-4.472 1 0 1.927.333 2.712.928L8.23 5.067c-.285.166-.428.404-.428.737v6.898zM12 15.128l-2.795-1.57v-3.33L12 8.658l2.795 1.57v3.33L12 15.128zm1.796 7.23c-1 0-1.927-.332-2.712-.927l4.686-2.712c.285-.166.428-.404.428-.737v-6.898l1.974 1.142c.167.095.238.238.238.428v5.233c0 2.545-1.974 4.472-4.614 4.472zm-5.637-5.303l-4.544-2.617c-1.308-.761-2.188-2.378-2.188-3.948A4.482 4.482 0 014.21 6.327v5.423c0 .333.143.571.428.738l5.947 3.449-1.95 1.118a.432.432 0 01-.476 0zm-.262 3.9c-2.688 0-4.662-2.021-4.662-4.519 0-.19.024-.38.047-.57l4.686 2.71c.286.167.571.167.856 0l5.97-3.448v2.26c0 .19-.07.333-.237.428l-4.543 2.616c-.619.357-1.356.523-2.117.523zm5.899 2.83a5.947 5.947 0 005.827-4.756C22.287 18.339 24 15.84 24 13.296c0-1.665-.713-3.282-1.998-4.448.119-.5.19-.999.19-1.498 0-3.401-2.759-5.947-5.946-5.947-.642 0-1.26.095-1.88.31A5.962 5.962 0 0010.205 0a5.947 5.947 0 00-5.827 4.757C1.713 5.447 0 7.945 0 10.49c0 1.666.713 3.283 1.998 4.448-.119.5-.19 1-.19 1.499 0 3.401 2.759 5.946 5.946 5.946.642 0 1.26-.095 1.88-.309a5.96 5.96 0 004.162 1.713z" />
      </svg>
    );
  }

  if (brand === 'gemini') {
    return (
      <img
        src="/agent-icons/gemini.png"
        alt="Gemini CLI"
        draggable={false}
        className={`${className} rounded-[3px] object-contain shrink-0`}
      />
    );
  }

  if (brand === 'deepseek') {
    return (
      <img
        src="/agent-icons/dsh.png"
        alt="DeepSeek Harness"
        draggable={false}
        className={`${className} rounded-[3px] object-contain shrink-0`}
      />
    );
  }

  if (brand === 'opencode') {
    return (
      <svg
        viewBox="0 0 512 512"
        fill="none"
        xmlns="http://www.w3.org/2000/svg"
        className={`${className} shrink-0 text-ink`}
        role="img"
        aria-label="OpenCode"
      >
        <path d="M320 224V352H192V224H320Z" fill="currentColor" fillOpacity="0.28" />
        <path
          fillRule="evenodd"
          clipRule="evenodd"
          d="M384 416H128V96H384V416ZM320 160H192V352H320V160Z"
          fill="currentColor"
        />
      </svg>
    );
  }

  const assetByBrand: Partial<Record<BrandKey, { src: string; alt: string }>> = {
    cline: { src: '/agent-icons/cline.png', alt: 'Cline' },
    qwen: { src: '/agent-icons/qwen-code.png', alt: 'Qwen Code' },
    kimi: { src: '/agent-icons/kimi.png', alt: 'Kimi' },
    cursor: { src: '/agent-icons/cursor.png', alt: 'Cursor' },
  };
  const asset = assetByBrand[brand];
  if (asset) {
    return (
      <img
        src={asset.src}
        alt={asset.alt}
        draggable={false}
        className={`${className} rounded-[3px] object-contain shrink-0`}
      />
    );
  }

  return <Terminal className={`${className} shrink-0 text-amber-600 dark:text-amber-500`} />;
};
