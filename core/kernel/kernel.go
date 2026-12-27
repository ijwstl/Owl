package kernel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	owl "github.com/owl-agent/owl"
	channelfeishu "github.com/owl-agent/owl/builtin/channel-feishu"
	channellanroom "github.com/owl-agent/owl/builtin/channel-lan-room"
	channelqq "github.com/owl-agent/owl/builtin/channel-qq"
	channeltelegram "github.com/owl-agent/owl/builtin/channel-telegram"
	marketdefault "github.com/owl-agent/owl/builtin/market-default"
	"github.com/owl-agent/owl/core/agent"
	"github.com/owl-agent/owl/core/approval"
	"github.com/owl-agent/owl/core/channel"
	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/hook"
	"github.com/owl-agent/owl/core/hosts"
	"github.com/owl-agent/owl/core/jobs"
	"github.com/owl-agent/owl/core/lanroom"
	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/core/market"
	"github.com/owl-agent/owl/core/mcp"
	"github.com/owl-agent/owl/core/memory"
	"github.com/owl-agent/owl/core/plugin"
	"github.com/owl-agent/owl/core/retrieval"
	owlruntime "github.com/owl-agent/owl/core/runtime"
	"github.com/owl-agent/owl/core/runtime/acp"
	"github.com/owl-agent/owl/core/schedule"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/core/skill"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/subagent"
	"github.com/owl-agent/owl/core/terminal"
	"github.com/owl-agent/owl/core/tools"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	defaultAppVersion = "0.1.0-dev"
	shutdownTimeout   = 5 * time.Second
)

// Options configures the pure-Go Owl microkernel bootstrap.
type Options struct {
	AppCtx                context.Context
	DataDir               string
	BrandConfigJSON       []byte
	RemoteConfigLoader    sdk.ConfigLoader
	SecretStore           sdk.SecretStore
	CustomAuditSink       sdk.AuditSink
	CustomMarketProvider  sdk.MarketProvider
	ModelResolverOverride session.ModelResolver
	IdentityTokenVerifier sdk.IdentityTokenVerifier
	AppVersion            string
	PluginsDir            string
	RemoteEnable          bool
	RemotePort            int
	RemoteListenHost      string
}

// Kernel owns and wires all pure-Go Owl microkernel subsystems.
type Kernel struct {
	Config         *config.Manager
	Logging        *logging.Manager
	DB             *storage.DB
	Secrets        sdk.SecretStore
	AuditSink      sdk.AuditSink
	Workspaces     *workspace.Manager
	Retriever      *retrieval.SQLiteRetriever
	Memory         *memory.Manager
	PromptComposer *memory.PromptComposer
	Hooks          *hook.Pipeline
	Jobs           *jobs.Manager
	Tools          *tools.Registry
	Skills         *skill.Manager
	MCP            *mcp.Manager
	Market         sdk.MarketProvider
	Approvals      *approval.Manager
	Bus            *session.EventBus
	Sessions       *session.Store
	Scheduler      *session.Scheduler
	Runtimes       *owlruntime.Registry
	LANRooms       *lanroom.Manager
	LANRoomAdapter *channellanroom.Adapter
	Hosts          *hosts.Manager
	Schedules      *schedule.Manager
	Subagents      *subagent.Orchestrator
	Gateway        *channel.Gateway
	Channels       *channel.Manager
	Terminals      *terminal.Manager
	Plugins        *plugin.Manager
	DataDir        string
	PluginsDir     string
	AppVersion     string

	ctx            context.Context
	cancel         context.CancelFunc
	bgWG           sync.WaitGroup
	unsubConfigLog func()

	credResolver  sdk.CredentialResolver
	modelResolver session.ModelResolver
	providerMu    sync.RWMutex
	providers    map[string]sdk.ModelProvider
	modelCfgMu   sync.Mutex
	embedMu      sync.Mutex
	lastEmbedKey string

	pickerMu        sync.RWMutex
	directoryPicker DirectoryPicker
	filePicker      FilePicker
	saveFilePicker  SaveFilePicker
	themeHook       WindowThemeHook
	maximizeHook    WindowMaximizeHook
	trayActionHook  TrayActionHook
	devToolsHook    DevToolsHook

	closeOnce sync.Once
}

// DirectoryPicker opens a native OS directory selection dialog (e.g. Finder on macOS,
// GTK FileChooser on Linux) and returns the selected local directory paths.
type DirectoryPicker func(ctx context.Context, title string, multiple bool) ([]string, error)

// FilePicker opens a native OS file selection dialog and returns the selected local file paths.
type FilePicker func(ctx context.Context, title string, multiple bool) ([]string, error)

// SaveFilePicker opens a native OS save-file dialog and returns the chosen destination path ("" if cancelled).
type SaveFilePicker func(ctx context.Context, title string, defaultFilename string) (string, error)

// WindowThemeHook notifies the native desktop window frame when the UI theme switches ("dark" | "light").
type WindowThemeHook func(theme string)

// WindowMaximizeHook toggles non-fullscreen native window maximize/zoom (macOS Zoom / Windows Maximize).
type WindowMaximizeHook func()

// TrayActionHook handles user actions triggered from the desktop system tray popover window
// (e.g. open, navigate, new_chat, open_session, quit).
type TrayActionHook func(action, target string)

// DevToolsHook opens the native desktop WebView inspector / DevTools panel when available.
type DevToolsHook func()

// SetDirectoryPicker registers the host OS directory picker implementation.
func (k *Kernel) SetDirectoryPicker(fn DirectoryPicker) {
	k.pickerMu.Lock()
	k.directoryPicker = fn
	k.pickerMu.Unlock()
}

// PickDirectories invokes the registered native OS directory picker.
func (k *Kernel) PickDirectories(ctx context.Context, title string, multiple bool) ([]string, error) {
	k.pickerMu.RLock()
	fn := k.directoryPicker
	k.pickerMu.RUnlock()
	if fn == nil {
		return nil, errors.New("native directory picker is not available in this runtime")
	}
	return fn(ctx, title, multiple)
}

// SetFilePicker registers the host OS file picker implementation.
func (k *Kernel) SetFilePicker(fn FilePicker) {
	k.pickerMu.Lock()
	k.filePicker = fn
	k.pickerMu.Unlock()
}

// PickFiles invokes the registered native OS file picker.
func (k *Kernel) PickFiles(ctx context.Context, title string, multiple bool) ([]string, error) {
	k.pickerMu.RLock()
	fn := k.filePicker
	k.pickerMu.RUnlock()
	if fn == nil {
		return nil, errors.New("native file picker is not available in this runtime")
	}
	return fn(ctx, title, multiple)
}

// SetSaveFilePicker registers the host OS save-file dialog implementation.
func (k *Kernel) SetSaveFilePicker(fn SaveFilePicker) {
	k.pickerMu.Lock()
	k.saveFilePicker = fn
	k.pickerMu.Unlock()
}

// HasSaveFilePicker reports whether a native OS save-file dialog is registered.
func (k *Kernel) HasSaveFilePicker() bool {
	k.pickerMu.RLock()
	has := k.saveFilePicker != nil
	k.pickerMu.RUnlock()
	return has
}

// PickSaveFile invokes the registered native OS save-file dialog.
// An empty string with nil error means the user cancelled the dialog.
func (k *Kernel) PickSaveFile(ctx context.Context, title, defaultFilename string) (string, error) {
	k.pickerMu.RLock()
	fn := k.saveFilePicker
	k.pickerMu.RUnlock()
	if fn == nil {
		return "", errors.New("native save file dialog is not available in this runtime")
	}
	return fn(ctx, title, defaultFilename)
}

// SetWindowThemeHook registers a callback to sync native desktop window chrome with the UI theme.
func (k *Kernel) SetWindowThemeHook(fn WindowThemeHook) {
	k.pickerMu.Lock()
	k.themeHook = fn
	k.pickerMu.Unlock()
}

// ApplyWindowTheme notifies the desktop shell of a theme change ("dark" or "light").
func (k *Kernel) ApplyWindowTheme(theme string) {
	k.pickerMu.RLock()
	fn := k.themeHook
	k.pickerMu.RUnlock()
	if fn != nil {
		fn(theme)
	}
}

// SetWindowMaximizeHook registers a callback to toggle native non-fullscreen window maximize.
func (k *Kernel) SetWindowMaximizeHook(fn WindowMaximizeHook) {
	k.pickerMu.Lock()
	k.maximizeHook = fn
	k.pickerMu.Unlock()
}

// ToggleWindowMaximize invokes the native desktop window maximize/zoom toggle if available.
func (k *Kernel) ToggleWindowMaximize() {
	k.pickerMu.RLock()
	fn := k.maximizeHook
	k.pickerMu.RUnlock()
	if fn != nil {
		fn()
	}
}

// SetTrayActionHook registers a desktop shell callback for actions emitted by the system tray popover.
func (k *Kernel) SetTrayActionHook(fn TrayActionHook) {
	k.pickerMu.Lock()
	k.trayActionHook = fn
	k.pickerMu.Unlock()
}

// DispatchTrayAction forwards an action from the tray popover UI to the native desktop shell,
// falling back to publishing an EventBus navigation event in headless/web mode.
func (k *Kernel) DispatchTrayAction(action, target string) {
	action = strings.TrimSpace(action)
	target = strings.TrimSpace(target)
	k.pickerMu.RLock()
	fn := k.trayActionHook
	k.pickerMu.RUnlock()
	if fn != nil {
		fn(action, target)
		return
	}
	if k.Bus != nil && (action == "navigate" || action == "new_chat" || action == "open_session") {
		k.Bus.Publish(session.BusEvent{
			Type: session.BusEventAppNavigate,
			Payload: map[string]string{
				"action": action,
				"target": target,
			},
		})
	}
}

// SetDevToolsHook registers a desktop shell callback to open WebView DevTools.
func (k *Kernel) SetDevToolsHook(fn DevToolsHook) {
	k.pickerMu.Lock()
	k.devToolsHook = fn
	k.pickerMu.Unlock()
}

// OpenDevTools invokes the registered native WebView DevTools opener if available.
func (k *Kernel) OpenDevTools() bool {
	k.pickerMu.RLock()
	fn := k.devToolsHook
	k.pickerMu.RUnlock()
	if fn == nil {
		return false
	}
	fn()
	return true
}

// New bootstraps the complete pure-Go Owl microkernel:
//  1. 5-stage ConfigManager pipeline (BrandEmbedded -> Env -> LocalFile -> Remote(stub) -> LockPolicyEnforcer)
//  2. Rotating redacted LoggingManager subscribed to live Config updates
//  3. SQLite WAL database, OS Keychain (or injected SecretStore), and AuditSink
//  4. WorkspaceManager, SQLiteRetriever (+ async vector cache warmup), MemoryManager, PromptComposer
//  5. HookPipeline with built-in AuditLifecycleHook
//  6. JobManager with startup orphan recovery
//  7. ToolsRegistry with all 12 built-in tools (FS, Shell+JobPromoter, Memory, Jobs, Subagent)
//  8. ApprovalManager, EventBus, SessionStore, multi-session Scheduler, SubagentOrchestrator, ChannelGateway
func New(ctx context.Context, opts Options) (*Kernel, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	baseCtx := opts.AppCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	kernelCtx, cancel := context.WithCancel(baseCtx)

	brandJSON := opts.BrandConfigJSON
	if len(brandJSON) == 0 {
		brandJSON = owl.EmbeddedBrandConfig
	}

	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir == "" {
		appName := peekBrandAppName(brandJSON)
		var err error
		dataDir, err = storage.DefaultDataDir(appName)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("kernel: resolve default data dir: %w", err)
		}
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		cancel()
		return nil, fmt.Errorf("kernel: create data dir %q: %w", dataDir, err)
	}

	pluginsDir := strings.TrimSpace(opts.PluginsDir)
	if pluginsDir == "" {
		pluginsDir = filepath.Join(dataDir, "plugins")
	}

	appVersion := strings.TrimSpace(opts.AppVersion)
	if appVersion == "" {
		appVersion = defaultAppVersion
	}

	// Track opened resources so any partial startup failure rolls back cleanly.
	var (
		logMgr         *logging.Manager
		unsubConfigLog func()
		db             *storage.DB
		gateway        *channel.Gateway
		channelMgr     *channel.Manager
		bootSucceeded  bool
	)
	defer func() {
		if bootSucceeded {
			return
		}
		cancel()
		if channelMgr != nil {
			_ = channelMgr.Close()
		}
		if gateway != nil {
			_ = gateway.Close()
		}
		if unsubConfigLog != nil {
			unsubConfigLog()
		}
		if db != nil {
			_ = db.Close()
		}
		if logMgr != nil {
			_ = logMgr.Close()
		}
	}()

	// 1. ConfigManager (5-stage pipeline).
	localCfgPath := filepath.Join(dataDir, "config.json")
	cfgMgr := config.NewManager(config.Options{
		BrandLoader:  config.NewBrandEmbeddedLoader(brandJSON),
		EnvLoader:    config.NewEnvConfigLoader(),
		LocalLoader:  config.NewLocalFileConfigLoader(localCfgPath),
		RemoteLoader: opts.RemoteConfigLoader, // nil defaults to NoopRemoteConfigLoader
		LocalPath:    localCfgPath,
	})
	effCfg, err := cfgMgr.Load(ctx)
	if err != nil {
		return nil, fmt.Errorf("kernel: load config pipeline: %w", err)
	}

	// 2. LoggingManager with live hot-reload subscription for LogLevel.
	logsDir := filepath.Join(dataDir, "logs")
	logMgr, err = logging.NewManager(logging.Options{
		LogPath: filepath.Join(logsDir, "owl.log"),
		Level:   effCfg.Runtime.LogLevel,
	})
	if err != nil {
		return nil, fmt.Errorf("kernel: init logging manager: %w", err)
	}
	unsubConfigLog = cfgMgr.Subscribe(func(updated *config.EffectiveConfig) {
		if updated != nil {
			logMgr.SetLevel(updated.Runtime.LogLevel)
		}
	})

	// 3. SQLite WAL Storage, SecretStore, and AuditSink.
	db, err = storage.Open(ctx, filepath.Join(dataDir, "owl.db"))
	if err != nil {
		return nil, fmt.Errorf("kernel: open sqlite storage: %w", err)
	}

	secrets := opts.SecretStore
	if secrets == nil {
		secrets = storage.NewOSKeyringStore(effCfg.AppName)
	}

	auditSink := opts.CustomAuditSink
	if auditSink == nil {
		auditSink = storage.NewLocalAuditSink(db)
	}

	// 4. Workspaces, SQLiteRetriever, MemoryManager, and PromptComposer.
	wsMgr := workspace.NewManager(db)
	retriever := retrieval.NewSQLiteRetriever(db)
	memMgr := memory.NewManager(dataDir, db, retriever, cfgMgr)
	promptComposer := memory.NewPromptComposer(memMgr, cfgMgr)

	// 5. HookPipeline with built-in AuditLifecycleHook.
	hookPipe := hook.NewPipeline(hook.NewAuditLifecycleHook(auditSink))

	// 6. JobManager (logs stored under <DataDir>/logs/jobs/).
	jobMgr := jobs.NewManager(kernelCtx, db, logsDir, logMgr)

	// 7. ToolsRegistry with all built-in tools (FS, Shell+JobPromoter, Memory, Jobs, Skill Read)
	//    plus Scoped Pure SKILL.md Manager, Scoped MCP Client Manager, and Pluggable Marketplace.
	toolReg := tools.NewRegistry()
	_ = toolReg.AttachDB(ctx, db)
	tools.RegisterBuiltinTools(toolReg, dataDir, cfgMgr, jobMgr)
	toolReg.Register(memory.NewSearchTool(memMgr))
	toolReg.Register(memory.NewProposeTool(memMgr))
	toolReg.Register(jobs.NewStatusTool(jobMgr))
	toolReg.Register(jobs.NewKillTool(jobMgr))

	skillMgr := skill.NewManager(dataDir, db, wsMgr)
	_ = skillMgr.EnsureBuiltinSkills(ctx)
	toolReg.Register(skill.NewReadTool(skillMgr))

	mcpMgr := mcp.NewManager(db, wsMgr, toolReg, auditSink)
	_ = mcpMgr.EnsureBuiltinPresets(ctx, dataDir)

	baseMarket := opts.CustomMarketProvider
	if baseMarket == nil {
		baseMarket = marketdefault.NewDefaultMarket(db)
	}
	marketReg := market.NewRegistry(baseMarket)

	// 8. ApprovalManager, EventBus, SessionStore, Embedded Terminals.
	approvalMgr := approval.NewManager(db, cfgMgr, auditSink, nil)
	bus := session.NewEventBus()
	toolReg.Register(skill.NewSaveTool(skillMgr, func() {
		bus.Publish(session.BusEvent{
			Type: session.BusEventMarketUpdated,
		})
	}))
	marketReg.SetChangeHandler(func() {
		bus.Publish(session.BusEvent{
			Type: session.BusEventMarketUpdated,
		})
	})
	sessionStore := session.NewStore(db, wsMgr, bus)
	termMgr := terminal.NewManager()
	termMgr.SetOutputHandler(func(payload terminal.OutputPayload) {
		bus.Publish(session.BusEvent{
			Type:    session.BusEventTerminalOutput,
			Payload: payload,
		})
	})
	termMgr.SetStatusHandler(func(meta terminal.SessionMeta) {
		bus.Publish(session.BusEvent{
			Type:    session.BusEventTerminalStatus,
			Payload: meta,
		})
	})

	credResolver := agent.NewKeychainCredentialResolver(secrets, cfgMgr)

	k := &Kernel{
		Config:         cfgMgr,
		Logging:        logMgr,
		DB:             db,
		Secrets:        secrets,
		AuditSink:      auditSink,
		Workspaces:     wsMgr,
		Retriever:      retriever,
		Memory:         memMgr,
		PromptComposer: promptComposer,
		Hooks:          hookPipe,
		Jobs:           jobMgr,
		Tools:          toolReg,
		Skills:         skillMgr,
		MCP:            mcpMgr,
		Market:         marketReg,
		Approvals:      approvalMgr,
		Bus:            bus,
		Sessions:       sessionStore,
		Terminals:      termMgr,
		DataDir:        dataDir,
		PluginsDir:     pluginsDir,
		AppVersion:     appVersion,
		ctx:            kernelCtx,
		cancel:         cancel,
		unsubConfigLog: unsubConfigLog,
		credResolver:   credResolver,
		providers:      make(map[string]sdk.ModelProvider),
	}

	// Upgrade config hot-reload listener to also re-sync live Hybrid Retrieval Embedder.
	if unsubConfigLog != nil {
		unsubConfigLog()
	}
	unsubConfigLog = cfgMgr.Subscribe(func(updated *config.EffectiveConfig) {
		if updated == nil {
			return
		}
		logMgr.SetLevel(updated.Runtime.LogLevel)
		k.syncHybridEmbedder(updated, true)
	})
	k.unsubConfigLog = unsubConfigLog

	modelResolver := opts.ModelResolverOverride
	if modelResolver == nil {
		modelResolver = k.defaultModelResolver
	}
	k.modelResolver = modelResolver

	scheduler := session.NewScheduler(session.SchedulerDeps{
		DB:             db,
		Store:          sessionStore,
		CfgMgr:         cfgMgr,
		LogMgr:         logMgr,
		WsMgr:          wsMgr,
		ToolReg:        toolReg,
		HookPipe:       hookPipe,
		ApprovalMgr:    approvalMgr,
		JobMgr:         jobMgr,
		PromptComposer: promptComposer,
		SkillSummaries: skillMgr.BuildPromptSummaries,
		SkillLoader:    skillMgr.LoadSkillInstructionsForSession,
		Bus:            bus,
		ModelResolver:  modelResolver,
		DataDir:        dataDir,
		AppCtx:         kernelCtx,
	})
	k.Scheduler = scheduler

	runtimeReg := owlruntime.NewRegistry()
	runtimeReg.Register(scheduler.NativeRuntime())
	runtimeReg.SetResolver(func(rCtx context.Context, runtimeID string) (sdk.AgentRuntime, error) {
		cfg, err := db.GetRuntime(rCtx, runtimeID)
		if err != nil {
			return nil, err
		}
		if !cfg.Enabled {
			return nil, fmt.Errorf("runtime %q is disabled", cfg.ID)
		}
		if cfg.Kind == sdk.RuntimeKindNative {
			return scheduler.NativeRuntime(), nil
		}
		if cfg.Kind == sdk.RuntimeKindACP {
			return acp.New(acp.Options{
				Config:         *cfg,
				ClientVersion:  appVersion,
				Logger:         logMgr.ForContext(kernelCtx, "acp"),
				ApprovalBridge: &kernelACPApprovalBridge{k: k},
				AuditSink:      auditSink,
				OnCapabilitiesUpdated: func(id string, _ sdk.RuntimeCapabilities) {
					if k.Bus != nil {
						k.Bus.Publish(session.BusEvent{
							Type:    session.BusEventRuntimeUpdated,
							Payload: map[string]any{"id": id},
						})
					}
				},
			}), nil
		}
		return nil, fmt.Errorf("unsupported runtime kind %q", cfg.Kind)
	})
	k.Runtimes = runtimeReg
	scheduler.SetRuntimeResolver(runtimeReg.Get)
	scheduler.SetMCPServerProvider(func(mCtx context.Context, ws *sdk.Workspace) []sdk.MCPServerSpec {
		if mcpMgr == nil {
			return nil
		}
		mode := sdk.SessionModeChat
		if ws != nil {
			mode = sdk.SessionModeTask
		}
		active := mcpMgr.ActiveServersForSession(mCtx, mode, ws)
		if len(active) == 0 {
			return nil
		}
		specs := make([]sdk.MCPServerSpec, 0, len(active))
		for _, srv := range active {
			specs = append(specs, sdk.MCPServerSpec{
				Name:    srv.Name,
				Type:    srv.Transport,
				Command: srv.Command,
				Args:    append([]string(nil), srv.Args...),
				Env:     srv.Env,
				URL:     srv.URL,
				Headers: srv.Headers,
			})
		}
		return specs
	})

	// 9. SubagentOrchestrator + spawn_subagent tool registration.
	subagents := subagent.NewOrchestrator(scheduler, jobMgr, cfgMgr)
	toolReg.Register(subagent.NewSpawnTool(subagents))
	k.Subagents = subagents

	// 9b. Scheduled Tasks Manager + built-in Agent schedule tools (schedule_create/list/update/delete).
	scheduleMgr := schedule.NewManager(db, scheduler, bus, auditSink)
	schedule.RegisterTools(toolReg, scheduleMgr)
	k.Schedules = scheduleMgr

	// 10. ChannelGateway & Unified ChannelManager (built-in pure-Go Feishu, Telegram, QQ + external plugin channels).
	gateway = channel.NewGateway(channel.GatewayDeps{
		DB:          db,
		Scheduler:   scheduler,
		Store:       sessionStore,
		WsMgr:       wsMgr,
		ApprovalMgr: approvalMgr,
		JobMgr:      jobMgr,
		CfgMgr:      cfgMgr,
		Bus:         bus,
		LogMgr:      logMgr,
	})
	k.Gateway = gateway

	channelMgr = channel.NewManager(channel.ManagerDeps{
		AppCtx:  kernelCtx,
		Gateway: gateway,
		Config:  cfgMgr,
		Secrets: secrets,
		Store:   sessionStore,
		Bus:     bus,
		LogMgr:  logMgr,
		DataDir: dataDir,
	})
	_ = channelMgr.RegisterBuiltinDriver(channelfeishu.Descriptor(), channelfeishu.Factory)
	_ = channelMgr.RegisterBuiltinDriver(channeltelegram.Descriptor(), channeltelegram.Factory)
	_ = channelMgr.RegisterBuiltinDriver(channelqq.Descriptor(), channelqq.Factory)
	k.Channels = channelMgr

	// 10b. LAN Multi-Owl Group Rooms Manager + built-in channel-lan-room adapter.
	lanRoomMgr := lanroom.NewManager(lanroom.ManagerDeps{
		AppCtx:        kernelCtx,
		DB:            db,
		Secrets:       secrets,
		Workspaces:    wsMgr,
		Sessions:      sessionStore,
		Scheduler:     scheduler,
		Bus:           bus,
		Logger:        logMgr.ForContext(kernelCtx, "lanroom"),
		DataDir:       dataDir,
		TokenVerifier: opts.IdentityTokenVerifier,
	})
	k.LANRooms = lanRoomMgr
	scheduler.SetSessionPromptContextProvider(lanRoomMgr.SessionPromptContext)
	k.LANRoomAdapter = channellanroom.NewAdapter(func(sendCtx context.Context, roomID, text string) error {
		return lanRoomMgr.PostHumanMessage(sendCtx, roomID, text, nil)
	})
	_ = k.LANRoomAdapter.Start(kernelCtx, nil)

	// 11. Startup orphan job recovery (posts system_notice to each affected session).
	recovered, err := jobMgr.RecoverOrphans(ctx)
	if err != nil {
		return nil, fmt.Errorf("kernel: recover orphaned background jobs: %w", err)
	}
	for _, job := range recovered {
		notice := fmt.Sprintf("Background %s job %s (%s) was interrupted by application restart.", job.JobType, job.ID, job.Description)
		if _, appendErr := sessionStore.AppendEvent(ctx, job.SessionID, job.RunID, session.DefaultChannelDesktop, sdk.EventSystemNotice, session.SystemNoticePayload{
			Level:   "warn",
			Message: notice,
		}); appendErr != nil && !errors.Is(appendErr, sdk.ErrNotFound) {
			logMgr.ForContext(ctx, "kernel").Warn("failed to record orphan job recovery notice",
				slog.String("job_id", job.ID),
				slog.String("session_id", job.SessionID),
				slog.String("error", appendErr.Error()),
			)
		}
	}

	// 12. Wire Hybrid Retrieval embedder & async vector cache warmup + embedding backfill.
	k.syncHybridEmbedder(effCfg, false)
	k.bgWG.Add(1)
	go func() {
		defer k.bgWG.Done()
		if err := retriever.WarmVectorCache(kernelCtx); err != nil && kernelCtx.Err() == nil {
			logMgr.ForContext(kernelCtx, "kernel").Warn("async vector cache warmup failed",
				slog.String("error", err.Error()),
			)
		}
		if strings.TrimSpace(effCfg.Models.Roles.EmbeddingProviderID) != "" &&
			strings.TrimSpace(effCfg.Models.Roles.EmbeddingModel) != "" {
			if n, err := retriever.BackfillEmbeddings(kernelCtx, 16); err != nil && kernelCtx.Err() == nil {
				logMgr.ForContext(kernelCtx, "kernel").Warn("startup embedding backfill failed",
					slog.String("error", err.Error()),
				)
			} else if n > 0 {
				logMgr.ForContext(kernelCtx, "kernel").Info("startup embedding backfill completed",
					slog.Int("embedded_chunks", n),
				)
			}
		}
	}()

	// 13. Non-blocking startup connection of enabled Global + Workspace MCP servers, scheduled tasks, & Unified Plugins.
	pluginMgr := plugin.NewManager(plugin.Deps{
		AppCtx:          kernelCtx,
		DB:              db,
		PluginsDir:      pluginsDir,
		DataDir:         dataDir,
		ToolReg:         toolReg,
		HookPipe:        hookPipe,
		MarketRegistrar: marketReg.RegisterProvider,
		ChannelRegistrar: func(reg plugin.ChannelRegistration) (sdk.DisposeFunc, error) {
			return channelMgr.RegisterPluginChannel(channel.ChannelDescriptor{
				Key:            reg.Decl.ChannelKey,
				Name:           reg.Decl.Name,
				Description:    reg.Decl.Description,
				PluginID:       reg.PluginID,
				Capabilities:   append([]string(nil), reg.Decl.Capabilities...),
				SecretFields:   append([]string(nil), reg.Decl.SecretFields...),
				DefaultOptions: reg.Decl.DefaultOptions,
				ConfigSchema:   reg.Decl.ConfigSchema,
			}, reg.Adapter)
		},
		AuditSink:   auditSink,
		LogMgr:      logMgr,
		HostContext: &kernelPluginHostCtx{k: k},
		FileBridge:  &WorkspaceService{k: k},
	})
	pluginMgr.SetEventHandlers(
		func(rec plugin.PluginRecord) {
			bus.Publish(session.BusEvent{
				Type:    session.BusEventPluginUpdated,
				Payload: rec,
			})
		},
		func(slots []plugin.ActiveSlot) {
			bus.Publish(session.BusEvent{
				Type:    session.BusEventSlotsUpdated,
				Payload: slots,
			})
		},
		func(ev plugin.ToastEvent) {
			bus.Publish(session.BusEvent{
				Type:    session.BusEventPluginToast,
				Payload: ev,
			})
		},
	)
	k.Plugins = pluginMgr
	if loadErr := pluginMgr.LoadAll(kernelCtx); loadErr != nil {
		logMgr.ForContext(ctx, "kernel").Warn("plugin manager startup load warning",
			slog.String("error", loadErr.Error()),
		)
	}
	if _, bErr := pluginMgr.RegisterBuiltinPlugin(kernelCtx, builtinExcalidrawManifest()); bErr != nil {
		logMgr.ForContext(ctx, "kernel").Warn("failed to mount built-in Excalidraw plugin",
			slog.String("error", bErr.Error()),
		)
	}

	channelMgr.StartEnabled(kernelCtx)
	mcpMgr.StartAll(kernelCtx)
	scheduleMgr.Start(kernelCtx)
	lanRoomMgr.StartAll(kernelCtx)

	// 14. LAN Multi-Device Fleet Control Manager (local controlled server + remote host proxy/SSE relay).
	hostMgr := hosts.NewManager(hosts.ManagerDeps{
		AppCtx:     kernelCtx,
		DB:         db,
		Secrets:    secrets,
		Logger:     logMgr.ForContext(kernelCtx, "hosts"),
		AppVersion: appVersion,
		ListenHost: opts.RemoteListenHost,
		HandlerFactory: func() http.Handler {
			return NewHTTPMiddleware(k)(nil)
		},
		OnStatusChanged: func(view hosts.RemoteHostView) {
			bus.Publish(session.BusEvent{
				Type:    session.BusEventHostStatusChanged,
				Payload: view,
			})
		},
		OnRemoteEvent: func(ev hosts.RemoteEventRelay) {
			bus.Publish(session.BusEvent{
				Type:      session.BusEventHostEvent,
				SessionID: ev.SessionID,
				Payload:   ev,
			})
		},
	})
	k.Hosts = hostMgr
	if k.LANRooms != nil {
		k.LANRooms.SetHostInvoker(hostMgr)
	}
	hostMgr.Start(kernelCtx, opts.RemoteEnable, opts.RemotePort)

	logMgr.ForContext(ctx, "kernel").Info("owl microkernel started",
		slog.String("app_name", effCfg.AppName),
		slog.String("app_version", appVersion),
		slog.String("data_dir", dataDir),
		slog.String("log_level", logMgr.Level()),
		slog.Int("recovered_orphan_jobs", len(recovered)),
	)

	bootSucceeded = true
	return k, nil
}

// Context returns the kernel's lifecycle context, cancelled during Close.
func (k *Kernel) Context() context.Context {
	if k == nil || k.ctx == nil {
		return context.Background()
	}
	return k.ctx
}

// Close cleanly shuts down the channel gateway, kills running background jobs,
// unwinds active runners and startup background tasks (without cancelling restart-safe
// pending approvals), closes SQLite storage, and flushes/closes the logger.
func (k *Kernel) Close() error {
	if k == nil {
		return nil
	}

	var firstErr error
	recordErr := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	k.closeOnce.Do(func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer closeCancel()

		// 1. Close ChannelManager & ChannelGateway, stop scheduled task ticker, MCP clients, and registered adapters.
		if k.Schedules != nil {
			k.Schedules.Stop()
		}
		if k.Channels != nil {
			recordErr(k.Channels.Close())
		}
		if k.Gateway != nil {
			recordErr(k.Gateway.Close())
		}
		if k.MCP != nil {
			recordErr(k.MCP.Close())
		}
		if k.Terminals != nil {
			recordErr(k.Terminals.Close())
		}
		if k.Plugins != nil {
			recordErr(k.Plugins.Close())
		}
		if k.Runtimes != nil {
			k.Runtimes.CloseAll(closeCtx)
		}
		if k.Hosts != nil {
			recordErr(k.Hosts.Close())
		}
		if k.LANRoomAdapter != nil {
			_ = k.LANRoomAdapter.Stop(closeCtx)
		}
		if k.LANRooms != nil {
			recordErr(k.LANRooms.Close())
		}

		// 2. Kill all running background jobs cleanly before cancelling kernelCtx so shell
		//    process groups are reaped and DB finalization finishes before DB closes.
		k.cancelRunningJobs(closeCtx)

		// 3. Cancel kernel-scoped context to unwind any active LLM streams and async warmup.
		//    Pending approvals in SQLite remain untouched so they resume seamlessly after restart.
		if k.cancel != nil {
			k.cancel()
		}

		// 4. Wait for background warmup and actively executing session runners to unwind.
		k.bgWG.Wait()
		k.waitActiveRunners(closeCtx)

		// 5. Unsubscribe hot-reload listeners.
		if k.unsubConfigLog != nil {
			k.unsubConfigLog()
		}

		// 6. Close database and rotating logger.
		if k.DB != nil {
			recordErr(k.DB.Close())
		}
		if k.Logging != nil {
			recordErr(k.Logging.Close())
		}
	})

	return firstErr
}

func (k *Kernel) cancelRunningJobs(ctx context.Context) {
	if k.DB == nil || k.Jobs == nil {
		return
	}
	rows, err := k.DB.Reader().QueryContext(ctx, `SELECT id FROM background_jobs WHERE status = ?`, jobs.StatusRunning)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if scanErr := rows.Scan(&id); scanErr == nil && id != "" {
			ids = append(ids, id)
		}
	}
	_ = rows.Close()

	for _, id := range ids {
		_ = k.Jobs.Kill(ctx, id)
	}
}

func (k *Kernel) waitActiveRunners(ctx context.Context) {
	if k.Sessions == nil || k.Scheduler == nil {
		return
	}
	list, err := k.Sessions.ListSessions(ctx, session.ListSessionsFilter{
		IncludeSubagents: true,
	})
	if err != nil {
		return
	}
	for _, s := range list {
		_ = k.Scheduler.WaitIdle(ctx, s.ID)
	}
}

func (k *Kernel) defaultModelResolver(_ context.Context, cfg *config.EffectiveConfig, sess *sdk.Session) (sdk.ModelProvider, string, error) {
	if cfg == nil {
		cfg = config.DefaultEffectiveConfig()
	}

	var providerID, modelName string

	// 1. Respect session ModelOverride (including light model overrides assigned to research subagents).
	if sess != nil {
		if override := strings.TrimSpace(sess.ModelOverride); override != "" {
			if idx := strings.IndexByte(override, '/'); idx > 0 {
				candidateProvider := strings.TrimSpace(override[:idx])
				candidateModel := strings.TrimSpace(override[idx+1:])
				if _, ok := findProviderConfig(cfg, candidateProvider); ok && candidateModel != "" {
					providerID = candidateProvider
					modelName = candidateModel
				}
			}
			if modelName == "" {
				modelName = override
				lightModel := strings.TrimSpace(cfg.Models.Roles.LightModel)
				lightProvider := strings.TrimSpace(cfg.Models.Roles.LightProviderID)
				qaModel := strings.TrimSpace(cfg.Models.Roles.QuickAskModel)
				qaProvider := strings.TrimSpace(cfg.Models.Roles.QuickAskProviderID)
				if qaModel != "" && override == qaModel && qaProvider != "" {
					providerID = qaProvider
				} else if lightModel != "" && override == lightModel && lightProvider != "" {
					providerID = lightProvider
				}
			}
		}
	}

	// 2. Resolve provider ID from roles or enabled providers.
	if providerID == "" {
		providerID = strings.TrimSpace(cfg.Models.Roles.PrimaryProviderID)
	}
	if providerID == "" {
		for _, p := range cfg.Models.Providers {
			if p.Enabled && strings.TrimSpace(p.ID) != "" {
				providerID = strings.TrimSpace(p.ID)
				break
			}
		}
	}
	if providerID == "" && strings.TrimSpace(cfg.Models.DefaultBaseURL) != "" {
		providerID = "default"
	}
	if providerID == "" {
		return nil, "", errors.New("kernel: no model provider configured")
	}

	// 3. Validate enabled state and fill default model name if needed.
	if pCfg, ok := findProviderConfig(cfg, providerID); ok {
		if !pCfg.Enabled {
			return nil, "", fmt.Errorf("kernel: model provider %q is disabled", providerID)
		}
		if modelName == "" {
			if providerID == strings.TrimSpace(cfg.Models.Roles.PrimaryProviderID) &&
				strings.TrimSpace(cfg.Models.Roles.PrimaryModel) != "" {
				modelName = strings.TrimSpace(cfg.Models.Roles.PrimaryModel)
			} else if strings.TrimSpace(pCfg.DefaultModel) != "" {
				modelName = strings.TrimSpace(pCfg.DefaultModel)
			}
		}
	}

	if modelName == "" {
		modelName = strings.TrimSpace(cfg.Models.Roles.PrimaryModel)
	}
	if modelName == "" {
		return nil, "", fmt.Errorf("kernel: no model configured for provider %q", providerID)
	}

	return k.getOrCreateProvider(providerID), modelName, nil
}

func (k *Kernel) getOrCreateProvider(providerID string) sdk.ModelProvider {
	id := strings.TrimSpace(providerID)

	k.providerMu.RLock()
	p, ok := k.providers[id]
	k.providerMu.RUnlock()
	if ok && p != nil {
		return p
	}

	k.providerMu.Lock()
	defer k.providerMu.Unlock()
	if p, ok := k.providers[id]; ok && p != nil {
		return p
	}

	cfg := k.Config.Current()
	pCfg, found := findProviderConfig(cfg, id)
	if !found {
		pCfg = config.ModelProviderConfig{
			ID:       id,
			Protocol: agent.ProtocolOpenAICompatible,
			Enabled:  true,
		}
	}
	created, err := agent.NewModelProviderWithOptions(pCfg, k.Config, k.credResolver, k.Logging, nil)
	if err != nil {
		// Fall back safely to OpenAI-compatible client if an unrecognized protocol string is stored.
		created = agent.NewOpenAIProvider(id, k.Config, k.credResolver, k.Logging, nil)
	}
	k.providers[id] = created
	return created
}

// syncHybridEmbedder attaches or clears the live Embedding provider callback on SQLiteRetriever
// whenever Embedding roles change, optionally triggering an async backfill of missing vectors.
func (k *Kernel) syncHybridEmbedder(cfg *config.EffectiveConfig, triggerBackfill bool) {
	if k == nil || k.Retriever == nil || cfg == nil {
		return
	}
	embProviderID := strings.TrimSpace(cfg.Models.Roles.EmbeddingProviderID)
	embModel := strings.TrimSpace(cfg.Models.Roles.EmbeddingModel)
	key := embProviderID + "|" + embModel

	k.embedMu.Lock()
	changed := key != k.lastEmbedKey
	k.lastEmbedKey = key
	k.embedMu.Unlock()

	if embProviderID == "" || embModel == "" {
		k.Retriever.SetEmbedder(nil)
		return
	}

	k.Retriever.SetEmbedder(func(ctx context.Context, texts []string) ([][]float32, string, error) {
		cur := k.Config.Current()
		pid := strings.TrimSpace(cur.Models.Roles.EmbeddingProviderID)
		model := strings.TrimSpace(cur.Models.Roles.EmbeddingModel)
		if pid == "" || model == "" {
			return nil, "", errors.New("embedding model is not configured")
		}
		prov := k.getOrCreateProvider(pid)
		vecs, err := prov.Embed(ctx, texts)
		if err != nil {
			return nil, "", err
		}
		return vecs, model, nil
	})

	if triggerBackfill && changed && k.ctx != nil && k.ctx.Err() == nil {
		k.bgWG.Add(1)
		go func() {
			defer k.bgWG.Done()
			_, _ = k.Retriever.BackfillEmbeddings(k.ctx, 16)
		}()
	}
}

func (k *Kernel) evictProvider(providerID string) {
	id := strings.TrimSpace(providerID)
	k.providerMu.Lock()
	delete(k.providers, id)
	k.providerMu.Unlock()
}

func findProviderConfig(cfg *config.EffectiveConfig, providerID string) (config.ModelProviderConfig, bool) {
	if cfg == nil || providerID == "" {
		return config.ModelProviderConfig{}, false
	}
	for _, p := range cfg.Models.Providers {
		if p.ID == providerID {
			return p, true
		}
	}
	return config.ModelProviderConfig{}, false
}

func peekBrandAppName(raw []byte) string {
	if len(raw) == 0 {
		return "Owl"
	}
	var bc struct {
		AppName string `json:"appName"`
	}
	if err := json.Unmarshal(raw, &bc); err == nil && strings.TrimSpace(bc.AppName) != "" {
		return strings.TrimSpace(bc.AppName)
	}
	return "Owl"
}

func builtinExcalidrawManifest() plugin.Manifest {
	return plugin.Manifest{
		ID:          "builtin.excalidraw",
		Name:        "Excalidraw",
		Version:     "1.0.0",
		Description: "Built-in interactive whiteboard and diagram editor for .excalidraw, .excalidraw.json, .excalidraw.svg, and .excalidraw.png files.",
		Author:      "Owl Built-in",
		Runtime:     plugin.RuntimeBuiltin,
		Permissions: []string{
			plugin.PermFileEditorsRegister,
			plugin.PermWorkspaceFileRead,
			plugin.PermWorkspaceFileWrite,
			plugin.PermUIToast,
		},
		FileEditors: []plugin.FileEditorDecl{
			{
				ID:         "builtin.excalidraw.editor",
				Title:      "Excalidraw",
				Extensions: []string{".excalidraw", ".excalidraw.json", ".excalidraw.svg", ".excalidraw.png"},
				NativeKey:  "excalidraw",
				CanEdit:    true,
				Priority:   100,
				Icon:       "pen-tool",
			},
		},
	}
}

type kernelPluginHostCtx struct {
	k *Kernel
}

func (h *kernelPluginHostCtx) ListSessionsSummary(ctx context.Context) ([]map[string]any, error) {
	if h.k == nil || h.k.Sessions == nil {
		return []map[string]any{}, nil
	}
	list, err := h.k.Sessions.ListSessions(ctx, session.ListSessionsFilter{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list))
	for _, s := range list {
		out = append(out, map[string]any{
			"id":           s.ID,
			"title":        s.Title,
			"mode":         s.Mode,
			"status":       s.Status,
			"workspace_id": s.WorkspaceID,
			"updated_at":   s.UpdatedAt,
		})
	}
	return out, nil
}

func (h *kernelPluginHostCtx) ListWorkspacesSummary(ctx context.Context) ([]map[string]any, error) {
	if h.k == nil || h.k.Workspaces == nil {
		return []map[string]any{}, nil
	}
	list, err := h.k.Workspaces.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list))
	for _, w := range list {
		out = append(out, map[string]any{
			"id":          w.ID,
			"name":        w.Name,
			"description": w.Description,
			"path_count":  len(w.Paths),
		})
	}
	return out, nil
}
