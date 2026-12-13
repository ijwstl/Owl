import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Blocks,
  BookOpen,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Download,
  FileCode2,
  FolderOpen,
  Globe,
  Loader2,
  Pencil,
  Plug,
  PlugZap,
  Plus,
  RefreshCw,
  Save,
  Search,
  Server,
  Sparkles,
  Store,
  Terminal,
  Trash2,
  Wrench,
  XCircle,
  AlertTriangle,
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

function formatKeyValueLines(map: Record<string, string> | undefined, sep: '=' | ':'): string {
  if (!map) return '';
  return Object.entries(map)
    .map(([k, v]) => (sep === ':' ? `${k}: ${v}` : `${k}=${v}`))
    .join('\n');
}

export const SkillsAndToolsView: React.FC = () => {
  const { t } = useTranslation();
  const workspaces = useOwlStore((s) => s.workspaces);
  const pushToast = useOwlStore((s) => s.pushToast);
  const openModal = useOwlStore((s) => s.openModal);

  const [tab, setTab] = useState<SubTab>('skills');
  const [scope, setScope] = useState<ExtensionScope>('global');
  const [selectedWsId, setSelectedWsId] = useState<string>('');

  // Shared environment probe (npx / uvx / node / python3 / git)
  const [envStatus, setEnvStatus] = useState<RuntimeBinaryStatus[]>([]);

  // Skills state
  const [skills, setSkills] = useState<SkillRecord[]>([]);
  const [loadingSkills, setLoadingSkills] = useState(false);
  const [selectedSkill, setSelectedSkill] = useState<SkillRecord | null>(null);
  const [skillEditorContent, setSkillEditorContent] = useState('');
  const [skillDirty, setSkillDirty] = useState(false);
  const [savingSkill, setSavingSkill] = useState(false);
  const [showNewSkillDialog, setShowNewSkillDialog] = useState(false);
  const [newSkillSlug, setNewSkillSlug] = useState('');
  const [newSkillName, setNewSkillName] = useState('');
  const [newSkillDesc, setNewSkillDesc] = useState('');
  const [newSkillTags, setNewSkillTags] = useState('');
  const [newSkillBody, setNewSkillBody] = useState('');

  // MCP state
  const [mcpServers, setMcpServers] = useState<MCPServerView[]>([]);
  const [loadingMcp, setLoadingMcp] = useState(false);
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

  // Tools state
  const [toolsList, setToolsList] = useState<ToolMetadata[]>([]);
  const [toolsQuery, setToolsQuery] = useState('');
  const [loadingTools, setLoadingTools] = useState(false);

  // Marketplace state
  const [marketSources, setMarketSources] = useState<MarketSource[]>([]);
  const [marketItems, setMarketItems] = useState<MarketItem[]>([]);
  const [installedGlobalSkills, setInstalledGlobalSkills] = useState<SkillRecord[]>([]);
  const [installedGlobalMcp, setInstalledGlobalMcp] = useState<MCPServerView[]>([]);
  const [installedWsSkills, setInstalledWsSkills] = useState<SkillRecord[]>([]);
  const [installedWsMcp, setInstalledWsMcp] = useState<MCPServerView[]>([]);
  const [marketQuery, setMarketQuery] = useState('');
  const [marketKind, setMarketKind] = useState<'' | 'skill' | 'mcp'>('');
  const [loadingMarket, setLoadingMarket] = useState(false);
  const [installingItemKey, setInstallingItemKey] = useState<string | null>(null);
  const [showSourcesDialog, setShowSourcesDialog] = useState(false);
  const [newSourceName, setNewSourceName] = useState('');
  const [newSourceKind, setNewSourceKind] = useState<'http_json' | 'git_raw'>('http_json');
  const [newSourceUrl, setNewSourceUrl] = useState('');
  const [addingSource, setAddingSource] = useState(false);

  useEffect(() => {
    if (!selectedWsId && workspaces.length > 0) {
      setSelectedWsId(workspaces[0].id);
    }
  }, [workspaces, selectedWsId]);

  const activeWorkspace = useMemo(
    () => workspaces.find((w) => w.id === selectedWsId) ?? null,
    [workspaces, selectedWsId]
  );

  const envByName = useMemo(() => {
    const map = new Map<string, RuntimeBinaryStatus>();
    for (const item of envStatus) map.set(item.name, item);
    return map;
  }, [envStatus]);

  const loadEnv = useCallback(async () => {
    try {
      const list = await owlApi.probeMCPEnv();
      setEnvStatus(list);
    } catch {
      // ignore if offline
    }
  }, []);

  const loadSkills = useCallback(async () => {
    if (scope === 'workspace' && !selectedWsId) {
      setSkills([]);
      return;
    }
    setLoadingSkills(true);
    try {
      const list = await owlApi.listSkills({
        scope,
        workspace_id: scope === 'workspace' ? selectedWsId : undefined,
      });
      setSkills(list);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.unknownError'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setLoadingSkills(false);
    }
  }, [scope, selectedWsId, pushToast, t]);

  const loadMcpServers = useCallback(async () => {
    if (scope === 'workspace' && !selectedWsId) {
      setMcpServers([]);
      return;
    }
    setLoadingMcp(true);
    try {
      const list = await owlApi.listMCPServers({
        scope,
        workspace_id: scope === 'workspace' ? selectedWsId : undefined,
      });
      setMcpServers(list);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.unknownError'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setLoadingMcp(false);
    }
  }, [scope, selectedWsId, pushToast, t]);

  const loadTools = useCallback(async () => {
    if (scope === 'workspace' && !selectedWsId) {
      setToolsList([]);
      return;
    }
    setLoadingTools(true);
    try {
      const list = await owlApi.listTools({
        scope,
        workspace_id: scope === 'workspace' ? selectedWsId : undefined,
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
  }, [scope, selectedWsId, pushToast, t]);

  const loadMarket = useCallback(async () => {
    setLoadingMarket(true);
    try {
      const [sources, items, gSkills, gMcp, wSkills, wMcp] = await Promise.all([
        owlApi.listMarketSources(),
        owlApi.searchMarketItems({ q: marketQuery.trim() || undefined, kind: marketKind }),
        owlApi.listSkills({ scope: 'global' }).catch(() => [] as SkillRecord[]),
        owlApi.listMCPServers({ scope: 'global' }).catch(() => [] as MCPServerView[]),
        selectedWsId
          ? owlApi
              .listSkills({ scope: 'workspace', workspace_id: selectedWsId })
              .catch(() => [] as SkillRecord[])
          : Promise.resolve([] as SkillRecord[]),
        selectedWsId
          ? owlApi
              .listMCPServers({ scope: 'workspace', workspace_id: selectedWsId })
              .catch(() => [] as MCPServerView[])
          : Promise.resolve([] as MCPServerView[]),
      ]);
      setMarketSources(sources);
      setMarketItems(items);
      setInstalledGlobalSkills(gSkills);
      setInstalledGlobalMcp(gMcp);
      setInstalledWsSkills(wSkills);
      setInstalledWsMcp(wMcp);
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('common.unknownError'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setLoadingMarket(false);
    }
  }, [marketQuery, marketKind, selectedWsId, pushToast, t]);

  useEffect(() => {
    void loadEnv();
  }, [loadEnv]);

  useEffect(() => {
    if (tab === 'skills') {
      setSelectedSkill(null);
      setSkillDirty(false);
      void loadSkills();
    } else if (tab === 'mcp') {
      void loadMcpServers();
    } else if (tab === 'tools') {
      void loadTools();
    } else if (tab === 'market') {
      void loadMarket();
    }
  }, [tab, scope, selectedWsId, loadSkills, loadMcpServers, loadTools, loadMarket]);

  const handleRefreshCurrent = () => {
    void loadEnv();
    if (tab === 'skills') void loadSkills();
    else if (tab === 'mcp') void loadMcpServers();
    else if (tab === 'tools') void loadTools();
    else void loadMarket();
  };

  // ---- Skill handlers ----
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
      await loadSkills();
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

  const handleCreateSkill = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!newSkillName.trim() && !newSkillSlug.trim()) return;
    setSavingSkill(true);
    try {
      const tags = newSkillTags
        .split(',')
        .map((s) => s.trim())
        .filter(Boolean);
      const created = await owlApi.saveSkill({
        key: newSkillSlug.trim() || undefined,
        scope,
        workspace_id: scope === 'workspace' ? selectedWsId : undefined,
        name: newSkillName.trim() || newSkillSlug.trim(),
        description: newSkillDesc.trim(),
        tags,
        body: newSkillBody.trim() || `# ${newSkillName.trim()}\n\n`,
      });
      setShowNewSkillDialog(false);
      setNewSkillSlug('');
      setNewSkillName('');
      setNewSkillDesc('');
      setNewSkillTags('');
      setNewSkillBody('');
      await loadSkills();
      await handleSelectSkill(created);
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
      setSkills((prev) =>
        prev.map((s) => (s.key === rec.key && s.scope === rec.scope ? { ...s, enabled } : s))
      );
      if (selectedSkill?.key === rec.key) {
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
            if (selectedSkill?.key === rec.key) {
              setSelectedSkill(null);
            }
            await loadSkills();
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
  const openAddMcpDialog = () => {
    setEditingMcpId(null);
    setMcpTestResult(null);
    setMcpDraft({
      scope,
      workspace_id: scope === 'workspace' ? selectedWsId : workspaces[0]?.id ?? '',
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
    setShowMcpDialog(true);
  };

  const openEditMcpDialog = (srv: MCPServerView) => {
    setEditingMcpId(srv.id);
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
      await loadMcpServers();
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

  const handleToggleMcp = async (srv: MCPServerView, enabled: boolean) => {
    setBusyMcpId(srv.id);
    try {
      const updated = await owlApi.setMCPServerEnabled(srv.id, enabled);
      setMcpServers((prev) => prev.map((item) => (item.id === srv.id ? updated : item)));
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
    setBusyMcpId(srv.id);
    try {
      const updated = await owlApi.connectMCPServer(srv.id);
      setMcpServers((prev) => prev.map((item) => (item.id === srv.id ? updated : item)));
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
            await loadMcpServers();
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
    try {
      await owlApi.setToolEnabled(tool.name, {
        scope,
        workspace_id: scope === 'workspace' ? selectedWsId : undefined,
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

  // ---- Market helpers & handlers ----
  const formatSourceLabel = (sourceId?: string): string => {
    const id = (sourceId || '').trim();
    if (!id) return t('skillsTools.provenanceManual');
    if (id === 'builtin-default') return t('skillsTools.provenanceBuiltinMarket');
    const found = marketSources.find((s) => s.id === id);
    return found?.name || id;
  };

  const findInstalledForMarketItem = (
    item: MarketItem,
    targetScope: ExtensionScope
  ): { version?: string } | null => {
    if (item.kind === 'skill') {
      const list = targetScope === 'global' ? installedGlobalSkills : installedWsSkills;
      const slug = (item.skill_template?.slug || '').toLowerCase();
      const match = list.find(
        (sk) =>
          (sk.source_item_id && sk.source_item_id === item.id) ||
          (slug && sk.key.toLowerCase() === slug)
      );
      return match ? { version: match.version } : null;
    }
    const list = targetScope === 'global' ? installedGlobalMcp : installedWsMcp;
    const tplName = (item.mcp_template?.name || item.name || '').trim().toLowerCase();
    const match = list.find(
      (srv) =>
        (srv.source_item_id && srv.source_item_id === item.id) ||
        (tplName && srv.name.trim().toLowerCase() === tplName)
    );
    return match ? { version: match.version } : null;
  };

  const handleInstallMarketItem = async (
    item: MarketItem,
    targetScope: ExtensionScope,
    targetWsId?: string,
    forceUpdate = false
  ) => {
    const busyKey = `${item.id}:${targetScope}`;
    setInstallingItemKey(busyKey);
    try {
      const res = await owlApi.installMarketItem({
        item_id: item.id,
        scope: targetScope,
        workspace_id: targetScope === 'workspace' ? targetWsId : undefined,
        force_update: forceUpdate,
      });
      await loadMarket();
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

  const riskLabel = (risk: RiskLevel): { label: string; variant: 'secondary' | 'warning' | 'destructive' } => {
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

  return (
    <div className="flex flex-1 min-w-0 flex-col bg-canvas overflow-hidden">
      {/* Header with Global / Project Scope Switcher */}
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

          <div className="flex flex-wrap items-center gap-2">
            {/* Global vs Project Scope Selector (mirrors Memory Workbench) */}
            <div className="inline-flex rounded-lg border border-hairline bg-rail p-0.5 text-xs">
              <button
                type="button"
                onClick={() => setScope('global')}
                className={`inline-flex items-center gap-1.5 rounded-md border px-3 py-1.5 font-medium transition-all ${
                  scope === 'global'
                    ? 'border-hairline-strong bg-elevated text-ink shadow-[0_1px_3px_rgba(0,0,0,0.12)]'
                    : 'border-transparent text-ink-secondary hover:text-ink hover:bg-hover/60'
                }`}
              >
                <Globe className="h-3.5 w-3.5" />
                <span>{t('skillsTools.scopeGlobal')}</span>
              </button>
              <button
                type="button"
                onClick={() => setScope('workspace')}
                className={`inline-flex items-center gap-1.5 rounded-md border px-3 py-1.5 font-medium transition-all ${
                  scope === 'workspace'
                    ? 'border-hairline-strong bg-elevated text-ink shadow-[0_1px_3px_rgba(0,0,0,0.12)]'
                    : 'border-transparent text-ink-secondary hover:text-ink hover:bg-hover/60'
                }`}
              >
                <FolderOpen className="h-3.5 w-3.5" />
                <span>{t('skillsTools.scopeWorkspace')}</span>
              </button>
            </div>

            {scope === 'workspace' && (
              <div className="w-52">
                <SimpleSelect
                  value={selectedWsId}
                  onValueChange={setSelectedWsId}
                  placeholder={t('skillsTools.selectWorkspace')}
                  options={
                    workspaces.length === 0
                      ? [{ value: '', label: t('common.none') }]
                      : workspaces.map((w) => ({ value: w.id, label: w.name }))
                  }
                />
              </div>
            )}

            <Button variant="secondary" size="sm" onClick={handleRefreshCurrent}>
              <RefreshCw className="h-3.5 w-3.5" />
              <span>{t('common.refresh')}</span>
            </Button>
          </div>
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
                        ? 'border-emerald-500/25 bg-emerald-500/10 text-emerald-500 dark:text-emerald-400'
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
        {scope === 'workspace' && !activeWorkspace && tab !== 'market' ? (
          <div className="flex flex-1 items-center justify-center p-8 text-center">
            <p className="text-sm text-ink-muted">{t('skillsTools.noWorkspacesHint')}</p>
          </div>
        ) : (
          <>
            {/* TAB 1: SCOPED PURE SKILL.md */}
            {tab === 'skills' && (
              <div className="flex flex-1 min-h-0 overflow-hidden">
                {/* Left Skill List */}
                <div className="w-[340px] shrink-0 border-r border-hairline flex flex-col bg-panel/30">
                  <div className="flex items-center justify-between gap-2 border-b border-hairline px-4 py-3">
                    <span className="text-xs font-medium text-ink-secondary">
                      {scope === 'global'
                        ? t('skillsTools.scopeGlobal')
                        : activeWorkspace?.name}{' '}
                      ({skills.length})
                    </span>
                    <Button size="sm" onClick={() => setShowNewSkillDialog(true)}>
                      <Plus className="h-3.5 w-3.5" />
                      <span>{t('skillsTools.newSkill')}</span>
                    </Button>
                  </div>

                  <div className="flex-1 overflow-y-auto p-3 space-y-2">
                    {loadingSkills ? (
                      <div className="flex items-center gap-2 p-4 text-xs text-ink-muted">
                        <Loader2 className="h-4 w-4 animate-spin" />
                        <span>{t('common.loading')}</span>
                      </div>
                    ) : skills.length === 0 ? (
                      <div className="rounded-xl border border-dashed border-hairline p-5 text-center space-y-3">
                        <p className="text-xs text-ink-muted leading-relaxed">
                          {t('skillsTools.skillEmpty')}
                        </p>
                        <Button
                          size="sm"
                          variant="secondary"
                          onClick={() => setTab('market')}
                        >
                          <Store className="h-3.5 w-3.5" />
                          <span>{t('skillsTools.tabMarket')}</span>
                        </Button>
                      </div>
                    ) : (
                      skills.map((sk) => {
                        const active =
                          selectedSkill?.key === sk.key && selectedSkill?.scope === sk.scope;
                        return (
                          <div
                            key={`${sk.scope}:${sk.key}`}
                            onClick={() => void handleSelectSkill(sk)}
                            className={`rounded-xl border p-3 cursor-pointer transition-colors space-y-1.5 ${
                              active
                                ? 'border-hairline-strong bg-active'
                                : 'border-hairline bg-elevated hover:border-hairline-strong'
                            }`}
                          >
                            <div className="flex items-center justify-between gap-2">
                              <div className="flex items-center gap-1.5 min-w-0">
                                <BookOpen className="h-3.5 w-3.5 text-ink-muted shrink-0" />
                                <span className="text-sm font-medium text-ink truncate">
                                  {sk.name || sk.key}
                                </span>
                              </div>
                              <div
                                className="flex items-center gap-1.5 shrink-0"
                                onClick={(e) => e.stopPropagation()}
                              >
                                <Switch
                                  checked={sk.enabled}
                                  onCheckedChange={(checked) =>
                                    void handleToggleSkill(sk, checked)
                                  }
                                />
                              </div>
                            </div>
                            <p className="text-xs text-ink-secondary line-clamp-2 leading-relaxed">
                              {sk.description || sk.key}
                            </p>
                            <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
                              <Badge variant="secondary" className="text-[10px]">
                                {sk.scope === 'global' ? t('common.global') : t('common.project')}
                              </Badge>
                              <Badge variant="secondary" className="text-[10px]">
                                {formatSourceLabel(sk.source_id)}
                              </Badge>
                              {sk.version && (
                                <Badge variant="secondary" className="text-[10px] font-mono">
                                  v{sk.version}
                                </Badge>
                              )}
                              <span className="font-mono text-[10px] text-ink-muted">
                                {sk.key}
                              </span>
                              {sk.scripts && sk.scripts.length > 0 && (
                                <Badge variant="secondary" className="text-[10px] font-mono">
                                  {t('details.capabilitiesScriptsCount', {
                                    count: sk.scripts.length,
                                  })}
                                </Badge>
                              )}
                            </div>
                          </div>
                        );
                      })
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
                                : t('common.project')}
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
                                  {t('skillsTools.skillReferences')} (
                                  {selectedSkill.references.length})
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

            {/* TAB 2: SCOPED MCP SERVERS */}
            {tab === 'mcp' && (
              <div className="flex-1 overflow-y-auto p-6">
                <div className="mx-auto max-w-4xl space-y-4">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-xs font-medium text-ink-muted">
                      {scope === 'global'
                        ? t('skillsTools.scopeGlobal')
                        : activeWorkspace?.name}{' '}
                      · {mcpServers.length}
                    </span>
                    <Button size="sm" onClick={openAddMcpDialog}>
                      <Plus className="h-3.5 w-3.5" />
                      <span>{t('skillsTools.addMcp')}</span>
                    </Button>
                  </div>

                  {loadingMcp ? (
                    <div className="flex items-center gap-2 py-8 text-xs text-ink-muted">
                      <Loader2 className="h-4 w-4 animate-spin" />
                      <span>{t('common.loading')}</span>
                    </div>
                  ) : mcpServers.length === 0 ? (
                    <div className="rounded-xl border border-dashed border-hairline p-8 text-center space-y-3">
                      <p className="text-sm text-ink-muted">{t('skillsTools.mcpEmpty')}</p>
                      <div className="flex items-center justify-center gap-2">
                        <Button size="sm" onClick={openAddMcpDialog}>
                          <Plus className="h-3.5 w-3.5" />
                          <span>{t('skillsTools.addMcp')}</span>
                        </Button>
                        <Button size="sm" variant="secondary" onClick={() => setTab('market')}>
                          <Store className="h-3.5 w-3.5" />
                          <span>{t('skillsTools.tabMarket')}</span>
                        </Button>
                      </div>
                    </div>
                  ) : (
                    <div className="space-y-3">
                      {mcpServers.map((srv) => {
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
                          <div
                            key={srv.id}
                            className="rounded-xl border border-hairline bg-elevated overflow-hidden"
                          >
                            <div className="p-4 flex flex-wrap items-start justify-between gap-3">
                              <div className="min-w-0 flex-1 space-y-1.5">
                                <div className="flex flex-wrap items-center gap-2">
                                  <span className={`h-2 w-2 rounded-full ${statusColor}`} />
                                  <Server className="h-4 w-4 text-ink-muted" />
                                  <span className="text-sm font-semibold text-ink">{srv.name}</span>
                                  <Badge variant="secondary" className="text-[10px]">
                                    {srv.scope === 'global'
                                      ? t('common.global')
                                      : t('common.project')}
                                  </Badge>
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
                                      {t('details.capabilitiesToolsCount', {
                                        count: srv.tool_count,
                                      })}
                                    </Badge>
                                  )}
                                </div>

                                {srv.description && (
                                  <p className="text-xs text-ink-secondary">{srv.description}</p>
                                )}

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
                                  disabled={busy}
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
                                      onCheckedChange={(checked) =>
                                        void handleToggleMcp(srv, checked)
                                      }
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
                                    {t('skillsTools.mcpDiscoveredTools', {
                                      count: srv.tools.length,
                                    })}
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
                                          <p className="text-[11px] text-ink-muted line-clamp-2">
                                            {tl.description}
                                          </p>
                                        )}
                                      </div>
                                    ))}
                                  </div>
                                )}
                              </div>
                            )}
                          </div>
                        );
                      })}
                    </div>
                  )}
                </div>
              </div>
            )}

            {/* TAB 3: UNIFIED TOOLS CATALOG */}
            {tab === 'tools' && (
              <div className="flex-1 overflow-y-auto p-6">
                <div className="mx-auto max-w-4xl space-y-5">
                  <div className="relative max-w-md">
                    <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-ink-muted" />
                    <Input
                      value={toolsQuery}
                      onChange={(e) => setToolsQuery(e.target.value)}
                      placeholder={t('skillsTools.toolsSearchPlaceholder')}
                      className="pl-9"
                    />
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
                                        : t('common.project')}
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

            {/* TAB 4: MARKETPLACE (OSS + CUSTOM GIT / HTTP SOURCES) */}
            {tab === 'market' && (
              <div className="flex-1 overflow-y-auto p-6">
                <div className="mx-auto max-w-5xl space-y-5">
                  <div className="flex flex-wrap items-center justify-between gap-3">
                    <div className="flex flex-wrap items-center gap-2 flex-1 min-w-[260px]">
                      <div className="relative flex-1 max-w-sm">
                        <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-ink-muted" />
                        <Input
                          value={marketQuery}
                          onChange={(e) => setMarketQuery(e.target.value)}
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
                            onClick={() => setMarketKind(k.id)}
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

                  {loadingMarket ? (
                    <div className="flex items-center gap-2 py-8 text-xs text-ink-muted">
                      <Loader2 className="h-4 w-4 animate-spin" />
                      <span>{t('common.loading')}</span>
                    </div>
                  ) : marketItems.length === 0 ? (
                    <p className="text-sm text-ink-muted py-6">{t('skillsTools.marketEmpty')}</p>
                  ) : (
                    <div className="grid gap-3.5 md:grid-cols-2">
                      {marketItems.map((item) => {
                        const installingGlobal = installingItemKey === `${item.id}:global`;
                        const installingWs = installingItemKey === `${item.id}:workspace`;
                        const reqBin = item.mcp_template?.requires_bin;
                        const binStatus = reqBin ? envByName.get(reqBin) : undefined;
                        const globalInstalled = findInstalledForMarketItem(item, 'global');
                        const globalUpdateAvailable = Boolean(
                          globalInstalled &&
                            item.version &&
                            globalInstalled.version &&
                            globalInstalled.version !== item.version
                        );
                        const wsInstalled = activeWorkspace
                          ? findInstalledForMarketItem(item, 'workspace')
                          : null;
                        const wsUpdateAvailable = Boolean(
                          wsInstalled &&
                            item.version &&
                            wsInstalled.version &&
                            wsInstalled.version !== item.version
                        );
                        return (
                          <div
                            key={item.id}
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
                                  disabled={installingGlobal || installingWs}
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

                              {activeWorkspace &&
                                (wsInstalled && !wsUpdateAvailable ? (
                                  <Button size="sm" variant="secondary" disabled>
                                    <CheckCircle2 className="h-3.5 w-3.5 text-emerald-500" />
                                    <span className="truncate max-w-[160px]">
                                      {t('skillsTools.marketAlreadyInstalled')} ({activeWorkspace.name})
                                    </span>
                                  </Button>
                                ) : (
                                  <Button
                                    size="sm"
                                    variant="secondary"
                                    disabled={installingGlobal || installingWs}
                                    onClick={() =>
                                      void handleInstallMarketItem(
                                        item,
                                        'workspace',
                                        activeWorkspace.id,
                                        wsUpdateAvailable
                                      )
                                    }
                                  >
                                    {installingWs ? (
                                      <Loader2 className="h-3.5 w-3.5 animate-spin" />
                                    ) : (
                                      <FolderOpen className="h-3.5 w-3.5" />
                                    )}
                                    <span className="truncate max-w-[160px]">
                                      {wsUpdateAvailable
                                        ? t('skillsTools.marketUpdateTo', {
                                            version: item.version || '',
                                          })
                                        : t('skillsTools.marketInstallProject', {
                                            name: activeWorkspace.name,
                                          })}
                                    </span>
                                  </Button>
                                ))}
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  )}
                </div>
              </div>
            )}
          </>
        )}
      </div>

      {/* Dialog: Create Pure SKILL.md */}
      <Dialog open={showNewSkillDialog} onOpenChange={setShowNewSkillDialog}>
        <DialogContent className="max-w-xl">
          <form onSubmit={handleCreateSkill} className="space-y-4">
            <DialogHeader>
              <DialogTitle>
                {t('skillsTools.newSkill')} (
                {scope === 'global'
                  ? t('skillsTools.scopeGlobal')
                  : activeWorkspace?.name || t('skillsTools.scopeWorkspace')}
                )
              </DialogTitle>
              <DialogDescription>{t('skillsTools.skillContentHint')}</DialogDescription>
            </DialogHeader>

            <div className="space-y-3">
              <div className="grid grid-cols-2 gap-3">
                <div className="space-y-1">
                  <label className="block text-xs text-ink-secondary">
                    {t('skillsTools.skillName')}
                  </label>
                  <Input
                    required
                    value={newSkillName}
                    onChange={(e) => setNewSkillName(e.target.value)}
                    placeholder={t('skillsTools.skillNamePlaceholder')}
                  />
                </div>
                <div className="space-y-1">
                  <label className="block text-xs text-ink-secondary">
                    {t('skillsTools.skillSlug')}
                  </label>
                  <Input
                    value={newSkillSlug}
                    onChange={(e) => setNewSkillSlug(e.target.value)}
                    placeholder={t('skillsTools.skillSlugPlaceholder')}
                    className="font-mono"
                  />
                </div>
              </div>

              <div className="space-y-1">
                <label className="block text-xs text-ink-secondary">
                  {t('skillsTools.skillDesc')}
                </label>
                <Input
                  required
                  value={newSkillDesc}
                  onChange={(e) => setNewSkillDesc(e.target.value)}
                  placeholder={t('skillsTools.skillDescPlaceholder')}
                />
              </div>

              <div className="space-y-1">
                <label className="block text-xs text-ink-secondary">
                  {t('skillsTools.skillTags')}
                </label>
                <Input
                  value={newSkillTags}
                  onChange={(e) => setNewSkillTags(e.target.value)}
                  placeholder="sop, review, go"
                />
              </div>

              <div className="space-y-1">
                <label className="block text-xs text-ink-secondary">
                  {t('skillsTools.skillContent')}
                </label>
                <textarea
                  rows={8}
                  value={newSkillBody}
                  onChange={(e) => setNewSkillBody(e.target.value)}
                  placeholder="## 执行步骤\n1. …"
                  className="owl-input font-mono text-xs leading-relaxed"
                />
              </div>
            </div>

            <DialogFooter>
              <Button
                type="button"
                variant="secondary"
                onClick={() => setShowNewSkillDialog(false)}
              >
                {t('common.cancel')}
              </Button>
              <Button type="submit" disabled={savingSkill}>
                {savingSkill ? t('common.saving') : t('common.create')}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Dialog: Add / Edit MCP Server */}
      <Dialog open={showMcpDialog} onOpenChange={setShowMcpDialog}>
        <DialogContent className="max-w-xl max-h-[88vh] overflow-y-auto">
          <form onSubmit={handleSaveMcp} className="space-y-4">
            <DialogHeader>
              <DialogTitle>
                {editingMcpId ? t('skillsTools.editMcp') : t('skillsTools.addMcp')}
              </DialogTitle>
            </DialogHeader>

            <div className="space-y-3">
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
                    {t('memory.scopeGlobal')} / {t('memory.scopeWorkspace')}
                  </label>
                  <SimpleSelect
                    value={mcpDraft.scope}
                    onValueChange={(v) =>
                      setMcpDraft({
                        ...mcpDraft,
                        scope: v as ExtensionScope,
                        workspace_id:
                          v === 'workspace'
                            ? mcpDraft.workspace_id || selectedWsId || workspaces[0]?.id || ''
                            : '',
                      })
                    }
                    options={[
                      { value: 'global', label: t('skillsTools.scopeGlobal') },
                      { value: 'workspace', label: t('skillsTools.scopeWorkspace') },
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
                      ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-400'
                      : 'border-rose-500/30 bg-rose-500/10 text-rose-400'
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
        </DialogContent>
      </Dialog>

      {/* Dialog: Manage Market Sources */}
      <Dialog open={showSourcesDialog} onOpenChange={setShowSourcesDialog}>
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle>{t('skillsTools.marketSourcesTitle')}</DialogTitle>
            <DialogDescription>{t('skillsTools.marketSourcesDesc')}</DialogDescription>
          </DialogHeader>

          <div className="space-y-4 pt-1">
            <div className="space-y-2 max-h-48 overflow-y-auto">
              {marketSources.map((src) => (
                <div
                  key={src.id}
                  className="flex items-center justify-between gap-2 rounded-lg border border-hairline bg-canvas px-3 py-2"
                >
                  <div className="min-w-0">
                    <div className="flex items-center gap-2">
                      <span className="text-xs font-medium text-ink">{src.name}</span>
                      <Badge variant="secondary" className="font-mono text-[10px]">
                        {src.kind}
                      </Badge>
                    </div>
                    {src.url && (
                      <p className="font-mono text-[11px] text-ink-muted truncate">{src.url}</p>
                    )}
                  </div>
                  {!src.builtin && (
                    <button
                      type="button"
                      onClick={() => void handleRemoveMarketSource(src.id)}
                      className="rounded p-1 text-ink-muted hover:text-rose-400"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  )}
                </div>
              ))}
            </div>

            <form onSubmit={handleAddMarketSource} className="space-y-2.5 border-t border-hairline pt-3">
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
