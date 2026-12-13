import { create } from 'zustand';
import i18n, { getInitialLanguage, setAppLanguage } from '../i18n';
import { owlApi, OwlApiError } from '../api/client';
import type {
  AppInfo,
  AppView,
  ApprovalRecord,
  BackgroundJob,
  BusEvent,
  ComposedPrompt,
  EffectiveConfig,
  JobLogChunkPayload,
  MemoryCandidate,
  ModalRequest,
  PluginSlotDescriptor,
  RemoteModelMeta,
  RightPanelTab,
  Session,
  SessionApprovalPolicy,
  SessionEvent,
  SessionMode,
  SessionStats,
  SessionStatus,
  StatusChangedPayload,
  StreamDeltaPayload,
  ThemeMode,
  ToastItem,
  UIFontScale,
  UILanguage,
  Workspace,
} from '../types/owl';
import { parseJsonSafe, randomId } from '../utils/format';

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
let rafHandle: number | null = null;

function scheduleFrameFlush(flushFn: () => void): void {
  if (rafHandle !== null) return;
  if (typeof window !== 'undefined' && typeof window.requestAnimationFrame === 'function') {
    rafHandle = window.requestAnimationFrame(() => {
      rafHandle = null;
      flushFn();
    });
  } else {
    rafHandle = setTimeout(() => {
      rafHandle = null;
      flushFn();
    }, 16) as unknown as number;
  }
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

function getInitialFontScale(): UIFontScale {
  try {
    const saved = localStorage.getItem('owl:fontScale');
    if (saved === 'standard' || saved === 'large' || saved === 'xlarge') return saved;
  } catch {
    // ignore
  }
  return 'standard';
}

function applyThemeToDom(theme: ThemeMode): void {
  if (typeof document !== 'undefined') {
    document.documentElement.setAttribute('data-theme', theme);
  }
  try {
    localStorage.setItem('owl:theme', theme);
  } catch {
    // ignore
  }
  void owlApi.setWindowTheme(theme);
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
  config: EffectiveConfig | null;

  // Core Domain Entities
  workspaces: Workspace[];
  sessions: Session[];
  activeSessionId: string | null;
  eventsBySession: Record<string, SessionEvent[]>;
  loadingSessionEvents: Record<string, boolean>;
  sessionStatusById: Record<string, SessionStatus>;
  sessionStatsById: Record<string, SessionStats>;
  streamingBuffers: Record<string, StreamingBuffer>;
  pendingApprovals: ApprovalRecord[];
  jobsBySession: Record<string, BackgroundJob[]>;
  jobLogsById: Record<string, string>;
  memoryCandidates: MemoryCandidate[];
  promptPreview: ComposedPrompt | null;
  promptPreviewLoading: boolean;
  pluginSlots: PluginSlotDescriptor[];
  providerModelsById: Record<string, RemoteModelMeta[]>;
  fetchingProviderModels: Record<string, boolean>;
  scheduleRevision: number;

  // Workbench UI State
  activeAppView: AppView;
  activePluginAppId: string | null;
  rightPanelOpen: boolean;
  rightPanelTab: RightPanelTab;
  theme: ThemeMode;
  fontScale: UIFontScale;
  language: UILanguage;
  toasts: ToastItem[];
  modal: ModalRequest | null;

  // Actions: Bootstrap & Connection
  bootstrap: () => Promise<void>;
  refreshConfig: () => Promise<void>;
  refreshWorkspaces: () => Promise<void>;
  refreshSessions: () => Promise<void>;
  refreshSessionStats: (sessionId: string) => Promise<void>;
  refreshApprovals: (sessionId?: string) => Promise<void>;
  refreshJobs: (sessionId?: string) => Promise<void>;
  refreshMemoryCandidates: () => Promise<void>;
  refreshPluginSlots: () => Promise<void>;
  fetchProviderModels: (providerId: string, force?: boolean) => Promise<RemoteModelMeta[]>;
  setProviderModelsCache: (providerId: string, models: RemoteModelMeta[]) => void;
  setSseConnected: (connected: boolean) => void;
  handleBusEvent: (evt: BusEvent) => void;
  flushQueuedDeltas: () => void;

  // Actions: Sessions & Messaging
  selectSession: (sessionId: string) => Promise<void>;
  loadSessionEvents: (sessionId: string, force?: boolean) => Promise<SessionEvent[]>;
  createSession: (input: {
    mode: SessionMode;
    workspace_id?: string;
    title?: string;
    incognito?: boolean;
    force?: boolean;
  }) => Promise<Session | null>;
  renameSession: (sessionId: string, title: string) => Promise<void>;
  toggleSessionIncognito: (sessionId: string, incognito: boolean) => Promise<void>;
  setSessionModel: (sessionId: string, providerId: string, modelId: string) => Promise<void>;
  setSessionApprovalPolicy: (
    sessionId: string,
    policy: SessionApprovalPolicy
  ) => Promise<void>;
  toggleSessionPinned: (sessionId: string, pinned: boolean) => Promise<void>;
  upgradeSessionToTask: (sessionId: string, workspaceId: string) => Promise<void>;
  deleteSession: (sessionId: string) => Promise<void>;
  sendMessage: (sessionId: string, content: string) => Promise<void>;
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

  // Actions: Config live patch
  patchConfigLive: (patch: Record<string, unknown>, successMsg?: string) => Promise<boolean>;

  // Actions: Navigation, Theme, Scale, Language & Overlays
  setActiveAppView: (view: AppView) => void;
  setActivePluginAppId: (id: string | null) => void;
  setRightPanelOpen: (open: boolean) => void;
  setRightPanelTab: (tab: RightPanelTab) => void;
  openPromptInspector: () => void;
  toggleTheme: () => void;
  setTheme: (theme: ThemeMode) => void;
  setFontScale: (scale: UIFontScale, persist?: boolean) => void;
  setLanguage: (lang: UILanguage, persist?: boolean) => void;
  toggleLanguage: () => void;
  pushToast: (toast: Omit<ToastItem, 'id'>) => string;
  dismissToast: (id: string) => void;
  openModal: (req: Omit<ModalRequest, 'id'>) => void;
  closeModal: () => void;
}

export const useOwlStore = create<OwlState>((set, get) => ({
  initializing: true,
  backendOnline: true,
  sseConnected: false,
  offlineError: null,
  appInfo: null,
  config: null,

  workspaces: [],
  sessions: [],
  activeSessionId: null,
  eventsBySession: {},
  loadingSessionEvents: {},
  sessionStatusById: {},
  sessionStatsById: {},
  streamingBuffers: {},
  pendingApprovals: [],
  jobsBySession: {},
  jobLogsById: {},
  memoryCandidates: [],
  promptPreview: null,
  promptPreviewLoading: false,
  pluginSlots: [],
  providerModelsById: {},
  fetchingProviderModels: {},
  scheduleRevision: 0,

  activeAppView: 'workbench',
  activePluginAppId: null,
  rightPanelOpen: false,
  rightPanelTab: 'jobs',
  theme: getInitialTheme(),
  fontScale: getInitialFontScale(),
  language: getInitialLanguage(),
  toasts: [],
  modal: null,

  bootstrap: async () => {
    set({ initializing: true, offlineError: null });
    try {
      const [appInfo, config, workspaces, sessions, approvals, candidates, pluginSlots] =
        await Promise.all([
          owlApi.getAppInfo(),
          owlApi.getConfig(),
          owlApi.listWorkspaces(),
          owlApi.listSessions(),
          owlApi.listApprovals(),
          owlApi.listMemoryCandidates('pending').catch(() => [] as MemoryCandidate[]),
          owlApi.listPluginSlots().catch(() => [] as PluginSlotDescriptor[]),
        ]);

      const pendingApprovals = approvals.filter((a) => a.status === 'pending');
      const currentActive = get().activeSessionId;
      const nextActive =
        (currentActive && sessions.some((s) => s.id === currentActive)
          ? currentActive
          : sessions[0]?.id) ?? null;

      // Sync persisted runtime UI preferences (language & font scale)
      const nextLang = config?.runtime?.ui_language
        ? normalizeLanguage(config.runtime.ui_language)
        : get().language;
      const nextScale = config?.runtime?.ui_font_scale
        ? normalizeFontScale(config.runtime.ui_font_scale)
        : get().fontScale;

      setAppLanguage(nextLang);
      applyFontScaleToDom(nextScale);
      void owlApi.setWindowTheme(get().theme);

      set({
        initializing: false,
        backendOnline: true,
        offlineError: null,
        appInfo,
        config,
        workspaces,
        sessions,
        pendingApprovals,
        memoryCandidates: candidates,
        pluginSlots,
        activeSessionId: nextActive,
        language: nextLang,
        fontScale: nextScale,
      });

      if (appInfo?.app_name && typeof document !== 'undefined') {
        document.title = appInfo.app_name;
      }

      if (nextActive) {
        void get().selectSession(nextActive);
      }
      void get().refreshJobs();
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
    try {
      const workspaces = await owlApi.listWorkspaces();
      set({ workspaces });
    } catch {
      // ignore
    }
  },

  refreshSessions: async () => {
    try {
      const sessions = await owlApi.listSessions();
      set({ sessions });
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
    try {
      const list = await owlApi.listApprovals(sessionId);
      if (sessionId) {
        set((state) => {
          const others = state.pendingApprovals.filter((a) => a.session_id !== sessionId);
          const next = [...others, ...list.filter((a) => a.status === 'pending')];
          return { pendingApprovals: next };
        });
      } else {
        set({ pendingApprovals: list.filter((a) => a.status === 'pending') });
      }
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
      const pluginSlots = await owlApi.listPluginSlots();
      set({ pluginSlots });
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

  handleBusEvent: (evt: BusEvent) => {
    const state = get();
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
        return;
      }

      case 'session.event_appended': {
        const ev = parseJsonSafe<SessionEvent>(evt.payload);
        if (!ev || !ev.id) return;
        const targetSid = ev.session_id || evt.session_id;
        get().flushQueuedDeltas();
        set((s) => {
          const existing = s.eventsBySession[targetSid] ?? [];
          if (existing.some((x) => x.id === ev.id)) {
            return s;
          }
          const nextEvents = [...existing, ev].sort((a, b) => a.seq - b.seq);
          const nextStreams = { ...s.streamingBuffers };
          if (ev.event_type === 'assistant_message') {
            delete nextStreams[targetSid];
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
            sessions: nextSessions,
          };
        });
        if (ev.event_type === 'assistant_message') {
          void get().refreshSessionStats(targetSid);
        }
        if (ev.event_type === 'mode_upgraded') {
          void get().refreshSessions();
          void get().refreshSessionStats(targetSid);
          if (state.activeSessionId === targetSid && state.rightPanelTab === 'prompt') {
            void get().loadPromptPreview(targetSid);
          }
        }
        return;
      }

      case 'session.approval_updated': {
        const rec = parseJsonSafe<ApprovalRecord>(evt.payload);
        if (rec && rec.id) {
          set((s) => {
            const without = s.pendingApprovals.filter((a) => a.id !== rec.id);
            const next = rec.status === 'pending' ? [rec, ...without] : without;
            return { pendingApprovals: next };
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
          const nextStreams = { ...s.streamingBuffers };
          if (p.status === 'idle' || p.status === 'error') {
            delete nextStreams[targetSid];
          }
          return {
            sessions: s.sessions.map((sess) =>
              sess.id === targetSid ? { ...sess, status: p.status } : sess
            ),
            sessionStatusById: { ...s.sessionStatusById, [targetSid]: p.status },
            streamingBuffers: nextStreams,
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

      case 'session.updated': {
        const updatedSess = parseJsonSafe<Session>(evt.payload);
        if (updatedSess && updatedSess.id) {
          set((s) => ({
            sessions: s.sessions.map((item) =>
              item.id === updatedSess.id ? { ...item, ...updatedSess } : item
            ),
          }));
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

      default:
        break;
    }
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

  selectSession: async (sessionId: string) => {
    set({ activeSessionId: sessionId, activeAppView: 'workbench', activePluginAppId: null });
    try {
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
        set((s) => ({
          sessions: [sess, ...s.sessions],
          activeSessionId: sess.id,
          eventsBySession: { ...s.eventsBySession, [sess.id]: [] },
          activeAppView: 'workbench',
          activePluginAppId: null,
        }));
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

  setSessionModel: async (sessionId, providerId, modelId) => {
    const combined = providerId ? `${providerId}/${modelId}` : modelId;
    try {
      const updated = await owlApi.setSessionModel(sessionId, combined);
      set((s) => ({
        sessions: s.sessions.map((item) => (item.id === sessionId ? updated : item)),
      }));
      void get().refreshSessionStats(sessionId);
      get().pushToast({
        level: 'success',
        title: i18n.t('chat.modelSwitched', { model: modelId }),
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

  deleteSession: async (sessionId) => {
    try {
      await owlApi.deleteSession(sessionId);
      set((s) => {
        const nextSessions = s.sessions.filter((item) => item.id !== sessionId);
        const nextEvents = { ...s.eventsBySession };
        delete nextEvents[sessionId];
        const nextStats = { ...s.sessionStatsById };
        delete nextStats[sessionId];
        const nextActive =
          s.activeSessionId === sessionId ? nextSessions[0]?.id ?? null : s.activeSessionId;
        return {
          sessions: nextSessions,
          eventsBySession: nextEvents,
          sessionStatsById: nextStats,
          activeSessionId: nextActive,
        };
      });
      const nextActive = get().activeSessionId;
      if (nextActive) {
        void get().selectSession(nextActive);
      }
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.deleteSessionFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  },

  sendMessage: async (sessionId, content) => {
    const trimmed = content.trim();
    if (!trimmed) return;
    try {
      const res = await owlApi.sendMessage(sessionId, {
        content: trimmed,
        source_channel: 'channel:desktop',
      });
      if (res?.handled) {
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
        if (res.reply_text) {
          get().pushToast({
            level: 'info',
            title: i18n.t('toasts.commandResult'),
            description: res.reply_text.slice(0, 220),
          });
        }
      }
    } catch (err) {
      get().pushToast({
        level: 'error',
        title: i18n.t('toasts.sendFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    }
  },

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
      setAppLanguage(nextLang);
      applyFontScaleToDom(nextScale);
      void owlApi.setWindowTheme(get().theme);
      set({ config: updated, language: nextLang, fontScale: nextScale });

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

  setActiveAppView: (view) => set({ activeAppView: view, activePluginAppId: null }),
  setActivePluginAppId: (id) =>
    set({ activePluginAppId: id, activeAppView: id ? 'plugins' : 'workbench' }),
  setRightPanelOpen: (open) => set({ rightPanelOpen: open }),
  setRightPanelTab: (tab) => {
    set({ rightPanelTab: tab, rightPanelOpen: true });
    if (tab === 'prompt') {
      const sid = get().activeSessionId;
      if (sid) void get().loadPromptPreview(sid);
    }
  },
  openPromptInspector: () => {
    const sid = get().activeSessionId;
    set({ rightPanelOpen: true, rightPanelTab: 'prompt' });
    if (sid) void get().loadPromptPreview(sid);
  },

  toggleTheme: () => {
    const next: ThemeMode = get().theme === 'dark' ? 'light' : 'dark';
    applyThemeToDom(next);
    set({ theme: next });
  },

  setTheme: (theme) => {
    applyThemeToDom(theme);
    set({ theme });
  },

  setFontScale: (scale, persist = true) => {
    applyFontScaleToDom(scale);
    set({ fontScale: scale });
    if (persist) {
      void get().patchConfigLive({ runtime: { ui_font_scale: scale } });
    }
  },

  setLanguage: (lang, persist = true) => {
    setAppLanguage(lang);
    set({ language: lang });
    if (persist) {
      void get().patchConfigLive({ runtime: { ui_language: lang } });
    }
  },

  toggleLanguage: () => {
    const next: UILanguage = get().language === 'zh-CN' ? 'en-US' : 'zh-CN';
    get().setLanguage(next, true);
  },

  pushToast: (toast) => {
    const id = randomId('toast');
    set((s) => ({ toasts: [...s.toasts.slice(-4), { ...toast, id }] }));
    setTimeout(() => {
      get().dismissToast(id);
    }, 4500);
    return id;
  },

  dismissToast: (id) =>
    set((s) => ({ toasts: s.toasts.filter((t) => t.id !== id) })),

  openModal: (req) => set({ modal: { ...req, id: randomId('modal') } }),
  closeModal: () => set({ modal: null }),
}));
