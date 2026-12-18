import { basename } from './format';

export interface AttachedPathRef {
  path: string;
  isDir: boolean;
  isImage?: boolean;
}

const IMAGE_EXT_RE = /\.(png|jpe?g|webp|gif)$/i;

export function isImageFilePath(path: string): boolean {
  return IMAGE_EXT_RE.test((path || '').trim());
}

export interface InvokedSkillRef {
  key: string;
  name: string;
}

export interface ParsedUserMessage {
  attachments: AttachedPathRef[];
  skills: InvokedSkillRef[];
  text: string;
}

/**
 * Separates structured header directives (`[Skill: ...]`, `[Attached File: ...]`, `[Attached Folder: ...]`)
 * from the visible user prompt text so raw bracket markers never leak into chat bubbles or previews.
 */
export function parseUserMessageContent(raw: string): ParsedUserMessage {
  const normalized = (raw || '').replace(/\r\n/g, '\n');
  const lines = normalized.split('\n');

  const attachments: AttachedPathRef[] = [];
  const skills: InvokedSkillRef[] = [];
  const bodyLines: string[] = [];

  let inHeader = true;
  for (const line of lines) {
    const trimmed = line.trim();
    if (inHeader) {
      if (!trimmed) {
        continue;
      }
      if (trimmed.startsWith('[Attached Image:') && trimmed.endsWith(']')) {
        const p = trimmed.slice('[Attached Image:'.length, -1).trim();
        if (p) attachments.push({ path: p, isDir: false, isImage: true });
        continue;
      }
      if (trimmed.startsWith('[Attached File:') && trimmed.endsWith(']')) {
        const p = trimmed.slice('[Attached File:'.length, -1).trim();
        if (p) attachments.push({ path: p, isDir: false, isImage: isImageFilePath(p) });
        continue;
      }
      if (trimmed.startsWith('[Attached Folder:') && trimmed.endsWith(']')) {
        const p = trimmed.slice('[Attached Folder:'.length, -1).trim();
        if (p) attachments.push({ path: p, isDir: true, isImage: false });
        continue;
      }
      if (trimmed.startsWith('[Skill:') && trimmed.endsWith(']')) {
        const inner = trimmed.slice('[Skill:'.length, -1).trim();
        const pipeIdx = inner.indexOf('|');
        const key = (pipeIdx >= 0 ? inner.slice(0, pipeIdx) : inner).trim();
        const name = (pipeIdx >= 0 ? inner.slice(pipeIdx + 1) : key).trim() || key;
        if (key) skills.push({ key, name });
        continue;
      }
      inHeader = false;
    }
    bodyLines.push(line);
  }

  return {
    attachments,
    skills,
    text: bodyLines.join('\n').trim(),
  };
}

/**
 * Serializes user text alongside optional invoked skills and attached files/folders.
 * Returns raw text untouched when no skills/attachments are present (preserving slash commands).
 */
export function buildUserMessageContent(
  text: string,
  attachments: AttachedPathRef[],
  skills: InvokedSkillRef[]
): string {
  const prefixLines: string[] = [];
  for (const sk of skills) {
    const label = sk.name && sk.name !== sk.key ? `${sk.key} | ${sk.name}` : sk.key;
    prefixLines.push(`[Skill: ${label}]`);
  }
  for (const item of attachments) {
    if (item.isDir) {
      prefixLines.push(`[Attached Folder: ${item.path}]`);
    } else if (item.isImage || isImageFilePath(item.path)) {
      prefixLines.push(`[Attached Image: ${item.path}]`);
    } else {
      prefixLines.push(`[Attached File: ${item.path}]`);
    }
  }
  if (prefixLines.length === 0) {
    return text;
  }
  const prefix = prefixLines.join('\n');
  return text.trim() ? `${prefix}\n\n${text}` : prefix;
}

/**
 * Produces a clean one-line preview string (e.g. for navigation rail or search results)
 * free of raw `[Attached File: ...]` or `[Skill: ...]` prefixes.
 */
export function summarizeUserMessagePreview(raw: string, maxLen = 90): string {
  const parsed = parseUserMessageContent(raw);
  const parts: string[] = [];
  if (parsed.skills.length > 0) {
    parts.push(parsed.skills.map((s) => `/${s.key}`).join(' '));
  }
  if (parsed.text) {
    parts.push(parsed.text.replace(/\s+/g, ' ').trim());
  } else if (parsed.attachments.length > 0) {
    parts.push(parsed.attachments.map((a) => basename(a.path) || a.path).join(', '));
  }
  return parts.join(' ').trim().slice(0, maxLen);
}

/**
 * Strips raw `[Attached File: ...]`, `[Attached Folder: ...]`, and `[Skill: ...]` markers
 * from search snippets so raw protocol headers never surface in search results.
 */
export function stripMessageRefTags(snippet: string): string {
  return (snippet || '')
    .replace(/\[Attached (?:File|Folder|Image):\s*[^\]]+\]\s*/g, '')
    .replace(/\[Skill:\s*[^\]]+\]\s*/g, '')
    .trim();
}
