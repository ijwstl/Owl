export interface ParsedMCPPreviewItem {
  name: string;
  transport: 'stdio' | 'http' | 'sse';
  target: string;
  envCount: number;
  headerCount: number;
  enabled: boolean;
}

export interface MCPJsonPreviewResult {
  items: ParsedMCPPreviewItem[];
  error: string | null;
}

function normalizeTransport(
  rawType: unknown,
  command: string,
  url: string
): 'stdio' | 'http' | 'sse' | null {
  const t = typeof rawType === 'string' ? rawType.trim().toLowerCase() : '';
  if (t === 'stdio') return 'stdio';
  if (t === 'http' || t === 'streamable-http' || t === 'streamablehttp' || t === 'streamable_http') {
    return 'http';
  }
  if (t === 'sse') return 'sse';
  if (!t) {
    if (url) {
      return url.toLowerCase().endsWith('/sse') ? 'sse' : 'http';
    }
    if (command) return 'stdio';
  }
  return null;
}

function parseEntry(
  rawObj: Record<string, unknown>,
  fallbackName?: string
): { item?: ParsedMCPPreviewItem; error?: string } {
  const name = (typeof rawObj.name === 'string' && rawObj.name.trim()) || (fallbackName ?? '').trim();
  if (!name) {
    return { error: 'Missing server name' };
  }
  const command = typeof rawObj.command === 'string' ? rawObj.command.trim() : '';
  const url =
    (typeof rawObj.url === 'string' && rawObj.url.trim()) ||
    (typeof rawObj.serverUrl === 'string' && rawObj.serverUrl.trim()) ||
    (typeof rawObj.baseUrl === 'string' && rawObj.baseUrl.trim()) ||
    (typeof rawObj.endpoint === 'string' && rawObj.endpoint.trim()) ||
    '';

  const transport = normalizeTransport(rawObj.transport ?? rawObj.type, command, url);
  if (!transport) {
    return { error: `${name}: invalid or missing transport (provide command or url)` };
  }
  if (transport === 'stdio' && !command) {
    return { error: `${name}: stdio requires command` };
  }
  if (transport !== 'stdio' && !url) {
    return { error: `${name}: ${transport} requires url` };
  }

  const args = Array.isArray(rawObj.args)
    ? rawObj.args.filter((a): a is string => typeof a === 'string')
    : [];
  const env =
    rawObj.env && typeof rawObj.env === 'object' && !Array.isArray(rawObj.env)
      ? Object.keys(rawObj.env as Record<string, unknown>).length
      : 0;
  const headers =
    rawObj.headers && typeof rawObj.headers === 'object' && !Array.isArray(rawObj.headers)
      ? Object.keys(rawObj.headers as Record<string, unknown>).length
      : 0;

  let enabled = true;
  if (typeof rawObj.disabled === 'boolean') enabled = !rawObj.disabled;
  if (typeof rawObj.enabled === 'boolean') enabled = rawObj.enabled;

  return {
    item: {
      name,
      transport,
      target: transport === 'stdio' ? `${command} ${args.join(' ')}`.trim() : url,
      envCount: env,
      headerCount: headers,
      enabled,
    },
  };
}

/**
 * Client-side preview parser mirroring core/mcp/import.go for instant feedback before importing.
 */
export function previewStandardMCPJson(rawText: string): MCPJsonPreviewResult {
  const trimmed = rawText.trim();
  if (!trimmed) {
    return { items: [], error: null };
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(trimmed);
  } catch (err) {
    return {
      items: [],
      error: err instanceof Error ? err.message : 'Invalid JSON',
    };
  }

  const out: ParsedMCPPreviewItem[] = [];
  const seen = new Set<string>();

  const pushParsed = (res: { item?: ParsedMCPPreviewItem; error?: string }) => {
    if (res.error) return res.error;
    if (!res.item) return 'Invalid server entry';
    const key = res.item.name.toLowerCase();
    if (seen.has(key)) return `Duplicate server name: ${res.item.name}`;
    seen.add(key);
    out.push(res.item);
    return null;
  };

  if (Array.isArray(parsed)) {
    for (let i = 0; i < parsed.length; i++) {
      const entry = parsed[i];
      if (!entry || typeof entry !== 'object' || Array.isArray(entry)) {
        return { items: [], error: `Item #${i + 1} must be a JSON object` };
      }
      const err = pushParsed(parseEntry(entry as Record<string, unknown>));
      if (err) return { items: [], error: err };
    }
    return { items: out, error: out.length === 0 ? 'No MCP servers found' : null };
  }

  if (!parsed || typeof parsed !== 'object') {
    return { items: [], error: 'JSON must be an object or array' };
  }

  const obj = parsed as Record<string, unknown>;
  const wrapper =
    obj.mcpServers && typeof obj.mcpServers === 'object' && !Array.isArray(obj.mcpServers)
      ? (obj.mcpServers as Record<string, unknown>)
      : obj.servers && typeof obj.servers === 'object' && !Array.isArray(obj.servers)
      ? (obj.servers as Record<string, unknown>)
      : null;

  if (wrapper) {
    for (const [k, v] of Object.entries(wrapper)) {
      if (!v || typeof v !== 'object' || Array.isArray(v)) {
        return { items: [], error: `${k}: server config must be an object` };
      }
      const err = pushParsed(parseEntry(v as Record<string, unknown>, k));
      if (err) return { items: [], error: err };
    }
    return { items: out, error: out.length === 0 ? 'No MCP servers found' : null };
  }

  const isSingle =
    (typeof obj.command === 'string' && obj.command.trim() !== '') ||
    (typeof obj.url === 'string' && obj.url.trim() !== '') ||
    (typeof obj.serverUrl === 'string' && obj.serverUrl.trim() !== '') ||
    (typeof obj.baseUrl === 'string' && obj.baseUrl.trim() !== '') ||
    (typeof obj.endpoint === 'string' && obj.endpoint.trim() !== '');

  if (isSingle) {
    const err = pushParsed(parseEntry(obj));
    if (err) return { items: [], error: err };
    return { items: out, error: null };
  }

  // Direct map: { "serverName": { command / url } }
  for (const [k, v] of Object.entries(obj)) {
    if (!v || typeof v !== 'object' || Array.isArray(v)) {
      return { items: [], error: `${k}: server config must be an object` };
    }
    const err = pushParsed(parseEntry(v as Record<string, unknown>, k));
    if (err) return { items: [], error: err };
  }

  return { items: out, error: out.length === 0 ? 'No MCP servers found' : null };
}

export const MCP_JSON_SAMPLE = `{
  "mcpServers": {
    "context7": {
      "type": "http",
      "url": "https://mcp.context7.com/mcp"
    },
    "amap-maps": {
      "type": "sse",
      "url": "https://mcp.amap.com/sse?key=YOUR_AMAP_API_KEY"
    }
  }
}`;
