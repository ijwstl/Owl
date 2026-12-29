import { create } from 'zustand';
import i18n, { getInitialLanguage, setAppLanguage } from '../i18n';
import {
  LOCAL_HOST_ID,
  owlApi,
  OwlApiError,
  saveTextFile,
  setActiveApiHost,
} from '../api/client';
import { slotRegistry } from '../slots/registry';
import type { AttachedPathRef, InvokedSkillRef } from '../utils/messageRefs';

export interface ComposerDraftFile {
  id: string;
  file: File;
  isImage: boolean;
  previewUrl?: string;
}

export interface ComposerDraftSnapshot {
  input: string;
  attachedPaths: AttachedPathRef[];
  selectedSkills: InvokedSkillRef[];
  pendingDraftFiles: ComposerDraftFile[];
}
import type {
  ActivePluginFileEditor,
  ActivePluginSlot,
  ActivePluginTheme,
  AgentRuntimeView,
  AppInfo,
  AppView,
  ApprovalRecord,
  BackgroundJob,
  BusEvent,
  CommandNotice,
  ComposedPrompt,
  DroppedFileItem,
  EffectiveConfig,
  FilePreviewTarget,
  HostSidebarSnapshot,
  JobLogChunkPayload,
  JobPromoteAction,
  JobPromotePromptPayload,
  LANBoardSyncResponse,
  LANRoomDetailView,
  LANRoomMessage,
  LANRoomRecord,
  LANSeatRecord,
  LocalRemoteServerConfig,
  LocalRemoteServerStatus,
  MemoryCandidate,
  ModalRequest,
  NotificationItem,
  PluginRecord,
  PluginSlotDescriptor,
  PluginToastPayload,
  RemoteEventRelay,
  RemoteHostView,
  RemoteModelMeta,
  RightPanelTab,
  Session,
  SessionApprovalPolicy,
  SessionEvent,
  SessionMode,
  SessionStats,
  SessionStatus,
  StatusChangedPayload,
  UserProfile,
  StreamDeltaPayload,
  TerminalOutputPayload,
  TerminalSessionMeta,
  ThemeMode,
  ToastItem,
  UIFontScale,
  UILanguage,
  Workspace,
} from '../types/owl';
import { parseJsonSafe, randomId } from '../utils/format';
import {
  applyThemeToDocument,
  BUILTIN_DARK_THEME_ID,
  BUILTIN_LIGHT_THEME_ID,
} from '../utils/themeEngine';

export interface StreamingBuffer {
  runId: string;
  content: string;
  reasoning: string;
  outputTokens: number;
  firstTokenMs: number;
  tokensPerSec: number;
}

// ---- ~16ms requestAnimationFrame frame coalescing for high-frequency SSE chunks ----
interface DeltaBatch {
  runId: string;
  content: string;
  reasoning: string;
  outputTokens?: number;
  firstTokenMs?: number;
  tokensPerSec?: number;
}

const pendingStreamDeltas = new Map<string, DeltaBatch>();
const pendingJobLogChunks = new Map<string, string>();
const inFlightCreateSessions = new Map<string, Promise<Session | null>>();
let rafHandle: ReturnType<typeof setTimeout> | null = null;
let hostSwitchEpoch = 0;
const STREAM_FLUSH_INTERVAL_MS = 45;

function makeEmptyHostSnapshot(hostId: string): HostSidebarSnapshot {
  return {
    hostId,
    workspaces: [],
    sessions: [],
    agentRuntimes: [],
    pendingApprovals: [],
    lanRooms: [],
    loadedAt: 0,
  };
}

function patchHostSnapshot(
  snapshots: Record<string, HostSidebarSnapshot>,
  hostId: string,
  patch: Partial<HostSidebarSnapshot>
): Record<string, HostSidebarSnapshot> {
  const prev = snapshots[hostId] ?? makeEmptyHostSnapshot(hostId);
  return {
    ...snapshots,
    [hostId]: {
      ...prev,
      ...patch,
      hostId,
    },
  };
}

function scheduleFrameFlush(flushFn: () => void): void {
  if (rafHandle !== null) return;
  rafHandle = setTimeout(() => {
    rafHandle = null;
    if (typeof window !== 'undefined' && typeof window.requestAnimationFrame === 'function') {
      window.requestAnimationFrame(() => flushFn());
    } else {
      flushFn();
    }
  }, STREAM_FLUSH_INTERVAL_MS);
}

function getInitialTheme(): ThemeMode {
  try {
    const saved = localStorage.getItem('owl:theme');
    if (saved === 'light' || saved === 'dark') return saved;
  } catch {
    // ignore storage errors
  }
  return 'dark';
}

function getInitialThemeId(): string {
  try {
    const saved = localStorage.getItem('owl:themeId');
    if (saved && saved.trim()) return saved.trim();
  } catch {
    // ignore storage errors
  }
  return getInitialTheme() === 'light' ? BUILTIN_LIGHT_THEME_ID : BUILTIN_DARK_THEME_ID;
}

function getInitialCustomThemeCSS(): string {
  try {
    return localStorage.getItem('owl:customThemeCSS') ?? '';
  } catch {
    return '';
  }
}

const RECENT_MESSAGES_STORAGE_KEY = 'owl:showRecentMessages';
const UNREAD_SESSIONS_STORAGE_KEY = 'owl:unreadSessionKeys';

function getInitialShowRecentMessages(): boolean {
  try {
    return localStorage.getItem(RECENT_MESSAGES_STORAGE_KEY) === '1';
  } catch {
    return false;
  }
}

function persistShowRecentMessages(enabled: boolean): void {
  try {
    localStorage.setItem(RECENT_MESSAGES_STORAGE_KEY, enabled ? '1' : '0');
  } catch {
    // ignore
  }
}

function getInitialUnreadSessionKeys(): Record<string, true> {
  try {
    const raw = localStorage.getItem(UNREAD_SESSIONS_STORAGE_KEY);
    if (!raw) return {};
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {};
    const out: Record<string, true> = {};
    for (const [k, v] of Object.entries(parsed as Record<string, unknown>)) {
      if (k && v === true) out[k] = true;
    }
    return out;
  } catch {
    return {};
  }
}

function persistUnreadSessionKeys(keys: Record<string, true>): void {
  try {
    localStorage.setItem(UNREAD_SESSIONS_STORAGE_KEY, JSON.stringify(keys));
  } catch {
    // ignore
  }
}

function sessionUnreadKey(hostId: string, sessionId: string): string {
  return `${(hostId || LOCAL_HOST_ID).trim() || LOCAL_HOST_ID}:${sessionId}`;
}

function addUnreadSessionKey(
  prev: Record<string, true>,
  hostId: string,
  sessionId: string
): Record<string, true> {
  const key = sessionUnreadKey(hostId, sessionId);
  if (prev[key]) return prev;
  const next: Record<string, true> = { ...prev, [key]: true };
  persistUnreadSessionKeys(next);
  return next;
}

function removeUnreadSessionKey(
  prev: Record<string, true>,
  hostId: string,
  sessionId: string
): Record<string, true> {
  const key = sessionUnreadKey(hostId, sessionId);
  if (!prev[key]) return prev;
  const next = { ...prev };
  delete next[key];
  persistUnreadSessionKeys(next);
  return next;
}

function getInitialFontScale(): UIFontScale {
  try {
    const saved = localStorage.getItem('owl:fontScale');
    if (saved === 'standard' || saved === 'large' || saved === 'xlarge') return saved;
  } catch {
    // ignore
  }
  return 'standard';
}

function persistThemePreference(themeId: string, base: ThemeMode): void {
  try {
    localStorage.setItem('owl:themeId', themeId);
    localStorage.setItem('owl:theme', base);
  } catch {
    // ignore
  }
  void owlApi.setWindowTheme(base);
}

function persistCustomThemeCSS(css: string): void {
  try {
    localStorage.setItem('owl:customThemeCSS', css);
  } catch {
    // ignore
  }
}

function applyFontScaleToDom(scale: UIFontScale): void {
  if (typeof document !== 'undefined') {
    document.documentElement.setAttribute('data-font-scale', scale);
  }
  try {
    localStorage.setItem('owl:fontScale', scale);
  } catch {
    // ignore
  }
}

function normalizeFontScale(v?: string): UIFontScale {
  if (v === 'large' || v === 'xlarge' || v === 'standard') return v;
  return 'standard';
}

function normalizeLanguage(v?: string): UILanguage {
  return v === 'en-US' ? 'en-US' : 'zh-CN';
}

export interface OwlState {
  // Connection & App
  initializing: boolean;
  backendOnline: boolean;
  sseConnected: boolean;
  offlineError: string | null;
  appInfo: AppInfo | null;
  localAppInfo: AppInfo | null;
  config: EffectiveConfig | null;

  // Phase 6: LAN Multi-Device Fleet Control
  activeHostId: string;
  localServerStatus: LocalRemoteServerStatus | null;
  remoteHosts: RemoteHostView[];
  hostSnapshots: Record<string, HostSidebarSnapshot>;
  remoteHostModalOpen: boolean;
  remoteHostModalTab: 'add' | 'share';

  // Core Domain Entities
  workspaces: Workspace[];
  sessions: Session[];
  activeSessionId: string | null;
  draftMode: SessionMode;
  draftWorkspaceId: string | null;
  draftIncognito: boolean;
  draftModelOverride: string | undefined;
  draftThinkingEffort: string | undefined;
  draftApprovalPolicy: SessionApprovalPolicy;
  draftRuntimeId: string;
  agentRuntimes: AgentRuntimeView[];
  userProfile: UserProfile | null;
  lanRooms: LANRoomRecord[];
  lanRoomDetailBySession: Record<string, LANRoomDetailView>;
  lanRoomModal: { mode: 'create' | 'join'; workspaceId?: string } | null;
  lanRoomTraceTarget: { roomId: string; seat: LANSeatRecord; targetTimestamp?: number } | null;
  pendingLANRoomMention: { roomId: string; handle: string; seq: number } | null;
  eventsBySession: Record<string, SessionEvent[]>;
  loadingSessionEvents: Record<string, boolean>;
  sessionStatusById: Record<string, SessionStatus>;
  sessionStatsById: Record<string, SessionStats>;
  streamingBuffers: Record<string, StreamingBuffer>;
  pendingApprovals: ApprovalRecord[];
  pendingJobPromotions: JobPromotePromptPayload[];
  jobsBySession: Record<string, BackgroundJob[]>;
  jobLogsById: Record<string, string>;
  terminals: TerminalSessionMeta[];
  terminalOutputById: Record<string, string>;
  activeTerminalId: string | null;
  memoryCandidates: MemoryCandidate[];
  promptPreview: ComposedPrompt | null;
  promptPreviewLoading: boolean;
  pluginSlots: PluginSlotDescriptor[];
  plugins: PluginRecord[];
  activePluginSlots: ActivePluginSlot[];
  pluginThemes: ActivePluginTheme[];
  activeFileEditors: ActivePluginFileEditor[];
  providerModelsById: Record<string, RemoteModelMeta[]>;
  fetchingProviderModels: Record<string, boolean>;
  scheduleRevision: number;
  marketRevision: number;
  channelRevision: number;
  skillsToolsTab: 'skills' | 'mcp' | 'tools' | 'market';
  commandNoticesBySession: Record<string, CommandNotice[]>;
  pendingDroppedFiles: DroppedFileItem[];
  compactingBySession: Record<string, boolean>;
  composerDrafts: Record<string, ComposerDraftSnapshot>;

  // Workbench UI State
  activeAppView: AppView;
  activePluginAppId: string | null;
  rightPanelOpen: boolean;
  rightPanelTab: RightPanelTab;
  selectedJobId: string | null;
  theme: ThemeMode;
  activeThemeId: string;
  customThemeCSS: string;
  fontScale: UIFontScale;
  language: UILanguage;
  showRecentMessages: boolean;
  unreadSessionKeys: Record<string, true>;
  toasts: ToastItem[];
  notifications: NotificationItem[];
  notificationCenterOpen: boolean;
  settingsTab: string;
  modal: ModalRequest | null;
  globalSearchOpen: boolean;
  pendingSearchJump: { sessionId: string; eventId?: string; query?: string } | null;
  filePreviewTarget: FilePreviewTarget | null;
  workspaceSettingsRevealTick: number;

  // Actions: Phase 6 Multi-Device Fleet Control
  refreshRemoteHosts: () => Promise<void>;
  refreshLocalServerStatus: () => Promise<void>;
  updateLocalServerConfig: (cfg: LocalRemoteServerConfig) => Promise<LocalRemoteServerStatus | null>;
  rotateLocalServerToken: () => Promise<LocalRemoteServerStatus | null>;
  refreshHostSnapshot: (hostId: string) => Promise<void>;
  refreshAllHostSnapshots: () => Promise<void>;
  switchActiveHost: (hostId: string) => Promise<void>;
  selectHostSession: (hostId: string, sessionId: string) => Promise<void>;
  startHostDraftSession: (
    hostId: string,
    opts?: {
      mode?: SessionMode;
      workspace_id?: string | null;
      incognito?: boolean;
    }
  ) => Promise<void>;
  reorderHostWorkspaces: (hostId: string, workspaceIds: string[]) => Promise<void>;
  renameHostSession: (hostId: string, sessionId: string, title: string) => Promise<void>;
  toggleHostSessionPinned: (hostId: string, sessionId: string, pinned: boolean) => Promise<void>;
  deleteHostSession: (hostId: string, sessionId: string) => Promise<void>;
  probeRemoteHost: (hostId: string) => Promise<RemoteHostView | null>;
  openRemoteHostModal: (tab?: 'add' | 'share') => void;
  closeRemoteHostModal: () => void;

  // Actions: Bootstrap & Connection
  bootstrap: () => Promise<void>;
  refreshConfig: () => Promise<void>;
  refreshWorkspaces: () => Promise<void>;
  reorderWorkspaces: (workspaceIds: string[]) => Promise<void>;
  refreshSessions: () => Promise<void>;
  refreshSessionStats: (sessionId: string) => Promise<void>;
  refreshApprovals: (sessionId?: string) => Promise<void>;
  refreshJobs: (sessionId?: string) => Promise<void>;
  refreshMemoryCandidates: () => Promise<void>;
  refreshPluginSlots: () => Promise<void>;
  refreshPlugins: () => Promise<void>;
  refreshRuntimes: () => Promise<void>;
  refreshUserProfile: () => Promise<void>;
  updateUserProfile: (input: Partial<UserProfile>) => Promise<UserProfile | null>;
  refreshLANRooms: () => Promise<void>;
  loadLANRoomBySession: (sessionId: string) => Promise<LANRoomDetailView | null>;
  openLANRoomModal: (mode: 'create' | 'join', workspaceId?: string) => void;
  closeLANRoomModal: () => void;
  openLANRoomSeatTrace: (roomId: string, seat: LANSeatRecord, targetTimestamp?: number) => void;
  closeLANRoomSeatTrace: () => void;
  insertLANRoomMention: (roomId: string, handle: string) => void;
  clearLANRoomMention: () => void;
  fetchProviderModels: (providerId: string, force?: boolean) => Promise<RemoteModelMeta[]>;
  setProviderModelsCache: (providerId: string, models: RemoteModelMeta[]) => void;
  setSseConnected: (connected: boolean) => void;
  handleBusEvent: (evt: BusEvent) => void;
  flushQueuedDeltas: () => void;
  attachDroppedFiles: (items: DroppedFileItem[]) => void;
  consumePendingDroppedFiles: () => DroppedFileItem[];

  // Actions: Sessions & Messaging
  startDraftSession: (opts?: {
    mode?: SessionMode;
    workspace_id?: string | null;
    incognito?: boolean;
  }) => void;
  setDraftWorkspace: (workspaceId: string | null) => void;
  setDraftIncognito: (incognito: boolean) => void;
  setDraftModelOverride: (providerId: string, modelId: string, thinkingEffort?: string) => void;
  setDraftApprovalPolicy: (policy: SessionApprovalPolicy) => void;
  setDraftRuntimeId: (runtimeId: string) => void;
  selectSession: (sessionId: string) => Promise<void>;
  loadSessionEvents: (sessionId: string, force?: boolean) => Promise<SessionEvent[]>;
  createSession: (input: {
    mode: SessionMode;
    workspace_id?: string;
    title?: string;
    incognito?: boolean;
    model_override?: string;
    thinking_effort?: string;
    runtime_id?: string;
    force?: boolean;
  }) => Promise<Session | null>;
  renameSession: (sessionId: string, title: string) => Promise<void>;
  toggleSessionIncognito: (sessionId: string, incognito: boolean) => Promise<void>;
  setSessionModel: (
    sessionId: string,
    providerId: string,
    modelId: string,
    thinkingEffort?: string
  ) => Promise<void>;
  setSessionApprovalPolicy: (
    sessionId: string,
    policy: SessionApprovalPolicy
  ) => Promise<void>;
  setSessionRuntime: (sessionId: string, runtimeId: string) => Promise<void>;
  toggleSessionPinned: (sessionId: string, pinned: boolean) => Promise<void>;
  upgradeSessionToTask: (sessionId: string, workspaceId: string) => Promise<void>;
  forkSession: (sessionId: string, upToEventId?: string) => Promise<Session | null>;
  rewindSession: (sessionId: string, eventId: string) => Promise<string | null>;
  deleteSession: (sessionId: string) => Promise<void>;
  sendMessage: (sessionId: string, content: string) => Promise<void>;
  dismissCommandNotice: (sessionId: string, noticeId: string) => void;
  cancelSession: (sessionId: string) => Promise<void>;
  loadPromptPreview: (sessionId: string) => Promise<void>;

  // Actions: Approvals & Jobs
  resolveApproval: (
    approvalId: string,
    input: { approved: boolean; allow_session?: boolean; reject_reason?: string }
  ) => Promise<void>;
  loadJobLog: (jobId: string) => Promise<void>;
  setJobNotifyMode: (jobId: string, mode: 'wakeup_agent' | 'notify_only') => Promise<void>;
  killJob: (jobId: string, sessionId: string) => Promise<void>;
  decideJobPromotion: (
    jobId: string,
    action: JobPromoteAction,
    extendSec?: number
  ) => Promise<void>;
  refreshTerminals: () => Promise<void>;
  createTerminal: (input: {
    workspace_id?: string;
    title?: string;
    cwd?: string;
  }) => Promise<TerminalSessionMeta | null>;
  closeTerminal: (id: string) => Promise<void>;
  clearTerminal: (id: string) => Promise<void>;
  setActiveTerminalId: (id: string | null) => void;

  // Actions: Config live patch
  patchConfigLive: (patch: Record<string, unknown>, successMsg?: string) => Promise<boolean>;

  // Actions: Navigation, Theme, Scale, Language & Overlays
  setActiveAppView: (view: AppView) => void;
  setSettingsTab: (tab: string) => void;
  openSettingsTab: (tab: string) => void;
  setSkillsToolsTab: (tab: 'skills' | 'mcp' | 'tools' | 'market') => void;
  openSkillsToolsTab: (tab: 'skills' | 'mcp' | 'tools' | 'market') => void;
  setActivePluginAppId: (id: string | null) => void;
  setRightPanelOpen: (open: boolean) => void;
  setRightPanelTab: (tab: RightPanelTab) => void;
  revealWorkspaceSettings: () => void;
  saveComposerDraft: (key: string, draft: ComposerDraftSnapshot) => void;
  clearComposerDraft: (key: string, revokeUrls?: boolean) => void;
  setSelectedJobId: (jobId: string | null) => void;
  openJobDetails: (jobId: string, sessionId?: string) => void;
  openPromptInspector: () => void;
  toggleTheme: () => void;
  setTheme: (theme: ThemeMode) => void;
  selectTheme: (themeId: string, persist?: boolean) => void;
  setCustomThemeCSS: (css: string, persist?: boolean) => void;
  setFontScale: (scale: UIFontScale, persist?: boolean) => void;
  setShowRecentMessages: (enabled: boolean, persist?: boolean) => void;
  markSessionRead: (hostId: string, sessionId: string) => void;
  setLanguage: (lang: UILanguage, persist?: boolean) => void;
  toggleLanguage: () => void;
  pushToast: (toast: Omit<ToastItem, 'id'>) => string;
  dismissToast: (id: string) => void;
  setNotificationCenterOpen: (open: boolean) => void;
  markAllNotificationsRead: () => void;
  dismissNotification: (id: string) => void;
  clearNotifications: () => void;
  openModal: (req: Omit<ModalRequest, 'id'>) => void;
  closeModal: () => void;
  setGlobalSearchOpen: (open: boolean) => void;
  setPendingSearchJump: (
    target: { sessionId: string; eventId?: string; query?: string } | null
  ) => void;
  openFilePreview: (target: FilePreviewTarget) => void;
  closeFilePreview: () => void;
}

export const useOwlStore = create<OwlState>((set, get) => ({
  initializing: true,
  backendOnline: true,
  sseConnected: false,
  offlineError: null,
  appInfo: null,
  localAppInfo: null,
  config: null,

  activeHostId: LOCAL_HOST_ID,
  localServerStatus: null,
  remoteHosts: [],
  hostSnapshots: {},
  remoteHostModalOpen: false,
  remoteHostModalTab: 'add',

  workspaces: [],
  sessions: [],
  activeSessionId: null,
  draftMode: 'chat',
  draftWorkspaceId: null,
  draftIncognito: false,
  draftModelOverride: undefined,
  draftThinkingEffort: undefined,
  draftApprovalPolicy: 'default',
  draftRuntimeId: 'owl-native',
  agentRuntimes: [],
  userProfile: null,
  lanRooms: [],
  lanRoomDetailBySession: {},
  lanRoomModal: null,
  lanRoomTraceTarget: null,
  pendingLANRoomMention: null,
  eventsBySession: {},
  loadingSessionEvents: {},
  sessionStatusById: {},
  sessionStatsById: {},
  streamingBuffers: {},
  pendingApprovals: [],
  pendingJobPromotions: [],
  jobsBySession: {},
  jobLogsById: {},
  terminals: [],
  terminalOutputById: {},
  activeTerminalId: null,
  memoryCandidates: [],
  promptPreview: null,
  promptPreviewLoading: false,
  pluginSlots: [],
  plugins: [],
  activePluginSlots: [],
  pluginThemes: [],
  activeFileEditors: [],
  providerModelsById: {},
  fetchingProviderModels: {},
  scheduleRevision: 0,
  marketRevision: 0,
  channelRevision: 0,
  skillsToolsTab: 'skills',
  commandNoticesBySession: {},
  pendingDroppedFiles: [],
  compactingBySession: {},
  composerDrafts: {},

  activeAppView: 'workbench',
  activePluginAppId: null,
  rightPanelOpen: false,
  rightPanelTab: 'jobs',
  selectedJobId: null,
  workspaceSettingsRevealTick: 0,
  theme: getInitialTheme(),
  activeThemeId: getInitialThemeId(),
  customThemeCSS: getInitialCustomThemeCSS(),
  fontScale: getInitialFontScale(),
  language: getInitialLanguage(),
  showRecentMessages: getInitialShowRecentMessages(),
  unreadSessionKeys: getInitialUnreadSessionKeys(),
  toasts: [],
  notifications: [],
  notificationCenterOpen: false,
  settingsTab: 'runtime',
  modal: null,
  globalSearchOpen: false,
  pendingSearchJump: null,
  filePreviewTarget: null,

  bootstrap: async () => {
    set({ initializing: true, offlineError: null });
    try {
      const [
        appInfo,
        config,
        workspaces,
        sessions,
        approvals,
        candidates,
        pluginSlots,
        plugins,
        activePluginSlots,
        pluginThemes,
        activeFileEditors,
        agentRuntimes,
        userProfile,
        lanRooms,
        remoteHosts,
        localServerStatus,
      ] = await Promise.all([
        owlApi.getAppInfo(LOCAL_HOST_ID),
        owlApi.getConfig(LOCAL_HOST_ID),
        owlApi.listWorkspaces(LOCAL_HOST_ID),
        owlApi.listSessions(undefined, LOCAL_HOST_ID),
        owlApi.listApprovals(undefined, LOCAL_HOST_ID),
        owlApi.listMemoryCandidates('pending').catch(() => [] as MemoryCandidate[]),
        owlApi.listPluginSlots().catch(() => [] as PluginSlotDescriptor[]),
        owlApi.listPlugins().catch(() => [] as PluginRecord[]),
        owlApi.listActivePluginSlots().catch(() => [] as ActivePluginSlot[]),
        owlApi.listPluginThemes().catch(() => [] as ActivePluginTheme[]),
        owlApi.listPluginFileEditors().catch(() => [] as ActivePluginFileEditor[]),
        owlApi.listRuntimes(LOCAL_HOST_ID).catch(() => [] as AgentRuntimeView[]),
        owlApi.getUserProfile().catch(() => null as UserProfile | null),
        owlApi.listLANRooms(LOCAL_HOST_ID).catch(() => [] as LANRoomRecord[]),
        owlApi.listRemoteHosts().catch(() => [] as RemoteHostView[]),
        owlApi.getLocalRemoteServer().catch(() => null as LocalRemoteServerStatus | null),
      ]);
      setActiveApiHost(LOCAL_HOST_ID);
      slotRegistry.syncRemotePluginSlots(activePluginSlots);

      const pendingApprovals = approvals.filter((a) => a.status === 'pending');
      const currentActive = get().activeSessionId;
      const nextActive =
        (currentActive && sessions.some((s) => s.id === currentActive)
          ? currentActive
          : sessions[0]?.id) ?? null;

      // Sync persisted runtime UI preferences (language, font scale, theme & custom CSS)
      const nextLang = config?.runtime?.ui_language
        ? normalizeLanguage(config.runtime.ui_language)
        : get().language;
      const nextScale = config?.runtime?.ui_font_scale
        ? normalizeFontScale(config.runtime.ui_font_scale)
        : get().fontScale;
      const nextShowRecent =
        typeof config?.runtime?.ui_show_recent_messages === 'boolean'
          ? config.runtime.ui_show_recent_messages
          : get().showRecentMessages;
      const nextThemeId = config?.runtime?.ui_theme_id?.trim()
        ? config.runtime.ui_theme_id.trim()
        : get().activeThemeId;
      const nextCustomCSS = config?.runtime?.custom_theme_css ?? '';

      setAppLanguage(nextLang);
      applyFontScaleToDom(nextScale);
      persistShowRecentMessages(nextShowRecent);
      const appliedTheme = applyThemeToDocument({
        themeId: nextThemeId,
        fallbackBase: get().theme,
        pluginThemes,
        customCSS: nextCustomCSS,
      });
      persistThemePreference(appliedTheme.effectiveThemeId, appliedTheme.effectiveBase);
      persistCustomThemeCSS(nextCustomCSS);

      const localSnapshot: HostSidebarSnapshot = {
        hostId: LOCAL_HOST_ID,
        workspaces,
        sessions,
        agentRuntimes,
        pendingApprovals,
        lanRooms,
        loadedAt: Date.now(),
        loading: false,
        error: null,
      };

      set((s) => ({
        initializing: false,
        backendOnline: true,
        offlineError: null,
        activeHostId: LOCAL_HOST_ID,
        appInfo,
        localAppInfo: appInfo,
        localServerStatus,
        remoteHosts,
        hostSnapshots: {
          ...s.hostSnapshots,
          [LOCAL_HOST_ID]: localSnapshot,
        },
        config,
        workspaces,
        sessions,
        pendingApprovals,
        memoryCandidates: candidates,
        pluginSlots,
        plugins,
        activePluginSlots,
        pluginThemes,
        activeFileEditors,
        agentRuntimes,
        userProfile,
        lanRooms,
        activeSessionId: nextActive,
        language: nextLang,
        fontScale: nextScale,
        showRecentMessages: nextShowRecent,
        unreadSessionKeys: nextActive
          ? removeUnreadSessionKey(s.unreadSessionKeys, LOCAL_HOST_ID, nextActive)
          : s.unreadSessionKeys,
        theme: appliedTheme.effectiveBase,
        activeThemeId: appliedTheme.effectiveThemeId,
        customThemeCSS: nextCustomCSS,
      }));

      if (appInfo?.app_name && typeof document !== 'undefined') {
        document.title = appInfo.app_name;
      }

      if (nextActive) {
        void get().selectSession(nextActive);
      }
      void get().refreshJobs();
      if (remoteHosts.length > 0) {
        void get().refreshAllHostSnapshots();
      }
    } catch (err) {
      const msg = err instanceof OwlApiError ? err.message : i18n.t('toasts.offlineMsg');
      set({
        initializing: false,
        backendOnline: false,
        offlineError: msg,
      });
    }
  },

  refreshConfig: async () => {
    try {
      const config = await owlApi.getConfig();
      set({ config, backendOnline: true, offlineError: null });
      const activeId = get().activeSessionId;
      if (activeId) {
        void get().refreshSessionStats(activeId);
      }
    } catch {
      // handled silently on background refresh
    }
  },

  refreshWorkspaces: async () => {
    const hostId = get().activeHostId;
    try {
      const workspaces = await owlApi.listWorkspaces(hostId);
      set((s) => {
        const nextSnapshots = patchHostSnapshot(s.hostSnapshots, hostId, { workspaces });
        if (s.activeHostId !== hostId) {
          return { hostSnapshots: nextSnapshots };
        }
        const draftWsValid =
          !s.draftWorkspaceId || workspaces.some((w) => w.id === s.draftWorkspaceId);
        return {
          workspaces,
          hostSnapshots: nextSnapshots,
          draftWorkspaceId: draftWsValid ? s.draftWorkspaceId : null,
          draftMode: draftWsValid ? s.draftMode : 'chat',
        };
      });
    } catch {
      // ignore
    }
  },

  reorderWorkspaces: async (workspaceIds) => {
    await get().reorderHostWorkspaces(get().activeHostId, workspaceIds);
  },

  refreshSessions: async () => {
    const hostId = get().activeHostId;
    try {
      const sessions = await owlApi.listSessions(undefined, hostId);
      const validIds = new Set(sessions.map((item) => item.id));
      let nextActiveToLoad: string | null = null;
      set((s) => {
        const nextSnapshots = patchHostSnapshot(s.hostSnapshots, hostId, { sessions });
        if (s.activeHostId !== hostId) {
          return { hostSnapshots: nextSnapshots };
        }
        const nextEvents: Record<string, SessionEvent[]> = {};
        for (const [sid, evs] of Object.entries(s.eventsBySession)) {
          if (validIds.has(sid)) nextEvents[sid] = evs;
        }
        const nextStats: Record<string, SessionStats> = {};
        for (const [sid, st] of Object.entries(s.sessionStatsById)) {
          if (validIds.has(sid)) nextStats[sid] = st;
        }
        const nextApprovals = s.pendingApprovals.filter(
          (a) => validIds.has(a.session_id) || (a.origin_session_id && validIds.has(a.origin_session_id))
        );
        let nextActive = s.activeSessionId;
        if (nextActive && !validIds.has(nextActive)) {
          nextActive = sessions[0]?.id ?? null;
          nextActiveToLoad = nextActive;
        }
        return {
          sessions,
          hostSnapshots: patchHostSnapshot(nextSnapshots, hostId, {
            pendingApprovals: nextApprovals,
          }),
          eventsBySession: nextEvents,
          sessionStatsById: nextStats,
          pendingApprovals: nextApprovals,
          activeSessionId: nextActive,
        };
      });
      if (nextActiveToLoad && get().activeHostId === hostId) {
        await get().selectSession(nextActiveToLoad);
      }
    } catch {
      // ignore
    }
  },

  refreshSessionStats: async (sessionId: string) => {
    if (!sessionId) return;
    try {
      const stats = await owlApi.getSessionStats(sessionId);
      set((s) => ({
        sessionStatsById: { ...s.sessionStatsById, [sessionId]: stats },
      }));
    } catch {
      // ignore
    }
  },

  refreshApprovals: async (sessionId?: string) => {
    const hostId = get().activeHostId;
    try {
      const list = await owlApi.listApprovals(sessionId, hostId);
      set((state) => {
        if (state.activeHostId !== hostId) return state;
        let next: ApprovalRecord[];
        if (sessionId) {
          const others = state.pendingApprovals.filter((a) => a.session_id !== sessionId);
          next = [...others, ...list.filter((a) => a.status === 'pending')];
        } else {
          next = list.filter((a) => a.status === 'pending');
        }
        return {
          pendingApprovals: next,
          hostSnapshots: patchHostSnapshot(state.hostSnapshots, hostId, {
            pendingApprovals: next,
          }),
        };
      });
    } catch {
      // ignore
    }
  },

  refreshJobs: async (sessionId?: string) => {
    try {
      const jobs = await owlApi.listJobs(sessionId);
      set((state) => {
        if (sessionId) {
          return {
            jobsBySession: { ...state.jobsBySession, [sessionId]: jobs },
          };
        }
        const grouped: Record<string, BackgroundJob[]> = {};
        for (const job of jobs) {
          if (!grouped[job.session_id]) grouped[job.session_id] = [];
          grouped[job.session_id].push(job);
        }
        return { jobsBySession: grouped };
      });
    } catch {
      // ignore
    }
  },

  refreshMemoryCandidates: async () => {
    try {
      const candidates = await owlApi.listMemoryCandidates('pending');
      set({ memoryCandidates: candidates });
    } catch {
      // ignore
    }
  },

  refreshPluginSlots: async () => {
    try {
      const [pluginSlots, activePluginSlots] = await Promise.all([
        owlApi.listPluginSlots(),
        owlApi.listActivePluginSlots().catch(() => [] as ActivePluginSlot[]),
      ]);
      slotRegistry.syncRemotePluginSlots(activePluginSlots);
      set({ pluginSlots, activePluginSlots });
    } catch {
      // ignore
    }
  },

  refreshPlugins: async () => {
    try {
      const [plugins, activePluginSlots, pluginSlots, pluginThemes, activeFileEditors] = await Promise.all([
        owlApi.listPlugins(),
        owlApi.listActivePluginSlots().catch(() => [] as ActivePluginSlot[]),
        owlApi.listPluginSlots().catch(() => [] as PluginSlotDescriptor[]),
        owlApi.listPluginThemes().catch(() => [] as ActivePluginTheme[]),
        owlApi.listPluginFileEditors().catch(() => [] as ActivePluginFileEditor[]),
      ]);
      slotRegistry.syncRemotePluginSlots(activePluginSlots);
      set((s) => {
        const stillMounted =
          !s.activePluginAppId ||
          activePluginSlots.some((sl) => sl.id === s.activePluginAppId);
        return {
          plugins,
          activePluginSlots,
          pluginSlots,
          pluginThemes,
          activeFileEditors,
          activePluginAppId: stillMounted ? s.activePluginAppId : null,
        };
      });
    } catch {
      // ignore
    }
  },

  fetchProviderModels: async (providerId: string, force = false) => {
    if (!providerId) return [];
    const existing = get().providerModelsById[providerId];
    if (!force && existing !== undefined) return existing;
    if (get().fetchingProviderModels[providerId]) return existing ?? [];

    set((s) => ({
      fetchingProviderModels: { ...s.fetchingProviderModels, [providerId]: true },
    }));
    try {
      const list = await owlApi.listProviderModels(providerId);
      set((s) => ({
        providerModelsById: { ...s.providerModelsById, [providerId]: list },
        fetchingProviderModels: { ...s.fetchingProviderModels, [providerId]: false },
      }));
      return list;
    } catch {
      set((s) => ({
        providerModelsById:
          s.providerModelsById[providerId] !== undefined
            ? s.providerModelsById
            : { ...s.providerModelsById, [providerId]: [] },
        fetchingProviderModels: { ...s.fetchingProviderModels, [providerId]: false },
      }));
      return [];
    }
  },

  setProviderModelsCache: (providerId: string, models: RemoteModelMeta[]) => {
    if (!providerId) return;
    set((s) => ({
      providerModelsById: { ...s.providerModelsById, [providerId]: models },
    }));
  },

  setSseConnected: (connected: boolean) => {
    set((state) => ({
      sseConnected: connected,
      backendOnline: connected ? true : state.backendOnline,
    }));
  },

  flushQueuedDeltas: () => {
    if (pendingStreamDeltas.size === 0 && pendingJobLogChunks.size === 0) return;

    const streamBatch = new Map(pendingStreamDeltas);
    const jobBatch = new Map(pendingJobLogChunks);
    pendingStreamDeltas.clear();
    pendingJobLogChunks.clear();

    set((state) => {
      let nextStreams = state.streamingBuffers;
      if (streamBatch.size > 0) {
        nextStreams = { ...state.streamingBuffers };
        for (const [sid, delta] of streamBatch.entries()) {
          const prev = nextStreams[sid] ?? {
            runId: delta.runId,
            content: '',
            reasoning: '',
            outputTokens: 0,
            firstTokenMs: 0,
            tokensPerSec: 0,
          };
          const resetForNewRun = delta.runId && prev.runId && delta.runId !== prev.runId;
          nextStreams[sid] = {
            runId: delta.runId || prev.runId,
            content: (resetForNewRun ? '' : prev.content) + delta.content,
            reasoning: (resetForNewRun ? '' : prev.reasoning) + delta.reasoning,
            outputTokens:
              delta.outputTokens !== undefined
                ? delta.outputTokens
                : resetForNewRun
                ? 0
                : prev.outputTokens,
            firstTokenMs:
              delta.firstTokenMs !== undefined && delta.firstTokenMs > 0
                ? delta.firstTokenMs
                : resetForNewRun
                ? 0
                : prev.firstTokenMs,
            tokensPerSec:
              delta.tokensPerSec !== undefined
                ? delta.tokensPerSec
                : resetForNewRun
                ? 0
                : prev.tokensPerSec,
          };
        }
      }

      let nextJobLogs = state.jobLogsById;
      if (jobBatch.size > 0) {
        nextJobLogs = { ...state.jobLogsById };
        for (const [jobId, chunk] of jobBatch.entries()) {
          const prev = nextJobLogs[jobId] ?? '';
          const combined = prev + chunk;
          nextJobLogs[jobId] =
            combined.length > 262_144 ? combined.slice(combined.length - 262_144) : combined;
        }
      }

      return {
        streamingBuffers: nextStreams,
        jobLogsById: nextJobLogs,
      };
    });
  },

  handleBusEvent: (rawEvt: BusEvent) => {
    // 1. Always-local desktop shell & fleet control events.
    if (rawEvt.type === 'host.status_changed') {
      const view = parseJsonSafe<RemoteHostView>(rawEvt.payload);
      if (view && view.id) {
        const prev = get().remoteHosts.find((h) => h.id === view.id);
        set((s) => {
          const exists = s.remoteHosts.some((h) => h.id === view.id);
          const nextHosts = exists
            ? s.remoteHosts.map((h) => (h.id === view.id ? { ...h, ...view } : h))
            : [...s.remoteHosts, view];
          return { remoteHosts: nextHosts };
        });
        if (view.status === 'live' && prev?.status !== 'live') {
          void get().refreshHostSnapshot(view.id);
        }
      } else {
        void get().refreshRemoteHosts();
      }
      return;
    }

    if (rawEvt.type === 'host.event') {
      const relay = parseJsonSafe<RemoteEventRelay>(rawEvt.payload);
      if (!relay || !relay.host_id) return;
      const inner = parseJsonSafe<BusEvent>(relay.data);
      const evt: BusEvent =
        inner && typeof inner === 'object' && inner.type
          ? inner
          : {
              type: relay.event_type || 'message',
              session_id: relay.session_id || '',
              payload: relay.data,
              timestamp: rawEvt.timestamp || Date.now(),
            };
      // Delegate into the host-scoped handler below via recursion tag on sourceHostId.
      const state = get();
      if (relay.host_id !== state.activeHostId) {
        // Background update for a non-active remote host's Option B sidebar snapshot.
        const hostName =
          state.remoteHosts.find((h) => h.id === relay.host_id)?.name ?? relay.host_id;
        if (evt.type === 'session.status_changed') {
          const p = parseJsonSafe<StatusChangedPayload>(evt.payload);
          const targetSid = p?.session_id || evt.session_id;
          if (p && targetSid) {
            set((s) => {
              const snap = s.hostSnapshots[relay.host_id] ?? makeEmptyHostSnapshot(relay.host_id);
              const prevSess = snap.sessions.find((sess) => sess.id === targetSid);
              const wasActive =
                prevSess?.status === 'running' || prevSess?.status === 'waiting_approval';
              const isRoot = !prevSess?.parent_session_id;
              const nextUnread =
                isRoot && wasActive && p.status === 'idle'
                  ? addUnreadSessionKey(s.unreadSessionKeys, relay.host_id, targetSid)
                  : s.unreadSessionKeys;
              return {
                unreadSessionKeys: nextUnread,
                hostSnapshots: patchHostSnapshot(s.hostSnapshots, relay.host_id, {
                  sessions: snap.sessions.map((sess) =>
                    sess.id === targetSid ? { ...sess, status: p.status } : sess
                  ),
                }),
              };
            });
          }
        } else if (evt.type === 'session.updated') {
          const updatedSess = parseJsonSafe<Session>(evt.payload);
          if (updatedSess && updatedSess.id && !updatedSess.parent_session_id) {
            set((s) => {
              const snap = s.hostSnapshots[relay.host_id] ?? makeEmptyHostSnapshot(relay.host_id);
              const exists = snap.sessions.some((item) => item.id === updatedSess.id);
              const nextSessions = exists
                ? snap.sessions.map((item) =>
                    item.id === updatedSess.id ? { ...item, ...updatedSess } : item
                  )
                : [updatedSess, ...snap.sessions];
              return {
                hostSnapshots: patchHostSnapshot(s.hostSnapshots, relay.host_id, {
                  sessions: nextSessions,
                }),
              };
            });
          } else {
            void get().refreshHostSnapshot(relay.host_id);
          }
        } else if (evt.type === 'session.approval_updated') {
          const rec = parseJsonSafe<ApprovalRecord>(evt.payload);
          if (rec && rec.id) {
            let wasAlreadyPending = false;
            set((s) => {
              const snap = s.hostSnapshots[relay.host_id] ?? makeEmptyHostSnapshot(relay.host_id);
              wasAlreadyPending = snap.pendingApprovals.some((a) => a.id === rec.id);
              const without = snap.pendingApprovals.filter((a) => a.id !== rec.id);
              const next = rec.status === 'pending' ? [rec, ...without] : without;
              return {
                hostSnapshots: patchHostSnapshot(s.hostSnapshots, relay.host_id, {
                  pendingApprovals: next,
                }),
              };
            });
            if (rec.status === 'pending' && !wasAlreadyPending) {
              get().pushToast({
                level: 'warn',
                title: i18n.t('hosts.remoteApprovalToast', { host: hostName }),
                description: rec.tool_name || rec.session_id,
              });
            }
          }
        } else if (evt.type === 'runtime.updated') {
          void get().refreshHostSnapshot(relay.host_id);
        } else if (evt.type === 'session.event_appended') {
          const ev = parseJsonSafe<SessionEvent>(evt.payload);
          const targetSid = ev?.session_id || evt.session_id;
          if (targetSid) {
            const snap = get().hostSnapshots[relay.host_id];
            if (!snap || !snap.sessions.some((sess) => sess.id === targetSid)) {
              void get().refreshHostSnapshot(relay.host_id);
            }
          }
        }
        return;
      }
      // Active remote host event: fall through with unwrapped `evt`!
      rawEvt = evt;
    } else if (
      rawEvt.type !== 'window.files_dropped' &&
      rawEvt.type !== 'app.navigate' &&
      rawEvt.type !== 'plugin.updated' &&
      rawEvt.type !== 'plugin.toast' &&
      rawEvt.type !== 'slots.updated'
    ) {
      // Unwrapped domain event originated from the LOCAL kernel.
      // If the user is currently viewing a REMOTE host, update local snapshot without polluting active remote state!
      if (get().activeHostId !== LOCAL_HOST_ID) {
        if (rawEvt.type === 'session.status_changed') {
          const p = parseJsonSafe<StatusChangedPayload>(rawEvt.payload);
          const targetSid = p?.session_id || rawEvt.session_id;
          if (p && targetSid) {
            set((s) => {
              const snap = s.hostSnapshots[LOCAL_HOST_ID] ?? makeEmptyHostSnapshot(LOCAL_HOST_ID);
              const prevSess = snap.sessions.find((sess) => sess.id === targetSid);
              const wasActive =
                prevSess?.status === 'running' || prevSess?.status === 'waiting_approval';
              const isRoot = !prevSess?.parent_session_id;
              const nextUnread =
                isRoot && wasActive && p.status === 'idle'
                  ? addUnreadSessionKey(s.unreadSessionKeys, LOCAL_HOST_ID, targetSid)
                  : s.unreadSessionKeys;
              return {
                unreadSessionKeys: nextUnread,
                hostSnapshots: patchHostSnapshot(s.hostSnapshots, LOCAL_HOST_ID, {
                  sessions: snap.sessions.map((sess) =>
                    sess.id === targetSid ? { ...sess, status: p.status } : sess
                  ),
                }),
              };
            });
          }
        } else if (rawEvt.type === 'session.updated') {
          const updatedSess = parseJsonSafe<Session>(rawEvt.payload);
          if (updatedSess && updatedSess.id && !updatedSess.parent_session_id) {
            set((s) => {
              const snap = s.hostSnapshots[LOCAL_HOST_ID] ?? makeEmptyHostSnapshot(LOCAL_HOST_ID);
              const exists = snap.sessions.some((item) => item.id === updatedSess.id);
              const nextSessions = exists
                ? snap.sessions.map((item) =>
                    item.id === updatedSess.id ? { ...item, ...updatedSess } : item
                  )
                : [updatedSess, ...snap.sessions];
              return {
                hostSnapshots: patchHostSnapshot(s.hostSnapshots, LOCAL_HOST_ID, {
                  sessions: nextSessions,
                }),
              };
            });
          }
        } else if (rawEvt.type === 'session.approval_updated') {
          const rec = parseJsonSafe<ApprovalRecord>(rawEvt.payload);
          if (rec && rec.id) {
            let wasAlreadyPending = false;
            set((s) => {
              const snap = s.hostSnapshots[LOCAL_HOST_ID] ?? makeEmptyHostSnapshot(LOCAL_HOST_ID);
              wasAlreadyPending = snap.pendingApprovals.some((a) => a.id === rec.id);
              const without = snap.pendingApprovals.filter((a) => a.id !== rec.id);
              const next = rec.status === 'pending' ? [rec, ...without] : without;
              return {
                hostSnapshots: patchHostSnapshot(s.hostSnapshots, LOCAL_HOST_ID, {
                  pendingApprovals: next,
                }),
              };
            });
            if (rec.status === 'pending' && !wasAlreadyPending) {
              get().pushToast({
                level: 'warn',
                title: i18n.t('hosts.remoteApprovalToast', { host: i18n.t('hosts.localMachine') }),
                description: rec.tool_name || rec.session_id,
              });
            }
          }
        }
        return;
      }
    }

    const evt = rawEvt;
    const state = get();
    const activeHostId = state.activeHostId;
    const sid = evt.root_session_id || evt.session_id;

    switch (evt.type) {
      case 'session.stream_delta': {
        const p = parseJsonSafe<StreamDeltaPayload>(evt.payload);
        if (!p) return;
        const targetSid = p.session_id || evt.session_id;
        if (!targetSid) return;
        const existing = pendingStreamDeltas.get(targetSid);
        if (existing && (!p.run_id || existing.runId === p.run_id)) {
          existing.content += p.content_delta ?? '';
          existing.reasoning += p.reasoning_delta ?? '';
          if (p.output_tokens !== undefined) existing.outputTokens = p.output_tokens;
          if (p.first_token_ms !== undefined && p.first_token_ms > 0) {
            existing.firstTokenMs = p.first_token_ms;
          }
          if (p.tokens_per_sec !== undefined) existing.tokensPerSec = p.tokens_per_sec;
        } else {
          pendingStreamDeltas.set(targetSid, {
            runId: p.run_id ?? '',
            content: p.content_delta ?? '',
            reasoning: p.reasoning_delta ?? '',
            outputTokens: p.output_tokens,
            firstTokenMs: p.first_token_ms,
            tokensPerSec: p.tokens_per_sec,
          });
        }
        scheduleFrameFlush(() => get().flushQueuedDeltas());
        return;
      }

      case 'session.job_log_chunk': {
        const p = parseJsonSafe<JobLogChunkPayload>(evt.payload);
        if (!p?.job_id || !p.chunk) return;
        const prev = pendingJobLogChunks.get(p.job_id) ?? '';
        pendingJobLogChunks.set(p.job_id, prev + p.chunk);
        scheduleFrameFlush(() => get().flushQueuedDeltas());
        const targetSid = p.session_id || evt.session_id;
        if (targetSid) {
          const known = get().jobsBySession[targetSid] ?? [];
          if (!known.some((j) => j.id === p.job_id)) {
            void get().refreshJobs(targetSid);
          }
        }
        return;
      }

      case 'session.event_appended': {
        const ev = parseJsonSafe<SessionEvent>(evt.payload);
        if (!ev || !ev.id) return;
        const targetSid = ev.session_id || evt.session_id;
        get().flushQueuedDeltas();
        set((s) => {
          const existing = s.eventsBySession[targetSid] ?? [];
          const existingIdx = existing.findIndex((x) => x.id === ev.id);
          const nextEvents =
            existingIdx >= 0
              ? existing.map((x, i) => (i === existingIdx ? ev : x))
              : [...existing, ev].sort((a, b) => a.seq - b.seq);
          const nextStreams = { ...s.streamingBuffers };
          let nextUnread = s.unreadSessionKeys;
          if (ev.event_type === 'assistant_message') {
            delete nextStreams[targetSid];
            const msgPayload = parseJsonSafe<{ finish_reason?: string }>(ev.payload);
            const reason = (msgPayload?.finish_reason || '').trim();
            const isIntermediate = reason === 'tool_calls' || reason === 'thinking_boundary';
            const targetSess = s.sessions.find((sess) => sess.id === targetSid);
            const isRoot = !targetSess?.parent_session_id;
            const isViewed =
              s.activeAppView === 'workbench' &&
              s.activeHostId === activeHostId &&
              s.activeSessionId === targetSid;
            if (!isIntermediate && isRoot && !isViewed) {
              nextUnread = addUnreadSessionKey(nextUnread, activeHostId, targetSid);
            }
          }
          const nextSessions = s.sessions.map((sess) =>
            sess.id === targetSid
              ? {
                  ...sess,
                  head_event_id: ev.id || sess.head_event_id,
                  updated_at: ev.created_at || Date.now(),
                }
              : sess
          );
          return {
            eventsBySession: { ...s.eventsBySession, [targetSid]: nextEvents },
            streamingBuffers: nextStreams,
            unreadSessionKeys: nextUnread,
            sessions: nextSessions,
            hostSnapshots: patchHostSnapshot(s.hostSnapshots, activeHostId, {
              sessions: nextSessions,
            }),
          };
        });
        if (ev.event_type === 'assistant_message' || ev.event_type === 'context_compacted') {
          void get().refreshSessionStats(targetSid);
        } else if (ev.event_type === 'system_notice') {
          const sn = parseJsonSafe<{ kind?: string }>(ev.payload);
          if (sn?.kind === 'context_compacted') {
            void get().refreshSessionStats(targetSid);
          }
        }
        if (ev.event_type === 'tool_result') {
          const tr = parseJsonSafe<{ job_id?: string }>(ev.payload);
          if (tr?.job_id) {
            void get().refreshJobs(targetSid);
          }
        }
        if (ev.event_type === 'mode_upgraded') {
          void get().refreshSessions();
          void get().refreshSessionStats(targetSid);
          if (state.activeSessionId === targetSid && state.rightPanelTab === 'prompt') {
            void get().loadPromptPreview(targetSid);
          }
        } else if (targetSid && !get().sessions.some((sess) => sess.id === targetSid)) {
          void get().refreshSessions();
        }
        return;
      }

      case 'session.approval_updated': {
        const rec = parseJsonSafe<ApprovalRecord>(evt.payload);
        if (rec && rec.id) {
          set((s) => {
            const without = s.pendingApprovals.filter((a) => a.id !== rec.id);
            const next = rec.status === 'pending' ? [rec, ...without] : without;
            return {
              pendingApprovals: next,
              hostSnapshots: patchHostSnapshot(s.hostSnapshots, activeHostId, {
                pendingApprovals: next,
              }),
            };
          });
        } else {
          void get().refreshApprovals();
        }
        return;
      }

      case 'session.status_changed': {
        const p = parseJsonSafe<StatusChangedPayload>(evt.payload);
        if (!p) return;
        const targetSid = p.session_id || evt.session_id;
        set((s) => {
          const prevSess = s.sessions.find((sess) => sess.id === targetSid);
          const prevStatus = s.sessionStatusById[targetSid] ?? prevSess?.status;
          const wasActive =
            prevStatus === 'running' ||
            prevStatus === 'waiting_approval' ||
            Boolean(s.streamingBuffers[targetSid]);
          const isRoot = !prevSess?.parent_session_id;
          const isViewed =
            s.activeAppView === 'workbench' &&
            s.activeHostId === activeHostId &&
            s.activeSessionId === targetSid;
          let nextUnread = s.unreadSessionKeys;
          if (isRoot && wasActive && p.status === 'idle' && !isViewed) {
            nextUnread = addUnreadSessionKey(nextUnread, activeHostId, targetSid);
          } else if (isViewed && p.status === 'idle') {
            nextUnread = removeUnreadSessionKey(nextUnread, activeHostId, targetSid);
          }
          const nextStreams = { ...s.streamingBuffers };
          if (p.status === 'idle' || p.status === 'error') {
            delete nextStreams[targetSid];
          }
          const nextSessions = s.sessions.map((sess) =>
            sess.id === targetSid ? { ...sess, status: p.status } : sess
          );
          return {
            sessions: nextSessions,
            hostSnapshots: patchHostSnapshot(s.hostSnapshots, activeHostId, {
              sessions: nextSessions,
            }),
            sessionStatusById: { ...s.sessionStatusById, [targetSid]: p.status },
            streamingBuffers: nextStreams,
            unreadSessionKeys: nextUnread,
          };
        });
        if (p.status === 'idle' && get().sessions.some((sess) => sess.id === targetSid)) {
          void get().refreshSessionStats(targetSid);
        }
        if (p.error) {
          get().pushToast({
            level: 'error',
            title: i18n.t('toasts.sessionError'),
            description: p.error,
          });
        }
        return;
      }

      case 'session.job_updated': {
        const job = parseJsonSafe<BackgroundJob>(evt.payload);
        if (job && job.id && job.session_id) {
          set((s) => {
            const list = s.jobsBySession[job.session_id] ?? [];
            const idx = list.findIndex((j) => j.id === job.id);
            const nextList =
              idx >= 0 ? list.map((j) => (j.id === job.id ? job : j)) : [job, ...list];
            return {
              jobsBySession: { ...s.jobsBySession, [job.session_id]: nextList },
            };
          });
        } else if (sid) {
          void get().refreshJobs(sid);
        }
        return;
      }

      case 'session.job_promote_prompt': {
        const prompt = parseJsonSafe<JobPromotePromptPayload>(evt.payload);
        if (prompt && prompt.job_id) {
          set((s) => {
            const without = s.pendingJobPromotions.filter((p) => p.job_id !== prompt.job_id);
            return {
              pendingJobPromotions: prompt.active ? [prompt, ...without] : without,
            };
          });
        }
        return;
      }

      case 'session.updated': {
        const updatedSess = parseJsonSafe<Session>(evt.payload);
        if (updatedSess && updatedSess.id) {
          if (updatedSess.parent_session_id) {
            return;
          }
          set((s) => {
            const exists = s.sessions.some((item) => item.id === updatedSess.id);
            const nextSessions = exists
              ? s.sessions.map((item) =>
                  item.id === updatedSess.id ? { ...item, ...updatedSess } : item
                )
              : [updatedSess, ...s.sessions];
            return {
              sessions: nextSessions,
              hostSnapshots: patchHostSnapshot(s.hostSnapshots, activeHostId, {
                sessions: nextSessions,
              }),
            };
          });
        } else {
          void get().refreshSessions();
        }
        return;
      }

      case 'schedule.updated': {
        set((s) => ({ scheduleRevision: s.scheduleRevision + 1 }));
        void get().refreshSessions();
        return;
      }

      case 'terminal.output': {
        const p = parseJsonSafe<TerminalOutputPayload>(evt.payload);
        if (p && p.terminal_id && p.chunk) {
          set((s) => {
            const prev = s.terminalOutputById[p.terminal_id] ?? '';
            let next = prev + p.chunk;
            if (next.length > 160_000) {
              next = next.slice(-140_000);
            }
            return {
              terminalOutputById: {
                ...s.terminalOutputById,
                [p.terminal_id]: next,
              },
            };
          });
        }
        return;
      }

      case 'terminal.status': {
        const meta = parseJsonSafe<TerminalSessionMeta>(evt.payload);
        if (meta && meta.id) {
          set((s) => {
            const exists = s.terminals.some((t) => t.id === meta.id);
            const nextList = exists
              ? s.terminals.map((t) => (t.id === meta.id ? { ...t, ...meta } : t))
              : [...s.terminals, meta];
            return {
              terminals: nextList,
              activeTerminalId: s.activeTerminalId ?? meta.id,
            };
          });
        }
        return;
      }

      case 'plugin.updated': {
        const rec = parseJsonSafe<PluginRecord>(evt.payload);
        if (rec && rec.id) {
          set((s) => {
            const exists = s.plugins.some((p) => p.id === rec.id);
            const next = exists
              ? s.plugins.map((p) => (p.id === rec.id ? rec : p))
              : [...s.plugins, rec];
            return { plugins: next };
          });
          void owlApi
            .listPluginThemes()
            .then((pluginThemes) => set({ pluginThemes }))
            .catch(() => {});
        } else {
          void get().refreshPlugins();
        }
        return;
      }

      case 'slots.updated': {
        const slots = parseJsonSafe<ActivePluginSlot[]>(evt.payload);
        if (Array.isArray(slots)) {
          slotRegistry.syncRemotePluginSlots(slots);
          set((s) => {
            const stillMounted =
              !s.activePluginAppId ||
              slots.some((sl) => sl.id === s.activePluginAppId);
            return {
              activePluginSlots: slots,
              activePluginAppId: stillMounted ? s.activePluginAppId : null,
            };
          });
          void owlApi
            .listPluginThemes()
            .then((pluginThemes) => set({ pluginThemes }))
            .catch(() => {});
        } else {
          void get().refreshPlugins();
        }
        return;
      }

      case 'plugin.toast': {
        const pt = parseJsonSafe<PluginToastPayload>(evt.payload);
        if (pt && pt.title) {
          const level =
            pt.level === 'success' || pt.level === 'warn' || pt.level === 'error'
              ? pt.level
              : 'info';
          get().pushToast({
            level,
            title: pt.title,
            description: pt.description,
            source: `plugin:${pt.plugin_id}`,
          });
        }
        return;
      }

      case 'market.updated': {
        set((s) => ({ marketRevision: s.marketRevision + 1 }));
        return;
      }

      case 'channel.updated': {
        set((s) => ({ channelRevision: s.channelRevision + 1 }));
        return;
      }

      case 'runtime.updated': {
        void get().refreshRuntimes();
        return;
      }

      case 'lan_room.updated': {
        const sid = evt.session_id || evt.root_session_id;
        void get().refreshLANRooms();
        if (sid && (get().activeSessionId === sid || get().lanRoomDetailBySession[sid])) {
          void get().loadLANRoomBySession(sid);
        }
        return;
      }

      case 'lan_room.peer_updated':
      case 'lan_room.draft_pending':
      case 'lan_room.topic_changed': {
        const sid = evt.session_id || evt.root_session_id;
        if (evt.type === 'lan_room.peer_updated' || evt.type === 'lan_room.draft_pending') {
          void get().refreshLANRooms();
        }
        if (sid) {
          void get().loadLANRoomBySession(sid);
        }
        return;
      }

      case 'lan_room.board_updated': {
        const sid = evt.session_id || evt.root_session_id;
        const bs = parseJsonSafe<LANBoardSyncResponse>(evt.payload);
        if (sid && bs && Array.isArray(bs.items)) {
          set((s) => {
            const existing = s.lanRoomDetailBySession[sid];
            if (!existing) return s;
            return {
              lanRoomDetailBySession: {
                ...s.lanRoomDetailBySession,
                [sid]: {
                  ...existing,
                  room: { ...existing.room, board_rev: bs.board_rev },
                  board_items: bs.items,
                },
              },
            };
          });
        } else if (sid) {
          void get().loadLANRoomBySession(sid);
        }
        return;
      }

      case 'lan_room.message_added': {
        const sid = evt.session_id || evt.root_session_id;
        const msg = parseJsonSafe<LANRoomMessage>(evt.payload);
        if (sid && msg && typeof msg.seq === 'number') {
          set((s) => {
            const isViewed =
              s.activeAppView === 'workbench' &&
              s.activeHostId === activeHostId &&
              s.activeSessionId === sid;
            const nextUnread =
              !isViewed && msg.sender_kind && msg.sender_kind !== 'human'
                ? addUnreadSessionKey(s.unreadSessionKeys, activeHostId, sid)
                : s.unreadSessionKeys;
            const existing = s.lanRoomDetailBySession[sid];
            if (!existing) {
              return nextUnread === s.unreadSessionKeys ? s : { unreadSessionKeys: nextUnread };
            }
            if (existing.messages.some((m) => m.seq === msg.seq)) {
              return nextUnread === s.unreadSessionKeys ? s : { unreadSessionKeys: nextUnread };
            }
            return {
              unreadSessionKeys: nextUnread,
              lanRoomDetailBySession: {
                ...s.lanRoomDetailBySession,
                [sid]: {
                  ...existing,
                  room: {
                    ...existing.room,
                    latest_seq: Math.max(existing.room.latest_seq || 0, msg.seq),
                  },
                  messages: [...existing.messages, msg].sort((a, b) => a.seq - b.seq),
                },
              },
            };
          });
        } else if (sid) {
          void get().loadLANRoomBySession(sid);
        }
        return;
      }

      case 'config.updated': {
        void get().refreshConfig();
        return;
      }

      case 'window.files_dropped': {
        if (get().activeHostId !== LOCAL_HOST_ID) {
          return;
        }
        const p = parseJsonSafe<{ items?: DroppedFileItem[] }>(evt.payload);
        if (p?.items && Array.isArray(p.items) && p.items.length > 0) {
          set((s) => ({
            pendingDroppedFiles: [...s.pendingDroppedFiles, ...p.items!],
          }));
        }
        return;
      }

      case 'app.navigate': {
        const p = parseJsonSafe<{ action?: string; target?: string }>(evt.payload);
        const action = p?.action ?? '';
        const target = p?.target ?? '';
        if (action === 'new_chat' || target === 'new_chat') {
          get().startDraftSession({ mode: 'chat' });
        } else if (action === 'open_session' && target) {
          get().setActiveAppView('workbench');
          void get().selectSession(target);
        } else if (
          target === 'workbench' ||
          target === 'memory' ||
          target === 'skills' ||
          target === 'schedules' ||
          target === 'analytics' ||
          target === 'plugins' ||
          target === 'settings'
        ) {
          get().setActiveAppView(target);
        }
        return;
      }

      default:
        break;
    }
  },

  attachDroppedFiles: (items: DroppedFileItem[]) => {
    if (!items.length) return;
    set((s) => ({
      pendingDroppedFiles: [...s.pendingDroppedFiles, ...items],
    }));
  },

  consumePendingDroppedFiles: () => {
    const current = get().pendingDroppedFiles;
    if (current.length > 0) {
      set({ pendingDroppedFiles: [] });
    }
    return current;
  },

  loadSessionEvents: async (sessionId: string, force = false) => {
    const state = get();
    if (!force && state.eventsBySession[sessionId] !== undefined) {
      return state.eventsBySession[sessionId];
    }
    if (state.loadingSessionEvents[sessionId]) {
      return state.eventsBySession[sessionId] ?? [];
    }
    set((s) => ({
      loadingSessionEvents: { ...s.loadingSessionEvents, [sessionId]: true },
    }));
    try {
      const events = await owlApi.getSessionEvents(sessionId);
      set((s) => {
        const existing = s.eventsBySession[sessionId] ?? [];
        const byId = new Map<string, SessionEvent>();
        for (const ev of events) byId.set(ev.id, ev);
        for (const ev of existing) byId.set(ev.id, ev);
        const merged = Array.from(byId.values()).sort((a, b) => a.seq - b.seq);
        return {
          eventsBySession: { ...s.eventsBySession, [sessionId]: merged },
          loadingSessionEvents: { ...s.loadingSessionEvents, [sessionId]: false },
        };
      });
      return get().eventsBySession[sessionId] ?? events;
    } catch {
      set((s) => ({
        loadingSessionEvents: { ...s.loadingSessionEvents, [sessionId]: false },
      }));
      return get().eventsBySession[sessionId] ?? [];
    }
  },

  startDraftSession: (opts) => {
    const wsId = opts?.workspace_id ?? null;
    set({
      activeSessionId: null,
      draftWorkspaceId: wsId,
      draftMode: wsId ? 'task' : opts?.mode ?? 'chat',
      draftIncognito: Boolean(opts?.incognito),
      draftModelOverride: undefined,
      draftThinkingEffort: undefined,
      draftApprovalPolicy: 'default',
      draftRuntimeId: 'owl-native',
      activeAppView: 'workbench',
      activePluginAppId: null,
      selectedJobId: null,
    });
  },

  setDraftWorkspace: (workspaceId) => {
    set({
      draftWorkspaceId: workspaceId,
      draftMode: workspaceId ? 'task' : 'chat',
    });
  },

  setDraftIncognito: (incognito) => {
    set({ draftIncognito: incognito });
  },

  setDraftModelOverride: (providerId, modelId, thinkingEffort) => {
    const cleanModel = modelId.trim();
    const override = providerId && cleanModel ? `${providerId}/${cleanModel}` : cleanModel;
    set({
      draftModelOverride: override || undefined,
      draftThinkingEffort: thinkingEffort !== undefined ? thinkingEffort.trim() || undefined : undefined,
    });
  },

  setDraftApprovalPolicy: (policy) => {
    set({ draftApprovalPolicy: policy });
  },

  setDraftRuntimeId: (runtimeId) => {
    set({
      draftRuntimeId: runtimeId || 'owl-native',
      draftModelOverride: undefined,
      draftThinkingEffort: undefined,
    });
  },

  refreshRuntimes: async () => {
    const hostId = get().activeHostId;
    try {
      const agentRuntimes = await owlApi.listRuntimes(hostId);
      set((s) => {
        const nextSnapshots = patchHostSnapshot(s.hostSnapshots, hostId, { agentRuntimes });
        if (s.activeHostId !== hostId) return { hostSnapshots: nextSnapshots };
        return { agentRuntimes, hostSnapshots: nextSnapshots };
      });
    } catch {
      // ignore transient error
    }
  },

  refreshUserProfile: async () => {
    try {
      const userProfile = await owlApi.getUserProfile();
      set({ userProfile });
    } catch {
      // ignore transient error
    }
  },

  updateUserProfile: async (input) => {
    try {
      const updated = await owlApi.updateUserProfile(input);
      set({ userProfile: updated });
      get().pushToast({
        level: 'success',
        title: i18n.t('lanRoom.profileSaved'),
      });
      return updated;
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
      return null;
    }
  },

  refreshLANRooms: async () => {
    const hostId = get().activeHostId;
    try {
      const lanRooms = await owlApi.listLANRooms(hostId);
      set((s) => {
        const nextSnapshots = patchHostSnapshot(s.hostSnapshots, hostId, { lanRooms });
        if (s.activeHostId !== hostId) return { hostSnapshots: nextSnapshots };
        return { lanRooms, hostSnapshots: nextSnapshots };
      });
    } catch {
      // ignore transient error
    }
  },

  loadLANRoomBySession: async (sessionId: string) => {
    try {
      const detail = await owlApi.getLANRoomBySession(sessionId);
      set((s) => ({
        lanRoomDetailBySession: {
          ...s.lanRoomDetailBySession,
          [sessionId]: detail,
        },
        lanRooms: [
          detail.room,
          ...s.lanRooms.filter((r) => r.room_id !== detail.room.room_id),
        ],
      }));
      return detail;
    } catch {
      return null;
    }
  },

  openLANRoomModal: (mode, workspaceId) => {
    set({ lanRoomModal: { mode, workspaceId } });
  },

  closeLANRoomModal: () => {
    set({ lanRoomModal: null });
  },

  openLANRoomSeatTrace: (roomId, seat, targetTimestamp) => {
    set({ lanRoomTraceTarget: { roomId, seat, targetTimestamp } });
  },

  closeLANRoomSeatTrace: () => {
    set({ lanRoomTraceTarget: null });
  },

  insertLANRoomMention: (roomId, handle) => {
    set((s) => ({
      pendingLANRoomMention: {
        roomId,
        handle,
        seq: (s.pendingLANRoomMention?.seq ?? 0) + 1,
      },
    }));
  },

  clearLANRoomMention: () => {
    set({ pendingLANRoomMention: null });
  },

  selectSession: async (sessionId: string) => {
    set((s) => ({
      activeSessionId: sessionId,
      activeAppView: 'workbench',
      activePluginAppId: null,
      selectedJobId: null,
      unreadSessionKeys: removeUnreadSessionKey(s.unreadSessionKeys, s.activeHostId, sessionId),
    }));
    try {
      const selectedSess = get().sessions.find((s) => s.id === sessionId);
      if (selectedSess?.session_kind === 'lan_group') {
        void get().loadLANRoomBySession(sessionId);
      }
      const [events, approvals, jobs, stats] = await Promise.all([
        owlApi.getSessionEvents(sessionId),
        owlApi.listApprovals(sessionId),
        owlApi.listJobs(sessionId),
        owlApi.getSessionStats(sessionId).catch(() => null),
      ]);
      set((s) => {
        const otherPending = s.pendingApprovals.filter((a) => a.session_id !== sessionId);
        return {
          eventsBySession: { ...s.eventsBySession, [sessionId]: events },
          sessionStatsById: stats
            ? { ...s.sessionStatsById, [sessionId]: stats }
            : s.sessionStatsById,
          pendingApprovals: [
            ...otherPending,
            ...approvals.filter((a) => a.status === 'pending'),
          ],
          jobsBySession: { ...s.jobsBySession, [sessionId]: jobs },
        };
      });
      if (get().rightPanelOpen && get().rightPanelTab === 'prompt') {
        void get().loadPromptPreview(sessionId);
      }
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.loadSessionFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  },

  createSession: async (input) => {
    const scopeKey = `${input.mode}:${input.mode === 'task' ? input.workspace_id || '' : ''}`;

    // Reuse an existing unused empty session in the same scope rather than spawning duplicates on repeated clicks.
    if (!input.force && !input.incognito && !input.title) {
      const existingInFlight = inFlightCreateSessions.get(scopeKey);
      if (existingInFlight) {
        return existingInFlight;
      }

      const state = get();
      const targetWsId = input.mode === 'task' ? input.workspace_id || '' : '';
      const existingEmpty = state.sessions.find((sess) => {
        if (sess.parent_session_id) return false;
        if (sess.incognito || sess.status !== 'idle') return false;
        if (input.mode === 'task') {
          if (sess.mode !== 'task' || (sess.workspace_id || '') !== targetWsId) return false;
        } else {
          if (sess.mode !== 'chat' || Boolean(sess.workspace_id)) return false;
        }
        const loadedEvents = state.eventsBySession[sess.id];
        if (loadedEvents !== undefined) {
          return loadedEvents.length === 0;
        }
        return !sess.head_event_id;
      });

      if (existingEmpty) {
        if (state.activeSessionId === existingEmpty.id) {
          set({ activeAppView: 'workbench', activePluginAppId: null });
        } else {
          await get().selectSession(existingEmpty.id);
        }
        return existingEmpty;
      }
    }

    const promise = (async (): Promise<Session | null> => {
      try {
        const { force: _force, ...payload } = input;
        const sess = await owlApi.createSession(payload);
        set((s) => {
          const nextSessions = [sess, ...s.sessions.filter((item) => item.id !== sess.id)];
          return {
            sessions: nextSessions,
            hostSnapshots: patchHostSnapshot(s.hostSnapshots, s.activeHostId, {
              sessions: nextSessions,
            }),
            activeSessionId: sess.id,
            eventsBySession: {
              ...s.eventsBySession,
              [sess.id]: s.eventsBySession[sess.id] ?? [],
            },
            activeAppView: 'workbench',
            activePluginAppId: null,
          };
        });
        void get().refreshSessionStats(sess.id);
        return sess;
      } catch (err) {
        get().pushToast({
          level: 'error',
          title: i18n.t('toasts.createSessionFailed'),
          description: err instanceof Error ? err.message : String(err),
        });
        return null;
      } finally {
        inFlightCreateSessions.delete(scopeKey);
      }
    })();

    if (!input.force && !input.incognito && !input.title) {
      inFlightCreateSessions.set(scopeKey, promise);
    }
    return promise;
  },

  renameSession: async (sessionId, title) => {
    const trimmed = title.trim();
    if (!trimmed) return;
    try {
      const updated = await owlApi.renameSession(sessionId, trimmed);
      set((s) => ({
        sessions: s.sessions.map((item) => (item.id === sessionId ? updated : item)),
      }));
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.renameFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  },

  toggleSessionIncognito: async (sessionId, incognito) => {
    try {
      const updated = await owlApi.setSessionIncognito(sessionId, incognito);
      set((s) => ({
        sessions: s.sessions.map((item) => (item.id === sessionId ? updated : item)),
      }));
      get().pushToast({
        level: 'info',
        title: incognito ? i18n.t('toasts.incognitoOn') : i18n.t('toasts.incognitoOff'),
        description: incognito
          ? i18n.t('toasts.incognitoOnDesc')
          : i18n.t('toasts.incognitoOffDesc'),
      });
      if (get().rightPanelOpen && get().rightPanelTab === 'prompt') {
        void get().loadPromptPreview(sessionId);
      }
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  },

  setSessionModel: async (sessionId, providerId, modelId, thinkingEffort) => {
    const combined = providerId ? `${providerId}/${modelId}` : modelId;
    try {
      const updated = await owlApi.setSessionModel(
        sessionId,
        combined,
        thinkingEffort !== undefined ? thinkingEffort : ''
      );
      set((s) => ({
        sessions: s.sessions.map((item) => (item.id === sessionId ? updated : item)),
      }));
      void get().refreshSessionStats(sessionId);
      const effortSuffix = thinkingEffort?.trim() ? ` (${thinkingEffort.trim()})` : '';
      get().pushToast({
        level: 'success',
        title: i18n.t('chat.modelSwitched', {
          model: `${modelId || i18n.t('runtimes.defaultModelLabel')}${effortSuffix}`,
        }),
      });
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  },

  setSessionApprovalPolicy: async (sessionId, policy) => {
    try {
      const updated = await owlApi.setSessionApprovalPolicy(sessionId, policy);
      set((s) => ({
        sessions: s.sessions.map((item) => (item.id === sessionId ? updated : item)),
      }));
      const modeLabel =
        policy === 'smart'
          ? i18n.t('chat.approvalModeSmart')
          : policy === 'allow_all'
          ? i18n.t('chat.approvalModeAllowAll')
          : i18n.t('chat.approvalModeDefault');
      get().pushToast({
        level: 'info',
        title: i18n.t('chat.approvalModeUpdated', { mode: modeLabel }),
      });
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  },

  setSessionRuntime: async (sessionId, runtimeId) => {
    const nextId = runtimeId || 'owl-native';
    try {
      const updated = await owlApi.setSessionRuntime(sessionId, nextId);
      set((s) => ({
        sessions: s.sessions.map((item) => (item.id === sessionId ? updated : item)),
      }));
      if (updated.session_kind === 'lan_group') {
        void get().loadLANRoomBySession(sessionId);
      }
      const matched = get().agentRuntimes.find((r) => r.id === nextId);
      get().pushToast({
        level: 'success',
        title: i18n.t('runtimes.switchedToast', { name: matched?.name ?? nextId }),
      });
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  },

  toggleSessionPinned: async (sessionId, pinned) => {
    try {
      const updated = await owlApi.setSessionPinned(sessionId, pinned);
      set((s) => ({
        sessions: s.sessions.map((item) => (item.id === sessionId ? { ...item, ...updated } : item)),
      }));
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  },

  upgradeSessionToTask: async (sessionId, workspaceId) => {
    try {
      const updated = await owlApi.upgradeSession(sessionId, workspaceId);
      set((s) => ({
        sessions: s.sessions.map((item) => (item.id === sessionId ? updated : item)),
      }));
      get().pushToast({
        level: 'success',
        title: i18n.t('toasts.upgradeSuccess'),
        description: i18n.t('toasts.upgradeSuccessDesc'),
      });
      const events = await owlApi.getSessionEvents(sessionId);
      set((s) => ({
        eventsBySession: { ...s.eventsBySession, [sessionId]: events },
      }));
      void get().refreshSessionStats(sessionId);
      if (get().rightPanelOpen && get().rightPanelTab === 'prompt') {
        void get().loadPromptPreview(sessionId);
      }
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.upgradeFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  },

  forkSession: async (sessionId, upToEventId) => {
    try {
      const source = get().sessions.find((s) => s.id === sessionId);
      const baseTitle = source?.title || i18n.t('chat.untitled');
      const forkTitle = `${baseTitle} (${i18n.t('chat.forkSuffix')})`;
      const forked = await owlApi.forkSession(sessionId, {
        up_to_event_id: upToEventId,
        title: forkTitle,
      });
      await get().refreshSessions();
      await get().selectSession(forked.id);
      get().pushToast({
        level: 'success',
        title: i18n.t('chat.forkSuccess'),
        description: forked.title,
      });
      return forked;
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('chat.forkFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
      return null;
    }
  },

  rewindSession: async (sessionId, eventId) => {
    try {
      const res = await owlApi.rewindSession(sessionId, eventId);
      pendingStreamDeltas.delete(sessionId);
      const selectedSess = get().sessions.find((s) => s.id === sessionId);
      if (selectedSess?.session_kind === 'lan_group') {
        void get().loadLANRoomBySession(sessionId);
      }
      const [events, approvals, jobs, stats] = await Promise.all([
        owlApi.getSessionEvents(sessionId),
        owlApi.listApprovals(sessionId),
        owlApi.listJobs(sessionId),
        owlApi.getSessionStats(sessionId).catch(() => null),
      ]);
      set((s) => {
        const nextStreams = { ...s.streamingBuffers };
        delete nextStreams[sessionId];
        const otherPending = s.pendingApprovals.filter((a) => a.session_id !== sessionId);
        return {
          sessions: s.sessions.map((item) =>
            item.id === sessionId ? { ...item, ...res.session, status: 'idle' } : item
          ),
          sessionStatusById: { ...s.sessionStatusById, [sessionId]: 'idle' },
          eventsBySession: { ...s.eventsBySession, [sessionId]: events },
          streamingBuffers: nextStreams,
          pendingApprovals: [
            ...otherPending,
            ...approvals.filter((a) => a.status === 'pending'),
          ],
          pendingJobPromotions: s.pendingJobPromotions.filter((p) => p.session_id !== sessionId),
          jobsBySession: { ...s.jobsBySession, [sessionId]: jobs },
          sessionStatsById: stats
            ? { ...s.sessionStatsById, [sessionId]: stats }
            : s.sessionStatsById,
        };
      });
      get().pushToast({
        level: 'info',
        title: i18n.t('chat.recallSuccess'),
      });
      return res.restored_content ?? '';
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('chat.recallFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
      return null;
    }
  },

  deleteSession: async (sessionId) => {
    await get().deleteHostSession(get().activeHostId, sessionId);
  },

  sendMessage: async (sessionId, content) => {
    const trimmed = content.trim();
    if (!trimmed) return;
    if (get().compactingBySession[sessionId]) {
      return;
    }
    const targetSess = get().sessions.find((item) => item.id === sessionId);
    const isExternalRuntime =
      Boolean(targetSess?.runtime_id) && targetSess?.runtime_id !== 'owl-native';
    const isCompactCmd = !isExternalRuntime && /^\/compact(?:\s|$)/i.test(trimmed);
    if (isCompactCmd) {
      set((s) => ({
        compactingBySession: { ...s.compactingBySession, [sessionId]: true },
      }));
    }
    try {
      const res = await owlApi.sendMessage(sessionId, {
        content: trimmed,
        source_channel: 'channel:desktop',
      });
      const handledAsCmd = Boolean(res?.handled_as_cmd || res?.handled);
      if (handledAsCmd) {
        const targetSid = res.session_id && res.session_id !== sessionId ? res.session_id : sessionId;
        if (res.session_id && res.session_id !== sessionId) {
          await get().refreshSessions();
          await get().selectSession(res.session_id);
        } else {
          await get().refreshSessions();
          const events = await owlApi.getSessionEvents(sessionId);
          set((s) => ({
            eventsBySession: { ...s.eventsBySession, [sessionId]: events },
          }));
          void get().refreshSessionStats(sessionId);
        }
        if (res.export_content) {
          const fmt = (res.export_format || 'md').toLowerCase();
          const ext = fmt === 'jsonl' ? 'jsonl' : 'md';
          const saveRes = await saveTextFile(`owl-session-${targetSid.slice(0, 8)}.${ext}`, res.export_content, {
            mimeType: ext === 'jsonl' ? 'application/x-ndjson;charset=utf-8' : 'text/markdown;charset=utf-8',
          });
          if (saveRes.saved && !saveRes.cancelled) {
            get().pushToast({
              level: 'success',
              title: i18n.t('chat.exportSuccess', { format: ext.toUpperCase() }),
              description: saveRes.path,
            });
          }
        } else if (res.reply_text) {
          const isMultilineOrLong = res.reply_text.includes('\n') || res.reply_text.length > 120;
          if (isMultilineOrLong) {
            const notice: CommandNotice = {
              id: `cmd-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`,
              command: trimmed,
              reply: res.reply_text,
              timestamp: Date.now(),
            };
            set((s) => ({
              commandNoticesBySession: {
                ...s.commandNoticesBySession,
                [targetSid]: [...(s.commandNoticesBySession[targetSid] ?? []).slice(-4), notice],
              },
            }));
          } else {
            get().pushToast({
              level: 'info',
              title: i18n.t('toasts.commandResult'),
              description: res.reply_text,
            });
          }
        }
      }
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.sendFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      if (isCompactCmd) {
        set((s) => {
          const next = { ...s.compactingBySession };
          delete next[sessionId];
          return { compactingBySession: next };
        });
      }
    }
  },

  dismissCommandNotice: (sessionId, noticeId) =>
    set((s) => ({
      commandNoticesBySession: {
        ...s.commandNoticesBySession,
        [sessionId]: (s.commandNoticesBySession[sessionId] ?? []).filter(
          (n) => n.id !== noticeId
        ),
      },
    })),

  cancelSession: async (sessionId) => {
    try {
      await owlApi.cancelSession(sessionId);
      get().pushToast({ level: 'info', title: i18n.t('toasts.cancelSent') });
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.cancelFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  },

  loadPromptPreview: async (sessionId) => {
    set({ promptPreviewLoading: true });
    try {
      const preview = await owlApi.getPromptPreview(sessionId);
      set({ promptPreview: preview, promptPreviewLoading: false });
    } catch (err) {
      set({ promptPreviewLoading: false });
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.loadSessionFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  },

  resolveApproval: async (approvalId, input) => {
    try {
      const resolved = await owlApi.resolveApproval(approvalId, input);
      set((s) => ({
        pendingApprovals: s.pendingApprovals.filter((a) => a.id !== approvalId),
      }));
      get().pushToast({
        level: input.approved ? 'success' : 'info',
        title: input.approved
          ? i18n.t('approval.approvedToast')
          : i18n.t('approval.rejectedToast'),
        description: resolved?.tool_name ? resolved.tool_name : undefined,
      });
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
      void get().refreshApprovals();
    }
  },

  loadJobLog: async (jobId) => {
    try {
      const res = await owlApi.getJobLog(jobId);
      set((s) => ({
        jobLogsById: { ...s.jobLogsById, [jobId]: res.content ?? '' },
      }));
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.loadSessionFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  },

  setJobNotifyMode: async (jobId, mode) => {
    try {
      const updated = await owlApi.setJobNotifyMode(jobId, mode);
      set((s) => {
        const list = s.jobsBySession[updated.session_id] ?? [];
        return {
          jobsBySession: {
            ...s.jobsBySession,
            [updated.session_id]: list.map((j) => (j.id === jobId ? updated : j)),
          },
        };
      });
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  },

  killJob: async (jobId, sessionId) => {
    try {
      await owlApi.killJob(jobId);
      get().pushToast({ level: 'info', title: i18n.t('toasts.cancelSent') });
      void get().refreshJobs(sessionId);
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.cancelFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  },

  patchConfigLive: async (patch, successMsg) => {
    try {
      const updated = await owlApi.patchConfig(patch);
      const nextLang = updated?.runtime?.ui_language
        ? normalizeLanguage(updated.runtime.ui_language)
        : get().language;
      const nextScale = updated?.runtime?.ui_font_scale
        ? normalizeFontScale(updated.runtime.ui_font_scale)
        : get().fontScale;
      const nextShowRecent =
        typeof updated?.runtime?.ui_show_recent_messages === 'boolean'
          ? updated.runtime.ui_show_recent_messages
          : get().showRecentMessages;
      setAppLanguage(nextLang);
      applyFontScaleToDom(nextScale);
      persistShowRecentMessages(nextShowRecent);
      void owlApi.setWindowTheme(get().theme);
      set({
        config: updated,
        language: nextLang,
        fontScale: nextScale,
        showRecentMessages: nextShowRecent,
      });

      const activeId = get().activeSessionId;
      if (activeId) {
        void get().refreshSessionStats(activeId);
      }

      if (successMsg) {
        get().pushToast({ level: 'success', title: successMsg });
      }
      return true;
    } catch (err) {
      const locked = err instanceof OwlApiError && err.isLocked;
      get().pushToast({
        level: locked ? 'warn' : 'error',
        title: locked ? i18n.t('toasts.configLocked') : i18n.t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
      return false;
    }
  },

  setActiveAppView: (view) =>
    set((s) => ({
      activeAppView: view,
      activePluginAppId: null,
      unreadSessionKeys:
        view === 'workbench' && s.activeSessionId
          ? removeUnreadSessionKey(s.unreadSessionKeys, s.activeHostId, s.activeSessionId)
          : s.unreadSessionKeys,
    })),
  setSettingsTab: (tab) => set({ settingsTab: tab }),
  openSettingsTab: (tab) => set({ activeAppView: 'settings', activePluginAppId: null, settingsTab: tab }),
  setSkillsToolsTab: (tab) => set({ skillsToolsTab: tab }),
  openSkillsToolsTab: (tab) =>
    set({ activeAppView: 'skills', activePluginAppId: null, skillsToolsTab: tab }),
  setActivePluginAppId: (id) =>
    set({ activePluginAppId: id, activeAppView: id ? 'plugins' : 'workbench' }),
  setRightPanelOpen: (open) => set({ rightPanelOpen: open }),
  setRightPanelTab: (tab) => {
    set({ rightPanelTab: tab, rightPanelOpen: true });
    if (tab === 'prompt') {
      const sid = get().activeSessionId;
      if (sid) void get().loadPromptPreview(sid);
    } else if (tab === 'jobs') {
      const sid = get().activeSessionId;
      if (sid) void get().refreshJobs(sid);
    }
  },
  revealWorkspaceSettings: () =>
    set((s) => ({
      rightPanelOpen: true,
      rightPanelTab: 'workspace',
      workspaceSettingsRevealTick: s.workspaceSettingsRevealTick + 1,
    })),
  saveComposerDraft: (key, draft) =>
    set((s) => {
      const isEmpty =
        !draft.input &&
        draft.attachedPaths.length === 0 &&
        draft.selectedSkills.length === 0 &&
        draft.pendingDraftFiles.length === 0;
      const next = { ...s.composerDrafts };
      if (isEmpty) {
        if (!(key in next)) return s;
        delete next[key];
      } else {
        next[key] = draft;
      }
      return { composerDrafts: next };
    }),
  clearComposerDraft: (key, revokeUrls = false) =>
    set((s) => {
      const existing = s.composerDrafts[key];
      if (!existing) return s;
      if (revokeUrls) {
        for (const f of existing.pendingDraftFiles) {
          if (f.previewUrl) URL.revokeObjectURL(f.previewUrl);
        }
      }
      const next = { ...s.composerDrafts };
      delete next[key];
      return { composerDrafts: next };
    }),
  setSelectedJobId: (jobId) => set({ selectedJobId: jobId }),
  openJobDetails: (jobId, sessionId) => {
    const sid = sessionId || get().activeSessionId;
    set({
      rightPanelOpen: true,
      rightPanelTab: 'jobs',
      selectedJobId: jobId,
    });
    if (sid) {
      void get().refreshJobs(sid);
    }
    if (jobId) {
      void get().loadJobLog(jobId);
    }
  },
  openPromptInspector: () => {
    const sid = get().activeSessionId;
    set({ rightPanelOpen: true, rightPanelTab: 'prompt' });
    if (sid) void get().loadPromptPreview(sid);
  },

  toggleTheme: () => {
    const next: ThemeMode = get().theme === 'dark' ? 'light' : 'dark';
    get().selectTheme(next === 'light' ? BUILTIN_LIGHT_THEME_ID : BUILTIN_DARK_THEME_ID, true);
  },

  setTheme: (theme) => {
    get().selectTheme(theme === 'light' ? BUILTIN_LIGHT_THEME_ID : BUILTIN_DARK_THEME_ID, true);
  },

  selectTheme: (themeId, persist = true) => {
    const state = get();
    const applied = applyThemeToDocument({
      themeId,
      fallbackBase: state.theme,
      pluginThemes: state.pluginThemes,
      customCSS: state.customThemeCSS,
    });
    persistThemePreference(applied.effectiveThemeId, applied.effectiveBase);
    set({ activeThemeId: applied.effectiveThemeId, theme: applied.effectiveBase });
    if (persist) {
      void owlApi.patchLocalConfig({ runtime: { ui_theme_id: applied.effectiveThemeId } }).catch(() => {});
    }
  },

  setCustomThemeCSS: (css, persist = false) => {
    const state = get();
    applyThemeToDocument({
      themeId: state.activeThemeId,
      fallbackBase: state.theme,
      pluginThemes: state.pluginThemes,
      customCSS: css,
    });
    persistCustomThemeCSS(css);
    set({ customThemeCSS: css });
    if (persist) {
      void owlApi
        .patchLocalConfig({ runtime: { custom_theme_css: css } })
        .then(() => {
          get().pushToast({ level: 'success', title: i18n.t('settings.runtime.themeCssSaved') });
        })
        .catch((err) => {
          get().pushToast({
            level: 'error',
            title: i18n.t('toasts.configFailed'),
            description: err instanceof Error ? err.message : String(err),
          });
        });
    }
  },

  setFontScale: (scale, persist = true) => {
    applyFontScaleToDom(scale);
    set({ fontScale: scale });
    if (persist) {
      void owlApi.patchLocalConfig({ runtime: { ui_font_scale: scale } }).catch(() => {});
    }
  },

  setShowRecentMessages: (enabled, persist = true) => {
    persistShowRecentMessages(enabled);
    set({ showRecentMessages: enabled });
    if (persist) {
      void owlApi
        .patchLocalConfig({ runtime: { ui_show_recent_messages: enabled } })
        .catch(() => {});
    }
  },

  markSessionRead: (hostId, sessionId) => {
    set((s) => ({
      unreadSessionKeys: removeUnreadSessionKey(s.unreadSessionKeys, hostId, sessionId),
    }));
  },

  setLanguage: (lang, persist = true) => {
    setAppLanguage(lang);
    set({ language: lang });
    if (persist) {
      void owlApi.patchLocalConfig({ runtime: { ui_language: lang } }).catch(() => {});
    }
  },

  toggleLanguage: () => {
    const next: UILanguage = get().language === 'zh-CN' ? 'en-US' : 'zh-CN';
    get().setLanguage(next, true);
  },

  pushToast: (toast) => {
    const id = randomId('toast');
    const createdAt = Date.now();
    set((s) => ({
      toasts: [...s.toasts.slice(-4), { ...toast, id }],
      notifications: [
        { ...toast, id, createdAt, read: s.notificationCenterOpen },
        ...s.notifications.slice(0, 99),
      ],
    }));
    setTimeout(() => {
      get().dismissToast(id);
    }, 4500);
    return id;
  },

  dismissToast: (id) =>
    set((s) => ({ toasts: s.toasts.filter((t) => t.id !== id) })),

  setNotificationCenterOpen: (open) =>
    set((s) => ({
      notificationCenterOpen: open,
      notifications: open
        ? s.notifications.map((n) => (n.read ? n : { ...n, read: true }))
        : s.notifications,
    })),

  markAllNotificationsRead: () =>
    set((s) => ({
      notifications: s.notifications.map((n) => (n.read ? n : { ...n, read: true })),
    })),

  dismissNotification: (id) =>
    set((s) => ({ notifications: s.notifications.filter((n) => n.id !== id) })),

  clearNotifications: () => set({ notifications: [] }),

  openModal: (req) => set({ modal: { ...req, id: randomId('modal') } }),
  closeModal: () => set({ modal: null }),
  setGlobalSearchOpen: (open: boolean) => set({ globalSearchOpen: open }),
  setPendingSearchJump: (target) => set({ pendingSearchJump: target }),
  openFilePreview: (target) => set({ filePreviewTarget: target }),
  closeFilePreview: () => set({ filePreviewTarget: null }),

  refreshTerminals: async () => {
    try {
      const list = await owlApi.listTerminals(true);
      set((s) => {
        const nextOutputs = { ...s.terminalOutputById };
        for (const t of list) {
          if (t.output !== undefined && !nextOutputs[t.id]) {
            nextOutputs[t.id] = t.output;
          }
        }
        const activeStillValid =
          s.activeTerminalId && list.some((t) => t.id === s.activeTerminalId);
        return {
          terminals: list,
          terminalOutputById: nextOutputs,
          activeTerminalId: activeStillValid ? s.activeTerminalId : (list[0]?.id ?? null),
        };
      });
    } catch {
      // ignore if offline
    }
  },

  createTerminal: async (input) => {
    try {
      const created = await owlApi.createTerminal(input);
      set((s) => {
        const exists = s.terminals.some((t) => t.id === created.id);
        const nextList = exists
          ? s.terminals.map((t) => (t.id === created.id ? created : t))
          : [...s.terminals, created];
        const nextOut = { ...s.terminalOutputById };
        if (created.output && !nextOut[created.id]) {
          nextOut[created.id] = created.output;
        }
        return {
          terminals: nextList,
          terminalOutputById: nextOut,
          activeTerminalId: created.id,
        };
      });
      return created;
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('terminal.createFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
      return null;
    }
  },

  closeTerminal: async (id) => {
    try {
      await owlApi.closeTerminal(id);
    } catch {
      // already closed
    }
    set((s) => {
      const nextList = s.terminals.filter((t) => t.id !== id);
      const nextOut = { ...s.terminalOutputById };
      delete nextOut[id];
      const nextActive =
        s.activeTerminalId === id ? (nextList[nextList.length - 1]?.id ?? null) : s.activeTerminalId;
      return {
        terminals: nextList,
        terminalOutputById: nextOut,
        activeTerminalId: nextActive,
      };
    });
  },

  clearTerminal: async (id) => {
    try {
      await owlApi.clearTerminal(id);
    } catch {
      // ignore
    }
    set((s) => ({
      terminalOutputById: { ...s.terminalOutputById, [id]: '' },
    }));
  },

  setActiveTerminalId: (id) => set({ activeTerminalId: id }),

  decideJobPromotion: async (jobId, action, extendSec) => {
    try {
      await owlApi.decideJobPromotion(jobId, action, extendSec);
      set((s) => ({
        pendingJobPromotions: s.pendingJobPromotions.filter((p) => p.job_id !== jobId),
      }));
      if (action === 'promote_now') {
        get().pushToast({
          level: 'info',
          title: i18n.t('jobPromote.promotedToast'),
        });
      } else if (action === 'extend') {
        get().pushToast({
          level: 'info',
          title: i18n.t('jobPromote.extendedToast', { sec: extendSec ?? 30 }),
        });
      } else if (action === 'block_wait') {
        get().pushToast({
          level: 'info',
          title: i18n.t('jobPromote.blockingToast'),
        });
      }
    } catch (err) {
      set((s) => ({
        pendingJobPromotions: s.pendingJobPromotions.filter((p) => p.job_id !== jobId),
      }));
      get().pushToast({
        level: 'error',
        title: i18n.t('jobPromote.actionFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  },

  // ---- Phase 6: LAN Multi-Device Fleet Control Actions ----

  refreshRemoteHosts: async () => {
    try {
      const [remoteHosts, localServerStatus] = await Promise.all([
        owlApi.listRemoteHosts(),
        owlApi.getLocalRemoteServer().catch(() => get().localServerStatus),
      ]);
      const validIds = new Set<string>([LOCAL_HOST_ID, ...remoteHosts.map((h) => h.id)]);
      const activeGone = !validIds.has(get().activeHostId);
      set((s) => {
        const nextSnapshots: Record<string, HostSidebarSnapshot> = {};
        for (const [hid, snap] of Object.entries(s.hostSnapshots)) {
          if (validIds.has(hid)) nextSnapshots[hid] = snap;
        }
        return {
          remoteHosts,
          localServerStatus,
          hostSnapshots: nextSnapshots,
        };
      });
      if (activeGone) {
        await get().switchActiveHost(LOCAL_HOST_ID);
      }
      void get().refreshAllHostSnapshots();
    } catch {
      // ignore transient errors
    }
  },

  refreshLocalServerStatus: async () => {
    try {
      const localServerStatus = await owlApi.getLocalRemoteServer();
      set({ localServerStatus });
    } catch {
      // ignore
    }
  },

  updateLocalServerConfig: async (cfg) => {
    try {
      const status = await owlApi.updateLocalRemoteServer(cfg);
      set({ localServerStatus: status });
      return status;
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('hosts.serverUpdateFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
      return null;
    }
  },

  rotateLocalServerToken: async () => {
    try {
      const status = await owlApi.rotateLocalRemoteToken();
      set({ localServerStatus: status });
      get().pushToast({
        level: 'success',
        title: i18n.t('hosts.tokenRotated'),
      });
      return status;
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('hosts.serverUpdateFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
      return null;
    }
  },

  refreshHostSnapshot: async (hostId: string) => {
    const target = hostId?.trim() || LOCAL_HOST_ID;
    set((s) => ({
      hostSnapshots: patchHostSnapshot(s.hostSnapshots, target, { loading: true }),
    }));
    try {
      const [workspaces, sessions, agentRuntimes, approvals, lanRooms] = await Promise.all([
        owlApi.listWorkspaces(target),
        owlApi.listSessions(undefined, target),
        owlApi.listRuntimes(target).catch(() => [] as AgentRuntimeView[]),
        owlApi.listApprovals(undefined, target).catch(() => [] as ApprovalRecord[]),
        owlApi.listLANRooms(target).catch(() => [] as LANRoomRecord[]),
      ]);
      const pendingApprovals = approvals.filter((a) => a.status === 'pending');
      const snap: HostSidebarSnapshot = {
        hostId: target,
        workspaces,
        sessions,
        agentRuntimes,
        pendingApprovals,
        lanRooms,
        loadedAt: Date.now(),
        loading: false,
        error: null,
      };
      set((s) => {
        const nextSnapshots = { ...s.hostSnapshots, [target]: snap };
        if (s.activeHostId === target) {
          return {
            hostSnapshots: nextSnapshots,
            workspaces,
            sessions,
            agentRuntimes,
            pendingApprovals,
            lanRooms,
          };
        }
        return { hostSnapshots: nextSnapshots };
      });
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      set((s) => ({
        hostSnapshots: patchHostSnapshot(s.hostSnapshots, target, {
          loading: false,
          error: msg,
        }),
      }));
    }
  },

  refreshAllHostSnapshots: async () => {
    const hosts = get().remoteHosts.filter((h) => h.enabled && h.status !== 'refused');
    await Promise.all([
      get().refreshHostSnapshot(LOCAL_HOST_ID),
      ...hosts.map((h) => get().refreshHostSnapshot(h.id)),
    ]);
  },

  switchActiveHost: async (hostId: string) => {
    const target = hostId?.trim() || LOCAL_HOST_ID;
    const prevHost = get().activeHostId;
    if (prevHost === target) return;

    const epoch = ++hostSwitchEpoch;
    pendingStreamDeltas.clear();
    pendingJobLogChunks.clear();
    inFlightCreateSessions.clear();

    // Persist outgoing host's latest sidebar arrays before switching.
    const outgoing = get();
    const savedSnapshots = patchHostSnapshot(outgoing.hostSnapshots, prevHost, {
      workspaces: outgoing.workspaces,
      sessions: outgoing.sessions,
      agentRuntimes: outgoing.agentRuntimes,
      pendingApprovals: outgoing.pendingApprovals,
      lanRooms: outgoing.lanRooms,
      loadedAt: outgoing.hostSnapshots[prevHost]?.loadedAt || Date.now(),
    });

    setActiveApiHost(target);
    const cached = savedSnapshots[target] ?? makeEmptyHostSnapshot(target);

    set({
      activeHostId: target,
      hostSnapshots: savedSnapshots,
      workspaces: cached.workspaces,
      sessions: cached.sessions,
      agentRuntimes: cached.agentRuntimes,
      pendingApprovals: cached.pendingApprovals,
      lanRooms: cached.lanRooms,
      activeSessionId: null,
      draftWorkspaceId: null,
      draftMode: 'chat',
      draftModelOverride: undefined,
      draftThinkingEffort: undefined,
      draftRuntimeId: 'owl-native',
      eventsBySession: {},
      loadingSessionEvents: {},
      sessionStatusById: {},
      sessionStatsById: {},
      streamingBuffers: {},
      pendingJobPromotions: [],
      jobsBySession: {},
      jobLogsById: {},
      terminals: [],
      terminalOutputById: {},
      activeTerminalId: null,
      lanRoomDetailBySession: {},
      promptPreview: null,
      promptPreviewLoading: false,
      providerModelsById: {},
      fetchingProviderModels: {},
      commandNoticesBySession: {},
      compactingBySession: {},
      memoryCandidates: [],
      selectedJobId: null,
    });

    try {
      const [
        appInfo,
        config,
        workspaces,
        sessions,
        approvals,
        agentRuntimes,
        lanRooms,
        candidates,
        terminals,
      ] = await Promise.all([
        owlApi.getAppInfo(target).catch(() => null as AppInfo | null),
        owlApi.getConfig(target).catch(() => null as EffectiveConfig | null),
        owlApi.listWorkspaces(target),
        owlApi.listSessions(undefined, target),
        owlApi.listApprovals(undefined, target).catch(() => [] as ApprovalRecord[]),
        owlApi.listRuntimes(target).catch(() => [] as AgentRuntimeView[]),
        owlApi.listLANRooms(target).catch(() => [] as LANRoomRecord[]),
        owlApi.listMemoryCandidates('pending').catch(() => [] as MemoryCandidate[]),
        owlApi.listTerminals(true).catch(() => [] as TerminalSessionMeta[]),
      ]);
      if (hostSwitchEpoch !== epoch) return;

      const pendingApprovals = approvals.filter((a) => a.status === 'pending');
      const termOutputs: Record<string, string> = {};
      for (const t of terminals) {
        if (t.output) termOutputs[t.id] = t.output;
      }

      set((s) => ({
        appInfo: appInfo ?? s.appInfo,
        config: config ?? s.config,
        workspaces,
        sessions,
        pendingApprovals,
        agentRuntimes,
        lanRooms,
        memoryCandidates: candidates,
        terminals,
        terminalOutputById: termOutputs,
        activeTerminalId: terminals[0]?.id ?? null,
        hostSnapshots: {
          ...s.hostSnapshots,
          [target]: {
            hostId: target,
            workspaces,
            sessions,
            agentRuntimes,
            pendingApprovals,
            lanRooms,
            loadedAt: Date.now(),
            loading: false,
            error: null,
          },
        },
      }));
      void get().refreshJobs();
    } catch (err) {
      if (hostSwitchEpoch !== epoch) return;
      const msg = err instanceof Error ? err.message : String(err);
      set((s) => ({
        hostSnapshots: patchHostSnapshot(s.hostSnapshots, target, {
          loading: false,
          error: msg,
        }),
      }));
    }
  },

  selectHostSession: async (hostId: string, sessionId: string) => {
    const target = hostId?.trim() || LOCAL_HOST_ID;
    if (get().activeHostId !== target) {
      await get().switchActiveHost(target);
      if (get().activeHostId !== target) return;
    }
    await get().selectSession(sessionId);
  },

  startHostDraftSession: async (hostId: string, opts) => {
    const target = hostId?.trim() || LOCAL_HOST_ID;
    if (get().activeHostId !== target) {
      await get().switchActiveHost(target);
      if (get().activeHostId !== target) return;
    }
    get().startDraftSession(opts);
  },

  reorderHostWorkspaces: async (hostId: string, workspaceIds: string[]) => {
    const target = hostId?.trim() || LOCAL_HOST_ID;
    const snap = get().hostSnapshots[target];
    const prev = target === get().activeHostId ? get().workspaces : (snap?.workspaces ?? []);
    const byId = new Map(prev.map((w) => [w.id, w]));
    const next: Workspace[] = [];
    const seen = new Set<string>();
    for (const id of workspaceIds) {
      const ws = byId.get(id);
      if (ws && !seen.has(id)) {
        seen.add(id);
        next.push(ws);
      }
    }
    for (const ws of prev) {
      if (!seen.has(ws.id)) {
        seen.add(ws.id);
        next.push(ws);
      }
    }
    set((s) => ({
      workspaces: s.activeHostId === target ? next : s.workspaces,
      hostSnapshots: patchHostSnapshot(s.hostSnapshots, target, { workspaces: next }),
    }));
    try {
      const persisted = await owlApi.reorderWorkspaces(
        next.map((w) => w.id),
        target
      );
      if (persisted.length > 0) {
        set((s) => ({
          workspaces: s.activeHostId === target ? persisted : s.workspaces,
          hostSnapshots: patchHostSnapshot(s.hostSnapshots, target, { workspaces: persisted }),
        }));
      }
    } catch {
      set((s) => ({
        workspaces: s.activeHostId === target ? prev : s.workspaces,
        hostSnapshots: patchHostSnapshot(s.hostSnapshots, target, { workspaces: prev }),
      }));
      void get().refreshHostSnapshot(target);
    }
  },

  renameHostSession: async (hostId: string, sessionId: string, title: string) => {
    const target = hostId?.trim() || LOCAL_HOST_ID;
    const trimmed = title.trim();
    if (!trimmed) return;
    try {
      const updated = await owlApi.renameSession(sessionId, trimmed, target);
      set((s) => {
        const snap = s.hostSnapshots[target] ?? makeEmptyHostSnapshot(target);
        const nextSnapSessions = snap.sessions.map((item) =>
          item.id === sessionId ? updated : item
        );
        return {
          sessions:
            s.activeHostId === target
              ? s.sessions.map((item) => (item.id === sessionId ? updated : item))
              : s.sessions,
          hostSnapshots: patchHostSnapshot(s.hostSnapshots, target, {
            sessions: nextSnapSessions,
          }),
        };
      });
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.renameFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  },

  toggleHostSessionPinned: async (hostId: string, sessionId: string, pinned: boolean) => {
    const target = hostId?.trim() || LOCAL_HOST_ID;
    try {
      const updated = await owlApi.setSessionPinned(sessionId, pinned, target);
      set((s) => {
        const snap = s.hostSnapshots[target] ?? makeEmptyHostSnapshot(target);
        const nextSnapSessions = snap.sessions.map((item) =>
          item.id === sessionId ? { ...item, ...updated } : item
        );
        return {
          sessions:
            s.activeHostId === target
              ? s.sessions.map((item) => (item.id === sessionId ? { ...item, ...updated } : item))
              : s.sessions,
          hostSnapshots: patchHostSnapshot(s.hostSnapshots, target, {
            sessions: nextSnapSessions,
          }),
        };
      });
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.configFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  },

  deleteHostSession: async (hostId: string, sessionId: string) => {
    const target = hostId?.trim() || LOCAL_HOST_ID;
    try {
      await owlApi.deleteSession(sessionId, target);
      set((s) => {
        const snap = s.hostSnapshots[target] ?? makeEmptyHostSnapshot(target);
        const nextSnapSessions = snap.sessions.filter((item) => item.id !== sessionId);
        const nextDrafts = { ...s.composerDrafts };
        for (const k of [
          `${target}:session:${sessionId}`,
          `${target}:lan:${sessionId}`,
          `session:${sessionId}`,
          `lan:${sessionId}`,
        ]) {
          const old = nextDrafts[k];
          if (old) {
            for (const f of old.pendingDraftFiles) {
              if (f.previewUrl) URL.revokeObjectURL(f.previewUrl);
            }
            delete nextDrafts[k];
          }
        }
        const nextSnapshots = patchHostSnapshot(s.hostSnapshots, target, {
          sessions: nextSnapSessions,
        });
        const nextUnread = removeUnreadSessionKey(s.unreadSessionKeys, target, sessionId);
        if (s.activeHostId !== target) {
          return {
            hostSnapshots: nextSnapshots,
            composerDrafts: nextDrafts,
            unreadSessionKeys: nextUnread,
          };
        }
        const nextSessions = s.sessions.filter((item) => item.id !== sessionId);
        const nextEvents = { ...s.eventsBySession };
        delete nextEvents[sessionId];
        const nextStats = { ...s.sessionStatsById };
        delete nextStats[sessionId];
        const nextActive =
          s.activeSessionId === sessionId ? nextSessions[0]?.id ?? null : s.activeSessionId;
        return {
          sessions: nextSessions,
          hostSnapshots: nextSnapshots,
          eventsBySession: nextEvents,
          sessionStatsById: nextStats,
          composerDrafts: nextDrafts,
          unreadSessionKeys: nextUnread,
          activeSessionId: nextActive,
        };
      });
      if (get().activeHostId === target) {
        const nextActive = get().activeSessionId;
        if (nextActive) {
          void get().selectSession(nextActive);
        }
      }
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.deleteSessionFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  },

  probeRemoteHost: async (hostId: string) => {
    try {
      const updated = await owlApi.probeRemoteHost(hostId);
      set((s) => ({
        remoteHosts: s.remoteHosts.map((h) => (h.id === hostId ? updated : h)),
      }));
      if (updated.status === 'live') {
        void get().refreshHostSnapshot(hostId);
      }
      return updated;
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('hosts.probeFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
      return null;
    }
  },

  openRemoteHostModal: (tab = 'add') =>
    set({ remoteHostModalOpen: true, remoteHostModalTab: tab }),

  closeRemoteHostModal: () => set({ remoteHostModalOpen: false }),
}));
