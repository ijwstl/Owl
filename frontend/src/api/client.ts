import type {
  ActivePluginFileEditor,
  ActivePluginSlot,
  ActivePluginTheme,
  AgentRuntimeConfig,
  AgentRuntimeView,
  AppInfo,
  ApprovalRecord,
  AuditEvent,
  BackgroundJob,
  BusEvent,
  ChannelBindingView,
  ChannelView,
  ComposedPrompt,
  CreateLANRoomInput,
  CreateRemoteHostInput,
  CreateScheduledTaskInput,
  DirBrowseResult,
  EffectiveConfig,
  FilePreviewResult,
  ImportDiff,
  JobLogResponse,
  JobPromoteAction,
  JoinLANRoomInput,
  LANApprovalPolicy,
  LANBoardCategory,
  LANBoardMutateInput,
  LANBoardSyncResponse,
  LANManagedHostInviteSpec,
  LANRoomAttachment,
  LANRoomDetailView,
  LANRoomRecord,
  LANSeatCreateSpec,
  LANSeatUpdateInput,
  LocalRemoteServerConfig,
  LocalRemoteServerStatus,
  LogEntry,
  LogFilter,
  MarketInstallResult,
  MarketItem,
  MarketSearchResult,
  MarketSource,
  MCPImportInput,
  MCPImportResult,
  MCPServerConfig,
  MCPServerView,
  MemoryCandidate,
  MemoryFileResponse,
  MemoryStorageMode,
  ModelProbeResult,
  ModelProviderConfig,
  ModelProviderView,
  ModelRoles,
  PluginKVEntry,
  PluginRecord,
  PluginSlotDescriptor,
  ProviderTestResult,
  RemoteHostView,
  RemoteModelMeta,
  RetrievalReindexResult,
  RetrievalStats,
  RuntimeBinaryStatus,
  RuntimeProbeResult,
  SaveSkillInput,
  ScheduledTask,
  ScheduledTaskRun,
  SearchHit,
  Session,
  SessionApprovalPolicy,
  SessionCapabilities,
  SessionEvent,
  SessionMode,
  SessionSearchHit,
  SessionStats,
  SkillImportResult,
  SkillRecord,
  TerminalCompletionResult,
  TerminalSessionMeta,
  TestChannelInput,
  TestChannelResult,
  ToolMetadata,
  TraySnapshot,
  UpdateChannelInput,
  UpdateRemoteHostInput,
  UpdateScheduledTaskInput,
  UploadedAttachment,
  UsageRange,
  UsageSummary,
  VCSActionResult,
  VCSCommitDetail,
  VCSCommitResult,
  VCSDiffResult,
  VCSHistoryResult,
  VCSRepoInfo,
  VCSStatusResult,
  UserProfile,
  Workspace,
  WorkspaceFileEntry,
  WorkspacePath,
  WorkspaceTreeEntry,
} from '../types/owl';

// Optional Wails v3 runtime presence detection (gracefully degrades in standalone Vite dev / browser mode).
interface WailsGlobal {
  Events?: {
    On?: (eventName: string, cb: (event: unknown) => void) => () => void;
  };
  Dialog?: {
    OpenFile?: (opts?: Record<string, unknown>) => Promise<string | string[]>;
  };
}

declare global {
  interface Window {
    wails?: WailsGlobal;
    _wails?: Record<string, unknown>;
    __OWL_API_BASE__?: string;
    __OWL_STREAM_BASE__?: string;
    __OWL_STREAM_TOKEN__?: string;
  }
}

export function isWailsRuntime(): boolean {
  if (typeof window === 'undefined') return false;
  return (
    (typeof window.wails === 'object' && window.wails !== null) ||
    (typeof window._wails === 'object' && window._wails !== null) ||
    window.location.protocol === 'wails:' ||
    window.location.hostname === 'wails.localhost' ||
    window.location.hostname.endsWith('.wails.localhost')
  );
}

let wailsRuntimeInitPromise: Promise<void> | null = null;

/**
 * Loads Wails v3's host-served `/wails/runtime.js` module when running inside the native
 * desktop WebView so Wails registers `wails:runtime:ready`, native drag-and-drop
 * (`window._wails.handlePlatformFileDrop`), and native event bridges.
 * Safely no-ops in standalone browser / Vite dev mode.
 */
export function ensureWailsRuntime(): Promise<void> {
  if (typeof window === 'undefined' || !isWailsRuntime()) {
    return Promise.resolve();
  }
  if (!wailsRuntimeInitPromise) {
    const runtimeUrl = '/wails/runtime.js';
    wailsRuntimeInitPromise = import(/* @vite-ignore */ runtimeUrl)
      .then((mod) => {
        if (mod && typeof mod === 'object' && !window.wails) {
          window.wails = mod as unknown as WailsGlobal;
        }
      })
      .catch(() => {
        // Ignore in headless/web builds where /wails/runtime.js is not mounted.
      });
  }
  return wailsRuntimeInitPromise;
}

export function isMacDesktop(): boolean {
  if (typeof window === 'undefined' || typeof navigator === 'undefined') return false;
  const isMac = /mac|darwin/i.test(navigator.platform || navigator.userAgent);
  if (!isMac) return false;
  return (
    isWailsRuntime() ||
    window.location.protocol === 'wails:' ||
    window.location.hostname === 'wails.localhost' ||
    window.location.hostname.endsWith('.wails.localhost')
  );
}

export class OwlApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly isLocked: boolean;
  readonly isOffline: boolean;

  constructor(
    message: string,
    opts: { status?: number; code?: string; isLocked?: boolean; isOffline?: boolean } = {}
  ) {
    super(message);
    this.name = 'OwlApiError';
    this.status = opts.status ?? 0;
    this.code = opts.code;
    this.isLocked = Boolean(opts.isLocked || this.status === 403 || opts.code === 'locked');
    this.isOffline = Boolean(opts.isOffline);
  }
}

export const LOCAL_HOST_ID = 'local';

let activeApiHostId = LOCAL_HOST_ID;

export function setActiveApiHost(hostId: string): void {
  activeApiHostId = hostId?.trim() || LOCAL_HOST_ID;
}

export function getActiveApiHost(): string {
  return activeApiHostId;
}

const API_BASE =
  (typeof window !== 'undefined' && window.__OWL_API_BASE__) ||
  (import.meta.env.VITE_OWL_API_BASE as string | undefined) ||
  '';

function getStreamBase(): string {
  if (typeof window !== 'undefined' && window.__OWL_STREAM_BASE__) {
    return window.__OWL_STREAM_BASE__;
  }
  return API_BASE;
}

function getStreamToken(): string {
  if (typeof window !== 'undefined' && window.__OWL_STREAM_TOKEN__) {
    return window.__OWL_STREAM_TOKEN__;
  }
  return '';
}

function appendStreamTokenQuery(url: string): string {
  const token = getStreamToken();
  if (!token) return url;
  const sep = url.includes('?') ? '&' : '?';
  return `${url}${sep}stream_token=${encodeURIComponent(token)}`;
}

export function localStreamUrl(path: string): string {
  if (path.startsWith('http://') || path.startsWith('https://')) return path;
  return appendStreamTokenQuery(`${getStreamBase()}${path}`);
}

export function hostStreamUrl(path: string, hostIdOverride?: string): string {
  if (path.startsWith('http://') || path.startsWith('https://')) return path;
  const base = getStreamBase();
  const targetHost = (hostIdOverride ?? activeApiHostId)?.trim() || LOCAL_HOST_ID;
  if (targetHost === LOCAL_HOST_ID) {
    return `${base}${path}`;
  }
  if (path.startsWith('/api/v1')) {
    return `${base}/api/v1/hosts/${encodeURIComponent(targetHost)}${path}`;
  }
  return `${base}${path}`;
}

export function localApiUrl(path: string): string {
  if (path.startsWith('http://') || path.startsWith('https://')) return path;
  return `${API_BASE}${path}`;
}

export function hostApiUrl(path: string, hostIdOverride?: string): string {
  if (path.startsWith('http://') || path.startsWith('https://')) return path;
  const targetHost = (hostIdOverride ?? activeApiHostId)?.trim() || LOCAL_HOST_ID;
  if (targetHost === LOCAL_HOST_ID) {
    return `${API_BASE}${path}`;
  }
  if (path.startsWith('/api/v1')) {
    return `${API_BASE}/api/v1/hosts/${encodeURIComponent(targetHost)}${path}`;
  }
  return `${API_BASE}${path}`;
}

interface RequestRouteOpts {
  hostId?: string;
  localOnly?: boolean;
}

function apiUrl(path: string, opts?: RequestRouteOpts): string {
  if (opts?.localOnly) return localApiUrl(path);
  return hostApiUrl(path, opts?.hostId);
}

async function requestJson<T>(
  path: string,
  init: RequestInit = {},
  routeOpts?: RequestRouteOpts
): Promise<T> {
  const headers = new Headers(init.headers);
  if (init.body !== undefined && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }

  let res: Response;
  try {
    res = await fetch(apiUrl(path, routeOpts), { ...init, headers });
  } catch {
    throw new OwlApiError('无法连接到 Owl 后端服务，请确认内核正在运行', {
      status: 0,
      code: 'offline',
      isOffline: true,
    });
  }

  const contentType = res.headers.get('content-type') || '';

  if (!res.ok) {
    let message = `请求失败 (${res.status})`;
    let code: string | undefined;
    try {
      if (contentType.includes('application/json')) {
        const body = (await res.json()) as { error?: string; message?: string; code?: string };
        message = body.error || body.message || message;
        code = body.code;
      } else {
        const text = await res.text();
        if (text.trim()) message = text.trim();
      }
    } catch {
      // keep default message
    }
    const isLocked =
      res.status === 403 ||
      code === 'locked' ||
      /locked|enterprise|read-?only/i.test(message);
    throw new OwlApiError(
      isLocked ? `配置项已被企业策略锁定：${message}` : message,
      { status: res.status, code: isLocked ? 'locked' : code, isLocked }
    );
  }

  if (res.status === 204) {
    return undefined as T;
  }

  if (contentType.includes('application/json')) {
    return (await res.json()) as T;
  }

  return (await res.text()) as unknown as T;
}

async function requestText(
  path: string,
  init: RequestInit = {},
  routeOpts?: RequestRouteOpts
): Promise<string> {
  let res: Response;
  try {
    res = await fetch(apiUrl(path, routeOpts), init);
  } catch {
    throw new OwlApiError('无法连接到 Owl 后端服务', { status: 0, isOffline: true });
  }
  if (!res.ok) {
    const text = await res.text().catch(() => '');
    throw new OwlApiError(text || `请求失败 (${res.status})`, { status: res.status });
  }
  return res.text();
}

async function requestBlob(
  path: string,
  init: RequestInit = {},
  routeOpts?: RequestRouteOpts
): Promise<Blob> {
  let res: Response;
  try {
    res = await fetch(apiUrl(path, routeOpts), init);
  } catch {
    throw new OwlApiError('无法连接到 Owl 后端服务', { status: 0, isOffline: true });
  }
  if (!res.ok) {
    const text = await res.text().catch(() => '');
    throw new OwlApiError(text || `下载失败 (${res.status})`, { status: res.status });
  }
  return res.blob();
}

function qs(params: Record<string, string | number | boolean | undefined | null>): string {
  const sp = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== null && v !== '') {
      sp.set(k, String(v));
    }
  }
  const s = sp.toString();
  return s ? `?${s}` : '';
}

function unwrapList<T>(data: T[] | { items?: T[]; data?: T[] } | null | undefined): T[] {
  if (Array.isArray(data)) return data;
  if (data && Array.isArray(data.items)) return data.items;
  if (data && Array.isArray(data.data)) return data.data;
  return [];
}

// ---- Download helpers ----

export interface SaveFileResult {
  saved: boolean;
  cancelled: boolean;
  path?: string;
}

export function downloadTextFile(filename: string, content: string, mimeType = 'text/plain;charset=utf-8'): void {
  const blob = new Blob([content], { type: mimeType });
  downloadBlob(filename, blob);
}

export function downloadBlob(filename: string, blob: Blob): void {
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  document.body.removeChild(a);
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

/**
 * Opens the native OS Save File dialog via Owl's backend and writes content to the user-selected path.
 * Falls back to browser download only when no native save dialog is available (HTTP 501).
 */
export async function saveTextFile(
  filename: string,
  content: string,
  opts?: { title?: string; mimeType?: string }
): Promise<SaveFileResult> {
  const resp = await fetch(localApiUrl('/api/v1/system/save-file'), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      title: opts?.title ?? '',
      filename,
      content,
    }),
  });
  if (resp.status === 501) {
    downloadTextFile(filename, content, opts?.mimeType ?? 'text/plain;charset=utf-8');
    return { saved: true, cancelled: false };
  }
  const text = await resp.text();
  if (!resp.ok) {
    let message = `${resp.status} ${resp.statusText}`;
    try {
      const parsed = JSON.parse(text) as { error?: string };
      if (parsed?.error) message = parsed.error;
    } catch {
      if (text.trim()) message = text.trim();
    }
    throw new Error(message);
  }
  const data = JSON.parse(text) as { saved?: boolean; cancelled?: boolean; path?: string };
  return {
    saved: Boolean(data.saved),
    cancelled: Boolean(data.cancelled),
    path: data.path,
  };
}

// ---- Typed Owl REST API Client ----

export const owlApi = {
  // App & Config
  getAppInfo(hostId?: string): Promise<AppInfo> {
    return requestJson<AppInfo>('/api/v1/app/info', {}, hostId ? { hostId } : undefined);
  },

  getConfig(hostId?: string): Promise<EffectiveConfig> {
    return requestJson<EffectiveConfig>('/api/v1/config', {}, hostId ? { hostId } : undefined);
  },

  patchConfig(patch: Record<string, unknown>, hostId?: string): Promise<EffectiveConfig> {
    return requestJson<EffectiveConfig>(
      '/api/v1/config',
      {
        method: 'PATCH',
        body: JSON.stringify(patch),
      },
      hostId ? { hostId } : undefined
    );
  },

  patchLocalConfig(patch: Record<string, unknown>): Promise<EffectiveConfig> {
    return requestJson<EffectiveConfig>(
      '/api/v1/config',
      {
        method: 'PATCH',
        body: JSON.stringify(patch),
      },
      { localOnly: true }
    );
  },

  browseDirs(path?: string, hostId?: string): Promise<DirBrowseResult> {
    return requestJson<DirBrowseResult>(
      `/api/v1/system/browse-dirs${qs({ path: path ?? '' })}`,
      {},
      hostId ? { hostId } : undefined
    );
  },

  async pickDirectories(opts?: { title?: string; multiple?: boolean }): Promise<string[]> {
    const res = await requestJson<{ paths?: string[] }>(
      '/api/v1/system/pick-directories',
      {
        method: 'POST',
        body: JSON.stringify({
          title: opts?.title ?? '',
          multiple: opts?.multiple ?? true,
        }),
      },
      { localOnly: true }
    );
    return Array.isArray(res?.paths) ? res.paths : [];
  },

  async pickFiles(opts?: { title?: string; multiple?: boolean }): Promise<string[]> {
    const res = await requestJson<{ paths?: string[] }>(
      '/api/v1/system/pick-files',
      {
        method: 'POST',
        body: JSON.stringify({
          title: opts?.title ?? '',
          multiple: opts?.multiple ?? true,
        }),
      },
      { localOnly: true }
    );
    return Array.isArray(res?.paths) ? res.paths : [];
  },

  async setWindowTheme(theme: 'dark' | 'light'): Promise<void> {
    try {
      await fetch(localApiUrl('/api/v1/system/theme'), {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ theme }),
      });
    } catch {
      // ignore if offline
    }
  },

  async toggleWindowMaximize(): Promise<void> {
    try {
      await fetch(localApiUrl('/api/v1/system/toggle-maximize'), {
        method: 'POST',
      });
    } catch {
      // ignore if offline
    }
  },

  async dispatchTrayAction(action: string, target?: string): Promise<void> {
    await requestJson<{ ok: boolean }>(
      '/api/v1/system/tray-action',
      {
        method: 'POST',
        body: JSON.stringify({ action, target: target ?? '' }),
      },
      { localOnly: true }
    );
  },

  async openDevTools(): Promise<{ ok: boolean; opened: boolean }> {
    return requestJson<{ ok: boolean; opened: boolean }>(
      '/api/v1/system/open-devtools',
      {
        method: 'POST',
      },
      { localOnly: true }
    );
  },

  // Workspaces
  async listWorkspaces(hostId?: string): Promise<Workspace[]> {
    const res = await requestJson<Workspace[] | { items?: Workspace[] }>(
      '/api/v1/workspaces',
      {},
      hostId ? { hostId } : undefined
    );
    return unwrapList(res);
  },

  async reorderWorkspaces(workspaceIds: string[], hostId?: string): Promise<Workspace[]> {
    const res = await requestJson<Workspace[] | { items?: Workspace[] }>(
      '/api/v1/workspaces/reorder',
      {
        method: 'PATCH',
        body: JSON.stringify({ workspace_ids: workspaceIds }),
      },
      hostId ? { hostId } : undefined
    );
    return unwrapList(res);
  },

  createWorkspace(
    input: {
      name: string;
      description?: string;
      paths?: { path: string; readonly?: boolean }[];
      memory_enabled?: boolean;
      memory_storage_mode?: MemoryStorageMode;
    },
    hostId?: string
  ): Promise<Workspace> {
    return requestJson<Workspace>(
      '/api/v1/workspaces',
      {
        method: 'POST',
        body: JSON.stringify(input),
      },
      hostId ? { hostId } : undefined
    );
  },

  updateWorkspace(
    id: string,
    input: { name?: string; description?: string }
  ): Promise<Workspace> {
    return requestJson<Workspace>(`/api/v1/workspaces/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: JSON.stringify(input),
    });
  },

  updateWorkspaceMemory(
    id: string,
    input: { memory_enabled?: boolean; memory_storage_mode?: MemoryStorageMode }
  ): Promise<Workspace> {
    return requestJson<Workspace>(`/api/v1/workspaces/${encodeURIComponent(id)}/memory`, {
      method: 'PATCH',
      body: JSON.stringify(input),
    });
  },

  addWorkspacePath(
    workspaceId: string,
    input: { path: string; readonly?: boolean },
    hostId?: string
  ): Promise<WorkspacePath> {
    return requestJson<WorkspacePath>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/paths`,
      {
        method: 'POST',
        body: JSON.stringify(input),
      },
      hostId ? { hostId } : undefined
    );
  },

  removeWorkspacePath(workspaceId: string, pathId: string): Promise<void> {
    return requestJson<void>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/paths/${encodeURIComponent(pathId)}`,
      { method: 'DELETE' }
    );
  },

  updateWorkspacePath(
    workspaceId: string,
    pathId: string,
    input: { readonly: boolean }
  ): Promise<WorkspacePath> {
    return requestJson<WorkspacePath>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/paths/${encodeURIComponent(pathId)}`,
      {
        method: 'PATCH',
        body: JSON.stringify(input),
      }
    );
  },

  deleteWorkspace(id: string, hostId?: string): Promise<void> {
    return requestJson<void>(
      `/api/v1/workspaces/${encodeURIComponent(id)}`,
      {
        method: 'DELETE',
      },
      hostId ? { hostId } : undefined
    );
  },

  openWorkspaceFolder(
    id: string,
    pathId?: string,
    hostId?: string
  ): Promise<{ ok: boolean; path?: string }> {
    return requestJson<{ ok: boolean; path?: string }>(
      `/api/v1/workspaces/${encodeURIComponent(id)}/open-folder`,
      {
        method: 'POST',
        body: JSON.stringify(pathId ? { path_id: pathId } : {}),
      },
      hostId ? { hostId } : undefined
    );
  },

  previewFile(params: {
    path: string;
    session_id?: string;
    workspace_id?: string;
  }): Promise<FilePreviewResult> {
    return requestJson<FilePreviewResult>(
      `/api/v1/workspaces/file-preview${qs({
        path: params.path,
        session_id: params.session_id,
        workspace_id: params.workspace_id,
      })}`
    );
  },

  rawFileUrl(params: {
    path: string;
    session_id?: string;
    workspace_id?: string;
  }): string {
    return apiUrl(
      `/api/v1/workspaces/file-raw${qs({
        path: params.path,
        session_id: params.session_id,
        workspace_id: params.workspace_id,
      })}`
    );
  },

  revealFile(input: {
    path: string;
    session_id?: string;
    workspace_id?: string;
  }): Promise<{ ok: boolean; path?: string }> {
    return requestJson<{ ok: boolean; path?: string }>('/api/v1/workspaces/reveal-file', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  async searchWorkspaceFiles(
    workspaceId: string,
    q?: string,
    limit = 30
  ): Promise<WorkspaceFileEntry[]> {
    const res = await requestJson<WorkspaceFileEntry[] | { items?: WorkspaceFileEntry[] }>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/files${qs({
        q: q ?? '',
        limit,
      })}`
    );
    return unwrapList(res);
  },

  async listWorkspaceTree(workspaceId: string, dir?: string): Promise<WorkspaceTreeEntry[]> {
    const res = await requestJson<WorkspaceTreeEntry[] | { items?: WorkspaceTreeEntry[] }>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/tree${qs({
        dir: dir ?? '',
      })}`
    );
    return unwrapList(res);
  },

  // Read-only Version Control (Git & SVN)
  async listVCSRepos(workspaceId: string): Promise<VCSRepoInfo[]> {
    const res = await requestJson<VCSRepoInfo[] | { items?: VCSRepoInfo[] }>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/vcs/repos`
    );
    return unwrapList(res);
  },

  getVCSStatus(workspaceId: string, pathId?: string): Promise<VCSStatusResult> {
    return requestJson<VCSStatusResult>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/vcs/status${qs({
        path_id: pathId ?? '',
      })}`
    );
  },

  getVCSWorkingDiff(
    workspaceId: string,
    params: { pathId?: string; file: string; section?: string }
  ): Promise<VCSDiffResult> {
    return requestJson<VCSDiffResult>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/vcs/diff${qs({
        path_id: params.pathId ?? '',
        file: params.file,
        section: params.section ?? '',
      })}`
    );
  },

  getVCSHistory(
    workspaceId: string,
    params: {
      pathId?: string;
      limit?: number;
      skip?: number;
      all?: boolean;
      beforeRev?: string;
    } = {}
  ): Promise<VCSHistoryResult> {
    return requestJson<VCSHistoryResult>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/vcs/history${qs({
        path_id: params.pathId ?? '',
        limit: params.limit,
        skip: params.skip,
        all: params.all === false ? '0' : '1',
        before_rev: params.beforeRev ?? '',
      })}`
    );
  },

  getVCSCommitDetail(
    workspaceId: string,
    params: { pathId?: string; hash: string }
  ): Promise<VCSCommitDetail> {
    return requestJson<VCSCommitDetail>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/vcs/commit${qs({
        path_id: params.pathId ?? '',
        hash: params.hash,
      })}`
    );
  },

  getVCSCommitDiff(
    workspaceId: string,
    params: { pathId?: string; hash: string; file?: string }
  ): Promise<VCSDiffResult> {
    return requestJson<VCSDiffResult>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/vcs/commit-diff${qs({
        path_id: params.pathId ?? '',
        hash: params.hash,
        file: params.file ?? '',
      })}`
    );
  },

  stageVCSFiles(
    workspaceId: string,
    input: { path_id?: string; files?: string[] }
  ): Promise<{ ok: boolean }> {
    return requestJson<{ ok: boolean }>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/vcs/stage`,
      {
        method: 'POST',
        body: JSON.stringify(input),
      }
    );
  },

  unstageVCSFiles(
    workspaceId: string,
    input: { path_id?: string; files?: string[] }
  ): Promise<{ ok: boolean }> {
    return requestJson<{ ok: boolean }>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/vcs/unstage`,
      {
        method: 'POST',
        body: JSON.stringify(input),
      }
    );
  },

  commitVCS(
    workspaceId: string,
    input: { path_id?: string; message: string }
  ): Promise<VCSCommitResult> {
    return requestJson<VCSCommitResult>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/vcs/commit`,
      {
        method: 'POST',
        body: JSON.stringify(input),
      }
    );
  },

  pullVCS(workspaceId: string, input: { path_id?: string } = {}): Promise<VCSActionResult> {
    return requestJson<VCSActionResult>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/vcs/pull`,
      {
        method: 'POST',
        body: JSON.stringify(input),
      }
    );
  },

  fetchVCS(workspaceId: string, input: { path_id?: string } = {}): Promise<VCSActionResult> {
    return requestJson<VCSActionResult>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/vcs/fetch`,
      {
        method: 'POST',
        body: JSON.stringify(input),
      }
    );
  },

  pushVCS(workspaceId: string, input: { path_id?: string } = {}): Promise<VCSActionResult> {
    return requestJson<VCSActionResult>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/vcs/push`,
      {
        method: 'POST',
        body: JSON.stringify(input),
      }
    );
  },

  discardVCSFiles(
    workspaceId: string,
    input: { path_id?: string; files: string[]; section?: string }
  ): Promise<{ ok: boolean }> {
    return requestJson<{ ok: boolean }>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/vcs/discard`,
      {
        method: 'POST',
        body: JSON.stringify(input),
      }
    );
  },

  deleteVCSFiles(
    workspaceId: string,
    input: { path_id?: string; files: string[]; section?: string }
  ): Promise<{ ok: boolean }> {
    return requestJson<{ ok: boolean }>(
      `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/vcs/delete`,
      {
        method: 'POST',
        body: JSON.stringify(input),
      }
    );
  },

  uploadAttachment(input: {
    session_id?: string;
    filename: string;
    mime_type?: string;
    data_base64: string;
  }): Promise<UploadedAttachment> {
    return requestJson<UploadedAttachment>('/api/v1/attachments', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  attachmentFileUrl(
    path: string,
    opts?: { sessionId?: string; workspaceId?: string }
  ): string {
    return apiUrl(
      `/api/v1/attachments/file${qs({
        path,
        session_id: opts?.sessionId,
        workspace_id: opts?.workspaceId,
      })}`
    );
  },

  // Sessions
  async listSessions(
    filter?: {
      workspace_id?: string;
      include_subagents?: boolean;
      limit?: number;
    },
    hostId?: string
  ): Promise<Session[]> {
    const res = await requestJson<Session[] | { items?: Session[] }>(
      `/api/v1/sessions${qs({
        workspace_id: filter?.workspace_id,
        include_subagents: filter?.include_subagents,
        limit: filter?.limit,
      })}`,
      {},
      hostId ? { hostId } : undefined
    );
    return unwrapList(res);
  },

  createSession(input: {
    mode?: SessionMode;
    workspace_id?: string;
    title?: string;
    incognito?: boolean;
    model_override?: string;
    thinking_effort?: string;
    runtime_id?: string;
  }): Promise<Session> {
    return requestJson<Session>('/api/v1/sessions', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  getSession(id: string): Promise<Session> {
    return requestJson<Session>(`/api/v1/sessions/${encodeURIComponent(id)}`);
  },

  renameSession(id: string, title: string, hostId?: string): Promise<Session> {
    return requestJson<Session>(
      `/api/v1/sessions/${encodeURIComponent(id)}/title`,
      {
        method: 'PATCH',
        body: JSON.stringify({ title }),
      },
      hostId ? { hostId } : undefined
    );
  },

  setSessionIncognito(id: string, incognito: boolean): Promise<Session> {
    return requestJson<Session>(`/api/v1/sessions/${encodeURIComponent(id)}/incognito`, {
      method: 'PATCH',
      body: JSON.stringify({ incognito }),
    });
  },

  setSessionModel(
    id: string,
    modelOverride: string,
    thinkingEffort?: string
  ): Promise<Session> {
    return requestJson<Session>(`/api/v1/sessions/${encodeURIComponent(id)}/model`, {
      method: 'PATCH',
      body: JSON.stringify(
        thinkingEffort !== undefined
          ? { model_override: modelOverride, thinking_effort: thinkingEffort }
          : { model_override: modelOverride }
      ),
    });
  },

  setSessionThinkingEffort(id: string, thinkingEffort: string): Promise<Session> {
    return requestJson<Session>(`/api/v1/sessions/${encodeURIComponent(id)}/thinking-effort`, {
      method: 'PATCH',
      body: JSON.stringify({ thinking_effort: thinkingEffort }),
    });
  },

  setSessionApprovalPolicy(id: string, approvalPolicy: SessionApprovalPolicy): Promise<Session> {
    return requestJson<Session>(`/api/v1/sessions/${encodeURIComponent(id)}/approval-policy`, {
      method: 'PATCH',
      body: JSON.stringify({ approval_policy: approvalPolicy }),
    });
  },

  setSessionRuntime(id: string, runtimeId: string): Promise<Session> {
    return requestJson<Session>(`/api/v1/sessions/${encodeURIComponent(id)}/runtime`, {
      method: 'PATCH',
      body: JSON.stringify({ runtime_id: runtimeId }),
    });
  },

  setSessionPinned(id: string, pinned: boolean, hostId?: string): Promise<Session> {
    return requestJson<Session>(
      `/api/v1/sessions/${encodeURIComponent(id)}/pin`,
      {
        method: 'PATCH',
        body: JSON.stringify({ pinned }),
      },
      hostId ? { hostId } : undefined
    );
  },

  async searchSessions(q: string, limit = 30): Promise<SessionSearchHit[]> {
    const res = await requestJson<SessionSearchHit[] | { items?: SessionSearchHit[] }>(
      `/api/v1/sessions/search${qs({ q, limit })}`
    );
    return unwrapList(res);
  },

  upgradeSession(id: string, workspaceId: string): Promise<Session> {
    return requestJson<Session>(`/api/v1/sessions/${encodeURIComponent(id)}/upgrade`, {
      method: 'POST',
      body: JSON.stringify({ workspace_id: workspaceId }),
    });
  },

  deleteSession(id: string, hostId?: string): Promise<void> {
    return requestJson<void>(
      `/api/v1/sessions/${encodeURIComponent(id)}`,
      {
        method: 'DELETE',
      },
      hostId ? { hostId } : undefined
    );
  },

  rewindSession(
    id: string,
    eventId: string
  ): Promise<{
    ok: boolean;
    session: Session;
    restored_content: string;
    deleted_count: number;
  }> {
    return requestJson(`/api/v1/sessions/${encodeURIComponent(id)}/rewind`, {
      method: 'POST',
      body: JSON.stringify({ event_id: eventId }),
    });
  },

  async getSessionEvents(id: string): Promise<SessionEvent[]> {
    const res = await requestJson<SessionEvent[] | { items?: SessionEvent[] }>(
      `/api/v1/sessions/${encodeURIComponent(id)}/events`
    );
    return unwrapList(res);
  },

  sendMessage(
    id: string,
    input: { content: string; source_channel?: string }
  ): Promise<{
    handled?: boolean;
    handled_as_cmd?: boolean;
    reply_text?: string;
    session_id?: string;
    export_format?: string;
    export_content?: string;
  }> {
    return requestJson(`/api/v1/sessions/${encodeURIComponent(id)}/messages`, {
      method: 'POST',
      body: JSON.stringify({
        content: input.content,
        source_channel: input.source_channel ?? 'channel:desktop',
      }),
    });
  },

  cancelSession(id: string): Promise<void> {
    return requestJson<void>(`/api/v1/sessions/${encodeURIComponent(id)}/cancel`, {
      method: 'POST',
    });
  },

  forkSession(
    id: string,
    input?: { up_to_event_id?: string; title?: string }
  ): Promise<Session> {
    return requestJson<Session>(`/api/v1/sessions/${encodeURIComponent(id)}/fork`, {
      method: 'POST',
      body: JSON.stringify(input ?? {}),
    });
  },

  getPromptPreview(id: string): Promise<ComposedPrompt> {
    return requestJson<ComposedPrompt>(
      `/api/v1/sessions/${encodeURIComponent(id)}/prompt-preview`
    );
  },

  getSessionStats(id: string): Promise<SessionStats> {
    return requestJson<SessionStats>(
      `/api/v1/sessions/${encodeURIComponent(id)}/stats`
    );
  },

  exportSession(id: string, format: 'jsonl' | 'md'): Promise<string> {
    return requestText(
      `/api/v1/sessions/${encodeURIComponent(id)}/export${qs({ format })}`
    );
  },

  // Approvals
  async listApprovals(sessionId?: string, hostId?: string): Promise<ApprovalRecord[]> {
    const res = await requestJson<ApprovalRecord[] | { items?: ApprovalRecord[] }>(
      `/api/v1/approvals${qs({ session_id: sessionId })}`,
      {},
      hostId ? { hostId } : undefined
    );
    return unwrapList(res);
  },

  resolveApproval(
    id: string,
    input: { approved: boolean; allow_session?: boolean; reject_reason?: string },
    hostId?: string
  ): Promise<ApprovalRecord> {
    return requestJson<ApprovalRecord>(
      `/api/v1/approvals/${encodeURIComponent(id)}/resolve`,
      {
        method: 'POST',
        body: JSON.stringify(input),
      },
      hostId ? { hostId } : undefined
    );
  },

  // Background Jobs
  async listJobs(sessionId?: string): Promise<BackgroundJob[]> {
    const res = await requestJson<BackgroundJob[] | { items?: BackgroundJob[] }>(
      `/api/v1/jobs${qs({ session_id: sessionId })}`
    );
    return unwrapList(res);
  },

  getJobLog(id: string, maxBytes = 65536): Promise<JobLogResponse> {
    return requestJson<JobLogResponse>(
      `/api/v1/jobs/${encodeURIComponent(id)}/log${qs({ max_bytes: maxBytes })}`
    );
  },

  setJobNotifyMode(
    id: string,
    notifyMode: 'wakeup_agent' | 'notify_only'
  ): Promise<BackgroundJob> {
    return requestJson<BackgroundJob>(
      `/api/v1/jobs/${encodeURIComponent(id)}/notify-mode`,
      {
        method: 'PATCH',
        body: JSON.stringify({ notify_mode: notifyMode }),
      }
    );
  },

  killJob(id: string): Promise<void> {
    return requestJson<void>(`/api/v1/jobs/${encodeURIComponent(id)}/kill`, {
      method: 'POST',
    });
  },

  decideJobPromotion(
    id: string,
    action: JobPromoteAction,
    extendSec?: number
  ): Promise<{ ok: boolean; job_id: string; action: JobPromoteAction }> {
    return requestJson<{ ok: boolean; job_id: string; action: JobPromoteAction }>(
      `/api/v1/jobs/${encodeURIComponent(id)}/promote-decision`,
      {
        method: 'POST',
        body: JSON.stringify({
          action,
          ...(extendSec && extendSec > 0 ? { extend_sec: extendSec } : {}),
        }),
      }
    );
  },

  // Memory
  getAgentsMd(): Promise<MemoryFileResponse> {
    return requestJson<MemoryFileResponse>('/api/v1/memory/agents');
  },

  saveAgentsMd(content: string): Promise<MemoryFileResponse> {
    return requestJson<MemoryFileResponse>('/api/v1/memory/agents', {
      method: 'PUT',
      body: JSON.stringify({ content }),
    });
  },

  getCoreMemory(params: {
    scope: 'global' | 'workspace';
    workspace_id?: string;
  }): Promise<MemoryFileResponse> {
    return requestJson<MemoryFileResponse>(`/api/v1/memory/core${qs(params)}`);
  },

  saveCoreMemory(input: {
    scope: 'global' | 'workspace';
    workspace_id?: string;
    content: string;
  }): Promise<MemoryFileResponse> {
    return requestJson<MemoryFileResponse>('/api/v1/memory/core', {
      method: 'PUT',
      body: JSON.stringify(input),
    });
  },

  getDailyMemory(params: {
    scope: 'global' | 'workspace';
    workspace_id?: string;
    date?: string;
  }): Promise<MemoryFileResponse> {
    return requestJson<MemoryFileResponse>(`/api/v1/memory/daily${qs(params)}`);
  },

  appendDailyMemory(input: {
    scope: 'global' | 'workspace';
    workspace_id?: string;
    date?: string;
    entry: string;
  }): Promise<MemoryFileResponse> {
    return requestJson<MemoryFileResponse>('/api/v1/memory/daily', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  async listMemoryCandidates(status = 'pending'): Promise<MemoryCandidate[]> {
    const res = await requestJson<MemoryCandidate[] | { items?: MemoryCandidate[] }>(
      `/api/v1/memory/candidates${qs({ status })}`
    );
    return unwrapList(res);
  },

  acceptMemoryCandidate(
    id: string,
    editedContent?: string
  ): Promise<MemoryCandidate> {
    return requestJson<MemoryCandidate>(
      `/api/v1/memory/candidates/${encodeURIComponent(id)}/accept`,
      {
        method: 'POST',
        body: JSON.stringify(
          editedContent !== undefined ? { content: editedContent } : {}
        ),
      }
    );
  },

  rejectMemoryCandidate(id: string): Promise<MemoryCandidate> {
    return requestJson<MemoryCandidate>(
      `/api/v1/memory/candidates/${encodeURIComponent(id)}/reject`,
      {
        method: 'POST',
        body: JSON.stringify({}),
      }
    );
  },

  async searchMemory(params: {
    q: string;
    scope?: string;
    workspace_id?: string;
    top_k?: number;
  }): Promise<SearchHit[]> {
    const res = await requestJson<SearchHit[] | { items?: SearchHit[] }>(
      `/api/v1/memory/search${qs(params)}`
    );
    return unwrapList(res);
  },

  // Model Providers & Roles
  async listModelProviders(): Promise<ModelProviderView[]> {
    const res = await requestJson<
      (ModelProviderView & { api_key_masked?: string })[] | { items?: (ModelProviderView & { api_key_masked?: string })[] }
    >('/api/v1/models/providers');
    return unwrapList(res).map((p) => ({
      ...p,
      api_key_mask: p.api_key_mask ?? p.api_key_masked,
    }));
  },

  upsertModelProvider(provider: ModelProviderConfig): Promise<ModelProviderView> {
    return requestJson<ModelProviderView>('/api/v1/models/providers', {
      method: 'POST',
      body: JSON.stringify(provider),
    });
  },

  deleteModelProvider(id: string): Promise<void> {
    return requestJson<void>(`/api/v1/models/providers/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  },

  setProviderApiKey(id: string, apiKey: string): Promise<{ api_key_mask?: string }> {
    return requestJson<{ api_key_mask?: string }>(
      `/api/v1/models/providers/${encodeURIComponent(id)}/apikey`,
      {
        method: 'PUT',
        body: JSON.stringify({ api_key: apiKey }),
      }
    );
  },

  deleteProviderApiKey(id: string): Promise<void> {
    return requestJson<void>(
      `/api/v1/models/providers/${encodeURIComponent(id)}/apikey`,
      { method: 'DELETE' }
    );
  },

  updateModelRoles(roles: ModelRoles): Promise<EffectiveConfig> {
    return requestJson<EffectiveConfig>('/api/v1/models/roles', {
      method: 'PUT',
      body: JSON.stringify(roles),
    });
  },

  testModelProvider(id: string): Promise<ProviderTestResult> {
    return requestJson<ProviderTestResult>(
      `/api/v1/models/providers/${encodeURIComponent(id)}/test`,
      { method: 'POST', body: JSON.stringify({}) }
    );
  },

  async fetchModels(input: {
    provider_id?: string;
    protocol?: string;
    base_url: string;
    api_key?: string;
    proxy_url?: string;
    extra_headers?: Record<string, string>;
  }): Promise<RemoteModelMeta[]> {
    const res = await requestJson<RemoteModelMeta[] | { items?: RemoteModelMeta[] }>(
      '/api/v1/models/fetch',
      {
        method: 'POST',
        body: JSON.stringify(input),
      }
    );
    return unwrapList(res);
  },

  async listProviderModels(id: string): Promise<RemoteModelMeta[]> {
    const res = await requestJson<RemoteModelMeta[] | { items?: RemoteModelMeta[] }>(
      `/api/v1/models/providers/${encodeURIComponent(id)}/models`
    );
    return unwrapList(res);
  },

  probeModel(input: {
    provider_id?: string;
    protocol?: string;
    base_url?: string;
    api_key?: string;
    proxy_url?: string;
    extra_headers?: Record<string, string>;
    model_id: string;
  }): Promise<ModelProbeResult> {
    return requestJson<ModelProbeResult>('/api/v1/models/probe', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  async saveDiagnosticsZip(opts?: { title?: string; filename?: string }): Promise<SaveFileResult> {
    const filename =
      opts?.filename ?? `owl-diagnostics-${new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19)}.zip`;
    const resp = await fetch(apiUrl('/api/v1/diagnostics/save-zip'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        title: opts?.title ?? '',
        filename,
      }),
    });
    if (resp.status === 501) {
      const blob = await this.exportDiagnosticsZip();
      downloadBlob(filename, blob);
      return { saved: true, cancelled: false };
    }
    const text = await resp.text();
    if (!resp.ok) {
      let message = `${resp.status} ${resp.statusText}`;
      try {
        const parsed = JSON.parse(text) as { error?: string };
        if (parsed?.error) message = parsed.error;
      } catch {
        if (text.trim()) message = text.trim();
      }
      throw new Error(message);
    }
    const data = JSON.parse(text) as { saved?: boolean; cancelled?: boolean; path?: string };
    return {
      saved: Boolean(data.saved),
      cancelled: Boolean(data.cancelled),
      path: data.path,
    };
  },

  // Diagnostics, Config Portability & Audit
  async exportConfig(opts: { include_secrets?: boolean; passphrase?: string }): Promise<string> {
    const raw = await requestText('/api/v1/diagnostics/config/export', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(opts),
    });
    try {
      const parsed = JSON.parse(raw) as { bundle?: string };
      if (typeof parsed?.bundle === 'string') {
        return parsed.bundle;
      }
    } catch {
      // raw bundle text
    }
    return raw;
  },

  previewConfigImport(bundleJson: string): Promise<ImportDiff> {
    return requestJson<ImportDiff>('/api/v1/diagnostics/config/preview-import', {
      method: 'POST',
      body: JSON.stringify({ bundle: bundleJson }),
    });
  },

  importConfig(input: {
    bundle: string;
    passphrase?: string;
  }): Promise<{ config?: EffectiveConfig; diff?: ImportDiff }> {
    return requestJson('/api/v1/diagnostics/config/import', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  async queryLogs(filter: LogFilter): Promise<LogEntry[]> {
    const res = await requestJson<LogEntry[] | { items?: LogEntry[] }>(
      `/api/v1/diagnostics/logs${qs({
        level: filter.level,
        component: filter.component,
        session_id: filter.session_id,
        query: filter.query,
        limit: filter.limit,
      })}`
    );
    return unwrapList(res);
  },

  exportDiagnosticsZip(): Promise<Blob> {
    return requestBlob('/api/v1/diagnostics/export-zip', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({}),
    });
  },

  async listAuditLogs(params?: {
    source?: string;
    session_id?: string;
    limit?: number;
  }): Promise<AuditEvent[]> {
    const res = await requestJson<AuditEvent[] | { items?: AuditEvent[] }>(
      `/api/v1/diagnostics/audit${qs({
        source: params?.source,
        session_id: params?.session_id,
        limit: params?.limit,
      })}`
    );
    return unwrapList(res);
  },

  // Plugins (UI slots & desktop shell themes live on the local Owl shell)
  async listPluginSlots(): Promise<PluginSlotDescriptor[]> {
    const res = await requestJson<PluginSlotDescriptor[] | { items?: PluginSlotDescriptor[] }>(
      '/api/v1/plugins/slots',
      {},
      { localOnly: true }
    );
    return unwrapList(res);
  },

  // Phase 2: Session Active Capabilities
  getSessionCapabilities(sessionId: string): Promise<SessionCapabilities> {
    return requestJson<SessionCapabilities>(
      `/api/v1/sessions/${encodeURIComponent(sessionId)}/capabilities`
    );
  },

  // Phase 2: Hybrid Retrieval Stats & Vector Reindex
  getRetrievalStats(): Promise<RetrievalStats> {
    return requestJson<RetrievalStats>('/api/v1/retrieval/stats');
  },

  reindexRetrieval(): Promise<RetrievalReindexResult> {
    return requestJson<RetrievalReindexResult>('/api/v1/retrieval/reindex', {
      method: 'POST',
      body: JSON.stringify({}),
    });
  },

  // Phase 2: Scoped Pure SKILL.md Runtime
  async listSkills(params?: {
    scope?: 'global' | 'workspace' | 'all';
    workspace_id?: string;
  }): Promise<SkillRecord[]> {
    const res = await requestJson<SkillRecord[] | { items?: SkillRecord[] }>(
      `/api/v1/skills${qs({
        scope: params?.scope,
        workspace_id: params?.workspace_id,
      })}`
    );
    return unwrapList(res);
  },

  getSkill(
    key: string,
    params?: { scope?: 'global' | 'workspace' | 'all'; workspace_id?: string }
  ): Promise<SkillRecord> {
    return requestJson<SkillRecord>(
      `/api/v1/skills/${encodeURIComponent(key)}${qs({
        scope: params?.scope,
        workspace_id: params?.workspace_id,
      })}`
    );
  },

  saveSkill(input: SaveSkillInput): Promise<SkillRecord> {
    return requestJson<SkillRecord>('/api/v1/skills', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  importSkillZip(input: {
    scope: 'global' | 'workspace';
    workspace_id?: string;
    filename: string;
    data_base64: string;
  }): Promise<SkillImportResult> {
    return requestJson<SkillImportResult>('/api/v1/skills/import-zip', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  importSkillGitHub(input: {
    scope: 'global' | 'workspace';
    workspace_id?: string;
    url: string;
  }): Promise<SkillImportResult> {
    return requestJson<SkillImportResult>('/api/v1/skills/import-github', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  setSkillEnabled(
    key: string,
    input: { scope: 'global' | 'workspace'; workspace_id?: string; enabled: boolean }
  ): Promise<{ ok: boolean }> {
    return requestJson<{ ok: boolean }>(
      `/api/v1/skills/${encodeURIComponent(key)}/enabled`,
      {
        method: 'PATCH',
        body: JSON.stringify(input),
      }
    );
  },

  deleteSkill(
    key: string,
    params: { scope: 'global' | 'workspace'; workspace_id?: string }
  ): Promise<void> {
    return requestJson<void>(
      `/api/v1/skills/${encodeURIComponent(key)}${qs({
        scope: params.scope,
        workspace_id: params.workspace_id,
      })}`,
      { method: 'DELETE' }
    );
  },

  // Phase 2: Scoped MCP Client & Runtime Environment Probe
  async probeMCPEnv(): Promise<RuntimeBinaryStatus[]> {
    const res = await requestJson<RuntimeBinaryStatus[] | { items?: RuntimeBinaryStatus[] }>(
      '/api/v1/mcp/env'
    );
    return unwrapList(res);
  },

  async listMCPServers(params?: {
    scope?: 'global' | 'workspace' | 'all';
    workspace_id?: string;
  }): Promise<MCPServerView[]> {
    const res = await requestJson<MCPServerView[] | { items?: MCPServerView[] }>(
      `/api/v1/mcp/servers${qs({
        scope: params?.scope,
        workspace_id: params?.workspace_id,
      })}`
    );
    return unwrapList(res);
  },

  createMCPServer(cfg: MCPServerConfig): Promise<MCPServerView> {
    return requestJson<MCPServerView>('/api/v1/mcp/servers', {
      method: 'POST',
      body: JSON.stringify(cfg),
    });
  },

  updateMCPServer(id: string, cfg: MCPServerConfig): Promise<MCPServerView> {
    return requestJson<MCPServerView>(`/api/v1/mcp/servers/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify(cfg),
    });
  },

  deleteMCPServer(id: string): Promise<void> {
    return requestJson<void>(`/api/v1/mcp/servers/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  },

  setMCPServerEnabled(id: string, enabled: boolean): Promise<MCPServerView> {
    return requestJson<MCPServerView>(
      `/api/v1/mcp/servers/${encodeURIComponent(id)}/enabled`,
      {
        method: 'PATCH',
        body: JSON.stringify({ enabled }),
      }
    );
  },

  connectMCPServer(id: string): Promise<MCPServerView> {
    return requestJson<MCPServerView>(
      `/api/v1/mcp/servers/${encodeURIComponent(id)}/connect`,
      { method: 'POST', body: JSON.stringify({}) }
    );
  },

  disconnectMCPServer(id: string): Promise<{ ok: boolean }> {
    return requestJson<{ ok: boolean }>(
      `/api/v1/mcp/servers/${encodeURIComponent(id)}/disconnect`,
      { method: 'POST', body: JSON.stringify({}) }
    );
  },

  testMCPServer(cfg: MCPServerConfig): Promise<MCPServerView> {
    return requestJson<MCPServerView>('/api/v1/mcp/test', {
      method: 'POST',
      body: JSON.stringify(cfg),
    });
  },

  importMCPServers(input: MCPImportInput): Promise<MCPImportResult> {
    return requestJson<MCPImportResult>('/api/v1/mcp/import', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  // Phase 2: Unified Tools Registry
  async listTools(params?: {
    scope?: 'global' | 'workspace';
    workspace_id?: string;
  }): Promise<ToolMetadata[]> {
    const res = await requestJson<ToolMetadata[] | { items?: ToolMetadata[] }>(
      `/api/v1/tools${qs({
        scope: params?.scope,
        workspace_id: params?.workspace_id,
      })}`
    );
    return unwrapList(res);
  },

  setToolEnabled(
    name: string,
    input: { scope: 'global' | 'workspace'; workspace_id?: string; enabled: boolean }
  ): Promise<{ ok: boolean }> {
    return requestJson<{ ok: boolean }>(
      `/api/v1/tools/${encodeURIComponent(name)}/enabled`,
      {
        method: 'PATCH',
        body: JSON.stringify(input),
      }
    );
  },

  // Phase 2: Pluggable Open-Source / Enterprise Marketplace
  async listMarketSources(): Promise<MarketSource[]> {
    const res = await requestJson<MarketSource[] | { items?: MarketSource[] }>(
      '/api/v1/market/sources'
    );
    return unwrapList(res);
  },

  addMarketSource(src: {
    name: string;
    kind: 'http_json' | 'git_raw';
    url: string;
    enabled?: boolean;
  }): Promise<MarketSource> {
    return requestJson<MarketSource>('/api/v1/market/sources', {
      method: 'POST',
      body: JSON.stringify({ ...src, enabled: src.enabled ?? true }),
    });
  },

  removeMarketSource(id: string): Promise<void> {
    return requestJson<void>(`/api/v1/market/sources/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  },

  async searchMarketItems(params?: {
    q?: string;
    kind?: '' | 'skill' | 'mcp';
    source_id?: string;
  }): Promise<MarketItem[]> {
    const res = await requestJson<MarketItem[] | { items?: MarketItem[] }>(
      `/api/v1/market/items${qs({
        q: params?.q,
        kind: params?.kind,
        source_id: params?.source_id,
      })}`
    );
    return unwrapList(res);
  },

  async searchMarketPage(params?: {
    q?: string;
    kind?: '' | 'skill' | 'mcp';
    source_id?: string;
    tag?: string;
    page?: number;
    page_size?: number;
  }): Promise<MarketSearchResult> {
    const res = await requestJson<MarketSearchResult>(
      `/api/v1/market/search${qs({
        q: params?.q,
        kind: params?.kind,
        source_id: params?.source_id,
        tag: params?.tag,
        page: params?.page,
        page_size: params?.page_size,
      })}`
    );
    return {
      items: Array.isArray(res?.items) ? res.items : [],
      total: typeof res?.total === 'number' ? res.total : 0,
      page: typeof res?.page === 'number' && res.page > 0 ? res.page : params?.page ?? 1,
      page_size:
        typeof res?.page_size === 'number' && res.page_size > 0
          ? res.page_size
          : params?.page_size ?? 12,
      has_more: Boolean(res?.has_more),
    };
  },

  installMarketItem(input: {
    item_id: string;
    scope: 'global' | 'workspace';
    workspace_id?: string;
    force_update?: boolean;
  }): Promise<MarketInstallResult> {
    return requestJson<MarketInstallResult>('/api/v1/market/install', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  // Scheduled Tasks
  async listSchedules(): Promise<ScheduledTask[]> {
    const res = await requestJson<ScheduledTask[] | { items?: ScheduledTask[] }>('/api/v1/schedules');
    return unwrapList(res);
  },

  createSchedule(input: CreateScheduledTaskInput): Promise<ScheduledTask> {
    return requestJson<ScheduledTask>('/api/v1/schedules', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  updateSchedule(id: string, input: UpdateScheduledTaskInput): Promise<ScheduledTask> {
    return requestJson<ScheduledTask>(`/api/v1/schedules/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify(input),
    });
  },

  setScheduleEnabled(id: string, enabled: boolean): Promise<ScheduledTask> {
    return requestJson<ScheduledTask>(`/api/v1/schedules/${encodeURIComponent(id)}/enabled`, {
      method: 'PATCH',
      body: JSON.stringify({ enabled }),
    });
  },

  deleteSchedule(id: string): Promise<void> {
    return requestJson<void>(`/api/v1/schedules/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  },

  runScheduleNow(id: string): Promise<ScheduledTaskRun> {
    return requestJson<ScheduledTaskRun>(`/api/v1/schedules/${encodeURIComponent(id)}/run`, {
      method: 'POST',
      body: JSON.stringify({}),
    });
  },

  async listScheduleRuns(id: string, limit = 20): Promise<ScheduledTaskRun[]> {
    const res = await requestJson<ScheduledTaskRun[] | { items?: ScheduledTaskRun[] }>(
      `/api/v1/schedules/${encodeURIComponent(id)}/runs${qs({ limit })}`
    );
    return unwrapList(res);
  },

  // Usage Analytics
  getUsageSummary(range: UsageRange = '7d'): Promise<UsageSummary> {
    return requestJson<UsageSummary>(`/api/v1/analytics/usage${qs({ range })}`);
  },

  getTraySnapshot(): Promise<TraySnapshot> {
    return requestJson<TraySnapshot>('/api/v1/analytics/tray');
  },

  // Embedded Interactive Terminals
  async listTerminals(includeOutput = false): Promise<TerminalSessionMeta[]> {
    const res = await requestJson<TerminalSessionMeta[] | { items?: TerminalSessionMeta[] }>(
      `/api/v1/terminals${qs({ include_output: includeOutput ? '1' : undefined })}`
    );
    return unwrapList(res);
  },

  createTerminal(input: {
    workspace_id?: string;
    title?: string;
    cwd?: string;
    cols?: number;
    rows?: number;
  }): Promise<TerminalSessionMeta> {
    return requestJson<TerminalSessionMeta>('/api/v1/terminals', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  getTerminal(id: string): Promise<TerminalSessionMeta> {
    return requestJson<TerminalSessionMeta>(`/api/v1/terminals/${encodeURIComponent(id)}`);
  },

  writeTerminal(id: string, data: string): Promise<void> {
    return requestJson<void>(`/api/v1/terminals/${encodeURIComponent(id)}/input`, {
      method: 'POST',
      body: JSON.stringify({ data }),
    });
  },

  resizeTerminal(id: string, cols: number, rows: number): Promise<void> {
    return requestJson<void>(`/api/v1/terminals/${encodeURIComponent(id)}/resize`, {
      method: 'POST',
      body: JSON.stringify({ cols, rows }),
    });
  },

  interruptTerminal(id: string): Promise<void> {
    return requestJson<void>(`/api/v1/terminals/${encodeURIComponent(id)}/interrupt`, {
      method: 'POST',
    });
  },

  clearTerminal(id: string): Promise<void> {
    return requestJson<void>(`/api/v1/terminals/${encodeURIComponent(id)}/clear`, {
      method: 'POST',
    });
  },

  completeTerminal(id: string, line: string): Promise<TerminalCompletionResult> {
    return requestJson<TerminalCompletionResult>(
      `/api/v1/terminals/${encodeURIComponent(id)}/complete`,
      {
        method: 'POST',
        body: JSON.stringify({ line }),
      }
    );
  },

  closeTerminal(id: string): Promise<void> {
    return requestJson<void>(`/api/v1/terminals/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  },

  // Unified Plugin System (Phase 3 - desktop UI slots & themes stay on local shell)
  async listPlugins(): Promise<PluginRecord[]> {
    const res = await requestJson<PluginRecord[] | { items?: PluginRecord[] }>(
      '/api/v1/plugins',
      {},
      { localOnly: true }
    );
    return unwrapList(res);
  },

  async listActivePluginSlots(): Promise<ActivePluginSlot[]> {
    const res = await requestJson<ActivePluginSlot[] | { items?: ActivePluginSlot[] }>(
      '/api/v1/plugins/active-slots',
      {},
      { localOnly: true }
    );
    return unwrapList(res);
  },

  async listPluginThemes(): Promise<ActivePluginTheme[]> {
    const res = await requestJson<ActivePluginTheme[] | { items?: ActivePluginTheme[] }>(
      '/api/v1/plugins/themes',
      {},
      { localOnly: true }
    );
    return unwrapList(res);
  },

  async listPluginFileEditors(): Promise<ActivePluginFileEditor[]> {
    const res = await requestJson<ActivePluginFileEditor[] | { items?: ActivePluginFileEditor[] }>(
      '/api/v1/plugins/file-editors',
      {},
      { localOnly: true }
    );
    return unwrapList(res);
  },

  installPluginFromDir(path: string): Promise<PluginRecord> {
    return requestJson<PluginRecord>('/api/v1/plugins/install-dir', {
      method: 'POST',
      body: JSON.stringify({ path }),
    });
  },

  installPluginFromZip(zipBase64: string): Promise<PluginRecord> {
    return requestJson<PluginRecord>('/api/v1/plugins/install-zip', {
      method: 'POST',
      body: JSON.stringify({ zip_base64: zipBase64 }),
    });
  },

  enablePlugin(id: string): Promise<PluginRecord> {
    return requestJson<PluginRecord>(`/api/v1/plugins/${encodeURIComponent(id)}/enable`, {
      method: 'POST',
    });
  },

  disablePlugin(id: string): Promise<PluginRecord> {
    return requestJson<PluginRecord>(`/api/v1/plugins/${encodeURIComponent(id)}/disable`, {
      method: 'POST',
    });
  },

  restartPlugin(id: string): Promise<PluginRecord> {
    return requestJson<PluginRecord>(`/api/v1/plugins/${encodeURIComponent(id)}/restart`, {
      method: 'POST',
    });
  },

  uninstallPlugin(id: string): Promise<void> {
    return requestJson<void>(`/api/v1/plugins/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  },

  updatePluginConfig(id: string, config: Record<string, unknown>): Promise<PluginRecord> {
    return requestJson<PluginRecord>(`/api/v1/plugins/${encodeURIComponent(id)}/config`, {
      method: 'PATCH',
      body: JSON.stringify({ config }),
    });
  },

  async invokePluginCommand(
    id: string,
    command: string,
    payload?: Record<string, unknown>
  ): Promise<unknown> {
    const res = await requestJson<{ ok: boolean; result?: unknown }>(
      `/api/v1/plugins/${encodeURIComponent(id)}/command`,
      {
        method: 'POST',
        body: JSON.stringify({ command, payload }),
      }
    );
    return res?.result;
  },

  async callPluginSDK(
    id: string,
    method: string,
    params?: Record<string, unknown>
  ): Promise<unknown> {
    const res = await requestJson<{ ok: boolean; result?: unknown }>(
      `/api/v1/plugins/${encodeURIComponent(id)}/sdk`,
      {
        method: 'POST',
        body: JSON.stringify({ method, params }),
      }
    );
    return res?.result;
  },

  async listPluginKV(id: string): Promise<PluginKVEntry[]> {
    const res = await requestJson<PluginKVEntry[] | { items?: PluginKVEntry[] }>(
      `/api/v1/plugins/${encodeURIComponent(id)}/kv`
    );
    return unwrapList(res);
  },

  // ---- Messaging Channels ----

  async listChannels(): Promise<ChannelView[]> {
    const res = await requestJson<ChannelView[] | { items?: ChannelView[] }>('/api/v1/channels');
    return unwrapList(res);
  },

  getChannel(key: string): Promise<ChannelView> {
    return requestJson<ChannelView>(`/api/v1/channels/${encodeURIComponent(key)}`);
  },

  updateChannel(key: string, input: UpdateChannelInput): Promise<ChannelView> {
    return requestJson<ChannelView>(`/api/v1/channels/${encodeURIComponent(key)}`, {
      method: 'PUT',
      body: JSON.stringify(input),
    });
  },

  startChannel(key: string): Promise<ChannelView> {
    return requestJson<ChannelView>(`/api/v1/channels/${encodeURIComponent(key)}/start`, {
      method: 'POST',
    });
  },

  stopChannel(key: string): Promise<ChannelView> {
    return requestJson<ChannelView>(`/api/v1/channels/${encodeURIComponent(key)}/stop`, {
      method: 'POST',
    });
  },

  testChannel(key: string, input?: TestChannelInput): Promise<TestChannelResult> {
    return requestJson<TestChannelResult>(`/api/v1/channels/${encodeURIComponent(key)}/test`, {
      method: 'POST',
      body: JSON.stringify(input ?? {}),
    });
  },

  async listChannelBindings(key: string): Promise<ChannelBindingView[]> {
    const res = await requestJson<ChannelBindingView[] | { items?: ChannelBindingView[] }>(
      `/api/v1/channels/${encodeURIComponent(key)}/bindings`
    );
    return unwrapList(res);
  },

  deleteChannelBinding(key: string, externalChatId: string): Promise<{ ok: boolean }> {
    return requestJson<{ ok: boolean }>(
      `/api/v1/channels/${encodeURIComponent(key)}/bindings${qs({
        external_chat_id: externalChatId,
      })}`,
      {
        method: 'DELETE',
      }
    );
  },
  // ---- Pluggable Agent Runtimes (Phase 5A: Native + ACP) ----

  async listRuntimes(hostId?: string): Promise<AgentRuntimeView[]> {
    const res = await requestJson<AgentRuntimeView[] | { items?: AgentRuntimeView[] }>(
      '/api/v1/runtimes',
      {},
      hostId ? { hostId } : undefined
    );
    return unwrapList(res);
  },

  createRuntime(input: Partial<AgentRuntimeConfig>): Promise<AgentRuntimeView> {
    return requestJson<AgentRuntimeView>('/api/v1/runtimes', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  updateRuntime(id: string, input: Partial<AgentRuntimeConfig>): Promise<AgentRuntimeView> {
    return requestJson<AgentRuntimeView>(`/api/v1/runtimes/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify(input),
    });
  },

  deleteRuntime(id: string): Promise<{ ok: boolean }> {
    return requestJson<{ ok: boolean }>(`/api/v1/runtimes/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  },

  probeRuntime(id: string): Promise<RuntimeProbeResult> {
    return requestJson<RuntimeProbeResult>(`/api/v1/runtimes/${encodeURIComponent(id)}/probe`, {
      method: 'POST',
    });
  },

  // ---- Unified User Profile & LAN Multi-Owl Group Rooms (Phase 5B) ----

  getUserProfile(): Promise<UserProfile> {
    return requestJson<UserProfile>('/api/v1/user/profile');
  },

  updateUserProfile(input: Partial<UserProfile>): Promise<UserProfile> {
    return requestJson<UserProfile>('/api/v1/user/profile', {
      method: 'PUT',
      body: JSON.stringify(input),
    });
  },

  async listLANRooms(hostId?: string): Promise<LANRoomRecord[]> {
    const res = await requestJson<LANRoomRecord[] | { items?: LANRoomRecord[] }>(
      '/api/v1/lan-rooms',
      {},
      hostId ? { hostId } : undefined
    );
    return unwrapList(res);
  },

  getLANRoom(roomId: string): Promise<LANRoomDetailView> {
    return requestJson<LANRoomDetailView>(`/api/v1/lan-rooms/${encodeURIComponent(roomId)}`);
  },

  getLANRoomBySession(sessionId: string): Promise<LANRoomDetailView> {
    return requestJson<LANRoomDetailView>(
      `/api/v1/lan-rooms/by-session/${encodeURIComponent(sessionId)}`
    );
  },

  createLANRoom(input: CreateLANRoomInput): Promise<LANRoomDetailView> {
    return requestJson<LANRoomDetailView>('/api/v1/lan-rooms', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  joinLANRoom(input: JoinLANRoomInput): Promise<LANRoomDetailView> {
    return requestJson<LANRoomDetailView>('/api/v1/lan-rooms/join', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  updateLANRoomPolicy(
    roomId: string,
    approvalPolicy?: LANApprovalPolicy,
    maxAutoHops?: number
  ): Promise<LANRoomDetailView> {
    return requestJson<LANRoomDetailView>(
      `/api/v1/lan-rooms/${encodeURIComponent(roomId)}/policy`,
      {
        method: 'PATCH',
        body: JSON.stringify({
          ...(approvalPolicy ? { approval_policy: approvalPolicy } : {}),
          ...(maxAutoHops !== undefined ? { max_auto_hops: maxAutoHops } : {}),
        }),
      }
    );
  },

  dissolveLANRoom(roomId: string, reason?: string): Promise<LANRoomDetailView> {
    return requestJson<LANRoomDetailView>(
      `/api/v1/lan-rooms/${encodeURIComponent(roomId)}/dissolve`,
      {
        method: 'POST',
        body: JSON.stringify({ reason }),
      }
    );
  },

  leaveLANRoom(roomId: string): Promise<LANRoomDetailView> {
    return requestJson<LANRoomDetailView>(
      `/api/v1/lan-rooms/${encodeURIComponent(roomId)}/leave`,
      {
        method: 'POST',
      }
    );
  },

  postLANRoomMessage(
    roomId: string,
    content: string,
    attachments?: LANRoomAttachment[]
  ): Promise<{ ok: boolean }> {
    return requestJson<{ ok: boolean }>(
      `/api/v1/lan-rooms/${encodeURIComponent(roomId)}/messages`,
      {
        method: 'POST',
        body: JSON.stringify({ content, attachments }),
      }
    );
  },

  sendLANRoomDraft(
    roomId: string,
    draftId: string,
    content?: string
  ): Promise<{ ok: boolean }> {
    return requestJson<{ ok: boolean }>(
      `/api/v1/lan-rooms/${encodeURIComponent(roomId)}/drafts/${encodeURIComponent(draftId)}/send`,
      {
        method: 'POST',
        body: JSON.stringify({ content }),
      }
    );
  },

  discardLANRoomDraft(roomId: string, draftId: string): Promise<{ ok: boolean }> {
    return requestJson<{ ok: boolean }>(
      `/api/v1/lan-rooms/${encodeURIComponent(roomId)}/drafts/${encodeURIComponent(draftId)}`,
      {
        method: 'DELETE',
      }
    );
  },

  decideLANRoomTask(
    roomId: string,
    taskId: string,
    approve: boolean
  ): Promise<{ ok: boolean }> {
    return requestJson<{ ok: boolean }>(
      `/api/v1/lan-rooms/${encodeURIComponent(roomId)}/tasks/${encodeURIComponent(taskId)}/decide`,
      {
        method: 'POST',
        body: JSON.stringify({ approve }),
      }
    );
  },

  upgradeLANRoomToLAN(roomId: string): Promise<LANRoomDetailView> {
    return requestJson<LANRoomDetailView>(
      `/api/v1/lan-rooms/${encodeURIComponent(roomId)}/upgrade-lan`,
      { method: 'POST', body: JSON.stringify({}) }
    );
  },

  downgradeLANRoomToLocal(roomId: string): Promise<LANRoomDetailView> {
    return requestJson<LANRoomDetailView>(
      `/api/v1/lan-rooms/${encodeURIComponent(roomId)}/downgrade-local`,
      { method: 'POST', body: JSON.stringify({}) }
    );
  },

  attachManagedHostToLANRoom(
    roomId: string,
    spec: LANManagedHostInviteSpec
  ): Promise<LANRoomDetailView> {
    return requestJson<LANRoomDetailView>(
      `/api/v1/lan-rooms/${encodeURIComponent(roomId)}/managed-hosts`,
      { method: 'POST', body: JSON.stringify(spec) }
    );
  },

  setManagedFleetPolicy(
    roomId: string,
    approvalPolicy: LANApprovalPolicy
  ): Promise<LANRoomDetailView> {
    return requestJson<LANRoomDetailView>(
      `/api/v1/lan-rooms/${encodeURIComponent(roomId)}/managed-hosts/policy`,
      { method: 'PUT', body: JSON.stringify({ approval_policy: approvalPolicy }) }
    );
  },

  addLANRoomSeat(roomId: string, spec: LANSeatCreateSpec): Promise<LANRoomDetailView> {
    return requestJson<LANRoomDetailView>(
      `/api/v1/lan-rooms/${encodeURIComponent(roomId)}/seats`,
      { method: 'POST', body: JSON.stringify(spec) }
    );
  },

  updateLANRoomSeat(
    roomId: string,
    seatId: string,
    input: LANSeatUpdateInput
  ): Promise<LANRoomDetailView> {
    return requestJson<LANRoomDetailView>(
      `/api/v1/lan-rooms/${encodeURIComponent(roomId)}/seats/${encodeURIComponent(seatId)}`,
      { method: 'PATCH', body: JSON.stringify(input) }
    );
  },

  removeLANRoomSeat(roomId: string, seatId: string): Promise<LANRoomDetailView> {
    return requestJson<LANRoomDetailView>(
      `/api/v1/lan-rooms/${encodeURIComponent(roomId)}/seats/${encodeURIComponent(seatId)}`,
      { method: 'DELETE' }
    );
  },

  stopLANRoomSeat(roomId: string, seatId: string): Promise<{ ok: boolean }> {
    return requestJson<{ ok: boolean }>(
      `/api/v1/lan-rooms/${encodeURIComponent(roomId)}/seats/${encodeURIComponent(seatId)}/stop`,
      { method: 'POST' }
    );
  },

  async getLANRoomSeatTrace(roomId: string, seatId: string): Promise<SessionEvent[]> {
    const res = await requestJson<{ events?: SessionEvent[] }>(
      `/api/v1/lan-rooms/${encodeURIComponent(roomId)}/seats/${encodeURIComponent(seatId)}/trace`
    );
    return Array.isArray(res?.events) ? res.events : [];
  },

  async mutateLANRoomBoard(
    roomId: string,
    req: LANBoardMutateInput
  ): Promise<{ sync: LANBoardSyncResponse; conflict: boolean }> {
    const url = hostApiUrl(`/api/v1/lan-rooms/${encodeURIComponent(roomId)}/board`);
    const resp = await fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(req),
    });
    const data = (await resp.json().catch(() => ({}))) as LANBoardSyncResponse;
    if (resp.status === 409) {
      return { sync: { ...data, conflict: true }, conflict: true };
    }
    if (!resp.ok) {
      throw new Error(data.error || `HTTP ${resp.status}`);
    }
    return { sync: data, conflict: false };
  },

  async pinMessageToLANRoomBoard(
    roomId: string,
    body: { seq: number; category?: LANBoardCategory; title?: string; expected_board_rev?: number }
  ): Promise<{ sync: LANBoardSyncResponse; conflict: boolean }> {
    const url = hostApiUrl(`/api/v1/lan-rooms/${encodeURIComponent(roomId)}/board/pin`);
    const resp = await fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
    const data = (await resp.json().catch(() => ({}))) as LANBoardSyncResponse;
    if (resp.status === 409) {
      return { sync: { ...data, conflict: true }, conflict: true };
    }
    if (!resp.ok) {
      throw new Error(data.error || `HTTP ${resp.status}`);
    }
    return { sync: data, conflict: false };
  },

  createLANRoomTopic(roomId: string, title: string): Promise<LANRoomDetailView> {
    return requestJson<LANRoomDetailView>(
      `/api/v1/lan-rooms/${encodeURIComponent(roomId)}/topics`,
      { method: 'POST', body: JSON.stringify({ title }) }
    );
  },

  restoreLANRoomTopic(roomId: string, targetTopicId?: string): Promise<LANRoomDetailView> {
    return requestJson<LANRoomDetailView>(
      `/api/v1/lan-rooms/${encodeURIComponent(roomId)}/topics/restore`,
      { method: 'POST', body: JSON.stringify({ target_topic_id: targetTopicId || '' }) }
    );
  },

  setLANRoomAutoHopsPaused(roomId: string, paused: boolean): Promise<LANRoomDetailView> {
    return requestJson<LANRoomDetailView>(
      `/api/v1/lan-rooms/${encodeURIComponent(roomId)}/auto-hops-paused`,
      { method: 'PUT', body: JSON.stringify({ paused }) }
    );
  },

  // ---- Phase 6: LAN Multi-Device Fleet Control (always routed to local kernel) ----

  getLocalRemoteServer(): Promise<LocalRemoteServerStatus> {
    return requestJson<LocalRemoteServerStatus>(
      '/api/v1/hosts/local-server',
      {},
      { localOnly: true }
    );
  },

  updateLocalRemoteServer(cfg: LocalRemoteServerConfig): Promise<LocalRemoteServerStatus> {
    return requestJson<LocalRemoteServerStatus>(
      '/api/v1/hosts/local-server',
      {
        method: 'PUT',
        body: JSON.stringify(cfg),
      },
      { localOnly: true }
    );
  },

  rotateLocalRemoteToken(): Promise<LocalRemoteServerStatus> {
    return requestJson<LocalRemoteServerStatus>(
      '/api/v1/hosts/local-server/rotate-token',
      {
        method: 'POST',
      },
      { localOnly: true }
    );
  },

  async listRemoteHosts(): Promise<RemoteHostView[]> {
    const res = await requestJson<{ hosts?: RemoteHostView[] } | RemoteHostView[]>(
      '/api/v1/hosts',
      {},
      { localOnly: true }
    );
    if (Array.isArray(res)) return res;
    return Array.isArray(res?.hosts) ? res.hosts : [];
  },

  createRemoteHost(input: CreateRemoteHostInput): Promise<RemoteHostView> {
    return requestJson<RemoteHostView>(
      '/api/v1/hosts',
      {
        method: 'POST',
        body: JSON.stringify(input),
      },
      { localOnly: true }
    );
  },

  updateRemoteHost(id: string, input: UpdateRemoteHostInput): Promise<RemoteHostView> {
    return requestJson<RemoteHostView>(
      `/api/v1/hosts/${encodeURIComponent(id)}`,
      {
        method: 'PATCH',
        body: JSON.stringify(input),
      },
      { localOnly: true }
    );
  },

  deleteRemoteHost(id: string): Promise<{ deleted: boolean }> {
    return requestJson<{ deleted: boolean }>(
      `/api/v1/hosts/${encodeURIComponent(id)}`,
      {
        method: 'DELETE',
      },
      { localOnly: true }
    );
  },

  probeRemoteHost(id: string): Promise<RemoteHostView> {
    return requestJson<RemoteHostView>(
      `/api/v1/hosts/${encodeURIComponent(id)}/probe`,
      {
        method: 'POST',
      },
      { localOnly: true }
    );
  },
};

// ---- Auto-reconnecting Real-time SSE Client ----

const SSE_NAMED_EVENTS = [
  'session.stream_delta',
  'session.event_appended',
  'session.approval_updated',
  'session.status_changed',
  'session.job_log_chunk',
  'session.job_updated',
  'session.job_promote_prompt',
  'session.updated',
  'schedule.updated',
  'terminal.output',
  'terminal.status',
  'plugin.updated',
  'plugin.toast',
  'slots.updated',
  'market.updated',
  'channel.updated',
  'runtime.updated',
  'lan_room.updated',
  'lan_room.peer_updated',
  'lan_room.draft_pending',
  'lan_room.board_updated',
  'lan_room.topic_changed',
  'lan_room.message_added',
  'host.status_changed',
  'host.event',
  'config.updated',
  'window.files_dropped',
  'app.navigate',
] as const;

export interface EventStreamCallbacks {
  onEvent: (evt: BusEvent) => void;
  onStatusChange?: (connected: boolean) => void;
}

export function subscribeOwlEvents(callbacks: EventStreamCallbacks): () => void {
  let closed = false;
  let source: EventSource | null = null;
  let retryTimer: ReturnType<typeof setTimeout> | null = null;
  let retryDelayMs = 800;
  let sseOpen = false;
  let unsubWailsFallback: (() => void) | undefined;

  const dispatchRaw = (raw: string, fallbackType?: string) => {
    if (!raw) return;
    try {
      const parsed = JSON.parse(raw) as BusEvent;
      if (!parsed.type && fallbackType) {
        parsed.type = fallbackType;
      }
      if (parsed.type) {
        callbacks.onEvent(parsed);
      }
    } catch {
      // ignore keep-alive pings or malformed non-JSON lines
    }
  };

  // Defense-in-depth fallback inside Wails desktop: if SSE is unavailable or reconnecting,
  // deliver real-time BusEvents emitted via Wails native event bridge ("owl:event") without duplicates.
  if (isWailsRuntime() && typeof window.wails?.Events?.On === 'function') {
    unsubWailsFallback = window.wails.Events.On('owl:event', (raw: unknown) => {
      if (closed || sseOpen) return;
      const unwrapped =
        raw && typeof raw === 'object' && 'data' in raw
          ? (raw as { data?: unknown }).data
          : raw;
      const evtObj = Array.isArray(unwrapped) ? unwrapped[0] : unwrapped;
      if (evtObj && typeof evtObj === 'object' && 'type' in evtObj) {
        const parsed = evtObj as BusEvent;
        if (parsed.type) {
          callbacks.onEvent(parsed);
        }
      }
    });
  }

  const connect = () => {
    if (closed) return;
    try {
      source = new EventSource(localStreamUrl('/api/v1/events'));
    } catch {
      scheduleReconnect();
      return;
    }

    source.onopen = () => {
      sseOpen = true;
      retryDelayMs = 800;
      callbacks.onStatusChange?.(true);
    };

    source.onmessage = (e) => {
      dispatchRaw(e.data);
    };

    for (const eventName of SSE_NAMED_EVENTS) {
      source.addEventListener(eventName, (e) => {
        dispatchRaw((e as MessageEvent<string>).data, eventName);
      });
    }

    source.onerror = () => {
      sseOpen = false;
      callbacks.onStatusChange?.(Boolean(unsubWailsFallback));
      if (source) {
        source.close();
        source = null;
      }
      scheduleReconnect();
    };
  };

  const scheduleReconnect = () => {
    if (closed) return;
    if (retryTimer) clearTimeout(retryTimer);
    retryTimer = setTimeout(() => {
      retryDelayMs = Math.min(retryDelayMs * 1.6, 8000);
      connect();
    }, retryDelayMs);
  };

  connect();

  return () => {
    closed = true;
    sseOpen = false;
    if (retryTimer) clearTimeout(retryTimer);
    if (source) {
      source.close();
      source = null;
    }
    unsubWailsFallback?.();
    callbacks.onStatusChange?.(false);
  };
}

// ---- Ephemeral Quick Ask ("随时问") Streaming Client ----

export interface QuickAskMessage {
  role: 'user' | 'assistant';
  content: string;
}

export interface QuickAskStreamRequest {
  session_id?: string;
  selected_text?: string;
  model_override?: string;
  messages: QuickAskMessage[];
}

export interface QuickAskStreamCallbacks {
  onChunk: (chunk: { content_delta?: string; reasoning_delta?: string }) => void;
  onDone?: () => void;
  onError?: (message: string) => void;
  signal?: AbortSignal;
}

export async function streamQuickAsk(
  req: QuickAskStreamRequest,
  callbacks: QuickAskStreamCallbacks
): Promise<void> {
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    Accept: 'text/event-stream',
  };
  const streamToken = getStreamToken();
  if (streamToken) {
    headers['X-Owl-Stream-Token'] = streamToken;
  }
  const resp = await fetch(hostStreamUrl('/api/v1/quick-ask/stream'), {
    method: 'POST',
    headers,
    body: JSON.stringify(req),
    signal: callbacks.signal,
  });

  if (!resp.ok) {
    const text = await resp.text().catch(() => '');
    let message = `${resp.status} ${resp.statusText}`;
    if (text) {
      try {
        const parsed = JSON.parse(text) as { error?: string };
        if (parsed?.error) message = parsed.error;
      } catch {
        message = text.trim();
      }
    }
    throw new Error(message);
  }

  const reader = resp.body?.getReader();
  if (!reader) {
    callbacks.onDone?.();
    return;
  }

  const decoder = new TextDecoder('utf-8');
  let buffer = '';
  let finished = false;

  const processLine = (rawLine: string) => {
    const line = rawLine.trim();
    if (!line || !line.startsWith('data:')) return;
    const jsonPart = line.slice(5).trim();
    if (!jsonPart) return;
    try {
      const frame = JSON.parse(jsonPart) as {
        content_delta?: string;
        reasoning_delta?: string;
        done?: boolean;
        error?: string;
      };
      if (frame.error) {
        finished = true;
        callbacks.onError?.(frame.error);
        return;
      }
      if (frame.content_delta || frame.reasoning_delta) {
        callbacks.onChunk({
          content_delta: frame.content_delta,
          reasoning_delta: frame.reasoning_delta,
        });
      }
      if (frame.done) {
        finished = true;
        callbacks.onDone?.();
      }
    } catch {
      // Ignore malformed/keepalive lines
    }
  };

  try {
    for (;;) {
      const { value, done } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });
      const lines = buffer.split(/\r?\n/);
      buffer = lines.pop() ?? '';
      for (const line of lines) {
        processLine(line);
        if (finished) break;
      }
      if (finished) break;
    }
    buffer += decoder.decode();
    if (!finished && buffer.trim()) {
      for (const line of buffer.split(/\r?\n/)) {
        processLine(line);
        if (finished) break;
      }
    }
    if (!finished && !callbacks.signal?.aborted) {
      callbacks.onDone?.();
    }
  } finally {
    try {
      reader.releaseLock();
    } catch {
      // ignore
    }
  }
}
