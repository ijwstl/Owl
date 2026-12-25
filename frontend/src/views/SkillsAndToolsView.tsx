import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  AlertTriangle,
  Blocks,
  BookOpen,
  CheckCircle2,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Download,
  FileArchive,
  FileCode2,
  FileJson,
  FolderOpen,
  Globe,
  Link2,
  Loader2,
  Pencil,
  Plug,
  PlugZap,
  Plus,
  Puzzle,
  RefreshCw,
  Save,
  Search,
  Server,
  Sparkles,
  Store,
  Terminal,
  Trash2,
  Upload,
  Wrench,
  XCircle,
} from 'lucide-react';
import { owlApi } from '../api/client';
import { useOwlStore } from '../store/useOwlStore';
import type {
  ExtensionScope,
  MarketItem,
  MarketSource,
  MCPServerConfig,
  MCPServerView,
  RiskLevel,
  RuntimeBinaryStatus,
  SkillRecord,
  ToolMetadata,
} from '../types/owl';
import { MCP_JSON_SAMPLE, previewStandardMCPJson } from '../utils/mcpJson';
import { Button } from '../components/ui/button';
import { Input } from '../components/ui/input';
import { Badge } from '../components/ui/badge';
import { Switch } from '../components/ui/switch';
import { SimpleSelect } from '../components/ui/select';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '../components/ui/dialog';

type SubTab = 'skills' | 'mcp' | 'tools' | 'market';

const MARKET_PAGE_SIZE = 12;

function parseArgsInput(raw: string): string[] {
  const lines = raw
    .split(/\r?\n/)
    .map((l) => l.trim())
    .filter(Boolean);
  if (lines.length === 1 && lines[0].includes(' ')) {
    return lines[0].split(/\s+/).filter(Boolean);
  }
  return lines;
}

function parseKeyValueLines(raw: string, sep: '=' | ':'): Record<string, string> {
  const out: Record<string, string> = {};
  for (const line of raw.split(/\r?\n/)) {
    const trimmed = line.trim();
    if (!trimmed || trimmed.startsWith('#')) continue;
    const idx = trimmed.indexOf(sep);
    if (idx <= 0) continue;
    const k = trimmed.slice(0, idx).trim();
    const v = trimmed.slice(idx + 1).trim();
    if (k) out[k] = v;
  }
  return out;
}

interface NetworkMCPPreset {
  key: string;
  label: string;
  name: string;
  description: string;
  transport: 'sse' | 'http';
  url: string;
  headersText?: string;
  risk_level: RiskLevel;
  allowed_in_chat: boolean;
}

const NETWORK_MCP_PRESETS: NetworkMCPPreset[] = [
  {
    key: 'context7',
    label: 'Context7 文档',
    name: 'context7',
    description: 'Context7 远程 MCP：实时检索最新开源框架与 SDK 文档及代码示例。',
    transport: 'http',
    url: 'https://mcp.context7.com/mcp',
    risk_level: 'L1',
    allowed_in_chat: true,
  },
  {
    key: 'exa-search',
    label: 'Exa AI 搜索',
    name: 'exa-search',
    description: 'Exa AI 远程语义搜索与深度内容抓取服务。',
    transport: 'http',
    url: 'https://mcp.exa.ai/mcp',
    risk_level: 'L1',
    allowed_in_chat: true,
  },
  {
    key: 'tavily',
    label: 'Tavily 联网搜索',
    name: 'tavily',
    description: 'Tavily 实时联网搜索（请替换 URL 中的 YOUR_TAVILY_API_KEY）。',
    transport: 'http',
    url: 'https://mcp.tavily.com/mcp/?tavilyApiKey=YOUR_TAVILY_API_KEY',
    risk_level: 'L1',
    allowed_in_chat: true,
  },
  {
    key: 'amap-maps',
    label: '高德地图 (SSE)',
    name: 'amap-maps',
    description: '高德地图官方 SSE 服务（请替换 URL 中的 YOUR_AMAP_API_KEY）。',
    transport: 'sse',
    url: 'https://mcp.amap.com/sse?key=YOUR_AMAP_API_KEY',
    risk_level: 'L1',
    allowed_in_chat: true,
  },
  {
    key: 'playwright-sse',
    label: 'Playwright (SSE)',
    name: 'playwright-sse',
    description: 'Playwright 远程浏览器 SSE 服务（按需替换为远程或容器地址）。',
    transport: 'sse',
    url: 'http://127.0.0.1:8931/sse',
    risk_level: 'L2',
    allowed_in_chat: false,
  },
  {
    key: 'deepwiki',
    label: 'DeepWiki 仓库问答',
    name: 'deepwiki',
    description: '免费免 Key 查询任意 GitHub 开源仓库架构与源码文档。',
    transport: 'sse',
    url: 'https://mcp.deepwiki.com/sse',
    risk_level: 'L1',
    allowed_in_chat: true,
  },
  {
    key: 'jina-reader',
    label: 'Jina Reader',
    name: 'jina-reader',
    description: '远程网页阅读与搜索结果转 Markdown 服务。',
    transport: 'sse',
    url: 'https://mcp.jina.ai/sse',
    headersText: 'Authorization: Bearer YOUR_JINA_API_KEY',
    risk_level: 'L1',
    allowed_in_chat: true,
  },
  {
    key: 'firecrawl',
    label: 'Firecrawl 抓取',
    name: 'firecrawl',
    description: 'Firecrawl 云端网页抓取与结构化提取（请替换 API Key）。',
    transport: 'sse',
    url: 'https://mcp.firecrawl.dev/YOUR_FIRECRAWL_API_KEY/sse',
    risk_level: 'L1',
    allowed_in_chat: true,
  },
  {
    key: 'modelscope-mcp',
    label: '魔搭 ModelScope',
    name: 'modelscope-mcp',
    description: '魔搭社区官方远程 SSE MCP 服务。',
    transport: 'sse',
    url: 'https://www.modelscope.ai/mcp-server',
    risk_level: 'L1',
    allowed_in_chat: true,
  },
];

function formatKeyValueLines(map: Record<string, string> | undefined, sep: '=' | ':'): string {
  if (!map) return '';
  return Object.entries(map)
    .map(([k, v]) => (sep === ':' ? `${k}: ${v}` : `${k}=${v}`))
    .join('\n');
}

function skillIdentity(sk: Pick<SkillRecord, 'scope' | 'workspace_id' | 'key'>): string {
  return `${sk.scope}:${sk.workspace_id || ''}:${sk.key}`;
}

export const SkillsAndToolsView: React.FC = () => {
  const { t } = useTranslation();
  const workspaces = useOwlStore((s) => s.workspaces);
  const marketRevision = useOwlStore((s) => s.marketRevision);
  const tab = useOwlStore((s) => s.skillsToolsTab);
  const setTab = useOwlStore((s) => s.setSkillsToolsTab);
  const activeAppView = useOwlStore((s) => s.activeAppView);
  const setActiveAppView = useOwlStore((s) => s.setActiveAppView);
  const pendingDroppedFiles = useOwlStore((s) => s.pendingDroppedFiles);
  const consumePendingDroppedFiles = useOwlStore((s) => s.consumePendingDroppedFiles);
  const pushToast = useOwlStore((s) => s.pushToast);
  const openModal = useOwlStore((s) => s.openModal);

  // Shared environment probe (npx / uvx / node / python3 / git)
  const [envStatus, setEnvStatus] = useState<RuntimeBinaryStatus[]>([]);

  // ---- Skills state (All scopes grouped into collapsible Global + Project cards) ----
  const [globalSkills, setGlobalSkills] = useState<SkillRecord[]>([]);
  const [wsSkillsById, setWsSkillsById] = useState<Record<string, SkillRecord[]>>({});
  const [loadingSkills, setLoadingSkills] = useState(false);
  const [skillGroupExpanded, setSkillGroupExpanded] = useState<Record<string, boolean>>({
    global: true,
  });
  const [selectedSkill, setSelectedSkill] = useState<SkillRecord | null>(null);
  const [skillEditorContent, setSkillEditorContent] = useState('');
  const [skillDirty, setSkillDirty] = useState(false);
  const [savingSkill, setSavingSkill] = useState(false);
  const [showImportSkillDialog, setShowImportSkillDialog] = useState(false);
  const [importSkillMode, setImportSkillMode] = useState<'zip' | 'github'>('zip');
  const [importSkillScope, setImportSkillScope] = useState<ExtensionScope>('global');
  const [importSkillWsId, setImportSkillWsId] = useState('');
  const [importSkillFile, setImportSkillFile] = useState<{
    name: string;
    size: number;
    data_base64: string;
  } | null>(null);
  const [importSkillGithubUrl, setImportSkillGithubUrl] = useState('');
  const [importingSkill, setImportingSkill] = useState(false);
  const [skillDropActive, setSkillDropActive] = useState(false);
  const skillDropDepthRef = useRef(0);
  const skillZipInputRef = useRef<HTMLInputElement | null>(null);

  // ---- MCP state (All scopes grouped into collapsible Global + Project cards) ----
  const [allMcpServers, setAllMcpServers] = useState<MCPServerView[]>([]);
  const [loadingMcp, setLoadingMcp] = useState(false);
  const [mcpGroupExpanded, setMcpGroupExpanded] = useState<Record<string, boolean>>({
    global: true,
  });
  const [expandedMcpIds, setExpandedMcpIds] = useState<Record<string, boolean>>({});
  const [busyMcpId, setBusyMcpId] = useState<string | null>(null);
  const [showMcpDialog, setShowMcpDialog] = useState(false);
  const [editingMcpId, setEditingMcpId] = useState<string | null>(null);
  const [mcpDraft, setMcpDraft] = useState<{
    scope: ExtensionScope;
    workspace_id: string;
    name: string;
    description: string;
    transport: 'stdio' | 'http' | 'sse';
    command: string;
    argsText: string;
    envText: string;
    url: string;
    headersText: string;
    risk_level: RiskLevel;
    allowed_in_chat: boolean;
    enabled: boolean;
  }>({
    scope: 'global',
    workspace_id: '',
    name: '',
    description: '',
    transport: 'stdio',
    command: 'npx',
    argsText: '',
    envText: '',
    url: '',
    headersText: '',
    risk_level: 'L2',
    allowed_in_chat: false,
    enabled: true,
  });
  const [testingMcp, setTestingMcp] = useState(false);
  const [mcpTestResult, setMcpTestResult] = useState<MCPServerView | null>(null);
  const [savingMcp, setSavingMcp] = useState(false);

  // MCP Add modal mode ('form' | 'json') & JSON import state
  const [mcpDialogMode, setMcpDialogMode] = useState<'form' | 'json'>('form');
  const [importScope, setImportScope] = useState<ExtensionScope>('global');
  const [importWsId, setImportWsId] = useState('');
  const [importConflict, setImportConflict] = useState<'skip' | 'overwrite'>('skip');
  const [importJsonText, setImportJsonText] = useState('');
  const [importingMcp, setImportingMcp] = useState(false);
  const mcpJsonFileInputRef = useRef<HTMLInputElement | null>(null);

  // ---- Tools state (inline scope filter inside Tools tab only) ----
  const [toolsScopeValue, setToolsScopeValue] = useState<string>('global'); // 'global' or workspaceId
  const [toolsList, setToolsList] = useState<ToolMetadata[]>([]);
  const [toolsQuery, setToolsQuery] = useState('');
  const [loadingTools, setLoadingTools] = useState(false);

  // ---- Marketplace state (Source filter + Pagination + Explicit Project Picker) ----
  const [marketSources, setMarketSources] = useState<MarketSource[]>([]);
  const [marketItems, setMarketItems] = useState<MarketItem[]>([]);
  const [marketTotal, setMarketTotal] = useState(0);
  const [marketPage, setMarketPage] = useState(1);
  const [marketHasMore, setMarketHasMore] = useState(false);
  const [marketQueryInput, setMarketQueryInput] = useState('');
  const [debouncedMarketQuery, setDebouncedMarketQuery] = useState('');
  const [marketKind, setMarketKind] = useState<'' | 'skill' | 'mcp'>('');
  const [marketSourceFilter, setMarketSourceFilter] = useState<string>('');
  const [loadingMarket, setLoadingMarket] = useState(false);
  const [installingItemKey, setInstallingItemKey] = useState<string | null>(null);
  const [projectPickerItem, setProjectPickerItem] = useState<MarketItem | null>(null);

  // Installed snapshots across global + all projects for market badges & project picker
  const [installedGlobalSkills, setInstalledGlobalSkills] = useState<SkillRecord[]>([]);
  const [installedGlobalMcp, setInstalledGlobalMcp] = useState<MCPServerView[]>([]);
  const [installedWsSkillsMap, setInstalledWsSkillsMap] = useState<Record<string, SkillRecord[]>>(
    {}
  );
  const [installedWsMcpMap, setInstalledWsMcpMap] = useState<Record<string, MCPServerView[]>>({});

  const [showSourcesDialog, setShowSourcesDialog] = useState(false);
  const [newSourceName, setNewSourceName] = useState('');
  const [newSourceKind, setNewSourceKind] = useState<'http_json' | 'git_raw'>('http_json');
  const [newSourceUrl, setNewSourceUrl] = useState('');
  const [addingSource, setAddingSource] = useState(false);

  const workspaceMap = useMemo(() => {
    const m = new Map<string, string>();
    for (const ws of workspaces) m.set(ws.id, ws.name);
    return m;
  }, [workspaces]);

  const envByName = useMemo(() => {
    const map = new Map<string, RuntimeBinaryStatus>();
    for (const item of envStatus) map.set(item.name, item);
    return map;
  }, [envStatus]);

  // Debounce market search query and reset page to 1
  useEffect(() => {
    const timer = window.setTimeout(() => {
      setDebouncedMarketQuery(marketQueryInput.trim());
      setMarketPage(1);
    }, 240);
    return () => window.clearTimeout(timer);
  }, [marketQueryInput]);

  const loadEnv = useCallback(async () => {
    try {
      const list = await owlApi.probeMCPEnv();
      setEnvStatus(list);
    } catch {
      // ignore if offline
    }
  }, []);

  const loadAllSkills = useCallback(async () => {
    setLoadingSkills(true);
    try {
      const [gList, ...wsLists] = await Promise.all([
        owlApi.listSkills({ scope: 'global' }),
        ...workspaces.map((ws) =>
          owlApi
            .listSkills({ scope: 'workspace', workspace_id: ws.id })
            .catch(() => [] as SkillRecord[])
        ),
      ]);
      const byWs: Record<string, SkillRecord[]> = {};
      workspaces.forEach((ws, idx) => {
        byWs[ws.id] = wsLists[idx] ?? [];
      });
      setGlobalSkills(gList);
      setWsSkillsById(byWs);
      setInstalledGlobalSkills(gList);
      setInstalledWsSkillsMap(byWs);

      // Auto-expand any project group that has skills on first load (never overwrite manual toggles).
      setSkillGroupExpanded((prev) => {
        const next = { ...prev };
        if (next.global === undefined) next.global = true;
        for (const ws of workspaces) {
          if (next[ws.id] === undefined) {
            next[ws.id] = (byWs[ws.id]?.length ?? 0) > 0;
          }
        }
        return next;
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.unknownError'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setLoadingSkills(false);
    }
  }, [workspaces, pushToast, t]);

  const loadAllMcpServers = useCallback(async () => {
    setLoadingMcp(true);
    try {
      const list = await owlApi.listMCPServers({});
      setAllMcpServers(list);

      const gMcp = list.filter((s) => s.scope === 'global');
      const wsMap: Record<string, MCPServerView[]> = {};
      for (const ws of workspaces) wsMap[ws.id] = [];
      for (const srv of list) {
        if (srv.scope === 'workspace' && srv.workspace_id) {
          if (!wsMap[srv.workspace_id]) wsMap[srv.workspace_id] = [];
          wsMap[srv.workspace_id].push(srv);
        }
      }
      setInstalledGlobalMcp(gMcp);
      setInstalledWsMcpMap(wsMap);

      setMcpGroupExpanded((prev) => {
        const next = { ...prev };
        if (next.global === undefined) next.global = true;
        for (const ws of workspaces) {
          if (next[ws.id] === undefined) {
            next[ws.id] = (wsMap[ws.id]?.length ?? 0) > 0;
          }
        }
        return next;
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.unknownError'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setLoadingMcp(false);
    }
  }, [workspaces, pushToast, t]);

  const loadTools = useCallback(async () => {
    setLoadingTools(true);
    try {
      const isGlobal = toolsScopeValue === 'global';
      const list = await owlApi.listTools({
        scope: isGlobal ? 'global' : 'workspace',
        workspace_id: isGlobal ? undefined : toolsScopeValue,
      });
      setToolsList(list);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.unknownError'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setLoadingTools(false);
    }
  }, [toolsScopeValue, pushToast, t]);

  const loadInstalledSnapshots = useCallback(async () => {
    const [gSkills, allMcp, ...wsSkillLists] = await Promise.all([
      owlApi.listSkills({ scope: 'global' }).catch(() => [] as SkillRecord[]),
      owlApi.listMCPServers({}).catch(() => [] as MCPServerView[]),
      ...workspaces.map((ws) =>
        owlApi
          .listSkills({ scope: 'workspace', workspace_id: ws.id })
          .catch(() => [] as SkillRecord[])
      ),
    ]);
    const wsSkills: Record<string, SkillRecord[]> = {};
    workspaces.forEach((ws, idx) => {
      wsSkills[ws.id] = wsSkillLists[idx] ?? [];
    });
    const wsMcp: Record<string, MCPServerView[]> = {};
    for (const ws of workspaces) wsMcp[ws.id] = [];
    const gMcp: MCPServerView[] = [];
    for (const srv of allMcp) {
      if (srv.scope === 'global') gMcp.push(srv);
      else if (srv.workspace_id) {
        if (!wsMcp[srv.workspace_id]) wsMcp[srv.workspace_id] = [];
        wsMcp[srv.workspace_id].push(srv);
      }
    }
    setInstalledGlobalSkills(gSkills);
    setInstalledGlobalMcp(gMcp);
    setInstalledWsSkillsMap(wsSkills);
    setInstalledWsMcpMap(wsMcp);
  }, [workspaces]);

  const loadMarket = useCallback(async () => {
    setLoadingMarket(true);
    try {
      const [sources, pageRes] = await Promise.all([
        owlApi.listMarketSources(),
        owlApi.searchMarketPage({
          q: debouncedMarketQuery || undefined,
          kind: marketKind,
          source_id: marketSourceFilter || undefined,
          page: marketPage,
          page_size: MARKET_PAGE_SIZE,
        }),
      ]);
      setMarketSources(sources);
      // If active source filter was removed (e.g. market plugin disabled), reset filter to All.
      if (marketSourceFilter && !sources.some((s) => s.id === marketSourceFilter)) {
        setMarketSourceFilter('');
        setMarketPage(1);
        return;
      }
      setMarketItems(pageRes.items);
      setMarketTotal(pageRes.total);
      setMarketHasMore(pageRes.has_more);
      void loadInstalledSnapshots();
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.unknownError'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setLoadingMarket(false);
    }
  }, [
    debouncedMarketQuery,
    marketKind,
    marketSourceFilter,
    marketPage,
    loadInstalledSnapshots,
    pushToast,
    t,
  ]);

  useEffect(() => {
    void loadEnv();
    void owlApi
      .listMarketSources()
      .then(setMarketSources)
      .catch(() => {});
  }, [loadEnv, marketRevision]);

  useEffect(() => {
    if (tab === 'skills') {
      void loadAllSkills();
    } else if (tab === 'mcp') {
      void loadAllMcpServers();
    } else if (tab === 'tools') {
      void loadTools();
    } else if (tab === 'market') {
      void loadMarket();
    }
  }, [tab, loadAllSkills, loadAllMcpServers, loadTools, loadMarket, marketRevision]);

  // Reset Tools scope filter if selected workspace was deleted
  useEffect(() => {
    if (toolsScopeValue !== 'global' && !workspaces.some((w) => w.id === toolsScopeValue)) {
      setToolsScopeValue('global');
    }
  }, [workspaces, toolsScopeValue]);

  const handleRefreshCurrent = () => {
    void loadEnv();
    if (tab === 'skills') void loadAllSkills();
    else if (tab === 'mcp') void loadAllMcpServers();
    else if (tab === 'tools') void loadTools();
    else void loadMarket();
  };

  // ---- Skill handlers ----
  const openImportSkillDialogFor = (targetScope: ExtensionScope, targetWsId?: string) => {
    setImportSkillScope(targetScope);
    setImportSkillWsId(targetScope === 'workspace' ? targetWsId || workspaces[0]?.id || '' : '');
    setImportSkillMode('zip');
    setImportSkillFile(null);
    setImportSkillGithubUrl('');
    setShowImportSkillDialog(true);
  };

  const encodeBytesBase64 = (bytes: Uint8Array): string => {
    let binary = '';
    const chunkSize = 0x8000;
    for (let i = 0; i < bytes.length; i += chunkSize) {
      binary += String.fromCharCode(...bytes.subarray(i, i + chunkSize));
    }
    return btoa(binary);
  };

  const handlePickSkillArchive = useCallback(
    async (file: File | null | undefined) => {
      if (!file) return;
      if (file.size > 25 * 1024 * 1024) {
        pushToast({
          level: 'error',
          title: t('skillsTools.importSkillFailed'),
          description: t('skillsTools.importSkillTooLarge'),
        });
        return;
      }
      const buf = await file.arrayBuffer();
      setImportSkillFile({
        name: file.name,
        size: file.size,
        data_base64: encodeBytesBase64(new Uint8Array(buf)),
      });
    },
    [pushToast, t]
  );

  // Consume Wails v3 native OS drag-and-drop events when the Skill ZIP import dialog is open
  useEffect(() => {
    if (
      activeAppView !== 'skills' ||
      !showImportSkillDialog ||
      importSkillMode !== 'zip' ||
      pendingDroppedFiles.length === 0
    ) {
      return;
    }
    const items = consumePendingDroppedFiles();
    if (items.length === 0) return;

    skillDropDepthRef.current = 0;
    setSkillDropActive(false);

    const filesOnly = items.filter((it) => !it.is_dir);
    if (filesOnly.length === 0) {
      pushToast({
        level: 'error',
        title: t('skillsTools.importSkillFailed'),
        description: t('skillsTools.importSkillDropHint'),
      });
      return;
    }

    const preferred =
      filesOnly.find((it) => /\.(zip|md)$/i.test(it.name || it.path)) ?? filesOnly[0];

    void (async () => {
      try {
        const resp = await fetch(owlApi.attachmentFileUrl(preferred.path));
        if (!resp.ok) {
          throw new Error(`HTTP ${resp.status}`);
        }
        const buf = await resp.arrayBuffer();
        if (buf.byteLength > 25 * 1024 * 1024) {
          pushToast({
            level: 'error',
            title: t('skillsTools.importSkillFailed'),
            description: t('skillsTools.importSkillTooLarge'),
          });
          return;
        }
        setImportSkillFile({
          name: preferred.name || preferred.path.split(/[\\/]/).pop() || 'skill.zip',
          size: buf.byteLength,
          data_base64: encodeBytesBase64(new Uint8Array(buf)),
        });
      } catch (err) {
        pushToast({
          level: 'error',
          title: t('skillsTools.importSkillFailed'),
          description: err instanceof Error ? err.message : String(err),
        });
      }
    })();
  }, [
    activeAppView,
    showImportSkillDialog,
    importSkillMode,
    pendingDroppedFiles,
    consumePendingDroppedFiles,
    pushToast,
    t,
  ]);

  const handleImportSkillSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (importSkillScope === 'workspace' && !importSkillWsId) return;
    setImportingSkill(true);
    try {
      const res =
        importSkillMode === 'zip'
          ? await owlApi.importSkillZip({
              scope: importSkillScope,
              workspace_id: importSkillScope === 'workspace' ? importSkillWsId : undefined,
              filename: importSkillFile?.name ?? 'skill.zip',
              data_base64: importSkillFile?.data_base64 ?? '',
            })
          : await owlApi.importSkillGitHub({
              scope: importSkillScope,
              workspace_id: importSkillScope === 'workspace' ? importSkillWsId : undefined,
              url: importSkillGithubUrl.trim(),
            });

      setShowImportSkillDialog(false);
      setSkillGroupExpanded((prev) => ({
        ...prev,
        [importSkillScope === 'global' ? 'global' : importSkillWsId]: true,
      }));
      await loadAllSkills();
      if (res.imported.length > 0) {
        await handleSelectSkill(res.imported[0]);
      }
      pushToast({
        level: 'success',
        title: t('skillsTools.importSkillSuccess', { count: res.imported.length }),
        description: res.imported.map((s) => s.key).join(', '),
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('skillsTools.importSkillFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setImportingSkill(false);
    }
  };

  const handleSelectSkill = async (rec: SkillRecord) => {
    try {
      const full = await owlApi.getSkill(rec.key, {
        scope: rec.scope,
        workspace_id: rec.workspace_id,
      });
      setSelectedSkill(full);
      setSkillEditorContent(full.content ?? '');
      setSkillDirty(false);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.unknownError'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleSaveSelectedSkill = async () => {
    if (!selectedSkill) return;
    setSavingSkill(true);
    try {
      const updated = await owlApi.saveSkill({
        key: selectedSkill.key,
        scope: selectedSkill.scope,
        workspace_id: selectedSkill.workspace_id,
        content: skillEditorContent,
      });
      setSelectedSkill(updated);
      setSkillEditorContent(updated.content ?? skillEditorContent);
      setSkillDirty(false);
      await loadAllSkills();
      pushToast({ level: 'success', title: t('skillsTools.skillSaved') });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setSavingSkill(false);
    }
  };

  const handleToggleSkill = async (rec: SkillRecord, enabled: boolean) => {
    try {
      await owlApi.setSkillEnabled(rec.key, {
        scope: rec.scope,
        workspace_id: rec.workspace_id,
        enabled,
      });
      if (rec.scope === 'global') {
        setGlobalSkills((prev) =>
          prev.map((s) => (s.key === rec.key ? { ...s, enabled } : s))
        );
      } else if (rec.workspace_id) {
        const wsId = rec.workspace_id;
        setWsSkillsById((prev) => ({
          ...prev,
          [wsId]: (prev[wsId] ?? []).map((s) => (s.key === rec.key ? { ...s, enabled } : s)),
        }));
      }
      if (selectedSkill && skillIdentity(selectedSkill) === skillIdentity(rec)) {
        setSelectedSkill((prev) => (prev ? { ...prev, enabled } : null));
      }
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const confirmDeleteSkill = (rec: SkillRecord) => {
    openModal({
      title: t('common.delete'),
      body: t('skillsTools.skillDeleteConfirm', { name: rec.name || rec.key }),
      confirmLabel: t('common.delete'),
      cancelLabel: t('common.cancel'),
      danger: true,
      onConfirm: () => {
        void owlApi
          .deleteSkill(rec.key, { scope: rec.scope, workspace_id: rec.workspace_id })
          .then(async () => {
            if (selectedSkill && skillIdentity(selectedSkill) === skillIdentity(rec)) {
              setSelectedSkill(null);
            }
            await loadAllSkills();
            pushToast({ level: 'info', title: t('skillsTools.skillDeleted') });
          })
          .catch((err) => {
            pushToast({
              level: 'error',
              title: t('toasts.configFailed'),
              description: err instanceof Error ? err.message : String(err),
            });
          });
      },
    });
  };

  // ---- MCP handlers ----
  const openAddMcpDialogFor = (targetScope: ExtensionScope = 'global', targetWsId?: string) => {
    const resolvedWsId = targetScope === 'workspace' ? targetWsId || workspaces[0]?.id || '' : '';
    setEditingMcpId(null);
    setMcpDialogMode('form');
    setMcpTestResult(null);
    setMcpDraft({
      scope: targetScope,
      workspace_id: resolvedWsId,
      name: '',
      description: '',
      transport: 'sse',
      command: '',
      argsText: '',
      envText: '',
      url: '',
      headersText: '',
      risk_level: 'L1',
      allowed_in_chat: true,
      enabled: true,
    });
    setImportScope(targetScope);
    setImportWsId(resolvedWsId);
    setImportConflict('skip');
    setImportJsonText('');
    setShowMcpDialog(true);
  };

  const openEditMcpDialog = (srv: MCPServerView) => {
    setEditingMcpId(srv.id);
    setMcpDialogMode('form');
    setMcpTestResult(null);
    setMcpDraft({
      scope: srv.scope,
      workspace_id: srv.workspace_id ?? '',
      name: srv.name,
      description: srv.description ?? '',
      transport: srv.transport,
      command: srv.command ?? '',
      argsText: (srv.args ?? []).join('\n'),
      envText: formatKeyValueLines(srv.env, '='),
      url: srv.url ?? '',
      headersText: formatKeyValueLines(srv.headers, ':'),
      risk_level: srv.risk_level ?? 'L2',
      allowed_in_chat: Boolean(srv.allowed_in_chat),
      enabled: srv.enabled,
    });
    setShowMcpDialog(true);
  };

  const buildMcpConfigFromDraft = (): MCPServerConfig => ({
    id: editingMcpId ?? undefined,
    scope: mcpDraft.scope,
    workspace_id: mcpDraft.scope === 'workspace' ? mcpDraft.workspace_id : undefined,
    name: mcpDraft.name.trim(),
    description: mcpDraft.description.trim(),
    transport: mcpDraft.transport,
    command: mcpDraft.transport === 'stdio' ? mcpDraft.command.trim() : '',
    args: mcpDraft.transport === 'stdio' ? parseArgsInput(mcpDraft.argsText) : [],
    env: mcpDraft.transport === 'stdio' ? parseKeyValueLines(mcpDraft.envText, '=') : {},
    url: mcpDraft.transport !== 'stdio' ? mcpDraft.url.trim() : '',
    headers: mcpDraft.transport !== 'stdio' ? parseKeyValueLines(mcpDraft.headersText, ':') : {},
    risk_level: mcpDraft.risk_level,
    allowed_in_chat: mcpDraft.scope === 'global' ? mcpDraft.allowed_in_chat : false,
    enabled: mcpDraft.enabled,
  });

  const handleTestMcpDraft = async () => {
    setTestingMcp(true);
    setMcpTestResult(null);
    try {
      const res = await owlApi.testMCPServer(buildMcpConfigFromDraft());
      setMcpTestResult(res);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('skillsTools.mcpStatusError'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setTestingMcp(false);
    }
  };

  const handleSaveMcp = async (e: React.FormEvent) => {
    e.preventDefault();
    setSavingMcp(true);
    try {
      const cfg = buildMcpConfigFromDraft();
      if (editingMcpId) {
        await owlApi.updateMCPServer(editingMcpId, cfg);
      } else {
        await owlApi.createMCPServer(cfg);
      }
      setShowMcpDialog(false);
      setMcpGroupExpanded((prev) => ({
        ...prev,
        [cfg.scope === 'global' ? 'global' : cfg.workspace_id || '']: true,
      }));
      await loadAllMcpServers();
      pushToast({ level: 'success', title: t('skillsTools.mcpSaved') });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setSavingMcp(false);
    }
  };

  const importPreview = useMemo(() => previewStandardMCPJson(importJsonText), [importJsonText]);

  const handleMcpJsonFilePicked = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;
    try {
      const text = await file.text();
      setImportJsonText(text);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.unknownError'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const handleImportMcpJson = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!importJsonText.trim() || importPreview.error || importPreview.items.length === 0) return;
    if (importScope === 'workspace' && !importWsId) return;
    setImportingMcp(true);
    try {
      const res = await owlApi.importMCPServers({
        raw_json: importJsonText,
        scope: importScope,
        workspace_id: importScope === 'workspace' ? importWsId : undefined,
        conflict_strategy: importConflict,
        auto_connect: true,
      });
      setShowMcpDialog(false);
      setMcpGroupExpanded((prev) => ({
        ...prev,
        [importScope === 'global' ? 'global' : importWsId]: true,
      }));
      await loadAllMcpServers();
      pushToast({
        level: 'success',
        title: t('skillsTools.mcpImportSuccess', {
          created: res.created.length,
          updated: res.updated.length,
          skipped: res.skipped.length,
        }),
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setImportingMcp(false);
    }
  };

  const handleToggleMcp = async (srv: MCPServerView, enabled: boolean) => {
    setBusyMcpId(srv.id);
    try {
      const updated = await owlApi.setMCPServerEnabled(srv.id, enabled);
      setAllMcpServers((prev) => prev.map((item) => (item.id === srv.id ? updated : item)));
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setBusyMcpId(null);
    }
  };

  const handleReconnectMcp = async (srv: MCPServerView) => {
    if (!srv.enabled) {
      pushToast({
        level: 'warn',
        title: t('skillsTools.mcpEnableFirstHint'),
      });
      return;
    }
    setBusyMcpId(srv.id);
    try {
      const updated = await owlApi.connectMCPServer(srv.id);
      setAllMcpServers((prev) => prev.map((item) => (item.id === srv.id ? updated : item)));
      if (updated.status === 'connected') {
        pushToast({
          level: 'success',
          title: t('skillsTools.mcpTestPassed', { count: updated.tool_count }),
        });
      }
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('skillsTools.mcpStatusError'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setBusyMcpId(null);
    }
  };

  const confirmDeleteMcp = (srv: MCPServerView) => {
    openModal({
      title: t('common.delete'),
      body: t('skillsTools.mcpDeleteConfirm', { name: srv.name }),
      confirmLabel: t('common.delete'),
      cancelLabel: t('common.cancel'),
      danger: true,
      onConfirm: () => {
        void owlApi
          .deleteMCPServer(srv.id)
          .then(async () => {
            await loadAllMcpServers();
            pushToast({ level: 'info', title: t('skillsTools.mcpDeleted') });
          })
          .catch((err) => {
            pushToast({
              level: 'error',
              title: t('toasts.configFailed'),
              description: err instanceof Error ? err.message : String(err),
            });
          });
      },
    });
  };

  // ---- Tools handlers ----
  const handleToggleTool = async (tool: ToolMetadata, enabled: boolean) => {
    const isGlobal = toolsScopeValue === 'global';
    try {
      await owlApi.setToolEnabled(tool.name, {
        scope: isGlobal ? 'global' : 'workspace',
        workspace_id: isGlobal ? undefined : toolsScopeValue,
        enabled,
      });
      setToolsList((prev) =>
        prev.map((item) => (item.name === tool.name ? { ...item, enabled } : item))
      );
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const groupedTools = useMemo(() => {
    const q = toolsQuery.trim().toLowerCase();
    const filtered = !q
      ? toolsList
      : toolsList.filter(
          (item) =>
            item.name.toLowerCase().includes(q) ||
            item.description.toLowerCase().includes(q) ||
            item.source_name.toLowerCase().includes(q)
        );
    const groups = new Map<string, ToolMetadata[]>();
    for (const item of filtered) {
      const cat = item.category || 'builtin';
      const arr = groups.get(cat) ?? [];
      arr.push(item);
      groups.set(cat, arr);
    }
    return Array.from(groups.entries());
  }, [toolsList, toolsQuery]);

  // ---- Grouped MCP servers ----
  const mcpGroups = useMemo(() => {
    const globalList = allMcpServers.filter((s) => s.scope === 'global');
    const byWs = new Map<string, MCPServerView[]>();
    for (const ws of workspaces) byWs.set(ws.id, []);
    for (const srv of allMcpServers) {
      if (srv.scope === 'workspace' && srv.workspace_id) {
        const arr = byWs.get(srv.workspace_id) ?? [];
        arr.push(srv);
        byWs.set(srv.workspace_id, arr);
      }
    }
    return {
      globalList,
      workspaceGroups: workspaces.map((ws) => ({
        workspace: ws,
        servers: byWs.get(ws.id) ?? [],
      })),
    };
  }, [allMcpServers, workspaces]);

  const totalSkillsCount = useMemo(() => {
    let n = globalSkills.length;
    for (const ws of workspaces) {
      n += wsSkillsById[ws.id]?.length ?? 0;
    }
    return n;
  }, [globalSkills, wsSkillsById, workspaces]);

  // ---- Market helpers & handlers ----
  const formatSourceLabel = (sourceId?: string): string => {
    const id = (sourceId || '').trim();
    if (!id) return t('skillsTools.provenanceManual');
    if (id === 'builtin-oss' || id === 'builtin-default') return t('skillsTools.provenanceBuiltinMarket');
    const found = marketSources.find((s) => s.id === id);
    return found?.name || id;
  };

  const findInstalledForMarketItem = useCallback(
    (item: MarketItem, targetScope: ExtensionScope, targetWsId?: string): { version?: string } | null => {
      if (item.kind === 'skill') {
        const list =
          targetScope === 'global'
            ? installedGlobalSkills
            : targetWsId
            ? installedWsSkillsMap[targetWsId] ?? []
            : [];
        const slug = (item.skill_template?.slug || item.name || '').toLowerCase();
        const match = list.find(
          (sk) =>
            (sk.source_item_id && sk.source_item_id === item.id) ||
            (slug && sk.key.toLowerCase() === slug)
        );
        return match ? { version: match.version } : null;
      }
      const list =
        targetScope === 'global'
          ? installedGlobalMcp
          : targetWsId
          ? installedWsMcpMap[targetWsId] ?? []
          : [];
      const tplName = (item.mcp_template?.name || item.name || '').trim().toLowerCase();
      const match = list.find(
        (srv) =>
          (srv.source_item_id && srv.source_item_id === item.id) ||
          (tplName && srv.name.trim().toLowerCase() === tplName)
      );
      return match ? { version: match.version } : null;
    },
    [installedGlobalSkills, installedGlobalMcp, installedWsSkillsMap, installedWsMcpMap]
  );

  const countInstalledProjectsForItem = useCallback(
    (item: MarketItem): number => {
      let count = 0;
      for (const ws of workspaces) {
        if (findInstalledForMarketItem(item, 'workspace', ws.id)) count++;
      }
      return count;
    },
    [workspaces, findInstalledForMarketItem]
  );

  const handleInstallMarketItem = async (
    item: MarketItem,
    targetScope: ExtensionScope,
    targetWsId?: string,
    forceUpdate = false
  ) => {
    const busyKey = `${item.id}:${targetScope}:${targetWsId || ''}`;
    setInstallingItemKey(busyKey);
    try {
      const res = await owlApi.installMarketItem({
        item_id: item.id,
        scope: targetScope,
        workspace_id: targetScope === 'workspace' ? targetWsId : undefined,
        force_update: forceUpdate,
      });
      await loadInstalledSnapshots();
      const scopeLabel =
        targetScope === 'global'
          ? t('common.global')
          : `${t('common.project')} ${workspaces.find((w) => w.id === targetWsId)?.name ?? ''}`;
      pushToast({
        level: 'success',
        title: res.updated
          ? t('skillsTools.marketUpdated', {
              name: item.display_name || item.name,
              version: item.version || '1.0.0',
            })
          : t('skillsTools.marketInstalled', {
              name: item.display_name || item.name,
              scope: scopeLabel,
            }),
      });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setInstallingItemKey(null);
    }
  };

  const handleAddMarketSource = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!newSourceName.trim() || !newSourceUrl.trim()) return;
    setAddingSource(true);
    try {
      await owlApi.addMarketSource({
        name: newSourceName.trim(),
        kind: newSourceKind,
        url: newSourceUrl.trim(),
      });
      setNewSourceName('');
      setNewSourceUrl('');
      setMarketPage(1);
      await loadMarket();
      pushToast({ level: 'success', title: t('skillsTools.marketSourceAdded') });
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setAddingSource(false);
    }
  };

  const handleRemoveMarketSource = async (id: string) => {
    try {
      await owlApi.removeMarketSource(id);
      if (marketSourceFilter === id) {
        setMarketSourceFilter('');
      }
      setMarketPage(1);
      await loadMarket();
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const categoryLabel = (cat: string): string => {
    switch (cat) {
      case 'builtin':
        return t('skillsTools.toolCategoryBuiltin');
      case 'mcp':
        return t('skillsTools.toolCategoryMcp');
      case 'skill':
        return t('skillsTools.toolCategorySkill');
      case 'subagent':
        return t('skillsTools.toolCategorySubagent');
      default:
        return t('skillsTools.toolCategoryPlugin');
    }
  };

  const riskLabel = (
    risk: RiskLevel
  ): { label: string; variant: 'secondary' | 'warning' | 'destructive' } => {
    if (risk === 'L1') return { label: t('approval.riskReadOnly'), variant: 'secondary' };
    if (risk === 'L3') return { label: t('approval.riskHighRisk'), variant: 'destructive' };
    return { label: t('approval.riskWorkspaceEdit'), variant: 'warning' };
  };

  const mcpCommandBin = useMemo(() => {
    if (mcpDraft.transport !== 'stdio') return null;
    const bin = mcpDraft.command.trim().split(/\s+/)[0];
    if (!bin) return null;
    const status = envByName.get(bin);
    if (status && !status.available) return status;
    return null;
  }, [mcpDraft.transport, mcpDraft.command, envByName]);

  const tabItems: Array<{ id: SubTab; label: string; icon: React.ReactNode }> = [
    { id: 'skills', label: t('skillsTools.tabSkills'), icon: <Sparkles className="h-3.5 w-3.5" /> },
    { id: 'mcp', label: t('skillsTools.tabMcp'), icon: <Plug className="h-3.5 w-3.5" /> },
    { id: 'tools', label: t('skillsTools.tabTools'), icon: <Wrench className="h-3.5 w-3.5" /> },
    { id: 'market', label: t('skillsTools.tabMarket'), icon: <Store className="h-3.5 w-3.5" /> },
  ];

  const keyEnvBins = ['node', 'npx', 'uvx', 'python3', 'git'];
  const marketTotalPages = Math.max(1, Math.ceil(marketTotal / MARKET_PAGE_SIZE));

  const renderSkillCard = (sk: SkillRecord) => {
    const active = selectedSkill ? skillIdentity(selectedSkill) === skillIdentity(sk) : false;
    return (
      <div
        key={skillIdentity(sk)}
        onClick={() => void handleSelectSkill(sk)}
        className={`px-3 py-2.5 cursor-pointer transition-colors space-y-1.5 ${
          active ? 'bg-active' : 'bg-elevated/35 hover:bg-hover/65'
        }`}
      >
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-1.5 min-w-0">
            <BookOpen className="h-3.5 w-3.5 text-ink-muted shrink-0" />
            <span className="text-xs font-medium text-ink truncate">{sk.name || sk.key}</span>
          </div>
          <div className="flex items-center gap-1.5 shrink-0" onClick={(e) => e.stopPropagation()}>
            <Switch
              checked={sk.enabled}
              onCheckedChange={(checked) => void handleToggleSkill(sk, checked)}
            />
          </div>
        </div>
        <p className="text-[11px] text-ink-secondary line-clamp-2 leading-relaxed">
          {sk.description || sk.key}
        </p>
        <div className="flex flex-wrap items-center gap-1 pt-0.5">
          <Badge variant="secondary" className="text-[10px]">
            {formatSourceLabel(sk.source_id)}
          </Badge>
          {sk.version && (
            <Badge variant="secondary" className="text-[10px] font-mono">
              v{sk.version}
            </Badge>
          )}
          <span className="font-mono text-[10px] text-ink-muted truncate max-w-[110px]">
            /{sk.key}
          </span>
          {sk.scripts && sk.scripts.length > 0 && (
            <Badge variant="secondary" className="text-[10px] font-mono">
              {t('details.capabilitiesScriptsCount', { count: sk.scripts.length })}
            </Badge>
          )}
        </div>
      </div>
    );
  };

  const renderMcpServerCard = (srv: MCPServerView) => {
    const expanded = Boolean(expandedMcpIds[srv.id]);
    const busy = busyMcpId === srv.id;
    const statusColor =
      srv.status === 'connected'
        ? 'bg-emerald-500'
        : srv.status === 'connecting'
        ? 'bg-amber-400 animate-pulse'
        : srv.status === 'error'
        ? 'bg-rose-500'
        : 'bg-zinc-500';
    const statusLabel =
      srv.status === 'connected'
        ? t('skillsTools.mcpStatusConnected')
        : srv.status === 'connecting'
        ? t('skillsTools.mcpStatusConnecting')
        : srv.status === 'error'
        ? t('skillsTools.mcpStatusError')
        : t('skillsTools.mcpStatusDisconnected');
    const readOnly = srv.source_kind === 'workspace_dot_owl';

    return (
      <div key={srv.id} className="bg-elevated/30">
        <div className="px-4 py-3.5 flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0 flex-1 space-y-1.5">
            <div className="flex flex-wrap items-center gap-2">
              <span className={`h-2 w-2 rounded-full ${statusColor}`} />
              <Server className="h-3.5 w-3.5 text-ink-muted" />
              <span className="text-sm font-semibold text-ink">{srv.name}</span>
              <Badge variant="secondary" className="font-mono text-[10px]">
                {srv.transport}
              </Badge>
              <Badge variant="secondary" className="text-[10px]">
                {formatSourceLabel(srv.source_id)}
              </Badge>
              {srv.version && (
                <Badge variant="secondary" className="font-mono text-[10px]">
                  v{srv.version}
                </Badge>
              )}
              <span className="text-xs text-ink-muted">{statusLabel}</span>
              {srv.tool_count > 0 && (
                <Badge variant="success" className="text-[10px] font-mono">
                  {t('details.capabilitiesToolsCount', { count: srv.tool_count })}
                </Badge>
              )}
            </div>

            {srv.description && <p className="text-xs text-ink-secondary">{srv.description}</p>}

            <p className="font-mono text-xs text-ink-muted truncate">
              {srv.transport === 'stdio'
                ? `${srv.command || ''} ${(srv.args ?? []).join(' ')}`
                : srv.url}
            </p>

            {srv.last_error && (
              <div className="flex items-start gap-1.5 rounded-lg border border-rose-500/30 bg-rose-500/10 px-2.5 py-1.5 text-xs text-rose-400">
                <XCircle className="h-3.5 w-3.5 shrink-0 mt-0.5" />
                <span className="break-all">{srv.last_error}</span>
              </div>
            )}
          </div>

          <div className="flex items-center gap-1.5 shrink-0">
            <Button
              variant="secondary"
              size="sm"
              disabled={busy || !srv.enabled}
              title={!srv.enabled ? t('skillsTools.mcpEnableFirstHint') : t('skillsTools.mcpConnect')}
              onClick={() => void handleReconnectMcp(srv)}
            >
              {busy ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
              ) : (
                <PlugZap className="h-3.5 w-3.5" />
              )}
              <span>{t('skillsTools.mcpConnect')}</span>
            </Button>

            {!readOnly && (
              <>
                <Button
                  variant="ghost"
                  size="icon"
                  onClick={() => openEditMcpDialog(srv)}
                  title={t('common.edit')}
                >
                  <Pencil className="h-3.5 w-3.5" />
                </Button>
                <Button
                  variant="ghost"
                  size="icon"
                  onClick={() => confirmDeleteMcp(srv)}
                  title={t('common.delete')}
                  className="text-ink-muted hover:text-rose-400"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </Button>
                <Switch
                  disabled={busy}
                  checked={srv.enabled}
                  onCheckedChange={(checked) => void handleToggleMcp(srv, checked)}
                />
              </>
            )}
          </div>
        </div>

        {srv.tools && srv.tools.length > 0 && (
          <div className="border-t border-hairline bg-panel/45">
            <button
              type="button"
              onClick={() =>
                setExpandedMcpIds((prev) => ({
                  ...prev,
                  [srv.id]: !prev[srv.id],
                }))
              }
              className="flex w-full items-center gap-1.5 px-4 py-2 text-xs text-ink-secondary hover:text-ink transition-colors"
            >
              {expanded ? (
                <ChevronDown className="h-3.5 w-3.5" />
              ) : (
                <ChevronRight className="h-3.5 w-3.5" />
              )}
              <span>
                {t('skillsTools.mcpDiscoveredTools', { count: srv.tools.length })}
              </span>
            </button>
            {expanded && (
              <div className="border-t border-hairline px-4 py-2.5 grid gap-2 sm:grid-cols-2">
                {srv.tools.map((tl) => (
                  <div
                    key={tl.registered_name || tl.name}
                    className="rounded-lg border border-hairline bg-canvas px-3 py-2 space-y-0.5"
                  >
                    <div className="font-mono text-xs font-medium text-ink truncate">
                      {tl.name}
                    </div>
                    {tl.description && (
                      <p className="text-[11px] text-ink-muted line-clamp-2">{tl.description}</p>
                    )}
                  </div>
                ))}
              </div>
            )}
          </div>
        )}
      </div>
    );
  };

  return (
    <div className="flex flex-1 min-w-0 flex-col bg-canvas overflow-hidden">
      {/* Hidden .json file input for MCP JSON Import */}
      <input
        ref={mcpJsonFileInputRef}
        type="file"
        accept=".json,application/json"
        className="hidden"
        onChange={(e) => void handleMcpJsonFilePicked(e)}
      />

      {/* Unified Clean Header (No top-level scope toggle — Option A collapsible groups) */}
      <header className="shrink-0 border-b border-hairline bg-panel/50 px-6 py-4 space-y-3.5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-3">
            <div className="flex h-9 w-9 items-center justify-center rounded-xl border border-hairline bg-elevated text-ink">
              <Blocks className="h-4.5 w-4.5" />
            </div>
            <div>
              <h1 className="text-base font-semibold text-ink">{t('skillsTools.title')}</h1>
              <p className="text-xs text-ink-muted">{t('skillsTools.subtitle')}</p>
            </div>
          </div>

          <Button variant="secondary" size="sm" onClick={handleRefreshCurrent}>
            <RefreshCw className="h-3.5 w-3.5" />
            <span>{t('common.refresh')}</span>
          </Button>
        </div>

        {/* Sub-Tabs + Local Runtime Readiness Strip */}
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="inline-flex items-center gap-1 rounded-xl border border-hairline bg-rail p-1">
            {tabItems.map((item) => {
              const active = tab === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => setTab(item.id)}
                  className={`inline-flex items-center gap-1.5 rounded-lg border px-3.5 py-1.5 text-xs font-medium transition-all ${
                    active
                      ? 'border-hairline-strong bg-elevated text-ink shadow-[0_2px_6px_rgba(0,0,0,0.12),0_1px_2px_rgba(0,0,0,0.06)]'
                      : 'border-transparent text-ink-secondary hover:text-ink hover:bg-hover/70'
                  }`}
                >
                  {item.icon}
                  <span>{item.label}</span>
                </button>
              );
            })}
          </div>

          {envStatus.length > 0 && (
            <div className="hidden lg:flex items-center gap-1.5 text-[11px] text-ink-muted">
              <Terminal className="h-3.5 w-3.5 shrink-0" />
              <span>{t('skillsTools.envCheckLabel')}:</span>
              {keyEnvBins.map((bin) => {
                const st = envByName.get(bin);
                if (!st) return null;
                return (
                  <span
                    key={bin}
                    title={st.available ? `${st.path} (${st.version || 'ok'})` : st.install_hint}
                    className={`inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 font-mono ${
                      st.available
                        ? 'owl-tag-success'
                        : 'border-hairline bg-panel text-ink-muted'
                    }`}
                  >
                    <span
                      className={`h-1.5 w-1.5 rounded-full ${
                        st.available ? 'bg-emerald-500' : 'bg-zinc-500'
                      }`}
                    />
                    {bin}
                  </span>
                );
              })}
            </div>
          )}
        </div>
      </header>

      {/* Main Tab Viewport */}
      <div className="flex-1 min-h-0 overflow-hidden flex flex-col">
        {/* TAB 1: COLLAPSIBLE GLOBAL + PROJECT PURE SKILL.md */}
        {tab === 'skills' && (
          <div className="owl-view-enter flex flex-1 min-h-0 overflow-hidden">
            {/* Left Collapsible Grouped Skill List */}
            <div className="w-[356px] shrink-0 border-r border-hairline flex flex-col bg-panel/30">
              <div className="flex items-center justify-between gap-2 border-b border-hairline px-4 py-3">
                <span className="text-xs font-medium text-ink-secondary">
                  {t('skillsTools.allSkillsCount', { count: totalSkillsCount })}
                </span>
                <Button size="sm" onClick={() => openImportSkillDialogFor('global')}>
                  <Upload className="h-3.5 w-3.5" />
                  <span>{t('skillsTools.importSkill')}</span>
                </Button>
              </div>

              <div className="flex-1 overflow-y-auto p-3 space-y-2.5">
                {loadingSkills ? (
                  <div className="flex items-center gap-2 p-4 text-xs text-ink-muted">
                    <Loader2 className="h-4 w-4 animate-spin" />
                    <span>{t('common.loading')}</span>
                  </div>
                ) : (
                  <>
                    {/* Global Skills Collapsible Card */}
                    <div className="rounded-xl border border-hairline bg-panel/60 overflow-hidden">
                      <div className="flex items-center justify-between gap-2 px-3 py-2 bg-panel/80">
                        <button
                          type="button"
                          onClick={() =>
                            setSkillGroupExpanded((prev) => ({ ...prev, global: !prev.global }))
                          }
                          className="flex flex-1 items-center gap-1.5 text-left min-w-0"
                        >
                          {skillGroupExpanded.global ? (
                            <ChevronDown className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
                          ) : (
                            <ChevronRight className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
                          )}
                          <Globe className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
                          <span className="text-xs font-semibold text-ink truncate">
                            {t('skillsTools.scopeGlobal')}
                          </span>
                          <Badge variant="secondary" className="text-[10px] font-mono">
                            {globalSkills.length}
                          </Badge>
                        </button>
                        <button
                          type="button"
                          onClick={() => openImportSkillDialogFor('global')}
                          title={t('skillsTools.importSkill')}
                          className="rounded-md p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors"
                        >
                          <Upload className="h-3.5 w-3.5" />
                        </button>
                      </div>
                      {skillGroupExpanded.global && (
                        <div className="owl-collapse-enter border-t border-hairline divide-y divide-hairline/70">
                          {globalSkills.length === 0 ? (
                            <div className="px-3 py-4 text-center space-y-2">
                              <p className="text-[11px] text-ink-muted">
                                {t('skillsTools.groupEmptySkills')}
                              </p>
                              <Button
                                size="sm"
                                variant="secondary"
                                onClick={() => setTab('market')}
                                className="h-7 text-xs"
                              >
                                <Store className="h-3 w-3" />
                                <span>{t('skillsTools.tabMarket')}</span>
                              </Button>
                            </div>
                          ) : (
                            globalSkills.map(renderSkillCard)
                          )}
                        </div>
                      )}
                    </div>

                    {/* Per-Project Skills Collapsible Cards */}
                    {workspaces.map((ws) => {
                      const list = wsSkillsById[ws.id] ?? [];
                      const isExpanded = Boolean(skillGroupExpanded[ws.id]);
                      return (
                        <div
                          key={ws.id}
                          className="rounded-xl border border-hairline bg-panel/60 overflow-hidden"
                        >
                          <div className="flex items-center justify-between gap-2 px-3 py-2 bg-panel/80">
                            <button
                              type="button"
                              onClick={() =>
                                setSkillGroupExpanded((prev) => ({
                                  ...prev,
                                  [ws.id]: !prev[ws.id],
                                }))
                              }
                              className="flex flex-1 items-center gap-1.5 text-left min-w-0"
                            >
                              {isExpanded ? (
                                <ChevronDown className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
                              ) : (
                                <ChevronRight className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
                              )}
                              <FolderOpen className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
                              <span className="text-xs font-semibold text-ink truncate">
                                {ws.name}
                              </span>
                              <Badge variant="secondary" className="text-[10px] font-mono">
                                {list.length}
                              </Badge>
                            </button>
                            <button
                              type="button"
                              onClick={() => openImportSkillDialogFor('workspace', ws.id)}
                              title={t('skillsTools.importSkill')}
                              className="rounded-md p-1 text-ink-muted hover:bg-hover hover:text-ink transition-colors"
                            >
                              <Upload className="h-3.5 w-3.5" />
                            </button>
                          </div>
                          {isExpanded && (
                            <div className="owl-collapse-enter border-t border-hairline divide-y divide-hairline/70">
                              {list.length === 0 ? (
                                <p className="px-3 py-3 text-center text-[11px] text-ink-muted">
                                  {t('skillsTools.groupEmptySkills')}
                                </p>
                              ) : (
                                list.map(renderSkillCard)
                              )}
                            </div>
                          )}
                        </div>
                      );
                    })}
                  </>
                )}
              </div>
            </div>

            {/* Right SKILL.md Live Editor */}
            <div className="flex-1 min-w-0 flex flex-col bg-canvas">
              {!selectedSkill ? (
                <div className="flex flex-1 flex-col items-center justify-center p-8 text-center space-y-2">
                  <FileCode2 className="h-8 w-8 text-ink-muted/60" />
                  <p className="text-sm text-ink-secondary">
                    {t('skillsTools.skillContentHint')}
                  </p>
                </div>
              ) : (
                <>
                  <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline px-5 py-3 bg-panel/40">
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <h2 className="text-sm font-semibold text-ink truncate">
                          {selectedSkill.name || selectedSkill.key}
                        </h2>
                        <Badge variant="secondary" className="text-[10px]">
                          {selectedSkill.scope === 'global'
                            ? t('common.global')
                            : workspaceMap.get(selectedSkill.workspace_id || '') ||
                              t('common.project')}
                        </Badge>
                        {selectedSkill.read_only && (
                          <Badge variant="warning" className="text-[10px]">
                            {t('common.readonly')}
                          </Badge>
                        )}
                      </div>
                      <p
                        className="font-mono text-[11px] text-ink-muted truncate mt-0.5"
                        title={selectedSkill.file_path}
                      >
                        {selectedSkill.file_path}
                      </p>
                    </div>

                    <div className="flex items-center gap-2">
                      {!selectedSkill.read_only && (
                        <>
                          <Button
                            variant="ghost"
                            size="sm"
                            onClick={() => confirmDeleteSkill(selectedSkill)}
                            className="text-rose-400 hover:text-rose-300"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                            <span>{t('common.delete')}</span>
                          </Button>
                          <Button
                            size="sm"
                            disabled={!skillDirty || savingSkill}
                            onClick={() => void handleSaveSelectedSkill()}
                          >
                            <Save className="h-3.5 w-3.5" />
                            <span>
                              {savingSkill ? t('common.saving') : t('common.save')}
                            </span>
                          </Button>
                        </>
                      )}
                    </div>
                  </div>

                  <div className="flex-1 min-h-0 flex flex-col p-5 gap-3 overflow-y-auto">
                    {selectedSkill.read_only && (
                      <div className="rounded-lg border border-hairline bg-panel px-3 py-2 text-xs text-ink-muted">
                        {t('skillsTools.skillReadOnlyHint')}
                      </div>
                    )}
                    <textarea
                      readOnly={selectedSkill.read_only}
                      value={skillEditorContent}
                      onChange={(e) => {
                        setSkillEditorContent(e.target.value);
                        setSkillDirty(true);
                      }}
                      className="owl-input flex-1 min-h-[340px] font-mono text-xs leading-relaxed resize-none"
                    />

                    {((selectedSkill.scripts && selectedSkill.scripts.length > 0) ||
                      (selectedSkill.references && selectedSkill.references.length > 0)) && (
                      <div className="grid gap-3 sm:grid-cols-2">
                        {selectedSkill.scripts && selectedSkill.scripts.length > 0 && (
                          <div className="rounded-xl border border-hairline bg-panel p-3 space-y-1.5">
                            <span className="text-xs font-medium text-ink">
                              {t('skillsTools.skillScripts')} ({selectedSkill.scripts.length})
                            </span>
                            <div className="space-y-1">
                              {selectedSkill.scripts.map((s) => (
                                <div key={s} className="font-mono text-xs text-ink-secondary">
                                  scripts/{s}
                                </div>
                              ))}
                            </div>
                          </div>
                        )}
                        {selectedSkill.references && selectedSkill.references.length > 0 && (
                          <div className="rounded-xl border border-hairline bg-panel p-3 space-y-1.5">
                            <span className="text-xs font-medium text-ink">
                              {t('skillsTools.skillReferences')} ({selectedSkill.references.length})
                            </span>
                            <div className="space-y-1">
                              {selectedSkill.references.map((r) => (
                                <div key={r} className="font-mono text-xs text-ink-secondary">
                                  references/{r}
                                </div>
                              ))}
                            </div>
                          </div>
                        )}
                      </div>
                    )}
                  </div>
                </>
              )}
            </div>
          </div>
        )}

        {/* TAB 2: COLLAPSIBLE GLOBAL + PROJECT MCP SERVERS */}
        {tab === 'mcp' && (
          <div className="owl-view-enter flex-1 overflow-y-auto p-6">
            <div className="mx-auto max-w-4xl space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-xs font-medium text-ink-muted">
                  {t('skillsTools.allMcpCount', { count: allMcpServers.length })}
                </span>
                <div className="flex items-center gap-2">
                  <Button size="sm" onClick={() => openAddMcpDialogFor('global')}>
                    <Plus className="h-3.5 w-3.5" />
                    <span>{t('skillsTools.addMcp')}</span>
                  </Button>
                </div>
              </div>

              {loadingMcp ? (
                <div className="flex items-center gap-2 py-8 text-xs text-ink-muted">
                  <Loader2 className="h-4 w-4 animate-spin" />
                  <span>{t('common.loading')}</span>
                </div>
              ) : (
                <div className="space-y-3.5">
                  {/* Global MCP Collapsible Group Card */}
                  {(() => {
                    const list = mcpGroups.globalList;
                    const connectedCount = list.filter((s) => s.status === 'connected').length;
                    const isExpanded = Boolean(mcpGroupExpanded.global);
                    return (
                      <section className="rounded-xl border border-hairline bg-elevated overflow-hidden">
                        <div className="flex items-center justify-between gap-2 px-4 py-3 bg-panel/60">
                          <button
                            type="button"
                            onClick={() =>
                              setMcpGroupExpanded((prev) => ({ ...prev, global: !prev.global }))
                            }
                            className="flex flex-1 items-center gap-2 text-left min-w-0"
                          >
                            {isExpanded ? (
                              <ChevronDown className="h-4 w-4 shrink-0 text-ink-muted" />
                            ) : (
                              <ChevronRight className="h-4 w-4 shrink-0 text-ink-muted" />
                            )}
                            <Globe className="h-4 w-4 shrink-0 text-ink-muted" />
                            <span className="text-sm font-semibold text-ink">
                              {t('skillsTools.scopeGlobal')}
                            </span>
                            <Badge variant="secondary" className="font-mono text-[10px]">
                              {list.length}
                            </Badge>
                            {connectedCount > 0 && (
                              <Badge variant="success" className="text-[10px]">
                                {t('skillsTools.mcpConnectedCount', { count: connectedCount })}
                              </Badge>
                            )}
                          </button>
                          <div className="flex items-center gap-1 shrink-0">
                            <Button
                              variant="ghost"
                              size="sm"
                              onClick={() => openAddMcpDialogFor('global')}
                              className="h-7 px-2 text-xs text-ink-secondary"
                              title={t('skillsTools.addMcp')}
                            >
                              <Plus className="h-3.5 w-3.5" />
                            </Button>
                          </div>
                        </div>

                        {isExpanded && (
                          <div className="owl-collapse-enter border-t border-hairline divide-y divide-hairline">
                            {list.length === 0 ? (
                              <div className="px-4 py-6 text-center space-y-2.5">
                                <p className="text-xs text-ink-muted">{t('skillsTools.mcpEmpty')}</p>
                                <div className="flex items-center justify-center gap-2">
                                  <Button
                                    size="sm"
                                    variant="secondary"
                                    onClick={() => openAddMcpDialogFor('global')}
                                  >
                                    <Plus className="h-3.5 w-3.5" />
                                    <span>{t('skillsTools.addMcp')}</span>
                                  </Button>
                                  <Button
                                    size="sm"
                                    variant="secondary"
                                    onClick={() => setTab('market')}
                                  >
                                    <Store className="h-3.5 w-3.5" />
                                    <span>{t('skillsTools.tabMarket')}</span>
                                  </Button>
                                </div>
                              </div>
                            ) : (
                              list.map(renderMcpServerCard)
                            )}
                          </div>
                        )}
                      </section>
                    );
                  })()}

                  {/* Per-Project MCP Collapsible Group Cards */}
                  {mcpGroups.workspaceGroups.map(({ workspace: ws, servers }) => {
                    const connectedCount = servers.filter((s) => s.status === 'connected').length;
                    const isExpanded = Boolean(mcpGroupExpanded[ws.id]);
                    return (
                      <section
                        key={ws.id}
                        className="rounded-xl border border-hairline bg-elevated overflow-hidden"
                      >
                        <div className="flex items-center justify-between gap-2 px-4 py-3 bg-panel/60">
                          <button
                            type="button"
                            onClick={() =>
                              setMcpGroupExpanded((prev) => ({
                                ...prev,
                                [ws.id]: !prev[ws.id],
                              }))
                            }
                            className="flex flex-1 items-center gap-2 text-left min-w-0"
                          >
                            {isExpanded ? (
                              <ChevronDown className="h-4 w-4 shrink-0 text-ink-muted" />
                            ) : (
                              <ChevronRight className="h-4 w-4 shrink-0 text-ink-muted" />
                            )}
                            <FolderOpen className="h-4 w-4 shrink-0 text-ink-muted" />
                            <span className="text-sm font-semibold text-ink truncate">
                              {ws.name}
                            </span>
                            <Badge variant="secondary" className="font-mono text-[10px]">
                              {servers.length}
                            </Badge>
                            {connectedCount > 0 && (
                              <Badge variant="success" className="text-[10px]">
                                {t('skillsTools.mcpConnectedCount', { count: connectedCount })}
                              </Badge>
                            )}
                          </button>
                          <div className="flex items-center gap-1 shrink-0">
                            <Button
                              variant="ghost"
                              size="sm"
                              onClick={() => openAddMcpDialogFor('workspace', ws.id)}
                              className="h-7 px-2 text-xs text-ink-secondary"
                              title={t('skillsTools.addMcp')}
                            >
                              <Plus className="h-3.5 w-3.5" />
                            </Button>
                          </div>
                        </div>

                        {isExpanded && (
                          <div className="owl-collapse-enter border-t border-hairline divide-y divide-hairline">
                            {servers.length === 0 ? (
                              <p className="px-4 py-4 text-center text-xs text-ink-muted">
                                {t('skillsTools.groupEmptyMcp')}
                              </p>
                            ) : (
                              servers.map(renderMcpServerCard)
                            )}
                          </div>
                        )}
                      </section>
                    );
                  })}
                </div>
              )}
            </div>
          </div>
        )}

        {/* TAB 3: UNIFIED TOOLS CATALOG */}
        {tab === 'tools' && (
          <div className="owl-view-enter flex-1 overflow-y-auto p-6">
            <div className="mx-auto max-w-4xl space-y-5">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="relative flex-1 min-w-[220px] max-w-md">
                  <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-ink-muted" />
                  <Input
                    value={toolsQuery}
                    onChange={(e) => setToolsQuery(e.target.value)}
                    placeholder={t('skillsTools.toolsSearchPlaceholder')}
                    className="pl-9"
                  />
                </div>
                <div className="w-52">
                  <SimpleSelect
                    value={toolsScopeValue}
                    onValueChange={setToolsScopeValue}
                    options={[
                      { value: 'global', label: t('skillsTools.scopeGlobal') },
                      ...workspaces.map((w) => ({
                        value: w.id,
                        label: `${t('common.project')}: ${w.name}`,
                      })),
                    ]}
                  />
                </div>
              </div>

              {loadingTools ? (
                <div className="flex items-center gap-2 py-8 text-xs text-ink-muted">
                  <Loader2 className="h-4 w-4 animate-spin" />
                  <span>{t('common.loading')}</span>
                </div>
              ) : groupedTools.length === 0 ? (
                <p className="text-sm text-ink-muted py-6">{t('skillsTools.toolsEmpty')}</p>
              ) : (
                groupedTools.map(([cat, list]) => (
                  <section key={cat} className="space-y-2.5">
                    <div className="flex items-center gap-2 text-xs font-medium text-ink-muted">
                      <Wrench className="h-3.5 w-3.5" />
                      <span>
                        {categoryLabel(cat)} ({list.length})
                      </span>
                    </div>
                    <div className="grid gap-2.5 sm:grid-cols-2">
                      {list.map((tl) => {
                        const rk = riskLabel(tl.default_risk);
                        return (
                          <div
                            key={tl.name}
                            className="rounded-xl border border-hairline bg-elevated p-3.5 flex items-start justify-between gap-3"
                          >
                            <div className="min-w-0 flex-1 space-y-1.5">
                              <div className="flex flex-wrap items-center gap-1.5">
                                <span className="font-mono text-xs font-semibold text-ink break-all">
                                  {tl.name}
                                </span>
                                <Badge variant="secondary" className="text-[10px]">
                                  {tl.scope === 'global'
                                    ? t('common.global')
                                    : workspaceMap.get(tl.workspace_id || '') ||
                                      t('common.project')}
                                </Badge>
                                <Badge variant={rk.variant} className="text-[10px]">
                                  {rk.label}
                                </Badge>
                              </div>
                              <p className="text-xs text-ink-secondary line-clamp-2 leading-relaxed">
                                {tl.description}
                              </p>
                              <div className="flex items-center gap-2 text-[11px] text-ink-muted">
                                <span>{tl.source_name}</span>
                                <span>·</span>
                                <span>
                                  {tl.allowed_in_chat
                                    ? t('skillsTools.toolChatAllowed')
                                    : t('skillsTools.toolTaskOnly')}
                                </span>
                              </div>
                            </div>
                            <Switch
                              checked={tl.enabled}
                              onCheckedChange={(checked) => void handleToggleTool(tl, checked)}
                            />
                          </div>
                        );
                      })}
                    </div>
                  </section>
                ))
              )}
            </div>
          </div>
        )}

        {/* TAB 4: PLUGGABLE MARKETPLACE (MULTI-SOURCE FILTER + PAGINATION + PROJECT PICKER) */}
        {tab === 'market' && (
          <div className="owl-view-enter flex-1 overflow-y-auto p-6">
            <div className="mx-auto max-w-5xl space-y-4">
              {/* Row 1: Search + Kind + Manage Sources */}
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex flex-wrap items-center gap-2 flex-1 min-w-[260px]">
                  <div className="relative flex-1 max-w-sm">
                    <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-ink-muted" />
                    <Input
                      value={marketQueryInput}
                      onChange={(e) => setMarketQueryInput(e.target.value)}
                      placeholder={t('skillsTools.marketSearchPlaceholder')}
                      className="pl-9"
                    />
                  </div>
                  <div className="inline-flex rounded-lg border border-hairline bg-rail p-0.5 text-xs">
                    {(
                      [
                        { id: '', label: t('skillsTools.marketKindAll') },
                        { id: 'skill', label: t('skillsTools.marketKindSkill') },
                        { id: 'mcp', label: t('skillsTools.marketKindMcp') },
                      ] as const
                    ).map((k) => (
                      <button
                        key={k.id}
                        type="button"
                        onClick={() => {
                          setMarketKind(k.id);
                          setMarketPage(1);
                        }}
                        className={`rounded-md border px-2.5 py-1 font-medium transition-all ${
                          marketKind === k.id
                            ? 'border-hairline-strong bg-elevated text-ink shadow-[0_1px_3px_rgba(0,0,0,0.12)]'
                            : 'border-transparent text-ink-secondary hover:text-ink hover:bg-hover/60'
                        }`}
                      >
                        {k.label}
                      </button>
                    ))}
                  </div>
                </div>

                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() => setShowSourcesDialog(true)}
                >
                  <Globe className="h-3.5 w-3.5" />
                  <span>
                    {t('skillsTools.marketManageSources')} ({marketSources.length})
                  </span>
                </Button>
              </div>

              {/* Row 2: Source Filter Strip (All Sources + Built-in + Installed Market Plugins) */}
              {marketSources.length > 0 && (
                <div className="flex flex-wrap items-center gap-1.5">
                  <button
                    type="button"
                    onClick={() => {
                      setMarketSourceFilter('');
                      setMarketPage(1);
                    }}
                    className={`inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1 text-xs font-medium transition-colors ${
                      marketSourceFilter === ''
                        ? 'border-hairline-strong bg-elevated text-ink shadow-sm'
                        : 'border-hairline bg-panel/50 text-ink-secondary hover:bg-hover hover:text-ink'
                    }`}
                  >
                    <Store className="h-3 w-3" />
                    <span>{t('skillsTools.marketSourceAll')}</span>
                  </button>
                  {marketSources.map((src) => {
                    const active = marketSourceFilter === src.id;
                    return (
                      <button
                        key={src.id}
                        type="button"
                        onClick={() => {
                          setMarketSourceFilter(src.id);
                          setMarketPage(1);
                        }}
                        className={`inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1 text-xs font-medium transition-colors ${
                          active
                            ? 'border-hairline-strong bg-elevated text-ink shadow-sm'
                            : 'border-hairline bg-panel/50 text-ink-secondary hover:bg-hover hover:text-ink'
                        }`}
                      >
                        {src.kind === 'plugin' ? (
                          <Puzzle className="h-3 w-3 text-brand" />
                        ) : (
                          <Globe className="h-3 w-3 text-ink-muted" />
                        )}
                        <span>{src.name}</span>
                        {src.kind === 'plugin' && (
                          <span className="rounded border px-1 py-0.2 text-[10px] owl-tag-brand">
                            {t('skillsTools.marketSourceKindPlugin')}
                          </span>
                        )}
                      </button>
                    );
                  })}
                </div>
              )}

              {/* Market Items Grid */}
              {loadingMarket ? (
                <div className="flex items-center gap-2 py-8 text-xs text-ink-muted">
                  <Loader2 className="h-4 w-4 animate-spin" />
                  <span>{t('common.loading')}</span>
                </div>
              ) : marketItems.length === 0 ? (
                <p className="text-sm text-ink-muted py-6">{t('skillsTools.marketEmpty')}</p>
              ) : (
                <>
                  <div className="grid gap-3.5 md:grid-cols-2">
                    {marketItems.map((item) => {
                      const installingGlobal = installingItemKey === `${item.id}:global:`;
                      const reqBin = item.mcp_template?.requires_bin;
                      const binStatus = reqBin ? envByName.get(reqBin) : undefined;
                      const globalInstalled = findInstalledForMarketItem(item, 'global');
                      const globalUpdateAvailable = Boolean(
                        globalInstalled &&
                          item.version &&
                          globalInstalled.version &&
                          globalInstalled.version !== item.version
                      );
                      const installedProjCount = countInstalledProjectsForItem(item);

                      return (
                        <div
                          key={`${item.source_id}:${item.id}`}
                          className="rounded-xl border border-hairline bg-elevated p-4 flex flex-col justify-between gap-3"
                        >
                          <div className="space-y-2">
                            <div className="flex items-start justify-between gap-2">
                              <div className="min-w-0">
                                <div className="flex flex-wrap items-center gap-2">
                                  <span className="text-sm font-semibold text-ink">
                                    {item.display_name || item.name}
                                  </span>
                                  <Badge variant="secondary" className="text-[10px]">
                                    {item.kind === 'skill'
                                      ? t('skillsTools.marketKindSkill')
                                      : t('skillsTools.marketKindMcp')}
                                  </Badge>
                                  {reqBin && (
                                    <Badge
                                      variant={
                                        binStatus && !binStatus.available
                                          ? 'warning'
                                          : 'secondary'
                                      }
                                      className="font-mono text-[10px]"
                                    >
                                      {t('skillsTools.marketRequiresBin', { bin: reqBin })}
                                    </Badge>
                                  )}
                                </div>
                                <p className="text-[11px] text-ink-muted mt-0.5">
                                  {item.source_name || item.source_id}
                                  {item.version ? ` · v${item.version}` : ''}
                                </p>
                              </div>
                            </div>

                            <p className="text-xs text-ink-secondary leading-relaxed">
                              {item.description}
                            </p>

                            {item.tags && item.tags.length > 0 && (
                              <div className="flex flex-wrap gap-1">
                                {item.tags.slice(0, 5).map((tag) => (
                                  <span
                                    key={tag}
                                    className="rounded-md border border-hairline bg-canvas px-1.5 py-0.5 font-mono text-[10px] text-ink-muted"
                                  >
                                    #{tag}
                                  </span>
                                ))}
                              </div>
                            )}
                          </div>

                          <div className="flex flex-wrap items-center gap-2 pt-2 border-t border-hairline">
                            {globalInstalled && !globalUpdateAvailable ? (
                              <Button size="sm" variant="secondary" disabled>
                                <CheckCircle2 className="h-3.5 w-3.5 text-emerald-500" />
                                <span>
                                  {t('skillsTools.marketAlreadyInstalled')} ({t('common.global')})
                                </span>
                              </Button>
                            ) : (
                              <Button
                                size="sm"
                                disabled={Boolean(installingItemKey)}
                                onClick={() =>
                                  void handleInstallMarketItem(
                                    item,
                                    'global',
                                    undefined,
                                    globalUpdateAvailable
                                  )
                                }
                              >
                                {installingGlobal ? (
                                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                                ) : (
                                  <Download className="h-3.5 w-3.5" />
                                )}
                                <span>
                                  {globalUpdateAvailable
                                    ? t('skillsTools.marketUpdateTo', {
                                        version: item.version || '',
                                      })
                                    : t('skillsTools.marketInstallGlobal')}
                                </span>
                              </Button>
                            )}

                            {/* Explicit Project Picker button (never auto-installs to first project!) */}
                            <Button
                              size="sm"
                              variant="secondary"
                              disabled={workspaces.length === 0 || Boolean(installingItemKey)}
                              onClick={() => setProjectPickerItem(item)}
                            >
                              <FolderOpen className="h-3.5 w-3.5" />
                              <span>
                                {installedProjCount > 0
                                  ? t('skillsTools.marketInstallProjectWithCount', {
                                      count: installedProjCount,
                                    })
                                  : t('skillsTools.marketInstallToProject')}
                              </span>
                            </Button>
                          </div>
                        </div>
                      );
                    })}
                  </div>

                  {/* Pagination Footer */}
                  {(marketTotal > MARKET_PAGE_SIZE || marketPage > 1 || marketHasMore) && (
                    <div className="flex flex-wrap items-center justify-between gap-3 pt-3 border-t border-hairline text-xs text-ink-muted">
                      <span>
                        {t('skillsTools.marketPaginationInfo', {
                          page: marketPage,
                          totalPages: marketTotalPages,
                          total: marketTotal,
                        })}
                      </span>
                      <div className="flex items-center gap-1.5">
                        <Button
                          variant="secondary"
                          size="sm"
                          disabled={marketPage <= 1 || loadingMarket}
                          onClick={() => setMarketPage((p) => Math.max(1, p - 1))}
                        >
                          <ChevronLeft className="h-3.5 w-3.5" />
                          <span>{t('skillsTools.marketPrevPage')}</span>
                        </Button>
                        <Button
                          variant="secondary"
                          size="sm"
                          disabled={!marketHasMore || loadingMarket}
                          onClick={() => setMarketPage((p) => p + 1)}
                        >
                          <span>{t('skillsTools.marketNextPage')}</span>
                          <ChevronRight className="h-3.5 w-3.5" />
                        </Button>
                      </div>
                    </div>
                  )}
                </>
              )}
            </div>
          </div>
        )}
      </div>

      {/* Dialog: Choose Project when installing a Market Skill or MCP (1.2) */}
      <Dialog
        open={Boolean(projectPickerItem)}
        onOpenChange={(open) => {
          if (!open) setProjectPickerItem(null);
        }}
      >
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>{t('skillsTools.marketPickProjectTitle')}</DialogTitle>
            <DialogDescription>
              {projectPickerItem
                ? t('skillsTools.marketPickProjectDesc', {
                    name: projectPickerItem.display_name || projectPickerItem.name,
                  })
                : ''}
            </DialogDescription>
          </DialogHeader>

          {projectPickerItem && (
            <div className="space-y-2 max-h-72 overflow-y-auto py-1">
              {workspaces.length === 0 ? (
                <p className="text-xs text-ink-muted py-4 text-center">
                  {t('skillsTools.noWorkspacesHint')}
                </p>
              ) : (
                workspaces.map((ws) => {
                  const installed = findInstalledForMarketItem(
                    projectPickerItem,
                    'workspace',
                    ws.id
                  );
                  const updateAvailable = Boolean(
                    installed &&
                      projectPickerItem.version &&
                      installed.version &&
                      installed.version !== projectPickerItem.version
                  );
                  const busy =
                    installingItemKey === `${projectPickerItem.id}:workspace:${ws.id}`;
                  return (
                    <div
                      key={ws.id}
                      className="flex items-center justify-between gap-3 rounded-xl border border-hairline bg-canvas px-3.5 py-2.5"
                    >
                      <div className="min-w-0">
                        <div className="flex items-center gap-1.5">
                          <FolderOpen className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                          <span className="text-xs font-medium text-ink truncate">{ws.name}</span>
                        </div>
                        {installed && (
                          <p className="text-[11px] text-ink-muted mt-0.5">
                            {t('skillsTools.marketAlreadyInstalled')}
                            {installed.version ? ` · v${installed.version}` : ''}
                          </p>
                        )}
                      </div>

                      {installed && !updateAvailable ? (
                        <Badge variant="success" className="text-[10px] shrink-0">
                          <CheckCircle2 className="h-3 w-3 mr-1" />
                          {t('skillsTools.marketAlreadyInstalled')}
                        </Badge>
                      ) : (
                        <Button
                          size="sm"
                          disabled={Boolean(installingItemKey)}
                          onClick={() =>
                            void handleInstallMarketItem(
                              projectPickerItem,
                              'workspace',
                              ws.id,
                              updateAvailable
                            )
                          }
                          className="h-7 px-2.5 text-xs shrink-0"
                        >
                          {busy ? (
                            <Loader2 className="h-3 w-3 animate-spin" />
                          ) : (
                            <Download className="h-3 w-3" />
                          )}
                          <span>
                            {updateAvailable
                              ? t('skillsTools.marketUpdateTo', {
                                  version: projectPickerItem.version || '',
                                })
                              : t('skillsTools.marketInstallAction')}
                          </span>
                        </Button>
                      )}
                    </div>
                  );
                })
              )}
            </div>
          )}

          <DialogFooter>
            <Button
              type="button"
              variant="secondary"
              onClick={() => setProjectPickerItem(null)}
            >
              {t('common.close')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Dialog: Import Skill via ZIP / Markdown File or GitHub URL */}
      <Dialog
        open={showImportSkillDialog}
        onOpenChange={(next) => {
          setShowImportSkillDialog(next);
          if (!next) {
            skillDropDepthRef.current = 0;
            setSkillDropActive(false);
          }
        }}
      >
        <DialogContent
          className="max-w-xl"
          data-file-drop-target={importSkillMode === 'zip' ? 'true' : undefined}
          onDragOver={(e) => {
            if (importSkillMode === 'zip') {
              e.preventDefault();
            }
          }}
          onDrop={(e) => {
            if (importSkillMode === 'zip') {
              e.preventDefault();
              skillDropDepthRef.current = 0;
              setSkillDropActive(false);
              const f = e.dataTransfer.files?.[0];
              if (f) void handlePickSkillArchive(f);
            }
          }}
        >
          <form onSubmit={handleImportSkillSubmit} className="space-y-4">
            <DialogHeader>
              <DialogTitle>{t('skillsTools.importSkill')}</DialogTitle>
              <DialogDescription>{t('skillsTools.importSkillDesc')}</DialogDescription>
            </DialogHeader>

            {/* Mode Switcher: ZIP Upload vs GitHub URL */}
            <div className="flex rounded-lg border border-hairline bg-panel p-1 gap-1">
              <button
                type="button"
                onClick={() => setImportSkillMode('zip')}
                className={`flex-1 inline-flex items-center justify-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-colors ${
                  importSkillMode === 'zip'
                    ? 'bg-active text-ink shadow-xs'
                    : 'text-ink-secondary hover:text-ink'
                }`}
              >
                <FileArchive className="h-3.5 w-3.5" />
                <span>{t('skillsTools.importSkillTabZip')}</span>
              </button>
              <button
                type="button"
                onClick={() => setImportSkillMode('github')}
                className={`flex-1 inline-flex items-center justify-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-colors ${
                  importSkillMode === 'github'
                    ? 'bg-active text-ink shadow-xs'
                    : 'text-ink-secondary hover:text-ink'
                }`}
              >
                <Link2 className="h-3.5 w-3.5" />
                <span>{t('skillsTools.importSkillTabGitHub')}</span>
              </button>
            </div>

            {/* Target Scope Selector */}
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 items-start">
              <div className="space-y-1.5">
                <label className="block text-xs text-ink-secondary">
                  {t('skillsTools.targetScope')}
                </label>
                <SimpleSelect
                  value={importSkillScope}
                  onValueChange={(v) => {
                    const nextScope = v as ExtensionScope;
                    setImportSkillScope(nextScope);
                    if (nextScope === 'workspace' && !importSkillWsId && workspaces[0]) {
                      setImportSkillWsId(workspaces[0].id);
                    }
                  }}
                  options={[
                    { value: 'global', label: t('skillsTools.scopeGlobal') },
                    ...(workspaces.length > 0
                      ? [{ value: 'workspace', label: t('skillsTools.scopeWorkspace') }]
                      : []),
                  ]}
                />
              </div>
              {importSkillScope === 'workspace' && (
                <div className="space-y-1.5">
                  <label className="block text-xs text-ink-secondary">
                    {t('skillsTools.selectWorkspace')}
                  </label>
                  <SimpleSelect
                    value={importSkillWsId}
                    onValueChange={setImportSkillWsId}
                    options={workspaces.map((w) => ({ value: w.id, label: w.name }))}
                  />
                </div>
              )}
            </div>

            {importSkillMode === 'zip' ? (
              <div className="space-y-2.5">
                <input
                  ref={skillZipInputRef}
                  type="file"
                  accept=".zip,.md,application/zip,text/markdown"
                  className="hidden"
                  onChange={(e) => {
                    const f = e.target.files?.[0];
                    void handlePickSkillArchive(f);
                    e.target.value = '';
                  }}
                />
                <div
                  data-file-drop-target="true"
                  data-drag-active={skillDropActive ? 'true' : 'false'}
                  onClick={() => skillZipInputRef.current?.click()}
                  onDragEnter={(e) => {
                    e.preventDefault();
                    e.stopPropagation();
                    skillDropDepthRef.current += 1;
                    setSkillDropActive(true);
                  }}
                  onDragOver={(e) => {
                    e.preventDefault();
                    e.stopPropagation();
                    if (!skillDropActive) setSkillDropActive(true);
                  }}
                  onDragLeave={(e) => {
                    e.preventDefault();
                    e.stopPropagation();
                    skillDropDepthRef.current = Math.max(0, skillDropDepthRef.current - 1);
                    if (skillDropDepthRef.current === 0) {
                      setSkillDropActive(false);
                    }
                  }}
                  onDrop={(e) => {
                    e.preventDefault();
                    e.stopPropagation();
                    skillDropDepthRef.current = 0;
                    setSkillDropActive(false);
                    const f = e.dataTransfer.files?.[0];
                    void handlePickSkillArchive(f);
                  }}
                  className="owl-dropzone cursor-pointer rounded-xl border border-dashed border-hairline-strong bg-panel/60 hover:bg-hover/60 px-5 py-7 text-center transition-colors"
                >
                  <FileArchive className="h-7 w-7 mx-auto text-ink-muted mb-2" />
                  {importSkillFile ? (
                    <div className="space-y-1">
                      <p className="text-sm font-medium text-ink truncate">
                        {importSkillFile.name}
                      </p>
                      <p className="text-xs text-ink-muted">
                        {(importSkillFile.size / 1024).toFixed(1)} KB ·{' '}
                        {t('skillsTools.importSkillClickReplace')}
                      </p>
                    </div>
                  ) : (
                    <div className="space-y-1">
                      <p className="text-sm font-medium text-ink">
                        {t('skillsTools.importSkillDropTitle')}
                      </p>
                      <p className="text-xs text-ink-muted">
                        {t('skillsTools.importSkillDropHint')}
                      </p>
                    </div>
                  )}
                </div>
              </div>
            ) : (
              <div className="space-y-2">
                <label className="block text-xs text-ink-secondary">
                  {t('skillsTools.importSkillGithubLabel')}
                </label>
                <Input
                  required
                  value={importSkillGithubUrl}
                  onChange={(e) => setImportSkillGithubUrl(e.target.value)}
                  placeholder="https://github.com/owner/repo/tree/main/skills/my-skill"
                  className="font-mono text-xs"
                />
                <p className="text-[11px] text-ink-muted leading-relaxed">
                  {t('skillsTools.importSkillGithubHint')}
                </p>
              </div>
            )}

            <DialogFooter>
              <Button
                type="button"
                variant="secondary"
                onClick={() => setShowImportSkillDialog(false)}
              >
                {t('common.cancel')}
              </Button>
              <Button
                type="submit"
                disabled={
                  importingSkill ||
                  (importSkillScope === 'workspace' && !importSkillWsId) ||
                  (importSkillMode === 'zip'
                    ? !importSkillFile
                    : !importSkillGithubUrl.trim())
                }
              >
                {importingSkill ? (
                  <>
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                    <span>{t('skillsTools.importingSkill')}</span>
                  </>
                ) : (
                  <>
                    <Upload className="h-3.5 w-3.5" />
                    <span>{t('skillsTools.importSkillConfirm')}</span>
                  </>
                )}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Unified Dialog: Add (Form Config | JSON Import) / Edit MCP Server */}
      <Dialog open={showMcpDialog} onOpenChange={setShowMcpDialog}>
        <DialogContent className="max-w-2xl max-h-[88vh] overflow-y-auto">
          <DialogHeader>
            <DialogTitle>
              {editingMcpId ? t('skillsTools.editMcp') : t('skillsTools.addMcp')}
            </DialogTitle>
            {!editingMcpId && mcpDialogMode === 'json' && (
              <DialogDescription>{t('skillsTools.importMcpJsonDesc')}</DialogDescription>
            )}
          </DialogHeader>

          {/* Unified Mode Switcher inside Add MCP Dialog (Form Config vs JSON Import) */}
          {!editingMcpId && (
            <div className="inline-flex items-center gap-1 rounded-xl border border-hairline bg-rail p-1 w-fit mt-1">
              <button
                type="button"
                onClick={() => setMcpDialogMode('form')}
                className={`inline-flex items-center gap-1.5 rounded-lg border px-3 py-1.5 text-xs font-medium transition-all ${
                  mcpDialogMode === 'form'
                    ? 'border-hairline-strong bg-elevated text-ink shadow-sm'
                    : 'border-transparent text-ink-secondary hover:text-ink hover:bg-hover/70'
                }`}
              >
                <Server className="h-3.5 w-3.5" />
                <span>{t('skillsTools.mcpModeForm')}</span>
              </button>
              <button
                type="button"
                onClick={() => setMcpDialogMode('json')}
                className={`inline-flex items-center gap-1.5 rounded-lg border px-3 py-1.5 text-xs font-medium transition-all ${
                  mcpDialogMode === 'json'
                    ? 'border-hairline-strong bg-elevated text-ink shadow-sm'
                    : 'border-transparent text-ink-secondary hover:text-ink hover:bg-hover/70'
                }`}
              >
                <FileJson className="h-3.5 w-3.5" />
                <span>{t('skillsTools.mcpModeJson')}</span>
              </button>
            </div>
          )}

          {!editingMcpId && mcpDialogMode === 'json' ? (
            <form onSubmit={handleImportMcpJson} className="owl-view-enter space-y-4 pt-1">
              <div className="space-y-3">
                <div className="grid gap-3 sm:grid-cols-3">
                  <div className="space-y-1">
                    <label className="block text-xs text-ink-secondary">
                      {t('skillsTools.targetScope')}
                    </label>
                    <SimpleSelect
                      value={importScope}
                      onValueChange={(v) => {
                        const next = v as ExtensionScope;
                        setImportScope(next);
                        if (next === 'workspace' && !importWsId && workspaces[0]) {
                          setImportWsId(workspaces[0].id);
                        }
                      }}
                      options={[
                        { value: 'global', label: t('skillsTools.scopeGlobal') },
                        ...(workspaces.length > 0
                          ? [{ value: 'workspace', label: t('skillsTools.scopeWorkspace') }]
                          : []),
                      ]}
                    />
                  </div>

                  {importScope === 'workspace' && (
                    <div className="space-y-1">
                      <label className="block text-xs text-ink-secondary">
                        {t('skillsTools.selectWorkspace')}
                      </label>
                      <SimpleSelect
                        value={importWsId}
                        onValueChange={setImportWsId}
                        options={workspaces.map((w) => ({ value: w.id, label: w.name }))}
                      />
                    </div>
                  )}

                  <div className="space-y-1">
                    <label className="block text-xs text-ink-secondary">
                      {t('skillsTools.mcpImportConflictLabel')}
                    </label>
                    <SimpleSelect
                      value={importConflict}
                      onValueChange={(v) => setImportConflict(v as 'skip' | 'overwrite')}
                      options={[
                        { value: 'skip', label: t('skillsTools.mcpImportConflictSkip') },
                        { value: 'overwrite', label: t('skillsTools.mcpImportConflictOverwrite') },
                      ]}
                    />
                  </div>
                </div>

                <div className="space-y-1.5">
                  <div className="flex items-center justify-between gap-2">
                    <label className="text-xs text-ink-secondary">
                      {t('skillsTools.mcpImportJsonLabel')}
                    </label>
                    <div className="flex items-center gap-1.5">
                      <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        onClick={() => setImportJsonText(MCP_JSON_SAMPLE)}
                        className="h-7 px-2 text-xs text-ink-muted"
                      >
                        {t('skillsTools.mcpImportFillSample')}
                      </Button>
                      <Button
                        type="button"
                        variant="secondary"
                        size="sm"
                        onClick={() => mcpJsonFileInputRef.current?.click()}
                        className="h-7 px-2.5 text-xs"
                      >
                        <Upload className="h-3 w-3" />
                        <span>{t('skillsTools.mcpImportLoadFile')}</span>
                      </Button>
                    </div>
                  </div>
                  <textarea
                    rows={9}
                    value={importJsonText}
                    onChange={(e) => setImportJsonText(e.target.value)}
                    placeholder={MCP_JSON_SAMPLE}
                    className="owl-code-surface w-full rounded-xl border border-zinc-800/90 bg-[#14161a] px-3.5 py-2.5 font-mono text-xs leading-relaxed text-zinc-100 placeholder:text-zinc-500 focus:border-zinc-500 focus:outline-none"
                  />
                </div>

                {importPreview.error && (
                  <div className="flex items-start gap-2 rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-xs text-rose-600 dark:text-rose-400">
                    <XCircle className="h-4 w-4 shrink-0 mt-0.5" />
                    <span className="break-all">{importPreview.error}</span>
                  </div>
                )}

                {!importPreview.error && importPreview.items.length > 0 && (
                  <div className="rounded-xl border border-hairline bg-panel/60 p-3 space-y-2">
                    <div className="flex items-center justify-between text-xs">
                      <span className="font-medium text-ink">
                        {t('skillsTools.mcpImportPreviewTitle', {
                          count: importPreview.items.length,
                        })}
                      </span>
                    </div>
                    <div className="space-y-1.5 max-h-40 overflow-y-auto">
                      {importPreview.items.map((item) => (
                        <div
                          key={item.name}
                          className="flex items-center justify-between gap-2 rounded-lg border border-hairline bg-canvas px-2.5 py-1.5 text-xs"
                        >
                          <div className="min-w-0 flex-1">
                            <div className="flex items-center gap-1.5">
                              <span className="font-medium text-ink">{item.name}</span>
                              <Badge variant="secondary" className="font-mono text-[10px]">
                                {item.transport}
                              </Badge>
                              {!item.enabled && (
                                <Badge variant="warning" className="text-[10px]">
                                  disabled
                                </Badge>
                              )}
                            </div>
                            <p className="font-mono text-[11px] text-ink-muted truncate">
                              {item.target}
                            </p>
                          </div>
                          {(item.envCount > 0 || item.headerCount > 0) && (
                            <span className="font-mono text-[10px] text-ink-muted shrink-0">
                              {item.envCount > 0 ? `env:${item.envCount}` : ''}
                              {item.headerCount > 0 ? ` hdr:${item.headerCount}` : ''}
                            </span>
                          )}
                        </div>
                      ))}
                    </div>
                  </div>
                )}
              </div>

              <DialogFooter>
                <Button
                  type="button"
                  variant="secondary"
                  onClick={() => setShowMcpDialog(false)}
                >
                  {t('common.cancel')}
                </Button>
                <Button
                  type="submit"
                  disabled={
                    importingMcp ||
                    Boolean(importPreview.error) ||
                    importPreview.items.length === 0 ||
                    (importScope === 'workspace' && !importWsId)
                  }
                >
                  {importingMcp ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  ) : (
                    <Download className="h-3.5 w-3.5" />
                  )}
                  <span>
                    {importingMcp
                      ? t('common.loading')
                      : t('skillsTools.mcpImportConfirm', {
                          count: importPreview.items.length,
                        })}
                  </span>
                </Button>
              </DialogFooter>
            </form>
          ) : (
          <form onSubmit={handleSaveMcp} className="owl-view-enter space-y-4 pt-1">
            <div className="space-y-3">
              {!editingMcpId && (
                <div className="space-y-1.5 rounded-xl border border-hairline bg-panel/45 p-3">
                  <span className="block text-xs font-medium text-ink">
                    {t('skillsTools.mcpNetworkPresetsLabel')}
                  </span>
                  <div className="flex flex-wrap gap-1.5">
                    {NETWORK_MCP_PRESETS.map((preset) => (
                      <button
                        key={preset.key}
                        type="button"
                        onClick={() =>
                          setMcpDraft((prev) => ({
                            ...prev,
                            name: preset.name,
                            description: preset.description,
                            transport: preset.transport,
                            command: '',
                            argsText: '',
                            envText: '',
                            url: preset.url,
                            headersText: preset.headersText ?? '',
                            risk_level: preset.risk_level,
                            allowed_in_chat: preset.allowed_in_chat,
                          }))
                        }
                        className={`rounded-lg border px-2.5 py-1 text-xs transition-colors ${
                          mcpDraft.url === preset.url && mcpDraft.name === preset.name
                            ? 'border-hairline-strong bg-active text-ink font-medium'
                            : 'border-hairline bg-elevated text-ink-secondary hover:bg-hover hover:text-ink'
                        }`}
                      >
                        {preset.label}
                      </button>
                    ))}
                  </div>
                </div>
              )}

              <div className="grid grid-cols-2 gap-3">
                <div className="space-y-1">
                  <label className="block text-xs text-ink-secondary">
                    {t('skillsTools.mcpName')}
                  </label>
                  <Input
                    required
                    value={mcpDraft.name}
                    onChange={(e) => setMcpDraft({ ...mcpDraft, name: e.target.value })}
                    placeholder={t('skillsTools.mcpNamePlaceholder')}
                  />
                </div>
                <div className="space-y-1">
                  <label className="block text-xs text-ink-secondary">
                    {t('skillsTools.mcpTransport')}
                  </label>
                  <SimpleSelect
                    value={mcpDraft.transport}
                    onValueChange={(v) =>
                      setMcpDraft({
                        ...mcpDraft,
                        transport: v as 'stdio' | 'http' | 'sse',
                      })
                    }
                    options={[
                      { value: 'stdio', label: t('skillsTools.mcpTransportStdio') },
                      { value: 'http', label: t('skillsTools.mcpTransportHttp') },
                      { value: 'sse', label: t('skillsTools.mcpTransportSse') },
                    ]}
                  />
                </div>
              </div>

              <div className="grid grid-cols-2 gap-3">
                <div className="space-y-1">
                  <label className="block text-xs text-ink-secondary">
                    {t('skillsTools.targetScope')}
                  </label>
                  <SimpleSelect
                    value={mcpDraft.scope}
                    onValueChange={(v) =>
                      setMcpDraft({
                        ...mcpDraft,
                        scope: v as ExtensionScope,
                        workspace_id:
                          v === 'workspace'
                            ? mcpDraft.workspace_id || workspaces[0]?.id || ''
                            : '',
                      })
                    }
                    options={[
                      { value: 'global', label: t('skillsTools.scopeGlobal') },
                      ...(workspaces.length > 0
                        ? [{ value: 'workspace', label: t('skillsTools.scopeWorkspace') }]
                        : []),
                    ]}
                  />
                </div>
                {mcpDraft.scope === 'workspace' ? (
                  <div className="space-y-1">
                    <label className="block text-xs text-ink-secondary">
                      {t('skillsTools.selectWorkspace')}
                    </label>
                    <SimpleSelect
                      value={mcpDraft.workspace_id}
                      onValueChange={(v) => setMcpDraft({ ...mcpDraft, workspace_id: v })}
                      options={workspaces.map((w) => ({ value: w.id, label: w.name }))}
                    />
                  </div>
                ) : (
                  <div className="space-y-1">
                    <label className="block text-xs text-ink-secondary">
                      {t('skillsTools.mcpRisk')}
                    </label>
                    <SimpleSelect
                      value={mcpDraft.risk_level}
                      onValueChange={(v) =>
                        setMcpDraft({ ...mcpDraft, risk_level: v as RiskLevel })
                      }
                      options={[
                        { value: 'L1', label: t('skillsTools.mcpRiskAuto') },
                        { value: 'L2', label: t('skillsTools.mcpRiskSession') },
                        { value: 'L3', label: t('skillsTools.mcpRiskAlways') },
                      ]}
                    />
                  </div>
                )}
              </div>

              {mcpDraft.scope === 'workspace' && (
                <div className="space-y-1">
                  <label className="block text-xs text-ink-secondary">
                    {t('skillsTools.mcpRisk')}
                  </label>
                  <SimpleSelect
                    value={mcpDraft.risk_level}
                    onValueChange={(v) =>
                      setMcpDraft({ ...mcpDraft, risk_level: v as RiskLevel })
                    }
                    options={[
                      { value: 'L1', label: t('skillsTools.mcpRiskAuto') },
                      { value: 'L2', label: t('skillsTools.mcpRiskSession') },
                      { value: 'L3', label: t('skillsTools.mcpRiskAlways') },
                    ]}
                  />
                </div>
              )}

              <div className="space-y-1">
                <label className="block text-xs text-ink-secondary">
                  {t('skillsTools.mcpDesc')}
                </label>
                <Input
                  value={mcpDraft.description}
                  onChange={(e) => setMcpDraft({ ...mcpDraft, description: e.target.value })}
                  placeholder={t('skillsTools.mcpDescPlaceholder')}
                />
              </div>

              {mcpDraft.transport === 'stdio' ? (
                <>
                  <div className="space-y-1">
                    <label className="block text-xs text-ink-secondary">
                      {t('skillsTools.mcpCommand')}
                    </label>
                    <Input
                      required
                      value={mcpDraft.command}
                      onChange={(e) => setMcpDraft({ ...mcpDraft, command: e.target.value })}
                      placeholder={t('skillsTools.mcpCommandPlaceholder')}
                      className="font-mono"
                    />
                    {mcpCommandBin && (
                      <div className="flex items-center gap-1.5 text-xs text-amber-400 pt-1">
                        <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
                        <span>
                          {t('skillsTools.mcpMissingBinWarning', {
                            bin: mcpCommandBin.name,
                            hint: mcpCommandBin.install_hint || '',
                          })}
                        </span>
                      </div>
                    )}
                  </div>
                  <div className="space-y-1">
                    <label className="block text-xs text-ink-secondary">
                      {t('skillsTools.mcpArgs')}
                    </label>
                    <textarea
                      rows={3}
                      value={mcpDraft.argsText}
                      onChange={(e) => setMcpDraft({ ...mcpDraft, argsText: e.target.value })}
                      placeholder={t('skillsTools.mcpArgsPlaceholder')}
                      className="owl-input font-mono text-xs"
                    />
                  </div>
                  <div className="space-y-1">
                    <label className="block text-xs text-ink-secondary">
                      {t('skillsTools.mcpEnv')}
                    </label>
                    <textarea
                      rows={2}
                      value={mcpDraft.envText}
                      onChange={(e) => setMcpDraft({ ...mcpDraft, envText: e.target.value })}
                      placeholder="API_TOKEN=..."
                      className="owl-input font-mono text-xs"
                    />
                  </div>
                </>
              ) : (
                <>
                  <div className="space-y-1">
                    <label className="block text-xs text-ink-secondary">
                      {t('skillsTools.mcpUrl')}
                    </label>
                    <Input
                      required
                      type="url"
                      value={mcpDraft.url}
                      onChange={(e) => setMcpDraft({ ...mcpDraft, url: e.target.value })}
                      placeholder={t('skillsTools.mcpUrlPlaceholder')}
                      className="font-mono"
                    />
                  </div>
                  <div className="space-y-1">
                    <label className="block text-xs text-ink-secondary">
                      {t('skillsTools.mcpHeaders')}
                    </label>
                    <textarea
                      rows={2}
                      value={mcpDraft.headersText}
                      onChange={(e) => setMcpDraft({ ...mcpDraft, headersText: e.target.value })}
                      placeholder="Authorization: Bearer ..."
                      className="owl-input font-mono text-xs"
                    />
                  </div>
                </>
              )}

              {mcpDraft.scope === 'global' && (
                <div className="flex items-center justify-between rounded-lg border border-hairline bg-canvas px-3 py-2">
                  <span className="text-xs text-ink">{t('skillsTools.mcpAllowedInChat')}</span>
                  <Switch
                    checked={mcpDraft.allowed_in_chat}
                    onCheckedChange={(checked) =>
                      setMcpDraft({ ...mcpDraft, allowed_in_chat: checked })
                    }
                  />
                </div>
              )}

              {mcpTestResult && (
                <div
                  className={`rounded-lg border px-3 py-2 text-xs flex items-start gap-2 ${
                    mcpTestResult.status === 'connected'
                      ? 'owl-tag-success'
                      : 'owl-tag-danger'
                  }`}
                >
                  {mcpTestResult.status === 'connected' ? (
                    <CheckCircle2 className="h-4 w-4 shrink-0 mt-0.5" />
                  ) : (
                    <XCircle className="h-4 w-4 shrink-0 mt-0.5" />
                  )}
                  <span>
                    {mcpTestResult.status === 'connected'
                      ? t('skillsTools.mcpTestPassed', { count: mcpTestResult.tool_count })
                      : mcpTestResult.last_error || t('skillsTools.mcpStatusError')}
                  </span>
                </div>
              )}
            </div>

            <DialogFooter className="gap-2">
              <Button
                type="button"
                variant="secondary"
                disabled={testingMcp}
                onClick={() => void handleTestMcpDraft()}
              >
                {testingMcp ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                ) : (
                  <PlugZap className="h-3.5 w-3.5" />
                )}
                <span>{testingMcp ? t('skillsTools.mcpTesting') : t('skillsTools.mcpTest')}</span>
              </Button>
              <Button type="button" variant="secondary" onClick={() => setShowMcpDialog(false)}>
                {t('common.cancel')}
              </Button>
              <Button type="submit" disabled={savingMcp}>
                {savingMcp ? t('common.saving') : t('common.save')}
              </Button>
            </DialogFooter>
          </form>
          )}
        </DialogContent>
      </Dialog>

      {/* Dialog: Manage Market Sources (Built-in + Market Plugins + Static Feeds) */}
      <Dialog open={showSourcesDialog} onOpenChange={setShowSourcesDialog}>
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle>{t('skillsTools.marketSourcesTitle')}</DialogTitle>
            <DialogDescription>{t('skillsTools.marketSourcesDesc')}</DialogDescription>
          </DialogHeader>

          <div className="space-y-4 pt-1">
            <div className="space-y-2 max-h-56 overflow-y-auto">
              {marketSources.map((src) => (
                <div
                  key={src.id}
                  className="flex items-center justify-between gap-2 rounded-lg border border-hairline bg-canvas px-3 py-2"
                >
                  <div className="min-w-0">
                    <div className="flex items-center gap-2">
                      <span className="text-xs font-medium text-ink">{src.name}</span>
                      <Badge variant="secondary" className="font-mono text-[10px]">
                        {src.kind === 'plugin'
                          ? t('skillsTools.marketSourceKindPlugin')
                          : src.kind}
                      </Badge>
                    </div>
                    {src.url && (
                      <p className="font-mono text-[11px] text-ink-muted truncate">{src.url}</p>
                    )}
                    {src.kind === 'plugin' && src.plugin_id && (
                      <p className="font-mono text-[11px] text-ink-muted truncate">
                        plugin: {src.plugin_id}
                      </p>
                    )}
                  </div>
                  {src.kind === 'plugin' ? (
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      onClick={() => {
                        setShowSourcesDialog(false);
                        setActiveAppView('plugins');
                      }}
                      className="h-7 px-2 text-xs text-ink-secondary shrink-0"
                    >
                      <Puzzle className="h-3 w-3" />
                      <span>{t('skillsTools.marketManageInPlugins')}</span>
                    </Button>
                  ) : (
                    !src.builtin && (
                      <button
                        type="button"
                        onClick={() => void handleRemoveMarketSource(src.id)}
                        className="rounded p-1 text-ink-muted hover:text-rose-400"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    )
                  )}
                </div>
              ))}
            </div>

            <div className="rounded-lg border border-hairline bg-panel/60 px-3 py-2.5 flex items-center justify-between gap-2">
              <p className="text-[11px] text-ink-secondary leading-relaxed">
                {t('skillsTools.marketPluginHint')}
              </p>
              <Button
                type="button"
                variant="secondary"
                size="sm"
                onClick={() => {
                  setShowSourcesDialog(false);
                  setActiveAppView('plugins');
                }}
                className="h-7 px-2.5 text-xs shrink-0"
              >
                <Puzzle className="h-3 w-3" />
                <span>{t('skillsTools.marketOpenPlugins')}</span>
              </Button>
            </div>

            <form
              onSubmit={handleAddMarketSource}
              className="space-y-2.5 border-t border-hairline pt-3"
            >
              <div className="grid grid-cols-2 gap-2.5">
                <Input
                  required
                  value={newSourceName}
                  onChange={(e) => setNewSourceName(e.target.value)}
                  placeholder={t('skillsTools.marketSourceNamePlaceholder')}
                />
                <SimpleSelect
                  value={newSourceKind}
                  onValueChange={(v) => setNewSourceKind(v as 'http_json' | 'git_raw')}
                  options={[
                    { value: 'http_json', label: 'HTTP JSON' },
                    { value: 'git_raw', label: 'Git Raw JSON' },
                  ]}
                />
              </div>
              <Input
                required
                type="url"
                value={newSourceUrl}
                onChange={(e) => setNewSourceUrl(e.target.value)}
                placeholder={t('skillsTools.marketSourceUrlPlaceholder')}
                className="font-mono text-xs"
              />
              <div className="flex justify-end">
                <Button type="submit" size="sm" disabled={addingSource}>
                  <Plus className="h-3.5 w-3.5" />
                  <span>{t('skillsTools.marketAddSource')}</span>
                </Button>
              </div>
            </form>
          </div>
        </DialogContent>
      </Dialog>
    </div>
  );
};
